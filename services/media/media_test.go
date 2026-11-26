package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/jobs"
	"yotto/services/library"
	"yotto/services/live"
)

func TestPreviewTimes(t *testing.T) {
	cases := []struct {
		dur    float64
		frames int
		step   float64
	}{
		{0, 0, 0},
		{-3, 0, 0},
		{10, 8, 1.25},
		{30, 8, 3.75},
		{40, 8, 5},
		{100, 20, 5},
		{101, 21, 5},
		{159, 32, 5},
		{160, 32, 5},
		{1000, 32, 31.25},
		{7200, 32, 225},
	}
	for _, c := range cases {
		step, times := PreviewTimes(c.dur)
		if len(times) != c.frames || (c.frames > 0 && step != c.step) {
			t.Errorf("dur %v: %d frames step %v, want %d / %v", c.dur, len(times), step, c.frames, c.step)
			continue
		}
		for i, ts := range times {
			if ts >= c.dur || (i > 0 && ts <= times[i-1]) {
				t.Errorf("dur %v: frame %d at %v out of order or not before the end", c.dur, i, ts)
			}
		}
		if c.frames > 0 && times[0] != 0 {
			t.Errorf("dur %v: first frame at %v", c.dur, times[0])
		}
	}
}

func TestSpriteGrid(t *testing.T) {
	for _, c := range []struct{ n, cols, rows int }{{0, 0, 0}, {1, 1, 1}, {5, 5, 1}, {8, 8, 1}, {9, 8, 2}, {20, 8, 3}, {32, 8, 4}} {
		if cols, rows := SpriteGrid(c.n); cols != c.cols || rows != c.rows {
			t.Errorf("SpriteGrid(%d) = %d×%d, want %d×%d", c.n, cols, rows, c.cols, c.rows)
		}
	}

	// frame i is filled with grey level 20·(i+1); cells after the last frame stay black
	frames := make([]image.Image, 10)
	for i := range frames {
		img := image.NewRGBA(image.Rect(0, 0, FrameW, FrameH))
		for p := 0; p < len(img.Pix); p += 4 {
			img.Pix[p], img.Pix[p+1], img.Pix[p+2], img.Pix[p+3] = uint8(20*(i+1)), uint8(20*(i+1)), uint8(20*(i+1)), 255
		}
		frames[i] = img
	}
	cols, rows := SpriteGrid(len(frames))
	sp := ComposeSprite(frames, cols, rows)
	if b := sp.Bounds(); b.Dx() != 8*FrameW || b.Dy() != 2*FrameH {
		t.Fatalf("sprite size %v", b)
	}
	for i := range 16 {
		x, y := (i%cols)*FrameW+FrameW/2, (i/cols)*FrameH+FrameH/2
		want := uint8(0)
		if i < len(frames) {
			want = uint8(20 * (i + 1))
		}
		if got := sp.RGBAAt(x, y); got.R != want || got.A != 255 {
			t.Errorf("cell %d: %v, want grey %d", i, got, want)
		}
	}
}

func TestFillMissing(t *testing.T) {
	a := image.NewRGBA(image.Rect(0, 0, 1, 1))
	b := image.NewRGBA(image.Rect(0, 0, 2, 2))
	frames := []image.Image{nil, a, nil, b, nil}
	fillMissing(frames)
	if frames[0] != a || frames[2] != a || frames[4] != b {
		t.Fatalf("gaps must take the previous (or first) frame: %v", frames)
	}
}

func TestStaleness(t *testing.T) {
	mt := time.UnixMilli(1_700_000_000_000)
	src := Source{ID: "VIDabc", Size: 100, MTime: mt, Hash: strings.Repeat("a", 64), ThumbSig: models.ThumbSigFrame}
	thumbs := func(sig string, failed bool) []models.CacheEntry {
		var res []models.CacheEntry
		for _, v := range []string{models.ThumbSmall, models.ThumbMedium} {
			e := models.CacheEntry{Hash: src.Hash, Kind: models.CacheKindThumb, Variant: models.ThumbVariant(v, sig)}
			if failed {
				e.Error = new("boom")
			} else {
				e.Path = new("thumb/aa/x.webp")
			}
			res = append(res, e)
		}
		return res
	}

	if !ThumbStale(src, nil) {
		t.Error("no entries must be stale")
	}
	if ThumbStale(src, thumbs("f", false)) {
		t.Error("frame thumbnail must not be stale")
	}
	if !ThumbStale(src, thumbs("f", false)[:1]) {
		t.Error("a missing variant must be stale")
	}
	sig := models.ThumbSig("jpg", 1234, mt)
	if sig != "jpg-ya-loyw3v28" {
		t.Errorf("ThumbSig = %s", sig)
	}
	withSidecar := src
	withSidecar.ThumbPath, withSidecar.ThumbSig = new("x.jpg"), sig
	if !ThumbStale(withSidecar, thumbs("f", false)) {
		t.Error("a new sidecar must not use the frame thumbnail")
	}
	if ThumbStale(withSidecar, append(thumbs("f", false), thumbs(sig, false)...)) {
		t.Error("thumbnail of the current sidecar must not be stale")
	}
	if !ThumbStale(withSidecar, thumbs(models.ThumbSig("jpg", 1234, mt.Add(time.Second)), false)) ||
		!ThumbStale(withSidecar, thumbs(models.ThumbSig("png", 1234, mt), false)) {
		t.Error("a replaced sidecar must not use the old thumbnail")
	}
	if ThumbStale(src, thumbs("f", true)) || !ThumbFailed(src, thumbs("f", true)) || ThumbFailed(withSidecar, thumbs("f", true)) {
		t.Error("a stored failure is neither stale nor retried by default, and belongs to its source")
	}
	unscanned := withSidecar
	unscanned.ThumbSig = ""
	if (&videoState{src: unscanned}).needThumb(Want{Thumb: true, Force: true}) {
		t.Error("no thumbnail before the scan recorded the sidecar signature")
	}

	pv := []models.CacheEntry{{Hash: src.Hash, Kind: models.CacheKindPreview, Path: new("p.jpg")}}
	if PreviewStale(pv) || !PreviewStale(nil) || PreviewFailed(pv) {
		t.Error("preview staleness")
	}
	st := &videoState{src: src, probe: &models.VideoProbe{SourceSize: 100, SourceMTime: mt, Error: new("x")}, entries: pv}
	if st.needProbe(Want{}) || !st.needProbe(Want{Retry: true}) || !st.needProbe(Want{Force: true}) {
		t.Error("probe needs: fresh failure only with retry/force")
	}
	if st.needPreview(Want{Preview: false, Force: true}) || st.needPreview(Want{Preview: true}) || !st.needPreview(Want{Preview: true, Force: true}) {
		t.Error("preview needs")
	}
	noHash := &videoState{src: Source{ID: "VIDabc", Size: 100, MTime: mt}}
	if noHash.needThumb(Want{Thumb: true, Force: true}) || noHash.needPreview(Want{Preview: true, Force: true}) {
		t.Error("nothing is generated without a file hash")
	}
}

func TestParseProbe(t *testing.T) {
	raw := `{"streams":[
		{"codec_type":"video","codec_name":"mjpeg","width":600,"height":600,"disposition":{"attached_pic":1}},
		{"codec_type":"video","codec_name":"vp9","width":1920,"height":1080,"avg_frame_rate":"30000/1001","disposition":{"attached_pic":0}},
		{"codec_type":"audio","codec_name":"opus","disposition":{"attached_pic":0}}],
		"format":{"format_name":"matroska,webm","duration":"212.345000","bit_rate":"1500000"}}`
	p, err := parseProbe([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if *p.VCodec != "vp9" || *p.ACodec != "opus" || *p.Width != 1920 || *p.Height != 1080 || *p.Duration != 212.345 ||
		*p.Container != "matroska,webm" || *p.FPS != 29.97 || *p.Bitrate != 1500000 {
		t.Fatalf("parsed %+v", p)
	}
	if _, err := parseProbe([]byte(`{"streams":[],"format":{}}`)); err == nil {
		t.Fatal("no streams must fail")
	}
}

// ---------- job with real ffmpeg ----------

type fixture struct {
	t     *testing.T
	ctx   context.Context
	db    *db.Database
	jobs  *jobs.Service
	lib   *library.Service
	media *Service
	root  string
	cache string
	pl    models.Playlist
}

func requireFFmpeg(t *testing.T) {
	t.Helper()
	for _, p := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skip(p + " not installed")
		}
	}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })

	f := &fixture{t: t, ctx: ctx, db: d, root: t.TempDir(), cache: t.TempDir()}
	now := time.Now()
	f.pl = models.Playlist{ID: models.NewPlaylistID(), Name: "Test", Sort: 10, Enabled: true, CreatedAt: now, UpdatedAt: now}
	lib := models.NewPlaylistLibrary(f.pl.ID)
	lib.Path = f.root
	if err := d.CreatePlaylist(ctx, f.pl, &lib); err != nil {
		t.Fatal(err)
	}
	ev := events.New(d, nil)
	f.jobs = jobs.New(d, ev, live.New(), jobs.Config{LogDir: t.TempDir()})
	f.lib = library.New(d, ev, f.jobs)
	f.media = New(d, f.jobs, Config{CacheDir: f.cache, TmpDir: t.TempDir()})
	if err := f.jobs.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.jobs.Stop)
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

func (f *fixture) scan() {
	f.t.Helper()
	if _, err := f.lib.Scan(f.ctx, f.pl.ID, nil); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) runPlaylist(retry bool) models.Job {
	f.t.Helper()
	j, err := f.media.EnqueuePlaylist(f.ctx, f.pl.ID, false, retry, jobs.Options{})
	if err != nil {
		f.t.Fatal(err)
	}
	return f.wait(j.ID)
}

func (f *fixture) wait(id models.JobID) models.Job {
	f.t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		j, err := f.db.GetJob(f.ctx, id)
		if err != nil {
			f.t.Fatal(err)
		}
		if !j.Active() {
			return *j
		}
		if time.Now().After(deadline) {
			f.t.Fatal("media job did not finish")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (f *fixture) video(name string) models.Video {
	f.t.Helper()
	vids, err := f.db.ListVideos(f.ctx, f.pl.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, v := range vids {
		if v.RelPath == name {
			return v
		}
	}
	f.t.Fatalf("video %s not found", name)
	return models.Video{}
}

func (f *fixture) entry(v models.Video, kind models.CacheKind, variant string) models.CacheEntry {
	f.t.Helper()
	e, err := f.db.GetCacheEntry(f.ctx, v.CacheHash(), kind, variant)
	if err != nil || e == nil {
		f.t.Fatalf("cache entry %s/%s of %s: %v", kind, variant, v.RelPath, err)
	}
	return *e
}

func listDir(t *testing.T, dir string) []string {
	t.Helper()
	var res []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			res = append(res, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(res)
	return res
}

func TestPlaylistJob(t *testing.T) {
	requireFFmpeg(t)
	f := newFixture(t)

	// a.mkv: 20 s test pattern without sidecar; b.mp4: 3 s with a sidecar image; c.mkv: not a video
	f.ffmpeg("-f", "lavfi", "-i", "testsrc=duration=20:size=640x360:rate=10", "-f", "lavfi", "-i", "sine=duration=20",
		"-c:v", "mpeg4", "-c:a", "aac", "-shortest", "a.mkv")
	f.ffmpeg("-f", "lavfi", "-i", "testsrc2=duration=3:size=480x270:rate=10", "-c:v", "mpeg4", "b.mp4")
	f.ffmpeg("-f", "lavfi", "-i", "color=c=red:size=400x300", "-frames:v", "1", "b.jpg")
	if err := os.WriteFile(filepath.Join(f.root, "c.mkv"), []byte("definitely not matroska"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.scan()
	libFiles := listDir(t, f.root)

	j := f.runPlaylist(false)
	if j.State != models.JobStateOK {
		t.Fatalf("job %s: %v", j.State, j.Error)
	}
	if j.Result == nil || *j.Result != "2 Thumbnails, 2 Previews, 2 Probes, 3 Prüfsummen, 3 Fehler" {
		t.Fatalf("result %v", j.Result)
	}
	if got := listDir(t, f.root); len(got) != len(libFiles) {
		t.Fatalf("library folder changed: %v → %v", libFiles, got)
	}

	a, b, c := f.video("a.mkv"), f.video("b.mp4"), f.video("c.mkv")
	if a.CacheHash() != sha256File(t, filepath.Join(f.root, "a.mkv")) || *a.FileHashSize != a.Size || !a.FileHashMTime.Equal(a.MTime) {
		t.Fatalf("hash of a: %v %v %v", a.FileHash, a.FileHashSize, a.FileHashMTime)
	}

	pa, err := f.db.GetVideoProbe(f.ctx, a.ID)
	if err != nil || pa == nil || pa.Error != nil || pa.Duration == nil || *pa.Duration < 19.9 || *pa.VCodec != "mpeg4" || *pa.ACodec != "aac" || *pa.Width != 640 {
		t.Fatalf("probe of a: %+v %v", pa, err)
	}
	if pc, _ := f.db.GetVideoProbe(f.ctx, c.ID); pc == nil || pc.Error == nil {
		t.Fatalf("probe failure of c must be stored: %+v", pc)
	}

	// a: ~20 s → step min(max(20/32, 5), 20/8) = 2.5 → 8 frames in one row
	pe := f.entry(a, models.CacheKindPreview, "")
	meta := models.ParsePreviewMeta(pe.Meta)
	if pe.Path == nil || meta == nil || meta.Frames != 8 || meta.Cols != 8 || meta.Rows != 1 || meta.Step < 2.49 || meta.Step > 2.52 || meta.Times[7] < 17.4 {
		t.Fatalf("preview of a: %+v %+v", pe, meta)
	}
	fh, err := os.Open(filepath.Join(f.cache, *pe.Path))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(fh)
	_ = fh.Close()
	if err != nil || cfg.Width != 8*FrameW || cfg.Height != FrameH {
		t.Fatalf("sprite of a: %+v %v", cfg, err)
	}
	if *pe.Path != "preview/"+a.CacheHash()[:2]+"/"+a.CacheHash()+".jpg" {
		t.Fatalf("preview path %s", *pe.Path)
	}

	if *a.ThumbSig != models.ThumbSigFrame || *b.ThumbSig == models.ThumbSigFrame || !strings.HasPrefix(*b.ThumbSig, "jpg-") {
		t.Fatalf("thumb sigs %s / %s", *a.ThumbSig, *b.ThumbSig)
	}
	ta := f.entry(a, models.CacheKindThumb, "s-f")
	if ta.Path == nil || thumbMetaSource(ta.Meta) != "" || ta.Size == 0 {
		t.Fatalf("thumb of a: %+v", ta)
	}
	tb := f.entry(b, models.CacheKindThumb, "m-"+*b.ThumbSig)
	if tb.Path == nil || thumbMetaSource(tb.Meta) != "b.jpg" {
		t.Fatalf("thumb of b must come from the sidecar: %+v", tb)
	}
	assertWebP(t, filepath.Join(f.cache, *tb.Path))
	for _, k := range []models.CacheKind{models.CacheKindThumb, models.CacheKindPreview} {
		variant := ""
		if k == models.CacheKindThumb {
			variant = "s-f"
		}
		if e := f.entry(c, k, variant); e.Path != nil || e.Error == nil {
			t.Fatalf("failure of c must be stored as %s entry: %+v", k, e)
		}
	}

	evs, err := f.db.ListRecentEvents(f.ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[models.EventType]int{}
	for _, e := range evs {
		counts[e.Type]++
	}
	if counts[models.EventThumbCreated] != 2 || counts[models.EventPreviewCreated] != 2 {
		t.Fatalf("events: %v", counts)
	}

	// nothing changed: failures are not retried, nothing regenerated
	j = f.runPlaylist(false)
	if j.State != models.JobStateOK || *j.Result != "nichts zu tun" {
		t.Fatalf("second run: %s %v", j.State, j.Result)
	}

	// a new mtime only costs a new hash (and probe): the content and with it the cache stays
	later := a.MTime.Add(time.Hour)
	if err := os.Chtimes(filepath.Join(f.root, "a.mkv"), later, later); err != nil {
		t.Fatal(err)
	}
	f.scan()
	if f.video("a.mkv").FileHash != nil {
		t.Fatal("the scanner must clear the hash of a changed file")
	}
	j = f.runPlaylist(false)
	if j.State != models.JobStateOK || *j.Result != "1 Probe, 1 Prüfsumme" {
		t.Fatalf("run after touch: %s %v", j.State, j.Result)
	}
	if pe2 := f.entry(f.video("a.mkv"), models.CacheKindPreview, ""); pe2.Version() != pe.Version() || *pe2.Path != *pe.Path {
		t.Fatalf("preview regenerated after touch: %+v", pe2)
	}

	// retry tries the stored failures again; when every attempt fails the job fails
	j = f.runPlaylist(true)
	if j.State != models.JobStateFailed {
		t.Fatalf("retry of the broken file only: %s %v", j.State, j.Result)
	}

	files := listDir(t, f.cache)
	want := []string{
		filepath.Join("preview", a.CacheHash()[:2], a.CacheHash()+".jpg"),
		filepath.Join("preview", b.CacheHash()[:2], b.CacheHash()+".jpg"),
		filepath.Join("thumb", a.CacheHash()[:2], a.CacheHash()+"-s-f.webp"),
		filepath.Join("thumb", b.CacheHash()[:2], b.CacheHash()+"-m-"+*b.ThumbSig+".webp"),
	}
	for _, w := range want {
		if !contains(files, w) {
			t.Fatalf("cache files %v lack %s", files, w)
		}
	}
	if len(files) != 6 {
		t.Fatalf("cache must hold 2 sprites + 4 thumbnails, no temp files: %v", files)
	}
}

func TestVideoJobForce(t *testing.T) {
	requireFFmpeg(t)
	f := newFixture(t)
	f.ffmpeg("-f", "lavfi", "-i", "testsrc=duration=2:size=320x240:rate=10", "-c:v", "mpeg4", "v.mp4")
	f.scan()
	v := f.video("v.mp4")

	j, err := f.media.EnqueueVideo(f.ctx, v.ID, false, jobs.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if j = f.wait(j.ID); j.State != models.JobStateOK || *j.Result != "1 Thumbnail, 1 Preview, 1 Probe, 1 Prüfsumme" {
		t.Fatalf("video job: %s %v %v", j.State, j.Result, j.Error)
	}
	v = f.video("v.mp4")
	first := f.entry(v, models.CacheKindPreview, "")
	time.Sleep(5 * time.Millisecond)

	j, err = f.media.EnqueueVideo(f.ctx, v.ID, true, jobs.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if j = f.wait(j.ID); j.State != models.JobStateOK || *j.Result != "1 Thumbnail, 1 Preview, 1 Probe" {
		t.Fatalf("forced video job: %s %v", j.State, j.Result)
	}
	if again := f.entry(v, models.CacheKindPreview, ""); !again.CreatedAt.After(first.CreatedAt) || again.Version() == first.Version() {
		t.Fatal("force must regenerate and change the version")
	}
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// assertWebP only checks the RIFF/WEBP header; the standard library has no WebP decoder.
func assertWebP(t *testing.T, p string) {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		t.Fatalf("%s is not a WebP file", p)
	}
}

func sha256File(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
