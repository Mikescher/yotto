package legacy

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"yotto/db"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/ordersync"
	"yotto/services/playlists"
)

func TestImportOrders(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	ev := events.New(d, nil)
	pls := playlists.New(d, ev)

	lib := models.NewPlaylistLibrary("")
	lib.Path = "/videos/Favorites"
	fav, err := pls.Create(ctx, playlists.Input{Name: "Favorites", Enabled: true, Library: lib}, nil)
	if err != nil {
		t.Fatal(err)
	}
	lib.Path = "/videos/Coldmirror/HP"
	hp, err := pls.Create(ctx, playlists.Input{Name: "Harry", Group: "Coldmirror", Enabled: true, Library: lib}, nil)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	favText := "youtube  abc\n# note\nfilename x.mkv [2020-01-01 10:00]    // (auto-add)\n"
	hpText := "Youtube abc\n"
	for name, text := range map[string]string{"Favorites.txt": favText, "HP.txt": hpText, "Unused.txt": "youtube x\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	rc, err := ParseRunconf(`
--path="{ name: 'Favorites', path: '/data/Youtube/Favorites', ext_order: '/order/Favorites.txt' }"
--path="{ name: 'HP renamed', path: '/data/Youtube/Coldmirror/HP', ext_order: '/order/HP.txt' }"
--path="{ name: 'Gone', path: '/data/Youtube/Gone', ext_order: '/order/Gone.txt' }"
--path="{ name: 'NoOrder', path: '/data/Youtube/NoOrder' }"`)
	if err != nil {
		t.Fatal(err)
	}
	maps := []PathMapping{{From: "/data/Youtube", To: "/videos"}}
	svc := ordersync.New(d, ev, nil, nil, t.TempDir())

	res, unassigned, err := ImportOrders(ctx, d, svc, rc, dir, maps)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 3 || len(unassigned) != 1 || unassigned[0] != "Unused.txt" {
		t.Fatalf("results: %+v, unassigned %v", res, unassigned)
	}
	if r := res[0]; r.Playlist != fav.ID || !r.Identical || r.Entries != 2 || r.Lines != 3 || r.Filename != "Favorites.txt" {
		t.Errorf("favorites: %+v", r)
	}
	if r := res[1]; r.Playlist != hp.ID || !r.Identical || r.Problem != "" {
		t.Errorf("found by library folder: %+v", r)
	}
	if r := res[2]; r.Problem == "" {
		t.Errorf("unknown playlist must be reported: %+v", r)
	}
	o, err := d.GetPlaylistOrder(ctx, hp.ID)
	if err != nil || o == nil || !o.Enabled || o.Filename != "HP.txt" {
		t.Fatalf("module: %+v %v", o, err)
	}

	again, _, err := ImportOrders(ctx, d, svc, rc, dir, maps)
	if err != nil || !again[0].Unchanged || !again[1].Unchanged {
		t.Fatalf("second run must change nothing: %+v %v", again, err)
	}
}
