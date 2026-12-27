package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"yotto/models"
	"yotto/services/notify"
)

func TestConnectionPages(t *testing.T) {
	dav := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, p, _ := r.BasicAuth(); p != "richtig" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:"><d:response><d:href>/dav/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`))
	}))
	defer dav.Close()

	c, pw, app := setupApp(t)
	login(t, c, pw)
	ctx := context.Background()

	page := c.get("/admin/connections").Body.String()
	if !strings.Contains(page, "Noch keine Verbindungen") {
		t.Fatal("empty state missing")
	}
	csrf := rexCSRF.FindStringSubmatch(page)[1]
	for _, typ := range []string{"webdav", "scn", "git", "youtube", "youtube_account", "llm"} {
		body := c.get("/admin/connections/new?type=" + typ).Body.String()
		if !strings.Contains(body, `name="type" value="`+typ+`"`) || !strings.Contains(body, `id="cf-name"`) {
			t.Errorf("new form %s incomplete", typ)
		}
	}

	// create with a wrong password and test right away: understandable error, secret never rendered
	form := url.Values{"_csrf": {csrf}, "type": {"webdav"}, "name": {"Nextcloud"}, "f.url": {dav.URL + "/dav/"}, "f.user": {"mike"},
		"f.password": {"falsch-123"}, "then": {"test"}}
	rec := c.post("/admin/connections", form, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	loc := rec.Header().Get("Location")
	body := c.get(strings.TrimSuffix(loc, "#detail")).Body.String()
	if !strings.Contains(body, "Test fehlgeschlagen:") || !strings.Contains(body, "Benutzername oder Passwort falsch.") {
		t.Fatalf("test result missing:\n%s", body)
	}
	if strings.Contains(body, "falsch-123") || !strings.Contains(body, "gesetzt – leer lassen = unverändert") {
		t.Fatal("password rendered or not marked as set")
	}

	list, err := app.Conns.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("connections: %+v %v", list, err)
	}
	id := list[0].ID
	form = url.Values{"_csrf": {csrf}, "name": {"Nextcloud"}, "f.url": {dav.URL + "/dav/"}, "f.user": {"mike"}, "f.password": {"richtig"}, "then": {"test"}}
	if rec := c.post("/admin/connections/"+string(id), form, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("update: %d", rec.Code)
	}
	body = c.get("/admin/connections/" + string(id)).Body.String()
	if !strings.Contains(body, "Test ok:") || !strings.Contains(body, "Verbunden: 0 Einträge") {
		t.Fatal("successful test not shown")
	}
	// saving without a password keeps it
	form.Del("f.password")
	form.Del("then")
	if rec := c.post("/admin/connections/"+string(id), form, nil); rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "msg=unchanged") {
		t.Fatalf("unchanged save: %d %s", rec.Code, rec.Header().Get("Location"))
	}

	// validation errors keep the input
	form.Set("f.url", "ftp://x")
	if body := c.post("/admin/connections/"+string(id), form, nil).Body.String(); !strings.Contains(body, "URL: http:// oder https://-URL erwartet") || !strings.Contains(body, `value="ftp://x"`) {
		t.Fatal("validation error not shown")
	}

	// a Git connection referenced by the order export: key generation, "used by", delete blocked
	form = url.Values{"_csrf": {csrf}, "type": {"git"}, "name": {"Order"}, "f.remote": {"git@example.com:u/order.git"}}
	rec = c.post("/admin/connections", form, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create git: %d", rec.Code)
	}
	git, err := app.DB.GetConnectionByName(ctx, "Order")
	if err != nil || git == nil {
		t.Fatal(err)
	}
	if rec := c.post("/admin/connections/"+string(git.ID)+"/key", url.Values{"_csrf": {csrf}}, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("key: %d", rec.Code)
	}
	body = c.get("/admin/connections/" + string(git.ID) + "?msg=key").Body.String()
	if !strings.Contains(body, "ssh-ed25519 ") || strings.Contains(body, "PRIVATE KEY") {
		t.Fatal("public key not shown or private key leaked")
	}
	settings := url.Values{"_csrf": {csrf}, "s." + string(models.SettingOrderConnection): {string(git.ID)}}
	if rec := c.post("/admin/settings", settings, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body.String())
	}
	body = c.get("/admin/connections").Body.String()
	if !strings.Contains(body, "Order-Export") {
		t.Fatal("usage not listed")
	}
	body = c.post("/admin/connections/"+string(git.ID)+"/delete", url.Values{"_csrf": {csrf}}, nil).Body.String()
	if !strings.Contains(body, "wird noch verwendet von: Order-Export") {
		t.Fatal("delete of a used connection not refused")
	}
	if cfg, err := app.Order.RepoConfig(ctx); err != nil || cfg.Remote != "git@example.com:u/order.git" {
		t.Fatalf("order repo: %+v %v", cfg.Remote, err)
	}

	if rec := c.post("/admin/connections/"+string(id)+"/delete", url.Values{"_csrf": {csrf}}, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("delete: %d", rec.Code)
	}
	if body := c.get("/admin/log").Body.String(); strings.Contains(body, "richtig") || strings.Contains(body, "falsch-123") {
		t.Fatal("secret in the change log")
	}
}

// Failing status states appear as problems with their cause; an overdue schedule is marked in the settings.
func TestOverviewStatus(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	ctx := context.Background()
	now := time.Now()
	errText := "Kein Erfolg seit 20.11.2026 04:30 (2 Läufe verpasst, Zeitplan 30 4 * * *)"
	for _, st := range []models.StatusState{
		{Key: notify.OverdueKey("order.push"), Kind: models.StatusKindOverdue, Label: "Order committen", JobType: "order.push", Failing: true, Error: &errText, Since: now, LastAt: now},
		{Key: "custom:x", Kind: models.StatusKindCustom, Label: "API-Sync Favorites", Failing: true, Error: new("Kontingent erschöpft"), Since: now, LastAt: now},
		{Key: "job:library.scan:x", Kind: models.StatusKindJob, Label: "Scan X", JobType: "library.scan", Failing: true, Error: new("owned by the library module"), Since: now, LastAt: now},
	} {
		if err := app.DB.SaveStatusState(ctx, st); err != nil {
			t.Fatal(err)
		}
	}
	body := c.get("/admin").Body.String()
	for _, want := range []string{"Überfällig", "Order committen", errText, "API-Sync Favorites", "Kontingent erschöpft", "Keine SCN-Verbindung gewählt"} {
		if !strings.Contains(body, want) {
			t.Errorf("overview lacks %q", want)
		}
	}
	if strings.Contains(body, "owned by the library module") {
		t.Error("module-owned job status listed twice")
	}
	if body := c.get("/admin/settings").Body.String(); !strings.Contains(body, `<span class="chip bad" title="`+errText+`">überfällig</span>`) {
		t.Error("settings lack the overdue chip")
	}
}

// Connection routes need an admin session and a CSRF token.
func TestConnectionRoutesProtected(t *testing.T) {
	c, pw, _ := setupApp(t)
	anon := &client{t: t, r: c.r, cookies: map[string]*http.Cookie{}}
	if rec := anon.get("/admin/connections"); rec.Code == http.StatusOK {
		t.Fatalf("anonymous list: %d", rec.Code)
	}
	if rec := anon.post("/admin/connections", url.Values{"type": {"scn"}, "name": {"X"}, "f.key": {"k"}}, nil); rec.Code == http.StatusSeeOther || rec.Code == http.StatusOK {
		t.Fatalf("anonymous create: %d", rec.Code)
	}
	login(t, c, pw)
	if rec := c.post("/admin/connections", url.Values{"type": {"scn"}, "name": {"X"}, "f.key": {"k"}}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("create without csrf: %d", rec.Code)
	}
}
