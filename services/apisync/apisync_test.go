package apisync

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/connections"
	"yotto/services/connections/scntest"
	"yotto/services/events"
	"yotto/services/httpx"
	"yotto/services/jobs"
	"yotto/services/live"
	"yotto/services/notify"
	"yotto/services/ordersync"
	"yotto/services/tvc"
	"yotto/services/yttv/yttvfake"
)

const ytPlaylist = "PLtest"

type ytVideo struct {
	ID, Title string
}

// ytFake serves playlistItems (50 per page) and videos like the YouTube Data API.
type ytFake struct {
	srv   *httptest.Server
	mu    sync.Mutex
	items []ytVideo
	empty bool
	calls int
	// glitch maps ids that playlistItems lists with a deletion marker to their real title; videos.list returns them
	glitch map[string]string
	// deleted ids are unknown to videos.list
	deleted map[string]bool
	// videosDown answers videos.list with 403
	videosDown bool
}

func newYTFake(t *testing.T) *ytFake {
	f := &ytFake{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls++
		if r.Header.Get("X-Goog-Api-Key") != "yt-key" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		q := r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/playlistItems":
			if q.Get("playlistId") != ytPlaylist {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			start, _ := strconv.Atoi(q.Get("pageToken"))
			list := f.items
			if f.empty {
				list = nil
			}
			end := min(start+50, len(list))
			items := []any{}
			for i := start; i < end; i++ {
				v := list[i]
				items = append(items, map[string]any{
					"snippet": map[string]any{"title": v.Title, "position": i, "publishedAt": "2024-05-06T07:08:09Z",
						"resourceId": map[string]any{"kind": "youtube#video", "videoId": v.ID}},
					"contentDetails": map[string]any{"videoId": v.ID},
				})
			}
			res := map[string]any{"items": items}
			if end < len(list) {
				res["nextPageToken"] = strconv.Itoa(end)
			}
			_ = json.NewEncoder(w).Encode(res)
		case "/videos":
			if f.videosDown {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			items := []any{}
			for id := range strings.SplitSeq(q.Get("id"), ",") {
				title := "x"
				if real, ok := f.glitch[id]; ok {
					title = real
				} else if f.marked(id) || f.deleted[id] {
					continue
				}
				items = append(items, map[string]any{"id": id, "contentDetails": map[string]any{"duration": "PT3M5S"},
					"snippet": map[string]any{"title": title, "publishedAt": "2020-01-02T03:04:05Z"}, "status": map[string]any{"privacyStatus": "public"}})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *ytFake) marked(id string) bool {
	for _, v := range f.items {
		if v.ID == id {
			return IsDeletionMarker(v.Title)
		}
	}
	return false
}

func (f *ytFake) setGlitch(g map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.glitch = maps.Clone(g)
}

func (f *ytFake) set(items []ytVideo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items = slices.Clone(items)
}

// davFake is an in-memory WebDAV folder tree below /dav/.
type davFake struct {
	srv   *httptest.Server
	mu    sync.Mutex
	files map[string][]byte
	dirs  map[string]bool
	puts  []string
	// down answers every request with 403
	down bool
}

func newDAVFake(t *testing.T) *davFake {
	f := &davFake{files: map[string][]byte{}, dirs: map[string]bool{"": true}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func parent(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[:i]
	}
	return ""
}

func (f *davFake) add(rel string, content []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[rel] = content
	for p := parent(rel); p != ""; p = parent(p) {
		f.dirs[p] = true
	}
}

func (f *davFake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if u, p, ok := r.BasicAuth(); !ok || u != "mike" || p != "pw" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/dav"), "/")
	switch r.Method {
	case "PROPFIND":
		_, _ = io.Copy(io.Discard, r.Body)
		if !f.dirs[rel] && f.files[rel] == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var sb strings.Builder
		sb.WriteString(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:">`)
		entry := func(p string, dir bool) {
			href := "/dav/" + p
			rt := "<d:resourcetype/>"
			if dir {
				href += "/"
				rt = "<d:resourcetype><d:collection/></d:resourcetype>"
			}
			sb.WriteString("<d:response><d:href>" + href + "</d:href><d:propstat><d:prop>" + rt +
				"</d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>")
		}
		entry(rel, f.dirs[rel])
		if r.Header.Get("Depth") == "1" {
			for p := range f.files {
				if parent(p) == rel {
					entry(p, false)
				}
			}
		}
		sb.WriteString("</d:multistatus>")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, sb.String())
	case http.MethodGet:
		b, ok := f.files[rel]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(b)
	case http.MethodPut:
		if !f.dirs[parent(rel)] {
			w.WriteHeader(http.StatusConflict)
			return
		}
		b, _ := io.ReadAll(r.Body)
		f.files[rel] = b
		f.puts = append(f.puts, rel)
		w.WriteHeader(http.StatusCreated)
	case "MKCOL":
		if !f.dirs[parent(rel)] {
			w.WriteHeader(http.StatusConflict)
			return
		}
		f.dirs[rel] = true
		w.WriteHeader(http.StatusCreated)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *davFake) putList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.puts)
}

func (f *davFake) file(rel string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files[rel]
}

type harness struct {
	t     *testing.T
	ctx   context.Context
	db    *db.Database
	jobs  *jobs.Service
	svc   *Service
	order *ordersync.Service
	yt    *ytFake
	conns *connections.Service
	dav   *davFake
	scn   *scntest.Fake
	pid   models.PlaylistID
	now   time.Time
	cfg   models.PlaylistAPISync
}

const tvcFolderPath = "Backup/TVC/yt_music.json"

func newHarness(t *testing.T) *harness {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, ctx: ctx, db: d, yt: newYTFake(t), dav: newDAVFake(t), scn: scntest.New("k")}
	ev := events.New(d, nil)
	h.jobs = jobs.New(d, ev, live.New(), jobs.Config{LogDir: t.TempDir()})
	conns := connections.New(d, ev, connections.Config{DataDir: t.TempDir(), SCNSender: h.scn.Send})
	h.conns = conns
	nt := notify.New(d, ev, h.jobs, conns, notify.Config{SendRetry: httpx.Backoff{Attempts: 1, Initial: time.Millisecond}})
	h.order = ordersync.New(d, ev, h.jobs, conns, t.TempDir())
	h.svc = New(d, ev, h.jobs, conns, nt, h.order)
	h.now = time.Date(2026, 11, 26, 23, 30, 0, 0, time.Local)
	h.svc.now = func() time.Time { return h.now }

	ytc, err := conns.Create(ctx, models.ConnectionTypeYouTube, "YT", map[string]string{"api_key": "yt-key", "base_url": h.yt.srv.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	davc, err := conns.Create(ctx, models.ConnectionTypeWebDAV, "Cloud", map[string]string{"url": h.dav.srv.URL + "/dav/", "user": "mike", "password": "pw"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	scnc, err := conns.Create(ctx, models.ConnectionTypeSCN, "SCN", map[string]string{"key": "k"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetSetting(ctx, models.SettingNotifyConnection, string(scnc.ID)); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	pl := models.Playlist{ID: models.NewPlaylistID(), Name: "Musik", Sort: 1, Enabled: true, YoutubePlaylistID: new(ytPlaylist), CreatedAt: now, UpdatedAt: now}
	if err := d.CreatePlaylist(ctx, pl, nil); err != nil {
		t.Fatal(err)
	}
	h.pid = pl.ID
	h.cfg = models.NewPlaylistAPISync(pl.ID)
	h.cfg.Enabled, h.cfg.ConnectionID = true, &ytc.ID
	h.cfg.TVCEnabled, h.cfg.TVCConnectionID, h.cfg.TVCFolder = true, &davc.ID, tvcFolderPath
	h.saveCfg()

	if err := h.jobs.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		h.jobs.Stop()
		_ = d.Close()
	})
	return h
}

func (h *harness) saveCfg() {
	h.t.Helper()
	if err := h.db.SavePlaylistAPISyncConfig(h.ctx, h.cfg); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) idle() {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		c, err := h.db.CountActiveJobs(h.ctx)
		if err != nil {
			h.t.Fatal(err)
		}
		if c.Running == 0 && c.Queued == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatal("jobs did not finish")
}

// sync runs one apisync job a day after the previous one and returns it.
func (h *harness) sync() models.Job {
	h.t.Helper()
	h.now = h.now.Add(24 * time.Hour)
	j, err := h.svc.EnqueueSync(h.ctx, h.pid, jobs.Options{})
	if err != nil {
		h.t.Fatal(err)
	}
	h.idle()
	res, err := h.db.GetJob(h.ctx, j.ID)
	if err != nil || res == nil {
		h.t.Fatal(err)
	}
	return *res
}

func (h *harness) mustSucceed(j models.Job) {
	h.t.Helper()
	if j.State != models.JobStateOK {
		h.t.Fatalf("job %s: %v", j.State, j.Error)
	}
}

func (h *harness) eventCount(t models.EventType) int {
	h.t.Helper()
	evs, err := h.db.ListRecentEvents(h.ctx, 1000)
	if err != nil {
		h.t.Fatal(err)
	}
	n := 0
	for _, e := range evs {
		if e.Type == t {
			n++
		}
	}
	return n
}

// legacyFile is a real snapshot written by the old script (112 videos, escaped quotes, deleted and private videos).
func legacyFile(t *testing.T) ([]byte, []ytVideo) {
	t.Helper()
	raw, err := os.ReadFile("../tvc/testdata/yt_music_2026_11_23_23_30.json")
	if err != nil {
		t.Fatal(err)
	}
	vids, err := tvc.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	res := make([]ytVideo, len(vids))
	for i, v := range vids {
		res[i] = ytVideo{v.ID, v.Title}
	}
	return raw, res
}

var rexSnapshotLine = regexp.MustCompile(`^      \{"id": "([^"]+)",   "title": "`)

// editLegacy changes the legacy file as text, independent of the writer: drop the line of id, or replace the title
// of id (quotes escaped by hand), or insert a line after the line of id.
func editLegacy(t *testing.T, raw []byte, id string, op string, arg string) []byte {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	var out []string
	found := false
	for _, l := range lines {
		m := rexSnapshotLine.FindStringSubmatch(l)
		if m == nil || m[1] != id {
			out = append(out, l)
			continue
		}
		found = true
		comma := strings.HasSuffix(l, ",")
		switch op {
		case "drop":
		case "title":
			l = `      {"id": "` + id + `",   "title": "` + arg + `"}`
			if comma {
				l += ","
			}
			out = append(out, l)
		case "insert":
			out = append(out, l, `      {"id": "`+arg+`",   "title": "Neu"},`)
		}
	}
	if !found {
		t.Fatalf("id %s not in file", id)
	}
	// the last entry carries no comma
	for i := len(out) - 1; i >= 0; i-- {
		if rexSnapshotLine.MatchString(out[i]) {
			out[i] = strings.TrimSuffix(out[i], ",")
			break
		}
	}
	return []byte(strings.Join(out, "\n") + "\n")
}

func setTitle(items []ytVideo, id string, title string) []ytVideo {
	res := slices.Clone(items)
	for i := range res {
		if res[i].ID == id {
			res[i].Title = title
		}
	}
	return res
}

// Acceptance M5: an unchanged playlist writes no new file; the first sync takes the latest file as its baseline.
func TestUnchangedPlaylistWritesNoFile(t *testing.T) {
	h := newHarness(t)
	raw, items := legacyFile(t)
	h.dav.add(tvcFolderPath+"/2026_11_23_23_30.json", raw)
	h.yt.set(items)

	for range 2 {
		h.mustSucceed(h.sync())
	}
	if puts := h.dav.putList(); len(puts) != 0 {
		t.Fatalf("uploads: %v", puts)
	}
	if got := h.scn.Titles(""); len(got) != 0 {
		t.Fatalf("SCN: %v", got)
	}
	stored, err := h.db.ListYTItems(h.ctx, h.pid)
	if err != nil || len(stored) != len(items) {
		t.Fatalf("stored %d of %d: %v", len(stored), len(items), err)
	}
	for _, it := range stored {
		if it.Source != models.YTSourceImport || it.DurationMS == nil && !IsDeletionMarker(it.Title) {
			t.Fatalf("item %+v", it)
		}
	}
	q, err := h.svc.QuotaToday(h.ctx)
	if err != nil || len(q) != 1 || q[0].Units == 0 {
		t.Fatalf("quota %+v %v", q, err)
	}
}

// Acceptance M5: a change writes one new file, byte-identical to what the old script would have written.
func TestChangeWritesLegacyFile(t *testing.T) {
	h := newHarness(t)
	raw, items := legacyFile(t)
	h.dav.add(tvcFolderPath+"/2026_11_23_23_30.json", raw)
	h.yt.set(items)
	h.mustSucceed(h.sync())

	// a plain title edit (with quotes) and a new video after the fifth entry
	changed := setTitle(items, items[2].ID, `Neuer "Titel" \ mit Backslash`)
	changed = slices.Insert(changed, 5, ytVideo{"NEWVIDEO001", "Neu"})
	h.yt.set(changed)
	j := h.sync()
	h.mustSucceed(j)

	want := editLegacy(t, raw, items[2].ID, "title", `Neuer \"Titel\" \\ mit Backslash`)
	want = editLegacy(t, want, items[4].ID, "insert", "NEWVIDEO001")
	name := tvcFolderPath + "/" + tvc.FileName(h.now)
	puts := h.dav.putList()
	if len(puts) != 1 || puts[0] != name {
		t.Fatalf("uploads %v, want %s", puts, name)
	}
	if got := h.dav.file(name); string(got) != string(want) {
		t.Fatalf("file differs from the legacy output:\n%s", got)
	}
	if got := h.scn.Titles(""); len(got) != 0 {
		t.Fatalf("a title edit and an addition send nothing: %v", got)
	}
	if h.eventCount(models.EventTVCWritten) != 1 || h.eventCount(models.EventYTAdded) != 1 || h.eventCount(models.EventYTTitleChanged) != 1 {
		t.Fatal("events missing")
	}
	titles, err := h.db.ListYTItemTitles(h.ctx, h.pid, items[2].ID)
	if err != nil || len(titles) != 2 || titles[0].Title != items[2].Title || titles[1].Source != models.YTSourceAPI {
		t.Fatalf("title history %+v %v", titles, err)
	}

	// the next unchanged sync compares against the new file
	h.mustSucceed(h.sync())
	if len(h.dav.putList()) != 1 {
		t.Fatal("unchanged playlist must not upload")
	}
}

// Acceptance M5: a removed id sends exactly one SCN, also over further syncs.
func TestRemovedIDNotifiesOnce(t *testing.T) {
	h := newHarness(t)
	_, items := legacyFile(t)
	h.yt.set(items)
	h.mustSucceed(h.sync())
	if got := h.scn.Titles(""); len(got) != 0 {
		t.Fatalf("baseline must not notify: %v", got)
	}

	gone := items[7]
	h.yt.set(slices.Delete(slices.Clone(items), 7, 8))
	h.mustSucceed(h.sync())
	h.mustSucceed(h.sync())

	want := "Removed video in 'yt_music': '" + gone.Title + "'"
	if got := h.scn.Titles(""); len(got) != 1 || got[0] != want {
		t.Fatalf("SCN %q, want %q", got, want)
	}
	msg := h.scn.Messages()[0]
	if msg.Channel != notify.ChannelTVC || msg.Content != "Playlist: [ "+ytPlaylist+" ] yt_music\nVideo-ID: "+gone.ID+"\nTitle:    "+gone.Title {
		t.Fatalf("message %+v", msg)
	}
	it := h.item(gone.ID)
	if it.RemovedAt == nil {
		t.Fatal("removed_at not set")
	}
	if h.eventCount(models.EventYTRemoved) != 1 {
		t.Fatal("removal event")
	}
}

// Acceptance M5: a change to "Deleted video" sends one SCN; a plain title change none; an entry already marked
// that stays marked none; its id disappearing later is a removal by the legacy rule.
func TestDeletionMarkerRules(t *testing.T) {
	h := newHarness(t)
	_, items := legacyFile(t)
	normal := ""
	marked := ""
	for _, v := range items {
		if normal == "" && !IsDeletionMarker(v.Title) {
			normal = v.ID
		}
		if marked == "" && v.Title == "Private video" {
			marked = v.ID
		}
	}
	h.yt.set(items)
	h.mustSucceed(h.sync())

	cur := setTitle(items, normal, "Deleted video")
	h.yt.set(cur)
	h.mustSucceed(h.sync())
	h.mustSucceed(h.sync())
	if got := h.scn.Titles(""); len(got) != 1 || !strings.HasSuffix(got[0], "'"+titleOf(items, normal)+"'") {
		t.Fatalf("SCN %q", got)
	}
	if it := h.item(normal); it.UnavailableSince == nil || it.RemovedAt != nil {
		t.Fatalf("item %+v", it)
	}

	cur = setTitle(cur, items[20].ID, items[20].Title+" (Remastered)")
	cur = setTitle(cur, marked, "Deleted video")
	h.yt.set(cur)
	h.mustSucceed(h.sync())
	if got := h.scn.Titles(""); len(got) != 1 {
		t.Fatalf("title changes must not notify: %q", got)
	}

	idx := slices.IndexFunc(cur, func(v ytVideo) bool { return v.ID == marked })
	h.yt.set(slices.Delete(slices.Clone(cur), idx, idx+1))
	h.mustSucceed(h.sync())
	if got := h.scn.Titles(""); len(got) != 2 || got[1] != "Removed video in 'yt_music': 'Deleted video'" {
		t.Fatalf("SCN %q", got)
	}
}

func titleOf(items []ytVideo, id string) string {
	for _, v := range items {
		if v.ID == id {
			return v.Title
		}
	}
	return ""
}

func (h *harness) item(id string) models.YTItem {
	h.t.Helper()
	all, err := h.db.ListYTItems(h.ctx, h.pid)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, it := range all {
		if it.VideoID == id {
			return it
		}
	}
	h.t.Fatalf("item %s not stored", id)
	return models.YTItem{}
}

// Dry-run of the module stores the state but neither uploads nor notifies.
func TestModuleDryRun(t *testing.T) {
	h := newHarness(t)
	raw, items := legacyFile(t)
	h.dav.add(tvcFolderPath+"/2026_11_23_23_30.json", raw)
	h.yt.set(items)
	h.cfg.DryRun = true
	h.saveCfg()
	h.mustSucceed(h.sync())

	h.yt.set(items[1:])
	j := h.sync()
	h.mustSucceed(j)
	if len(h.dav.putList()) != 0 || len(h.scn.Titles("")) != 0 {
		t.Fatalf("dry-run wrote %v / sent %v", h.dav.putList(), h.scn.Titles(""))
	}
	if h.item(items[0].ID).RemovedAt == nil {
		t.Fatal("state must be stored in dry-run")
	}
	if j.Result == nil || !strings.Contains(*j.Result, "Dry-Run") {
		t.Fatalf("result %v", j.Result)
	}
}

// An empty list from the API changes nothing (the legacy script failed on it too).
func TestEmptyPlaylistIsAnError(t *testing.T) {
	h := newHarness(t)
	_, items := legacyFile(t)
	h.yt.set(items)
	h.mustSucceed(h.sync())
	h.yt.mu.Lock()
	h.yt.empty = true
	h.yt.mu.Unlock()
	if j := h.sync(); j.State != models.JobStateFailed {
		t.Fatalf("job %s", j.State)
	}
	if len(h.scn.Titles("")) != 1 || !strings.HasPrefix(h.scn.Titles("")[0], "Fehler") {
		// ReportStatus: one failure message on YOTTO, no removals
		t.Fatalf("SCN %q", h.scn.Titles(""))
	}
	if h.item(items[0].ID).RemovedAt != nil {
		t.Fatal("nothing may be marked removed")
	}
	a, err := h.db.GetPlaylistAPISync(h.ctx, h.pid)
	if err != nil || a.LastError == nil {
		t.Fatalf("last error %+v %v", a, err)
	}
}

// A video listed twice is written twice; the duplicate does not count as a change.
func TestDuplicatesAndMissingFolder(t *testing.T) {
	h := newHarness(t)
	items := []ytVideo{{"a", "A"}, {"b", "B"}, {"a", "A"}, {"c", "Private video"}}
	h.yt.set(items)
	h.mustSucceed(h.sync())
	puts := h.dav.putList()
	if len(puts) != 1 {
		t.Fatalf("first sync writes the first file: %v", puts)
	}
	want := "{\n   \"videos\": [\n" +
		"      {\"id\": \"a\",   \"title\": \"A\"},\n" +
		"      {\"id\": \"b\",   \"title\": \"B\"},\n" +
		"      {\"id\": \"a\",   \"title\": \"A\"},\n" +
		"      {\"id\": \"c\",   \"title\": \"Private video\"}\n" +
		"   ]\n}\n"
	if got := string(h.dav.file(puts[0])); got != want {
		t.Fatalf("file:\n%s", got)
	}
	h.mustSucceed(h.sync())
	if len(h.dav.putList()) != 1 {
		t.Fatal("unchanged")
	}
	stored, _ := h.db.ListYTItems(h.ctx, h.pid)
	sort.Slice(stored, func(i, j int) bool { return stored[i].Position < stored[j].Position })
	if len(stored) != 3 || stored[0].ExtraPositions == nil || *stored[0].ExtraPositions != "[2]" || stored[2].UnavailableSince == nil {
		t.Fatalf("stored %+v", stored)
	}
	if got := fmt.Sprint(h.scn.Titles("")); got != "[]" {
		t.Fatal(got)
	}
}

// The order file follows YouTube: unchanged on the first sync, a video moved on YouTube moves its line.
func TestOrderFollowsYouTube(t *testing.T) {
	h := newHarness(t)
	h.cfg.TVCEnabled = false
	h.saveCfg()
	file := "youtube  a\nyoutube  b\n# note\nyoutube  c\n"
	if _, err := h.order.Import(h.ctx, h.pid, "Musik.txt", file, nil); err != nil {
		t.Fatal(err)
	}
	// YouTube disagrees with the file (b before a): history stays as it is
	h.yt.set([]ytVideo{{"b", "B"}, {"a", "A"}, {"c", "C"}})
	h.mustSucceed(h.sync())
	h.mustSucceed(h.sync())
	if out, _ := h.order.Export(h.ctx, h.pid); out != file {
		t.Fatalf("unchanged YouTube playlist changed the file:\n%s", out)
	}
	h.yt.set([]ytVideo{{"a", "A"}, {"b", "B"}, {"c", "C"}})
	h.mustSucceed(h.sync())
	if out, _ := h.order.Export(h.ctx, h.pid); out != file {
		t.Fatalf("unchanged YouTube playlist changed the file:\n%s", out)
	}
	h.yt.set([]ytVideo{{"b", "B"}, {"c", "C"}, {"a", "A"}})
	h.mustSucceed(h.sync())
	if out, _ := h.order.Export(h.ctx, h.pid); out != "youtube  b\n# note\nyoutube  c\nyoutube  a\n" {
		t.Fatalf("moved:\n%s", out)
	}
	if h.eventCount(models.EventOrderReordered) != 1 {
		t.Fatal("reorder event")
	}
}

// An error-free API response is the truth, however much of the playlist it drops.
func TestLargeRemovalIsApplied(t *testing.T) {
	h := newHarness(t)
	raw, items := legacyFile(t)
	h.dav.add(tvcFolderPath+"/2026_11_23_23_30.json", raw)
	h.yt.set(items)
	h.mustSucceed(h.sync())

	h.yt.set(items[:40])
	h.mustSucceed(h.sync())
	if h.item(items[100].ID).RemovedAt == nil || len(h.dav.putList()) != 1 {
		t.Fatal("removal must be stored and exported")
	}
	n := 0
	for _, s := range h.scn.Titles("") {
		if strings.HasPrefix(s, "Removed video") {
			n++
		}
	}
	if n != len(items)-40 {
		t.Fatalf("%d removal SCNs, want %d", n, len(items)-40)
	}
}

// The first sync needs the latest TVC file as its baseline: without it, it stores nothing and fails.
func TestFirstSyncWaitsForTVC(t *testing.T) {
	h := newHarness(t)
	raw, items := legacyFile(t)
	h.dav.add(tvcFolderPath+"/2026_11_23_23_30.json", raw)
	h.dav.mu.Lock()
	h.dav.down = true
	h.dav.mu.Unlock()
	h.yt.set(items[1:])
	if j := h.sync(); j.State != models.JobStateFailed {
		t.Fatalf("job %s", j.State)
	}
	if all, err := h.db.ListYTItems(h.ctx, h.pid); err != nil || len(all) != 0 {
		t.Fatalf("stored %d items (%v)", len(all), err)
	}

	h.dav.mu.Lock()
	h.dav.down = false
	h.dav.mu.Unlock()
	h.mustSucceed(h.sync())
	n := 0
	for _, s := range h.scn.Titles("") {
		if s == "Removed video in 'yt_music': '"+items[0].Title+"'" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("removal since the legacy file not notified: %q", h.scn.Titles(""))
	}
}

// playlistItems at times lists still public videos as "Deleted video"; videos.list decides, nothing is reported.
func TestMarkerForAvailableVideoIsIgnored(t *testing.T) {
	h := newHarness(t)
	_, items := legacyFile(t)
	h.yt.set(items)
	h.mustSucceed(h.sync())
	puts := len(h.dav.putList())

	var ids []string
	cur := items
	glitch := map[string]string{}
	for _, v := range items[:5] {
		if !IsDeletionMarker(v.Title) {
			ids = append(ids, v.ID)
			cur = setTitle(cur, v.ID, "Deleted video")
			glitch[v.ID] = v.Title
		}
	}
	h.yt.setGlitch(glitch)
	h.yt.set(cur)
	j := h.sync()
	h.mustSucceed(j)
	if got := h.scn.Titles(""); len(got) != 0 {
		t.Fatalf("SCN %q", got)
	}
	if h.eventCount(models.EventYTRemoved) != 0 || h.eventCount(models.EventYTTitleChanged) != 0 {
		t.Fatal("no removal or title change expected")
	}
	for _, id := range ids {
		if it := h.item(id); it.UnavailableSince != nil || it.Title != titleOf(items, id) {
			t.Fatalf("item %+v", it)
		}
	}
	if j.Result == nil || !strings.Contains(*j.Result, "+0/−0, 0 Titel") {
		t.Fatalf("result %v", j.Result)
	}
	if len(h.dav.putList()) != puts {
		t.Fatalf("TVC must keep the real titles: %v", h.dav.putList())
	}
}

// Entries stored as "Deleted video" by such a glitch get their title back on the next sync.
func TestGlitchMarkerIsRepaired(t *testing.T) {
	h := newHarness(t)
	_, items := legacyFile(t)
	h.yt.set(items)
	h.mustSucceed(h.sync())

	i := slices.IndexFunc(items, func(v ytVideo) bool { return !IsDeletionMarker(v.Title) })
	id, title := items[i].ID, items[i].Title
	h.yt.set(setTitle(items, id, "Deleted video"))
	h.mustSucceed(h.sync())
	if it := h.item(id); it.UnavailableSince == nil {
		t.Fatalf("item %+v", it)
	}

	h.yt.setGlitch(map[string]string{id: title})
	h.mustSucceed(h.sync())
	if it := h.item(id); it.UnavailableSince != nil || it.Title != title {
		t.Fatalf("item %+v", it)
	}
	evs, err := h.db.ListRecentEvents(h.ctx, 1000)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range evs {
		found = found || e.Type == models.EventYTTitleChanged && e.Text == "Available again on YouTube: '"+title+"'"
	}
	if !found {
		t.Fatal("event missing")
	}
}

// With NotifyVerified a video that left the playlist is reported only if YouTube no longer has it.
func TestVerifiedRemovals(t *testing.T) {
	h := newHarness(t)
	h.cfg.NotifyVerified, h.cfg.TVCEnabled = true, false
	h.saveCfg()
	list := []ytVideo{{"v0", "Bleibt"}, {"v1", "Von Hand entfernt"}, {"v2", "Gelöscht"}, {"v3", "Wird privat"}}
	h.yt.set(list)
	h.mustSucceed(h.sync())

	h.yt.mu.Lock()
	h.yt.deleted = map[string]bool{"v2": true}
	h.yt.videosDown = true
	h.yt.mu.Unlock()
	h.yt.set([]ytVideo{list[0], {"v3", "Private video"}})
	if j := h.sync(); j.State != models.JobStateFailed {
		t.Fatalf("sync without a working check: %s", j.State)
	}
	if h.item("v2").RemovedAt != nil || len(h.scn.Titles("Removed video")) != 0 {
		t.Fatal("unchecked removals were stored or reported")
	}

	h.yt.mu.Lock()
	h.yt.videosDown = false
	h.yt.mu.Unlock()
	h.mustSucceed(h.sync())
	got := h.scn.Titles("Removed video")
	slices.Sort(got)
	want := []string{"Removed video in 'yt_music': 'Gelöscht'", "Removed video in 'yt_music': 'Wird privat'"}
	if !slices.Equal(got, want) {
		t.Fatalf("SCN %q, want %q", got, want)
	}
	if it := h.item("v1"); it.RemovedAt == nil || !it.RemovedAvailable || it.Gone() {
		t.Fatalf("taken off by hand: %+v", it)
	}
	if it := h.item("v2"); it.RemovedAt == nil || it.RemovedAvailable || !it.Gone() {
		t.Fatalf("deleted: %+v", it)
	}

	items, err := h.db.ListYTItems(h.ctx, h.pid)
	if err != nil {
		t.Fatal(err)
	}
	if lv := APIOnlyLibrary(items, nil); len(lv.Videos) != 3 || lv.Gone != 2 {
		t.Fatalf("library lists %d videos, %d gone", len(lv.Videos), lv.Gone)
	}

	// clearing the private entry away is no news, and v1 coming back resets its state
	h.yt.set([]ytVideo{list[0], list[1]})
	h.mustSucceed(h.sync())
	if n := len(h.scn.Titles("Removed video")); n != 2 {
		t.Fatalf("%d notifications after cleaning up", n)
	}
	if it := h.item("v1"); it.RemovedAt != nil || it.RemovedAvailable {
		t.Fatalf("re-added: %+v", it)
	}
}

// Watch Later is read through the account: deleted videos just disappear from that list.
func TestWatchLater(t *testing.T) {
	h := newHarness(t)
	tv := yttvfake.New(t)
	h.conns.TVBaseURL = tv.URL
	acc, err := h.conns.Create(h.ctx, models.ConnectionTypeYouTubeAccount, "Ich", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	pl, err := h.db.GetPlaylist(h.ctx, h.pid)
	if err != nil {
		t.Fatal(err)
	}
	pl.YoutubePlaylistID = new("WL")
	if err := h.db.UpdatePlaylist(h.ctx, *pl); err != nil {
		t.Fatal(err)
	}
	h.cfg.TVCEnabled = false
	if err := Validate(h.ctx, h.db, &h.cfg, "WL"); err == nil || !strings.Contains(err.Error(), "YouTube-Konto") {
		t.Fatalf("Watch Later without an account: %v", err)
	}
	h.cfg.AccountConnectionID = &acc.ID
	if err := Validate(h.ctx, h.db, &h.cfg, "WL"); err != nil || !h.cfg.NotifyVerified {
		t.Fatalf("validate: %v, verified %v", err, h.cfg.NotifyVerified)
	}
	h.saveCfg()
	if j := h.sync(); j.State != models.JobStateFailed || j.Error == nil || !strings.Contains(*j.Error, "nicht angemeldet") {
		t.Fatalf("sync without login: %s %v", j.State, j.Error)
	}

	if err := h.conns.StartYouTubeLogin(h.ctx, acc.ID, nil); err != nil {
		t.Fatal(err)
	}
	list := []yttvfake.Video{}
	for i := range 20 {
		list = append(list, yttvfake.Video{ID: fmt.Sprintf("w%02d", i), Title: fmt.Sprintf("Translated %d", i)})
	}
	tv.SetPlaylist("WL", list)
	h.yt.mu.Lock()
	h.yt.glitch = map[string]string{"w03": "Gelöschtes Video", "w05": "Von mir entfernt"}
	h.yt.deleted = map[string]bool{"w07": true}
	h.yt.mu.Unlock()
	tv.Confirm()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, busy := h.conns.YouTubeLogin(acc.ID); !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("login did not finish")
		}
	}

	h.mustSucceed(h.sync())
	if it := h.item("w03"); it.Title != "Gelöschtes Video" || it.Position != 3 {
		t.Fatalf("title must come from videos.list: %+v", it)
	}
	if it := h.item("w07"); it.Title != "Translated 7" {
		t.Fatalf("video unknown to videos.list: %+v", it)
	}

	// w03 is deleted, w05 taken off by hand, w07 (own private video) as well
	h.yt.mu.Lock()
	delete(h.yt.glitch, "w03")
	h.yt.deleted["w03"] = true
	h.yt.mu.Unlock()
	tv.SetPlaylist("WL", slices.DeleteFunc(slices.Clone(list), func(v yttvfake.Video) bool { return v.ID == "w03" || v.ID == "w05" || v.ID == "w07" }))
	h.mustSucceed(h.sync())
	h.mustSucceed(h.sync())
	if got := h.scn.Titles("Removed video"); len(got) != 1 || !strings.Contains(got[0], "'Gelöschtes Video'") {
		t.Fatalf("notifications %q", got)
	}
	if !h.item("w03").Gone() || h.item("w05").Gone() || h.item("w07").Gone() {
		t.Fatal("wrong state of the removed videos")
	}

	// a page that fails in the middle must not look like removals
	tv.FailPage(2)
	if j := h.sync(); j.State != models.JobStateFailed {
		t.Fatalf("partial list: %s", j.State)
	}
	if h.item("w19").RemovedAt != nil {
		t.Fatal("partial list was stored")
	}
	tv.FailTokens("invalid_grant")
	if j := h.sync(); j.Error == nil || !strings.Contains(*j.Error, "neu anmelden") {
		t.Fatalf("revoked login: %v", j.Error)
	}
}
