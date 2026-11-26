package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/media"
)

// putCacheFile writes a cache file and its index entry the way the media jobs do.
func putCacheFile(t *testing.T, d *db.Database, cacheDir string, e models.CacheEntry, data string) models.CacheEntry {
	t.Helper()
	writeFile(t, filepath.Join(cacheDir, filepath.FromSlash(*e.Path)), data)
	e.Size = int64(len(data))
	if err := d.UpsertCacheEntry(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	return e
}

// withHash stores a file hash for the video as the media job would (derived from the ID, not the content).
func withHash(t *testing.T, d *db.Database, v models.Video) models.Video {
	t.Helper()
	sum := sha256.Sum256([]byte(v.ID))
	h := hex.EncodeToString(sum[:])
	if ok, err := d.SetVideoHash(context.Background(), v.ID, h, v.Size, v.MTime); err != nil || !ok {
		t.Fatalf("set hash of %s: %v %v", v.ID, ok, err)
	}
	v.FileHash = &h
	return v
}

func TestMediaCacheRoutes(t *testing.T) {
	c, pw, app := setupApp(t)
	pid, _ := libraryFixture(t, app)
	v := withHash(t, app.DB, videoByTitle(t, app, pid, "Über Alles"))
	created := time.UnixMilli(1_790_000_000_000)

	thumb := putCacheFile(t, app.DB, app.Conf.CacheDir, models.CacheEntry{
		Hash: *v.FileHash, Kind: models.CacheKindThumb, Variant: "s-" + *v.ThumbSig, Path: new(media.CachePath(models.CacheKindThumb, *v.FileHash, "s-"+*v.ThumbSig, ".webp")),
		CreatedAt: created,
	}, "RIFFxxxxWEBP")
	meta := `{"frames":8,"cols":8,"rows":1,"w":320,"h":180,"step":2.5,"times":[0,2.5,5,7.5,10,12.5,15,17.5]}`
	putCacheFile(t, app.DB, app.Conf.CacheDir, models.CacheEntry{
		Hash: *v.FileHash, Kind: models.CacheKindPreview, Path: new(media.CachePath(models.CacheKindPreview, *v.FileHash, "", ".jpg")), Meta: &meta,
		CreatedAt: created,
	}, "JPEGSPRITE")

	if rec := c.get("/media/preview/" + string(v.ID)); rec.Code == http.StatusOK {
		t.Fatal("preview served without login")
	}
	login(t, c, pw)

	ver := models.CacheVersion(created)
	rec := c.get("/media/thumb/" + string(v.ID) + "/s?v=" + ver)
	if rec.Code != http.StatusOK || rec.Body.String() != "RIFFxxxxWEBP" || rec.Header().Get("Content-Type") != "image/webp" ||
		!strings.Contains(rec.Header().Get("Cache-Control"), "immutable") || rec.Header().Get("ETag") != `"`+(*v.FileHash)[:16]+"-"+ver+`"` {
		t.Fatalf("cached thumb: %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}
	if rec := c.get("/media/thumb/" + string(v.ID) + "/s?v=old"); strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Error("an old version must not be cached immutably")
	}
	if rec := c.get("/media/thumb/" + string(v.ID) + "/m"); rec.Code != http.StatusNotFound {
		t.Errorf("missing variant: %d", rec.Code)
	}
	if rec := c.get("/media/thumb/" + string(v.ID) + "/x"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown variant: %d", rec.Code)
	}
	rec = c.get("/media/preview/" + string(v.ID) + "?v=" + ver)
	if rec.Code != http.StatusOK || rec.Body.String() != "JPEGSPRITE" || rec.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("preview: %d %q", rec.Code, rec.Body.String())
	}

	// a path in the index must not leave the cache dir
	thumb.Path = new("../" + filepath.Base(app.Conf.DataDir) + "/yotto.db")
	if err := app.DB.UpsertCacheEntry(context.Background(), thumb); err != nil {
		t.Fatal(err)
	}
	if rec := c.get("/media/thumb/" + string(v.ID) + "/s"); rec.Code != http.StatusNotFound {
		t.Errorf("escaping cache path: %d", rec.Code)
	}

	// the library card carries sprite data and the generated thumbnail; the watch page the timeline
	page := c.get("/p/" + string(pid) + "?view=grid").Body.String()
	for _, want := range []string{
		`data-pv="/media/preview/` + string(v.ID) + `?v=` + ver + `"`,
		`data-pvm="8 8 2.5"`,
		`data-ctrl="library hover-preview"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("library page lacks %s", want)
		}
	}
	watch := c.get("/watch/" + string(v.ID) + "?tab=timeline").Body.String()
	if !strings.Contains(watch, `--sprite:url(/media/preview/`+string(v.ID)+`?v=`+ver+`)`) || strings.Count(watch, `class="f"`) != 8 ||
		!strings.Contains(watch, `data-seek="17"`) || !strings.Contains(watch, `background-position:100.0000% 0%`) {
		t.Errorf("watch timeline markup wrong")
	}

	if err := os.RemoveAll(app.Conf.CacheDir); err != nil {
		t.Fatal(err)
	}
	if rec := c.get("/media/preview/" + string(v.ID)); rec.Code != http.StatusNotFound {
		t.Errorf("missing cache file: %d", rec.Code)
	}
}
