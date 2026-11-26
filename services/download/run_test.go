package download

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/connections"
	"yotto/services/events"
	"yotto/services/httpx"
	"yotto/services/jobs"
	"yotto/services/library"
	"yotto/services/live"
	"yotto/services/notify"
	"yotto/services/settings"
	"yotto/services/ytdlp"

	"yotto/services/download/ytdlpfake"
)

// The test binary doubles as the fake yt-dlp: the download job runs it with the scenario variable set.
func TestMain(m *testing.M) {
	if os.Getenv(ytdlpfake.EnvScenario) != "" {
		os.Exit(ytdlpfake.Main(os.Args[1:], os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

// davFake is an in-memory WebDAV folder tree below /dav/.
type davFake struct {
	srv      *httptest.Server
	mu       sync.Mutex
	files    map[string][]byte
	dirs     map[string]bool
	puts     []string
	failGets map[string]int
}

func newDAVFake(t *testing.T) *davFake {
	f := &davFake{files: map[string][]byte{}, dirs: map[string]bool{"": true}, failGets: map[string]int{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func parentOf(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[:i]
	}
	return ""
}

func (f *davFake) add(rel string, content []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[rel] = content
	for p := parentOf(rel); p != ""; p = parentOf(p) {
		f.dirs[p] = true
	}
}

func (f *davFake) relOf(p string) string {
	return strings.Trim(strings.TrimPrefix(p, "/dav"), "/")
}

func (f *davFake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u, p, ok := r.BasicAuth(); !ok || u != "mike" || p != "pw" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	rel := f.relOf(r.URL.Path)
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
			href := "/dav/" + (&url.URL{Path: p}).EscapedPath()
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
				if parentOf(p) == rel {
					entry(p, false)
				}
			}
		}
		sb.WriteString("</d:multistatus>")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, sb.String())
	case http.MethodGet:
		if code := f.failGets[rel]; code != 0 {
			w.WriteHeader(code)
			return
		}
		b, ok := f.files[rel]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(b)
	case http.MethodPut:
		if !f.dirs[parentOf(rel)] {
			w.WriteHeader(http.StatusConflict)
			return
		}
		b, _ := io.ReadAll(r.Body)
		f.files[rel] = b
		f.puts = append(f.puts, rel)
		w.WriteHeader(http.StatusCreated)
	case "MKCOL":
		if f.dirs[rel] {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if !f.dirs[parentOf(rel)] {
			w.WriteHeader(http.StatusConflict)
			return
		}
		f.dirs[rel] = true
		w.WriteHeader(http.StatusCreated)
	case "MOVE":
		du, err := url.Parse(r.Header.Get("Destination"))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		dst := f.relOf(du.Path)
		b, ok := f.files[rel]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if _, exists := f.files[dst]; exists && r.Header.Get("Overwrite") == "F" {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		delete(f.files, rel)
		f.files[dst] = b
		w.WriteHeader(http.StatusCreated)
	case http.MethodDelete:
		if _, ok := f.files[rel]; !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		delete(f.files, rel)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *davFake) putCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.puts)
}

func (f *davFake) file(rel string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.files[rel]
	return b, ok
}

func (f *davFake) list(dir string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var res []string
	for p := range f.files {
		if parentOf(p) == dir {
			res = append(res, p[len(dir)+1:])
		}
	}
	slices.Sort(res)
	return res
}

type scnFake struct {
	srv      *httptest.Server
	mu       sync.Mutex
	messages []map[string]any
	seen     map[string]bool
}

func newSCNFake(t *testing.T) *scnFake {
	f := &scnFake{seen: map[string]bool{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		id, _ := body["msg_id"].(string)
		suppress := f.seen[id]
		if !suppress {
			f.seen[id] = true
			f.messages = append(f.messages, body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "suppress_send": suppress, "scn_msg_id": "M"})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *scnFake) titles(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var res []string
	for _, m := range f.messages {
		if s, _ := m["title"].(string); strings.HasPrefix(s, prefix) {
			res = append(res, s)
		}
	}
	return res
}

type harness struct {
	t       *testing.T
	ctx     context.Context
	db      *db.Database
	jobs    *jobs.Service
	svc     *Service
	ytdlp   *ytdlp.Service
	dav     *davFake
	scn     *scnFake
	davID   models.ConnectionID
	pl      models.Playlist
	cfg     models.PlaylistDownload
	task    models.DownloadTask
	tmp     string
	dataDir string
	calls   string
}

const (
	ytPlaylist  = "PLfake"
	targetDir   = "Videos/Test"
	archivePath = "Videos/Test.archive"
)

func newHarness(t *testing.T) *harness {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, ctx: ctx, db: d, dav: newDAVFake(t), scn: newSCNFake(t), tmp: t.TempDir(), dataDir: t.TempDir()}
	h.calls = filepath.Join(t.TempDir(), "calls.txt")
	ev := events.New(d, nil)
	h.jobs = jobs.New(d, ev, live.New(), jobs.Config{LogDir: t.TempDir()})
	conns := connections.New(d, ev, connections.Config{DataDir: t.TempDir()})
	nt := notify.New(d, ev, h.jobs, conns, notify.Config{SendRetry: httpx.Backoff{Attempts: 1, Initial: time.Millisecond}})
	lib := library.New(d, ev, h.jobs)
	h.ytdlp = ytdlp.New(d, ev, h.jobs, settings.New(d, ev), ytdlp.Config{DataDir: h.dataDir, Binary: exe})
	if err := h.ytdlp.Init(ctx); err != nil {
		t.Fatal(err)
	}
	h.svc = New(d, ev, h.jobs, conns, h.ytdlp, nt, lib, Config{TmpDir: h.tmp, WebDAVRetry: httpx.Backoff{Attempts: 1, Initial: time.Millisecond}})

	davc, err := conns.Create(ctx, models.ConnectionTypeWebDAV, "Cloud", map[string]string{"url": h.dav.srv.URL + "/dav/", "user": "mike", "password": "pw"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.davID = davc.ID
	scnc, err := conns.Create(ctx, models.ConnectionTypeSCN, "SCN", map[string]string{"key": "k", "server_url": h.scn.srv.URL + "/"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetSetting(ctx, models.SettingNotifyConnection, string(scnc.ID)); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	h.pl = models.Playlist{ID: models.NewPlaylistID(), Name: "Musik", Sort: 1, Enabled: true, YoutubePlaylistID: new(ytPlaylist), CreatedAt: now, UpdatedAt: now}
	if err := d.CreatePlaylist(ctx, h.pl, nil); err != nil {
		t.Fatal(err)
	}
	mkv, err := d.GetPresetByName(ctx, "mkv-best")
	if err != nil || mkv == nil {
		t.Fatal("preset missing", err)
	}
	h.cfg = models.NewPlaylistDownload(h.pl.ID)
	h.cfg.Enabled = true
	h.task = models.DownloadTask{
		ID: models.NewDownloadTaskID(), PlaylistID: h.pl.ID, Name: "Video", Enabled: true, PresetID: mkv.ID,
		OutputTemplate: "%(upload_date)s - %(title)s.%(ext)s", TargetConnectionID: &h.davID, TargetPath: targetDir,
		ArchiveConnectionID: &h.davID, ArchivePath: archivePath, CreatedAt: now, UpdatedAt: now,
	}
	h.save(h.task)

	if err := h.jobs.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		h.jobs.Stop()
		_ = d.Close()
	})
	return h
}

func (h *harness) save(tasks ...models.DownloadTask) {
	h.t.Helper()
	if err := h.db.SavePlaylistDownload(h.ctx, h.cfg, tasks); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) scenario(sc ytdlpfake.Scenario) {
	h.t.Helper()
	sc.CallsFile = h.calls
	raw, _ := json.Marshal(sc)
	p := filepath.Join(h.t.TempDir(), "scenario.json")
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		h.t.Fatal(err)
	}
	h.t.Setenv(ytdlpfake.EnvScenario, p)
}

func (h *harness) callCount() int {
	raw, _ := os.ReadFile(h.calls)
	return strings.Count(string(raw), "\n")
}

func (h *harness) idle() {
	h.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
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

func (h *harness) enqueue(task *models.DownloadTaskID) models.Job {
	h.t.Helper()
	j, err := h.svc.EnqueueRun(h.ctx, h.pl.ID, task, jobs.Options{})
	if err != nil {
		h.t.Fatal(err)
	}
	return j
}

func (h *harness) job(id models.JobID) models.Job {
	h.t.Helper()
	j, err := h.db.GetJob(h.ctx, id)
	if err != nil || j == nil {
		h.t.Fatal(err)
	}
	return *j
}

// run runs the playlist's download job to the end.
func (h *harness) run() models.Job {
	h.t.Helper()
	j := h.enqueue(nil)
	h.idle()
	return h.job(j.ID)
}

func (h *harness) log(j models.Job) string {
	raw, _ := os.ReadFile(h.jobs.LogPath(j.ID))
	return string(raw)
}

func (h *harness) mustState(j models.Job, want models.JobState) {
	h.t.Helper()
	if j.State != want {
		h.t.Fatalf("job %s (%v), want %s\n%s", j.State, j.Error, want, h.log(j))
	}
}

func (h *harness) storedTask() models.DownloadTask {
	h.t.Helper()
	t, err := h.db.GetDownloadTask(h.ctx, h.task.ID)
	if err != nil || t == nil {
		h.t.Fatal(err)
	}
	return *t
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

func (h *harness) tmpEmpty() {
	h.t.Helper()
	entries, _ := os.ReadDir(filepath.Join(h.tmp, "download"))
	if len(entries) != 0 {
		h.t.Fatalf("temp dir not cleaned: %d entries", len(entries))
	}
}

func noPartials(t *testing.T, names []string) {
	t.Helper()
	for _, n := range names {
		if IsPartial(n) || strings.HasPrefix(n, ".") {
			t.Errorf("partial file in target: %s", n)
		}
	}
}

var threeVideos = []ytdlpfake.Video{
	{ID: "vid00000001", Title: "Old one", UploadDate: "20240101"},
	{ID: "vid00000002", Title: "New song", UploadDate: "20240202"},
	{ID: "vid00000003", Title: "Gone", UploadDate: "20240303", Unavailable: true},
	{ID: "vid00000004", Title: "Newer song", UploadDate: "20240404"},
}

// Acceptance: new videos are uploaded to the WebDAV folder with their sidecars, the archive is extended and one SCN
// per video is sent; a second run downloads nothing again.
func TestDownloadUploadsNewVideosOnce(t *testing.T) {
	h := newHarness(t)
	h.dav.add(archivePath, []byte("youtube vid00000001\n"))
	h.scenario(ytdlpfake.Scenario{Videos: threeVideos})

	j := h.run()
	h.mustState(j, models.JobStateOK)
	got := h.dav.list(targetDir)
	want := []string{
		"20240202_-_New_song.description", "20240202_-_New_song.en.vtt", "20240202_-_New_song.info.json", "20240202_-_New_song.mkv", "20240202_-_New_song.webp",
		"20240404_-_Newer_song.description", "20240404_-_Newer_song.en.vtt", "20240404_-_Newer_song.info.json", "20240404_-_Newer_song.mkv", "20240404_-_Newer_song.webp",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("target\n got  %q\n want %q", got, want)
	}
	noPartials(t, got)
	arch, _ := h.dav.file(archivePath)
	if string(arch) != "youtube vid00000001\nyoutube vid00000002\nyoutube vid00000004\n" {
		t.Fatalf("archive %q", arch)
	}
	if scn := h.scn.titles("Downloaded "); len(scn) != 2 || scn[0] != "Downloaded 20240202_-_New_song.mkv" {
		t.Fatalf("scn %q", scn)
	}
	if n := h.eventCount(models.EventVideoDownloaded); n != 2 {
		t.Fatalf("%d download events", n)
	}
	if j.Result == nil || *j.Result != "Video: 2 neu, 1 nicht verfügbar" {
		t.Fatalf("result %v", j.Result)
	}
	if st := h.storedTask(); st.LastSuccessAt == nil || st.LastError != nil {
		t.Fatalf("task state %+v", st)
	}
	if lg := h.log(j); strings.Contains(lg, " 25.0% of") || !strings.Contains(lg, "100% of") {
		t.Fatal("progress lines in the log")
	}
	h.tmpEmpty()

	puts := h.dav.putCount()
	j = h.run()
	h.mustState(j, models.JobStateOK)
	if h.callCount() != 2 {
		t.Fatalf("%d yt-dlp calls", h.callCount())
	}
	if h.dav.putCount() != puts {
		t.Fatalf("second run uploaded %d files", h.dav.putCount()-puts)
	}
	if arch2, _ := h.dav.file(archivePath); string(arch2) != string(arch) {
		t.Fatalf("archive changed: %q", arch2)
	}
	if len(h.scn.titles("Downloaded ")) != 2 {
		t.Fatal("second run notified again")
	}
	h.tmpEmpty()
}

func writeExpiredCookies(t *testing.T, dataDir string) {
	t.Helper()
	dir := filepath.Join(dataDir, "ytdlp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	exp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local).Unix()
	line := func(name string) string {
		return ".youtube.com\tTRUE\t/\tTRUE\t" + itoa(exp) + "\t" + name + "\tx\n"
	}
	data := "# Netscape HTTP Cookie File\n" + line("LOGIN_INFO") + line("SID") + line("__Secure-3PSID")
	if err := os.WriteFile(filepath.Join(dir, "cookies.txt"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func itoa(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// Acceptance: expired cookies give a clear error in the job and exactly one failure SCN.
func TestDownloadExpiredCookies(t *testing.T) {
	h := newHarness(t)
	writeExpiredCookies(t, h.dataDir)
	h.dav.add(archivePath, []byte("youtube vid00000001\n"))
	h.scenario(ytdlpfake.Scenario{Videos: threeVideos, Fail: "cookies"})

	for range 2 {
		j := h.run()
		h.mustState(j, models.JobStateFailed)
		if j.Error == nil || !strings.Contains(*j.Error, "Cookies sind ungültig oder abgelaufen") || !strings.Contains(*j.Error, "seit 02.01.2026") {
			t.Fatalf("error %v", j.Error)
		}
		if !strings.Contains(h.log(j), "--cookies") {
			t.Fatal("cookie file not passed")
		}
	}
	if f := h.scn.titles("Fehler"); len(f) != 1 {
		t.Fatalf("failure notifications %q", f)
	}
	if len(h.scn.titles("Downloaded")) != 0 || h.dav.putCount() != 0 {
		t.Fatal("something was uploaded or announced")
	}
	if st := h.storedTask(); st.LastError == nil || !strings.Contains(*st.LastError, "Cookies") || st.LastSuccessAt != nil {
		t.Fatalf("task state %+v", st)
	}
	h.tmpEmpty()
}

func TestDownloadBotCheckFailsWithoutCookies(t *testing.T) {
	h := newHarness(t)
	h.scenario(ytdlpfake.Scenario{Videos: threeVideos, Fail: "bot"})
	j := h.run()
	h.mustState(j, models.JobStateFailed)
	if !strings.Contains(*j.Error, "not a bot") || !strings.Contains(*j.Error, "keine Cookies-Datei") {
		t.Fatalf("error %v", *j.Error)
	}
}

// Acceptance: a cancelled download leaves no half files in the target and the archive untouched; the next run
// uploads no leftovers.
func TestDownloadCancelLeavesNothingBehind(t *testing.T) {
	h := newHarness(t)
	h.dav.add(archivePath, []byte("youtube vid00000001\n"))
	hang := filepath.Join(t.TempDir(), "hang")
	h.scenario(ytdlpfake.Scenario{Videos: threeVideos, HangAt: "vid00000004", HangFile: hang})

	j := h.enqueue(nil)
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := os.Stat(hang); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fake did not reach the hang point")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// the finished video and the partial one sit in the job directory now
	if n := countFiles(t, filepath.Join(h.tmp, "download")); n < 5 {
		t.Fatalf("expected downloaded files in the job dir, found %d", n)
	}
	if _, err := h.jobs.Cancel(h.ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	h.idle()
	h.mustState(h.job(j.ID), models.JobStateCancelled)
	if h.dav.putCount() != 0 || len(h.dav.list(targetDir)) != 0 {
		t.Fatalf("uploads after cancel: %q", h.dav.list(targetDir))
	}
	if arch, _ := h.dav.file(archivePath); string(arch) != "youtube vid00000001\n" {
		t.Fatalf("archive changed: %q", arch)
	}
	if st := h.storedTask(); st.LastRunAt != nil {
		t.Fatal("cancelled run recorded as result")
	}
	h.tmpEmpty()

	// a crashed run's directory is removed by the next run, not uploaded
	stale := filepath.Join(h.tmp, "download", "JOBstale", string(h.task.ID), "out")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "20240505_-_Stale.mkv"), []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.scenario(ytdlpfake.Scenario{Videos: threeVideos})
	j2 := h.run()
	h.mustState(j2, models.JobStateOK)
	got := h.dav.list(targetDir)
	noPartials(t, got)
	if len(got) != 10 || slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "Stale") }) {
		t.Fatalf("target after rerun %q", got)
	}
	if arch, _ := h.dav.file(archivePath); string(arch) != "youtube vid00000001\nyoutube vid00000002\nyoutube vid00000004\n" {
		t.Fatalf("archive %q", arch)
	}
	h.tmpEmpty()
}

func countFiles(t *testing.T, root string) int {
	t.Helper()
	n := 0
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}

// A broken download leaves partial files: they are discarded, the video stays out of the archive and the task
// fails, while the finished videos are stored.
func TestDownloadDiscardsPartialFiles(t *testing.T) {
	h := newHarness(t)
	h.scenario(ytdlpfake.Scenario{Videos: []ytdlpfake.Video{
		{ID: "vid00000001", Title: "Good", UploadDate: "20240101"},
		{ID: "vid00000002", Title: "Broken", UploadDate: "20240202", Broken: true},
	}})
	j := h.run()
	h.mustState(j, models.JobStateFailed)
	if !strings.Contains(*j.Error, "HTTP Error 403") {
		t.Fatalf("error %s", *j.Error)
	}
	got := h.dav.list(targetDir)
	noPartials(t, got)
	if len(got) != 5 || slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "Broken") }) {
		t.Fatalf("target %q", got)
	}
	if arch, _ := h.dav.file(archivePath); string(arch) != "youtube vid00000001\n" {
		t.Fatalf("archive %q", arch)
	}
	if !strings.Contains(h.log(j), "Dateien verworfen") {
		t.Fatal("discarded files not logged")
	}
	h.tmpEmpty()
}

// An archive that cannot be read (other than 404) stops the task before yt-dlp runs.
func TestDownloadArchiveReadErrorStops(t *testing.T) {
	h := newHarness(t)
	h.dav.add(archivePath, []byte("youtube vid00000001\n"))
	h.dav.failGets[archivePath] = http.StatusInternalServerError
	h.scenario(ytdlpfake.Scenario{Videos: threeVideos})
	j := h.run()
	h.mustState(j, models.JobStateFailed)
	if h.callCount() != 0 {
		t.Fatal("yt-dlp ran without archive")
	}
	if !strings.Contains(*j.Error, "Archive nicht lesbar") {
		t.Fatalf("error %s", *j.Error)
	}
}

// Lines another writer appends to the archive during the run are kept; the run's entries go after them.
func TestDownloadArchiveChangedDuringRun(t *testing.T) {
	h := newHarness(t)
	h.dav.add(archivePath, []byte("youtube vid00000001\r\n"))
	h.svc.SetBeforeDownload(func(ctx context.Context, r *jobs.Run, tr *TaskRun) error {
		h.dav.add(archivePath, []byte("youtube vid00000001\r\nyoutube other000001\r\nyoutube vid00000004\r\n"))
		return nil
	})
	h.scenario(ytdlpfake.Scenario{Videos: threeVideos})
	j := h.run()
	h.mustState(j, models.JobStateOK)
	arch, _ := h.dav.file(archivePath)
	if string(arch) != "youtube vid00000001\r\nyoutube other000001\r\nyoutube vid00000004\r\nyoutube vid00000002\r\n" {
		t.Fatalf("archive %q", arch)
	}
	if !strings.Contains(h.log(j), "während des Laufs geändert") {
		t.Fatal("no warning")
	}
}

// Local target and archive: a missing archive starts empty, existing files are never overwritten (the video still
// counts as stored), and the playlist's library is rescanned.
func TestDownloadLocalTargetNoOverwriteAndRescan(t *testing.T) {
	h := newHarness(t)
	root := t.TempDir()
	h.task.TargetConnectionID, h.task.TargetPath = nil, filepath.Join(root, "Raw")
	h.task.ArchiveConnectionID, h.task.ArchivePath = nil, filepath.Join(root, "archives", "raw.archive")
	h.save(h.task)
	libDir := t.TempDir()
	l := models.NewPlaylistLibrary(h.pl.ID)
	l.Path = libDir
	if err := h.db.SavePlaylistLibrary(h.ctx, l); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h.task.TargetPath, 0o755); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(h.task.TargetPath, "20240202_-_New_song.mkv")
	if err := os.WriteFile(existing, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.scenario(ytdlpfake.Scenario{Videos: threeVideos})

	j := h.run()
	h.mustState(j, models.JobStateOK)
	if b, _ := os.ReadFile(existing); string(b) != "mine" {
		t.Fatal("existing file overwritten")
	}
	if !strings.Contains(h.log(j), "existiert schon im Ziel") {
		t.Fatal("no warning for the existing file")
	}
	entries, _ := os.ReadDir(h.task.TargetPath)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	noPartials(t, names)
	if len(names) != 15 {
		t.Fatalf("target %q", names)
	}
	arch, err := os.ReadFile(h.task.ArchivePath)
	if err != nil || string(arch) != "youtube vid00000001\nyoutube vid00000002\nyoutube vid00000004\n" {
		t.Fatalf("archive %q %v", arch, err)
	}
	scans, err := h.db.ListJobs(h.ctx, db.JobFilter{Types: []string{library.TypeScan}, Limit: 10})
	if err != nil || len(scans) != 1 || scans[0].PlaylistID == nil || *scans[0].PlaylistID != h.pl.ID {
		t.Fatalf("rescan %+v %v", scans, err)
	}
}

func TestDownloadDryRun(t *testing.T) {
	h := newHarness(t)
	h.cfg.DryRun = true
	h.save(h.task)
	h.dav.add(archivePath, []byte("youtube vid00000001\n"))
	h.scenario(ytdlpfake.Scenario{Videos: threeVideos})
	j := h.run()
	h.mustState(j, models.JobStateOK)
	if !strings.Contains(h.log(j), "--simulate") {
		t.Fatal("not simulated")
	}
	if h.dav.putCount() != 0 || len(h.scn.titles("")) != 0 {
		t.Fatal("dry run uploaded or notified")
	}
	if j.Result == nil || *j.Result != "Video: 2 neu (Dry-Run), 1 nicht verfügbar" {
		t.Fatalf("result %v", j.Result)
	}
	if st := h.storedTask(); st.LastRunAt != nil {
		t.Fatal("dry run recorded as result")
	}
}

// Running one task runs it even when paused; tasks run oldest last success first; the hook's archive entries are
// skipped by yt-dlp and written back.
func TestDownloadSingleTaskOrderAndHook(t *testing.T) {
	h := newHarness(t)
	mp3, _ := h.db.GetPresetByName(h.ctx, "mp3")
	audio := h.task
	audio.ID, audio.Name, audio.Sort, audio.PresetID, audio.Enabled = models.NewDownloadTaskID(), "Audio", 1, mp3.ID, false
	audio.TargetPath, audio.ArchivePath = "Musik/Test", "Musik/Test.archive"
	audio.OutputTemplate = "%(playlist_index)s - %(title)s.%(ext)s"
	h.save(h.task, audio)

	var hooked []string
	h.svc.SetBeforeDownload(func(ctx context.Context, r *jobs.Run, tr *TaskRun) error {
		hooked = append(hooked, tr.Task.Name)
		tr.Archive.Add(YouTubeEntry("vid00000004"))
		return nil
	})
	h.scenario(ytdlpfake.Scenario{Videos: threeVideos})

	j := h.enqueue(&audio.ID)
	h.idle()
	h.mustState(h.job(j.ID), models.JobStateOK)
	if !slices.Equal(hooked, []string{"Audio"}) {
		t.Fatalf("ran %q", hooked)
	}
	if got := h.dav.list("Musik/Test"); !slices.Equal(got, []string{"01_-_Old_one.mp3", "02_-_New_song.mp3"}) {
		t.Fatalf("audio target %q", got)
	}
	if arch, _ := h.dav.file("Musik/Test.archive"); string(arch) != "youtube vid00000004\nyoutube vid00000001\nyoutube vid00000002\n" {
		t.Fatalf("archive %q", arch)
	}

	audio.Enabled = true
	h.save(h.task, audio)
	hooked = nil
	h.mustState(h.run(), models.JobStateOK)
	if !slices.Equal(hooked, []string{"Video", "Audio"}) {
		t.Fatalf("order %q", hooked)
	}
}

func TestValidateLocations(t *testing.T) {
	h := newHarness(t)
	other := models.NewPlaylistID()
	task := func(mut func(*models.DownloadTask)) *Input {
		tk := h.task
		tk.ID, tk.PlaylistID, tk.Name = "", other, "Other"
		mut(&tk)
		return &Input{Config: models.NewPlaylistDownload(other), Tasks: []models.DownloadTask{tk}}
	}
	check := func(name string, in *Input, sc Scope, want string) {
		t.Helper()
		err := Validate(h.ctx, h.db, in, ytPlaylist, sc)
		switch {
		case want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}

	check("archive of another playlist", task(func(*models.DownloadTask) {}), Scope{Playlist: &other}, "dasselbe Archive")
	check("own task", &Input{Config: h.cfg, Tasks: []models.DownloadTask{h.task}}, Scope{Playlist: &h.pl.ID}, "")
	twice := &Input{Config: h.cfg, Tasks: []models.DownloadTask{h.task, h.task}}
	twice.Tasks[1].ID, twice.Tasks[1].Name = "", "Second"
	check("two tasks, one archive", twice, Scope{Playlist: &h.pl.ID}, "dasselbe Archive")

	lib := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(lib, link); err != nil {
		t.Fatal(err)
	}
	local := func(target string) *Input {
		return task(func(tk *models.DownloadTask) {
			tk.TargetConnectionID, tk.TargetPath = nil, target
			tk.ArchivePath = "Other.archive"
		})
	}
	check("library through a symlink", local(filepath.Join(link, "sub")), Scope{LibraryPaths: []string{lib}}, "Bibliotheksordner")
	check("library", local(lib), Scope{LibraryPaths: []string{lib}}, "Bibliotheksordner")
	check("reserved", local(filepath.Join(h.dataDir, "x")), Scope{ReservedDirs: []string{h.dataDir}}, "eigenem Ordner")
	check("outside", local(filepath.Join(t.TempDir(), "raw")), Scope{LibraryPaths: []string{lib}, ReservedDirs: []string{h.dataDir}}, "")
}

// A library added after the task was saved stops a local target inside it before yt-dlp runs.
func TestDownloadRefusesTargetInLibrary(t *testing.T) {
	h := newHarness(t)
	lib := t.TempDir()
	h.task.TargetConnectionID, h.task.TargetPath = nil, filepath.Join(lib, "Raw")
	h.save(h.task)
	l := models.NewPlaylistLibrary(h.pl.ID)
	l.Path = lib
	if err := h.db.SavePlaylistLibrary(h.ctx, l); err != nil {
		t.Fatal(err)
	}
	h.scenario(ytdlpfake.Scenario{Videos: threeVideos})
	j := h.run()
	h.mustState(j, models.JobStateFailed)
	if h.callCount() != 0 || !strings.Contains(*j.Error, "Bibliotheksordner") {
		t.Fatalf("calls %d, error %s", h.callCount(), *j.Error)
	}
	if _, err := os.Stat(h.task.TargetPath); !os.IsNotExist(err) {
		t.Fatal("wrote into the library")
	}
}

func TestCleanTmpOnStart(t *testing.T) {
	h := newHarness(t)
	left := filepath.Join(h.tmp, "download", "JOBkilled", "task", "out")
	if err := os.MkdirAll(left, 0o755); err != nil {
		t.Fatal(err)
	}
	h.svc.CleanTmp()
	h.tmpEmpty()
}
