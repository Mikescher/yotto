package thumbexport

import (
	"bytes"
	"context"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/connections"
	"yotto/services/download/downloadtest"
	"yotto/services/events"
	"yotto/services/httpx"
	"yotto/services/jobs"
	"yotto/services/library"
	"yotto/services/live"
	"yotto/services/media"
)

type fixture struct {
	t     *testing.T
	ctx   context.Context
	db    *db.Database
	jobs  *jobs.Service
	lib   *library.Service
	media *media.Service
	svc   *Service
	conns *connections.Service
	root  string
	data  string
	pl    models.Playlist
	dry   bool
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	for _, p := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skip(p + " not installed")
		}
	}
	ctx := context.Background()
	f := &fixture{t: t, ctx: ctx, root: t.TempDir(), data: t.TempDir()}
	d, err := db.Open(ctx, filepath.Join(f.data, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	f.db = d

	now := time.Now()
	f.pl = models.Playlist{ID: models.NewPlaylistID(), Name: "Test", Sort: 10, Enabled: true, CreatedAt: now, UpdatedAt: now}
	lib := models.NewPlaylistLibrary(f.pl.ID)
	lib.Path = f.root
	lib.RecursionDepth = 2
	if err := d.CreatePlaylist(ctx, f.pl, &lib); err != nil {
		t.Fatal(err)
	}
	ev := events.New(d, nil)
	f.jobs = jobs.New(d, ev, live.New(), jobs.Config{LogDir: t.TempDir(), DryRun: func(context.Context) (bool, error) { return f.dry, nil }})
	f.conns = connections.New(d, ev, connections.Config{DataDir: t.TempDir()})
	f.lib = library.New(d, ev, f.jobs)
	cache := filepath.Join(f.data, "cache")
	f.media = media.New(d, f.jobs, media.Config{CacheDir: cache, TmpDir: t.TempDir()})
	f.svc = New(d, f.jobs, f.conns, f.lib, Config{TmpDir: t.TempDir(), CacheDir: cache, ReservedDirs: []string{f.data},
		WebDAVRetry: httpx.Backoff{Attempts: 1, Initial: time.Millisecond}})
	f.lib.AfterChanges = f.media.AfterScan
	f.media.AfterThumbs = f.svc.AfterThumbs
	if err := f.jobs.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.jobs.Stop)

	f.ffmpeg("-f", "lavfi", "-i", "testsrc=duration=4:size=1920x1080:rate=10", "-c:v", "mpeg4", "a.mp4")
	if err := os.Mkdir(filepath.Join(f.root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.ffmpeg("-f", "lavfi", "-i", "testsrc2=duration=3:size=480x270:rate=10", "-c:v", "mpeg4", "sub/b.mkv")
	f.ffmpeg("-f", "lavfi", "-i", "testsrc2=duration=3:size=480x270:rate=10", "-c:v", "mpeg4", "c.mp4")
	f.ffmpeg("-f", "lavfi", "-i", "color=c=red:size=400x300", "-frames:v", "1", "c.jpg")
	return f
}

func (f *fixture) ffmpeg(args ...string) {
	f.t.Helper()
	cmd := exec.Command("ffmpeg", append([]string{"-v", "error", "-nostdin", "-y"}, args...)...)
	cmd.Dir = f.root
	if out, err := cmd.CombinedOutput(); err != nil {
		f.t.Fatalf("ffmpeg %v: %v\n%s", args, err, out)
	}
}

// scanAndThumbs scans the library and waits for the media job it queues.
func (f *fixture) scanAndThumbs() {
	f.t.Helper()
	if _, err := f.lib.EnqueueScan(f.ctx, f.pl.ID, jobs.Options{}); err != nil {
		f.t.Fatal(err)
	}
	f.waitIdle()
}

func (f *fixture) configure(m models.PlaylistThumbExport) {
	f.t.Helper()
	m.PlaylistID, m.UpdatedAt = f.pl.ID, time.Now()
	if err := Validate(f.ctx, f.db, &m, []string{f.data}); err != nil {
		f.t.Fatal(err)
	}
	if err := f.db.SavePlaylistThumbExport(f.ctx, m); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) export() models.Job {
	f.t.Helper()
	j, err := f.svc.EnqueueRun(f.ctx, f.pl.ID, jobs.Options{})
	if err != nil {
		f.t.Fatal(err)
	}
	f.waitIdle()
	got, err := f.db.GetJob(f.ctx, j.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	return *got
}

// waitIdle waits until no job is queued or running (children included).
func (f *fixture) waitIdle() {
	f.t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for {
		active, err := f.db.ListJobs(f.ctx, db.JobFilter{States: []models.JobState{models.JobStateQueued, models.JobStateRunning}, Limit: 10})
		if err != nil {
			f.t.Fatal(err)
		}
		if len(active) == 0 {
			return
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("jobs did not finish: %v", active[0].Type)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (f *fixture) pending() int64 {
	f.t.Helper()
	n, err := f.db.CountThumbExportPending(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	return n[f.pl.ID]
}

func (f *fixture) video(rel string) models.Video {
	f.t.Helper()
	vids, err := f.db.ListVideos(f.ctx, f.pl.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, v := range vids {
		if v.RelPath == rel {
			return v
		}
	}
	f.t.Fatalf("video %s not found", rel)
	return models.Video{}
}

func (f *fixture) countEvents(typ models.EventType) int {
	f.t.Helper()
	evs, err := f.db.ListRecentEvents(f.ctx, 200)
	if err != nil {
		f.t.Fatal(err)
	}
	n := 0
	for _, e := range evs {
		if e.Type == typ {
			n++
		}
	}
	return n
}

func decodeImage(t *testing.T, raw []byte, wantFormat string) image.Config {
	t.Helper()
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("not an image: %v", err)
	}
	if format != wantFormat {
		t.Fatalf("format %s, want %s", format, wantFormat)
	}
	return cfg
}

// Acceptance: after a manual export into the library folder the next scan finds the files as sidecars, and the
// videos are no candidates any more.
func TestManualExportIntoLibrary(t *testing.T) {
	f := newFixture(t)
	f.configure(models.PlaylistThumbExport{Enabled: true, TargetPath: f.root, Mode: models.ThumbExportManual})
	f.scanAndThumbs()

	if n := f.pending(); n != 2 {
		t.Fatalf("pending = %d, want 2 (a.mp4 and sub/b.mkv; c.mp4 has a sidecar)", n)
	}
	if _, err := os.Stat(filepath.Join(f.root, "a.png")); err == nil {
		t.Fatal("manual mode must not export after thumbnail generation")
	}

	j := f.export()
	if j.State != models.JobStateOK {
		t.Fatalf("export job %s: %v", j.State, j.Error)
	}
	for rel, maxW := range map[string]int{"a.png": MaxWidth, "sub/b.png": 480} {
		raw, err := os.ReadFile(filepath.Join(f.root, rel))
		if err != nil {
			t.Fatalf("%s not written: %v", rel, err)
		}
		if cfg := decodeImage(t, raw, "png"); cfg.Width != maxW {
			t.Errorf("%s is %d px wide, want %d", rel, cfg.Width, maxW)
		}
	}
	if _, err := os.Stat(filepath.Join(f.root, "c.png")); err == nil {
		t.Error("video with sidecar must not get an exported thumbnail")
	}
	assertNoPartFiles(t, f.root)
	if n := f.countEvents(models.EventThumbExported); n != 2 {
		t.Errorf("%d thumb_exported events, want 2", n)
	}

	// the export queued a scan; it found the new sidecars
	if tp := f.video("a.mp4").ThumbPath; tp == nil || *tp != "a.png" {
		t.Fatalf("a.mp4 thumb sidecar = %v, want a.png", tp)
	}
	if tp := f.video("sub/b.mkv").ThumbPath; tp == nil || *tp != "sub/b.png" {
		t.Fatalf("sub/b.mkv thumb sidecar = %v, want sub/b.png", tp)
	}
	if n := f.pending(); n != 0 {
		t.Fatalf("pending after export and scan = %d", n)
	}
	cands, err := f.db.ListThumbExportCandidates(f.ctx, f.pl.ID, "|"+f.root)
	if err != nil || len(cands) != 0 {
		t.Fatalf("candidates after scan: %v %v", cands, err)
	}
}

// A file of the export name in the target is never overwritten; the video counts as done for that target.
func TestNeverOverwriteLocal(t *testing.T) {
	f := newFixture(t)
	target := t.TempDir()
	if err := os.WriteFile(filepath.Join(target, "a.jpg"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.configure(models.PlaylistThumbExport{Enabled: true, TargetPath: target, Format: models.ThumbExportJPG})
	f.scanAndThumbs()
	j := f.export()
	if j.State != models.JobStateOK {
		t.Fatalf("export job %s: %v", j.State, j.Error)
	}
	if raw, _ := os.ReadFile(filepath.Join(target, "a.jpg")); string(raw) != "keep" {
		t.Fatalf("existing file overwritten: %q", raw)
	}
	raw, err := os.ReadFile(filepath.Join(target, "sub", "b.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	decodeImage(t, raw, "jpeg")
	if j.Result == nil || *j.Result != "1 von 2 exportiert, 1 schon vorhanden" {
		t.Errorf("result %v", j.Result)
	}
	// outside the library: no sidecar, the records keep the videos from being exported again
	if n := f.pending(); n != 0 {
		t.Fatalf("pending = %d", n)
	}
	m, _ := f.db.GetPlaylistThumbExport(f.ctx, f.pl.ID)
	if m.LastSuccessAt == nil || m.LastError != nil {
		t.Fatalf("run state %+v", m)
	}

	// another target exports again
	other := t.TempDir()
	f.configure(models.PlaylistThumbExport{Enabled: true, TargetPath: other, Format: models.ThumbExportJPG})
	if n := f.pending(); n != 2 {
		t.Fatalf("pending for a new target = %d", n)
	}
}

// A thumbnail in another format counts as present (the scanner would see two sidecars), and part files a killed run
// left behind are removed.
func TestOtherFormatExistsAndLeftoversRemoved(t *testing.T) {
	f := newFixture(t)
	target := t.TempDir()
	if err := os.MkdirAll(filepath.Join(target, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"a.webp": "keep", "sub/.b.png.yotto-part": "half", "sub/.notes.txt.yotto-part": "other"} {
		if err := os.WriteFile(filepath.Join(target, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f.configure(models.PlaylistThumbExport{Enabled: true, TargetPath: target})
	f.scanAndThumbs()
	j := f.export()
	if j.State != models.JobStateOK {
		t.Fatalf("export job %s: %v", j.State, j.Error)
	}
	if _, err := os.Stat(filepath.Join(target, "a.png")); err == nil {
		t.Fatal("a.png written next to a.webp")
	}
	if _, err := os.Stat(filepath.Join(target, "sub", "b.png")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(target, "sub", ".b.png.yotto-part")); err == nil {
		t.Fatal("leftover part file kept")
	}
	if _, err := os.Stat(filepath.Join(target, "sub", ".notes.txt.yotto-part")); err != nil {
		t.Fatal("foreign part file removed")
	}
	if j.Result == nil || *j.Result != "1 von 2 exportiert, 1 schon vorhanden" {
		t.Errorf("result %v", j.Result)
	}
}

func TestWebDAVExport(t *testing.T) {
	f := newFixture(t)
	dav := downloadtest.NewDAV(t)
	dav.Add("Videos/Lib/a.png", []byte("keep"))
	c, err := f.conns.Create(f.ctx, models.ConnectionTypeWebDAV, "Cloud", map[string]string{"url": dav.URL(), "user": "mike", "password": "pw"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.configure(models.PlaylistThumbExport{Enabled: true, ConnectionID: &c.ID, TargetPath: "/Videos/Lib/"})
	f.scanAndThumbs()
	j := f.export()
	if j.State != models.JobStateOK {
		t.Fatalf("export job %s: %v", j.State, j.Error)
	}
	if raw, _ := dav.File("Videos/Lib/a.png"); string(raw) != "keep" {
		t.Fatalf("existing file overwritten: %q", raw)
	}
	raw, ok := dav.File("Videos/Lib/sub/b.png")
	if !ok {
		t.Fatalf("not uploaded: %v", dav.List("Videos/Lib/sub"))
	}
	decodeImage(t, raw, "png")
	if l := dav.List("Videos/Lib/sub"); len(l) != 1 {
		t.Errorf("leftovers in the target: %v", l)
	}
	if n := f.pending(); n != 0 {
		t.Fatalf("pending = %d", n)
	}
}

func TestDryRunOnlyLogs(t *testing.T) {
	f := newFixture(t)
	f.configure(models.PlaylistThumbExport{Enabled: true, TargetPath: f.root})
	f.scanAndThumbs()
	f.dry = true
	j := f.export()
	if j.State != models.JobStateOK || j.Result == nil || *j.Result != "Dry-Run: 2 Thumbnails nicht exportiert" {
		t.Fatalf("job %s %v %v", j.State, j.Result, j.Error)
	}
	for _, rel := range []string{"a.png", "sub/b.png"} {
		if _, err := os.Stat(filepath.Join(f.root, rel)); err == nil {
			t.Errorf("%s written in a dry run", rel)
		}
	}
	if n := f.pending(); n != 2 {
		t.Fatalf("pending after dry run = %d", n)
	}
	if n := f.countEvents(models.EventThumbExported); n != 0 {
		t.Errorf("%d events in a dry run", n)
	}
}

// Automatic mode exports right after the media job created the thumbnails.
func TestAutoMode(t *testing.T) {
	f := newFixture(t)
	f.configure(models.PlaylistThumbExport{Enabled: true, TargetPath: f.root, Mode: models.ThumbExportAuto})
	f.scanAndThumbs()
	for _, rel := range []string{"a.png", "sub/b.png"} {
		if _, err := os.Stat(filepath.Join(f.root, rel)); err != nil {
			t.Errorf("%s not exported automatically: %v", rel, err)
		}
	}
	if tp := f.video("a.mp4").ThumbPath; tp == nil || *tp != "a.png" {
		t.Fatalf("a.mp4 thumb sidecar = %v", tp)
	}
	if n := f.pending(); n != 0 {
		t.Fatalf("pending = %d", n)
	}
	exports, err := f.db.ListJobs(f.ctx, db.JobFilter{Types: []string{TypePlaylist}, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	// the media job after the rescan renders thumbnails from the sidecars, the export then finds nothing to do
	if len(exports) != 2 || exports[0].ParentID == nil {
		t.Fatalf("export jobs %v", exports)
	}
	if n := f.countEvents(models.EventThumbExported); n != 2 {
		t.Fatalf("%d thumb_exported events", n)
	}
	a := f.video("a.mp4")
	if a.ThumbSig == nil || !strings.HasPrefix(*a.ThumbSig, "png-") {
		t.Fatalf("thumb sig of a.mp4 = %v", a.ThumbSig)
	}
	m, err := f.db.GetCacheEntry(f.ctx, a.CacheHash(), models.CacheKindThumb, models.ThumbVariant(models.ThumbMedium, *a.ThumbSig))
	if err != nil || m == nil || m.Path == nil || m.Meta == nil || !strings.Contains(*m.Meta, `"source":"a.png"`) {
		t.Fatalf("thumbnail of a.mp4 from the exported sidecar: %+v %v", m, err)
	}

	// a rescan without changes starts nothing new; the frame thumbnails of before are orphans
	f.scanAndThumbs()
	if again, err := f.db.ListJobs(f.ctx, db.JobFilter{Types: []string{TypePlaylist}, Limit: 10}); err != nil || len(again) != 2 {
		t.Fatalf("export jobs after a rescan: %d %v", len(again), err)
	}
	res, err := f.media.ReconcileCache(f.ctx, nopLog{})
	if err != nil || res.Unowned != 4 {
		t.Fatalf("frame thumbnails of a.mp4 and sub/b.mkv must be orphaned: %+v %v", res, err)
	}
	if n := f.pending(); n != 0 {
		t.Fatalf("pending after the cleanup = %d", n)
	}
}

type nopLog struct{}

func (nopLog) Logf(string, ...any)         {}
func (nopLog) Warnf(string, ...any)        {}
func (nopLog) Errorf(string, ...any)       {}
func (nopLog) LogCommand(string, []string) {}
func (nopLog) LogOutput(string)            {}

func TestValidate(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	data := t.TempDir()
	for _, m := range []models.PlaylistThumbExport{
		{Enabled: true},
		{Enabled: true, TargetPath: "relative/path"},
		{Enabled: true, TargetPath: filepath.Join(data, "x")},
		{Enabled: true, TargetPath: "/x", Format: "gif"},
		{Enabled: true, TargetPath: "/x", Mode: "sometimes"},
		{Enabled: true, TargetPath: "a/../b", ConnectionID: new(models.ConnectionID("CONnope"))},
	} {
		if err := Validate(ctx, d, &m, []string{data}); err == nil {
			t.Errorf("%+v accepted", m)
		}
	}
	ok := models.PlaylistThumbExport{TargetPath: " /data/videos/ "}
	if err := Validate(ctx, d, &ok, []string{data}); err != nil || ok.TargetPath != "/data/videos" || ok.Format != models.ThumbExportPNG || ok.Mode != models.ThumbExportManual {
		t.Fatalf("%+v %v", ok, err)
	}
}

func assertNoPartFiles(t *testing.T, dir string) {
	t.Helper()
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Ext(p) == ".yotto-part" {
			t.Errorf("part file left: %s", p)
		}
		return nil
	})
}
