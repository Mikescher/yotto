package api

import (
	"context"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"yotto/application"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/playlists"
)

// failJob stores a finished, failed job.
func failJob(t *testing.T, app *application.Application, typ string, key string, errText string) models.Job {
	t.Helper()
	ctx := context.Background()
	now := time.Now()
	j, _, err := app.DB.EnqueueJob(ctx, models.Job{ID: models.NewJobID(), Type: typ, Key: new(key), Trigger: models.JobTriggerManual, Title: "Title " + key, Params: "{}", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.ClaimJob(ctx, j.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := app.DB.FinishJob(ctx, j.ID, models.JobStateFailed, nil, nil, nil, new(errText), now); err != nil {
		t.Fatal(err)
	}
	return j
}

func TestAdminOverview(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	ctx := context.Background()
	pid, _ := libraryFixture(t, app)

	lib := models.NewPlaylistLibrary("")
	lib.Path = filepath.Join(t.TempDir(), "gone")
	ghost, err := app.Playlists.Create(ctx, playlists.Input{Name: "Ghost", Enabled: true, Library: lib}, nil)
	if err != nil {
		t.Fatal(err)
	}

	failJob(t, app, "maintenance.jobs_cleanup", "a", "disk full")
	// a later successful run of the same key resolves the failure
	resolved := failJob(t, app, "maintenance.jobs_cleanup", "b", "transient")
	ok, _, _ := app.DB.EnqueueJob(ctx, models.Job{ID: models.NewJobID(), Type: resolved.Type, Key: resolved.Key, Trigger: models.JobTriggerManual, Title: "ok", Params: "{}", CreatedAt: time.Now()})
	_, _ = app.DB.ClaimJob(ctx, ok.ID, time.Now())
	_ = app.DB.FinishJob(ctx, ok.ID, models.JobStateOK, nil, nil, nil, nil, time.Now())
	// scan failures are reported by the library module, not as failed job
	failJob(t, app, "library.scan", "library.scan:x", "scan broke")

	rec := c.get("/admin")
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("overview: %d", rec.Code)
	}
	for _, want := range []string{
		`data-ctrl="live-region"`, `class="kpis"`, "Gesundheit", "<th>Bibliothek</th>",
		`href="/admin/playlists/` + string(pid) + `#detail"`, "Ordner fehlt", "disk full",
		"ffmpeg", "ffprobe", "Laufzeit", "Datenbank", "Letzte Änderungen", "Playlist &#39;Ghost&#39; created",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("overview lacks %q", want)
		}
	}
	for _, unwanted := range []string{"transient", "scan broke"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("overview shows resolved/owned failure %q", unwanted)
		}
	}
	if !regexp.MustCompile(`class="dot bad"></span>\s*<span class="ct num">Ordner fehlt</span>`).MatchString(body) {
		t.Errorf("matrix cell of %s is not bad", ghost.ID)
	}

	frag := c.get("/admin?fragment=main").Body.String()
	if !strings.HasPrefix(frag, `<div class="ov-main" data-live>`) || strings.Contains(frag, "<html") {
		t.Errorf("main fragment: %.80s", frag)
	}
}

func TestAdminLog(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	ctx := context.Background()
	pid, _ := libraryFixture(t, app)

	b := app.Events.NewBatch()
	for i := range 60 {
		b.Add(events.Entry{Type: models.EventSettingChanged, Text: "setting " + strconv.Itoa(i), Details: map[string]any{"i": i}})
	}
	if err := b.WithLimits(100, 10).Flush(ctx); err != nil {
		t.Fatal(err)
	}

	body := c.get("/admin/log").Body.String()
	for _, want := range []string{`data-ctrl="live-region"`, "/admin/log?fragment=list", "Seite 1 von 2", "setting 59", `rel="next"`, `<option value="video.found">Neues Video</option>`} {
		if !strings.Contains(body, want) {
			t.Errorf("log lacks %q", want)
		}
	}

	page2 := c.get("/admin/log?page=2").Body.String()
	if !strings.Contains(page2, "Seite 2 von 2") || strings.Contains(page2, "setting 59") || !strings.Contains(page2, "New video: Über Alles") || strings.Contains(page2, "fragment=list") {
		t.Errorf("page 2 is wrong or live")
	}

	typed := c.get("/admin/log?type=video.found").Body.String()
	if !strings.Contains(typed, "New video: Über Alles") || strings.Contains(typed, "setting 1") || strings.Contains(typed, "Seite 1 von") {
		t.Errorf("type filter")
	}
	byPl := c.get("/admin/log?playlist=" + string(pid) + "&range=all").Body.String()
	if !strings.Contains(byPl, "New video") || strings.Contains(byPl, "setting 1") {
		t.Errorf("playlist filter")
	}
	if !strings.Contains(c.get("/admin/log?type=nonsense").Body.String(), "setting 59") {
		t.Errorf("an unknown type must be ignored")
	}

	frag := c.get("/admin/log?type=video.found&fragment=list").Body.String()
	if !strings.HasPrefix(frag, `<div class="log-list" data-live>`) || strings.Contains(frag, "<html") {
		t.Errorf("list fragment: %.80s", frag)
	}
}
