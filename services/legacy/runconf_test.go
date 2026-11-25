package legacy

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"yotto/db"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/playlists"
)

const sampleRunconf = `--htmltitle="Youtube Backups"

# comment line
--cronrefresh-interval=21600
--display=grid
--order=external-desc
--width=medium
--videomode=transcoded
--disable-videomode=vlc-local
--trim-info-json
--webm-convert-params=" -cpu-used -1 "

--path="
{
  name:               'Favorites',
  path:               '/data/Youtube/Favorites',
  order:              'external-desc',
  videomode_disabled: ['raw-seekable', 'raw'],
  ext_order:          '/order/Favorites.txt',
}"

--path="
{
  name:                  'Coldmirror/Harry Potter',
  path:                  '/data/Youtube/Coldmirror/HP',
  order:                 'date-asc',
  display:               'detailed',
  videomode:             'raw-seekable',
  use_filename_as_title: true,
}"

--path="
{ 
  name:      'Musik',
  path:      '/data/Youtube/Musik',
  display:   'compact',
  width:     'small',
  order:     'rating',
  videomode: 'url',
  recursion: 2,
  filter:    '*.webm',
}"

--path=/plain/folder
`

func TestParseRunconf(t *testing.T) {
	rc, err := ParseRunconf(sampleRunconf)
	if err != nil {
		t.Fatal(err)
	}
	if rc.Display != "grid" || rc.Order != "external-desc" || rc.Width != "medium" || rc.Videomode != "transcoded" {
		t.Fatalf("globals: %+v", rc)
	}
	want := []RunconfPath{
		{Name: "Favorites", Path: "/data/Youtube/Favorites", Order: "external-desc", ExtOrder: "/order/Favorites.txt", Filter: "*"},
		{Name: "Coldmirror/Harry Potter", Path: "/data/Youtube/Coldmirror/HP", Order: "date-asc", Display: "detailed", Videomode: "raw-seekable", UseFilenameAsTitle: true, Filter: "*"},
		{Name: "Musik", Path: "/data/Youtube/Musik", Display: "compact", Width: "small", Order: "rating", Videomode: "url", Recursion: 2, Filter: "*.webm"},
		{Name: "/plain/folder", Path: "/plain/folder", Filter: "*"},
	}
	if !reflect.DeepEqual(rc.Paths, want) {
		t.Fatalf("paths:\n got %+v\nwant %+v", rc.Paths, want)
	}
}

func TestParseRunconfErrors(t *testing.T) {
	for _, in := range []string{
		`--path="{ name: 'x' }"`,
		`--path="{ name: 'x', path: '/a' "`,
		`--path="{ name: 'x, path: '/a' }"`,
		`positional`,
	} {
		if _, err := ParseRunconf(in); err == nil {
			t.Errorf("expected error for %q", in)
		}
	}
}

func TestSplitArgs(t *testing.T) {
	got := splitArgs(`--a=1  --b="x y" --c=\"q\" --d=^^`)
	want := []string{"--a=1", "--b=x y", `--c="q"`, "--d=^"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestLaxJSON(t *testing.T) {
	v, err := parseLaxJSON(`{ a: 'x\'y', "b": [1, 2.5, true, null,], c: { d: "ü" }, }`)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"a": "x'y", "b": []any{1.0, 2.5, true, nil}, "c": map[string]any{"d": "ü"}}
	if !reflect.DeepEqual(v, want) {
		t.Fatalf("got %#v", v)
	}
}

func TestMapPath(t *testing.T) {
	maps := []PathMapping{
		{From: "/data/Youtube", To: "/home/u/Videos/Youtube"},
		{From: "/data/Youtube/Special", To: "/mnt/special"},
	}
	cases := map[string]string{
		"/data/Youtube/Favorites":     "/home/u/Videos/Youtube/Favorites",
		"/data/Youtube":               "/home/u/Videos/Youtube",
		"/data/Youtube/Special/x":     "/mnt/special/x",
		"/data/YoutubeOther/x":        "/data/YoutubeOther/x",
		"/data/Youtube/Playlists/A B": "/home/u/Videos/Youtube/Playlists/A B",
	}
	for in, want := range cases {
		if got := MapPath(in, maps); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
	if _, err := ParsePathMapping("relative=/x"); err == nil {
		t.Error("expected error for relative mapping")
	}
}

func TestTranslatePath(t *testing.T) {
	rc, err := ParseRunconf(sampleRunconf)
	if err != nil {
		t.Fatal(err)
	}
	maps := []PathMapping{{From: "/data/Youtube", To: "/srv/yt"}}

	fav := TranslatePath(rc, rc.Paths[0], maps)
	if fav.Group != "" || fav.Name != "Favorites" || fav.Library.Path != "/srv/yt/Favorites" ||
		fav.Library.DefaultView != models.LibraryViewGrid || fav.Library.DefaultSort != models.LibrarySortOrderDesc ||
		fav.Library.DefaultWidth != models.LibraryWidthNormal || fav.Library.DefaultPlayMode != models.PlayModeAuto ||
		!fav.Library.PregenTranscodes || len(fav.Warnings) != 0 {
		t.Errorf("favorites: %+v", fav)
	}

	hp := TranslatePath(rc, rc.Paths[1], maps)
	if hp.Group != "Coldmirror" || hp.Name != "Harry Potter" || !hp.Library.TitleFromFilename ||
		hp.Library.DefaultView != models.LibraryViewDetailed || hp.Library.DefaultSort != models.LibrarySortDateAsc ||
		hp.Library.DefaultPlayMode != models.PlayModeFile || hp.Library.PregenTranscodes {
		t.Errorf("harry potter: %+v", hp)
	}

	m := TranslatePath(rc, rc.Paths[2], maps)
	if m.Library.DefaultView != models.LibraryViewCompact || m.Library.DefaultWidth != models.LibraryWidthNarrow ||
		m.Library.DefaultSort != models.LibrarySortDateDesc || m.Library.DefaultPlayMode != models.PlayModeYouTube ||
		m.Library.RecursionDepth != 2 || m.Library.FileFilter != "*.webm" || len(m.Warnings) != 1 {
		t.Errorf("musik: %+v", m)
	}
}

func TestImportRunconfIdempotent(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	ev := events.New(d, nil)
	svc := playlists.New(d, ev)

	rc, err := ParseRunconf(sampleRunconf)
	if err != nil {
		t.Fatal(err)
	}
	rc.Paths = rc.Paths[:3]
	maps := []PathMapping{{From: "/data/Youtube", To: "/srv/yt"}}

	res, err := ImportRunconf(ctx, d, svc, rc, maps)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.Action != ImportCreated {
			t.Fatalf("first import: %+v", r)
		}
	}
	pls, err := d.ListPlaylists(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(pls) != 3 || pls[1].Group != "Coldmirror" || pls[1].Name != "Harry Potter" || pls[0].Sort >= pls[1].Sort {
		t.Fatalf("playlists: %+v", pls)
	}

	// manual changes that the runconf does not know must survive a re-import
	in := playlists.Input{Name: pls[0].Name, Group: pls[0].Group, YoutubePlaylistID: "PLabc", Enabled: true}
	lib, err := d.GetPlaylistLibrary(ctx, pls[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	in.Library = *lib
	in.Library.PregenPreviews = false
	if _, _, err := svc.Update(ctx, pls[0].ID, in, nil); err != nil {
		t.Fatal(err)
	}
	evBefore, _ := d.ListRecentEvents(ctx, 1000)

	res, err = ImportRunconf(ctx, d, svc, rc, maps)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.Action != ImportUnchanged {
			t.Fatalf("second import must not change anything: %+v", r)
		}
	}
	evAfter, _ := d.ListRecentEvents(ctx, 1000)
	if len(evAfter) != len(evBefore) {
		t.Fatalf("second import wrote events")
	}
	p, _ := d.GetPlaylist(ctx, pls[0].ID)
	lib, _ = d.GetPlaylistLibrary(ctx, pls[0].ID)
	if p.YoutubePlaylistID == nil || *p.YoutubePlaylistID != "PLabc" || lib.PregenPreviews {
		t.Fatalf("manual fields lost: %+v %+v", p, lib)
	}

	rc.Paths[1].Order = "date-desc"
	res, err = ImportRunconf(ctx, d, svc, rc, maps)
	if err != nil {
		t.Fatal(err)
	}
	if res[1].Action != ImportUpdated || !reflect.DeepEqual(res[1].Changed, []string{"library.default_sort"}) {
		t.Fatalf("changed runconf: %+v", res[1])
	}
}
