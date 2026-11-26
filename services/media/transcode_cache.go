package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/events"

	"git.blackforestbytes.com/BlackForestBytes/goext/cmdext"
	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const (
	// a transcode may take long, but a hanging ffmpeg must end eventually
	transcodeTimeout = 6 * time.Hour
	// last_access_at is written at most this often per file (every Range request reads it)
	touchInterval = time.Hour
)

// UsableTranscode picks the cached transcode the player may use: the one of the current profile and settings,
// else a migrated legacy file; nil if none exists for the file.
func UsableTranscode(entries []models.CacheEntry, p TranscodeProfile) *models.CacheEntry {
	if e := findEntry(entries, models.CacheKindTranscode, p.Variant); e != nil && e.Path != nil &&
		models.ParseTranscodeMeta(e.Meta).Sig == p.Sig {
		return e
	}
	if e := findEntry(entries, models.CacheKindTranscode, models.TranscodeVariantLegacy); e != nil && e.Path != nil {
		return e
	}
	return nil
}

// CachedTranscode loads the usable cached transcode of a file hash (see UsableTranscode); nil without hash.
func (s *Service) CachedTranscode(ctx context.Context, hash string) (*models.CacheEntry, error) {
	if hash == "" {
		return nil, nil
	}
	entries, err := s.db.ListCacheEntries(ctx, hash)
	if err != nil {
		return nil, err
	}
	ts, err := s.TranscodeSettings(ctx)
	if err != nil {
		return nil, err
	}
	return UsableTranscode(entries, ts.Build()), nil
}

// TranscodeContentType is the Content-Type of a cached transcode file.
func TranscodeContentType(e models.CacheEntry) string {
	if e.Variant == models.TranscodeVariantLegacy {
		return formatContentType(FormatWebM)
	}
	return formatContentType(models.ParseTranscodeMeta(e.Meta).Format)
}

// TranscodeMimeType is what the player checks with canPlayType before it uses a cached transcode.
func TranscodeMimeType(e models.CacheEntry) string {
	if e.Variant == models.TranscodeVariantLegacy {
		return `video/webm; codecs="vp9"`
	}
	m := models.ParseTranscodeMeta(e.Meta)
	return TranscodeProfile{Variant: e.Variant, Format: m.Format}.MimeType()
}

// transcodeFailed reports a stored failure of the current profile for the file.
func transcodeFailed(entries []models.CacheEntry, p TranscodeProfile) bool {
	e := findEntry(entries, models.CacheKindTranscode, p.Variant)
	return e != nil && e.Path == nil && models.ParseTranscodeMeta(e.Meta).Sig == p.Sig
}

// WebCompatible reports a file every browser plays directly (H.264 + AAC/MP3 in MP4); it is not pre-transcoded.
func WebCompatible(rel string, p *models.VideoProbe) bool {
	if p == nil || p.Error != nil || p.VCodec == nil {
		return false
	}
	ext := strings.ToLower(filepath.Ext(rel))
	if ext != ".mp4" && ext != ".m4v" {
		return false
	}
	if *p.VCodec != "h264" {
		return false
	}
	return p.ACodec == nil || *p.ACodec == "aac" || *p.ACodec == "mp3"
}

// cacheItem is one transcode file as the LRU sees it.
type cacheItem struct {
	Hash    string
	Variant string
	Path    string
	Size    int64
	// Recency is the later of the last playback and the download (newest mtime of the videos with this file): a
	// new download counts as used.
	Recency time.Time
}

func recency(r db.TranscodeCacheRow) time.Time {
	var t time.Time
	if r.VideoMTime != nil {
		t = time.UnixMilli(*r.VideoMTime)
	}
	if r.LastAccessAt != nil && r.LastAccessAt.After(t) {
		t = *r.LastAccessAt
	}
	return t
}

// planEviction chooses the least recently used files to delete so that need more bytes fit below limit.
// Only files used before `before` qualify (zero = all). The files of `keep` are neither victims nor counted: the new
// transcode of that video replaces them. ok is false if that is not enough.
func planEviction(items []cacheItem, need int64, limit int64, before time.Time, keep string) ([]cacheItem, bool) {
	var total int64
	for _, it := range items {
		if it.Hash != keep {
			total += it.Size
		}
	}
	if total+need <= limit {
		return nil, true
	}
	cands := make([]cacheItem, 0, len(items))
	for _, it := range items {
		if it.Hash == keep || (!before.IsZero() && !it.Recency.Before(before)) {
			continue
		}
		cands = append(cands, it)
	}
	slices.SortStableFunc(cands, func(a, b cacheItem) int { return a.Recency.Compare(b.Recency) })
	var victims []cacheItem
	for _, c := range cands {
		if total+need <= limit {
			break
		}
		victims = append(victims, c)
		total -= c.Size
	}
	return victims, total+need <= limit
}

// CleanupResult counts what CleanupTranscodes deleted.
type CleanupResult struct {
	Stale   int
	Evicted int
	Freed   int64
}

// staleTranscode: no video has the file any more (not even a missing one), or made with other settings or another
// profile (legacy files stay).
func staleTranscode(r db.TranscodeCacheRow, p TranscodeProfile) bool {
	if r.Videos == 0 {
		return true
	}
	switch r.Variant {
	case models.TranscodeVariantLegacy:
		return false
	case p.Variant:
		return models.ParseTranscodeMeta(r.Meta).Sig != p.Sig
	}
	return true
}

// CleanupTranscodes deletes outdated transcodes and then the least recently used ones above the size limit.
// Deleted files are reported as one cache.cleaned event in b (may be nil).
func (s *Service) CleanupTranscodes(ctx context.Context, lg Log, b *events.Batch) (CleanupResult, error) {
	s.transcodeMu.Lock()
	defer s.transcodeMu.Unlock()

	var res CleanupResult
	ts, err := s.TranscodeSettings(ctx)
	if err != nil {
		return res, err
	}
	p := ts.Build()
	rows, err := s.db.ListTranscodeCache(ctx)
	if err != nil {
		return res, err
	}
	var items []cacheItem
	for _, r := range rows {
		if staleTranscode(r, p) {
			if err := s.deleteTranscode(ctx, r.Hash, r.Variant, r.Path); err != nil {
				return res, err
			}
			if r.Path != nil {
				res.Stale++
				res.Freed += r.Size
			}
			continue
		}
		if r.Path != nil {
			items = append(items, cacheItem{Hash: r.Hash, Variant: r.Variant, Path: *r.Path, Size: r.Size, Recency: recency(r)})
		}
	}
	victims, _ := planEviction(items, 0, int64(ts.CacheLimitGB)<<30, time.Time{}, "")
	for _, v := range victims {
		if err := s.deleteTranscode(ctx, v.Hash, v.Variant, &v.Path); err != nil {
			return res, err
		}
		res.Evicted++
		res.Freed += v.Size
	}
	if res.Stale+res.Evicted > 0 {
		if lg != nil {
			lg.Logf("Transcode-Cache: %d veraltet, %d wegen Größenlimit gelöscht (%s)", res.Stale, res.Evicted, fmtBytes(res.Freed))
		}
		if b != nil {
			b.Add(events.Entry{
				Type:    models.EventCacheCleaned,
				Text:    fmt.Sprintf("Transcode cache cleaned: %d outdated, %d evicted by the size limit (%s)", res.Stale, res.Evicted, fmtBytes(res.Freed)),
				Details: map[string]any{"stale": res.Stale, "evicted": res.Evicted, "bytes": res.Freed},
			})
		}
	}
	return res, nil
}

func (s *Service) deleteTranscode(ctx context.Context, hash string, variant string, rel *string) error {
	if rel != nil {
		if err := os.Remove(s.absCache(*rel)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return exerr.Wrap(err, "failed to delete transcode").WithType(yotto.ErrFilesystem).Str("path", *rel).Build()
		}
	}
	return s.db.DeleteCacheEntry(ctx, hash, models.CacheKindTranscode, variant)
}

// TouchTranscode records a playback of a cached transcode for the LRU order (throttled).
func (s *Service) TouchTranscode(ctx context.Context, e models.CacheEntry) error {
	now := s.now()
	if e.LastAccessAt != nil && now.Sub(*e.LastAccessAt) < touchInterval {
		return nil
	}
	return s.db.TouchCacheEntry(ctx, e.Hash, e.Kind, e.Variant, now)
}

// errCacheFull ends a pre-transcode run: older videos would not fit either.
var errCacheFull = errors.New("transcode cache full")

// errSourceChanged discards a transcode whose video file changed (or vanished) while it was encoded.
var errSourceChanged = errors.New("video file changed during the transcode")

// transcodeStep transcodes one video into the cache. It returns errCacheFull without work when the file could only
// be stored by evicting transcodes that were used after this video was downloaded. The encode runs without locks;
// only storing the result takes the content lock and then transcodeMu.
func (s *Service) transcodeStep(ctx context.Context, lg transcodeLog, b *events.Batch, src Source, p TranscodeProfile, limitGB int, duration float64) (int64, error) {
	limit := int64(limitGB) << 30
	items, err := s.cacheItems(ctx, p)
	if err != nil {
		return 0, err
	}
	if _, ok := planEviction(items, 1, limit, src.MTime, src.Hash); !ok {
		return 0, errCacheFull
	}

	input, err := src.abs(src.RelPath)
	if err != nil {
		return 0, err
	}
	rel := CachePath(models.CacheKindTranscode, src.Hash, p.Variant, p.Ext())
	dir, err := s.shardDir(rel)
	if err != nil {
		return 0, err
	}
	// the temp file sits next to its target, so the rename stays on one volume
	tmp := filepath.Join(dir, src.Hash+"-"+p.Variant+"."+strconv.FormatInt(time.Now().UnixNano(), 36)+".tmp"+p.Ext())
	defer func() { _ = os.Remove(tmp) }()
	work, cleanup, err := s.tmpDir("transcode-" + string(src.ID))
	if err != nil {
		return 0, err
	}
	defer cleanup()

	meta, err := json.Marshal(models.TranscodeMeta{Format: p.Format, Sig: p.Sig})
	if err != nil {
		return 0, exerr.Wrap(err, "failed to encode transcode meta").Build()
	}

	start := time.Now()
	args := p.CacheArgs(input, tmp)
	lg.LogCommand(s.conf.FFmpeg, args)
	stderr := newTail(errStderrLines)
	_, runErr := cmdext.Runner(s.conf.FFmpeg).
		Args(args).
		Context(ctx).
		KillProcessGroup().
		InheritEnv().
		Dir(work).
		Timeout(transcodeTimeout).
		FailOnTimeout().
		FailOnExitCode().
		DisableOutputBuffering().
		ListenStdout(func(line string) {
			if v, ok := strings.CutPrefix(line, "out_time_us="); ok {
				if us, err := strconv.ParseInt(v, 10, 64); err == nil && us >= 0 {
					lg.fileProgress(float64(us)/1e6, duration)
				}
			}
		}).
		ListenStderr(func(line string) {
			stderr.add(line)
			lg.LogOutput(line)
		}).
		Run()
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}

	unlock, err := s.lockCtx(ctx, src.Hash)
	if err != nil {
		return 0, err
	}
	defer unlock()
	if changed, err := s.sourceChanged(ctx, src); err != nil || changed {
		if err == nil {
			lg.Warnf("Transcode verworfen, die Datei hat sich währenddessen geändert: %s", src.Title)
			err = errSourceChanged
		}
		return 0, err
	}

	if runErr != nil {
		msg := "ffmpeg failed"
		if errors.Is(runErr, cmdext.ErrTimeout) {
			msg = "ffmpeg timed out after " + transcodeTimeout.String()
		}
		if t := stderr.String(); t != "" {
			msg += ": " + t
		}
		err := exerr.Wrap(runErr, msg).WithType(yotto.ErrProcess).Build()
		cur, dbErr := s.db.GetCacheEntry(ctx, src.Hash, models.CacheKindTranscode, p.Variant)
		if dbErr != nil {
			return 0, dbErr
		}
		// a failed re-transcode keeps a usable file
		if cur != nil && cur.Path != nil && models.ParseTranscodeMeta(cur.Meta).Sig == p.Sig {
			return 0, err
		}
		if dbErr := s.db.UpsertCacheEntry(ctx, models.CacheEntry{
			Hash: src.Hash, Kind: models.CacheKindTranscode, Variant: p.Variant,
			Meta: new(string(meta)), Error: new(ErrorText(err)), CreatedAt: s.now(),
		}); dbErr != nil {
			return 0, dbErr
		}
		return 0, err
	}

	fi, err := os.Stat(tmp)
	if err != nil || fi.Size() == 0 {
		return 0, exerr.New(yotto.ErrProcess, "ffmpeg wrote no transcode").Build()
	}

	s.transcodeMu.Lock()
	defer s.transcodeMu.Unlock()
	if items, err = s.cacheItems(ctx, p); err != nil {
		return 0, err
	}
	victims, ok := planEviction(items, fi.Size(), limit, src.MTime, src.Hash)
	if !ok {
		lg.Warnf("Transcode verworfen, passt nicht in den Cache (%s): %s", fmtBytes(fi.Size()), src.Title)
		return 0, errCacheFull
	}
	for _, v := range victims {
		if err := s.deleteTranscode(ctx, v.Hash, v.Variant, &v.Path); err != nil {
			return 0, err
		}
		lg.Logf("Transcode verdrängt (zuletzt genutzt %s): %s", v.Recency.Format("2006-01-02"), v.Path)
	}
	if err := os.Rename(tmp, s.absCache(rel)); err != nil {
		return 0, exerr.Wrap(err, "failed to move transcode into the cache").WithType(yotto.ErrFilesystem).Build()
	}
	if err := s.db.UpsertCacheEntry(ctx, models.CacheEntry{
		Hash: src.Hash, Kind: models.CacheKindTranscode, Variant: p.Variant, Path: new(rel), Size: fi.Size(),
		Meta: new(string(meta)), CreatedAt: s.now(),
	}); err != nil {
		return 0, err
	}
	// other profiles of this file are outdated now; a legacy file stays only while it is the sole transcode
	entries, err := s.db.ListCacheEntries(ctx, src.Hash)
	if err != nil {
		return 0, err
	}
	for _, e := range entries {
		if e.Kind == models.CacheKindTranscode && e.Variant != p.Variant {
			if err := s.deleteTranscode(ctx, e.Hash, e.Variant, e.Path); err != nil {
				return 0, err
			}
		}
	}

	lg.Logf("Transcode: %s (%s, %s)", src.Title, fmtBytes(fi.Size()), fmtDur(time.Since(start)))
	b.Add(events.Entry{
		Type:       models.EventTranscodeCached,
		Text:       "Transcode cached: " + src.Title,
		PlaylistID: new(string(src.PlaylistID)),
		VideoID:    new(string(src.ID)),
		Details:    map[string]any{"id": src.ID, "title": src.Title, "profile": p.Variant, "size": fi.Size()},
	})
	return fi.Size(), nil
}

// sourceChanged reports whether the video is gone or its file is no longer the hashed one (call under the content lock).
func (s *Service) sourceChanged(ctx context.Context, src Source) (bool, error) {
	v, err := s.db.GetVideo(ctx, src.ID)
	if err != nil {
		return false, err
	}
	return v == nil || v.MissingSince != nil || v.CacheHash() != src.Hash, nil
}

// cacheItems lists the transcode files that count against the limit.
func (s *Service) cacheItems(ctx context.Context, p TranscodeProfile) ([]cacheItem, error) {
	rows, err := s.db.ListTranscodeCache(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]cacheItem, 0, len(rows))
	for _, r := range rows {
		if r.Path != nil {
			items = append(items, cacheItem{Hash: r.Hash, Variant: r.Variant, Path: *r.Path, Size: r.Size, Recency: recency(r)})
		}
	}
	return items, nil
}

// tail keeps the last n lines of a process output; listeners may still call add while it is read.
type tail struct {
	mu    sync.Mutex
	n     int
	lines []string
}

func newTail(n int) *tail { return &tail{n: n} }

func (t *tail) add(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lines = append(t.lines, line)
	if len(t.lines) > t.n {
		t.lines = t.lines[len(t.lines)-t.n:]
	}
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.Join(t.lines, " · ")
}
