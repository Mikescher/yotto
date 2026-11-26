package api

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"yotto/models"
)

// The decision page shows candidate and match side by side with the reason; "trotzdem herunterladen" releases the
// video (the download module is off, so no run is queued) and a second release is refused.
func TestAdminPlaylistDedupPage(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	ctx := context.Background()
	pid, _ := libraryFixture(t, app)
	v := videoByTitle(t, app, pid, "Über Alles")
	mkv, _ := app.DB.GetPresetByName(ctx, "mkv-best")
	now := time.Now()
	task := models.DownloadTask{ID: models.NewDownloadTaskID(), PlaylistID: pid, Name: "Video", Enabled: true, PresetID: mkv.ID,
		OutputTemplate: "%(title)s.%(ext)s", TargetPath: "/srv/raw", ArchivePath: "/srv/raw.archive", CreatedAt: now, UpdatedAt: now}
	if err := app.DB.SavePlaylistDownload(ctx, models.NewPlaylistDownload(pid), []models.DownloadTask{task}); err != nil {
		t.Fatal(err)
	}
	d := models.DedupDecision{
		ID: models.NewDedupDecisionID(), PlaylistID: pid, TaskID: task.ID, VideoID: "reup0000001", Title: "Über Alles (Official Video) [HD]",
		Uploader: "Reuploader", Duration: new(126.0), Source: models.DedupSourceYtdlp, MatchVideoID: &v.ID, MatchYoutubeID: new("abc123"),
		MatchTitle: "Über Alles", MatchUploader: "Chan A", MatchDuration: new(125.0), MatchOrigin: "Bibliothek Favorites", Score: 0.91,
		Candidates:   `[{"title":"Über Alles","origin":"Bibliothek Favorites","score":0.91,"videoId":"` + string(v.ID) + `"}]`,
		LLMDuplicate: new(true), LLMConfidence: new(0.95), LLMReason: new("Gleicher Clip, nur neu hochgeladen."), Decision: models.DedupDuplicate,
		Threshold: 0.8, ArchivedAt: &now, CreatedAt: now, UpdatedAt: now,
	}
	if _, err := app.DB.SaveDedupDecision(ctx, d); err != nil {
		t.Fatal(err)
	}

	page := c.get("/admin/playlists/" + string(pid) + "/dedup").Body.String()
	for _, want := range []string{"Auto-Dedup · Favorites", "übersprungen", "LLM: Duplikat · 95 %", "Gleicher Clip, nur neu hochgeladen.",
		"https://www.youtube.com/watch?v=reup0000001", "/watch/" + string(v.ID), "Trotzdem herunterladen", "Reuploader · 2:06"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	csrf := rexCSRF.FindStringSubmatch(page)[1]
	override := "/admin/playlists/" + string(pid) + "/dedup/" + string(d.ID) + "/override"
	rec := c.post(override, url.Values{"_csrf": {csrf}}, nil)
	if rec.Code != 303 || !strings.Contains(rec.Header().Get("Location"), "msg=released") {
		t.Fatalf("override: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	got, err := app.DB.GetDedupDecision(ctx, d.ID)
	if err != nil || got == nil || !got.Overridden || got.OverriddenAt == nil || got.OverriddenBy == nil {
		t.Fatalf("decision after override %+v %v", got, err)
	}
	page = c.get("/admin/playlists/" + string(pid) + "/dedup?msg=released").Body.String()
	if !strings.Contains(page, "freigegeben · wird geladen") || strings.Contains(page, ">Trotzdem herunterladen<") {
		t.Fatal("page after override")
	}
	if rec := c.post(override, url.Values{"_csrf": {csrf}}, nil); rec.Code != 409 {
		t.Fatalf("second override: %d", rec.Code)
	}
	if rec := c.get("/admin/playlists/" + string(pid)); !strings.Contains(rec.Body.String(), "1 freigegeben") {
		t.Fatal("playlist form lacks the decision counts")
	}
}
