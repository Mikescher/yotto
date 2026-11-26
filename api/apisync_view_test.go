package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"yotto/application"
	"yotto/models"
	"yotto/services/apisync"
	"yotto/services/events"
	"yotto/services/playlists"
	"yotto/services/tvc"
)

func importTVC(t *testing.T, app *application.Application, pid models.PlaylistID, snaps ...apisync.HistorySnapshot) {
	t.Helper()
	if _, err := apisync.ImportHistory(context.Background(), app.DB, events.New(app.DB, nil), pid, snaps, false); err != nil {
		t.Fatal(err)
	}
}

func enableAPISync(t *testing.T, app *application.Application, pid models.PlaylistID) {
	t.Helper()
	ctx := context.Background()
	a := models.NewPlaylistAPISync(pid)
	a.Enabled = true
	if err := app.DB.SavePlaylistAPISyncConfig(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := app.DB.SetAPISyncResult(ctx, pid, time.Now().Add(-3*time.Hour), nil, false); err != nil {
		t.Fatal(err)
	}
}

func tvcSnap(at time.Time, videos ...tvc.Video) apisync.HistorySnapshot {
	return apisync.HistorySnapshot{Name: tvc.FileName(at), At: at, Videos: videos}
}

func TestLibraryShowsYouTubeState(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	pid, _ := libraryFixture(t, app)
	enableAPISync(t, app, pid)
	t0 := time.Date(2016, 3, 1, 12, 0, 0, 0, time.Local)
	importTVC(t, app, pid,
		tvcSnap(t0, tvc.Video{ID: "abc123", Title: "Ueber Alles (alt)"}, tvc.Video{ID: "pend1", Title: "Noch nicht geladen"}),
		tvcSnap(t0.AddDate(1, 0, 0), tvc.Video{ID: "abc123", Title: "Deleted video"}, tvc.Video{ID: "pend1", Title: "Noch nicht geladen"}),
	)

	body := c.get("/p/" + string(pid)).Body.String()
	for _, want := range []string{
		`class="vc gone"`, `<span class="chip bad" title="Seit 01.03.2017 auf YouTube „Deleted video“">gelöscht</span>`,
		`<div class="vc ph" data-f="" data-o="1" data-p="1" data-yt="pend1">`, `data-p="1"`, `href="https://www.youtube.com/watch?v=pend1" target="_blank"`, `>ausstehend</span>`,
		`data-lib-f="status" data-value="gone"`, `data-lib-f="status" data-value="pending"`, `&#34;statuses&#34;:[&#34;new&#34;,&#34;gone&#34;,&#34;pending&#34;]`,
		`<span>1 auf YT gelöscht</span>`, `<span>1 ausstehend</span>`, `>Sync vor 3 h</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("library lacks %q", want)
		}
	}

	v := videoByTitle(t, app, pid, "Über Alles")
	if err := app.Events.Write(context.Background(), events.Entry{Type: models.EventYTRemoved, Text: "Unavailable on YouTube (Deleted video): 'Ueber Alles (alt)'",
		PlaylistID: new(string(pid)), Details: map[string]any{"yt": "abc123", "notified": true}, Videos: []models.VideoID{v.ID}}); err != nil {
		t.Fatal(err)
	}
	watch := c.get("/watch/" + string(v.ID) + "?tab=history").Body.String()
	for _, want := range []string{
		`id="tab-history" role="tabpanel">`, `<span class="chip bad">gelöscht</span> seit 2017-03-01 „Deleted video“`, `<span>„Ueber Alles (alt)“</span>`,
		`>2016-03-01</span>`, `TVC-Historie`, `>auf YT gelöscht</a>`, `Unavailable on YouTube (Deleted video): &#39;Ueber Alles (alt)&#39;`, `>SCN gesendet</span>`,
	} {
		if !strings.Contains(watch, want) {
			t.Errorf("history tab lacks %q", want)
		}
	}
}

func TestAPIOnlyPlaylist(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	ctx := context.Background()
	yt, err := app.Conns.Create(ctx, models.ConnectionTypeYouTube, "YT", map[string]string{"api_key": "k"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := models.NewPlaylistAPISync("")
	a.Enabled, a.ConnectionID = true, &yt.ID
	lib := models.NewPlaylistLibrary("")
	lib.Enabled = false
	pl, err := app.Playlists.Create(ctx, playlists.Input{Name: "Nur YouTube", Enabled: true, YoutubePlaylistID: "PLx", Library: lib, APISync: &a}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2020, 1, 1, 10, 0, 0, 0, time.Local)
	importTVC(t, app, pl.ID,
		tvcSnap(t0, tvc.Video{ID: "x1", Title: "Erstes"}, tvc.Video{ID: "x2", Title: "Zweites"}, tvc.Video{ID: "x3", Title: "Drittes"}),
		tvcSnap(t0.AddDate(0, 1, 0), tvc.Video{ID: "x1", Title: "Erstes"}, tvc.Video{ID: "x3", Title: "Private video"}),
	)

	body := c.get("/p/" + string(pl.ID)).Body.String()
	for _, want := range []string{
		`data-view="compact"`, `href="https://www.youtube.com/watch?v=x1"`, `class="vc ph gone"`, `data-yt="x2"`, `3 Videos`, `2 auf YT gelöscht`,
		`title="Auf YouTube öffnen">Drittes</a>`, `auf YouTube „Private video“`,
		`noch nicht synchronisiert`, `aria-checked="true" href="/p/` + string(pl.ID) + `"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("API-only playlist lacks %q", want)
		}
	}
	for _, unwanted := range []string{`lib-mode`, `data-value="pending"`, `/watch/yt:`} {
		if strings.Contains(body, unwanted) {
			t.Errorf("API-only playlist has %q", unwanted)
		}
	}
}

// A library switched off stays out of search and descriptions even while the playlist is browsable as its YouTube list.
func TestAPIOnlyHidesFormerLibrary(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	ctx := context.Background()
	pid, _ := libraryFixture(t, app)
	if body := c.get("/search?q=Alles").Body.String(); !strings.Contains(body, "Über Alles") {
		t.Fatal("fixture video not found by search")
	}
	enableAPISync(t, app, pid)
	lib, err := app.DB.GetPlaylistLibrary(ctx, pid)
	if err != nil || lib == nil {
		t.Fatal(err)
	}
	lib.Enabled = false
	if err := app.DB.SavePlaylistLibrary(ctx, *lib); err != nil {
		t.Fatal(err)
	}
	if body := c.get("/search?q=Alles").Body.String(); strings.Contains(body, "Über Alles") {
		t.Error("search shows a video of a switched-off library")
	}
	if code := c.get("/api/playlists/" + string(pid) + "/descriptions").Code; code != 404 {
		t.Errorf("descriptions of a switched-off library: %d", code)
	}
}

// Entries without a file are only "pending" once a sync has confirmed the imported state.
func TestPendingNeedsSuccessfulSync(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	ctx := context.Background()
	pid, _ := libraryFixture(t, app)
	a := models.NewPlaylistAPISync(pid)
	a.Enabled = true
	if err := app.DB.SavePlaylistAPISyncConfig(ctx, a); err != nil {
		t.Fatal(err)
	}
	importTVC(t, app, pid, tvcSnap(time.Date(2016, 3, 1, 12, 0, 0, 0, time.Local), tvc.Video{ID: "pend1", Title: "Noch nicht geladen"}))
	if body := c.get("/p/" + string(pid)).Body.String(); strings.Contains(body, `data-yt="pend1"`) || strings.Contains(body, `data-value="pending"`) {
		t.Error("pending placeholder before the first sync")
	}
	enableAPISync(t, app, pid)
	if body := c.get("/p/" + string(pid)).Body.String(); !strings.Contains(body, `data-yt="pend1"`) {
		t.Error("pending placeholder missing after a sync")
	}
}
