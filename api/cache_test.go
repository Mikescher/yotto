package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/media"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

func TestAdminCache(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	ctx := context.Background()
	pid, _ := libraryFixture(t, app)
	v := videoByTitle(t, app, pid, "Über Alles")
	if err := app.DB.UpsertCacheEntry(ctx, models.CacheEntry{
		VideoID: v.ID, Kind: models.CacheKindPreview, Path: new(media.CachePath(models.CacheKindPreview, v.ID, "", ".jpg")), Size: 4096,
		Meta:       new(`{"frames":2,"cols":2,"rows":1,"w":320,"h":180,"step":5,"times":[0,5]}`),
		SourceSize: v.Size, SourceMTime: v.MTime, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	page := c.get("/admin/cache")
	body := page.Body.String()
	if page.Code != http.StatusOK {
		t.Fatalf("cache page: %d", page.Code)
	}
	for _, want := range []string{`data-ctrl="live-region"`, "Favorites", "Index abgleichen", "Alle fehlenden erzeugen", "1 / 2", "4.0 KB"} {
		if !strings.Contains(body, want) {
			t.Errorf("cache page lacks %q", want)
		}
	}
	if frag := c.get("/admin/cache?fragment=main"); frag.Code != http.StatusOK || strings.Contains(frag.Body.String(), "<html") {
		t.Errorf("fragment: %d", frag.Code)
	}
	csrf := rexCSRF.FindStringSubmatch(body)[1]

	for path, typ := range map[string]string{
		"/admin/cache/reconcile": media.TypeCacheReconcile,
		"/admin/cache/orphans":   media.TypeCacheOrphans,
		"/admin/cache/generate":  media.TypePlaylist,
	} {
		rec := c.post(path, url.Values{"_csrf": {csrf}, "playlist": {string(pid)}}, nil)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/cache" {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Header().Get("Location"))
		}
		js, err := app.DB.ListJobs(ctx, db.JobFilter{Types: []string{typ}, Limit: 5})
		if err != nil || len(js) != 1 {
			t.Errorf("%s queued %d %s jobs (%v)", path, len(js), typ, err)
		}
	}

	watch := c.get("/watch/" + string(v.ID) + "?tab=info").Body.String()
	for _, want := range []string{"<dt>Thumbnail</dt>", "noch nicht erzeugt", "<dt>Preview</dt>", "2 Frames · 4.0 KB", `name="tab" value="info"`} {
		if !strings.Contains(watch, want) {
			t.Errorf("watch info tab lacks %q", want)
		}
	}
}

// TestAdminCacheLargeIndex: the page aggregates the index in SQL, so its time must not grow noticeably with the
// number of cached files (acceptance criterion: < 200 ms).
func TestAdminCacheLargeIndex(t *testing.T) {
	if testing.Short() {
		t.Skip("seeds a large index")
	}
	c, pw, app := setupApp(t)
	login(t, c, pw)
	ctx := context.Background()
	pid, _ := libraryFixture(t, app)

	const videos = 20000
	now := time.Now().UnixMilli()
	pp := sq.PP{"pid": pid, "n": videos, "now": now, "thumbmeta": `{"source":""}`, "tcmeta": `{"format":"webm"}`}
	stmts := []string{
		`WITH RECURSIVE s(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM s WHERE i < :n)
		 INSERT INTO videos (id, playlist_id, rel_path, size, mtime, scan_sig, title, first_seen_at, updated_at, missing_since)
		 SELECT printf('VIDsyn%06d', i), :pid, printf('syn/%06d.mkv', i), 1000 + i, :now, 'x', printf('Video %d', i), :now, :now,
		        CASE WHEN i % 50 = 0 THEN :now END
		 FROM s`,
		`INSERT INTO cache_entries (video_id, kind, variant, path, size, meta, source_size, source_mtime, error, created_at)
		 SELECT id, 'thumb', v.variant, 'thumb/sy/' || id || '-' || v.variant || '.webp', 20000, :thumbmeta, size, mtime, NULL, :now
		 FROM videos, (SELECT 's' AS variant UNION ALL SELECT 'm') v WHERE id LIKE 'VIDsyn%'`,
		`INSERT INTO cache_entries (video_id, kind, variant, path, size, meta, source_size, source_mtime, error, created_at)
		 SELECT id, 'preview', '', CASE WHEN rowid % 40 = 0 THEN NULL ELSE 'preview/sy/' || id || '.jpg' END, 300000, NULL, size, mtime,
		        CASE WHEN rowid % 40 = 0 THEN 'broken' END, :now
		 FROM videos WHERE id LIKE 'VIDsyn%'`,
		`INSERT INTO cache_entries (video_id, kind, variant, path, size, meta, source_size, source_mtime, error, created_at)
		 SELECT id, 'transcode', 'legacy', 'transcode/sy/' || id || '-legacy.webm', 50000000, :tcmeta, size, mtime, NULL, :now
		 FROM videos WHERE id LIKE 'VIDsyn%' AND rowid % 10 = 0`,
	}
	for _, s := range stmts {
		if _, err := app.DB.SQ().Exec(ctx, s, pp); err != nil {
			t.Fatal(err)
		}
	}

	for range 3 {
		st := time.Now()
		c.get("/admin")
		t.Logf("overview %s", time.Since(st))
	}
	cold := time.Now()
	c.get("/admin/cache")
	t.Logf("first cache page (computes the figures): %s", time.Since(cold))
	best := time.Hour
	for range 5 {
		start := time.Now()
		rec := c.get("/admin/cache")
		if d := time.Since(start); d < best {
			best = d
		}
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "19\u202f600 / 19\u202f602") {
			t.Fatalf("cache page: %d", rec.Code)
		}
	}
	t.Logf("cache page with %d videos / %d entries: %s", videos, videos*2+videos+videos/10, best)
	if best > 200*time.Millisecond {
		t.Errorf("cache page took %s", best)
	}
}
