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
	"yotto/services/download"
	"yotto/services/events"
	"yotto/services/jobs"
	"yotto/services/ordersync"
	"yotto/services/thumbexport"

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
	// ReservedDirs are yotto's own folders (data, cache); download tasks must not write there.
	ReservedDirs []string
}

func New(d *db.Database, ev *events.Service) *Service {
	return &Service{db: d, events: ev}
}

// Input is everything an admin edits on a playlist; Library is the library module (always stored, Enabled switches it).
// Order is the order module, APISync the API-sync module with its schedule APISyncCron ("" = default), Download
// the download module with its tasks, ThumbExport the thumbnail-export module; nil keeps the stored one.
type Input struct {
	Name              string
	Group             string
	YoutubePlaylistID string
	Enabled           bool
	Unlisted          bool
	Library           models.PlaylistLibrary
	Order             *models.PlaylistOrder
	APISync           *models.PlaylistAPISync
	APISyncCron       string
	Download          *download.Input
	ThumbExport       *models.PlaylistThumbExport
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

	if dl := in.Download; dl != nil {
		libs, err := s.libraryPaths(ctx, self, l)
		if err != nil {
			return err
		}
		if err := download.Validate(ctx, s.db, dl, in.YoutubePlaylistID, download.Scope{Playlist: self, LibraryPaths: libs, ReservedDirs: s.ReservedDirs}); err != nil {
			return err
		}
	}

	if te := in.ThumbExport; te != nil {
		if err := thumbexport.Validate(ctx, s.db, te, s.ReservedDirs); err != nil {
			return err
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
		Unlisted:          in.Unlisted,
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
	if in.Download != nil {
		if err := s.saveDownload(ctx, p.ID, in.Download, now); err != nil {
			return nil, err
		}
		f, err := s.downloadFields(ctx, *in.Download)
		if err != nil {
			return nil, err
		}
		details["download"] = f
	}
	if in.ThumbExport != nil {
		te := *in.ThumbExport
		te.PlaylistID, te.UpdatedAt = p.ID, now
		if err := s.db.SavePlaylistThumbExport(ctx, te); err != nil {
			return nil, err
		}
		f, err := s.thumbexportFields(ctx, te)
		if err != nil {
			return nil, err
		}
		details["thumbexport"] = f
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
	diff("unlisted", p.Unlisted, in.Unlisted)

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
	if in.Download != nil {
		oldIn, err := s.loadDownload(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		oldFields, err := s.downloadFields(ctx, oldIn)
		if err != nil {
			return nil, nil, err
		}
		newFields, err := s.downloadFields(ctx, *in.Download)
		if err != nil {
			return nil, nil, err
		}
		for _, k := range downloadFieldOrder {
			diff("download."+k, oldFields[k], newFields[k])
		}
	}
	if in.ThumbExport != nil {
		old, err := s.db.GetPlaylistThumbExport(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		if old == nil {
			old = new(models.NewPlaylistThumbExport(id))
		}
		oldFields, err := s.thumbexportFields(ctx, *old)
		if err != nil {
			return nil, nil, err
		}
		newFields, err := s.thumbexportFields(ctx, *in.ThumbExport)
		if err != nil {
			return nil, nil, err
		}
		for _, k := range thumbexportFieldOrder {
			diff("thumbexport."+k, oldFields[k], newFields[k])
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
	p.Unlisted = in.Unlisted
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
	if in.Download != nil {
		if err := s.saveDownload(ctx, id, in.Download, now); err != nil {
			return nil, nil, err
		}
	}
	if in.ThumbExport != nil {
		te := *in.ThumbExport
		te.PlaylistID, te.UpdatedAt = id, now
		if err := s.db.SavePlaylistThumbExport(ctx, te); err != nil {
			return nil, nil, err
		}
	}

	fields := make([]string, 0, len(changes))
	order := append([]string{"name", "group", "youtube_playlist_id", "enabled", "unlisted", "library"}, prefixed("library.", libraryFieldOrder)...)
	order = append(order, prefixed("order.", orderFieldOrder)...)
	order = append(order, prefixed("apisync.", apisyncFieldOrder)...)
	order = append(order, prefixed("download.", downloadFieldOrder)...)
	for _, k := range append(order, prefixed("thumbexport.", thumbexportFieldOrder)...) {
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

var apisyncFieldOrder = []string{"enabled", "connection", "account", "cron", "reverse_order", "notify", "notify_verified", "dry_run", "tvc_enabled", "tvc_connection", "tvc_folder"}

func apisyncFields(a models.PlaylistAPISync, cron string) map[string]any {
	return map[string]any{
		"enabled": a.Enabled, "connection": derefConn(a.ConnectionID), "account": derefConn(a.AccountConnectionID), "cron": cron, "reverse_order": a.ReverseOrder,
		"notify": a.Notify, "notify_verified": a.NotifyVerified, "dry_run": a.DryRun, "tvc_enabled": a.TVCEnabled, "tvc_connection": derefConn(a.TVCConnectionID),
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

var downloadFieldOrder = []string{"enabled", "cron", "notify", "dry_run", "dedup", "tasks"}

func (s *Service) downloadFields(ctx context.Context, in download.Input) (map[string]any, error) {
	presets, err := s.db.ListPresets(ctx)
	if err != nil {
		return nil, err
	}
	presetNames := map[models.PresetID]string{}
	for _, p := range presets {
		presetNames[p.ID] = p.Name
	}
	conns, err := s.db.ListConnections(ctx)
	if err != nil {
		return nil, err
	}
	connNames := map[models.ConnectionID]string{}
	for _, c := range conns {
		connNames[c.ID] = c.Name
	}
	tasks := make([]string, len(in.Tasks))
	for i, t := range in.Tasks {
		tasks[i] = download.TaskSummary(t, presetNames[t.PresetID], connNames)
	}
	c := in.Config
	dedup := "off"
	if c.DedupEnabled {
		dedup = "on"
	}
	dedup += fmt.Sprintf(", %s, %.0f %%", c.DedupScope, c.DedupThreshold*100)
	if c.DedupConnectionID != nil {
		dedup += ", " + connNames[*c.DedupConnectionID]
	}
	if c.DedupDryRun {
		dedup += ", dry run"
	}
	return map[string]any{
		"enabled": c.Enabled, "cron": in.Cron, "notify": c.Notify, "dry_run": c.DryRun, "dedup": dedup, "tasks": tasks,
	}, nil
}

// loadDownload is the stored download module (defaults if it was never configured).
func (s *Service) loadDownload(ctx context.Context, pid models.PlaylistID) (download.Input, error) {
	res := download.Input{Config: models.NewPlaylistDownload(pid), Cron: download.DefaultCron}
	m, err := s.db.GetPlaylistDownload(ctx, pid)
	if err != nil {
		return res, err
	}
	if m != nil {
		res.Config = *m
	}
	if s.Schedules != nil {
		sc, err := s.Schedules.Schedule(ctx, models.DownloadScheduleKey(pid))
		if err != nil {
			return res, err
		}
		if sc != nil {
			res.Cron = sc.Cron
		}
	}
	if res.Tasks, err = s.db.ListDownloadTasks(ctx, &pid); err != nil {
		return res, err
	}
	return res, nil
}

// saveDownload stores the module, its tasks (new ones get an id) and its schedule (enabled with the module; a never
// enabled module gets none).
func (s *Service) saveDownload(ctx context.Context, pid models.PlaylistID, in *download.Input, now time.Time) error {
	cfg := in.Config
	cfg.PlaylistID, cfg.UpdatedAt = pid, now
	for i := range in.Tasks {
		t := &in.Tasks[i]
		if t.ID == "" {
			t.ID = models.NewDownloadTaskID()
			t.CreatedAt = now
		}
		t.PlaylistID, t.UpdatedAt = pid, now
	}
	if err := s.db.SavePlaylistDownload(ctx, cfg, in.Tasks); err != nil {
		return err
	}
	if s.Schedules == nil {
		return nil
	}
	cur, err := s.Schedules.Schedule(ctx, models.DownloadScheduleKey(pid))
	if err != nil {
		return err
	}
	if cur == nil && !cfg.Enabled {
		return nil
	}
	return s.Schedules.SetSchedule(ctx, download.ScheduleFor(pid, in.Cron, cfg.Enabled))
}

// libraryPaths are the library folders of all playlists, with lib in place of the stored one of self.
func (s *Service) libraryPaths(ctx context.Context, self *models.PlaylistID, lib *models.PlaylistLibrary) ([]string, error) {
	libs, err := s.db.ListPlaylistLibraries(ctx)
	if err != nil {
		return nil, err
	}
	var res []string
	for _, l := range libs {
		if self != nil && l.PlaylistID == *self {
			continue
		}
		res = append(res, l.Path)
	}
	if lib != nil && lib.Path != "" {
		res = append(res, lib.Path)
	}
	return res, nil
}

// LoadInput is the stored state of a playlist as Update takes it.
func (s *Service) LoadInput(ctx context.Context, id models.PlaylistID) (Input, error) {
	p, err := s.db.GetPlaylist(ctx, id)
	if err != nil {
		return Input{}, err
	}
	if p == nil {
		return Input{}, exerr.New(yotto.ErrEntityNotFound, "playlist not found").Str("id", string(id)).Build()
	}
	in := Input{Name: p.Name, Group: p.Group, YoutubePlaylistID: derefStr(p.YoutubePlaylistID), Enabled: p.Enabled, Unlisted: p.Unlisted}
	lib, err := s.db.GetPlaylistLibrary(ctx, id)
	if err != nil {
		return Input{}, err
	}
	if lib != nil {
		in.Library = *lib
	} else {
		in.Library = models.NewPlaylistLibrary(id)
		in.Library.Enabled = false
	}
	ord, err := s.db.GetPlaylistOrder(ctx, id)
	if err != nil {
		return Input{}, err
	}
	if ord != nil {
		in.Order = ord
	}
	api, err := s.db.GetPlaylistAPISync(ctx, id)
	if err != nil {
		return Input{}, err
	}
	if api != nil {
		in.APISync = api
		if in.APISyncCron, err = s.storedCron(ctx, id); err != nil {
			return Input{}, err
		}
	}
	dl, err := s.loadDownload(ctx, id)
	if err != nil {
		return Input{}, err
	}
	in.Download = &dl
	te, err := s.db.GetPlaylistThumbExport(ctx, id)
	if err != nil {
		return Input{}, err
	}
	if te == nil {
		te = new(models.NewPlaylistThumbExport(id))
	}
	in.ThumbExport = te
	return in, nil
}

var thumbexportFieldOrder = []string{"enabled", "target", "format", "mode"}

func (s *Service) thumbexportFields(ctx context.Context, e models.PlaylistThumbExport) (map[string]any, error) {
	target := e.TargetPath
	if e.ConnectionID != nil {
		c, err := s.db.GetConnection(ctx, *e.ConnectionID)
		if err != nil {
			return nil, err
		}
		name := string(*e.ConnectionID)
		if c != nil {
			name = c.Name
		}
		target = name + ":" + e.TargetPath
	}
	return map[string]any{"enabled": e.Enabled, "target": target, "format": e.Format, "mode": e.Mode}, nil
}
