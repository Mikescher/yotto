package media

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/jobs"
)

func (f *fixture) cacheRow(v models.Video, kind models.CacheKind, variant string) db.CacheFileRow {
	f.t.Helper()
	r, err := f.db.GetCacheFile(f.ctx, v.CacheHash(), kind, variant)
	if err != nil || r == nil {
		f.t.Fatalf("cache row %s/%s of %s: %v", kind, variant, v.RelPath, err)
	}
	return *r
}

func (f *fixture) profile() TranscodeProfile {
	f.t.Helper()
	ts, err := f.media.TranscodeSettings(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	return ts.Build()
}

func TestDeleteOrphanRechecks(t *testing.T) {
	f := newFixture(t)
	f.writeVideo("a.mkv")
	f.writeVideo("b.mkv")
	f.scan()
	a, b := f.hashed("a.mkv"), f.hashed("b.mkv")
	p := f.profile()

	// listed as orphan (other settings), then regenerated at the same path with the current ones
	rel := f.cacheFile(a, models.CacheKindTranscode, ProfileH264, ".mp4", 100, new(`{"format":"mp4","sig":"old"}`), true)
	listed := f.cacheRow(a, models.CacheKindTranscode, ProfileH264)
	if !orphanFile(listed, p) {
		t.Fatal("transcode with other settings must be orphaned")
	}
	time.Sleep(2 * time.Millisecond)
	f.cacheFile(a, models.CacheKindTranscode, ProfileH264, ".mp4", 200, new(`{"format":"mp4","sig":"`+p.Sig+`"}`), true)
	if _, deleted, err := f.media.deleteOrphan(f.ctx, listed, p); err != nil || deleted {
		t.Fatalf("regenerated entry deleted: %v %v", deleted, err)
	}
	if !exists(f.media.absCache(rel)) || f.entry(a, models.CacheKindTranscode, ProfileH264).Size != 200 {
		t.Fatal("regenerated transcode lost")
	}

	// listed while its video was missing, deleted only if the video has not come back
	bPreview := f.cacheFile(b, models.CacheKindPreview, "", ".jpg", 50, nil, true)
	if err := os.Remove(filepath.Join(f.root, "b.mkv")); err != nil {
		t.Fatal(err)
	}
	f.scan()
	listed = f.cacheRow(b, models.CacheKindPreview, "")
	if !orphanFile(listed, p) {
		t.Fatal("preview of a missing video must be orphaned")
	}
	// the file is back (new mtime, so the media job hashes it again)
	f.writeVideo("b.mkv")
	f.scan()
	f.hashed("b.mkv")
	if _, deleted, err := f.media.deleteOrphan(f.ctx, listed, p); err != nil || deleted || !exists(f.media.absCache(bPreview)) {
		t.Fatalf("cache of a returned video deleted: %v %v", deleted, err)
	}

	// unchanged and still orphaned: deleted
	if err := os.Remove(filepath.Join(f.root, "b.mkv")); err != nil {
		t.Fatal(err)
	}
	f.scan()
	listed = f.cacheRow(b, models.CacheKindPreview, "")
	if n, deleted, err := f.media.deleteOrphan(f.ctx, listed, p); err != nil || !deleted || n != 50 || exists(f.media.absCache(bPreview)) {
		t.Fatalf("orphan not deleted: %d %v %v", n, deleted, err)
	}
}

func TestCachePathIndexed(t *testing.T) {
	f := newFixture(t)
	f.writeVideo("a.mkv")
	f.scan()
	rel := f.cacheFile(f.hashed("a.mkv"), models.CacheKindPreview, "", ".jpg", 10, nil, false)
	indexed, err := f.db.CachePathIndexed(f.ctx, rel)
	if err != nil || !indexed {
		t.Fatalf("CachePathIndexed: %v %v", indexed, err)
	}
	if indexed, _ := f.db.CachePathIndexed(f.ctx, "preview/zz/other.jpg"); indexed {
		t.Fatal("unknown path reported as indexed")
	}
}

func TestTranscodeCleanupJob(t *testing.T) {
	f := newFixture(t)
	f.writeVideo("a.mkv")
	f.scan()
	a := f.hashed("a.mkv")
	rel := f.cacheFile(a, models.CacheKindTranscode, ProfileH264, ".mp4", 100, new(`{"format":"mp4","sig":"old"}`), true)

	j, err := f.media.EnqueueTranscodeCleanup(f.ctx, jobs.Options{Trigger: models.JobTriggerSystem})
	if err != nil {
		t.Fatal(err)
	}
	if j = f.wait(j.ID); j.State != models.JobStateOK {
		t.Fatalf("cleanup job %s: %v", j.State, j.Error)
	}
	if exists(f.media.absCache(rel)) {
		t.Fatal("outdated transcode not deleted")
	}
	evs, err := f.db.ListRecentEvents(f.ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	if n := countEvents(evs, models.EventCacheCleaned); n != 1 {
		t.Fatalf("%d cache.cleaned events, want 1", n)
	}
}

func TestLockCtxCancels(t *testing.T) {
	f := newFixture(t)
	unlock, err := f.media.lockCtx(f.ctx, "VIDx")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(f.ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := f.media.lockCtx(ctx, "VIDx"); err == nil {
		t.Fatal("lockCtx must give up when the context ends")
	}
	unlock()
	again, err := f.media.lockCtx(f.ctx, "VIDx")
	if err != nil {
		t.Fatal(err)
	}
	again()
}

// stepLog signals when the encode starts.
type stepLog struct {
	nopLog
	once    sync.Once
	started chan struct{}
}

func newStepLog() *stepLog { return &stepLog{started: make(chan struct{})} }

func (l *stepLog) LogCommand(string, []string)   { l.once.Do(func() { close(l.started) }) }
func (l *stepLog) fileProgress(float64, float64) {}

func TestTranscodeStepLocking(t *testing.T) {
	requireFFmpeg(t)
	f := newFixture(t)
	setSetting(t, f.db, models.SettingTranscodeMaxHeight, "240")
	setSetting(t, f.db, models.SettingTranscodePreset, "ultrafast")
	f.ffmpeg("-f", "lavfi", "-i", "testsrc=duration=2:size=320x240:rate=10", "-c:v", "mpeg4", "a.mkv")
	f.scan()
	a := f.hashed("a.mkv")
	p := f.profile()
	batch := events.New(f.db, nil).NewBatch()
	step := func(ctx context.Context, src Source, lg *stepLog) chan error {
		done := make(chan error, 1)
		go func() {
			_, err := f.media.transcodeStep(ctx, lg, batch, src, p, 100, 2)
			done <- err
		}()
		return done
	}
	wait := func(done chan error) error {
		select {
		case err := <-done:
			return err
		case <-time.After(30 * time.Second):
			t.Fatal("transcode did not finish")
			return nil
		}
	}

	// the encode does not wait for the content lock; a file changed meanwhile discards the result
	unlock, err := f.media.lockCtx(f.ctx, *a.FileHash)
	if err != nil {
		t.Fatal(err)
	}
	lg := newStepLog()
	done := step(f.ctx, sourceOf(a, f.root), lg)
	select {
	case <-lg.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the encode waits for the content lock")
	}
	later := a.MTime.Add(time.Hour)
	if err := os.Chtimes(filepath.Join(f.root, "a.mkv"), later, later); err != nil {
		t.Fatal(err)
	}
	f.scan()
	unlock()
	if err := wait(done); !errors.Is(err, errSourceChanged) {
		t.Fatalf("want errSourceChanged, got %v", err)
	}
	if e, _ := f.db.GetCacheEntry(f.ctx, *a.FileHash, models.CacheKindTranscode, p.Variant); e != nil {
		t.Fatal("a transcode of the old file was stored")
	}

	// a run waiting for the lock ends with its context
	a = f.hashed("a.mkv")
	unlock, err = f.media.lockCtx(f.ctx, *a.FileHash)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(f.ctx)
	lg = newStepLog()
	done = step(ctx, sourceOf(a, f.root), lg)
	<-lg.started
	cancel()
	if err := wait(done); err == nil {
		t.Fatal("cancelled transcode must fail")
	}
	unlock()

	if n, err := f.media.transcodeStep(f.ctx, newStepLog(), batch, sourceOf(a, f.root), p, 100, 2); err != nil || n == 0 {
		t.Fatalf("transcode: %d %v", n, err)
	}
	if e := f.entry(a, models.CacheKindTranscode, p.Variant); e.Path == nil {
		t.Fatal("transcode not stored")
	}
	if files := listDir(t, filepath.Join(f.cache, "transcode")); len(files) != 1 {
		t.Fatalf("transcode dir: %v", files)
	}
	if des, _ := os.ReadDir(filepath.Join(f.media.conf.TmpDir, "media")); len(des) != 0 {
		t.Fatalf("working dirs left: %d", len(des))
	}
}
