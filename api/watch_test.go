package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"yotto/application"
	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

func TestWatchPage(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	pid, _ := libraryFixture(t, app)
	v := videoByTitle(t, app, pid, "Über Alles")
	other := videoByFile(t, app, pid, "plain.mp4")

	body := c.get("/watch/" + string(v.ID) + "?t=1m5s").Body.String()
	for _, want := range []string{
		`data-ctrl="player"`, `<video controls playsinline preload="none" src="/media/file/` + string(v.ID) + `#t=65"`,
		`poster="/media/thumb/` + string(v.ID) + `?v=`, `<h1 class="wtitle">Über Alles</h1>`,
		`href="/go/` + string(v.ID) + `/download"`, `href="https://www.youtube.com/watch?v=abc123"`,
		`data-tab="desc"`, `data-tab="timeline"`, `Für dieses Video gibt es noch keine Preview.`, `title="kommt mit M5">Verlauf`,
		`Weiter in Favorites`, `href="/watch/` + string(other.ID) + `"`, `First line`,
		`video/x-matroska`, `Matroska`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("watch page lacks %q", want)
		}
	}

	body = c.get("/watch/" + string(v.ID) + "?sort=title&tab=info").Body.String()
	for _, want := range []string{`href="/watch/` + string(other.ID) + `?sort=title"`, `id="tab-info" role="tabpanel">`, `id="tab-desc" role="tabpanel" hidden`, `5 Bytes`} {
		if !strings.Contains(body, want) {
			t.Errorf("sorted watch page lacks %q", want)
		}
	}

	frag := c.get("/watch/" + string(v.ID) + "?fragment=upnext&sort=filename").Body.String()
	if !strings.HasPrefix(strings.TrimSpace(frag), `<aside class="upnext" id="upnext" data-sort="filename"`) || strings.Contains(frag, "<html") {
		t.Errorf("up-next fragment: %.200s", frag)
	}

	if rec := c.get("/watch/VIDdoesnotexist"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown video: %d", rec.Code)
	}
}

func TestMediaFile(t *testing.T) {
	c, pw, app := setupApp(t)
	pid, _ := libraryFixture(t, app)
	v := videoByTitle(t, app, pid, "Über Alles")

	if rec := c.get("/media/file/" + string(v.ID)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("file without login: %d", rec.Code)
	}
	login(t, c, pw)

	rec := c.get("/media/file/" + string(v.ID))
	if rec.Code != http.StatusOK || rec.Body.String() != "video" || rec.Header().Get("Content-Type") != "video/x-matroska" || rec.Header().Get("Accept-Ranges") != "bytes" || rec.Header().Get("Content-Disposition") != "" {
		t.Fatalf("file: %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}

	req := httptest.NewRequest(http.MethodGet, "/media/file/"+string(v.ID), nil)
	req.Header.Set("Range", "bytes=1-2")
	if rec := c.do(req); rec.Code != http.StatusPartialContent || rec.Body.String() != "id" || rec.Header().Get("Content-Range") != "bytes 1-2/5" {
		t.Errorf("range: %d %q %q", rec.Code, rec.Body.String(), rec.Header().Get("Content-Range"))
	}

	rec = c.get("/media/download/" + string(v.ID))
	if cd := rec.Header().Get("Content-Disposition"); rec.Code != http.StatusOK || cd != `attachment; filename*=utf-8''20200101%20-%20%C3%9Cber%20Alles.mkv` {
		t.Errorf("download: %d %q", rec.Code, cd)
	}

	// > 4 GiB: offsets must not overflow (the old viewer parsed them as int32)
	lib, err := app.DB.GetPlaylistLibrary(context.Background(), pid)
	if err != nil {
		t.Fatal(err)
	}
	const size = 5 << 30
	const off = 4<<30 + 512<<20
	f, err := os.Create(filepath.Join(lib.Path, "big.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("MARK"), off); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if _, err := app.Library.Scan(context.Background(), pid, nil); err != nil {
		t.Fatal(err)
	}
	big := videoByFile(t, app, pid, "big.mkv")
	req = httptest.NewRequest(http.MethodGet, "/media/file/"+string(big.ID), nil)
	req.Header.Set("Range", "bytes=4831838208-4831838211")
	rec = c.do(req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "MARK" || rec.Header().Get("Content-Range") != "bytes 4831838208-4831838211/5368709120" {
		t.Errorf("range > 4 GiB: %d %q %q", rec.Code, rec.Body.String(), rec.Header().Get("Content-Range"))
	}

	if _, err := app.DB.SQ().Exec(context.Background(), "UPDATE playlists SET enabled = 0 WHERE id = :id", sq.PP{"id": pid}); err != nil {
		t.Fatal(err)
	}
	if rec := c.get("/media/file/" + string(v.ID)); rec.Code != http.StatusNotFound {
		t.Errorf("disabled playlist file: %d", rec.Code)
	}
}

func TestSignedMediaURLs(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	pid, _ := libraryFixture(t, app)
	v := videoByTitle(t, app, pid, "Über Alles")
	plain := videoByFile(t, app, pid, "plain.mp4")

	location := func(path string, header map[string]string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		for k, val := range header {
			req.Header.Set(k, val)
		}
		rec := c.do(req)
		if rec.Code != http.StatusFound {
			t.Fatalf("%s: %d", path, rec.Code)
		}
		return rec.Header().Get("Location")
	}

	fileURL := location("/go/"+string(v.ID)+"/file", nil)
	dlURL := location("/go/"+string(v.ID)+"/download", nil)
	if !strings.HasPrefix(fileURL, "/media/file/"+string(v.ID)+"?") || !strings.HasPrefix(dlURL, "/media/download/"+string(v.ID)+"?") {
		t.Fatalf("signed urls: %q %q", fileURL, dlURL)
	}

	// a client without cookies (VLC) only has the signature
	anon := &client{t: t, r: c.r, cookies: map[string]*http.Cookie{}}
	if rec := anon.get(fileURL); rec.Code != http.StatusOK || rec.Body.String() != "video" {
		t.Errorf("signed file: %d %q", rec.Code, rec.Body.String())
	}
	if rec := anon.get(dlURL); rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Errorf("signed download: %d %v", rec.Code, rec.Header())
	}

	u, _ := url.Parse(fileURL)
	tamper := func(k, val string) string {
		q := u.Query()
		q.Set(k, val)
		return u.Path + "?" + q.Encode()
	}
	for name, p := range map[string]string{
		"other video":   "/media/file/" + string(plain.ID) + "?" + u.RawQuery,
		"other route":   "/media/download/" + string(v.ID) + "?" + u.RawQuery,
		"thumb":         "/media/thumb/" + string(v.ID) + "?" + u.RawQuery,
		"later expiry":  tamper("e", "99999999999"),
		"other account": tamper("a", "ACCsomeoneelse"),
		"broken sig":    tamper("s", "AAAA"+u.Query().Get("s")[4:]),
	} {
		if rec := anon.get(p); rec.Code != http.StatusForbidden {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
	if rec := anon.get(u.Path); rec.Code != http.StatusUnauthorized {
		t.Errorf("unsigned: %d", rec.Code)
	}

	vlc := location("/go/"+string(v.ID)+"/vlc", map[string]string{"X-Forwarded-Proto": "https", "X-Forwarded-Host": "yotto.example.org"})
	if !strings.HasPrefix(vlc, "vlc://https://yotto.example.org/media/file/"+string(v.ID)+"?a=") {
		t.Errorf("vlc: %q", vlc)
	}
	if yt := location("/go/"+string(v.ID)+"/youtube", nil); yt != "https://www.youtube.com/watch?v=abc123" {
		t.Errorf("youtube: %q", yt)
	}
	if yt := location("/go/"+string(plain.ID)+"/youtube", nil); yt != "/watch/"+string(plain.ID) {
		t.Errorf("youtube without source: %q", yt)
	}
	if rec := c.get("/go/" + string(v.ID) + "/bogus"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown mode: %d", rec.Code)
	}

	// a signature only works as long as its account may still see the playlist
	if _, err := app.DB.SQ().Exec(context.Background(), "UPDATE playlists SET enabled = 0 WHERE id = :id", sq.PP{"id": pid}); err != nil {
		t.Fatal(err)
	}
	if rec := anon.get(fileURL); rec.Code != http.StatusNotFound {
		t.Errorf("signed file of disabled playlist: %d", rec.Code)
	}
}

func videoByFile(t *testing.T, app *application.Application, pid models.PlaylistID, rel string) models.Video {
	t.Helper()
	vids, err := app.DB.ListVideos(context.Background(), pid)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vids {
		if v.RelPath == rel {
			return v
		}
	}
	t.Fatalf("video %q not found", rel)
	return models.Video{}
}
