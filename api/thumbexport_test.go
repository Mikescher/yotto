package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"yotto/models"
	"yotto/services/thumbexport"
)

func TestAdminPlaylistThumbExportModule(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	ctx := context.Background()

	page := c.get("/admin/playlists/new").Body.String()
	csrf := rexCSRF.FindStringSubmatch(page)[1]
	for _, want := range []string{`id="thumbexport"`, `name="te_path"`, `<option value="png" selected`, `<option value="manual" selected`} {
		if !strings.Contains(page, want) {
			t.Errorf("new page lacks %q", want)
		}
	}

	lib := t.TempDir()
	form := playlistForm(csrf, "Anime", lib)
	form.Set("te_enabled", "1")
	if rec := c.post("/admin/playlists", form, nil); !strings.Contains(rec.Body.String(), "Zielordner fehlt") {
		t.Fatalf("missing target: %d", rec.Code)
	}
	form.Set("te_path", app.Conf.DataDir+"/x")
	if rec := c.post("/admin/playlists", form, nil); !strings.Contains(rec.Body.String(), "yottos eigenem Ordner") {
		t.Fatalf("reserved target: %d", rec.Code)
	}
	form.Set("te_path", lib)
	form.Set("te_format", "jpg")
	rec := c.post("/admin/playlists", form, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	pls, _ := app.DB.ListPlaylists(ctx)
	id := pls[0].ID
	m, err := app.DB.GetPlaylistThumbExport(ctx, id)
	if err != nil || m == nil || !m.Enabled || m.TargetPath != lib || m.Format != models.ThumbExportJPG || m.Mode != models.ThumbExportManual || m.ConnectionID != nil {
		t.Fatalf("stored module: %+v %v", m, err)
	}

	form.Set("te_mode", "auto")
	if rec := c.post("/admin/playlists/"+string(id), form, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("update: %d", rec.Code)
	}
	evs, _ := app.DB.ListRecentEvents(ctx, 10)
	if len(evs) == 0 || !strings.Contains(evs[0].Text, "thumbexport.mode") {
		t.Fatalf("change event: %+v", evs)
	}
	// switching to automatic exports right away
	if run, _ := app.ThumbExp.Running(ctx, id); !run {
		t.Error("no export queued after switching to automatic")
	}

	detail := c.get("/admin/playlists/" + string(id)).Body.String()
	for _, want := range []string{`form="pl-thumbexport"`, "Jetzt exportieren", `<option value="auto" selected`, "Thumb-Export"} {
		if !strings.Contains(detail, want) {
			t.Errorf("detail page lacks %q", want)
		}
	}

	rec = c.post("/admin/playlists/"+string(id)+"/thumbexport/run", map[string][]string{"_csrf": {csrf}}, nil)
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/admin/jobs/") {
		t.Fatalf("run: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	j, err := app.DB.GetJob(ctx, models.JobID(strings.TrimSuffix(strings.TrimPrefix(rec.Header().Get("Location"), "/admin/jobs/"), "#detail")))
	if err != nil || j == nil || j.Type != thumbexport.TypePlaylist {
		t.Fatalf("run job: %+v %v", j, err)
	}

	overview := c.get("/admin").Body.String()
	if !strings.Contains(overview, "Thumb-Export") {
		t.Error("overview lacks the Thumb-Export column")
	}
}
