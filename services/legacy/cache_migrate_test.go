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
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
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
	base   string
	legacy string
	cache  string
	lib    string
	opt    CacheMigrateOptions
	videos map[string]models.Video
	// content of the video files by rel path in the Favorites library
	content map[string][]byte
	plID    models.PlaylistID
	mtime   time.Time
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

	f := &migrateFixture{
		t: t, ctx: ctx, d: d, base: base, legacy: filepath.Join(base, "legacy"), cache: filepath.Join(base, "cache"),
		videos: map[string]models.Video{}, content: map[string][]byte{}, mtime: time.UnixMilli(time.Now().Add(-time.Hour).UnixMilli()),
	}
	if err := os.MkdirAll(f.legacy, 0o755); err != nil {
		t.Fatal(err)
	}

	f.plID, f.lib = f.addPlaylist("Favorites")
	add := func(rel string, dur *float64, thumb *string, missing bool) {
		f.content[rel] = []byte(rel + "\n" + strings.Repeat("v", 1000+len(f.videos)))
		f.videos[rel] = f.addVideo(f.plID, f.lib, rel, f.content[rel], dur, thumb, missing)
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

// addPlaylist creates a playlist whose library is <base>/Youtube/<name>, i.e. /data/Youtube/<name> in the runconf.
func (f *migrateFixture) addPlaylist(name string) (models.PlaylistID, string) {
	f.t.Helper()
	now := time.Now()
	pl := models.Playlist{ID: models.NewPlaylistID(), Name: name, Sort: 10, Enabled: true, CreatedAt: now, UpdatedAt: now}
	lib := models.NewPlaylistLibrary(pl.ID)
	lib.Path = filepath.Join(f.base, "Youtube", name)
	if err := f.d.CreatePlaylist(f.ctx, pl, &lib); err != nil {
		f.t.Fatal(err)
	}
	return pl.ID, lib.Path
}

// addVideo writes the video file below dir and inserts its row as the scanner would (size, mtime, no hash).
func (f *migrateFixture) addVideo(pid models.PlaylistID, dir string, rel string, content []byte, dur *float64, thumb *string, missing bool) models.Video {
	f.t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, content, 0o644); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Chtimes(p, f.mtime, f.mtime); err != nil {
		f.t.Fatal(err)
	}
	now := time.Now()
	v := models.Video{
		ID: models.NewVideoID(), PlaylistID: pid, RelPath: rel, Size: int64(len(content)), MTime: f.mtime, ScanSig: "x",
		Title: rel, Duration: dur, ThumbPath: thumb, ThumbSig: new(models.ThumbSigFrame), FirstSeenAt: now, UpdatedAt: now,
	}
	if thumb != nil {
		v.ThumbSig = new(models.ThumbSig(strings.TrimPrefix(path.Ext(*thumb), "."), 1000, f.mtime))
	}
	if missing {
		v.MissingSince = new(now)
	}
	if err := db.InsertVideo(f.ctx, f.d.SQ(), v); err != nil {
		f.t.Fatal(err)
	}
	return v
}

// lhash is the legacy cache name hash (of the old container path).
func (f *migrateFixture) lhash(rel string) string {
	return LegacyHash(LegacyVideoPath(legacyRoot, rel))
}

// fhash is the SHA-256 of the video file, the yotto cache key.
func (f *migrateFixture) fhash(rel string) string {
	h := sha256.Sum256(f.content[rel])
	return hex.EncodeToString(h[:])
}

func (f *migrateFixture) video(id models.VideoID) models.Video {
	f.t.Helper()
	v, err := sq.QuerySingle[models.Video](f.ctx, f.d.SQ(), "SELECT * FROM videos WHERE id = :id", sq.PP{"id": id}, sq.SModeExtended, sq.Safe)
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}

func (f *migrateFixture) entries(hash string) map[string]models.CacheEntry {
	f.t.Helper()
	entries, err := f.d.ListCacheEntries(f.ctx, hash)
	if err != nil {
		f.t.Fatal(err)
	}
	res := map[string]models.CacheEntry{}
	for _, e := range entries {
		v := e.Variant
		if e.Kind == models.CacheKindThumb {
			// keyed by size; the source part is checked separately
			v, _, _ = strings.Cut(v, "-")
		}
		res[string(e.Kind)+"/"+v] = e
	}
	return res
}

func checkKind(t *testing.T, rep *CacheMigrateReport, kind LegacyKind, migrated, present, skipped, failed, orphans int) {
	t.Helper()
	k := rep.Kinds[kind]
	if k.Migrated != migrated || k.Present != present || k.SkippedTotal() != skipped || k.Failed != failed || k.Orphans() != orphans {
		t.Errorf("%s: migrated %d present %d skipped %v failed %d orphans %d", kind, k.Migrated, k.Present, k.Skipped, k.Failed, k.Orphans())
	}
}

func checkHash(t *testing.T, rep *CacheMigrateReport, files, reused, changed, failed int) {
	t.Helper()
	h := rep.Hash
	if h.Files != files || h.Reused != reused || h.Changed != changed || h.Failed != failed {
		t.Errorf("hash report %+v, want files %d reused %d changed %d failed %d", h, files, reused, changed, failed)
	}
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
	f.write("prev_"+f.lhash("a.mkv")+".dat", writePreviewDat(frames))
	f.write("prev_"+f.lhash("sub/b.mkv")+".dat", writePreviewDat(frames[:8]))
	f.write("prev_"+f.lhash("c.mkv")+".dat", writePreviewDat(frames[:8]))
	f.write("prev_"+f.lhash("d.mkv")+".dat", []byte("garbage"))
	f.write("prev_"+LegacyHash("/data/Youtube/Gone/x.mkv")+".dat", writePreviewDat(frames[:8]))

	mBlob := f.webp(320, 180)
	orig := testJPEG(t, 1280, 720, color.RGBA{R: 200, G: 30, B: 30})
	f.write("thumb_"+f.lhash("a.mkv")+".dat", writeThumbDat(time.Now(), [4][]byte{[]byte("xs"), []byte("s"), mBlob, orig}, 110))
	f.write("thumb_"+f.lhash("sub/b.mkv")+".dat", writeThumbDat(time.Now(), [4][]byte{nil, nil, mBlob, orig}, 110))

	stream := append([]byte{0x1A, 0x45, 0xDF, 0xA3}, bytes.Repeat([]byte("webm"), 100)...)
	f.write("stream_"+f.lhash("a.mkv")+".webm", stream)
	f.write("notes.txt", []byte("x"))

	// dry run: statistics only; a, b and d have legacy files and get hashed, c is missing
	check := func(rep *CacheMigrateReport, kind LegacyKind, migrated, present, skipped, failed, orphans int) {
		t.Helper()
		checkKind(t, rep, kind, migrated, present, skipped, failed, orphans)
	}
	before, libBefore := snapshot(t, f.legacy), snapshot(t, f.lib)
	rep := f.run(true)
	check(rep, LegacyPreview, 1, 0, 1, 1, 2)
	check(rep, LegacyThumb, 1, 0, 1, 0, 0)
	check(rep, LegacyStream, 1, 0, 0, 0, 0)
	checkHash(t, rep, 3, 0, 0, 0)
	if want := int64(len(f.content["a.mkv"]) + len(f.content["sub/b.mkv"]) + len(f.content["d.mkv"])); rep.Hash.Bytes != want {
		t.Errorf("hashed %d bytes, want %d", rep.Hash.Bytes, want)
	}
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
	for rel, v := range f.videos {
		if got := f.video(v.ID); got.FileHash != nil || got.FileHashSize != nil || got.FileHashMTime != nil {
			t.Errorf("dry run stored the hash of %s", rel)
		}
	}

	// real run
	rep = f.run(false)
	check(rep, LegacyPreview, 1, 0, 1, 1, 2)
	check(rep, LegacyThumb, 1, 0, 1, 0, 0)
	check(rep, LegacyStream, 1, 0, 0, 0, 0)
	checkHash(t, rep, 3, 0, 0, 0)
	if !equalStrings(libBefore, snapshot(t, f.lib)) {
		t.Error("migration changed the library")
	}
	for _, rel := range []string{"a.mkv", "sub/b.mkv", "d.mkv"} {
		v := f.video(f.videos[rel].ID)
		if v.FileHash == nil || *v.FileHash != f.fhash(rel) || v.FileHashSize == nil || *v.FileHashSize != v.Size || v.FileHashMTime == nil || !v.FileHashMTime.Equal(v.MTime) {
			t.Errorf("stored hash of %s: %v %v %v", rel, v.FileHash, v.FileHashSize, v.FileHashMTime)
		}
	}
	if v := f.video(f.videos["c.mkv"].ID); v.FileHash != nil {
		t.Error("missing video got a hash")
	}

	a := f.videos["a.mkv"]
	ah := f.fhash("a.mkv")
	byKey := f.entries(ah)
	if len(byKey) != 4 {
		t.Errorf("entries of a: %+v", byKey)
	}
	all := make([]models.CacheEntry, 0, len(byKey))
	for _, e := range byKey {
		all = append(all, e)
	}
	src := media.Source{ID: a.ID, Size: a.Size, MTime: a.MTime, ThumbPath: a.ThumbPath, ThumbSig: *a.ThumbSig, Hash: ah}
	if media.PreviewStale(all) || media.ThumbStale(src, all) {
		t.Errorf("migrated preview/thumb count as stale: %+v", all)
	}
	for key, want := range map[string]string{
		"preview/": "preview/" + ah[:2] + "/" + ah + ".jpg",
		"thumb/s":  "thumb/" + ah[:2] + "/" + ah + "-s-" + *a.ThumbSig + ".webp",
		"thumb/m":  "thumb/" + ah[:2] + "/" + ah + "-m-" + *a.ThumbSig + ".webp",
		"transcode/" + models.TranscodeVariantLegacy: "transcode/" + ah[:2] + "/" + ah + "-legacy.webm",
	} {
		e := byKey[key]
		if e.Path == nil || *e.Path != want {
			t.Errorf("%s: path %v, want %s", key, e.Path, want)
			continue
		}
		if _, err := os.Stat(filepath.Join(f.cache, filepath.FromSlash(want))); err != nil {
			t.Errorf("%s: %v", key, err)
		}
	}

	pv := byKey["preview/"]
	pm := models.ParsePreviewMeta(pv.Meta)
	if pm == nil || pm.Frames != 20 || pm.Cols != 8 || pm.Rows != 3 || pm.Step != 5 || pv.Path == nil {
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
	if tr.Path == nil || tr.Size != int64(len(stream)) || models.ParseTranscodeMeta(tr.Meta).Format != "webm" {
		t.Errorf("transcode entry %+v", tr)
	}
	if _, err := os.Stat(filepath.Join(f.legacy, "stream_"+f.lhash("a.mkv")+".webm")); !os.IsNotExist(err) {
		t.Error("stream was not moved")
	}
	if n := f.count("events"); n != 1 {
		t.Errorf("%d events", n)
	}

	// second run: everything already there, the hashes come from the database, nothing changes
	legacyBefore, cacheBefore := snapshot(t, f.legacy), snapshot(t, f.cache)
	entriesBefore := f.count("cache_entries")
	rep = f.run(false)
	check(rep, LegacyPreview, 0, 1, 1, 1, 2)
	check(rep, LegacyThumb, 0, 1, 1, 0, 0)
	check(rep, LegacyStream, 0, 0, 0, 0, 0)
	checkHash(t, rep, 0, 3, 0, 0)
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
	f.write("prev_"+f.lhash("a.mkv")+".dat", writePreviewDat(frames))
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

// A file that differs on disk from the last scan is skipped; one that cannot be read fails.
func TestMigrateCacheFileChanged(t *testing.T) {
	f := newMigrateFixture(t)
	frames := [][]byte{testJPEG(t, 480, 270, color.RGBA{R: 1, G: 2, B: 3})}
	f.write("prev_"+f.lhash("a.mkv")+".dat", writePreviewDat(frames))
	f.write("stream_"+f.lhash("a.mkv")+".webm", append([]byte{0x1A, 0x45, 0xDF, 0xA3}, bytes.Repeat([]byte("webm"), 10)...))
	f.write("prev_"+f.lhash("d.mkv")+".dat", writePreviewDat(frames))
	if err := os.Chtimes(filepath.Join(f.lib, "a.mkv"), time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.lib, "d.mkv")); err != nil {
		t.Fatal(err)
	}

	for _, dry := range []bool{true, false} {
		rep := f.run(dry)
		checkHash(t, rep, 0, 0, 1, 1)
		checkKind(t, rep, LegacyPreview, 0, 0, 1, 1, 0)
		checkKind(t, rep, LegacyStream, 0, 0, 1, 0, 0)
		for _, k := range []LegacyKind{LegacyPreview, LegacyStream} {
			if rep.Kinds[k].Skipped[SkipFileChanged] != 1 {
				t.Errorf("%s: %+v", k, rep.Kinds[k].Skipped)
			}
		}
		if len(rep.Failures) != 1 || rep.Failures[0].VideoID != f.videos["d.mkv"].ID {
			t.Errorf("failures %+v", rep.Failures)
		}
	}
	if n := f.count("cache_entries"); n != 0 {
		t.Errorf("%d cache entries", n)
	}
	if v := f.video(f.videos["a.mkv"].ID); v.FileHash != nil {
		t.Error("hash of a changed file stored")
	}
}

// The same file in two playlists: one hash, one set of entries; the second video finds them present.
func TestMigrateCacheSharedFile(t *testing.T) {
	f := newMigrateFixture(t)
	pid, dir := f.addPlaylist("Copies")
	x := f.addVideo(pid, dir, "x.mkv", f.content["a.mkv"], new(100.0), new("x.jpg"), false)
	f.opt.Runconf.Paths = append(f.opt.Runconf.Paths, RunconfPath{Name: "Copies", Path: "/data/Youtube/Copies"})
	xh := LegacyHash(LegacyVideoPath("/data/Youtube/Copies", "x.mkv"))

	frames := [][]byte{testJPEG(t, 480, 270, color.RGBA{R: 1, G: 2, B: 3})}
	orig := testJPEG(t, 640, 360, color.RGBA{R: 200, G: 30, B: 30})
	stream := append([]byte{0x1A, 0x45, 0xDF, 0xA3}, bytes.Repeat([]byte("webm"), 10)...)
	for _, h := range []string{f.lhash("a.mkv"), xh} {
		f.write("prev_"+h+".dat", writePreviewDat(frames))
		f.write("thumb_"+h+".dat", writeThumbDat(time.Now(), [4][]byte{nil, nil, nil, orig}, 110))
		f.write("stream_"+h+".webm", stream)
	}

	for _, dry := range []bool{true, false} {
		rep := f.run(dry)
		checkHash(t, rep, 2, 0, 0, 0)
		for _, k := range LegacyKinds {
			checkKind(t, rep, k, 1, 1, 0, 0, 0)
		}
	}
	ah := f.fhash("a.mkv")
	if v := f.video(x.ID); v.FileHash == nil || *v.FileHash != ah {
		t.Errorf("hash of x %v", v.FileHash)
	}
	if n := f.count("cache_entries"); n != 4 || len(f.entries(ah)) != 4 {
		t.Errorf("%d cache entries", n)
	}
	// exactly one of the two legacy streams was moved
	left := 0
	for _, h := range []string{f.lhash("a.mkv"), xh} {
		if _, err := os.Stat(filepath.Join(f.legacy, "stream_"+h+".webm")); err == nil {
			left++
		}
	}
	if left != 1 {
		t.Errorf("%d legacy streams left", left)
	}

	rep := f.run(false)
	checkHash(t, rep, 0, 2, 0, 0)
	for _, k := range []LegacyKind{LegacyPreview, LegacyThumb} {
		checkKind(t, rep, k, 0, 2, 0, 0, 0)
	}
	// the moved stream is gone from the legacy dir, the other one stays and is present
	checkKind(t, rep, LegacyStream, 0, 1, 0, 0, 0)
}

// A run interrupted after moving a stream but before indexing it: the next run indexes the moved file.
func TestMigrateCacheIndexesMovedStream(t *testing.T) {
	f := newMigrateFixture(t)
	stream := append([]byte{0x1A, 0x45, 0xDF, 0xA3}, bytes.Repeat([]byte("webm"), 10)...)
	rel := media.CachePath(models.CacheKindTranscode, f.fhash("a.mkv"), models.TranscodeVariantLegacy, ".webm")
	dst := filepath.Join(f.cache, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, stream, 0o644); err != nil {
		t.Fatal(err)
	}
	other := append([]byte{0x1A, 0x45, 0xDF, 0xA3}, []byte("other")...)
	f.write("stream_"+f.lhash("a.mkv")+".webm", other)

	rep := f.run(false)
	if rep.Kinds[LegacyStream].Migrated != 1 {
		t.Fatalf("%+v", rep.Kinds[LegacyStream])
	}
	if b, _ := os.ReadFile(dst); !bytes.Equal(b, stream) {
		t.Error("moved stream was overwritten")
	}
	entries, err := f.d.ListCacheEntries(f.ctx, f.fhash("a.mkv"))
	if err != nil || len(entries) != 1 || entries[0].Size != int64(len(stream)) {
		t.Errorf("entries %+v %v", entries, err)
	}
}
