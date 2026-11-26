package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yotto/api/middleware"
	"yotto/application"
	"yotto/models"
	"yotto/services/auth"
	"yotto/services/events"
	"yotto/services/media"
	"yotto/services/playlists"
)

// accessFixture is a library with a playlist the restricted viewer may see (Kids) and one it must not (Favorites).
type accessFixture struct {
	app      *application.Application
	admin    *client
	viewer   *client
	kids     models.PlaylistID
	fav      models.PlaylistID
	kidsVid  models.Video
	favVid   models.Video
	viewerID models.AccountID
}

// secrets that only the Favorites playlist contains; none may show up in a response to the viewer
var favSecrets = []string{"Favorites", "Geheimer Favorit", "FAVDATA", "FAVTHUMB", "FAVSPRITE", "favsecret1"}

func scannedPlaylist(t *testing.T, app *application.Application, name string, files map[string]string) models.PlaylistID {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	for rel, data := range files {
		writeFile(t, filepath.Join(dir, rel), data)
	}
	lib := models.NewPlaylistLibrary("")
	lib.Path = dir
	pl, err := app.Playlists.Create(context.Background(), playlists.Input{Name: name, Enabled: true, Library: lib}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Library.Scan(context.Background(), pl.ID, nil); err != nil {
		t.Fatal(err)
	}
	return pl.ID
}

func newAccessFixture(t *testing.T) accessFixture {
	t.Helper()
	ctx := context.Background()
	c, pw, app := setupApp(t)
	login(t, c, pw)

	f := accessFixture{app: app, admin: c}
	f.kids = scannedPlaylist(t, app, "Kids", map[string]string{
		"20200101 - Sendung mit der Maus.mp4":       "KIDSDATA",
		"20200101 - Sendung mit der Maus.jpg":       "KIDSTHUMB",
		"20200101 - Sendung mit der Maus.info.json": `{"id":"kids1","extractor_key":"Youtube","title":"Sendung mit der Maus","duration":60}`,
		"20200102 - Löwenzahn.mp4":                  "KIDSDATA2",
	})
	f.fav = scannedPlaylist(t, app, "Favorites", map[string]string{
		"20200101 - Geheimer Favorit.mp4":       "FAVDATA",
		"20200101 - Geheimer Favorit.jpg":       "FAVTHUMB",
		"20200101 - Geheimer Favorit.info.json": `{"id":"favsecret1","extractor_key":"Youtube","title":"Geheimer Favorit","duration":60}`,
	})
	f.kidsVid = videoByTitle(t, app, f.kids, "Sendung mit der Maus")
	f.favVid = videoByTitle(t, app, f.fav, "Geheimer Favorit")

	created := time.UnixMilli(1_790_000_000_000)
	for v, prefix := range map[*models.Video]string{&f.kidsVid: "KIDS", &f.favVid: "FAV"} {
		*v = withHash(t, app.DB, *v)
		putCacheFile(t, app.DB, app.Conf.CacheDir, models.CacheEntry{
			Hash: *v.FileHash, Kind: models.CacheKindThumb, Variant: "s-" + *v.ThumbSig, Path: new(media.CachePath(models.CacheKindThumb, *v.FileHash, "s-"+*v.ThumbSig, ".webp")),
			CreatedAt: created,
		}, prefix+"THUMB-s")
		meta := `{"frames":1,"cols":1,"rows":1,"w":320,"h":180,"step":1,"times":[0]}`
		putCacheFile(t, app.DB, app.Conf.CacheDir, models.CacheEntry{
			Hash: *v.FileHash, Kind: models.CacheKindPreview, Path: new(media.CachePath(models.CacheKindPreview, *v.FileHash, "", ".jpg")), Meta: &meta,
			CreatedAt: created,
		}, prefix+"SPRITE")
	}

	// a duplicate skipped in Favorites names the Kids video as its match; its text must not reach the Kids viewer
	if err := app.Events.Write(ctx, events.Entry{
		Type: models.EventDuplicateSkipped, Text: "Duplicate skipped: Geheimer Favorit (favsecret1) ~ Sendung mit der Maus",
		PlaylistID: new(string(f.fav)), VideoID: new(string(f.kidsVid.ID)),
	}); err != nil {
		t.Fatal(err)
	}

	acc, err := app.Auth.CreateAccount(ctx, auth.AccountInput{Name: "Kinder", Password: "kinder-passwort", Role: models.AccountRoleViewer,
		Playlists: []models.PlaylistID{f.kids}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.viewerID = acc.ID
	f.viewer = &client{t: t, r: c.r, cookies: map[string]*http.Cookie{}}
	login(t, f.viewer, "kinder-passwort")
	return f
}

// assertNoLeak fails on any Favorites secret in the response; echo is the search query the page repeats.
func assertNoLeak(t *testing.T, what string, rec *httptest.ResponseRecorder, echo ...string) {
	t.Helper()
	body := rec.Body.String() + rec.Header().Get("Location")
	for _, e := range echo {
		body = strings.ReplaceAll(body, e, "")
	}
	for _, s := range favSecrets {
		if strings.Contains(body, s) {
			t.Errorf("%s: response (%d) contains %q", what, rec.Code, s)
		}
	}
}

func TestRestrictedViewerAcceptance(t *testing.T) {
	f := newAccessFixture(t)
	v := f.viewer
	kv := string(f.kidsVid.ID)

	rec := v.get("/")
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/p/"+string(f.kids) {
		t.Fatalf("index: %d %q", rec.Code, rec.Header().Get("Location"))
	}

	rec = v.get("/p/" + string(f.kids))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "Sendung mit der Maus") || !strings.Contains(body, "Löwenzahn") {
		t.Fatalf("kids playlist: %d", rec.Code)
	}
	assertNoLeak(t, "kids playlist (dropdown, footer)", rec)
	if strings.Contains(body, `href="/admin"`) {
		t.Error("viewer sees the admin link")
	}

	// error details name server paths; only admins see them
	if err := f.app.DB.SetLibraryScanResult(context.Background(), f.kids, time.Now(), time.Second, new("open /srv/kids-secret: permission denied")); err != nil {
		t.Fatal(err)
	}
	if body := v.get("/p/" + string(f.kids)).Body.String(); strings.Contains(body, "kids-secret") || !strings.Contains(body, "Scan fehlgeschlagen") {
		t.Error("viewer sees the scan error details")
	}
	if !strings.Contains(f.admin.get("/p/"+string(f.kids)).Body.String(), "kids-secret") {
		t.Error("admin must see the scan error details")
	}

	rec = v.get("/watch/" + kv)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Weiter in Kids") || !strings.Contains(rec.Body.String(), "Löwenzahn") {
		t.Fatalf("kids watch page: %d", rec.Code)
	}
	assertNoLeak(t, "kids watch page (up next, history)", rec)
	if !strings.Contains(f.admin.get("/watch/"+kv+"?tab=history").Body.String(), "Geheimer Favorit") {
		t.Error("admin must still see the foreign event in the history")
	}
	assertNoLeak(t, "kids up-next fragment", v.get("/watch/"+kv+"?fragment=upnext&sort=title"))

	for _, q := range []string{"Geheimer", "favsecret1", "Favorit", "mp4"} {
		rec := v.get("/search?q=" + url.QueryEscape(q))
		if rec.Code != http.StatusOK {
			t.Errorf("search %q: %d", q, rec.Code)
		}
		assertNoLeak(t, "search "+q, rec, q)
		if strings.Contains(rec.Body.String(), `<div class="vc"`) && q != "mp4" {
			t.Errorf("search %q: has results", q)
		}
	}
	if !strings.Contains(v.get("/search?q=maus").Body.String(), "Sendung mit der Maus") {
		t.Error("search must find the kids video")
	}

	if rec := v.get("/go/" + kv + "/file"); rec.Code != http.StatusFound {
		t.Errorf("kids go: %d", rec.Code)
	}
	if rec := v.get("/media/file/" + kv); rec.Code != http.StatusOK || rec.Body.String() != "KIDSDATA" {
		t.Errorf("kids file: %d", rec.Code)
	}

	// direct URLs into Favorites
	fv := string(f.favVid.ID)
	for _, p := range []string{
		"/p/" + string(f.fav), "/watch/" + fv, "/watch/" + fv + "?fragment=upnext", "/go/" + fv + "/file", "/go/" + fv + "/youtube",
		"/media/file/" + fv, "/media/download/" + fv, "/media/thumb/" + fv, "/media/thumb/" + fv + "/s", "/media/preview/" + fv,
		"/media/transcode/" + fv, "/media/live/" + fv, "/media/hls/" + fv + "/index.m3u8", "/media/hls/" + fv + "/abcdefgh12345678-0.ts", "/api/playlists/" + string(f.fav) + "/descriptions",
	} {
		rec := v.get(p)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", p, rec.Code)
		}
		assertNoLeak(t, p, rec)
	}

	// a link signed for the viewer does not open Favorites either
	signed := f.app.MediaURLs.Sign("/media/file/"+fv, models.Account{ID: f.viewerID, Password: "kinder-passwort"})
	anon := &client{t: t, r: f.admin.r, cookies: map[string]*http.Cookie{}}
	if rec := anon.get(signed); rec.Code != http.StatusNotFound {
		t.Errorf("signed foreign file: %d", rec.Code)
	}

	// revoking a playlist hides it at once, signed links included
	kidsLink := v.get("/go/" + kv + "/download").Header().Get("Location")
	if rec := anon.get(kidsLink); rec.Code != http.StatusOK {
		t.Fatalf("signed kids download: %d", rec.Code)
	}
	if _, err := f.app.Auth.UpdateAccount(context.Background(), f.viewerID, auth.AccountInput{Name: "Kinder", Password: "kinder-passwort",
		Role: models.AccountRoleViewer, Playlists: []models.PlaylistID{f.fav}}, nil, ""); err != nil {
		t.Fatal(err)
	}
	if rec := anon.get(kidsLink); rec.Code != http.StatusNotFound {
		t.Errorf("signed link after revoking the playlist: %d", rec.Code)
	}
	if rec := v.get("/p/" + string(f.kids)); rec.Code != http.StatusNotFound {
		t.Errorf("revoked playlist page: %d", rec.Code)
	}

	// a new password revokes the viewer's links and sessions
	if _, err := f.app.Auth.UpdateAccount(context.Background(), f.viewerID, auth.AccountInput{Name: "Kinder", Password: "neues-passwort",
		Role: models.AccountRoleViewer, Playlists: []models.PlaylistID{f.kids}}, nil, ""); err != nil {
		t.Fatal(err)
	}
	if rec := anon.get(kidsLink); rec.Code != http.StatusForbidden {
		t.Errorf("signed link after password change: %d", rec.Code)
	}
	if rec := v.get("/p/" + string(f.kids)); rec.Code != http.StatusSeeOther {
		t.Errorf("session after password change: %d", rec.Code)
	}
}

// routeKind classifies every registered route; a new route fails TestEveryRouteRespectsRestrictions until it is
// added here with its access rule.
func routeKind(method, path string) string {
	switch {
	case path == "/static/*sub", path == "/favicon.ico", path == "/apple-touch-icon.png", path == "/api/health", path == "/login", path == "/logout":
		return "public"
	case path == "/api/events", strings.HasPrefix(path, "/admin"):
		return "admin"
	case path == "/" || path == "/search":
		return "listing"
	case strings.HasPrefix(path, "/p/:id"), strings.HasPrefix(path, "/api/playlists/:id/"):
		return "playlist"
	case strings.HasPrefix(path, "/watch/:id"), strings.HasPrefix(path, "/go/:id/"), strings.HasPrefix(path, "/media/"):
		return "video"
	}
	return ""
}

func fillRoute(path string, pl models.PlaylistID, vid models.VideoID) string {
	r := strings.NewReplacer(":mode", "file", ":variant", "s", ":decision", "DDCnone", ":file", "index.m3u8", "*sub", "app.css")
	path = r.Replace(path)
	switch routeKind("", path) {
	case "playlist":
		return strings.Replace(path, ":id", string(pl), 1)
	case "video":
		return strings.Replace(path, ":id", string(vid), 1)
	}
	return strings.Replace(path, ":id", string(vid), 1)
}

// TestEveryRouteRespectsRestrictions walks all routes of the router as a viewer restricted to Kids and asks for
// Favorites data: admin routes refuse, everything else answers 404 or leaves Favorites out, and the same request
// as admin proves the route really reaches the data. The guest of "Bibliothek ohne Login" gets the same sweep.
func TestEveryRouteRespectsRestrictions(t *testing.T) {
	f := newAccessFixture(t)
	routes := f.admin.r.Engine().ListRoutes()
	if len(routes) < 50 {
		t.Fatalf("only %d routes listed", len(routes))
	}
	counts := sweepRoutes(t, f, f.viewer, "viewer")
	t.Logf("routes: %d %v", len(routes), counts)

	if _, err := f.app.Auth.SetAnonymous(context.Background(), auth.AnonymousConfig{Enabled: true, Playlists: []models.PlaylistID{f.kids}}, nil); err != nil {
		t.Fatal(err)
	}
	guest := &client{t: t, r: f.admin.r, cookies: map[string]*http.Cookie{}}
	guest.get("/login")
	sweepRoutes(t, f, guest, "guest")
	if _, err := f.app.Auth.SetAnonymous(context.Background(), auth.AnonymousConfig{Enabled: false}, nil); err != nil {
		t.Fatal(err)
	}

	// logged out, nothing but the public routes answers without a login
	anon := &client{t: t, r: f.admin.r, cookies: map[string]*http.Cookie{}}
	for _, rt := range routes {
		kind := routeKind(rt.Method, rt.Path)
		if kind == "public" || kind == "" {
			continue
		}
		p := fillRoute(rt.Path, f.kids, f.kidsVid.ID)
		rec := anon.do(httptest.NewRequest(rt.Method, p, nil))
		if rec.Code != http.StatusSeeOther && rec.Code != http.StatusUnauthorized && rec.Code != http.StatusForbidden {
			t.Errorf("anonymous %s %s: %d", rt.Method, rt.Path, rec.Code)
		}
	}
}

// sweepRoutes requests every route with Favorites IDs as c (restricted to Kids) and checks status and content.
func sweepRoutes(t *testing.T, f accessFixture, c *client, who string) map[string]int {
	t.Helper()
	csrf := c.cookies[middleware.CSRFCookieName]
	if csrf == nil {
		t.Fatalf("%s has no CSRF cookie", who)
	}
	guest := who == "guest"
	counts := map[string]int{}
	for _, rt := range f.admin.r.Engine().ListRoutes() {
		kind := routeKind(rt.Method, rt.Path)
		if kind == "" {
			t.Errorf("route %s %s has no access rule in routeKind", rt.Method, rt.Path)
			continue
		}
		counts[kind]++
		if kind == "public" && (rt.Path == "/logout" || rt.Path == "/login") {
			continue
		}
		paths := []string{fillRoute(rt.Path, f.fav, f.favVid.ID)}
		if rt.Path == "/search" {
			paths[0] += "?q=Geheimer"
		}
		if strings.HasSuffix(rt.Path, "/:file") {
			paths = append(paths, strings.TrimSuffix(paths[0], "index.m3u8")+"abcdefgh12345678-0.ts")
		}
		for _, p := range paths {
			name := who + " " + rt.Method + " " + p
			req := httptest.NewRequest(rt.Method, p, nil)
			if rt.Method == http.MethodPost {
				req = httptest.NewRequest(rt.Method, p, strings.NewReader(url.Values{"_csrf": {csrf.Value}}.Encode()))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
			rec := c.do(req)
			assertNoLeak(t, name, rec)

			switch kind {
			case "admin":
				want := http.StatusForbidden
				if guest {
					want = http.StatusSeeOther
					if strings.HasPrefix(rt.Path, "/api/") {
						want = http.StatusUnauthorized
					}
				}
				if rec.Code != want {
					t.Errorf("%s: got %d, want %d", name, rec.Code, want)
				}
			case "playlist", "video":
				if rec.Code != http.StatusNotFound {
					t.Errorf("%s: got %d, want 404", name, rec.Code)
				}
				if guest || rt.Path == "/media/live/:id" || rt.Path == "/media/transcode/:id" || strings.HasSuffix(p, ".ts") {
					continue
				}
				ctl := f.admin.do(httptest.NewRequest(rt.Method, p, nil))
				if ctl.Code >= 400 {
					t.Errorf("%s: admin control got %d; the sweep does not reach real data", name, ctl.Code)
				}
			case "listing":
				if rec.Code >= 400 {
					t.Errorf("%s: got %d", name, rec.Code)
				}
			}
		}
	}
	return counts
}

func TestAnonymousLibrary(t *testing.T) {
	f := newAccessFixture(t)
	anon := &client{t: t, r: f.admin.r, cookies: map[string]*http.Cookie{}}
	if rec := anon.get("/p/" + string(f.kids)); rec.Code != http.StatusSeeOther {
		t.Fatalf("library without login while off: %d", rec.Code)
	}

	if _, err := f.app.Auth.SetAnonymous(context.Background(), auth.AnonymousConfig{Enabled: true, Playlists: []models.PlaylistID{f.kids}}, nil); err != nil {
		t.Fatal(err)
	}
	rec := anon.get("/p/" + string(f.kids))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `href="/login"`) {
		t.Fatalf("anonymous kids: %d", rec.Code)
	}
	assertNoLeak(t, "anonymous kids", rec)
	for _, p := range []string{"/p/" + string(f.fav), "/watch/" + string(f.favVid.ID), "/media/file/" + string(f.favVid.ID)} {
		if rec := anon.get(p); rec.Code != http.StatusNotFound {
			t.Errorf("anonymous %s: %d", p, rec.Code)
		}
	}
	if rec := anon.get("/admin"); rec.Code != http.StatusSeeOther {
		t.Errorf("anonymous admin: %d", rec.Code)
	}
	if rec := anon.get("/login"); rec.Code != http.StatusOK {
		t.Errorf("anonymous must reach the login page: %d", rec.Code)
	}

	link := anon.get("/go/" + string(f.kidsVid.ID) + "/file").Header().Get("Location")
	vlc := &client{t: t, r: f.admin.r, cookies: map[string]*http.Cookie{}}
	if rec := vlc.get(link); rec.Code != http.StatusOK {
		t.Fatalf("anonymous signed link: %d", rec.Code)
	}
	if _, err := f.app.Auth.SetAnonymous(context.Background(), auth.AnonymousConfig{Enabled: false}, nil); err != nil {
		t.Fatal(err)
	}
	if rec := vlc.get(link); rec.Code != http.StatusForbidden {
		t.Errorf("anonymous signed link after switching off: %d", rec.Code)
	}
}

func TestAccessPage(t *testing.T) {
	f := newAccessFixture(t)
	c := f.admin
	csrf := c.cookies[middleware.CSRFCookieName].Value

	body := c.get("/admin/access").Body.String()
	for _, want := range []string{"Kinder", "kinder-passwort", `<span class="chip">Kids</span>`, "Bibliothek ohne Login", `href="/admin/access/new#detail"`} {
		if !strings.Contains(body, want) {
			t.Errorf("access page lacks %q", want)
		}
	}

	rec := c.post("/admin/access", url.Values{"_csrf": {csrf}, "name": {"Wohnzimmer"}, "password": {"kinder-passwort"}, "role": {"viewer"}, "scope": {"all"}}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Passwörter müssen eindeutig sein") {
		t.Fatalf("duplicate password: %d", rec.Code)
	}
	rec = c.post("/admin/access", url.Values{"_csrf": {csrf}, "name": {"Wohnzimmer"}, "password": {"wohnzimmer-pw"}, "role": {"viewer"}, "scope": {"some"},
		"playlist": {string(f.kids), string(f.fav)}}, nil)
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "msg=created") {
		t.Fatalf("create: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	loc := rec.Header().Get("Location")
	id := strings.TrimPrefix(strings.Split(loc, "?")[0], "/admin/access/")
	if body := c.get(strings.Split(loc, "#")[0]).Body.String(); !strings.Contains(body, "Zugang angelegt.") {
		t.Error("flash after create missing")
	}

	rec = c.post("/admin/access/"+id+"/password", url.Values{"_csrf": {csrf}}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("regenerate: %d", rec.Code)
	}
	acc, err := f.app.DB.GetAccount(context.Background(), models.AccountID(id))
	if err != nil || acc == nil || acc.Password == "wohnzimmer-pw" {
		t.Fatalf("regenerated password: %+v %v", acc, err)
	}

	admin, _ := f.app.DB.GetFirstAdmin(context.Background())
	rec = c.post("/admin/access/"+string(admin.ID), url.Values{"_csrf": {csrf}, "name": {admin.Name}, "password": {"new-admin-pw"}, "role": {"admin"}}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("own password change: %d", rec.Code)
	}
	if rec := c.get("/admin/access"); rec.Code != http.StatusOK {
		t.Fatalf("own session must survive the own password change: %d", rec.Code)
	}
	rec = c.post("/admin/access/"+string(admin.ID)+"/delete", url.Values{"_csrf": {csrf}}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "eigenen Zugang") {
		t.Fatalf("self delete: %d", rec.Code)
	}

	rec = c.post("/admin/access/"+id+"/delete", url.Values{"_csrf": {csrf}}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("delete: %d", rec.Code)
	}
	rec = c.post("/admin/access/anonymous", url.Values{"_csrf": {csrf}, "enabled": {"1"}, "scope": {"some"}, "playlist": {string(f.kids)}}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("anonymous: %d", rec.Code)
	}
	if a, _ := f.app.Auth.Anonymous(context.Background()); a == nil || !a.CanSee(f.kids) || a.CanSee(f.fav) {
		t.Fatalf("anonymous config: %+v", a)
	}
}
