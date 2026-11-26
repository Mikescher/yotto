package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"yotto/models"
)

func TestOrderPages(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	ctx := context.Background()
	pid, _ := libraryFixture(t, app)
	uber := videoByTitle(t, app, pid, "Über Alles")
	plain := videoByTitle(t, app, pid, "plain.mp4")

	file := "Youtube abc123\n# keep me\nfilename plain.mp4\n"
	if _, err := app.Order.Import(ctx, pid, "Favorites.txt", file, nil); err != nil {
		t.Fatal(err)
	}

	pos := func(body string, id models.VideoID) int {
		return strings.Index(body, `<a class="ttl" href="/watch/`+string(id)+`"`)
	}
	// the fixture's default sort is order-desc: last line first
	body := c.get("/p/" + string(pid)).Body.String()
	if p1, p2 := pos(body, plain.ID), pos(body, uber.ID); p1 < 0 || p2 < 0 || p1 > p2 {
		t.Errorf("order-desc: plain (%d) must precede Über Alles (%d)", p1, p2)
	}
	for _, want := range []string{`data-o="0"`, `data-o="1"`, `data-value="order-desc"`, `data-value="order-asc"`} {
		if !strings.Contains(body, want) {
			t.Errorf("playlist page lacks %q", want)
		}
	}
	body = c.get("/p/" + string(pid) + "?sort=order-asc").Body.String()
	if p1, p2 := pos(body, plain.ID), pos(body, uber.ID); p1 < p2 {
		t.Errorf("order-asc: Über Alles must come first")
	}

	body = c.get("/search?q=a&sort=order-asc").Body.String()
	if strings.Contains(body, `data-value="order-asc"`) || strings.Contains(body, `data-o=`) {
		t.Error("the global search has no playlist order")
	}

	if rec := c.get("/admin/playlists/" + string(pid) + "/order.txt"); rec.Code != http.StatusOK || rec.Body.String() != file {
		t.Errorf("order.txt: %d %q", rec.Code, rec.Body.String())
	}

	page := c.get("/admin/playlists/" + string(pid)).Body.String()
	for _, want := range []string{`name="order_filename"`, `value="Favorites.txt"`, `2 Einträge`, `Noch kein Order-Repository`, `id="order"`} {
		if !strings.Contains(page, want) {
			t.Errorf("playlist form lacks %q", want)
		}
	}
	csrf := rexCSRF.FindStringSubmatch(page)[1]

	// a file name used by another playlist is rejected
	form := url.Values{"_csrf": {csrf}, "name": {"Other"}, "enabled": {"1"}, "lib_view": {"grid"}, "lib_sort": {"date-desc"}, "lib_width": {"normal"},
		"lib_mode": {"auto"}, "order_enabled": {"1"}, "order_filename": {"Favorites.txt"}}
	if rec := c.post("/admin/playlists", form, nil); !strings.Contains(rec.Body.String(), "gehört schon zu einer anderen Playlist") {
		t.Errorf("duplicate file name accepted: %d", rec.Code)
	}

	settings := c.get("/admin/settings").Body.String()
	for _, want := range []string{`id="order-repo"`, `name="s.order.git_remote"`, `name="s.order.git_branch"`, `Schlüssel erzeugen`} {
		if !strings.Contains(settings, want) {
			t.Errorf("settings page lacks %q", want)
		}
	}
	if rec := c.post("/admin/settings/order-key", url.Values{"_csrf": {csrf}}, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("generate key: %d", rec.Code)
	}
	settings = c.get("/admin/settings?msg=key").Body.String()
	if !strings.Contains(settings, "ssh-ed25519 ") || strings.Contains(settings, "PRIVATE KEY") {
		t.Error("settings page must show the public key and only that")
	}

	if rec := c.post("/admin/playlists/"+string(pid)+"/order/push", url.Values{"_csrf": {csrf}}, nil); rec.Code != http.StatusSeeOther {
		t.Errorf("push: %d", rec.Code)
	}
}
