package api

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"yotto/models"
	"yotto/services/jobs"
)

func TestAdminJobs(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	ctx := context.Background()

	page := c.get("/admin/jobs")
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `data-ctrl="jobs-page"`) {
		t.Fatalf("jobs page: %d", page.Code)
	}
	csrf := rexCSRF.FindStringSubmatch(page.Body.String())[1]

	rec := c.post("/admin/jobs/start", url.Values{"_csrf": {csrf}, "type": {jobs.TypeJobsCleanup}, "next": {"/admin/jobs?range=7d"}}, nil)
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/admin/jobs/JOB") || !strings.Contains(loc, "range=7d") || !strings.HasSuffix(loc, "#detail") {
		t.Fatalf("start: %d %q", rec.Code, loc)
	}
	id := models.JobID(strings.TrimPrefix(strings.SplitN(loc, "?", 2)[0], "/admin/jobs/"))

	body := c.get(strings.TrimSuffix(loc, "#detail")).Body.String()
	for _, want := range []string{"Job eingereiht.", "Alte Jobs löschen", "wartend", `data-ctrl="job-log"`, "/admin/jobs/" + string(id) + "/cancel"} {
		if !strings.Contains(body, want) {
			t.Errorf("job page lacks %q", want)
		}
	}
	if frag := c.get("/admin/jobs?fragment=table").Body.String(); !strings.HasPrefix(frag, `<div class="jobs-list"`) || strings.Contains(frag, "<html") {
		t.Errorf("table fragment: %.80s", frag)
	}
	if frag := c.get("/admin/jobs/" + string(id) + "?fragment=detail").Body.String(); !strings.HasPrefix(frag, `<div class="job-head"`) {
		t.Errorf("detail fragment: %.80s", frag)
	}
	if rec := c.get("/admin/jobs/" + string(id) + "/log?offset=0"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"queued"`) {
		t.Errorf("log: %d %s", rec.Code, rec.Body.String())
	}

	if rec := c.post("/admin/jobs/"+string(id)+"/cancel", url.Values{"_csrf": {csrf}, "next": {"https://evil.example/"}}, nil); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/jobs?msg=cancelled" {
		t.Fatalf("cancel: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if j, _ := app.DB.GetJob(ctx, id); j.State != models.JobStateCancelled {
		t.Fatalf("state after cancel: %s", j.State)
	}
	rec = c.post("/admin/jobs/"+string(id)+"/retry", url.Values{"_csrf": {csrf}}, nil)
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "msg=retried") {
		t.Fatalf("retry: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if c, _ := app.DB.CountActiveJobs(ctx); c.Queued != 1 {
		t.Fatalf("queued after retry: %+v", c)
	}

	if rec := c.get("/admin/jobs/JOBdoesnotexist"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown job: %d", rec.Code)
	}
}

func TestAdminSettings(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)
	ctx := context.Background()

	page := c.get("/admin/settings").Body.String()
	csrf := rexCSRF.FindStringSubmatch(page)[1]
	for _, want := range []string{`name="s.dry_run"`, `name="s.job_retention_days"`, `name="s.job_parallelism.library"`, `name="c.library.scan_all"`} {
		if !strings.Contains(page, want) {
			t.Errorf("settings page lacks %q", want)
		}
	}

	form := url.Values{"_csrf": {csrf}, "s.dry_run": {"1"}, "s.job_retention_days": {"0"}, "s.job_parallelism.library": {"1"}, "s.job_parallelism.maintenance": {"1"}}
	if rec := c.post("/admin/settings", form, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Aufbewahrung: ganze Zahl ab 1") {
		t.Fatalf("invalid value: %d", rec.Code)
	}
	if v, _, _ := app.DB.GetSetting(ctx, models.SettingDryRun); v != "false" {
		t.Fatal("nothing may be stored when validation fails")
	}

	form.Set("s.job_retention_days", "14")
	form.Set("s.job_parallelism.library", "3")
	if rec := c.post("/admin/settings", form, nil); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/settings?msg=saved" {
		t.Fatalf("save: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if v, _, _ := app.DB.GetSetting(ctx, models.SettingDryRun); v != "true" {
		t.Fatalf("dry_run: %q", v)
	}
	if lim := poolLimit(app.Jobs.Pools(), "library"); lim != 3 {
		t.Fatalf("parallelism not applied: %d", lim)
	}
	evs, err := app.DB.ListRecentEvents(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range evs {
		if e.Type == models.EventSettingChanged {
			n++
		}
	}
	if n != 3 {
		t.Fatalf("setting events: %d", n)
	}

	form.Set("c.library.scan_all", "every day")
	if rec := c.post("/admin/settings", form, nil); !strings.Contains(rec.Body.String(), "Ungültiger Cron-Ausdruck") {
		t.Fatal("invalid cron accepted")
	}
	form.Set("c.library.scan_all", "@daily")
	if rec := c.post("/admin/settings", form, nil); rec.Header().Get("Location") != "/admin/settings?msg=saved" {
		t.Fatalf("cron save: %q", rec.Header().Get("Location"))
	}
	if s, _ := app.DB.GetSchedule(ctx, "library.scan_all"); s.Cron != "@daily" || s.Enabled {
		t.Fatalf("schedule: %+v", s)
	}
}

func poolLimit(pools []jobs.PoolInfo, name string) int {
	for _, p := range pools {
		if p.Name == name {
			return p.Limit
		}
	}
	return 0
}

func TestEventStream(t *testing.T) {
	c, pw, app := setupApp(t)
	login(t, c, pw)

	r := c.r
	if _, err := r.ListenAndServe(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.httpServer.Close() })

	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", r.Port()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	var cookies []string
	for _, ck := range c.cookies {
		cookies = append(cookies, ck.Name+"="+ck.Value)
	}
	if _, err := conn.Write([]byte("GET /api/events HTTP/1.1\r\nHost: localhost\r\nAccept-Encoding: gzip\r\nCookie: " + strings.Join(cookies, "; ") + "\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream; charset=utf-8" || resp.Header.Get("Content-Encoding") != "" {
		t.Fatalf("stream: %d %v", resp.StatusCode, resp.Header)
	}
	br := bufio.NewReader(resp.Body)
	readEvent := func() string {
		t.Helper()
		var lines []string
		for {
			l, err := br.ReadString('\n')
			if err != nil {
				t.Fatalf("read: %v (%q)", err, lines)
			}
			l = strings.TrimRight(l, "\n")
			if l == "" && len(lines) > 0 {
				return strings.Join(lines, "\n")
			}
			if l != "" && !strings.HasPrefix(l, "retry:") {
				lines = append(lines, l)
			}
		}
	}
	if ev := readEvent(); ev != "event: jobs.summary\ndata: {\"running\":0,\"queued\":0}" {
		t.Fatalf("first event: %q", ev)
	}

	if _, err := app.Jobs.StartManual(context.Background(), jobs.TypeJobsCleanup, nil); err != nil {
		t.Fatal(err)
	}
	if ev := readEvent(); !strings.HasPrefix(ev, "event: job\ndata: {") || !strings.Contains(ev, `"state":"queued"`) {
		t.Fatalf("job event: %q", ev)
	}

	start := time.Now()
	app.BeginStop()
	if _, err := br.ReadString(0); err == nil || time.Since(start) > 3*time.Second {
		t.Fatalf("stream did not end on shutdown: %v", err)
	}
}
