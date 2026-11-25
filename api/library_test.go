package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"yotto/application"
	"yotto/models"
	"yotto/services/playlists"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

func writeFile(t *testing.T, path string, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// libraryFixture creates a scanned playlist with two videos (one with thumbnail and info.json) next to a secret file.
func libraryFixture(t *testing.T, app *application.Application) (models.PlaylistID, string) {
	t.Helper()
	ctx := context.Background()
	base := t.TempDir()
	dir := filepath.Join(base, "lib")
	writeFile(t, filepath.Join(base, "secret.jpg"), "SECRET")
	writeFile(t, filepath.Join(dir, "20200101 - Über Alles.mkv"), "video")
	writeFile(t, filepath.Join(dir, "20200101 - Über Alles.jpg"), "JPEGDATA")
	writeFile(t, filepath.Join(dir, "20200101 - Über Alles.info.json"), `{"id":"abc123","extractor_key":"Youtube","title":"Über Alles","uploader":"Chan A","upload_date":"20200101","duration":125}`)
	writeFile(t, filepath.Join(dir, "20200101 - Über Alles.description"), "First line\n  second line")
	writeFile(t, filepath.Join(dir, "plain.mp4"), "video")

	lib := models.NewPlaylistLibrary("")
	lib.Path = dir
	lib.DefaultView = models.LibraryViewCompact
	lib.DefaultSort = models.LibrarySortOrderDesc
	pl, err := app.Playlists.Create(ctx, playlists.Input{Name: "Favorites", Enabled: true, Library: lib}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Library.Scan(ctx, pl.ID, nil); err != nil {
		t.Fatal(err)
	}
	return pl.ID, base
}

func videoByTitle(t *testing.T, app *application.Application, pid models.PlaylistID, title string) models.Video {
	t.Helper()
	vids, err := app.DB.ListVideos(context.Background(), pid)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vids {
		if v.Title == title {
			return v
		}
	}
	t.Fatalf("video %q not found", title)
	return models.Video{}
}

func TestLibraryPages(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	pid, _ := libraryFixture(t, app)
	v := videoByTitle(t, app, pid, "Über Alles")

	rec := c.get("/")
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/p/"+string(pid) {
		t.Fatalf("index: %d %q", rec.Code, rec.Header().Get("Location"))
	}

	body := c.get("/p/" + string(pid)).Body.String()
	for _, want := range []string{
		`data-view="compact"`, `data-ctrl="library"`, `class="plsel"`, `data-lib-set="view" data-value="grid"`,
		`href="/watch/` + string(v.ID) + `"`, `data-d="20200101"`, `data-du="125"`, `/media/thumb/` + string(v.ID) + `?v=`,
		`class="th nothumb"`, `>2 Videos<`, `<span class="id">abc123</span>`, `action="/search"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("playlist page lacks %q", want)
		}
	}
	if strings.Contains(body, `class="desc"`) {
		t.Error("descriptions must only be rendered for the detailed view")
	}
	if c.cookies["yotto_pl"] == nil {
		t.Error("last playlist cookie not set")
	}

	// no-JS menu links carry the state as query, the server applies it
	body = c.get("/p/" + string(pid) + "?view=detailed&sort=title&width=wide").Body.String()
	for _, want := range []string{`data-view="detailed"`, `data-width="wide"`, `<div class="desc">First line second line</div>`, `href="/p/` + string(pid) + `?sort=title&amp;view=grid&amp;width=wide"`} {
		if !strings.Contains(body, want) {
			t.Errorf("state page lacks %q", want)
		}
	}

	if rec := c.get("/p/PLYdoesnotexist"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown playlist: %d", rec.Code)
	}

	rec = c.get("/api/playlists/" + string(pid) + "/descriptions")
	var descs map[string]string
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &descs) != nil || descs[string(v.ID)] != "First line second line" {
		t.Errorf("descriptions: %d %s", rec.Code, rec.Body.String())
	}

	for q, want := range map[string]int{"uber": 1, "ÜBER chan": 1, "abc123": 1, "plain": 1, "mp4 über": 0, "%": 0} {
		body := c.get("/search?q=" + strings.ReplaceAll(q, " ", "+")).Body.String()
		if n := strings.Count(body, `<div class="vc"`); n != want {
			t.Errorf("search %q: %d results, want %d", q, n, want)
		}
	}

	if rec := c.get("/watch/" + string(v.ID)); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Über Alles") {
		t.Errorf("watch placeholder: %d", rec.Code)
	}
}

func TestMediaThumb(t *testing.T) {
	c, pw, app := setupApp(t)
	pid, _ := libraryFixture(t, app)
	v := videoByTitle(t, app, pid, "Über Alles")

	if rec := c.get("/media/thumb/" + string(v.ID)); rec.Code == http.StatusOK {
		t.Fatal("thumbnail served without login")
	}
	login(t, c, pw)

	rec := c.get("/media/thumb/" + string(v.ID) + "?v=" + v.ScanSig[:8])
	if rec.Code != http.StatusOK || rec.Body.String() != "JPEGDATA" || rec.Header().Get("Content-Type") != "image/jpeg" || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("thumb: %d %q %q", rec.Code, rec.Body.String(), rec.Header())
	}
	if rec := c.get("/media/thumb/" + string(v.ID) + "?v=stale"); strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Error("stale version must not be cached immutably")
	}

	setThumb := func(p string) {
		_, err := app.DB.SQ().Exec(context.Background(), "UPDATE videos SET thumb_path = :p WHERE id = :id", sq.PP{"p": p, "id": v.ID})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"../secret.jpg", "/etc/hostname.jpg", "sub/../../secret.jpg", "link.jpg"} {
		if p == "link.jpg" {
			lib, _ := app.DB.GetPlaylistLibrary(context.Background(), pid)
			if err := os.Symlink(filepath.Join(filepath.Dir(lib.Path), "secret.jpg"), filepath.Join(lib.Path, "link.jpg")); err != nil {
				t.Fatal(err)
			}
		}
		setThumb(p)
		rec := c.get("/media/thumb/" + string(v.ID))
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "SECRET") {
			t.Errorf("thumb path %q: %d %q", p, rec.Code, rec.Body.String())
		}
	}

	// the library must not be browsable when disabled
	if _, err := app.DB.SQ().Exec(context.Background(), "UPDATE playlists SET enabled = 0 WHERE id = :id", sq.PP{"id": pid}); err != nil {
		t.Fatal(err)
	}
	setThumb("20200101 - Über Alles.jpg")
	if rec := c.get("/media/thumb/" + string(v.ID)); rec.Code != http.StatusNotFound {
		t.Errorf("disabled playlist thumb: %d", rec.Code)
	}
	if rec := c.get("/p/" + string(pid)); rec.Code != http.StatusNotFound {
		t.Errorf("disabled playlist page: %d", rec.Code)
	}
}
