// Package media generates everything derived from video files with ffmpeg/ffprobe: probe data, thumbnails,
// preview sprites and transcodes below the cache dir, indexed in cache_entries, and live transcodes.
// Library folders are only read.
package media

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/jobs"
	"yotto/services/live"

	"git.blackforestbytes.com/BlackForestBytes/goext/cmdext"
	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"github.com/rs/zerolog/log"
)

type Config struct {
	CacheDir string
	// TmpDir holds intermediate files (preview frames); it may be on another volume than CacheDir.
	TmpDir  string
	FFmpeg  string
	FFprobe string
	// Live receives LiveCacheFigures; may be nil.
	Live *live.Broker
}

type Service struct {
	db   *db.Database
	jobs *jobs.Service
	conf Config
	now  func() time.Time

	// per-hash locks (see lockCtx): serialise writing the cache files and entries of one file content
	locks sync.Map

	// serialises cleanup and admission of the transcode cache; taken after a content lock, never before
	transcodeMu sync.Mutex
	live        liveLimiter
	hls         hlsManager

	playlistJob  *jobs.Type[PlaylistParams]
	videoJob     *jobs.Type[VideoParams]
	allJob       *jobs.Type[AllParams]
	transcodeJob *jobs.Type[TranscodeParams]
	cleanupJob   *jobs.Type[cacheMaintParams]
	figures      figuresSnapshot
	reconcileJob *jobs.Type[cacheMaintParams]
	orphansJob   *jobs.Type[cacheMaintParams]

	// AfterThumbs runs after a media job created thumbnails of the playlist (queues the thumbnail export); set it
	// before the job queue starts.
	AfterThumbs func(ctx context.Context, r *jobs.Run, pid models.PlaylistID) error
}

func New(d *db.Database, j *jobs.Service, conf Config) *Service {
	if conf.FFmpeg == "" {
		conf.FFmpeg = "ffmpeg"
	}
	if conf.FFprobe == "" {
		conf.FFprobe = "ffprobe"
	}
	ownTmp := conf.TmpDir != ""
	// ffmpeg runs with other working directories; relative dirs (local config) would resolve against those
	for _, d := range []*string{&conf.CacheDir, &conf.TmpDir} {
		if abs, err := filepath.Abs(*d); err == nil {
			*d = abs
		}
	}
	s := &Service{db: d, jobs: j, conf: conf, now: time.Now}
	if ownTmp {
		s.cleanTmp()
	}
	s.live.changed = make(chan struct{})
	s.registerJobs(j)
	s.registerTranscodeJobs(j)
	s.registerCacheJobs(j)
	return s
}

func (s *Service) CacheDir() string {
	return s.conf.CacheDir
}

// Log is where generation reports; *jobs.Run implements it.
type Log interface {
	Logf(format string, args ...any)
	Warnf(format string, args ...any)
	Errorf(format string, args ...any)
	LogCommand(program string, args []string)
	LogOutput(text string)
}

// contentLock returns the lock of a file hash: a channel with one slot, so waiting for it can be cancelled.
func (s *Service) contentLock(hash string) chan struct{} {
	l, _ := s.locks.LoadOrStore(hash, make(chan struct{}, 1))
	return l.(chan struct{})
}

// lockCtx takes the lock of a file hash (all cache files and entries of that content), or gives up when ctx ends.
// Lock order: content lock before transcodeMu.
func (s *Service) lockCtx(ctx context.Context, hash string) (func(), error) {
	l := s.contentLock(hash)
	select {
	case l <- struct{}{}:
		return func() { <-l }, nil
	case <-ctx.Done():
		return nil, exerr.Wrap(ctx.Err(), "cancelled while waiting for the cache lock").WithType(yotto.ErrProcess).Str("hash", hash).NoLog().Build()
	}
}

// Source is a video file and what generation needs to know about it.
type Source struct {
	ID         models.VideoID
	PlaylistID models.PlaylistID
	Title      string
	Root       string
	RelPath    string
	Size       int64
	MTime      time.Time
	// ThumbPath is the sidecar image relative to Root.
	ThumbPath *string
	// ThumbSig is the source signature of the thumbnail (models.ThumbSig), "" until a scan recorded it.
	ThumbSig string
	// InfoDuration comes from info.json/info.toml; the probe duration wins.
	InfoDuration *float64
	// Hash is the SHA-256 of the file (videos.file_hash), "" until computed; cache files need it.
	Hash string
}

func sourceOf(v models.Video, root string) Source {
	return Source{
		ID: v.ID, PlaylistID: v.PlaylistID, Title: v.Title, Root: root, RelPath: v.RelPath, Size: v.Size, MTime: v.MTime,
		ThumbPath: v.ThumbPath, ThumbSig: deref(v.ThumbSig), InfoDuration: v.Duration, Hash: v.CacheHash(),
	}
}

// ThumbVariant is the cache variant of thumbnail size s/m from the video's current source.
func (src Source) ThumbVariant(size string) string {
	return models.ThumbVariant(size, src.ThumbSig)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// abs resolves a path below the library root; the scanner only records local paths, this guards the invariant.
// A relative root (e.g. of a disabled library without path) would resolve against the working directory.
func (src Source) abs(rel string) (string, error) {
	if !filepath.IsAbs(src.Root) {
		return "", exerr.New(yotto.ErrFilesystem, "library folder is not an absolute path").Str("root", src.Root).Build()
	}
	p := filepath.FromSlash(rel)
	if !filepath.IsLocal(p) {
		return "", exerr.New(yotto.ErrFilesystem, "path leaves the library folder").Str("path", rel).Build()
	}
	return filepath.Join(src.Root, p), nil
}

// CachePath is the path of a cache file relative to the cache dir, '/'-separated:
// <kind>/<first two hex digits>/<hash>[-<variant>]<ext>.
func CachePath(kind models.CacheKind, hash string, variant string, ext string) string {
	name := hash
	if variant != "" {
		name += "-" + variant
	}
	sh := "__"
	if len(hash) >= 2 {
		sh = hash[:2]
	}
	return path.Join(string(kind), sh, name+ext)
}

func (s *Service) absCache(rel string) string {
	return filepath.Join(s.conf.CacheDir, filepath.FromSlash(rel))
}

// checkTools fails fast when ffmpeg or ffprobe is missing, so that is not stored as an error of every video.
func (s *Service) checkTools() error {
	for _, p := range []string{s.conf.FFmpeg, s.conf.FFprobe} {
		if _, err := exec.LookPath(p); err != nil {
			return exerr.Wrap(err, p+" not found").WithType(yotto.ErrConfig).Str("program", p).Build()
		}
	}
	return nil
}

// errStderrLines bounds the process output kept in an error text.
const errStderrLines = 3

// run executes a short ffmpeg/ffprobe call. Its command line and output reach the log only when it fails.
func (s *Service) run(ctx context.Context, lg Log, dir string, timeout time.Duration, program string, args ...string) (cmdext.CommandResult, error) {
	res, err := cmdext.Runner(program).
		Args(args).
		Context(ctx).
		KillProcessGroup().
		InheritEnv().
		Dir(dir).
		Timeout(timeout).
		FailOnTimeout().
		FailOnExitCode().
		Run()
	if err == nil {
		return res, nil
	}
	if ctx.Err() != nil || errors.Is(err, cmdext.ErrCanceled) {
		return res, exerr.Wrap(err, "process cancelled").WithType(yotto.ErrProcess).Str("program", program).Build()
	}
	lg.LogCommand(program, args)
	lg.LogOutput(res.StdErr)
	msg := path.Base(program) + " failed"
	switch {
	case errors.Is(err, cmdext.ErrTimeout):
		msg = path.Base(program) + " timed out after " + timeout.String()
	case errors.Is(err, cmdext.ErrExitCode):
		msg = path.Base(program) + " exited with code " + strconv.Itoa(res.ExitCode)
	}
	if tail := lastLines(res.StdErr, errStderrLines); tail != "" {
		msg += ": " + tail
	}
	return res, exerr.Wrap(err, msg).WithType(yotto.ErrProcess).Str("program", program).Build()
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.TrimSpace(strings.Join(lines, " · "))
}

// ErrorText is the message stored for a failed generation (first line of the error chain, no stack).
func ErrorText(err error) string {
	if ee := exerr.FromError(err); ee != nil && ee.Message != "" {
		return ee.Message
	}
	return err.Error()
}

func (s *Service) tmpBase() string {
	return filepath.Join(s.conf.TmpDir, "media")
}

// cleanTmp removes working directories a previous process left behind; <TmpDir>/media belongs to this service alone.
func (s *Service) cleanTmp() {
	base := s.tmpBase()
	des, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, de := range des {
		if err := os.RemoveAll(filepath.Join(base, de.Name())); err != nil {
			log.Warn().Err(err).Str("path", filepath.Join(base, de.Name())).Msg("Failed to remove media temp leftover")
		}
	}
}

// tmpDir creates a private working directory for one generation; remove it with the returned func.
func (s *Service) tmpDir(prefix string) (string, func(), error) {
	base := s.tmpBase()
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", nil, exerr.Wrap(err, "failed to create temp dir").WithType(yotto.ErrFilesystem).Str("dir", base).Build()
	}
	dir, err := os.MkdirTemp(base, prefix+"-*")
	if err != nil {
		return "", nil, exerr.Wrap(err, "failed to create temp dir").WithType(yotto.ErrFilesystem).Str("dir", base).Build()
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil
}

// shardDir creates the directory of a cache file.
func (s *Service) shardDir(rel string) (string, error) {
	dir := filepath.Dir(s.absCache(rel))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", exerr.Wrap(err, "failed to create cache dir").WithType(yotto.ErrFilesystem).Str("dir", dir).Build()
	}
	return dir, nil
}

// effectiveDuration prefers the probe (exact) over info.json.
func effectiveDuration(src Source, p *models.VideoProbe) float64 {
	if p != nil && p.Duration != nil && *p.Duration > 0 {
		return *p.Duration
	}
	if src.InfoDuration != nil && *src.InfoDuration > 0 {
		return *src.InfoDuration
	}
	return 0
}
