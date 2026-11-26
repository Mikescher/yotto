// Package thumbexport is the thumbnail-export module of a playlist: for videos without thumbnail file it writes the
// thumbnail yotto generated as <basename>.png (or .jpg) into a local folder or a WebDAV folder, at the video's path
// relative to the library folder. It is the only place where yotto writes into a library.
package thumbexport

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/connections"
	"yotto/services/download"
	"yotto/services/httpx"
	"yotto/services/jobs"
	"yotto/services/library"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"github.com/rs/zerolog/log"
)

const (
	PoolExport   = "thumbexport"
	TypePlaylist = "thumbexport.playlist"
)

type PlaylistParams struct {
	PlaylistID models.PlaylistID `json:"playlist"`
}

func playlistKey(pid models.PlaylistID) string { return TypePlaylist + ":" + string(pid) }

type Config struct {
	// TmpDir holds the rendered images of a running job (<TmpDir>/thumbexport/<job>).
	TmpDir   string
	CacheDir string
	FFmpeg   string
	// WebDAVRetry zero value = the WebDAV client's default.
	WebDAVRetry httpx.Backoff
	// ReservedDirs are yotto's own folders (data, cache); a local target must stay outside.
	ReservedDirs []string
}

type Service struct {
	db      *db.Database
	jobs    *jobs.Service
	conns   *connections.Service
	library *library.Service
	conf    Config
	now     func() time.Time

	playlistJob *jobs.Type[PlaylistParams]
}

func New(d *db.Database, j *jobs.Service, conns *connections.Service, lib *library.Service, conf Config) *Service {
	if conf.FFmpeg == "" {
		conf.FFmpeg = "ffmpeg"
	}
	for _, p := range []*string{&conf.TmpDir, &conf.CacheDir} {
		if abs, err := filepath.Abs(*p); err == nil {
			*p = abs
		}
	}
	s := &Service{db: d, jobs: j, conns: conns, library: lib, conf: conf, now: time.Now}
	s.cleanTmp()
	j.RegisterPool(jobs.Pool{Name: PoolExport, Label: "Thumbnail-Export", DefaultParallelism: 1})
	s.playlistJob = jobs.Register(j, jobs.Definition[PlaylistParams]{
		Type:  TypePlaylist,
		Label: "Thumbnail-Export",
		Pool:  PoolExport,
		Describe: func(ctx context.Context, p PlaylistParams) (jobs.Meta, error) {
			pl, err := s.db.GetPlaylist(ctx, p.PlaylistID)
			if err != nil {
				return jobs.Meta{}, err
			}
			if pl == nil {
				return jobs.Meta{}, exerr.New(yotto.ErrEntityNotFound, "playlist not found").Str("playlist", string(p.PlaylistID)).Build()
			}
			return jobs.Meta{Key: playlistKey(p.PlaylistID), Title: pl.FullName(), PlaylistID: &p.PlaylistID}, nil
		},
		Run:          s.runPlaylist,
		ReportStatus: true,
	})
	conns.RegisterUsage(s.usages)
	return s
}

// EnqueueRun queues an export of the playlist's pending thumbnails (or returns the queued one).
func (s *Service) EnqueueRun(ctx context.Context, pid models.PlaylistID, o jobs.Options) (models.Job, error) {
	j, _, err := s.playlistJob.Enqueue(ctx, PlaylistParams{PlaylistID: pid}, o)
	return j, err
}

// AfterThumbs queues an export when the playlist's module runs automatically; the media jobs call it after they
// created thumbnails.
func (s *Service) AfterThumbs(ctx context.Context, r *jobs.Run, pid models.PlaylistID) error {
	m, err := s.db.GetPlaylistThumbExport(ctx, pid)
	if err != nil {
		return err
	}
	if m == nil || !m.Enabled || m.Mode != models.ThumbExportAuto {
		return nil
	}
	if _, err := s.EnqueueRun(ctx, pid, jobs.Options{Trigger: models.JobTriggerSystem, Parent: r}); err != nil {
		return err
	}
	r.Logf("Thumbnail-Export eingereiht")
	return nil
}

// Running reports whether an export of the playlist is queued or running.
func (s *Service) Running(ctx context.Context, pid models.PlaylistID) (bool, error) {
	active, err := s.jobs.ActiveKeys(ctx, TypePlaylist)
	if err != nil {
		return false, err
	}
	_, ok := active[playlistKey(pid)]
	return ok, nil
}

func (s *Service) tmpBase() string {
	return filepath.Join(s.conf.TmpDir, "thumbexport")
}

// cleanTmp removes what a killed process left in <TmpDir>/thumbexport; the folder belongs to this service alone.
func (s *Service) cleanTmp() {
	if s.conf.TmpDir == "" {
		return
	}
	des, err := os.ReadDir(s.tmpBase())
	if err != nil {
		return
	}
	for _, de := range des {
		if err := os.RemoveAll(filepath.Join(s.tmpBase(), de.Name())); err != nil {
			log.Warn().Err(err).Str("path", de.Name()).Msg("Failed to remove thumbexport temp leftover")
		}
	}
}

func validationErr(msg string) error {
	return exerr.New(yotto.ErrValidation, msg).Build()
}

// Validate normalises the module. An enabled module needs a target; a local target is an absolute folder outside
// yotto's own folders, a WebDAV target a folder below the connection's base folder. reserved are yotto's folders.
func Validate(ctx context.Context, d *db.Database, m *models.PlaylistThumbExport, reserved []string) error {
	if m.Format == "" {
		m.Format = models.ThumbExportPNG
	}
	if m.Mode == "" {
		m.Mode = models.ThumbExportManual
	}
	if !m.Format.Valid() {
		return validationErr("Thumbnail-Export: unbekanntes Format.")
	}
	if !m.Mode.Valid() {
		return validationErr("Thumbnail-Export: unbekannter Modus.")
	}
	if m.ConnectionID != nil && *m.ConnectionID == "" {
		m.ConnectionID = nil
	}
	m.TargetPath = strings.TrimSpace(m.TargetPath)
	if m.TargetPath == "" {
		if m.Enabled {
			return validationErr("Thumbnail-Export: Zielordner fehlt.")
		}
		return nil
	}
	if m.ConnectionID == nil {
		if !filepath.IsAbs(m.TargetPath) {
			return validationErr("Thumbnail-Export: lokaler Zielordner muss ein absoluter Pfad sein (im Container).")
		}
		m.TargetPath = filepath.Clean(m.TargetPath)
		return checkReserved(m.TargetPath, reserved)
	}
	c, err := d.GetConnection(ctx, *m.ConnectionID)
	if err != nil {
		return err
	}
	if c == nil || c.Type != models.ConnectionTypeWebDAV {
		return validationErr("Thumbnail-Export: Verbindung ist keine WebDAV-Verbindung.")
	}
	m.TargetPath = strings.Trim(strings.ReplaceAll(m.TargetPath, "\\", "/"), "/")
	for seg := range strings.SplitSeq(m.TargetPath, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return validationErr("Thumbnail-Export: Pfad ohne „.“-, „..“- oder leere Abschnitte, z. B. Videos/Youtube/Favorites.")
		}
	}
	return nil
}

func checkReserved(p string, reserved []string) error {
	for _, dir := range reserved {
		if dir != "" && download.PathWithin(p, dir) {
			return validationErr("Thumbnail-Export: Zielordner liegt in yottos eigenem Ordner " + filepath.Clean(dir) + ".")
		}
	}
	return nil
}

func (s *Service) usages(ctx context.Context) ([]connections.Usage, error) {
	mods, err := s.db.ListPlaylistThumbExports(ctx)
	if err != nil {
		return nil, err
	}
	var res []connections.Usage
	for _, m := range mods {
		if m.ConnectionID == nil {
			continue
		}
		pl, err := s.db.GetPlaylist(ctx, m.PlaylistID)
		if err != nil {
			return nil, err
		}
		if pl == nil {
			continue
		}
		res = append(res, connections.Usage{ConnectionID: *m.ConnectionID, Label: "Thumbnail-Export " + pl.FullName(), Href: href(m.PlaylistID)})
	}
	return res, nil
}

func href(pid models.PlaylistID) string {
	return "/admin/playlists/" + string(pid) + "#thumbexport"
}
