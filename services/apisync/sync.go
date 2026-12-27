package apisync

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"yotto"
	"yotto/models"
	"yotto/services/connections"
	"yotto/services/events"
	"yotto/services/jobs"
	"yotto/services/notify"
	"yotto/services/tvc"
	"yotto/services/webdav"
	"yotto/services/youtube"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const maxTVCBytes = 64 << 20

func (s *Service) runSync(ctx context.Context, r *jobs.Run, p SyncParams) error {
	pl, err := s.db.GetPlaylist(ctx, p.PlaylistID)
	if err != nil {
		return err
	}
	if pl == nil {
		return exerr.New(yotto.ErrEntityNotFound, "playlist not found").Str("playlist", string(p.PlaylistID)).Build()
	}
	cfg, err := s.db.GetPlaylistAPISync(ctx, p.PlaylistID)
	if err != nil {
		return err
	}
	if cfg == nil || !cfg.Enabled {
		return jobs.Skip("API-Sync ist für diese Playlist aus")
	}
	start := s.now()
	changed, err := s.sync(ctx, r, *pl, *cfg, start)
	var text *string
	if err != nil && !jobs.IsSkip(err) {
		text = new(jobs.ErrorText(err))
	}
	if serr := s.db.SetAPISyncResult(context.WithoutCancel(ctx), pl.ID, start, text, changed); serr != nil && err == nil {
		return serr
	}
	return err
}

func explain(t models.ConnectionType, err error) error {
	return exerr.Wrap(err, connections.Explain(t, err)).Build()
}

func (s *Service) sync(ctx context.Context, r *jobs.Run, pl models.Playlist, cfg models.PlaylistAPISync, start time.Time) (bool, error) {
	dry := r.DryRun(ctx) || cfg.DryRun
	if dry {
		r.Logf("Dry-Run: der Stand wird gespeichert, aber keine TVC-Datei geschrieben und keine Benachrichtigung gesendet")
	}
	if pl.YoutubePlaylistID == nil || *pl.YoutubePlaylistID == "" {
		return false, exerr.New(yotto.ErrConfig, "Die Playlist hat keine YouTube-Playlist-ID.").Build()
	}
	if cfg.ConnectionID == nil {
		return false, exerr.New(yotto.ErrConfig, "Keine YouTube-Verbindung gewählt.").Build()
	}
	ytID := *pl.YoutubePlaylistID

	yt, err := s.conns.YouTube(ctx, *cfg.ConnectionID)
	if err != nil {
		return false, err
	}
	defer func() {
		if err := s.db.AddAPIQuota(context.WithoutCancel(ctx), *cfg.ConnectionID, QuotaDay(start), yt.QuotaUsed()); err != nil {
			r.Warnf("Quota nicht gespeichert: %s", jobs.ErrorText(err))
		}
	}()

	old, err := s.db.ListYTItems(ctx, pl.ID)
	if err != nil {
		return false, err
	}
	var items []youtube.PlaylistItem
	if cfg.AccountConnectionID != nil {
		items, err = s.accountItems(ctx, r, yt, *cfg.AccountConnectionID, ytID, old)
	} else {
		r.Logf("YouTube-Playlist %s abrufen", ytID)
		if items, err = yt.PlaylistItems(ctx, ytID); err != nil {
			err = explain(models.ConnectionTypeYouTube, err)
		}
	}
	if err != nil {
		return false, err
	}
	r.Logf("%d Einträge gelesen (%d Quota-Einheiten)", len(items), yt.QuotaUsed())

	var folder *tvcFolder
	var tvcErr error
	if cfg.TVCEnabled {
		if folder, tvcErr = s.readTVC(ctx, r, cfg, dry); tvcErr != nil {
			r.Errorf("TVC-Ordner nicht lesbar: %s", jobs.ErrorText(tvcErr))
		}
	}

	if len(items) == 0 {
		if len(old) == 0 {
			return false, jobs.Skip("Die Playlist ist leer")
		}
		// the legacy script failed on an empty list as well; a glitch must not mark every video as removed
		return false, exerr.New(yotto.ErrExternal, "YouTube liefert die Playlist leer; der Stand wird nicht übernommen.").Build()
	}
	if len(old) == 0 && tvcErr != nil {
		// the latest TVC file is the baseline of the first sync; without it removals since the legacy script's last run
		// would be lost
		return false, tvcErr
	}
	if len(old) == 0 && folder != nil && folder.videos != nil {
		if old, err = s.seedFromTVC(ctx, r, pl.ID, folder); err != nil {
			return false, err
		}
	}

	if err := s.checkMarkers(ctx, r, yt, items); err != nil {
		return false, err
	}

	snap := Snapshot{At: start, Source: models.YTSourceAPI, Entries: make([]Entry, len(items))}
	for i, it := range items {
		e := Entry{VideoID: it.VideoID, Title: it.Title, ChannelID: it.ChannelID, ChannelTitle: it.ChannelTitle, PrivacyStatus: it.PrivacyStatus, PublishedAt: it.VideoPublishedAt}
		if !it.AddedAt.IsZero() {
			e.AddedAt = &it.AddedAt
		}
		snap.Entries[i] = e
	}
	d := computeDiff(pl.ID, old, snap)
	if cfg.VerifiesRemovals() {
		if err := s.verifyRemoved(ctx, r, yt, cfg, &d); err != nil {
			return false, err
		}
	}
	s.fillDetails(ctx, r, yt, &d, start)
	s.logDiff(r, d)

	if err := s.notifyRemoved(ctx, r, pl, cfg, d, dry); err != nil {
		return false, err
	}
	if err := s.db.SaveYTItems(ctx, pl.ID, d.items, d.titles, start, models.YTSourceAPI); err != nil {
		return false, err
	}
	if err := s.writeEvents(ctx, r, pl, d); err != nil {
		return false, err
	}

	if n, err := s.order.ApplyAPIOrder(ctx, pl.ID, displayOrder(d.Prev, cfg.ReverseOrder), displayOrder(d.Cur, cfg.ReverseOrder)); err != nil {
		return false, err
	} else if n > 0 {
		r.Logf("Reihenfolge: %d Zeilen der Order-Datei auf ihre YouTube-Position gesetzt", n)
		if err := s.order.PushIfEnabled(ctx, pl.ID, jobs.Options{Parent: r}); err != nil {
			return false, err
		}
	}

	result := fmt.Sprintf("%d Videos", len(d.Cur))
	if d.Initial {
		result += ", Ausgangsstand"
	} else {
		result += fmt.Sprintf(", +%d/−%d, %d Titel", len(d.Added), len(d.Removed), len(d.TitleChanged))
	}

	if cfg.TVCEnabled {
		if tvcErr != nil {
			r.SetResult(result)
			return true, tvcErr
		}
		file, err := s.writeTVC(ctx, r, pl, cfg, folder, old, items, d, start, dry)
		if err != nil {
			r.SetResult(result)
			return true, err
		}
		switch {
		case file == "":
			result += ", TVC unverändert"
		case dry:
			result += ", TVC " + file + " (Dry-Run)"
		default:
			result += ", TVC " + file
		}
	}
	r.SetResult(result)
	return d.Changed() || d.Initial, nil
}

// accountItems reads the playlist through a YouTube account. The list only has ids and possibly translated titles, so
// the metadata comes from videos.list; a video it does not know (e.g. an own private one) keeps its stored title.
func (s *Service) accountItems(ctx context.Context, r *jobs.Run, yt *youtube.Client, conn models.ConnectionID, ytID string, old []models.YTItem) ([]youtube.PlaylistItem, error) {
	r.Logf("YouTube-Playlist %s über das YouTube-Konto abrufen", ytID)
	acc, err := s.conns.YouTubeAccount(ctx, conn)
	if err != nil {
		return nil, err
	}
	list, err := acc.Playlist(ctx, ytID)
	if err != nil {
		return nil, explain(models.ConnectionTypeYouTubeAccount, err)
	}
	ids := make([]string, len(list))
	for i, it := range list {
		ids[i] = it.VideoID
	}
	vids, err := yt.Videos(ctx, ids)
	if err != nil {
		return nil, explain(models.ConnectionTypeYouTube, err)
	}
	byID := make(map[string]youtube.Video, len(vids))
	for _, v := range vids {
		byID[v.ID] = v
	}
	stored := make(map[string]models.YTItem, len(old))
	for _, it := range old {
		stored[it.VideoID] = it
	}
	res := make([]youtube.PlaylistItem, len(list))
	unknown := 0
	for i, it := range list {
		p := youtube.PlaylistItem{VideoID: it.VideoID, Position: i, Title: it.Title}
		if v, ok := byID[it.VideoID]; ok {
			p.ChannelID, p.ChannelTitle, p.PrivacyStatus = v.ChannelID, v.ChannelTitle, v.PrivacyStatus
			if strings.TrimSpace(v.Title) != "" {
				p.Title = v.Title
			}
			if !v.PublishedAt.IsZero() {
				p.VideoPublishedAt = &v.PublishedAt
			}
		} else {
			unknown++
			if o, ok := stored[it.VideoID]; ok {
				p.Title, p.ChannelID, p.ChannelTitle = o.Title, o.ChannelID, o.ChannelTitle
			}
		}
		res[i] = p
	}
	if unknown > 0 {
		r.Logf("%d Videos der Liste kennt videos.list nicht", unknown)
	}
	return res, nil
}

// displayOrder is the playlist order of ids listed by API position.
func displayOrder(ids []string, reverse bool) []string {
	if !reverse {
		return ids
	}
	res := slices.Clone(ids)
	slices.Reverse(res)
	return res
}

// checkMarkers asks videos.list about every entry playlistItems lists as "Deleted video" or "Private video". At times
// playlistItems shows that placeholder for whole pages of videos that are still public; an entry videos.list returns
// (and not as private) gets its real title back, so it is neither stored nor reported as removed.
func (s *Service) checkMarkers(ctx context.Context, r *jobs.Run, yt *youtube.Client, items []youtube.PlaylistItem) error {
	var ids []string
	for _, it := range items {
		if IsDeletionMarker(it.Title) {
			ids = append(ids, it.VideoID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	vids, err := yt.Videos(ctx, ids)
	if err != nil {
		return exerr.Wrap(explain(models.ConnectionTypeYouTube, err), "Gelöscht/privat gemeldete Videos nicht gegengeprüft; der Stand wird nicht übernommen.").Build()
	}
	alive := make(map[string]youtube.Video, len(vids))
	for _, v := range vids {
		if v.PrivacyStatus != "private" && strings.TrimSpace(v.Title) != "" {
			alive[v.ID] = v
		}
	}
	n := 0
	for i := range items {
		it := &items[i]
		v, ok := alive[it.VideoID]
		if !ok || !IsDeletionMarker(it.Title) {
			continue
		}
		r.Logf("[%s] laut playlistItems „%s“, laut videos.list verfügbar: „%s“", it.VideoID, it.Title, v.Title)
		it.Title = v.Title
		if it.ChannelID == "" && it.ChannelTitle == "" {
			it.ChannelID, it.ChannelTitle = v.ChannelID, v.ChannelTitle
		}
		if v.PrivacyStatus != "" {
			it.PrivacyStatus = v.PrivacyStatus
		}
		n++
	}
	if n > 0 {
		r.Warnf("%d von %d als gelöscht/privat gemeldeten Videos sind verfügbar; ihr echter Titel wird übernommen", n, len(ids))
	}
	return nil
}

// verifyRemoved asks videos.list about every video that left the playlist and marks those YouTube still has: someone
// took them off the list, they were not deleted.
func (s *Service) verifyRemoved(ctx context.Context, r *jobs.Run, yt *youtube.Client, cfg models.PlaylistAPISync, d *Diff) error {
	var ids []string
	for _, c := range d.Removed {
		if c.Reason == reasonRemoved {
			ids = append(ids, c.VideoID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	vids, err := yt.Videos(ctx, ids)
	if err != nil {
		return exerr.Wrap(explain(models.ConnectionTypeYouTube, err), "Verschwundene Videos nicht gegengeprüft; der Stand wird nicht übernommen.").Build()
	}
	alive := make(map[string]bool, len(vids))
	for _, v := range vids {
		alive[v.ID] = v.PrivacyStatus != "private"
	}
	if cfg.AccountConnectionID != nil {
		for _, it := range d.items {
			// never known to videos.list, e.g. an own private video: its absence says nothing
			if it.RemovedAt != nil && it.PrivacyStatus == "" {
				alive[it.VideoID] = true
			}
		}
	}
	n := 0
	for i := range d.Removed {
		c := &d.Removed[i]
		if c.Reason == reasonRemoved && alive[c.VideoID] {
			c.Available = true
			n++
		}
	}
	for i := range d.items {
		if d.items[i].RemovedAt != nil {
			d.items[i].RemovedAvailable = alive[d.items[i].VideoID]
		}
	}
	r.Logf("%d aus der Playlist verschwundene Videos geprüft, davon %d auf YouTube noch verfügbar", len(ids), n)
	return nil
}

func (s *Service) fillDetails(ctx context.Context, r *jobs.Run, yt *youtube.Client, d *Diff, at time.Time) {
	var ids []string
	for _, it := range d.items {
		if it.RemovedAt == nil && it.DetailsAt == nil && !IsDeletionMarker(it.Title) {
			ids = append(ids, it.VideoID)
		}
	}
	if len(ids) == 0 {
		return
	}
	vids, err := yt.Videos(ctx, ids)
	if err != nil {
		r.Warnf("Dauer der neuen Videos nicht abgerufen: %s", connections.Explain(models.ConnectionTypeYouTube, err))
		return
	}
	byID := make(map[string]youtube.Video, len(vids))
	for _, v := range vids {
		byID[v.ID] = v
	}
	asked := make(map[string]bool, len(ids))
	for _, id := range ids {
		asked[id] = true
	}
	for i := range d.items {
		it := &d.items[i]
		if !asked[it.VideoID] {
			continue
		}
		it.DetailsAt = &at
		if v, ok := byID[it.VideoID]; ok {
			if v.Duration > 0 {
				it.DurationMS = new(v.Duration.Milliseconds())
			}
			if !v.PublishedAt.IsZero() && it.PublishedAt == nil {
				it.PublishedAt = &v.PublishedAt
			}
		}
	}
	r.Logf("Details für %d Videos abgefragt (%d gefunden)", len(ids), len(vids))
}

func (s *Service) logDiff(r *jobs.Run, d Diff) {
	if d.Initial {
		r.Logf("Kein gespeicherter Stand: %d Videos als Ausgangsstand übernommen", len(d.Cur))
		return
	}
	for _, c := range d.Added {
		r.Logf("+ [%s] %s", c.VideoID, c.Title)
	}
	for _, c := range d.Removed {
		reason := c.Reason
		if c.Available {
			reason += ", auf YouTube noch verfügbar"
		}
		r.Logf("− [%s] %s (%s)", c.VideoID, c.Title, reason)
	}
	for _, c := range d.TitleChanged {
		r.Logf("~ [%s] %s → %s", c.VideoID, c.OldTitle, c.Title)
	}
	if len(d.Moved) > 0 {
		r.Logf("%d Videos auf YouTube verschoben", len(d.Moved))
	}
	if !d.Changed() {
		r.Logf("Keine Änderungen")
	}
}

// notifyRemoved queues one SCN per real removal before the state is stored: a failed store repeats the sync, and the
// notification id (playlist, video, last sighting) makes the repeated message a duplicate SCN drops. It sets Notified
// on the removals it reported.
func (s *Service) notifyRemoved(ctx context.Context, r *jobs.Run, pl models.Playlist, cfg models.PlaylistAPISync, d Diff, dry bool) error {
	if len(d.Removed) == 0 {
		return nil
	}
	if !cfg.Notify {
		r.Logf("Keine Benachrichtigung: im Modul ausgeschaltet")
		return nil
	}
	name := internalName(pl, cfg)
	ytID := ""
	if pl.YoutubePlaylistID != nil {
		ytID = *pl.YoutubePlaylistID
	}
	for i := range d.Removed {
		c := &d.Removed[i]
		// an entry that was already "Deleted video" has been reported when it became one
		if cfg.VerifiesRemovals() && (c.Available || (c.Reason == reasonRemoved && IsDeletionMarker(c.Title))) {
			continue
		}
		n := notify.Notification{
			Channel:    notify.ChannelTVC,
			Title:      "Removed video in '" + name + "': '" + c.Title + "'",
			Content:    "Playlist: [ " + ytID + " ] " + name + "\nVideo-ID: " + c.VideoID + "\nTitle:    " + c.Title,
			Key:        "apisync.removed|" + string(pl.ID) + "|" + c.VideoID + "|" + strconv.FormatInt(c.LastSeen.UnixMilli(), 10),
			PlaylistID: &pl.ID,
		}
		if dry {
			r.Logf("Dry-Run: würde benachrichtigen: %s", n.Title)
			continue
		}
		r.Logf("Benachrichtigung: %s", n.Title)
		if _, err := s.notify.Send(ctx, n, jobs.Options{Parent: r}); err != nil {
			return err
		}
		c.Notified = true
	}
	return nil
}

func (s *Service) writeEvents(ctx context.Context, r *jobs.Run, pl models.Playlist, d Diff) error {
	pid := new(string(pl.ID))
	if d.Initial {
		return s.events.Write(ctx, events.Entry{
			Type:       models.EventYTAdded,
			Text:       fmt.Sprintf("YouTube playlist read for the first time: %d videos", len(d.Cur)),
			PlaylistID: pid,
			Details:    map[string]any{"initial": true, "count": len(d.Cur)},
		})
	}
	local, err := s.db.VideosByYoutubeID(ctx, pl.ID)
	if err != nil {
		return err
	}
	add := func(t models.EventType, text string, c Change, details any) {
		e := events.Entry{Type: t, Text: text, PlaylistID: pid, Details: details, Videos: local[c.VideoID]}
		if len(e.Videos) > 0 {
			e.VideoID = new(string(e.Videos[0]))
		}
		r.Events().Add(e)
	}
	for _, c := range d.Added {
		text := "New in YouTube playlist: '" + c.Title + "'"
		if c.Readded {
			text = "Back in YouTube playlist: '" + c.Title + "'"
		}
		add(models.EventYTAdded, text, c, c)
	}
	for _, c := range d.Removed {
		text := "Removed on YouTube: '" + c.Title + "'"
		switch {
		case c.Available:
			text = "Taken off the YouTube playlist (video still available): '" + c.Title + "'"
		case c.Reason != reasonRemoved:
			text = "Unavailable on YouTube (" + c.Reason + "): '" + c.Title + "'"
		}
		add(models.EventYTRemoved, text, c, map[string]any{"yt": c.VideoID, "title": c.Title, "reason": c.Reason, "available": c.Available, "notified": c.Notified})
	}
	for _, c := range d.TitleChanged {
		text := "YouTube title changed: '" + c.OldTitle + "' → '" + c.Title + "'"
		if IsDeletionMarker(c.OldTitle) {
			text = "Available again on YouTube: '" + c.Title + "'"
		}
		add(models.EventYTTitleChanged, text, c, c)
	}
	return nil
}

type tvcFolder struct {
	dav    *webdav.Client
	folder string
	latest string
	raw    []byte
	// videos of the latest snapshot; nil if there is none or it could not be parsed
	videos []tvc.Video
}

func (s *Service) readTVC(ctx context.Context, r *jobs.Run, cfg models.PlaylistAPISync, dry bool) (*tvcFolder, error) {
	if cfg.TVCConnectionID == nil || cfg.TVCFolder == "" {
		return nil, exerr.New(yotto.ErrConfig, "TVC-Export: WebDAV-Verbindung oder Ordner fehlt.").Build()
	}
	dav, err := s.conns.WebDAV(ctx, *cfg.TVCConnectionID, webdav.Options{DryRun: dry, Logf: r.Logf})
	if err != nil {
		return nil, err
	}
	f := &tvcFolder{dav: dav, folder: cfg.TVCFolder}
	entries, err := dav.List(ctx, cfg.TVCFolder)
	if webdav.IsNotFound(err) {
		r.Logf("TVC-Ordner %s gibt es noch nicht", cfg.TVCFolder)
		return f, nil
	}
	if err != nil {
		return nil, explain(models.ConnectionTypeWebDAV, err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir {
			names = append(names, e.Name)
		}
	}
	f.latest = tvc.Latest(names)
	if f.latest == "" {
		r.Logf("TVC-Ordner %s enthält noch keine Datei", cfg.TVCFolder)
		return f, nil
	}
	rc, err := dav.Get(ctx, f.filePath(f.latest))
	if err != nil {
		return nil, explain(models.ConnectionTypeWebDAV, err)
	}
	defer func() { _ = rc.Close() }()
	if f.raw, err = io.ReadAll(io.LimitReader(rc, maxTVCBytes)); err != nil {
		return nil, explain(models.ConnectionTypeWebDAV, err)
	}
	if f.videos, err = tvc.Parse(f.raw); err != nil {
		r.Warnf("Letzte TVC-Datei %s nicht lesbar: %s", f.latest, jobs.ErrorText(err))
	}
	r.Logf("Letzte TVC-Datei: %s (%d Videos)", f.latest, len(f.videos))
	return f, nil
}

func (f *tvcFolder) filePath(name string) string {
	return f.folder + "/" + name
}

// seedFromTVC stores the latest snapshot as the state before the first sync, so removals since the legacy script's
// last run are found.
func (s *Service) seedFromTVC(ctx context.Context, r *jobs.Run, pid models.PlaylistID, f *tvcFolder) ([]models.YTItem, error) {
	at, ok := tvc.FileTime(f.latest, time.Local)
	if !ok || len(f.videos) == 0 {
		return nil, nil
	}
	snap := Snapshot{At: at, Source: models.YTSourceImport, Entries: make([]Entry, len(f.videos))}
	for i, v := range f.videos {
		snap.Entries[i] = Entry{VideoID: v.ID, Title: v.Title}
	}
	d := computeDiff(pid, nil, snap)
	if err := s.db.SaveYTItems(ctx, pid, d.items, d.titles, at, models.YTSourceImport); err != nil {
		return nil, err
	}
	r.Logf("Ausgangsstand aus %s übernommen (%d Videos)", f.latest, len(d.Cur))
	return s.db.ListYTItems(ctx, pid)
}

// writeTVC uploads a new snapshot when the playlist differs from the latest file of the folder (compared like the
// legacy script, ignoring CR). It returns the new file name, "" if nothing changed.
func (s *Service) writeTVC(ctx context.Context, r *jobs.Run, pl models.Playlist, cfg models.PlaylistAPISync, f *tvcFolder, old []models.YTItem,
	items []youtube.PlaylistItem, d Diff, at time.Time, dry bool) (string, error) {
	videos := make([]tvc.Video, len(items))
	for i, it := range items {
		videos[i] = tvc.Video{ID: it.VideoID, Title: it.Title}
	}
	content, err := tvc.Render(videos)
	if err != nil {
		return "", err
	}
	if f.raw != nil && len(old) > 0 {
		prev := tvcVideos(old)
		stored := make([]tvc.Video, len(prev))
		for i, e := range prev {
			stored[i] = tvc.Video{ID: e.id, Title: e.title}
		}
		if before, err := tvc.Render(stored); err == nil && !tvc.Same(before, f.raw) {
			r.Warnf("Die letzte TVC-Datei %s weicht vom gespeicherten Stand ab (anderer Schreiber im Ordner?)", f.latest)
		}
	}
	if f.raw != nil && tvc.Same(f.raw, content) {
		r.Logf("TVC: unverändert gegenüber %s", f.latest)
		return "", nil
	}
	name := tvc.FileName(at.Local())
	if err := f.dav.Put(ctx, f.filePath(name), bytes.NewReader(content), int64(len(content))); err != nil {
		return "", explain(models.ConnectionTypeWebDAV, err)
	}
	if dry {
		return name, nil
	}
	r.Logf("TVC: %s geschrieben (%d Videos)", f.filePath(name), len(videos))
	if err := s.db.SetAPISyncTVC(ctx, pl.ID, f.filePath(name), at); err != nil {
		return name, err
	}
	return name, s.events.Write(ctx, events.Entry{
		Type:       models.EventTVCWritten,
		Text:       "TVC snapshot written: " + f.filePath(name),
		PlaylistID: new(string(pl.ID)),
		Details: map[string]any{
			"file": f.filePath(name), "previous": f.latest, "videos": len(videos),
			"added": len(d.Added), "removed": len(d.Removed), "titles": len(d.TitleChanged), "name": strings.TrimSuffix(name, ".json"),
		},
	})
}
