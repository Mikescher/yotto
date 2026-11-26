package legacy

import (
	"context"
	"path/filepath"
	"testing"

	"yotto/db"
	"yotto/models"
	"yotto/services/connections"
	"yotto/services/events"
	"yotto/services/jobs"
	"yotto/services/live"
	"yotto/services/playlists"
	"yotto/services/settings"
	"yotto/services/ytdlp"
)

// a shortened yt-backup script with placeholders instead of its secrets
const ytBackupScript = `#!/bin/bash
proxy="socks5://PLACEHOLDER"
mkv="$BASE_DIR/yt-backup_vid.cfg"

arr_name+=( 'VBT' )
arr_fn+=( 'dl_yt' )
arr_url+=( "PLvbt" )
arr_dir+=("Videos/Youtube/VBT" )
arr_arch+=( "Videos/Youtube/VBT.archive" )
arr_cfg+=( "$mkv" )
arr_fmt+=( "%(playlist_index)s - %(title)s.%(ext)s" )
arr_ts+=( "$(cat "$timestamp_file" | grep "__${arr_name[-1]}__" | awk '{print $1}' || true )" )

arr_name+=( 'Musik' )
arr_fn+=( 'dl_yt' )
arr_url+=( "PLmusik" )
arr_dir+=("Videos/Youtube/Musik" )
arr_arch+=( "Videos/Youtube/Musik.archive" )
arr_cfg+=( "$webm" )
arr_fmt+=( "%(id)s - %(title)s.%(ext)s" )

arr_name+=( 'Musik_Audio' )
arr_fn+=( 'dl_yt' )
arr_url+=( "PLmusik" )
arr_dir+=("Musik/Youtube" )
arr_arch+=( "Musik/Youtube/Youtube.archive" )
arr_cfg+=( "$mp3" )
arr_fmt+=( "%(playlist_index)s - %(title)s.%(ext)s" )

arr_name+=( 'Anime' )
arr_fn+=( 'dl_yt' )
arr_url+=( "PLanime" )
arr_dir+=("Videos/Youtube/Anime[Raw]" )
arr_arch+=( "Videos/Youtube/Anime.archive" )
arr_cfg+=( "$webm" )
arr_fmt+=( "%(upload_date)s - %(title)s.%(ext)s" )

arr_name+=( 'AVA_Shorts' )
arr_fn+=( 'dl_yt' )
arr_url+=( "PLavashorts" )
arr_dir+=("Videos/Youtube/AvA/Shorts" )
arr_arch+=( "Videos/Youtube/AvA_Shorts.archive" )
arr_cfg+=( "$webm" )
arr_fmt+=( "%(playlist_index)s - %(title)s.%(ext)s" )

# arr_name+=( 'DrachenDoku' )
# arr_fn+=( 'dl_gen' )
# arr_url+=( "https://odysee.com/@x" )

arr_name+=( 'Beats' )
arr_fn+=( 'dl_yt' )
arr_url+=( "PLbeats" )
arr_dir+=("Videos/Youtube/Beats" )
arr_arch+=( "Videos/Youtube/Beats.archive" )
arr_cfg+=( "$webm" )
arr_fmt+=( "%(title)s.%(ext)s" )

arr_name+=( 'Odysee' )
arr_fn+=( 'dl_gen' )
arr_url+=( "https://example.org/channel" )
arr_dir+=("Videos/Odysee" )
arr_arch+=( "Videos/Odysee.archive" )
arr_cfg+=( "$mkv" )
arr_fmt+=( "%(title)s.%(ext)s" )
`

func TestParseYtBackup(t *testing.T) {
	tasks, err := ParseYtBackup(ytBackupScript)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 7 {
		t.Fatalf("%d tasks", len(tasks))
	}
	a := tasks[3]
	if a.Name != "Anime" || a.Func != "dl_yt" || a.PlaylistID != "PLanime" || a.Dir != "Videos/Youtube/Anime[Raw]" ||
		a.Archive != "Videos/Youtube/Anime.archive" || a.Config != "webm" || a.Template != "%(upload_date)s - %(title)s.%(ext)s" {
		t.Fatalf("%+v", a)
	}
	if _, err := ParseYtBackup("arr_fn+=( 'dl_yt' )\n"); err == nil {
		t.Fatal("block without name accepted")
	}
	if _, err := ParseYtBackup("arr_name+=( 'X' )\narr_fn+=( 'dl_yt' )\n"); err == nil {
		t.Fatal("incomplete block accepted")
	}
}

func TestFolderMatch(t *testing.T) {
	cases := []struct {
		lib, dir string
		want     int
	}{
		{"/data/Youtube/Anime", "Videos/Youtube/Anime[Raw]", 2},
		{"/data/Youtube/AvA/Shorts", "Videos/Youtube/AvA/Shorts", 3},
		{"/data/Youtube/Shorts", "Videos/Youtube/AvA/Shorts", 1},
		{"/data/Youtube/Musik", "Musik/Youtube", 0},
		{"", "Videos/X", 0},
	}
	for _, c := range cases {
		if got := folderMatch(c.lib, c.dir); got != c.want {
			t.Errorf("%s ~ %s: %d, want %d", c.lib, c.dir, got, c.want)
		}
	}
}

func TestImportYtBackup(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ev := events.New(d, nil)
	j := jobs.New(d, ev, live.New(), jobs.Config{LogDir: t.TempDir()})
	if err := ytdlp.New(d, ev, j, settings.New(d, ev), ytdlp.Config{DataDir: t.TempDir()}).Init(ctx); err != nil {
		t.Fatal(err)
	}
	conns := connections.New(d, ev, connections.Config{DataDir: t.TempDir()})
	dav, err := conns.Create(ctx, models.ConnectionTypeWebDAV, "Nextcloud", map[string]string{"url": "http://127.0.0.1:9/dav/", "user": "u", "password": "p"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	pls := playlists.New(d, ev)
	pls.Schedules = j

	mk := func(name string, path string, yt string) models.PlaylistID {
		lib := models.NewPlaylistLibrary("")
		lib.Path = path
		p, err := pls.Create(ctx, playlists.Input{Name: name, Enabled: true, Library: lib, YoutubePlaylistID: yt}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return p.ID
	}
	vbt := mk("VBT", "/data/Youtube/VBT", "")
	musik := mk("Musik", "/data/Youtube/Musik", "PLmusik")
	anime := mk("Anime", "/data/Youtube/Anime", "")
	shorts := mk("Shorts", "/data/Youtube/Shorts", "")
	ava := mk("Shorts2", "/data/Youtube/AvA/Shorts", "")

	tasks, err := ParseYtBackup(ytBackupScript)
	if err != nil {
		t.Fatal(err)
	}
	opts := YtBackupOptions{WebDAV: dav.ID, DryRun: true}

	res, err := ImportYtBackup(ctx, d, pls, tasks, opts)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := d.ListDownloadTasks(ctx, nil); len(n) != 0 {
		t.Fatal("dry run wrote tasks")
	}
	want := map[string][2]string{
		"VBT": {"VBT", "folder"}, "Musik": {"Musik", "yt-id"}, "Musik_Audio": {"Musik", "yt-id"}, "Anime": {"Anime", "folder"},
		"AVA_Shorts": {"Shorts2", "folder"}, "Beats": {"Beats", "new"},
	}
	for _, r := range res {
		if r.Task.Name == "Odysee" {
			if r.Action != TaskSkipped {
				t.Errorf("dl_gen task: %s", r.Action)
			}
			continue
		}
		if w := want[r.Task.Name]; r.Playlist != w[0] || string(r.Match) != w[1] || r.Action != TaskAdded {
			t.Errorf("%s → %s (%s) %s, want %v", r.Task.Name, r.Playlist, r.Match, r.Action, w)
		}
	}

	opts.DryRun = false
	if _, err := ImportYtBackup(ctx, d, pls, tasks, opts); err != nil {
		t.Fatal(err)
	}
	all, _ := d.ListDownloadTasks(ctx, nil)
	if len(all) != 6 {
		t.Fatalf("%d tasks stored", len(all))
	}
	m, _ := d.ListDownloadTasks(ctx, &musik)
	if len(m) != 2 || m[0].Name != "Musik" || m[1].Name != "Musik_Audio" || m[1].TargetPath != "Musik/Youtube" || *m[1].TargetConnectionID != dav.ID {
		t.Fatalf("musik tasks %+v", m)
	}
	for id, yt := range map[models.PlaylistID]string{vbt: "PLvbt", anime: "PLanime", ava: "PLavashorts", shorts: ""} {
		p, _ := d.GetPlaylist(ctx, id)
		if derefString(p.YoutubePlaylistID) != yt {
			t.Errorf("%s: yt id %v, want %q", p.Name, p.YoutubePlaylistID, yt)
		}
	}
	beats, _ := d.GetPlaylistByName(ctx, "", "Beats")
	if beats == nil {
		t.Fatal("download-only playlist not created")
	}
	if lib, _ := d.GetPlaylistLibrary(ctx, beats.ID); lib == nil || lib.Enabled {
		t.Fatalf("new playlist has a library: %+v", lib)
	}
	if mod, _ := d.GetPlaylistDownload(ctx, vbt); mod == nil || mod.Enabled {
		t.Fatalf("module enabled without -enable: %+v", mod)
	}

	opts.Enable = true
	res, err = ImportYtBackup(ctx, d, pls, tasks, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.Action != TaskUnchanged && r.Action != TaskSkipped {
			t.Errorf("second import: %s %s", r.Task.Name, r.Action)
		}
	}
	if all2, _ := d.ListDownloadTasks(ctx, nil); len(all2) != 6 {
		t.Fatalf("second import: %d tasks", len(all2))
	}
	if mod, _ := d.GetPlaylistDownload(ctx, vbt); mod == nil || !mod.Enabled {
		t.Fatalf("module not enabled by -enable: %+v", mod)
	}
	if sc, _ := j.Schedule(ctx, models.DownloadScheduleKey(vbt)); sc == nil || !sc.Enabled {
		t.Fatalf("schedule %+v", sc)
	}
}
