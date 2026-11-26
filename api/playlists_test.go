package api

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yotto/models"
)

func playlistForm(csrf string, name string, path string) url.Values {
	return url.Values{
		"_csrf": {csrf}, "name": {name}, "group": {"Grp"}, "enabled": {"1"},
		"lib_enabled": {"1"}, "lib_path": {path}, "lib_view": {"detailed"}, "lib_sort": {"title"},
		"lib_width": {"wide"}, "lib_mode": {"file"}, "lib_recursion": {"1"}, "lib_filter": {"*"},
		"lib_pregen_thumbs": {"1"},
	}
}

func TestAdminPlaylists(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	ctx := context.Background()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.mkv"), []byte("v"), 0o644); err != nil {
		t.Fatal(err)
	}

	page := c.get("/admin/playlists/new")
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `id="pl-form"`) {
		t.Fatalf("new page: %d", page.Code)
	}
	csrf := rexCSRF.FindStringSubmatch(page.Body.String())[1]

	rec := c.post("/admin/playlists", playlistForm(csrf, "", dir), nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Name fehlt") {
		t.Fatalf("validation: %d", rec.Code)
	}

	rec = c.post("/admin/playlists", playlistForm(csrf, "Fav", dir), nil)
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/admin/playlists/PLY") {
		t.Fatalf("create: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	loc, _, _ := strings.Cut(rec.Header().Get("Location"), "#")
	id := models.PlaylistID(strings.TrimPrefix(strings.Split(loc, "?")[0], "/admin/playlists/"))

	lib, err := app.DB.GetPlaylistLibrary(ctx, id)
	if err != nil || lib == nil {
		t.Fatalf("library: %v %v", lib, err)
	}
	if lib.Path != dir || lib.DefaultView != models.LibraryViewDetailed || lib.RecursionDepth != 1 || !lib.PregenThumbs || lib.PregenPreviews {
		t.Fatalf("stored library: %+v", lib)
	}

	if _, err := app.Library.Scan(ctx, id, nil); err != nil {
		t.Fatal(err)
	}

	body := c.get(loc).Body.String()
	for _, want := range []string{"Playlist angelegt", `value="Fav"`, `value="Grp"`, "Ordner vorhanden", `<option value="detailed" selected`, `id="thumbexport"`, "Jetzt exportieren"} {
		if !strings.Contains(body, want) {
			t.Errorf("detail page lacks %q", want)
		}
	}

	form := playlistForm(csrf, "Favorites", dir)
	if rec := c.post("/admin/playlists/"+string(id), form, nil); rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "msg=saved") {
		t.Fatalf("update: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec := c.post("/admin/playlists/"+string(id), form, nil); !strings.Contains(rec.Header().Get("Location"), "msg=unchanged") {
		t.Fatalf("no-op update: %q", rec.Header().Get("Location"))
	}

	if rec := c.post("/admin/playlists/"+string(id)+"/scan", url.Values{"_csrf": {csrf}}, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("scan: %d", rec.Code)
	}
	if st, err := app.Library.ScanStates(ctx); err != nil || st[id] != "queued" {
		t.Fatalf("scan state: %v %v", st, err)
	}

	list := c.get("/admin/playlists").Body.String()
	if !strings.Contains(list, "Favorites") || !strings.Contains(list, "Scan geplant") {
		t.Errorf("list page lacks playlist or scan state")
	}

	if rec := c.get("/admin/playlists/PLYdoesnotexist"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown playlist: %d", rec.Code)
	}

	if rec := c.post("/admin/playlists/"+string(id)+"/delete", url.Values{"_csrf": {csrf}}, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("delete: %d", rec.Code)
	}
	if p, _ := app.DB.GetPlaylist(ctx, id); p != nil {
		t.Fatal("playlist not deleted")
	}

	evs, _ := app.DB.ListRecentEvents(ctx, 100)
	seen := map[models.EventType]bool{}
	for _, e := range evs {
		seen[e.Type] = true
		if e.Type == models.EventPlaylistCreated && (e.AccountID == nil || e.CreatedAt.After(time.Now())) {
			t.Errorf("created event without actor: %+v", e)
		}
	}
	for _, typ := range []models.EventType{models.EventPlaylistCreated, models.EventPlaylistUpdated, models.EventPlaylistDeleted, models.EventVideoFound} {
		if !seen[typ] {
			t.Errorf("missing event %s", typ)
		}
	}
}

func TestAdminPlaylistAPISyncModule(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	ctx := context.Background()

	yt, err := app.Conns.Create(ctx, models.ConnectionTypeYouTube, "YT", map[string]string{"api_key": "k", "base_url": "http://127.0.0.1:9/"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	dav, err := app.Conns.Create(ctx, models.ConnectionTypeWebDAV, "Cloud", map[string]string{"url": "http://127.0.0.1:9/dav/", "user": "u", "password": "p"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	page := c.get("/admin/playlists/new")
	body := page.Body.String()
	csrf := rexCSRF.FindStringSubmatch(body)[1]
	for _, want := range []string{`id="apisync"`, `name="api_cron" type="text" value="30 23 * * *"`, `<option value="` + string(yt.ID) + `">YT</option>`, `name="api_notify" value="1" checked`} {
		if !strings.Contains(body, want) {
			t.Errorf("new page lacks %q", want)
		}
	}

	form := playlistForm(csrf, "Fav", t.TempDir())
	form.Set("api_enabled", "1")
	form.Set("api_connection", string(yt.ID))
	form.Set("api_notify", "1")
	rec := c.post("/admin/playlists", form, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "API-Sync braucht eine YouTube-Playlist") {
		t.Fatalf("missing playlist id: %d", rec.Code)
	}
	form.Set("youtube_playlist", "https://www.youtube.com/playlist?list=PLabc")
	form.Set("api_cron", "nonsense")
	if rec := c.post("/admin/playlists", form, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Cron") {
		t.Fatalf("invalid cron: %d", rec.Code)
	}
	form.Set("api_cron", "15 22 * * *")
	form.Set("api_tvc_enabled", "1")
	form.Set("api_tvc_connection", string(dav.ID))
	form.Set("api_tvc_folder", "/Backup/TVC/yt_favorites.json/")
	rec = c.post("/admin/playlists", form, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	loc, _, _ := strings.Cut(rec.Header().Get("Location"), "#")
	id := models.PlaylistID(strings.TrimPrefix(strings.Split(loc, "?")[0], "/admin/playlists/"))

	a, err := app.DB.GetPlaylistAPISync(ctx, id)
	if err != nil || a == nil || !a.Enabled || a.TVCFolder != "Backup/TVC/yt_favorites.json" || !a.Notify || a.TVCConnectionID == nil || *a.TVCConnectionID != dav.ID {
		t.Fatalf("stored module %+v %v", a, err)
	}
	sc, err := app.Jobs.Schedule(ctx, models.APISyncScheduleKey(id))
	if err != nil || sc == nil || sc.Cron != "15 22 * * *" || !sc.Enabled || sc.JobType != "apisync.playlist" || sc.NextRunAt == nil {
		t.Fatalf("schedule %+v %v", sc, err)
	}

	// disabling keeps the schedule but switches it off
	form.Del("api_enabled")
	if rec := c.post("/admin/playlists/"+string(id), form, nil); !strings.Contains(rec.Header().Get("Location"), "msg=saved") {
		t.Fatalf("update: %q", rec.Header().Get("Location"))
	}
	if sc, _ := app.Jobs.Schedule(ctx, models.APISyncScheduleKey(id)); sc == nil || sc.Enabled {
		t.Fatalf("schedule after disabling %+v", sc)
	}
	body = c.get(loc).Body.String()
	for _, want := range []string{`value="15 22 * * *"`, `value="Backup/TVC/yt_favorites.json"`, "Jetzt synchronisieren"} {
		if !strings.Contains(body, want) {
			t.Errorf("detail page lacks %q", want)
		}
	}
	if rec := c.post("/admin/playlists/"+string(id)+"/apisync/sync", url.Values{"_csrf": {csrf}}, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("sync: %d", rec.Code)
	}
}
