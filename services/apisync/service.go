// Package apisync syncs playlists with the YouTube Data API: it keeps the API state with its history in yt_items,
// notifies about videos really removed on YouTube (rule of the legacy tvc-youtube-playlists script), carries order
// changes over to the order lines and writes the TVC snapshots to WebDAV.
package apisync

import (
	"context"
	"encoding/json"
	"path"
	"strings"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/connections"
	"yotto/services/events"
	"yotto/services/jobs"
	"yotto/services/notify"
	"yotto/services/ordersync"
	"yotto/services/yttv"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const (
	PoolAPISync = "apisync"
	TypeSync    = "apisync.playlist"
	DefaultCron = "30 23 * * *"
)

type SyncParams struct {
	PlaylistID models.PlaylistID `json:"playlist"`
}

type Service struct {
	db     *db.Database
	events *events.Service
	jobs   *jobs.Service
	conns  *connections.Service
	notify *notify.Service
	order  *ordersync.Service
	now    func() time.Time

	syncJob *jobs.Type[SyncParams]
}

func New(d *db.Database, ev *events.Service, j *jobs.Service, conns *connections.Service, nt *notify.Service, order *ordersync.Service) *Service {
	s := &Service{db: d, events: ev, jobs: j, conns: conns, notify: nt, order: order, now: time.Now}
	s.registerJobs(j)
	conns.RegisterUsage(s.usages)
	return s
}

func (s *Service) registerJobs(j *jobs.Service) {
	j.RegisterPool(jobs.Pool{Name: PoolAPISync, Label: "API-Sync", DefaultParallelism: 1})
	s.syncJob = jobs.Register(j, jobs.Definition[SyncParams]{
		Type:  TypeSync,
		Label: "API-Sync",
		Pool:  PoolAPISync,
		Describe: func(ctx context.Context, p SyncParams) (jobs.Meta, error) {
			pl, err := s.db.GetPlaylist(ctx, p.PlaylistID)
			if err != nil {
				return jobs.Meta{}, err
			}
			if pl == nil {
				return jobs.Meta{}, exerr.New(yotto.ErrEntityNotFound, "playlist not found").Str("playlist", string(p.PlaylistID)).Build()
			}
			return jobs.Meta{Key: TypeSync + ":" + string(p.PlaylistID), Title: pl.FullName(), PlaylistID: &p.PlaylistID}, nil
		},
		Run:          s.runSync,
		ReportStatus: true,
	})
}

func (s *Service) EnqueueSync(ctx context.Context, pid models.PlaylistID, o jobs.Options) (models.Job, error) {
	j, _, err := s.syncJob.Enqueue(ctx, SyncParams{PlaylistID: pid}, o)
	return j, err
}

// ScheduleFor is the schedule of a playlist's sync.
func ScheduleFor(pid models.PlaylistID, cron string, enabled bool) models.Schedule {
	raw, _ := json.Marshal(SyncParams{PlaylistID: pid})
	return models.Schedule{Key: models.APISyncScheduleKey(pid), JobType: TypeSync, Params: string(raw), PlaylistID: &pid, Cron: cron, Enabled: enabled}
}

func validationErr(msg string) error {
	return exerr.New(yotto.ErrValidation, msg).Build()
}

// CleanFolder normalises a WebDAV folder below the connection's base folder: '/'-separated, no leading or trailing
// slash, no "." or ".." segments.
func CleanFolder(f string) (string, error) {
	f = strings.Trim(strings.TrimSpace(strings.ReplaceAll(f, "\\", "/")), "/")
	if f == "" {
		return "", validationErr("API-Sync: TVC-Ordner fehlt.")
	}
	for seg := range strings.SplitSeq(f, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", validationErr("API-Sync: TVC-Ordner ohne „.“-, „..“- oder leere Abschnitte, z. B. „Backup/TVC/yt_favorites.json“.")
		}
	}
	return f, nil
}

// Validate normalises the module configuration of a playlist with YouTube playlist ytID.
func Validate(ctx context.Context, d *db.Database, a *models.PlaylistAPISync, ytID string) error {
	if a.TVCEnabled || strings.TrimSpace(a.TVCFolder) != "" {
		f, err := CleanFolder(a.TVCFolder)
		if err != nil && a.TVCEnabled {
			return err
		}
		a.TVCFolder = f
	}
	check := func(id *models.ConnectionID, t models.ConnectionType, label string, required bool) error {
		if id == nil || *id == "" {
			if required {
				return validationErr("API-Sync: " + label + " fehlt.")
			}
			return nil
		}
		c, err := d.GetConnection(ctx, *id)
		if err != nil {
			return err
		}
		if c == nil || c.Type != t {
			return validationErr("API-Sync: " + label + " ist keine " + t.Description() + "-Verbindung.")
		}
		return nil
	}
	if a.ConnectionID != nil && *a.ConnectionID == "" {
		a.ConnectionID = nil
	}
	if a.AccountConnectionID != nil && *a.AccountConnectionID == "" {
		a.AccountConnectionID = nil
	}
	if a.TVCConnectionID != nil && *a.TVCConnectionID == "" {
		a.TVCConnectionID = nil
	}
	if err := check(a.ConnectionID, models.ConnectionTypeYouTube, "YouTube-Verbindung", a.Enabled); err != nil {
		return err
	}
	if err := check(a.AccountConnectionID, models.ConnectionTypeYouTubeAccount, "YouTube-Konto", a.Enabled && ytID == yttv.WatchLater); err != nil {
		return err
	}
	a.NotifyVerified = a.VerifiesRemovals()
	if err := check(a.TVCConnectionID, models.ConnectionTypeWebDAV, "WebDAV-Verbindung für TVC", a.Enabled && a.TVCEnabled); err != nil {
		return err
	}
	if a.Enabled && ytID == "" {
		return validationErr("API-Sync braucht eine YouTube-Playlist (Feld oben).")
	}
	return nil
}

// internalName is the playlist name of the legacy notifications: the TVC folder without ".json" (yt_favorites),
// else the playlist name.
func internalName(pl models.Playlist, cfg models.PlaylistAPISync) string {
	if cfg.TVCFolder != "" {
		return strings.TrimSuffix(path.Base(cfg.TVCFolder), ".json")
	}
	return pl.FullName()
}

func (s *Service) usages(ctx context.Context) ([]connections.Usage, error) {
	list, err := s.db.ListPlaylistAPISyncs(ctx)
	if err != nil {
		return nil, err
	}
	var res []connections.Usage
	for _, a := range list {
		pl, err := s.db.GetPlaylist(ctx, a.PlaylistID)
		if err != nil {
			return nil, err
		}
		if pl == nil {
			continue
		}
		href := "/admin/playlists/" + string(a.PlaylistID) + "#apisync"
		if a.ConnectionID != nil {
			res = append(res, connections.Usage{ConnectionID: *a.ConnectionID, Label: "API-Sync " + pl.FullName(), Href: href})
		}
		if a.AccountConnectionID != nil {
			res = append(res, connections.Usage{ConnectionID: *a.AccountConnectionID, Label: "API-Sync " + pl.FullName(), Href: href})
		}
		if a.TVCConnectionID != nil && a.TVCEnabled {
			res = append(res, connections.Usage{ConnectionID: *a.TVCConnectionID, Label: "TVC-Export " + pl.FullName(), Href: href})
		}
	}
	return res, nil
}

var pacific = func() *time.Location {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		return time.FixedZone("PST", -8*3600)
	}
	return loc
}()

// QuotaDay is the quota day of t: YouTube resets the daily quota at midnight Pacific time.
func QuotaDay(t time.Time) string {
	return t.In(pacific).Format(time.DateOnly)
}

// QuotaToday lists the units spent today per YouTube connection.
func (s *Service) QuotaToday(ctx context.Context) ([]db.APIQuota, error) {
	return s.db.ListAPIQuota(ctx, QuotaDay(s.now()))
}
