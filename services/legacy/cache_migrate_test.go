package legacy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image/color"
	"image/jpeg"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"testing"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/media"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

type migrateFixture struct {
	t      *testing.T
	ctx    context.Context
	d      *db.Database
	legacy string
	cache  string
	opt    CacheMigrateOptions
	videos map[string]models.Video
}

const legacyRoot = "/data/Youtube/Favorites"

func newMigrateFixture(t *testing.T) *migrateFixture {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	ctx := context.Background()
	base := t.TempDir()
	d, err := db.Open(ctx, filepath.Join(base, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })

	f := &migrateFixture{t: t, ctx: ctx, d: d, legacy: filepath.Join(base, "legacy"), cache: filepath.Join(base, "cache"), videos: map[string]models.Video{}}
	if err := os.MkdirAll(f.legacy, 0o755); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	pl := models.Playlist{ID: models.NewPlaylistID(), Name: "Favorites", Sort: 10, Enabled: true, CreatedAt: now, UpdatedAt: now}
	lib := models.NewPlaylistLibrary(pl.ID)
	lib.Path = filepath.Join(base, "Youtube", "Favorites")
	if err := d.CreatePlaylist(ctx, pl, &lib); err != nil {
		t.Fatal(err)
	}

	mt := time.UnixMilli(now.Add(-time.Hour).UnixMilli())
	add := func(rel string, dur *float64, thumb *string, missing bool) {
		v := models.Video{
			ID: models.NewVideoID(), PlaylistID: pl.ID, RelPath: rel, Size: 1000 + int64(len(f.videos)), MTime: mt, ScanSig: "x",
			Title: rel, Duration: dur, ThumbPath: thumb, FirstSeenAt: now, UpdatedAt: now,
		}
		if missing {
			v.MissingSince = new(now)
		}
		if err := db.InsertVideo(ctx, d.SQ(), v); err != nil {
			t.Fatal(err)
		}
		f.videos[rel] = v
	}
	add("a.mkv", new(100.0), new("a.jpg"), false)
	add("sub/b.mkv", nil, nil, false)
	add("c.mkv", new(50.0), nil, true)
	add("d.mkv", new(50.0), nil, false)

	f.opt = CacheMigrateOptions{
		Runconf:   &Runconf{Paths: []RunconfPath{{Name: "Favorites", Path: legacyRoot}}},
		Maps:      []PathMapping{{From: "/data/Youtube", To: filepath.Join(base, "Youtube")}},
		LegacyDir: f.legacy,
		CacheDir:  f.cache,
	}
	return f
}

func (f *migrateFixture) hash(rel string) string {
	return LegacyHash(LegacyVideoPath(legacyRoot, rel))
}

func (f *migrateFixture) write(name string, data []byte) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.legacy, name), data, 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *migrateFixture) webp(w int, h int) []byte {
	f.t.Helper()
	dir := f.t.TempDir()
	out := filepath.Join(dir, "x.webp")
	cmd := exec.Command("ffmpeg", "-v", "error", "-nostdin", "-y", "-f", "lavfi", "-i", "color=c=red:s="+strconv.Itoa(w)+"x"+strconv.Itoa(h), "-frames:v", "1", "-c:v", "libwebp", out)
	if o, err := cmd.CombinedOutput(); err != nil {
		f.t.Skipf("ffmpeg cannot write WebP: %v %s", err, o)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		f.t.Fatal(err)
	}
	return b
}

func (f *migrateFixture) run(dry bool) *CacheMigrateReport {
	f.t.Helper()
	opt := f.opt
	opt.DryRun = dry
	var d *db.Database
	if !dry {
		d = f.d
	}
	rep, err := MigrateCache(f.ctx, f.d.SQ(), d, opt)
	if err != nil {
		f.t.Fatal(err)
	}
	return rep
}

// snapshot lists every file below dir with size, mtime and content hash.
func snapshot(t *testing.T, dir string) []string {
	t.Helper()
	var res []string
	_ = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		fi, err := e.Info()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		h := sha256.Sum256(b)
		res = append(res, p+" "+fi.ModTime().String()+" "+hex.EncodeToString(h[:]))
		return nil
	})
	sort.Strings(res)
	return res
}

func (f *migrateFixture) count(table string) int64 {
	f.t.Helper()
	type row struct {
		N int64 `db:"n"`
	}
	r, err := sq.QuerySingle[row](f.ctx, f.d.SQ(), "SELECT COUNT(*) AS n FROM "+table, sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		f.t.Fatal(err)
	}
	return r.N
}

func TestMigrateCache(t *testing.T) {
	f := newMigrateFixture(t)

	frames := make([][]byte, 20)
	for i := range frames {
		frames[i] = testJPEG(t, 480, 270, color.RGBA{R: uint8(10 * i), G: 80, B: 160})
	}
	f.write("prev_"+f.hash("a.mkv")+".dat", writePreviewDat(frames))
	f.write("prev_"+f.hash("sub/b.mkv")+".dat", writePreviewDat(frames[:8]))
	f.write("prev_"+f.hash("c.mkv")+".dat", writePreviewDat(frames[:8]))
	f.write("prev_"+f.hash("d.mkv")+".dat", []byte("garbage"))
	f.write("prev_"+LegacyHash("/data/Youtube/Gone/x.mkv")+".dat", writePreviewDat(frames[:8]))

	mBlob := f.webp(320, 180)
	orig := testJPEG(t, 1280, 720, color.RGBA{R: 200, G: 30, B: 30})
	f.write("thumb_"+f.hash("a.mkv")+".dat", writeThumbDat(time.Now(), [4][]byte{[]byte("xs"), []byte("s"), mBlob, orig}, 110))
	f.write("thumb_"+f.hash("sub/b.mkv")+".dat", writeThumbDat(time.Now(), [4][]byte{nil, nil, mBlob, orig}, 110))

	stream := append([]byte{0x1A, 0x45, 0xDF, 0xA3}, bytes.Repeat([]byte("webm"), 100)...)
	f.write("stream_"+f.hash("a.mkv")+".webm", stream)
	f.write("notes.txt", []byte("x"))

	// dry run: statistics only
	before := snapshot(t, f.legacy)
	rep := f.run(true)
	check := func(rep *CacheMigrateReport, kind LegacyKind, migrated, present, skipped, failed, orphans int) {
		t.Helper()
		k := rep.Kinds[kind]
		if k.Migrated != migrated || k.Present != present || k.SkippedTotal() != skipped || k.Failed != failed || k.Orphans() != orphans {
			t.Errorf("%s: migrated %d present %d skipped %v failed %d orphans %d", kind, k.Migrated, k.Present, k.Skipped, k.Failed, k.Orphans())
		}
	}
	check(rep, LegacyPreview, 1, 0, 1, 1, 2)
	check(rep, LegacyThumb, 1, 0, 1, 0, 0)
	check(rep, LegacyStream, 1, 0, 0, 0, 0)
	if rep.Kinds[LegacyPreview].Skipped[SkipNoDuration] != 1 || rep.Kinds[LegacyThumb].Skipped[SkipNoSidecar] != 1 {
		t.Errorf("skip reasons %v %v", rep.Kinds[LegacyPreview].Skipped, rep.Kinds[LegacyThumb].Skipped)
	}
	if len(rep.Unknown) != 1 || len(rep.Failures) != 1 || rep.Failures[0].VideoID != f.videos["d.mkv"].ID {
		t.Errorf("unknown %v failures %+v", rep.Unknown, rep.Failures)
	}
	if files, matched := rep.Totals(); files != 8 || matched != 6 {
		t.Errorf("totals %d / %d", matched, files)
	}
	if after := snapshot(t, f.legacy); !equalStrings(before, after) {
		t.Error("dry run changed the legacy cache")
	}
	if _, err := os.Stat(f.cache); !os.IsNotExist(err) {
		t.Error("dry run created the cache dir")
	}
	if n := f.count("cache_entries"); n != 0 {
		t.Errorf("dry run wrote %d cache entries", n)
	}
	if n := f.count("events"); n != 0 {
		t.Errorf("dry run wrote %d events", n)
	}

	// real run
	rep = f.run(false)
	check(rep, LegacyPreview, 1, 0, 1, 1, 2)
	check(rep, LegacyThumb, 1, 0, 1, 0, 0)
	check(rep, LegacyStream, 1, 0, 0, 0, 0)

	a := f.videos["a.mkv"]
	entries, err := f.d.ListCacheEntries(f.ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	src := media.Source{ID: a.ID, Size: a.Size, MTime: a.MTime, ThumbPath: a.ThumbPath}
	if media.PreviewStale(src, entries) || media.ThumbStale(src, entries) {
		t.Errorf("migrated preview/thumb count as stale: %+v", entries)
	}
	byKey := map[string]models.CacheEntry{}
	for _, e := range entries {
		byKey[string(e.Kind)+"/"+e.Variant] = e
	}

	pv := byKey["preview/"]
	pm := models.ParsePreviewMeta(pv.Meta)
	if pm == nil || pm.Frames != 20 || pm.Cols != 8 || pm.Rows != 3 || pm.Step != 5 || pv.Path == nil || *pv.Path != media.CachePath(models.CacheKindPreview, a.ID, "", ".jpg") {
		t.Fatalf("preview entry %+v meta %+v", pv, pm)
	}
	fh, err := os.Open(filepath.Join(f.cache, *pv.Path))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(fh)
	_ = fh.Close()
	if err != nil || cfg.Width != 8*media.FrameW || cfg.Height != 3*media.FrameH {
		t.Errorf("sprite %+v %v", cfg, err)
	}

	ts, tm := byKey["thumb/s"], byKey["thumb/m"]
	if ts.Path == nil || tm.Path == nil {
		t.Fatalf("thumb entries %+v %+v", ts, tm)
	}
	sBytes, _ := os.ReadFile(filepath.Join(f.cache, *ts.Path))
	if !bytes.Equal(sBytes, mBlob) {
		t.Error("s thumbnail is not the legacy m blob")
	}
	mBytes, _ := os.ReadFile(filepath.Join(f.cache, *tm.Path))
	if SniffImage(mBytes) != "webp" || int64(len(mBytes)) != tm.Size {
		t.Errorf("m thumbnail: %s, %d bytes, entry %d", SniffImage(mBytes), len(mBytes), tm.Size)
	}
	if w := webpWidth(mBytes); w != 640 {
		t.Errorf("m thumbnail width %d", w)
	}

	tr := byKey["transcode/"+models.TranscodeVariantLegacy]
	if tr.Path == nil || tr.Size != int64(len(stream)) || models.ParseTranscodeMeta(tr.Meta).Format != "webm" || tr.SourceSize != a.Size || !tr.SourceMTime.Equal(a.MTime) {
		t.Errorf("transcode entry %+v", tr)
	}
	if _, err := os.Stat(filepath.Join(f.legacy, "stream_"+f.hash("a.mkv")+".webm")); !os.IsNotExist(err) {
		t.Error("stream was not moved")
	}
	if n := f.count("events"); n != 1 {
		t.Errorf("%d events", n)
	}

	// second run: everything already there, nothing changes
	legacyBefore, cacheBefore := snapshot(t, f.legacy), snapshot(t, f.cache)
	entriesBefore := f.count("cache_entries")
	rep = f.run(false)
	check(rep, LegacyPreview, 0, 1, 1, 1, 2)
	check(rep, LegacyThumb, 0, 1, 1, 0, 0)
	check(rep, LegacyStream, 0, 0, 0, 0, 0)
	if !equalStrings(legacyBefore, snapshot(t, f.legacy)) || !equalStrings(cacheBefore, snapshot(t, f.cache)) {
		t.Error("second run changed files")
	}
	if f.count("cache_entries") != entriesBefore || f.count("events") != 1 {
		t.Error("second run changed the database")
	}
}

// A configured folder appears twice in the runconf: the video gets both candidate names.
func TestMigrateCacheDuplicatePath(t *testing.T) {
	f := newMigrateFixture(t)
	f.opt.Runconf.Paths = append(f.opt.Runconf.Paths, RunconfPath{Name: "Fav2", Path: legacyRoot + "/"})
	frames := [][]byte{testJPEG(t, 480, 270, color.RGBA{R: 1, G: 2, B: 3})}
	f.write("prev_"+f.hash("a.mkv")+".dat", writePreviewDat(frames))
	rep := f.run(false)
	if rep.Kinds[LegacyPreview].Migrated != 1 || rep.Kinds[LegacyPreview].Orphans() != 0 {
		t.Errorf("%+v", rep.Kinds[LegacyPreview])
	}
}

func equalStrings(a []string, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// webpWidth reads the canvas width of a lossy (VP8) or lossless (VP8L) WebP.
func webpWidth(b []byte) int {
	if len(b) < 30 {
		return 0
	}
	switch string(b[12:16]) {
	case "VP8 ":
		return int(b[26]) | int(b[27]&0x3F)<<8
	case "VP8L":
		return 1 + (int(b[21]) | int(b[22]&0x3F)<<8)
	}
	return 0
}

// Entries for an older version of the video file: the legacy files are skipped instead of indexed as current.
func TestMigrateCacheSkipsChangedVideos(t *testing.T) {
	f := newMigrateFixture(t)
	a := f.videos["a.mkv"]
	frames := [][]byte{testJPEG(t, 480, 270, color.RGBA{R: 1, G: 2, B: 3})}
	f.write("prev_"+f.hash("a.mkv")+".dat", writePreviewDat(frames))
	f.write("stream_"+f.hash("a.mkv")+".webm", append([]byte{0x1A, 0x45, 0xDF, 0xA3}, bytes.Repeat([]byte("webm"), 10)...))
	for _, e := range []models.CacheEntry{
		{VideoID: a.ID, Kind: models.CacheKindPreview, Path: new("preview/x.jpg"), SourceSize: a.Size - 1, SourceMTime: a.MTime, CreatedAt: time.Now()},
		{VideoID: a.ID, Kind: models.CacheKindTranscode, Variant: models.TranscodeVariantLegacy, Path: new("transcode/x.webm"), SourceSize: a.Size - 1, SourceMTime: a.MTime, CreatedAt: time.Now()},
	} {
		if err := f.d.UpsertCacheEntry(f.ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	rep := f.run(false)
	for _, k := range []LegacyKind{LegacyPreview, LegacyStream} {
		if r := rep.Kinds[k]; r.Migrated != 0 || r.Skipped[SkipChanged] != 1 {
			t.Errorf("%s: %+v", k, r)
		}
	}
}

// A run interrupted after moving a stream but before indexing it: the next run indexes the moved file.
func TestMigrateCacheIndexesMovedStream(t *testing.T) {
	f := newMigrateFixture(t)
	a := f.videos["a.mkv"]
	stream := append([]byte{0x1A, 0x45, 0xDF, 0xA3}, bytes.Repeat([]byte("webm"), 10)...)
	rel := media.CachePath(models.CacheKindTranscode, a.ID, models.TranscodeVariantLegacy, ".webm")
	dst := filepath.Join(f.cache, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, stream, 0o644); err != nil {
		t.Fatal(err)
	}
	other := append([]byte{0x1A, 0x45, 0xDF, 0xA3}, []byte("other")...)
	f.write("stream_"+f.hash("a.mkv")+".webm", other)

	rep := f.run(false)
	if rep.Kinds[LegacyStream].Migrated != 1 {
		t.Fatalf("%+v", rep.Kinds[LegacyStream])
	}
	if b, _ := os.ReadFile(dst); !bytes.Equal(b, stream) {
		t.Error("moved stream was overwritten")
	}
	entries, err := f.d.ListCacheEntries(f.ctx, a.ID)
	if err != nil || len(entries) != 1 || entries[0].Size != int64(len(stream)) {
		t.Errorf("entries %+v %v", entries, err)
	}
}
