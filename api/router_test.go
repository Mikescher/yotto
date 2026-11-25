package api

import (
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"yotto"
	"yotto/api/middleware"
	"yotto/application"
	"yotto/services/auth"
	"yotto/views"
	"yotto/webassets"
)

type client struct {
	t       *testing.T
	r       *Router
	cookies map[string]*http.Cookie
}

func (c *client) do(req *http.Request) *httptest.ResponseRecorder {
	for _, ck := range c.cookies {
		req.AddCookie(ck)
	}
	rec := c.r.Engine().ServeHTTP(req)
	for _, ck := range rec.Result().Cookies() {
		if ck.MaxAge < 0 {
			delete(c.cookies, ck.Name)
		} else {
			c.cookies[ck.Name] = ck
		}
	}
	return rec
}

func (c *client) get(path string) *httptest.ResponseRecorder {
	return c.do(httptest.NewRequest(http.MethodGet, path, nil))
}

func (c *client) post(path string, form url.Values, header map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	return c.do(req)
}

func setup(t *testing.T) (*client, string) {
	t.Helper()
	c, pw, _ := setupApp(t)
	return c, pw
}

func setupApp(t *testing.T) (*client, string, *application.Application) {
	t.Helper()
	conf := yotto.Config{
		Namespace: "test",
		Host:      "127.0.0.1",
		Port:      0,
		DataDir:   t.TempDir(),
		CacheDir:  t.TempDir(),
	}
	app, err := application.New(context.Background(), conf)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Stop() })

	_, pw, err := app.Auth.EnsureInitialAdmin(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	return &client{t: t, r: NewRouter(app), cookies: map[string]*http.Cookie{}}, pw, app
}

var rexCSRF = regexp.MustCompile(`name="_csrf" value="([^"]+)"`)

func TestLoginFlow(t *testing.T) {
	c, pw := setup(t)

	if rec := c.get("/api/health"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"db":"ok"`) {
		t.Fatalf("health: %d %s", rec.Code, rec.Body.String())
	}

	if rec := c.get("/admin"); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login?next=%2Fadmin" {
		t.Fatalf("anonymous /admin: %d %q", rec.Code, rec.Header().Get("Location"))
	}

	rec := c.get("/login")
	if rec.Code != http.StatusOK {
		t.Fatalf("login page: %d", rec.Code)
	}
	m := rexCSRF.FindStringSubmatch(rec.Body.String())
	if m == nil || c.cookies[middleware.CSRFCookieName] == nil || c.cookies[middleware.CSRFCookieName].Value != m[1] {
		t.Fatal("login page must render the csrf cookie value")
	}
	csrf := m[1]

	if rec := c.post("/login", url.Values{"password": {pw}}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("login without csrf: %d", rec.Code)
	}
	if rec := c.post("/login", url.Values{"password": {pw}, "_csrf": {csrf}}, map[string]string{"Origin": "https://evil.example"}); rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin login: %d", rec.Code)
	}
	if rec := c.post("/login", url.Values{"password": {"wrong"}, "_csrf": {csrf}}, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d", rec.Code)
	}

	rec = c.post("/login", url.Values{"password": {pw}, "_csrf": {csrf}, "next": {"/admin"}}, nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin" || c.cookies[auth.SessionCookieName] == nil {
		t.Fatalf("login: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if ck := c.cookies[auth.SessionCookieName]; !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode {
		t.Fatalf("session cookie flags: %+v", ck)
	}

	rec = c.get("/admin")
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "DB-Schema") {
		t.Fatalf("admin overview: %d", rec.Code)
	}
	if strings.Contains(body, "@@YOTTO_") {
		t.Fatal("timing placeholders were not replaced")
	}

	if rec := c.post("/logout", url.Values{"_csrf": {csrf}}, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("logout: %d", rec.Code)
	}
	if rec := c.get("/admin"); rec.Code != http.StatusSeeOther {
		t.Fatalf("after logout: %d", rec.Code)
	}
}

func TestOpenRedirectIsBlocked(t *testing.T) {
	c, pw := setup(t)

	for _, next := range []string{"//evil.example/x", "/\\evil.example", "/\t/evil.example", "/\n/evil.example", "https://evil.example", "evil.example"} {
		delete(c.cookies, auth.SessionCookieName)
		csrf := rexCSRF.FindStringSubmatch(c.get("/login").Body.String())[1]
		rec := c.post("/login", url.Values{"password": {pw}, "_csrf": {csrf}, "next": {next}}, nil)
		if rec.Header().Get("Location") != "/" {
			t.Errorf("next=%q: redirect target %q", next, rec.Header().Get("Location"))
		}
	}
}

func TestCrossSiteRequestsAreRejected(t *testing.T) {
	c, pw := setup(t)
	csrf := rexCSRF.FindStringSubmatch(c.get("/login").Body.String())[1]

	if rec := c.post("/login", url.Values{"password": {pw}, "_csrf": {csrf}}, map[string]string{"Sec-Fetch-Site": "cross-site"}); rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site: %d", rec.Code)
	}
	if rec := c.post("/login", url.Values{"password": {pw}, "_csrf": {csrf}}, map[string]string{"Sec-Fetch-Site": "same-site"}); rec.Code != http.StatusForbidden {
		t.Fatalf("same-site: %d", rec.Code)
	}
	// behind a reverse proxy Origin and Host can differ; Sec-Fetch-Site decides
	hdr := map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "https://yotto.example"}
	if rec := c.post("/login", url.Values{"password": {pw}, "_csrf": {csrf}}, hdr); rec.Code != http.StatusSeeOther {
		t.Fatalf("same-origin behind proxy: %d", rec.Code)
	}
}

func TestSessionCookieSlides(t *testing.T) {
	c, pw := setup(t)
	login(t, c, pw)

	if rec := c.get("/"); rec.Code != http.StatusOK || hasCookie(rec, auth.SessionCookieName) {
		t.Fatalf("fresh session must not resend the cookie: %d", rec.Code)
	}

	if _, err := c.r.app.DB.SQ().Exec(context.Background(), "UPDATE sessions SET last_seen_at = 0", nil); err != nil {
		t.Fatal(err)
	}
	rec := c.get("/")
	if rec.Code != http.StatusOK || !hasCookie(rec, auth.SessionCookieName) {
		t.Fatalf("refreshed session must resend the cookie: %d", rec.Code)
	}
	ck := c.cookies[auth.SessionCookieName]
	if ck.MaxAge != int(auth.SessionLifetime.Seconds()) || !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode {
		t.Fatalf("refreshed cookie: %+v", ck)
	}
}

func hasCookie(rec *httptest.ResponseRecorder, name string) bool {
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == name {
			return true
		}
	}
	return false
}

func TestGzipAndStatic(t *testing.T) {
	c, _ := setup(t)

	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := c.do(req)
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip, got %q", rec.Header().Get("Content-Encoding"))
	}
	zr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(zr)
	if err != nil || !strings.Contains(string(plain), "<form") {
		t.Fatalf("gzip body: %v", err)
	}

	cssURL := webassets.URL("app.css")
	if cssURL == "/static/app.css" {
		t.Skip("assets not generated")
	}
	rec = c.get(cssURL)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("static: %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
}

func TestNotFound(t *testing.T) {
	c, pw := setup(t)
	if rec := c.get("/api/nope"); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "ROUTE_NOT_FOUND") {
		t.Fatalf("api 404: %d", rec.Code)
	}
	if rec := c.get("/nope"); rec.Code != http.StatusNotFound {
		t.Fatalf("html 404: %d", rec.Code)
	}

	login(t, c, pw)
	rec := c.get("/nope")
	body := rec.Body.String()
	if rec.Code != http.StatusNotFound || !strings.Contains(body, `action="/logout"`) || strings.Contains(body, `name="csrf-token" content=""`) {
		t.Fatal("404 page must render the logged-in layout with a csrf token")
	}
	if strings.Contains(body, `DB-Abfragen: 0"`) {
		t.Error("404 page footer lacks DB timing")
	}
}

func login(t *testing.T, c *client, pw string) {
	t.Helper()
	csrf := rexCSRF.FindStringSubmatch(c.get("/login").Body.String())[1]
	if rec := c.post("/login", url.Values{"password": {pw}, "_csrf": {csrf}}, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("login: %d", rec.Code)
	}
}

func TestLayoutAndAdminPages(t *testing.T) {
	c, pw := setup(t)
	login(t, c, pw)

	lib := c.get("/").Body.String()
	for _, want := range []string{`class="top"`, `class="logo"`, `YoT<span class="tt">to</span>`, `class="foot-bar"`, `data-theme-value="dark"`, `localStorage.getItem("yotto.theme")`, `action="/logout"`} {
		if !strings.Contains(lib, want) {
			t.Errorf("library page lacks %q", want)
		}
	}
	if strings.Contains(lib, `class="rail"`) {
		t.Error("library page must not render the admin rail")
	}

	for _, it := range views.AdminNav {
		rec := c.get(it.Href)
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d", it.Href, rec.Code)
		}
		if strings.Contains(body, "@@YOTTO_") {
			t.Fatalf("%s: timing placeholders were not replaced", it.Href)
		}
		if !strings.Contains(body, `href="`+it.Href+`" aria-current="page"`) {
			t.Errorf("%s: nav entry not marked current", it.Href)
		}
		for _, other := range views.AdminNav {
			if !strings.Contains(body, `href="`+other.Href+`"`) {
				t.Errorf("%s: nav lacks %s", it.Href, other.Href)
			}
		}
	}
}
