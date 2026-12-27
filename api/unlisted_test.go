package api

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestUnlistedPlaylist(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	pid, dir := libraryFixture(t, app)
	page := "/p/" + string(pid)
	admin := "/admin/playlists/" + string(pid)

	body := c.get(admin).Body.String()
	if !strings.Contains(body, `href="`+page+`"`) || !strings.Contains(body, "Zur Playlist") {
		t.Fatal("detail page lacks the link to the playlist")
	}
	csrf := rexCSRF.FindStringSubmatch(body)[1]
	save := func(mod func(url.Values)) {
		t.Helper()
		form := playlistForm(csrf, "Geheim", dir)
		mod(form)
		if rec := c.post(admin, form, nil); rec.Code != http.StatusSeeOther {
			t.Fatalf("save: %d %s", rec.Code, rec.Body.String())
		}
	}
	save(func(f url.Values) { f.Set("unlisted", "1") })
	if p, err := app.DB.GetPlaylist(t.Context(), pid); err != nil || !p.Unlisted {
		t.Fatalf("not stored: %+v %v", p, err)
	}

	rec := c.get(page)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Über Alles") || !strings.Contains(rec.Body.String(), "Geheim") {
		t.Fatalf("unlisted playlist is not reachable by URL: %d", rec.Code)
	}
	if strings.Contains(strings.Join(rec.Header().Values("Set-Cookie"), ";"), string(pid)) {
		t.Error("unlisted playlist is remembered as the start page")
	}
	v := videoByTitle(t, app, pid, "Über Alles")
	if rec := c.get("/watch/" + string(v.ID)); rec.Code != http.StatusOK {
		t.Errorf("watch page: %d", rec.Code)
	}
	if body := c.get("/search?q=Alles").Body.String(); strings.Contains(body, "Über Alles") || strings.Contains(body, page) {
		t.Error("search or its playlist menu shows the unlisted playlist")
	}
	if loc := c.get("/").Header().Get("Location"); loc != "" {
		t.Errorf("start page redirects to %q", loc)
	}
	if body := c.get(admin).Body.String(); !strings.Contains(body, ">unlisted</span>") || !strings.Contains(body, `name="unlisted" value="1" checked`) {
		t.Error("admin page does not show the state")
	}

	save(func(f url.Values) { f.Del("enabled") })
	if body := c.get(admin).Body.String(); strings.Contains(body, "Zur Playlist") {
		t.Error("link to a playlist without a page")
	}
	if p, _ := app.DB.GetPlaylist(t.Context(), pid); p == nil || p.Unlisted {
		t.Error("unlisted was not switched off")
	}
}
