package media

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"yotto/models"
	"yotto/services/jobs"
)

func TestHashFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "v.bin")
	if err := os.WriteFile(p, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	var read int64
	h, err := HashFile(context.Background(), p, func(n int64) { read = n })
	if err != nil || h != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" || read != 3 {
		t.Fatalf("hash %s read %d: %v", h, read, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := HashFile(ctx, p, nil); err == nil {
		t.Fatal("a cancelled context must stop hashing")
	}
}

// addPlaylist creates another playlist with its own library folder.
func (f *fixture) addPlaylist(name string) (models.Playlist, string) {
	f.t.Helper()
	now := time.Now()
	pl := models.Playlist{ID: models.NewPlaylistID(), Name: name, Sort: 20, Enabled: true, CreatedAt: now, UpdatedAt: now}
	lib := models.NewPlaylistLibrary(pl.ID)
	lib.Path = f.t.TempDir()
	if err := f.db.CreatePlaylist(f.ctx, pl, &lib); err != nil {
		f.t.Fatal(err)
	}
	return pl, lib.Path
}

func (f *fixture) runFor(pid models.PlaylistID) models.Job {
	f.t.Helper()
	j, err := f.media.EnqueuePlaylist(f.ctx, pid, false, false, jobs.Options{})
	if err != nil {
		f.t.Fatal(err)
	}
	return f.wait(j.ID)
}

func (f *fixture) scanOf(pid models.PlaylistID) error {
	_, err := f.lib.Scan(f.ctx, pid, nil)
	return err
}

func (f *fixture) videoOf(pid models.PlaylistID, name string) models.Video {
	f.t.Helper()
	vids, err := f.db.ListVideos(f.ctx, pid)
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

func (f *fixture) testVideo(dir string, name string, seconds string) {
	f.t.Helper()
	old := f.root
	f.root = dir
	f.ffmpeg("-f", "lavfi", "-i", "testsrc=duration="+seconds+":size=320x240:rate=10", "-c:v", "mpeg4", name)
	f.root = old
}

func copyFile(t *testing.T, src string, dst string) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHashOnlyWhenFileChanges(t *testing.T) {
	requireFFmpeg(t)
	f := newFixture(t)
	f.testVideo(f.root, "a.mkv", "2")
	f.scan()
	if j := f.runPlaylist(false); j.State != models.JobStateOK || *j.Result != "1 Thumbnail, 1 Preview, 1 Probe, 1 Prüfsumme" {
		t.Fatalf("first run: %s %v %v", j.State, j.Result, j.Error)
	}
	a := f.video("a.mkv")
	if a.FileHash == nil || *a.FileHashSize != a.Size || !a.FileHashMTime.Equal(a.MTime) {
		t.Fatalf("hash state %v %v %v", a.FileHash, a.FileHashSize, a.FileHashMTime)
	}

	// nothing changed: no hashing at all
	if j := f.runPlaylist(false); *j.Result != "nichts zu tun" {
		t.Fatalf("second run: %v", j.Result)
	}

	// a new sidecar makes the scanner re-read the video, the hash of the unchanged file stays
	f.ffmpeg("-f", "lavfi", "-i", "color=c=red:size=320x240", "-frames:v", "1", "a.jpg")
	f.scan()
	if v := f.video("a.mkv"); v.ThumbPath == nil || v.CacheHash() != a.CacheHash() {
		t.Fatalf("sidecar change: thumb %v hash %v", v.ThumbPath, v.FileHash)
	}
	if j := f.runPlaylist(false); *j.Result != "1 Thumbnail" {
		t.Fatalf("run after sidecar: %v", j.Result)
	}

	// another mtime: hashed again, same content and cache
	later := a.MTime.Add(time.Hour)
	if err := os.Chtimes(filepath.Join(f.root, "a.mkv"), later, later); err != nil {
		t.Fatal(err)
	}
	f.scan()
	if j := f.runPlaylist(false); *j.Result != "1 Probe, 1 Prüfsumme" {
		t.Fatalf("run after touch: %v", j.Result)
	}
	if v := f.video("a.mkv"); v.CacheHash() != a.CacheHash() || !v.FileHashMTime.Equal(later.Truncate(time.Millisecond)) {
		t.Fatalf("hash after touch: %v %v", v.FileHash, v.FileHashMTime)
	}
}

func TestRenamedFileFindsCache(t *testing.T) {
	requireFFmpeg(t)
	f := newFixture(t)
	f.testVideo(f.root, "a.mkv", "2")
	f.scan()
	f.runPlaylist(false)
	a := f.video("a.mkv")
	before := listDir(t, f.cache)

	if err := os.Rename(filepath.Join(f.root, "a.mkv"), filepath.Join(f.root, "renamed.mkv")); err != nil {
		t.Fatal(err)
	}
	f.scan()
	r := f.video("renamed.mkv")
	if r.ID == a.ID || r.FileHash != nil {
		t.Fatalf("a renamed file is a new row without hash: %s %v", r.ID, r.FileHash)
	}
	if j := f.runPlaylist(false); *j.Result != "1 Probe, 1 Prüfsumme" {
		t.Fatalf("run after rename: %v", j.Result)
	}
	if got := listDir(t, f.cache); len(got) != len(before) {
		t.Fatalf("cache changed: %v → %v", before, got)
	}
	items, err := f.db.ListLibraryVideos(f.ctx, f.pl.ID)
	if err != nil || len(items) != 1 || items[0].ID == a.ID || items[0].ThumbSAt == nil || items[0].PreviewAt == nil {
		t.Fatalf("library list after rename: %+v %v", items, err)
	}
	// the old row is missing and has the same hash; nothing is orphaned while a present video has it
	res, err := f.media.ReconcileCache(f.ctx, nopLog{})
	if err != nil || res.Unowned+res.Unindexed+res.Missing != 0 {
		t.Fatalf("reconcile after rename: %+v %v", res, err)
	}
	fig, err := f.media.CacheFigures(f.ctx)
	if err != nil || fig.Total.Orphans() != 0 {
		t.Fatalf("orphans after rename: %+v %v", fig.Total, err)
	}
}

func TestPlaylistsShareCache(t *testing.T) {
	requireFFmpeg(t)
	f := newFixture(t)
	f.testVideo(f.root, "a.mkv", "2")
	f.scan()
	f.runPlaylist(false)
	before := listDir(t, f.cache)

	pl2, root2 := f.addPlaylist("Second")
	copyFile(t, filepath.Join(f.root, "a.mkv"), filepath.Join(root2, "sub", "copy.mkv"))
	lib2, err := f.db.GetPlaylistLibrary(f.ctx, pl2.ID)
	if err != nil {
		t.Fatal(err)
	}
	lib2.RecursionDepth = 1
	if err := f.db.SavePlaylistLibrary(f.ctx, *lib2); err != nil {
		t.Fatal(err)
	}
	if err := f.scanOf(pl2.ID); err != nil {
		t.Fatal(err)
	}
	if j := f.runFor(pl2.ID); j.State != models.JobStateOK || *j.Result != "1 Probe, 1 Prüfsumme" {
		t.Fatalf("second playlist: %s %v %v", j.State, j.Result, j.Error)
	}
	if got := listDir(t, f.cache); len(got) != len(before) {
		t.Fatalf("the copy must use the same cache files: %v → %v", before, got)
	}
	a, c := f.video("a.mkv"), f.videoOf(pl2.ID, "sub/copy.mkv")
	if a.CacheHash() != c.CacheHash() {
		t.Fatal("same content, different hash")
	}
	fig, err := f.media.CacheFigures(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	r1, r2 := fig.Playlists[f.pl.ID], fig.Playlists[pl2.ID]
	if r1.Thumb.OK != 1 || r2.Thumb.OK != 1 || r2.Preview.OK != 1 || r2.Preview.Files != 1 {
		t.Fatalf("both playlists are covered: %+v / %+v", r1, r2)
	}
	if fig.Total.Preview.Files != 1 || fig.Total.Thumb.Files != 2 || fig.Total.Thumb.OK != 2 {
		t.Fatalf("shared files count once in the total: %+v", fig.Total)
	}
}

func TestChangedContentOrphansOldEntries(t *testing.T) {
	requireFFmpeg(t)
	f := newFixture(t)
	f.testVideo(f.root, "a.mkv", "2")
	f.scan()
	f.runPlaylist(false)
	old := f.video("a.mkv")
	oldPreview := f.entry(old, models.CacheKindPreview, "")

	f.testVideo(f.root, "a.mkv", "3")
	f.scan()
	if j := f.runPlaylist(false); *j.Result != "1 Thumbnail, 1 Preview, 1 Probe, 1 Prüfsumme" {
		t.Fatalf("run after content change: %v", j.Result)
	}
	cur := f.video("a.mkv")
	if cur.ID != old.ID || cur.CacheHash() == old.CacheHash() {
		t.Fatalf("same row, new hash expected: %s %v", cur.ID, cur.FileHash)
	}
	if n := len(listDir(t, f.cache)); n != 6 {
		t.Fatalf("old and new files until the cleanup: %d", n)
	}
	fig, err := f.media.CacheFigures(f.ctx)
	if err != nil || fig.Total.Orphans() != 3 {
		t.Fatalf("old thumbnails and preview are orphans: %+v %v", fig.Total, err)
	}

	res, err := f.media.ReconcileCache(f.ctx, nopLog{})
	if err != nil || res.Unowned != 3 {
		t.Fatalf("reconcile: %+v %v", res, err)
	}
	if exists(f.media.absCache(*oldPreview.Path)) {
		t.Fatal("old preview file left")
	}
	if e, _ := f.db.GetCacheEntry(f.ctx, old.CacheHash(), models.CacheKindPreview, ""); e != nil {
		t.Fatal("old preview entry left")
	}
	if n := len(listDir(t, f.cache)); n != 3 {
		t.Fatalf("only the new files stay: %d", n)
	}
}

func TestMissingFolderKeepsCache(t *testing.T) {
	requireFFmpeg(t)
	f := newFixture(t)
	f.testVideo(filepath.Join(f.root), "a.mkv", "2")
	if err := os.Mkdir(filepath.Join(f.root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.testVideo(filepath.Join(f.root, "sub"), "b.mkv", "3")
	lib, err := f.db.GetPlaylistLibrary(f.ctx, f.pl.ID)
	if err != nil {
		t.Fatal(err)
	}
	lib.RecursionDepth = 1
	if err := f.db.SavePlaylistLibrary(f.ctx, *lib); err != nil {
		t.Fatal(err)
	}
	f.scan()
	f.runPlaylist(false)
	files := listDir(t, f.cache)

	// a subfolder (e.g. a mount below the library) is gone for a while: its video is marked missing, keeps its hash
	away := f.root + "-away"
	if err := os.Rename(filepath.Join(f.root, "sub"), away); err != nil {
		t.Fatal(err)
	}
	f.scan()
	if b := f.video("sub/b.mkv"); b.MissingSince == nil || b.FileHash == nil {
		t.Fatalf("missing video: %v %v", b.MissingSince, b.FileHash)
	}
	// the whole library folder is gone: the scan fails and changes nothing
	if err := os.Rename(f.root, f.root+"-gone"); err != nil {
		t.Fatal(err)
	}
	if err := f.scanOf(f.pl.ID); err == nil {
		t.Fatal("scan of a missing folder must fail")
	}
	if err := os.Rename(f.root+"-gone", f.root); err != nil {
		t.Fatal(err)
	}

	res, err := f.media.ReconcileCache(f.ctx, nopLog{})
	if err != nil || res.Unowned+res.Unindexed+res.Missing != 0 {
		t.Fatalf("reconcile while folders are missing: %+v %v", res, err)
	}
	if _, err := f.media.CleanupTranscodes(f.ctx, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := listDir(t, f.cache); len(got) != len(files) {
		t.Fatalf("cache changed while folders were missing: %v → %v", files, got)
	}

	if err := os.Rename(away, filepath.Join(f.root, "sub")); err != nil {
		t.Fatal(err)
	}
	f.scan()
	if j := f.runPlaylist(false); *j.Result != "nichts zu tun" {
		t.Fatalf("run after the folder is back: %v", j.Result)
	}
	if b := f.video("sub/b.mkv"); b.MissingSince != nil {
		t.Fatal("video must be present again")
	}
}
