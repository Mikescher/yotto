// Package dedup is the auto-dedup step of the download module: before yt-dlp runs, new entries of the YouTube
// playlist that look like re-uploads of videos already there (prefilter on duration, title and uploader) are judged
// by an LLM; duplicates go into the task's archive so yt-dlp skips them.
package dedup

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/connections"
	"yotto/services/download"
	"yotto/services/events"
	"yotto/services/jobs"
	"yotto/services/llm"
	"yotto/services/notify"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const (
	// apiFreshness: when yt-dlp cannot list the playlist, an API-sync state at most this old is used instead.
	apiFreshness = 12 * time.Hour
	// listingTTL bounds how long a job's playlist listing is kept for its other tasks.
	listingTTL = time.Hour
)

type listing struct {
	at      time.Time
	entries []Entry
	err     error
}

type Service struct {
	db       *db.Database
	events   *events.Service
	jobs     *jobs.Service
	conns    *connections.Service
	notify   *notify.Service
	download *download.Service
	now      func() time.Time

	mu       sync.Mutex
	listings map[string]listing
}

// New installs the dedup step as the download module's before-download hook.
func New(d *db.Database, ev *events.Service, j *jobs.Service, conns *connections.Service, nt *notify.Service, dl *download.Service) *Service {
	s := &Service{db: d, events: ev, jobs: j, conns: conns, notify: nt, download: dl, now: time.Now, listings: map[string]listing{}}
	dl.SetBeforeDownload(s.beforeDownload)
	return s
}

// stats of one task run, for the log.
type stats struct {
	entries, candidates, asked, reused, duplicates, errors int
}

func (s *Service) beforeDownload(ctx context.Context, r *jobs.Run, tr *download.TaskRun) error {
	cfg, err := s.db.GetPlaylistDownload(ctx, tr.Playlist.ID)
	if err != nil {
		return err
	}
	decisions, err := s.db.ListPlaylistDedupDecisions(ctx, tr.Playlist.ID)
	if err != nil {
		return err
	}
	s.restoreOverridden(ctx, r, tr, decisions)
	if cfg == nil || !cfg.DedupEnabled {
		return nil
	}
	dry := tr.DryRun || cfg.DedupDryRun
	if dry {
		r.Logf("Auto-Dedup als Dry-Run: Duplikate werden nur protokolliert, das Archive bleibt unverändert")
	}

	entries, source := s.newEntries(ctx, r, tr, decisions)
	if entries == nil {
		return nil
	}
	st := stats{entries: len(entries)}
	if len(entries) == 0 {
		r.Logf("Auto-Dedup: keine neuen Einträge")
		return nil
	}
	refs, err := s.refs(ctx, *cfg, tr)
	if err != nil {
		r.Warnf("Auto-Dedup übersprungen, Vergleichsmenge nicht lesbar: %s", jobs.ErrorText(err))
		return nil
	}
	r.Logf("Auto-Dedup: %d neue Einträge (%s), Vergleich mit %d Videos (%s)", len(entries), sourceLabel(source), len(refs), scopeLabel(cfg.DedupScope))

	ev := evaluator{s: s, r: r, cfg: *cfg}
	var skipped []models.DedupDecision
	for _, e := range entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		cands := Prefilter(e, refs)
		if len(cands) == 0 {
			continue
		}
		st.candidates++
		d := s.decide(ctx, &ev, tr, e, cands, decisions, &st)
		d.DryRun = dry
		id, err := s.db.SaveDedupDecision(ctx, d)
		if err != nil {
			return err
		}
		d.ID = id
		if d.Decision != models.DedupDuplicate {
			continue
		}
		st.duplicates++
		if dry {
			r.Logf("Dry-Run: %s würde übersprungen", entryLabel(e))
			continue
		}
		tr.Archive.Add(download.YouTubeEntry(e.ID))
		r.Logf("Duplikat: %s wird übersprungen (ins Archive eingetragen)", entryLabel(e))
		skipped = append(skipped, d)
	}
	r.Logf("Auto-Dedup: %d neue Einträge, %d mit Kandidaten, %d LLM-Anfragen, %d frühere Bewertungen übernommen, %d Duplikate, %d LLM-Fehler",
		st.entries, st.candidates, st.asked, st.reused, st.duplicates, st.errors)
	if st.errors > 0 {
		r.Warnf("Auto-Dedup: %d Videos ohne Urteil des Sprachmodells werden normal geladen", st.errors)
	}
	if len(skipped) > 0 {
		tr.AfterArchiveWrite(func(ctx context.Context) { s.archived(ctx, r, tr, *cfg, skipped) })
	}
	return nil
}

// restoreOverridden takes overridden duplicates of this task out of the archive again ("trotzdem herunterladen");
// they count as restored once the archive is written. A real (not dry-run) duplicate decision is the only way dedup
// adds an id, so it is removed even when archived_at was not recorded.
func (s *Service) restoreOverridden(ctx context.Context, r *jobs.Run, tr *download.TaskRun, decisions []models.DedupDecision) {
	var ids []models.DedupDecisionID
	var nothing []models.DedupDecisionID
	for _, d := range decisions {
		if d.TaskID != tr.Task.ID || !d.Overridden || d.RestoredAt != nil {
			continue
		}
		if d.Decision == models.DedupDuplicate && !d.DryRun && tr.Archive.Remove(download.YouTubeEntry(d.VideoID)) {
			r.Logf("Freigegebenes Duplikat %s aus dem Archive genommen, es wird geladen", d.VideoID)
			ids = append(ids, d.ID)
			continue
		}
		nothing = append(nothing, d.ID)
	}
	if tr.DryRun {
		return
	}
	if len(nothing) > 0 {
		if err := s.db.SetDedupRestored(ctx, nothing, s.now()); err != nil {
			r.Warnf("Freigabe nicht gespeichert: %s", jobs.ErrorText(err))
		}
	}
	if len(ids) > 0 {
		tr.AfterArchiveWrite(func(ctx context.Context) {
			if err := s.db.SetDedupRestored(ctx, ids, s.now()); err != nil {
				r.Warnf("Freigabe nicht gespeichert: %s", jobs.ErrorText(err))
			}
		})
	}
}

// newEntries lists the playlist's entries that are neither in the archive nor released by an override; nil when they
// could not be listed (dedup is skipped, the download runs as usual).
func (s *Service) newEntries(ctx context.Context, r *jobs.Run, tr *download.TaskRun, decisions []models.DedupDecision) ([]Entry, string) {
	released := map[string]bool{}
	for _, d := range decisions {
		if d.Overridden {
			released[d.VideoID] = true
		}
	}
	all, source, err := s.listEntries(ctx, r, tr)
	if err != nil {
		r.Warnf("Auto-Dedup übersprungen, Playlist nicht lesbar: %s", jobs.ErrorText(err))
		return nil, ""
	}
	res := []Entry{}
	seen := map[string]bool{}
	for _, e := range all {
		if seen[e.ID] || released[e.ID] || tr.Archive.Has(download.YouTubeEntry(e.ID)) {
			continue
		}
		seen[e.ID] = true
		res = append(res, e)
	}
	return res, source
}

// listEntries lists the playlist with yt-dlp, once per download job (all tasks share the listing); dates and missing
// durations come from the API-sync state. Only when yt-dlp cannot list it, a fresh API-sync state stands in.
func (s *Service) listEntries(ctx context.Context, r *jobs.Run, tr *download.TaskRun) ([]Entry, string, error) {
	key := string(r.ID()) + "|" + string(tr.Playlist.ID)
	s.mu.Lock()
	for k, l := range s.listings {
		if s.now().Sub(l.at) > listingTTL {
			delete(s.listings, k)
		}
	}
	l, ok := s.listings[key]
	s.mu.Unlock()
	if !ok {
		l = listing{at: s.now()}
		l.entries, l.err = s.listFlat(ctx, r, tr)
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		if r.ID() != "" {
			s.mu.Lock()
			s.listings[key] = l
			s.mu.Unlock()
		}
	}
	if l.err == nil {
		return l.entries, models.DedupSourceYtdlp, nil
	}
	api, err := s.db.GetPlaylistAPISync(ctx, tr.Playlist.ID)
	if err != nil {
		return nil, "", err
	}
	if api == nil || !api.Enabled || api.LastSuccessAt == nil || s.now().Sub(*api.LastSuccessAt) > apiFreshness {
		return nil, "", l.err
	}
	r.Warnf("Playlist per yt-dlp nicht lesbar (%s), Einträge aus dem API-Sync vom %s; später hinzugefügte werden nicht geprüft",
		jobs.ErrorText(l.err), api.LastSuccessAt.Local().Format("02.01.2006 15:04"))
	items, err := s.db.ListYTItems(ctx, tr.Playlist.ID)
	if err != nil {
		return nil, "", err
	}
	var res []Entry
	for _, it := range items {
		if it.RemovedAt != nil || it.UnavailableSince != nil {
			continue
		}
		e := Entry{ID: it.VideoID, Title: it.Title, Uploader: it.ChannelTitle, Source: models.DedupSourceAPI}
		enrich(&e, it)
		res = append(res, e)
	}
	return res, models.DedupSourceAPI, nil
}

func (s *Service) listFlat(ctx context.Context, r *jobs.Run, tr *download.TaskRun) ([]Entry, error) {
	flat, err := s.download.FlatPlaylist(ctx, r, tr.Dir, tr.Playlist)
	if err != nil {
		return nil, err
	}
	items, err := s.db.ListYTItems(ctx, tr.Playlist.ID)
	if err != nil {
		return nil, err
	}
	known := make(map[string]models.YTItem, len(items))
	for _, it := range items {
		known[it.VideoID] = it
	}
	res := make([]Entry, 0, len(flat))
	for _, f := range flat {
		e := Entry{ID: f.ID, Title: f.Title, Uploader: f.Author(), Duration: f.Duration, Source: models.DedupSourceYtdlp}
		if it, ok := known[f.ID]; ok {
			enrich(&e, it)
		}
		res = append(res, e)
	}
	return res, nil
}

// enrich fills what a listing lacks from the API-sync state.
func enrich(e *Entry, it models.YTItem) {
	if e.Duration <= 0 && it.DurationMS != nil {
		e.Duration = float64(*it.DurationMS) / 1000
	}
	if e.Uploader == "" {
		e.Uploader = it.ChannelTitle
	}
	if e.UploadDate == "" && it.PublishedAt != nil {
		e.UploadDate = it.PublishedAt.Format("20060102")
	}
}

func sourceLabel(source string) string {
	if source == models.DedupSourceAPI {
		return "aus dem API-Sync"
	}
	return "per yt-dlp gelistet"
}

func scopeLabel(sc models.DedupScope) string {
	switch sc {
	case models.DedupScopeLibrary:
		return "Bibliothek der Playlist"
	case models.DedupScopeAll:
		return "alle Bibliotheken und Archive"
	}
	return "Bibliothek, Download-Ziel und Archive"
}

// refs are the videos new entries are compared with: the playlist's library ("library"), plus the libraries the
// task's target lies in and the videos already in its archive ("target"), or all libraries plus the archive ("all").
func (s *Service) refs(ctx context.Context, cfg models.PlaylistDownload, tr *download.TaskRun) ([]*Ref, error) {
	pls, err := s.db.ListPlaylists(ctx)
	if err != nil {
		return nil, err
	}
	names := map[models.PlaylistID]string{}
	for _, p := range pls {
		names[p.ID] = p.FullName()
	}
	var pids []models.PlaylistID
	if cfg.DedupScope != models.DedupScopeAll {
		pids = []models.PlaylistID{tr.Playlist.ID}
		if cfg.DedupScope == models.DedupScopeTarget {
			libs, err := s.db.ListPlaylistLibraries(ctx)
			if err != nil {
				return nil, err
			}
			for _, l := range libs {
				if l.Enabled && l.Path != "" && l.PlaylistID != tr.Playlist.ID && download.TargetHits(tr.Task, l.Path) {
					pids = append(pids, l.PlaylistID)
				}
			}
		}
	}
	vids, err := s.db.ListDedupRefVideos(ctx, pids)
	if err != nil {
		return nil, err
	}
	res := make([]*Ref, 0, len(vids))
	for _, v := range vids {
		res = append(res, NewRef(Ref{
			VideoID: v.ID, YoutubeID: deref(v.YoutubeID), Title: v.Title, Uploader: deref(v.Uploader), Duration: derefF(v.Duration),
			UploadDate: deref(v.UploadDate), DescHead: deref(v.DescHead), Origin: "Bibliothek " + names[v.PlaylistID],
		}))
	}
	if cfg.DedupScope == models.DedupScopeLibrary {
		return res, nil
	}
	items, err := s.db.ListYTItemsAll(ctx)
	if err != nil {
		return nil, err
	}
	inLib := map[string]bool{}
	for _, v := range vids {
		if v.YoutubeID != nil {
			inLib[*v.YoutubeID] = true
		}
	}
	seen := map[string]bool{}
	for _, it := range items {
		if seen[it.VideoID] || inLib[it.VideoID] || unavailableTitles[foldText(it.Title)] || !tr.Archive.Has(download.YouTubeEntry(it.VideoID)) {
			continue
		}
		seen[it.VideoID] = true
		ref := Ref{YoutubeID: it.VideoID, Title: it.Title, Uploader: it.ChannelTitle, Origin: "Archive " + tr.Task.Name}
		if it.DurationMS != nil {
			ref.Duration = float64(*it.DurationMS) / 1000
		}
		if it.PublishedAt != nil {
			ref.UploadDate = it.PublishedAt.Format("20060102")
		}
		res = append(res, NewRef(ref))
	}
	return res, nil
}

// decide judges one entry with candidates: an earlier LLM answer for the same video in this playlist is reused,
// otherwise the LLM is asked. An LLM failure keeps the video (it is downloaded).
func (s *Service) decide(ctx context.Context, ev *evaluator, tr *download.TaskRun, e Entry, cands []Candidate, decisions []models.DedupDecision, st *stats) models.DedupDecision {
	now := s.now()
	d := models.DedupDecision{
		ID: models.NewDedupDecisionID(), PlaylistID: tr.Playlist.ID, TaskID: tr.Task.ID, VideoID: e.ID, Title: e.Title, Uploader: e.Uploader,
		Source: e.Source, Threshold: ev.cfg.DedupThreshold, Candidates: candidatesJSON(cands), CreatedAt: now, UpdatedAt: now,
	}
	if e.Duration > 0 {
		d.Duration = new(e.Duration)
	}
	if e.UploadDate != "" {
		d.UploadDate = new(e.UploadDate)
	}
	if j := ev.r.ID(); j != "" {
		d.JobID = &j
	}
	setMatch(&d, cands[0])

	if prev := reusable(decisions, e.ID, cands); prev != nil {
		st.reused++
		d.LLMDuplicate, d.LLMConfidence, d.LLMReason, d.LLMModel = prev.LLMDuplicate, prev.LLMConfidence, prev.LLMReason, prev.LLMModel
		d.MatchVideoID, d.MatchYoutubeID, d.MatchTitle, d.MatchUploader = prev.MatchVideoID, prev.MatchYoutubeID, prev.MatchTitle, prev.MatchUploader
		d.MatchDuration, d.MatchDate, d.MatchOrigin, d.Score = prev.MatchDuration, prev.MatchDate, prev.MatchOrigin, prev.Score
		d.Decision = outcome(*prev.LLMDuplicate, *prev.LLMConfidence, ev.cfg.DedupThreshold)
		ev.r.Logf("%s: frühere Bewertung übernommen (%s, Konfidenz %.0f %%)", entryLabel(e), d.Decision.Description(), *prev.LLMConfidence*100)
		return d
	}

	st.asked++
	v, model, err := ev.judge(ctx, e, cands)
	if err != nil {
		st.errors++
		d.Decision = models.DedupError
		d.LLMError = new(jobs.ErrorText(err))
		ev.r.Warnf("%s: Sprachmodell-Fehler, das Video wird normal geladen: %s", entryLabel(e), jobs.ErrorText(err))
		return d
	}
	if v.Match >= 1 && v.Match <= len(cands) {
		setMatch(&d, cands[v.Match-1])
	}
	conf := min(max(v.Confidence, 0), 1)
	d.LLMDuplicate, d.LLMConfidence, d.LLMReason, d.LLMModel = new(v.Duplicate), &conf, new(strings.TrimSpace(v.Reason)), new(model)
	d.Decision = outcome(v.Duplicate, conf, ev.cfg.DedupThreshold)
	return d
}

// reusable is an earlier decision on the same video in the playlist with an LLM answer about the same candidates;
// with other candidates (a match deleted, another scope or archive) the LLM is asked again.
func reusable(decisions []models.DedupDecision, videoID string, cands []Candidate) *models.DedupDecision {
	want := make([]string, 0, len(cands))
	for _, c := range cands {
		want = append(want, refKey(string(c.Ref.VideoID), c.Ref.YoutubeID))
	}
	slices.Sort(want)
	for i, d := range decisions {
		if d.VideoID != videoID || d.LLMDuplicate == nil || d.LLMConfidence == nil {
			continue
		}
		var infos []models.DedupCandidateInfo
		if err := json.Unmarshal([]byte(d.Candidates), &infos); err != nil {
			continue
		}
		got := make([]string, 0, len(infos))
		for _, c := range infos {
			got = append(got, refKey(c.VideoID, c.YoutubeID))
		}
		slices.Sort(got)
		if slices.Equal(got, want) {
			return &decisions[i]
		}
	}
	return nil
}

func refKey(videoID, youtubeID string) string {
	if videoID != "" {
		return "v:" + videoID
	}
	return "y:" + youtubeID
}

func outcome(duplicate bool, confidence float64, threshold float64) models.DedupOutcome {
	if duplicate && confidence >= threshold {
		return models.DedupDuplicate
	}
	return models.DedupKeep
}

func setMatch(d *models.DedupDecision, c Candidate) {
	r := c.Ref
	d.MatchVideoID, d.MatchYoutubeID, d.MatchDuration, d.MatchDate = nil, nil, nil, nil
	if r.VideoID != "" {
		d.MatchVideoID = new(r.VideoID)
	}
	if r.YoutubeID != "" {
		d.MatchYoutubeID = new(r.YoutubeID)
	}
	if r.Duration > 0 {
		d.MatchDuration = new(r.Duration)
	}
	if r.UploadDate != "" {
		d.MatchDate = new(r.UploadDate)
	}
	d.MatchTitle, d.MatchUploader, d.MatchOrigin, d.Score = r.Title, r.Uploader, r.Origin, c.Score
}

func candidatesJSON(cands []Candidate) string {
	infos := make([]models.DedupCandidateInfo, 0, len(cands))
	for _, c := range cands {
		infos = append(infos, models.DedupCandidateInfo{
			Title: c.Ref.Title, Uploader: c.Ref.Uploader, Duration: c.Ref.Duration, YoutubeID: c.Ref.YoutubeID, VideoID: string(c.Ref.VideoID),
			Origin: c.Ref.Origin, Score: c.Score,
		})
	}
	raw, _ := json.Marshal(infos)
	return string(raw)
}

func entryLabel(e Entry) string {
	return fmt.Sprintf("%s „%s“", e.ID, e.Title)
}

// archived runs once the archive holds the skipped duplicates: decisions, change events and notifications.
func (s *Service) archived(ctx context.Context, r *jobs.Run, tr *download.TaskRun, cfg models.PlaylistDownload, skipped []models.DedupDecision) {
	ids := make([]models.DedupDecisionID, 0, len(skipped))
	for _, d := range skipped {
		ids = append(ids, d.ID)
	}
	if err := s.db.SetDedupArchived(ctx, ids, s.now()); err != nil {
		r.Warnf("Dedup-Entscheidungen nicht gespeichert: %s", jobs.ErrorText(err))
	}
	pid := new(string(tr.Playlist.ID))
	for _, d := range skipped {
		var vid *string
		if d.MatchVideoID != nil {
			vid = new(string(*d.MatchVideoID))
		}
		r.Events().Add(events.Entry{
			Type:       models.EventDuplicateSkipped,
			Text:       "Duplicate skipped: " + d.Title + " (" + d.VideoID + ") ~ " + d.MatchTitle,
			PlaylistID: pid,
			VideoID:    vid,
			Details: map[string]any{
				"task": tr.Task.Name, "taskId": tr.Task.ID, "youtubeId": d.VideoID, "decision": d.ID, "match": d.MatchTitle,
				"matchVideo": d.MatchVideoID, "matchYoutubeId": d.MatchYoutubeID, "confidence": d.LLMConfidence, "reason": d.LLMReason,
			},
		})
	}
	if !cfg.Notify {
		return
	}
	for _, d := range skipped {
		content := "Playlist: " + tr.Playlist.FullName() + "\nTask: " + tr.Task.Name + "\nVideo: " + d.Title + " (" + d.VideoID + ")\nMatch: " +
			d.MatchTitle + " [" + d.MatchOrigin + "]"
		if d.LLMConfidence != nil {
			content += fmt.Sprintf("\nConfidence: %.0f %%", *d.LLMConfidence*100)
		}
		if d.LLMReason != nil {
			content += "\nReason: " + *d.LLMReason
		}
		if _, err := s.notify.Send(ctx, notify.Notification{
			Channel:    notify.ChannelDownload,
			Title:      "Duplicate skipped: " + d.Title,
			Content:    content,
			Key:        "dedup|" + string(tr.Task.ID) + "|" + d.VideoID,
			PlaylistID: &tr.Playlist.ID,
		}, jobs.Options{Parent: r}); err != nil {
			r.Warnf("Benachrichtigung nicht eingereiht: %s", jobs.ErrorText(err))
		}
	}
}

// Override releases a skipped duplicate ("trotzdem herunterladen"): every decision on the video in the playlist is
// marked overridden, the next download run takes it out of the archive and loads it, and dedup never skips it
// again. A run is queued when the download module is on.
func (s *Service) Override(ctx context.Context, pid models.PlaylistID, id models.DedupDecisionID, by *models.AccountID) (*models.Job, error) {
	d, err := s.db.GetDedupDecision(ctx, id)
	if err != nil {
		return nil, err
	}
	if d == nil || d.PlaylistID != pid {
		return nil, exerr.New(yotto.ErrEntityNotFound, "dedup decision not found").Str("id", string(id)).Build()
	}
	if d.Decision != models.DedupDuplicate || d.Overridden {
		return nil, exerr.New(yotto.ErrValidation, "Diese Entscheidung lässt sich nicht freigeben.").Build()
	}
	rows, err := s.db.OverrideDedup(ctx, pid, d.VideoID, s.now(), by)
	if err != nil {
		return nil, err
	}
	var tasks []models.DownloadTaskID
	for _, x := range rows {
		if !slices.Contains(tasks, x.TaskID) {
			tasks = append(tasks, x.TaskID)
		}
	}
	if err := s.events.Write(ctx, events.Entry{
		Type:       models.EventDuplicateOverridden,
		Text:       "Duplicate released for download: " + d.Title + " (" + d.VideoID + ")",
		PlaylistID: new(string(pid)),
		AccountID:  by,
		Details:    map[string]any{"youtubeId": d.VideoID, "decision": d.ID, "match": d.MatchTitle, "tasks": tasks},
	}); err != nil {
		return nil, err
	}
	cfg, err := s.db.GetPlaylistDownload(ctx, pid)
	if err != nil {
		return nil, err
	}
	if cfg == nil || !cfg.Enabled {
		return nil, nil
	}
	var task *models.DownloadTaskID
	if len(tasks) == 1 {
		task = &tasks[0]
	}
	j, err := s.download.EnqueueRun(ctx, pid, task, jobs.Options{AccountID: by})
	if err != nil {
		return nil, err
	}
	return &j, nil
}

// evaluator asks the LLM; the client is created on the first request.
type evaluator struct {
	s      *Service
	r      *jobs.Run
	cfg    models.PlaylistDownload
	client *llm.Client
	err    error
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func derefF(f *float64) float64 {
	if f == nil {
		return 0
	}
	return *f
}
