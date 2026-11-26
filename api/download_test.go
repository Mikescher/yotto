package api

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"yotto/models"
	"yotto/services/download"
)

func addTask(form url.Values, id, name string, preset models.PresetID, tpl string, conn models.ConnectionID, target, archive string) {
	form.Add("dl_task_id", id)
	form.Add("dl_task_name", name)
	form.Add("dl_task_enabled", "1")
	form.Add("dl_task_preset", string(preset))
	form.Add("dl_task_template", tpl)
	form.Add("dl_task_target_conn", string(conn))
	form.Add("dl_task_target_path", target)
	form.Add("dl_task_archive_conn", string(conn))
	form.Add("dl_task_archive_path", archive)
}

func clearTasks(form url.Values) {
	for k := range form {
		if strings.HasPrefix(k, "dl_task_") {
			form.Del(k)
		}
	}
}

func TestAdminPlaylistDownloadModule(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	ctx := context.Background()

	dav, err := app.Conns.Create(ctx, models.ConnectionTypeWebDAV, "Cloud", map[string]string{"url": "http://127.0.0.1:9/dav/", "user": "u", "password": "p"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	mkv, _ := app.DB.GetPresetByName(ctx, "mkv-best")
	mp3, _ := app.DB.GetPresetByName(ctx, "mp3")
	if mkv == nil || mp3 == nil {
		t.Fatal("default presets missing")
	}

	page := c.get("/admin/playlists/new").Body.String()
	csrf := rexCSRF.FindStringSubmatch(page)[1]
	for _, want := range []string{`id="download"`, `name="dl_cron" type="text" value="0 3 */3 * *"`, `data-ctrl="task-list"`, "<template>", ">mkv-best</option>"} {
		if !strings.Contains(page, want) {
			t.Errorf("new page lacks %q", want)
		}
	}

	lib := t.TempDir()
	form := playlistForm(csrf, "Musik", lib)
	form.Set("dl_enabled", "1")
	form.Set("dl_notify", "1")
	if rec := c.post("/admin/playlists", form, nil); !strings.Contains(rec.Body.String(), "Download braucht eine YouTube-Playlist") {
		t.Fatalf("missing playlist id: %d", rec.Code)
	}
	form.Set("youtube_playlist", "PLF23A3535898F1659")
	if rec := c.post("/admin/playlists", form, nil); !strings.Contains(rec.Body.String(), "mindestens ein Task") {
		t.Fatalf("no task: %d", rec.Code)
	}

	addTask(form, "", "Video", mkv.ID, "%(id)s - %(title)s", dav.ID, "Videos/Youtube/Musik", "Videos/Youtube/Musik.archive")
	if rec := c.post("/admin/playlists", form, nil); !strings.Contains(rec.Body.String(), "%(ext)s") {
		t.Fatalf("template without ext: %d", rec.Code)
	}
	clearTasks(form)
	addTask(form, "", "Video", mkv.ID, "%(id)s - %(title)s.%(ext)s", "", lib+"/sub", "/app/Musik.archive")
	if rec := c.post("/admin/playlists", form, nil); !strings.Contains(rec.Body.String(), "liegt im Bibliotheksordner") {
		t.Fatalf("local target in library: %d", rec.Code)
	}

	clearTasks(form)
	addTask(form, "", "Video", mkv.ID, "%(id)s - %(title)s.%(ext)s", dav.ID, "/Videos/Youtube/Musik/", "Videos/Youtube/Musik.archive")
	addTask(form, "", "", mp3.ID, "%(playlist_index)s - %(title)s.%(ext)s", dav.ID, "Musik/Youtube", "Musik/Youtube/Youtube.archive")
	rec := c.post("/admin/playlists", form, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	loc, _, _ := strings.Cut(rec.Header().Get("Location"), "#")
	id := models.PlaylistID(strings.TrimPrefix(strings.Split(loc, "?")[0], "/admin/playlists/"))

	m, err := app.DB.GetPlaylistDownload(ctx, id)
	if err != nil || m == nil || !m.Enabled || !m.Notify || m.DryRun {
		t.Fatalf("module %+v %v", m, err)
	}
	tasks, err := app.DB.ListDownloadTasks(ctx, &id)
	if err != nil || len(tasks) != 2 {
		t.Fatalf("tasks %d %v", len(tasks), err)
	}
	if tasks[0].Name != "Video" || tasks[0].TargetPath != "Videos/Youtube/Musik" || tasks[1].Name != "mp3" || tasks[1].Sort != 1 ||
		tasks[1].ArchiveConnectionID == nil || *tasks[1].ArchiveConnectionID != dav.ID {
		t.Fatalf("stored tasks %+v", tasks)
	}
	sc, err := app.Jobs.Schedule(ctx, models.DownloadScheduleKey(id))
	if err != nil || sc == nil || sc.Cron != "0 3 */3 * *" || !sc.Enabled || sc.JobType != "download.playlist" {
		t.Fatalf("schedule %+v %v", sc, err)
	}

	body := c.get(loc).Body.String()
	for _, want := range []string{`value="Videos/Youtube/Musik"`, `value="Musik/Youtube/Youtube.archive"`, "Jetzt ausführen", "noch nie gelaufen"} {
		if !strings.Contains(body, want) {
			t.Errorf("detail page lacks %q", want)
		}
	}

	// the yt-dlp command line of a task: preset, global options, cookies, archive, simulate
	prog, args, err := app.Download.Command(ctx, tasks[1], downloadOpts())
	if err != nil {
		t.Fatal(err)
	}
	cmd := prog + " " + strings.Join(args, " ")
	for _, want := range []string{"--extract-audio --audio-format mp3", "--limit-rate 500K", "--sleep-requests 2", "--download-archive /j/archive.txt",
		"--output /j/%(playlist_index)s - %(title)s.%(ext)s", "--simulate", "list=PLF23A3535898F1659"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("command lacks %q: %s", want, cmd)
		}
	}

	// remove the video task, rename the mp3 one
	clearTasks(form)
	addTask(form, string(tasks[1].ID), "Audio", mp3.ID, "%(playlist_index)s - %(title)s.%(ext)s", dav.ID, "Musik/Youtube", "Musik/Youtube/Youtube.archive")
	if rec := c.post("/admin/playlists/"+string(id), form, nil); !strings.Contains(rec.Header().Get("Location"), "msg=saved") {
		t.Fatalf("update: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	after, _ := app.DB.ListDownloadTasks(ctx, &id)
	if len(after) != 1 || after[0].ID != tasks[1].ID || after[0].Name != "Audio" {
		t.Fatalf("after update %+v", after)
	}
	if rec := c.post("/admin/playlists/"+string(id), form, nil); !strings.Contains(rec.Header().Get("Location"), "msg=unchanged") {
		t.Fatalf("no-op update: %q", rec.Header().Get("Location"))
	}
	form.Set("dl_task_archive_path", "Musik/Youtube/Audio.archive")
	if rec := c.post("/admin/playlists/"+string(id), form, nil); !strings.Contains(rec.Header().Get("Location"), "msg=saved") {
		t.Fatalf("archive-only update: %q", rec.Header().Get("Location"))
	}
	if after, _ := app.DB.ListDownloadTasks(ctx, &id); after[0].ArchivePath != "Musik/Youtube/Audio.archive" {
		t.Fatalf("archive not saved: %q", after[0].ArchivePath)
	}

	// a used preset cannot be deleted; the connection lists the task
	if rec := c.post("/admin/ytdlp/presets/"+string(mp3.ID)+"/delete", url.Values{"_csrf": {csrf}}, nil); !strings.Contains(rec.Body.String(), "Musik · Audio") {
		t.Fatalf("delete used preset: %d", rec.Code)
	}
	usages, err := app.Conns.Usages(ctx)
	if err != nil || len(usages[dav.ID]) != 1 {
		t.Fatalf("usages %+v %v", usages[dav.ID], err)
	}

	// a broken form (rows of different length) changes nothing
	form.Add("dl_task_name", "extra")
	if rec := c.post("/admin/playlists/"+string(id), form, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("broken form: %d", rec.Code)
	}

	// "Jetzt ausführen" of one task queues the playlist's job and opens it
	run := url.Values{"_csrf": {csrf}, "task": {string(tasks[1].ID)}}
	rec = c.post("/admin/playlists/"+string(id)+"/download/run", run, nil)
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/admin/jobs/JOB") {
		t.Fatalf("run task: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	run.Set("task", "DTKmissing")
	if rec := c.post("/admin/playlists/"+string(id)+"/download/run", run, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("run unknown task: %d", rec.Code)
	}

	ov := c.get("/admin").Body.String()
	if !strings.Contains(ov, "Download") {
		t.Error("overview lacks the download column")
	}
}

func TestAdminYtdlpPage(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	ctx := context.Background()

	page := c.get("/admin/ytdlp")
	body := page.Body.String()
	if page.Code != http.StatusOK {
		t.Fatalf("page: %d", page.Code)
	}
	for _, want := range []string{"mkv-best", "webm-best", "mp3", "nicht installiert", "Globale Optionen", "cookies.txt hochladen", "--limit-rate 500K"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	csrf := rexCSRF.FindStringSubmatch(body)[1]

	settings := url.Values{"_csrf": {csrf}, "rate_limit": {"1M"}, "sleep_requests": {"2"}, "sleep_interval": {"5"}, "proxy": {"socks5://user:topsecret@proxy:1080"}}
	if rec := c.post("/admin/ytdlp/settings", settings, nil); !strings.Contains(rec.Header().Get("Location"), "msg=saved") {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body.String())
	}
	body = c.get("/admin/ytdlp").Body.String()
	if strings.Contains(body, "topsecret") || !strings.Contains(body, "gesetzt – leer lassen") || !strings.Contains(body, "&lt;proxy&gt;") {
		t.Fatalf("proxy shown on the page or not marked as set: %v %v %v", strings.Contains(body, "topsecret"), strings.Contains(body, "gesetzt – leer lassen"), strings.Contains(body, "&lt;proxy&gt;"))
	}
	settings.Set("rate_limit", "schnell")
	if rec := c.post("/admin/ytdlp/settings", settings, nil); !strings.Contains(rec.Body.String(), "Rate-Limit") {
		t.Fatalf("invalid rate: %d", rec.Code)
	}

	rec := c.post("/admin/ytdlp/presets", url.Values{"_csrf": {csrf}, "name": {"opus"}, "args": {"-x --audio-format opus"}, "description": {"Audio"}}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create preset: %d %s", rec.Code, rec.Body.String())
	}
	if rec := c.post("/admin/ytdlp/presets", url.Values{"_csrf": {csrf}, "name": {"bad"}, "args": {"--cookies /x"}}, nil); !strings.Contains(rec.Body.String(), "setzt yotto selbst") {
		t.Fatalf("managed option: %d", rec.Code)
	}
	p, _ := app.DB.GetPresetByName(ctx, "opus")
	if p == nil {
		t.Fatal("preset not stored")
	}
	if rec := c.post("/admin/ytdlp/presets/"+string(p.ID)+"/delete", url.Values{"_csrf": {csrf}}, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("delete: %d", rec.Code)
	}

	exp := time.Now().Add(3 * 24 * time.Hour).Unix()
	cookies := fmt.Sprintf("# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t%d\tLOGIN_INFO\tvalue123\n", exp)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("_csrf", csrf)
	fw, _ := mw.CreateFormFile("cookies", "cookies.txt")
	_, _ = fw.Write([]byte(cookies))
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/admin/ytdlp/cookies", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec = c.do(req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body.String())
	}
	fi, err := os.Stat(app.Ytdlp.CookiesPath())
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("cookie file %v %v", fi, err)
	}
	body = c.get("/admin/ytdlp").Body.String()
	if !strings.Contains(body, "läuft in 2 Tagen ab") || strings.Contains(body, "value123") {
		t.Errorf("cookie state not shown or value leaked")
	}
	ov := c.get("/admin").Body.String()
	if !strings.Contains(ov, "Cookies laufen bald ab") || !strings.Contains(ov, "yt-dlp ist nicht installiert") {
		t.Error("overview lacks cookie or install problem")
	}
}

func downloadOpts() download.CommandOptions {
	return download.CommandOptions{ArchiveFile: "/j/archive.txt", OutputDir: "/j", Simulate: true}
}
