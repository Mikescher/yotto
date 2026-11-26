package media

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yotto/models"
	"yotto/services/jobs"
)

// cacheFile writes a file below the cache dir and indexes it under the video's file hash (ext "": a failure entry
// without file).
func (f *fixture) cacheFile(v models.Video, kind models.CacheKind, variant string, ext string, size int, meta *string, write bool) string {
	f.t.Helper()
	if v.FileHash == nil {
		f.t.Fatalf("%s has no file hash", v.RelPath)
	}
	rel := CachePath(kind, *v.FileHash, variant, ext)
	if write {
		if _, err := f.media.shardDir(rel); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(f.media.absCache(rel), make([]byte, size), 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
	e := models.CacheEntry{Hash: *v.FileHash, Kind: kind, Variant: variant, Path: new(rel), Size: int64(size), Meta: meta, CreatedAt: time.Now()}
	if ext == "" {
		e.Path, e.Size, e.Error = nil, 0, new("broken")
	}
	if err := f.db.UpsertCacheEntry(f.ctx, e); err != nil {
		f.t.Fatal(err)
	}
	return rel
}

func (f *fixture) writeVideo(name string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.root, name), []byte("not really a video "+name), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// hashed computes and stores the file hash of a video like the media job and returns the updated row.
func (f *fixture) hashed(name string) models.Video {
	f.t.Helper()
	st := &videoState{src: sourceOf(f.video(name), f.root)}
	if hs := f.media.hashStates(f.ctx, nopLog{}, []*videoState{st}, nil); hs.Failed+hs.Changed > 0 {
		f.t.Fatalf("hashing %s: %+v", name, hs)
	}
	v := f.video(name)
	if v.FileHash == nil {
		f.t.Fatalf("%s: no hash stored", name)
	}
	return v
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func TestCacheFiguresReconcileOrphans(t *testing.T) {
	f := newFixture(t)
	for _, n := range []string{"a.mkv", "b.mkv", "c.mkv"} {
		f.writeVideo(n)
	}
	f.scan()
	a, b, c := f.hashed("a.mkv"), f.hashed("b.mkv"), f.hashed("c.mkv")
	frameMeta := new(`{"source":"","w":0,"h":0}`)

	// a: complete thumbnails and preview, a transcode made with other settings (unused)
	f.cacheFile(a, models.CacheKindThumb, models.ThumbSmall, ".webp", 100, frameMeta, true)
	f.cacheFile(a, models.CacheKindThumb, models.ThumbMedium, ".webp", 200, frameMeta, true)
	f.cacheFile(a, models.CacheKindPreview, "", ".jpg", 300, nil, true)
	oldTranscode := f.cacheFile(a, models.CacheKindTranscode, ProfileH264, ".mp4", 1000, new(`{"format":"mp4","sig":"old"}`), true)
	// b: failed thumbnail, a preview whose file is gone, a legacy transcode with a wrong indexed size
	f.cacheFile(b, models.CacheKindThumb, models.ThumbSmall, "", 0, frameMeta, false)
	goneRel := f.cacheFile(b, models.CacheKindPreview, "", ".jpg", 300, nil, false)
	legacy := f.cacheFile(b, models.CacheKindTranscode, models.TranscodeVariantLegacy, ".webm", 500, nil, true)
	if err := f.db.SetCacheEntrySize(f.ctx, *b.FileHash, models.CacheKindTranscode, models.TranscodeVariantLegacy, 499); err != nil {
		t.Fatal(err)
	}
	// c: preview of a video that disappears (its row keeps the hash)
	cPreview := f.cacheFile(c, models.CacheKindPreview, "", ".jpg", 400, nil, true)
	if err := os.Remove(filepath.Join(f.root, "c.mkv")); err != nil {
		t.Fatal(err)
	}
	f.scan()
	// a file content no video row has any more (e.g. the file was replaced)
	unowned := f.cacheFile(models.Video{RelPath: "gone", FileHash: new(strings.Repeat("e", 64))}, models.CacheKindPreview, "", ".jpg", 70, nil, true)

	// files nobody indexed: an old one, a fresh one (maybe just being written), a fresh one of the layout before the
	// file hash, and the old viewer's files in the root
	old := filepath.Join(f.cache, "preview", "zz", "zz00gone.jpg")
	young := filepath.Join(f.cache, "thumb", "zz", "zz00young-s.webp")
	youngOldLayout := filepath.Join(f.cache, "thumb", "ab", "VIDabyoung-s.webp")
	legacyRoot := filepath.Join(f.cache, "prev_0123ABCD.dat")
	for _, p := range []string{old, young, youngOldLayout, legacyRoot} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, 50), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-2 * reconcileGrace)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}

	fig, err := f.media.CacheFigures(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	row := fig.Playlists[f.pl.ID]
	if row.Videos != 2 || row.Missing != 1 {
		t.Errorf("videos %d present / %d missing, want 2 / 1", row.Videos, row.Missing)
	}
	if row.Thumb.OK != 1 || row.Thumb.Errors != 1 || row.Thumb.Size != 300 {
		t.Errorf("thumbs %+v", row.Thumb)
	}
	if row.Preview.OK != 2 || row.Preview.Files != 3 {
		t.Errorf("previews %+v", row.Preview)
	}
	if row.Transcode.OK != 1 {
		t.Errorf("transcodes %+v", row.Transcode)
	}
	if tp := fig.Total.Preview; tp.Files != 4 || tp.Orphans != 2 || tp.OrphanSize != 400+70 {
		t.Errorf("total previews %+v", tp)
	}
	if tt := fig.Total.Transcode; tt.Orphans != 1 || tt.OrphanSize != 1000 {
		t.Errorf("total transcodes %+v", tt)
	}
	if fig.Total.Size() != 300+1000+1000+70+499 || fig.Total.Errors() != 1 {
		t.Errorf("total size %d errors %d", fig.Total.Size(), fig.Total.Errors())
	}

	res, err := f.media.ReconcileCache(f.ctx, nopLog{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Unindexed != 2 || res.Freed != 100 || res.Young != 1 || res.Missing != 1 || res.SizeFixed != 1 || res.Unowned != 1 || res.UnownedFreed != 70 {
		t.Errorf("reconcile %+v", res)
	}
	if exists(old) || !exists(young) || exists(youngOldLayout) || !exists(legacyRoot) {
		t.Errorf("unindexed files: old %v young %v young old layout %v root %v", exists(old), exists(young), exists(youngOldLayout), exists(legacyRoot))
	}
	if exists(f.media.absCache(unowned)) || !exists(f.media.absCache(cPreview)) {
		t.Errorf("reconcile must delete the file no video has (%v) and keep the one of the missing video (%v)",
			exists(f.media.absCache(unowned)), exists(f.media.absCache(cPreview)))
	}
	if e, _ := f.db.GetCacheEntry(f.ctx, *b.FileHash, models.CacheKindPreview, ""); e != nil {
		t.Errorf("entry without file %s kept", goneRel)
	}
	if e := f.entry(b, models.CacheKindTranscode, models.TranscodeVariantLegacy); e.Size != 500 {
		t.Errorf("legacy size %d not corrected", e.Size)
	}

	j, err := f.media.EnqueueCacheOrphans(f.ctx, jobs.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if j = f.wait(j.ID); j.State != models.JobStateOK {
		t.Fatalf("orphans job %s: %v", j.State, j.Error)
	}
	if exists(f.media.absCache(oldTranscode)) || exists(f.media.absCache(cPreview)) {
		t.Error("orphaned files not deleted")
	}
	if !exists(f.media.absCache(legacy)) || !exists(legacyRoot) {
		t.Error("orphan cleanup deleted a used file or a file outside the kind dirs")
	}
	if e, _ := f.db.GetCacheEntry(f.ctx, *c.FileHash, models.CacheKindPreview, ""); e != nil {
		t.Error("entry of the missing video kept")
	}
	evs, err := f.db.ListRecentEvents(f.ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	if countEvents(evs, models.EventCacheCleaned) != 1 {
		t.Errorf("want one cache.cleaned event, got %d", countEvents(evs, models.EventCacheCleaned))
	}
	fig, err = f.media.CacheFigures(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if o := fig.Total.Orphans(); o != 0 {
		t.Errorf("%d orphans left", o)
	}
}
