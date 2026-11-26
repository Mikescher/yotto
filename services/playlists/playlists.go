// Package playlists creates, changes and deletes playlists and their module configuration.
package playlists

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/apisync"
	"yotto/services/events"
	"yotto/services/jobs"
	"yotto/services/ordersync"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const MaxRecursionDepth = 10

// ScheduleStore keeps module schedules (jobs.Service).
type ScheduleStore interface {
	Schedule(ctx context.Context, key string) (*models.Schedule, error)
	SetSchedule(ctx context.Context, sc models.Schedule) error
}

type Service struct {
	db     *db.Database
	events *events.Service
	// Schedules stores the API-sync schedule; nil leaves schedules alone (tests).
	Schedules ScheduleStore
}

func New(d *db.Database, ev *events.Service) *Service {
	return &Service{db: d, events: ev}
}

// Input is everything an admin edits on a playlist; Library is the library module (always stored, Enabled switches it).
// Order is the order module, APISync the API-sync module with its schedule APISyncCron ("" = default); nil keeps
// the stored one.
type Input struct {
	Name              string
	Group             string
	YoutubePlaylistID string
	Enabled           bool
	Library           models.PlaylistLibrary
	Order             *models.PlaylistOrder
	APISync           *models.PlaylistAPISync
	APISyncCron       string
}

func validationErr(msg string) error {
	return exerr.New(yotto.ErrValidation, msg).Build()
}

var rexYTPlaylistID = regexp.MustCompile(`^[A-Za-z0-9_-]{2,64}$`)

// ParseYoutubePlaylistID accepts a bare playlist id or any YouTube URL with a list= parameter.
func ParseYoutubePlaylistID(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", true
	}
	if strings.Contains(v, "/") || strings.Contains(v, "?") {
		u, err := url.Parse(v)
		if err != nil {
			return "", false
		}
		v = u.Query().Get("list")
	}
	return v, rexYTPlaylistID.MatchString(v)
}

func (s *Service) normalize(ctx context.Context, in *Input, self *models.PlaylistID) error {
	in.Name = strings.TrimSpace(in.Name)
	in.Group = strings.Trim(strings.TrimSpace(in.Group), "/")
	if in.Name == "" {
		return validationErr("Name fehlt.")
	}
	if strings.Contains(in.Name, "/") {
		return validationErr("Der Name darf keinen „/“ enthalten; die Gruppe steht im eigenen Feld.")
	}
	ytid, ok := ParseYoutubePlaylistID(in.YoutubePlaylistID)
	if !ok {
		return validationErr("YouTube-Playlist: weder Playlist-ID noch Link mit list=-Parameter.")
	}
	in.YoutubePlaylistID = ytid

	other, err := s.db.GetPlaylistByName(ctx, in.Group, in.Name)
	if err != nil {
		return err
	}
	if other != nil && (self == nil || other.ID != *self) {
		return validationErr("Es gibt bereits eine Playlist mit diesem Namen in dieser Gruppe.")
	}

	l := &in.Library
	l.Path = strings.TrimSpace(l.Path)
	if l.Path != "" {
		l.Path = filepath.Clean(l.Path)
	}
	if l.Enabled && !filepath.IsAbs(l.Path) {
		return validationErr("Bibliothek: Ordner muss ein absoluter Pfad sein.")
	}
	if !l.DefaultView.Valid() || !l.DefaultSort.Valid() || !l.DefaultWidth.Valid() || !l.DefaultPlayMode.Valid() {
		return validationErr("Bibliothek: ungültiger Standardwert.")
	}
	if l.RecursionDepth < 0 || l.RecursionDepth > MaxRecursionDepth {
		return validationErr(fmt.Sprintf("Bibliothek: Rekursionstiefe muss zwischen 0 und %d liegen.", MaxRecursionDepth))
	}
	l.FileFilter = strings.TrimSpace(l.FileFilter)
	if l.FileFilter == "" {
		l.FileFilter = "*"
	}
	if strings.ContainsAny(l.FileFilter, "/\\") {
		return validationErr("Bibliothek: Dateifilter gilt nur für Dateinamen, ohne „/“.")
	}

	if a := in.APISync; a != nil {
		if err := apisync.Validate(ctx, s.db, a, in.YoutubePlaylistID); err != nil {
			return err
		}
		in.APISyncCron = strings.TrimSpace(in.APISyncCron)
		if in.APISyncCron == "" {
			in.APISyncCron = apisync.DefaultCron
		}
		if _, err := jobs.ParseCron(in.APISyncCron); err != nil {
			return validationErr("API-Sync: " + exerr.FromError(err).Message)
		}
	}

	if o := in.Order; o != nil {
		o.Filename = strings.TrimSpace(o.Filename)
		if o.Enabled || o.Filename != "" {
			if err := ordersync.ValidateFilename(o.Filename); err != nil {
				return err
			}
		}
		if o.Filename != "" {
			all, err := s.db.ListPlaylistOrders(ctx)
			if err != nil {
				return err
			}
			for _, other := range all {
				if other.Filename == o.Filename && (self == nil || other.PlaylistID != *self) {
					return validationErr("Order: „" + o.Filename + "“ gehört schon zu einer anderen Playlist.")
				}
			}
		}
	}
	return nil
}

func optStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (s *Service) Create(ctx context.Context, in Input, actor *models.AccountID) (*models.Playlist, error) {
	if err := s.normalize(ctx, &in, nil); err != nil {
		return nil, err
	}
	sort, err := s.db.NextPlaylistSort(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	p := models.Playlist{
		ID:                models.NewPlaylistID(),
		Name:              in.Name,
		Group:             in.Group,
		Sort:              sort,
		YoutubePlaylistID: optStr(in.YoutubePlaylistID),
		Enabled:           in.Enabled,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	lib := in.Library
	lib.PlaylistID = p.ID
	lib.UpdatedAt = now
	lib.LastScanAt, lib.LastScanMS, lib.LastScanError = nil, nil, nil

	if err := s.db.CreatePlaylist(ctx, p, &lib); err != nil {
		return nil, err
	}
	details := map[string]any{"name": p.Name, "group": p.Group, "library": libraryFields(lib)}
	if in.Order != nil {
		o := *in.Order
		o.PlaylistID, o.UpdatedAt = p.ID, now
		if err := s.db.SavePlaylistOrderConfig(ctx, o); err != nil {
			return nil, err
		}
		details["order"] = orderFields(o)
	}
	if in.APISync != nil {
		if err := s.saveAPISync(ctx, p.ID, *in.APISync, in.APISyncCron, now); err != nil {
			return nil, err
		}
		details["apisync"] = apisyncFields(*in.APISync, in.APISyncCron)
	}
	if err := s.events.Write(ctx, events.Entry{
		Type:       models.EventPlaylistCreated,
		Text:       "Playlist '" + p.FullName() + "' created",
		PlaylistID: new(string(p.ID)),
		AccountID:  actor,
		Details:    details,
	}); err != nil {
		return nil, err
	}
	return &p, nil
}

// Update stores the changes and writes an event listing the changed fields; no change, no event.
func (s *Service) Update(ctx context.Context, id models.PlaylistID, in Input, actor *models.AccountID) (*models.Playlist, []string, error) {
	p, err := s.db.GetPlaylist(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if p == nil {
		return nil, nil, exerr.New(yotto.ErrEntityNotFound, "playlist not found").Str("id", string(id)).Build()
	}
	if err := s.normalize(ctx, &in, &id); err != nil {
		return nil, nil, err
	}
	oldLib, err := s.db.GetPlaylistLibrary(ctx, id)
	if err != nil {
		return nil, nil, err
	}

	changes := map[string][2]any{}
	diff := func(field string, oldV, newV any) {
		if fmt.Sprint(oldV) != fmt.Sprint(newV) {
			changes[field] = [2]any{oldV, newV}
		}
	}
	diff("name", p.Name, in.Name)
	diff("group", p.Group, in.Group)
	diff("youtube_playlist_id", derefStr(p.YoutubePlaylistID), in.YoutubePlaylistID)
	diff("enabled", p.Enabled, in.Enabled)

	newLibFields := libraryFields(in.Library)
	if oldLib == nil {
		changes["library"] = [2]any{nil, newLibFields}
	} else {
		oldLibFields := libraryFields(*oldLib)
		for _, k := range libraryFieldOrder {
			diff("library."+k, oldLibFields[k], newLibFields[k])
		}
	}
	if in.Order != nil {
		oldOrder, err := s.db.GetPlaylistOrder(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		oldFields := orderFields(models.PlaylistOrder{})
		if oldOrder != nil {
			oldFields = orderFields(*oldOrder)
		}
		newFields := orderFields(*in.Order)
		for _, k := range orderFieldOrder {
			diff("order."+k, oldFields[k], newFields[k])
		}
	}
	if in.APISync != nil {
		oldA, err := s.db.GetPlaylistAPISync(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		oldFields := apisyncFields(models.NewPlaylistAPISync(id), apisync.DefaultCron)
		if oldA != nil {
			cron, err := s.storedCron(ctx, id)
			if err != nil {
				return nil, nil, err
			}
			oldFields = apisyncFields(*oldA, cron)
		}
		newFields := apisyncFields(*in.APISync, in.APISyncCron)
		for _, k := range apisyncFieldOrder {
			diff("apisync."+k, oldFields[k], newFields[k])
		}
	}
	if len(changes) == 0 {
		return p, nil, nil
	}

	now := time.Now()
	p.Name = in.Name
	p.Group = in.Group
	p.YoutubePlaylistID = optStr(in.YoutubePlaylistID)
	p.Enabled = in.Enabled
	p.UpdatedAt = now
	if err := s.db.UpdatePlaylist(ctx, *p); err != nil {
		return nil, nil, err
	}
	lib := in.Library
	lib.PlaylistID = id
	lib.UpdatedAt = now
	if err := s.db.SavePlaylistLibrary(ctx, lib); err != nil {
		return nil, nil, err
	}
	if in.Order != nil {
		o := *in.Order
		o.PlaylistID, o.UpdatedAt = id, now
		if err := s.db.SavePlaylistOrderConfig(ctx, o); err != nil {
			return nil, nil, err
		}
	}
	if in.APISync != nil {
		if err := s.saveAPISync(ctx, id, *in.APISync, in.APISyncCron, now); err != nil {
			return nil, nil, err
		}
	}

	fields := make([]string, 0, len(changes))
	order := append([]string{"name", "group", "youtube_playlist_id", "enabled", "library"}, prefixed("library.", libraryFieldOrder)...)
	order = append(order, prefixed("order.", orderFieldOrder)...)
	for _, k := range append(order, prefixed("apisync.", apisyncFieldOrder)...) {
		if _, ok := changes[k]; ok {
			fields = append(fields, k)
		}
	}
	if err := s.events.Write(ctx, events.Entry{
		Type:       models.EventPlaylistUpdated,
		Text:       "Playlist '" + p.FullName() + "' changed: " + strings.Join(fields, ", "),
		PlaylistID: new(string(p.ID)),
		AccountID:  actor,
		Details:    changes,
	}); err != nil {
		return nil, nil, err
	}
	return p, fields, nil
}

func (s *Service) Delete(ctx context.Context, id models.PlaylistID, actor *models.AccountID) error {
	p, err := s.db.GetPlaylist(ctx, id)
	if err != nil {
		return err
	}
	if p == nil {
		return exerr.New(yotto.ErrEntityNotFound, "playlist not found").Str("id", string(id)).Build()
	}
	if err := s.db.DeletePlaylist(ctx, id); err != nil {
		return err
	}
	return s.events.Write(ctx, events.Entry{
		Type:       models.EventPlaylistDeleted,
		Text:       "Playlist '" + p.FullName() + "' deleted",
		PlaylistID: new(string(p.ID)),
		AccountID:  actor,
	})
}

// Move shifts the playlist one position up (dir < 0) or down (dir > 0) in the manual order.
func (s *Service) Move(ctx context.Context, id models.PlaylistID, dir int, actor *models.AccountID) error {
	p, err := s.db.GetPlaylist(ctx, id)
	if err != nil {
		return err
	}
	if p == nil {
		return exerr.New(yotto.ErrEntityNotFound, "playlist not found").Str("id", string(id)).Build()
	}
	if err := s.db.MovePlaylist(ctx, id, dir); err != nil {
		return err
	}
	word := "down"
	if dir < 0 {
		word = "up"
	}
	return s.events.Write(ctx, events.Entry{
		Type:       models.EventPlaylistUpdated,
		Text:       "Playlist '" + p.FullName() + "' moved " + word,
		PlaylistID: new(string(p.ID)),
		AccountID:  actor,
		Details:    map[string]any{"move": dir},
	})
}

var libraryFieldOrder = []string{
	"enabled", "path", "default_view", "default_sort", "default_width", "default_play_mode", "title_from_filename",
	"recursion_depth", "file_filter", "pregen_thumbs", "pregen_previews", "pregen_transcodes",
}

func libraryFields(l models.PlaylistLibrary) map[string]any {
	return map[string]any{
		"enabled":             l.Enabled,
		"path":                l.Path,
		"default_view":        l.DefaultView,
		"default_sort":        l.DefaultSort,
		"default_width":       l.DefaultWidth,
		"default_play_mode":   l.DefaultPlayMode,
		"title_from_filename": l.TitleFromFilename,
		"recursion_depth":     l.RecursionDepth,
		"file_filter":         l.FileFilter,
		"pregen_thumbs":       l.PregenThumbs,
		"pregen_previews":     l.PregenPreviews,
		"pregen_transcodes":   l.PregenTranscodes,
	}
}

var orderFieldOrder = []string{"enabled", "filename"}

func orderFields(o models.PlaylistOrder) map[string]any {
	return map[string]any{"enabled": o.Enabled, "filename": o.Filename}
}

var apisyncFieldOrder = []string{"enabled", "connection", "cron", "reverse_order", "notify", "dry_run", "tvc_enabled", "tvc_connection", "tvc_folder"}

func apisyncFields(a models.PlaylistAPISync, cron string) map[string]any {
	return map[string]any{
		"enabled": a.Enabled, "connection": derefConn(a.ConnectionID), "cron": cron, "reverse_order": a.ReverseOrder,
		"notify": a.Notify, "dry_run": a.DryRun, "tvc_enabled": a.TVCEnabled, "tvc_connection": derefConn(a.TVCConnectionID),
		"tvc_folder": a.TVCFolder,
	}
}

func derefConn(id *models.ConnectionID) string {
	if id == nil {
		return ""
	}
	return string(*id)
}

// storedCron is the cron of the playlist's sync schedule, the default if there is none.
func (s *Service) storedCron(ctx context.Context, pid models.PlaylistID) (string, error) {
	if s.Schedules == nil {
		return apisync.DefaultCron, nil
	}
	sc, err := s.Schedules.Schedule(ctx, models.APISyncScheduleKey(pid))
	if err != nil || sc == nil {
		return apisync.DefaultCron, err
	}
	return sc.Cron, nil
}

// saveAPISync stores the module and its schedule (enabled with the module); a never enabled module gets none.
func (s *Service) saveAPISync(ctx context.Context, pid models.PlaylistID, a models.PlaylistAPISync, cron string, now time.Time) error {
	a.PlaylistID, a.UpdatedAt = pid, now
	if err := s.db.SavePlaylistAPISyncConfig(ctx, a); err != nil {
		return err
	}
	if s.Schedules == nil {
		return nil
	}
	cur, err := s.Schedules.Schedule(ctx, models.APISyncScheduleKey(pid))
	if err != nil {
		return err
	}
	if cur == nil && !a.Enabled {
		return nil
	}
	return s.Schedules.SetSchedule(ctx, apisync.ScheduleFor(pid, cron, a.Enabled))
}

func prefixed(p string, vals []string) []string {
	res := make([]string, len(vals))
	for i, v := range vals {
		res[i] = p + v
	}
	return res
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
