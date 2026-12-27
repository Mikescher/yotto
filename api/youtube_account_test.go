package api

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"yotto/models"
	"yotto/services/yttv/yttvfake"
)

func TestYouTubeAccountPages(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	f := yttvfake.New(t)
	f.SetPlaylist("WL", []yttvfake.Video{{ID: "a", Title: "A"}})
	app.Conns.TVBaseURL = f.URL

	csrf := rexCSRF.FindStringSubmatch(c.get("/admin/connections").Body.String())[1]
	if rec := c.post("/admin/connections", url.Values{"_csrf": {csrf}, "type": {"youtube_account"}, "name": {"Ich"}}, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("create: %d", rec.Code)
	}
	acc, err := app.DB.GetConnectionByName(t.Context(), "Ich")
	if err != nil || acc == nil {
		t.Fatal(err)
	}
	page := "/admin/connections/" + string(acc.ID)
	if body := c.get(page).Body.String(); !strings.Contains(body, "nicht angemeldet") || !strings.Contains(body, `form="conn-login"`) {
		t.Fatal("login button missing")
	}
	if rec := c.post(page+"/login", url.Values{"_csrf": {csrf}}, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("login: %d %s", rec.Code, rec.Body.String())
	}
	if body := c.get(page).Body.String(); !strings.Contains(body, yttvfake.UserCode) || !strings.Contains(body, `href="https://www.google.com/device"`) {
		t.Fatal("code not shown")
	}
	f.Confirm()
	waitFor(t, "login", func() bool { _, busy := app.Conns.YouTubeLogin(acc.ID); return !busy })
	frag := c.get(page + "/login").Body.String()
	if !strings.Contains(frag, "data-live") || !strings.Contains(frag, "Watch Later ist lesbar") || strings.Contains(frag, "<html") {
		t.Fatalf("fragment after the login: %s", frag)
	}
	if body := c.get(page).Body.String(); strings.Contains(body, "geheim") || strings.Contains(body, "tv-secret") {
		t.Fatal("login data rendered")
	}

	yt, err := app.Conns.Create(t.Context(), models.ConnectionTypeYouTube, "YT", map[string]string{"api_key": "k"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	form := playlistForm(csrf, "Watch Later", "")
	form.Del("lib_enabled")
	form.Set("unlisted", "1")
	form.Set("youtube_playlist", "https://www.youtube.com/playlist?list=WL")
	form.Set("api_enabled", "1")
	form.Set("api_notify", "1")
	form.Set("api_connection", string(yt.ID))
	if body := c.post("/admin/playlists", form, nil).Body.String(); !strings.Contains(body, "API-Sync: YouTube-Konto fehlt.") {
		t.Fatal("Watch Later without an account accepted")
	}
	form.Set("api_account", string(acc.ID))
	rec := c.post("/admin/playlists", form, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create playlist: %d %s", rec.Code, rec.Body.String())
	}
	loc, _, _ := strings.Cut(rec.Header().Get("Location"), "?")
	body := c.get(loc).Body.String()
	for _, want := range []string{`<option value="` + string(acc.ID) + `" selected>Ich</option>`, `name="api_notify_verified" value="1" checked`, "Zur Playlist"} {
		if !strings.Contains(body, want) {
			t.Errorf("playlist page lacks %q", want)
		}
	}
	if body := c.get(page).Body.String(); !strings.Contains(body, "API-Sync Grp/Watch Later") {
		t.Error("usage of the account not listed")
	}
}
