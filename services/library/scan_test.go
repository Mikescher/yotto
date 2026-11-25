package library

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/jobs"
	"yotto/services/live"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

type fixture struct {
	t    *testing.T
	db   *db.Database
	svc  *Service
	jobs *jobs.Service
	root string
	pl   models.Playlist
	lib  models.PlaylistLibrary
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })

	root := t.TempDir()
	now := time.Now()
	pl := models.Playlist{ID: models.NewPlaylistID(), Name: "Test", Sort: 10, Enabled: true, CreatedAt: now, UpdatedAt: now}
	lib := models.NewPlaylistLibrary(pl.ID)
	lib.Path = root
	if err := d.CreatePlaylist(ctx, pl, &lib); err != nil {
		t.Fatal(err)
	}
	ev := events.New(d, nil)
	js := jobs.New(d, ev, live.New(), jobs.Config{LogDir: t.TempDir()})
	return &fixture{t: t, db: d, svc: New(d, ev, js), jobs: js, root: root, pl: pl, lib: lib}
}

func (f *fixture) write(rel string, content string) {
	f.t.Helper()
	p := filepath.Join(f.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// rewrite changes content and pushes mtime forward so the change is visible even on coarse timestamps
func (f *fixture) rewrite(rel string, content string) {
	f.t.Helper()
	f.write(rel, content)
	p := filepath.Join(f.root, filepath.FromSlash(rel))
	mt := time.Now().Add(time.Hour)
	if err := os.Chtimes(p, mt, mt); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) remove(rel string) {
	f.t.Helper()
	if err := os.Remove(filepath.Join(f.root, filepath.FromSlash(rel))); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) setLib(fn func(l *models.PlaylistLibrary)) {
	f.t.Helper()
	fn(&f.lib)
	if err := f.db.SavePlaylistLibrary(context.Background(), f.lib); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) scan() *ScanResult {
	f.t.Helper()
	res, err := f.svc.Scan(context.Background(), f.pl.ID, nil)
	if err != nil {
		f.t.Fatalf("scan: %v", err)
	}
	return res
}

func (f *fixture) videos() map[string]models.Video {
	f.t.Helper()
	vs, err := f.db.ListVideos(context.Background(), f.pl.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	res := map[string]models.Video{}
	for _, v := range vs {
		res[v.RelPath] = v
	}
	return res
}

func (f *fixture) events() []models.Event {
	f.t.Helper()
	evs, err := f.db.ListRecentEvents(context.Background(), 1000)
	if err != nil {
		f.t.Fatal(err)
	}
	return evs
}

func countEvents(evs []models.Event, typ models.EventType) int {
	n := 0
	for _, e := range evs {
		if e.Type == typ {
			n++
		}
	}
	return n
}

func deref[T any](v *T) T {
	var zero T
	if v == nil {
		return zero
	}
	return *v
}

const sampleInfoJSON = `{
  "id": "dQw4w9WgXcQ", "extractor_key": "Youtube", "title": "Short", "fulltitle": "Full Title",
  "upload_date": "20091025", "duration": 212.5, "uploader": "Rick", "channel_url": "https://yt/c/rick",
  "webpage_url": "https://www.youtube.com/watch?v=dQw4w9WgXcQ", "view_count": 1000, "like_count": 50,
  "width": 1920, "height": 1080, "fps": 25, "vcodec": "vp9", "acodec": "opus",
  "categories": ["Music"], "tags": ["a", "b"], "formats": [{"format_id": "1"}]
}`

func TestScanSidecars(t *testing.T) {
	f := newFixture(t)
	f.write("20091025 - Rick.mkv", "video")
	f.write("20091025 - Rick.info.json", sampleInfoJSON)
	f.write("20091025 - Rick.description", "Never gonna give you up")
	f.write("20091025 - Rick.webp", "img")
	f.write("20091025 - Rick.png", "img2")
	f.write("20091025 - Rick.en.vtt", "WEBVTT")
	f.write("20091025 - Rick.de-DE.vtt", "WEBVTT")

	res := f.scan()
	if res.Total != 1 || res.New != 1 || res.SidecarErrors != 0 {
		t.Fatalf("result: %+v", res)
	}

	v := f.videos()["20091025 - Rick.mkv"]
	checks := map[string][2]string{
		"title":       {v.Title, "Full Title"},
		"youtube_id":  {deref(v.YoutubeID), "dQw4w9WgXcQ"},
		"extractor":   {deref(v.Extractor), "Youtube"},
		"upload_date": {deref(v.UploadDate), "20091025"},
		"uploader":    {deref(v.Uploader), "Rick"},
		"uploaderurl": {deref(v.UploaderURL), "https://yt/c/rick"},
		"desc":        {deref(v.Description), "Never gonna give you up"},
		"thumb":       {deref(v.ThumbPath), "20091025 - Rick.webp"},
		"info_json":   {deref(v.InfoJSONPath), "20091025 - Rick.info.json"},
		"vcodec":      {deref(v.VCodec), "vp9"},
		"tags":        {deref(v.Tags), `["a","b"]`},
		"subs":        {deref(v.Subtitles), `{"de-DE":"20091025 - Rick.de-DE.vtt","en":"20091025 - Rick.en.vtt"}`},
		"duration":    {strconv.FormatFloat(deref(v.Duration), 'f', -1, 64), "212.5"},
		"views":       {strconv.FormatInt(deref(v.ViewCount), 10), "1000"},
		"height":      {strconv.FormatInt(deref(v.Height), 10), "1080"},
	}
	for k, c := range checks {
		if c[0] != c[1] {
			t.Errorf("%s: got %q, want %q", k, c[0], c[1])
		}
	}
	if v.InfoHash == nil || len(*v.InfoHash) != 64 {
		t.Errorf("info hash: %v", v.InfoHash)
	}
	if v.Size != 5 || v.MissingSince != nil {
		t.Errorf("size/missing: %d %v", v.Size, v.MissingSince)
	}
}

func TestScanTitleRules(t *testing.T) {
	f := newFixture(t)
	f.write("plain.mp4", "v")
	f.write("json.webm", "v")
	f.write("json.info.json", `{"id":"x1","extractor_key":"Vimeo","title":"Only Title"}`)
	f.write("toml.webm", "v")
	f.write("toml.info.json", sampleInfoJSON)
	f.write("toml.info.toml", "id = \"Curated_1\"\ntitle = \"Curated Title\"\nduration = 92")
	f.write("tomlonly.mkv", "v")
	f.write("tomlonly.info.toml", `title = "Toml Only"`)

	f.scan()
	vs := f.videos()
	want := map[string]string{
		"plain.mp4":    "plain.mp4",
		"json.webm":    "Only Title",
		"toml.webm":    "Curated Title",
		"tomlonly.mkv": "Toml Only",
	}
	for p, title := range want {
		if vs[p].Title != title {
			t.Errorf("%s: title %q, want %q", p, vs[p].Title, title)
		}
	}
	if deref(vs["json.webm"].YoutubeID) != "" {
		t.Errorf("non-youtube extractor got youtube id")
	}
	tv := vs["toml.webm"]
	if deref(tv.ExtractorID) != "Curated_1" || deref(tv.Duration) != 92 || deref(tv.Uploader) != "Rick" {
		t.Errorf("toml override: id=%q dur=%v uploader=%q", deref(tv.ExtractorID), deref(tv.Duration), deref(tv.Uploader))
	}

	f.setLib(func(l *models.PlaylistLibrary) { l.TitleFromFilename = true })
	res := f.scan()
	if res.Updated != 4 {
		t.Fatalf("changing title_from_filename must re-parse all videos: %+v", res)
	}
	vs = f.videos()
	want = map[string]string{
		"plain.mp4":    "plain",
		"json.webm":    "json",
		"toml.webm":    "Curated Title",
		"tomlonly.mkv": "Toml Only",
	}
	for p, title := range want {
		if vs[p].Title != title {
			t.Errorf("tff %s: title %q, want %q", p, vs[p].Title, title)
		}
	}
}

func TestScanBrokenSidecarOnlyAffectsVideo(t *testing.T) {
	f := newFixture(t)
	f.write("bad.mkv", "v")
	f.write("bad.info.json", `{"id": "x", "title": "Bro`)
	f.write("bad.description", "still read")
	f.write("badtoml.mkv", "v")
	f.write("badtoml.info.toml", `title = `)
	f.write("good.mkv", "v")
	f.write("good.info.json", sampleInfoJSON)
	f.write("comma.mkv", "v")
	f.write("comma.info.json", "{\"title\": \"Comma, \\\" ],\", \"tags\": [\"a\",\n ],\n}")
	f.write("weird.mkv", "v")
	f.write("weird.info.json", `{"title": "Weird", "duration": "12.5", "view_count": {"x": 1}, "tags": "nope", "width": null}`)

	res := f.scan()
	if res.Total != 5 || res.SidecarErrors != 2 {
		t.Fatalf("result: %+v", res)
	}
	vs := f.videos()
	if b := vs["bad.mkv"]; b.SidecarError == nil || !strings.Contains(*b.SidecarError, "info.json") || b.Title != "bad.mkv" || deref(b.Description) != "still read" {
		t.Errorf("bad: err=%v title=%q desc=%v", b.SidecarError, b.Title, b.Description)
	}
	if b := vs["badtoml.mkv"]; b.SidecarError == nil || !strings.Contains(*b.SidecarError, "info.toml") {
		t.Errorf("badtoml: err=%v", b.SidecarError)
	}
	if g := vs["good.mkv"]; g.SidecarError != nil || g.Title != "Full Title" {
		t.Errorf("good: err=%v title=%q", g.SidecarError, g.Title)
	}
	if c := vs["comma.mkv"]; c.SidecarError != nil || c.Title != `Comma, " ],` || deref(c.Tags) != `["a"]` {
		t.Errorf("trailing commas: err=%v title=%q tags=%v", c.SidecarError, c.Title, c.Tags)
	}
	if w := vs["weird.mkv"]; w.SidecarError != nil || w.Title != "Weird" || deref(w.Duration) != 12.5 || w.ViewCount != nil || w.Tags != nil {
		t.Errorf("weird: err=%v title=%q dur=%v views=%v tags=%v", w.SidecarError, w.Title, w.Duration, w.ViewCount, w.Tags)
	}
}

func TestScanIgnoresPartialDownloadsAndKnowsExtensions(t *testing.T) {
	f := newFixture(t)
	for _, n := range []string{
		"a.mkv", "b.MP4", "c.m4v", "d.mov", "e.webm", "f.avi", "g.flv", "h.wmv", "i.mpg", "j.mpeg",
		"part.f616.mp4", "part.f251.webm", "part.f251-drc.webm", "part.mp4.part", "part.temp.mkv", "part.part.mp4", "part.mkv.ytdl",
		"notes.txt", "x.info.json", ".hidden.mkv", "img.jpg",
	} {
		f.write(n, "v")
	}
	res := f.scan()
	if res.Total != 10 {
		var got []string
		for p := range f.videos() {
			got = append(got, p)
		}
		t.Fatalf("found %d videos: %v", res.Total, got)
	}
	if _, ok := f.videos()["b.MP4"]; !ok {
		t.Errorf("upper-case extension not found")
	}
}

func TestScanIncrementalAndMissing(t *testing.T) {
	f := newFixture(t)
	f.write("one.mkv", "v")
	f.write("one.info.json", sampleInfoJSON)
	f.write("two.mkv", "v")

	if res := f.scan(); res.New != 2 {
		t.Fatalf("first: %+v", res)
	}
	before := f.videos()

	res := f.scan()
	if res.Unchanged != 2 || res.New != 0 || res.Updated != 0 {
		t.Fatalf("second scan must not re-parse: %+v", res)
	}

	f.rewrite("one.info.json", strings.Replace(sampleInfoJSON, "Full Title", "New Title", 1))
	res = f.scan()
	if res.Updated != 1 || res.Unchanged != 1 {
		t.Fatalf("sidecar change: %+v", res)
	}
	after := f.videos()
	if after["one.mkv"].ID != before["one.mkv"].ID || after["one.mkv"].Title != "New Title" {
		t.Fatalf("update must keep id: %+v", after["one.mkv"])
	}
	if countEvents(f.events(), models.EventVideoTitleChanged) != 1 {
		t.Errorf("expected title event")
	}

	f.write("one.jpg", "thumb")
	if res := f.scan(); res.Updated != 1 {
		t.Fatalf("new thumbnail must re-parse: %+v", res)
	}
	if deref(f.videos()["one.mkv"].ThumbPath) != "one.jpg" {
		t.Errorf("thumbnail not picked up")
	}

	f.remove("two.mkv")
	if res := f.scan(); res.Missing != 1 {
		t.Fatalf("missing: %+v", res)
	}
	if f.videos()["two.mkv"].MissingSince == nil {
		t.Fatalf("missing_since not set")
	}
	if res := f.scan(); res.Missing != 0 {
		t.Fatalf("missing must be reported once: %+v", res)
	}

	f.write("two.mkv", "v")
	res = f.scan()
	if res.Returned != 1 || res.New != 0 {
		t.Fatalf("returned: %+v", res)
	}
	got := f.videos()["two.mkv"]
	if got.MissingSince != nil || got.ID != before["two.mkv"].ID {
		t.Fatalf("returned video: %+v", got)
	}

	evs := f.events()
	if countEvents(evs, models.EventVideoFound) != 2 || countEvents(evs, models.EventVideoMissing) != 1 || countEvents(evs, models.EventVideoReturned) != 1 {
		t.Errorf("events: %+v", evs)
	}
}

func TestScanEmptyFolderKeepsVideos(t *testing.T) {
	f := newFixture(t)
	f.write("one.mkv", "v")
	f.scan()
	f.remove("one.mkv")

	if _, err := f.svc.Scan(context.Background(), f.pl.ID, nil); err == nil {
		t.Fatal("expected error for a folder that suddenly has no videos")
	}
	if f.videos()["one.mkv"].MissingSince != nil {
		t.Fatal("video must not be marked missing")
	}
	lib, err := f.db.GetPlaylistLibrary(context.Background(), f.pl.ID)
	if err != nil {
		t.Fatal(err)
	}
	if lib.LastScanError == nil || lib.LastScanAt == nil {
		t.Fatalf("scan error not recorded: %+v", lib)
	}
	if countEvents(f.events(), models.EventLibraryScanFailed) != 1 {
		t.Errorf("expected scan-failed event")
	}
}

func TestScanMissingFolder(t *testing.T) {
	f := newFixture(t)
	f.setLib(func(l *models.PlaylistLibrary) { l.Path = filepath.Join(f.root, "nope") })
	if _, err := f.svc.Scan(context.Background(), f.pl.ID, nil); err == nil {
		t.Fatal("expected error")
	}
}

func TestScanRecursionAndFilter(t *testing.T) {
	f := newFixture(t)
	f.write("top.mkv", "v")
	f.write("sub/inner.mkv", "v")
	f.write("sub/inner.info.json", `{"title": "Inner"}`)
	f.write("sub/deeper/deep.mkv", "v")

	if res := f.scan(); res.Total != 1 {
		t.Fatalf("depth 0: %+v", res)
	}

	f.setLib(func(l *models.PlaylistLibrary) { l.RecursionDepth = 1 })
	f.scan()
	vs := f.videos()
	if vs["sub/inner.mkv"].Title != "Inner" || deref(vs["sub/inner.mkv"].InfoJSONPath) != "sub/inner.info.json" {
		t.Fatalf("depth 1: %+v", vs["sub/inner.mkv"])
	}
	if _, ok := vs["sub/deeper/deep.mkv"]; ok {
		t.Fatal("depth 1 must not reach depth 2")
	}

	f.setLib(func(l *models.PlaylistLibrary) { l.RecursionDepth = 5; l.FileFilter = "IN*" })
	res := f.scan()
	if res.Total != 1 || res.Missing != 1 {
		t.Fatalf("filter: %+v", res)
	}
}

func TestScanBulkEvents(t *testing.T) {
	f := newFixture(t)
	for i := range events.DefaultBatchThreshold + 2 {
		f.write("v"+strconv.Itoa(i)+".mkv", "v")
	}
	f.scan()
	evs := f.events()
	if n := countEvents(evs, models.EventVideoFound); n != 1 {
		t.Fatalf("expected one summary event, got %d", n)
	}
	if evs[0].VideoID != nil || !strings.Contains(evs[0].Text, "12") {
		t.Fatalf("summary event: %+v", evs[0])
	}
	vids, err := f.db.ListVideos(context.Background(), f.pl.ID)
	if err != nil || len(vids) != 12 {
		t.Fatalf("videos: %d %v", len(vids), err)
	}
	hist, err := f.db.ListVideoEvents(context.Background(), vids[0].ID, 10)
	if err != nil || len(hist) != 1 || hist[0].ID != evs[0].ID {
		t.Fatalf("history of a video in the summary: %+v %v", hist, err)
	}
}

func TestScanErrorTextKeepsCause(t *testing.T) {
	f := newFixture(t)
	f.setLib(func(l *models.PlaylistLibrary) { l.Path = filepath.Join(f.root, "nope") })
	_, _ = f.svc.Scan(context.Background(), f.pl.ID, nil)
	lib, err := f.db.GetPlaylistLibrary(context.Background(), f.pl.ID)
	if err != nil {
		t.Fatal(err)
	}
	if lib.LastScanError == nil || !strings.Contains(*lib.LastScanError, "no such file") {
		t.Fatalf("scan error: %v", deref(lib.LastScanError))
	}
}

func TestScanFollowsSymlinksOnlyInsideRoot(t *testing.T) {
	f := newFixture(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "out.mkv"), []byte("v"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.write("real/in.mkv", "v")
	for name, target := range map[string]string{
		"out.mkv":     filepath.Join(outside, "out.mkv"),
		"outdir":      outside,
		"in-link.mkv": filepath.Join(f.root, "real", "in.mkv"),
	} {
		if err := os.Symlink(target, filepath.Join(f.root, name)); err != nil {
			t.Fatal(err)
		}
	}
	f.setLib(func(l *models.PlaylistLibrary) { l.RecursionDepth = 2 })
	f.scan()
	vs := f.videos()
	if len(vs) != 2 {
		t.Fatalf("videos: %v", vs)
	}
	for _, p := range []string{"real/in.mkv", "in-link.mkv"} {
		if _, ok := vs[p]; !ok {
			t.Errorf("%s not found", p)
		}
	}
}

func TestScanOfDeletedPlaylist(t *testing.T) {
	f := newFixture(t)
	f.write("one.mkv", "v")
	f.write("two.mkv", "v")
	var once sync.Once
	_, err := f.svc.Scan(context.Background(), f.pl.ID, func(int, int) {
		once.Do(func() {
			if err := f.db.DeletePlaylist(context.Background(), f.pl.ID); err != nil {
				t.Error(err)
			}
		})
	})
	if !exerr.IsType(err, yotto.ErrEntityNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
	if n, err := f.db.ListVideos(context.Background(), f.pl.ID); err != nil || len(n) != 0 {
		t.Fatalf("videos of deleted playlist: %v %v", n, err)
	}
	if evs := f.events(); len(evs) != 0 {
		t.Errorf("events for a deleted playlist: %+v", evs)
	}
}

func TestScanJob(t *testing.T) {
	f := newFixture(t)
	f.write("one.mkv", "v")
	ctx := context.Background()

	j1, err := f.svc.EnqueueScan(ctx, f.pl.ID, jobs.Options{Trigger: models.JobTriggerSchedule})
	if err != nil {
		t.Fatal(err)
	}
	j2, err := f.svc.EnqueueScan(ctx, f.pl.ID, jobs.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if j1.ID != j2.ID || j2.Priority != jobs.PriorityManual {
		t.Fatalf("second enqueue must return the queued job with raised priority: %+v %+v", j1, j2)
	}
	if st, err := f.svc.ScanStates(ctx); err != nil || st[f.pl.ID] != "queued" {
		t.Fatalf("scan state: %v %v", st, err)
	}

	if err := f.jobs.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.jobs.Stop)
	deadline := time.Now().Add(5 * time.Second)
	for {
		j, err := f.db.GetJob(ctx, j1.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !j.Active() {
			if j.State != models.JobStateOK || j.Result == nil || *j.Result != "1 Videos, 1 neu" {
				t.Fatalf("finished job: %s %v %v", j.State, j.Result, j.Error)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("scan job did not finish")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if vids, _ := f.db.ListVideos(ctx, f.pl.ID); len(vids) != 1 {
		t.Fatalf("videos after scan job: %d", len(vids))
	}
}
