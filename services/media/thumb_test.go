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

// thumbOf returns the s/m entries of the video's current thumbnail source.
func (f *fixture) thumbOf(v models.Video) (models.CacheEntry, models.CacheEntry) {
	f.t.Helper()
	if v.ThumbSig == nil {
		f.t.Fatalf("%s has no thumb sig", v.RelPath)
	}
	return f.entry(v, models.CacheKindThumb, models.ThumbVariant(models.ThumbSmall, *v.ThumbSig)),
		f.entry(v, models.CacheKindThumb, models.ThumbVariant(models.ThumbMedium, *v.ThumbSig))
}

func (f *fixture) image(name string, color string, size string, mtime time.Time) {
	f.t.Helper()
	f.ffmpeg("-f", "lavfi", "-i", "color=c="+color+":size="+size, "-frames:v", "1", name)
	if err := os.Chtimes(filepath.Join(f.root, name), mtime, mtime); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) orphans() int64 {
	f.t.Helper()
	fig, err := f.media.CacheFigures(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	return fig.Total.Orphans()
}

// A replaced, renamed or removed sidecar names another thumbnail variant: the next media run makes it without
// "Neu erzeugen", the old one is orphaned and cleaned up.
func TestSidecarChangeRegeneratesThumb(t *testing.T) {
	requireFFmpeg(t)
	f := newFixture(t)
	f.testVideo(f.root, "a.mkv", "2")
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	f.image("a.jpg", "red", "400x300", t0)
	f.scan()
	if j := f.runPlaylist(false); *j.Result != "1 Thumbnail, 1 Preview, 1 Probe, 1 Prüfsumme" {
		t.Fatalf("first run: %v", j.Result)
	}
	v1 := f.video("a.mkv")
	s1, m1 := f.thumbOf(v1)
	if want := models.ThumbSig("jpg", sizeOf(t, filepath.Join(f.root, "a.jpg")), t0); *v1.ThumbSig != want ||
		thumbMetaSource(m1.Meta) != "a.jpg" || *s1.Path != CachePath(models.CacheKindThumb, v1.CacheHash(), "s-"+want, ".webp") {
		t.Fatalf("sidecar thumbnail: sig %s, %+v", *v1.ThumbSig, s1)
	}

	// same name, other picture
	f.image("a.jpg", "blue", "200x150", t0.Add(time.Minute))
	f.scan()
	if j := f.runPlaylist(false); *j.Result != "1 Thumbnail" {
		t.Fatalf("run after replacing the sidecar: %v", j.Result)
	}
	v2 := f.video("a.mkv")
	s2, _ := f.thumbOf(v2)
	if *v2.ThumbSig == *v1.ThumbSig || *s2.Path == *s1.Path {
		t.Fatalf("replaced sidecar kept the variant: %s", *v2.ThumbSig)
	}
	items, err := f.db.ListLibraryVideos(f.ctx, f.pl.ID)
	if err != nil || len(items) != 1 || items[0].ThumbSAt == nil || !items[0].ThumbSAt.Equal(s2.CreatedAt) {
		t.Fatalf("library list must show the new thumbnail: %+v %v", items, err)
	}
	if n := f.orphans(); n != 2 {
		t.Fatalf("old s/m must be orphans: %d", n)
	}
	res, err := f.media.ReconcileCache(f.ctx, nopLog{})
	if err != nil || res.Unowned != 2 || exists(f.media.absCache(*s1.Path)) || exists(f.media.absCache(*m1.Path)) {
		t.Fatalf("reconcile must delete the old thumbnails: %+v %v", res, err)
	}

	// other extension: a.png replaces a.jpg; "Verwaiste löschen" removes the jpg thumbnails
	if err := os.Remove(filepath.Join(f.root, "a.jpg")); err != nil {
		t.Fatal(err)
	}
	f.image("a.png", "green", "200x150", t0.Add(time.Minute))
	f.scan()
	if j := f.runPlaylist(false); *j.Result != "1 Thumbnail" {
		t.Fatalf("run after the png sidecar: %v", j.Result)
	}
	v3 := f.video("a.mkv")
	if _, m3 := f.thumbOf(v3); !strings.HasPrefix(*v3.ThumbSig, "png-") || thumbMetaSource(m3.Meta) != "a.png" {
		t.Fatalf("png sidecar: %s %+v", *v3.ThumbSig, m3)
	}
	j, err := f.media.EnqueueCacheOrphans(f.ctx, jobs.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if j = f.wait(j.ID); j.State != models.JobStateOK || exists(f.media.absCache(*s2.Path)) || f.orphans() != 0 {
		t.Fatalf("orphans job: %s %v, old file left %v", j.State, j.Result, exists(f.media.absCache(*s2.Path)))
	}

	// no sidecar any more: a frame
	if err := os.Remove(filepath.Join(f.root, "a.png")); err != nil {
		t.Fatal(err)
	}
	f.scan()
	if j := f.runPlaylist(false); *j.Result != "1 Thumbnail" {
		t.Fatalf("run after removing the sidecar: %v", j.Result)
	}
	v4 := f.video("a.mkv")
	if s4, _ := f.thumbOf(v4); v4.ThumbPath != nil || *v4.ThumbSig != models.ThumbSigFrame || thumbMetaSource(s4.Meta) != "" || s4.Path == nil {
		t.Fatalf("frame thumbnail: %v %s %+v", v4.ThumbPath, *v4.ThumbSig, s4)
	}
	if j := f.runPlaylist(false); *j.Result != "nichts zu tun" {
		t.Fatalf("stable afterwards: %v", j.Result)
	}
	if res, err := f.media.ReconcileCache(f.ctx, nopLog{}); err != nil || res.Unowned != 2 || f.orphans() != 0 {
		t.Fatalf("reconcile after removing the sidecar: %+v %v", res, err)
	}
	// left: preview and the frame thumbnails
	if n := len(listDir(t, f.cache)); n != 3 {
		t.Fatalf("cache files: %v", listDir(t, f.cache))
	}
}

// Copies of one file with different sidecars (or none) get their own thumbnails and share the preview.
func TestSameFileDifferentSidecars(t *testing.T) {
	requireFFmpeg(t)
	f := newFixture(t)
	f.testVideo(f.root, "a.mkv", "2")
	copyFile(t, filepath.Join(f.root, "a.mkv"), filepath.Join(f.root, "b.mkv"))
	copyFile(t, filepath.Join(f.root, "a.mkv"), filepath.Join(f.root, "c.mkv"))
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	f.image("a.jpg", "red", "400x300", t0)
	f.image("b.png", "blue", "200x150", t0)
	f.scan()
	if j := f.runPlaylist(false); j.State != models.JobStateOK || *j.Result != "3 Thumbnails, 1 Preview, 3 Probes, 3 Prüfsummen" {
		t.Fatalf("run: %s %v", j.State, j.Result)
	}

	a, b, c := f.video("a.mkv"), f.video("b.mkv"), f.video("c.mkv")
	if a.CacheHash() != b.CacheHash() || a.CacheHash() != c.CacheHash() {
		t.Fatal("copies must share the hash")
	}
	paths := map[string]bool{}
	for v, src := range map[*models.Video]string{&a: "a.jpg", &b: "b.png", &c: ""} {
		s, m := f.thumbOf(*v)
		if thumbMetaSource(s.Meta) != src || thumbMetaSource(m.Meta) != src || s.Path == nil {
			t.Fatalf("%s: thumbnail from %q, want %q", v.RelPath, thumbMetaSource(s.Meta), src)
		}
		paths[*s.Path] = true
	}
	if len(paths) != 3 {
		t.Fatalf("thumbnails must differ: %v", paths)
	}
	fig, err := f.media.CacheFigures(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if r := fig.Playlists[f.pl.ID]; r.Thumb.OK != 3 || r.Thumb.Files != 6 || r.Preview.Files != 1 || fig.Total.Orphans() != 0 {
		t.Fatalf("figures %+v / total %+v", r, fig.Total)
	}

	// the copy without sidecar disappears: its row keeps the frame thumbnail until "Verwaiste löschen"
	if err := os.Remove(filepath.Join(f.root, "c.mkv")); err != nil {
		t.Fatal(err)
	}
	f.scan()
	if res, err := f.media.ReconcileCache(f.ctx, nopLog{}); err != nil || res.Unowned != 0 {
		t.Fatalf("reconcile must keep the thumbnail of the missing video: %+v %v", res, err)
	}
	if n := f.orphans(); n != 2 {
		t.Fatalf("frame thumbnails of the missing video are orphans: %d", n)
	}
	j, err := f.media.EnqueueCacheOrphans(f.ctx, jobs.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if j = f.wait(j.ID); j.State != models.JobStateOK || f.orphans() != 0 {
		t.Fatalf("orphans job: %s %v", j.State, j.Result)
	}
	if e, _ := f.db.GetCacheEntry(f.ctx, c.CacheHash(), models.CacheKindThumb, "s-f"); e != nil {
		t.Fatal("frame thumbnail of the missing copy left")
	}
	f.thumbOf(a)
	f.thumbOf(b)
}

func sizeOf(t *testing.T, p string) int64 {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Size()
}
