package playlists

import (
	"context"
	"path/filepath"
	"testing"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/events"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

func setup(t *testing.T) (*db.Database, *Service) {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d, New(d, events.New(d, nil))
}

func input(name string, group string) Input {
	lib := models.NewPlaylistLibrary("")
	lib.Path = "/data/" + name
	return Input{Name: name, Group: group, Enabled: true, Library: lib}
}

func TestCreateUpdateDelete(t *testing.T) {
	ctx := context.Background()
	d, svc := setup(t)

	a, err := svc.Create(ctx, input("A", "G"), nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.Create(ctx, input("B", ""), nil)
	if err != nil {
		t.Fatal(err)
	}
	if b.Sort <= a.Sort {
		t.Fatalf("new playlists go to the end: %d %d", a.Sort, b.Sort)
	}

	if _, err := svc.Create(ctx, input("A", "G"), nil); !exerr.IsType(err, yotto.ErrValidation) {
		t.Fatalf("duplicate: %v", err)
	}
	if _, err := svc.Create(ctx, input("A", "Other"), nil); err != nil {
		t.Fatalf("same name in another group: %v", err)
	}

	in := input("A", "G")
	in.YoutubePlaylistID = "https://www.youtube.com/playlist?list=PLFh9dsTBPE65O6d6JAaivZJL87_yZHcWV"
	in.Library.DefaultView = models.LibraryViewCompact
	_, changed, err := svc.Update(ctx, a.ID, in, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 2 || changed[0] != "youtube_playlist_id" || changed[1] != "library.default_view" {
		t.Fatalf("changed: %v", changed)
	}
	p, _ := d.GetPlaylist(ctx, a.ID)
	if p.YoutubePlaylistID == nil || *p.YoutubePlaylistID != "PLFh9dsTBPE65O6d6JAaivZJL87_yZHcWV" {
		t.Fatalf("youtube id: %v", p.YoutubePlaylistID)
	}
	if _, changed, _ = svc.Update(ctx, a.ID, in, nil); len(changed) != 0 {
		t.Fatalf("no-op update changed %v", changed)
	}

	if err := svc.Move(ctx, b.ID, -1, nil); err != nil {
		t.Fatal(err)
	}
	pls, _ := d.ListPlaylists(ctx)
	if pls[0].ID != b.ID {
		t.Fatalf("move: %+v", pls)
	}

	if err := svc.Delete(ctx, a.ID, nil); err != nil {
		t.Fatal(err)
	}
	if lib, _ := d.GetPlaylistLibrary(ctx, a.ID); lib != nil {
		t.Fatal("library module must be deleted with the playlist")
	}

	evs, _ := d.ListRecentEvents(ctx, 100)
	counts := map[models.EventType]int{}
	for _, e := range evs {
		counts[e.Type]++
	}
	if counts[models.EventPlaylistCreated] != 3 || counts[models.EventPlaylistUpdated] != 2 || counts[models.EventPlaylistDeleted] != 1 {
		t.Fatalf("events: %v", counts)
	}
}

func TestValidation(t *testing.T) {
	ctx := context.Background()
	_, svc := setup(t)
	bad := []func(in *Input){
		func(in *Input) { in.Name = " " },
		func(in *Input) { in.Name = "a/b" },
		func(in *Input) { in.Library.Path = "relative" },
		func(in *Input) { in.Library.RecursionDepth = 99 },
		func(in *Input) { in.Library.DefaultView = "nope" },
		func(in *Input) { in.Library.FileFilter = "sub/*.mkv" },
		func(in *Input) { in.YoutubePlaylistID = "https://www.youtube.com/watch?v=abc" },
	}
	for i, mod := range bad {
		in := input("X", "")
		mod(&in)
		if _, err := svc.Create(ctx, in, nil); !exerr.IsType(err, yotto.ErrValidation) {
			t.Errorf("case %d: expected validation error, got %v", i, err)
		}
	}

	in := input("Y", "")
	in.Library.Enabled = false
	in.Library.Path = ""
	if _, err := svc.Create(ctx, in, nil); err != nil {
		t.Errorf("disabled library without path must be allowed: %v", err)
	}
}
