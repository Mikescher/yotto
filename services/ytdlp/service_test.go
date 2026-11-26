package ytdlp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/jobs"
	"yotto/services/live"
	"yotto/services/settings"
)

func cookieLine(domain, name string, exp int64) string {
	return fmt.Sprintf("%s\tTRUE\t/\tTRUE\t%d\t%s\tsecret-value", domain, exp, name)
}

func TestParseCookies(t *testing.T) {
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	soon := now.Add(5 * 24 * time.Hour).Unix()
	later := now.Add(300 * 24 * time.Hour).Unix()
	file := strings.Join([]string{
		"# Netscape HTTP Cookie File",
		"# comment",
		"",
		cookieLine(".youtube.com", "SID", later),
		"#HttpOnly_" + cookieLine(".youtube.com", "__Secure-3PSID", soon),
		cookieLine(".youtube.com", "PREF", soon-1000),
		cookieLine(".google.com", "SID", soon-5000),
		cookieLine(".youtube.com", "YSC", 0),
		"garbage line",
	}, "\r\n")
	info, err := ParseCookies([]byte(file))
	if err != nil {
		t.Fatal(err)
	}
	if !info.HasHeader || info.Total != 5 || info.YouTube != 4 || len(info.Auth) != 2 || info.Invalid != 1 {
		t.Fatalf("%+v", info)
	}
	if info.ExpiresAt == nil || info.ExpiresAt.Unix() != soon {
		t.Fatalf("expires %v", info.ExpiresAt)
	}
	if st := info.State(now); st != CookiesExpiring {
		t.Fatalf("state %s", st)
	}
	if st := info.State(now.Add(6 * 24 * time.Hour)); st != CookiesExpired {
		t.Fatalf("state %s", st)
	}
	if st := info.State(now.Add(-30 * 24 * time.Hour)); st != CookiesOK {
		t.Fatalf("state %s", st)
	}

	noLogin, err := ParseCookies([]byte(cookieLine(".youtube.com", "PREF", later)))
	if err != nil || noLogin.State(now) != CookiesNoLogin || noLogin.HasHeader {
		t.Fatalf("%+v %v", noLogin, err)
	}
	if _, err := ParseCookies([]byte("not a cookie file\n")); err == nil {
		t.Fatal("garbage accepted")
	}
}

// releaseFake serves /latest, /download/<v>/yt-dlp and SHA2-256SUMS; the "binary" is a shell script printing its version.
type releaseFake struct {
	srv     *httptest.Server
	version atomic.Value
	badSum  atomic.Bool
	hits    atomic.Int32
}

func script(v string) string {
	return "#!/bin/sh\necho " + v + "\n"
}

func newReleaseFake(t *testing.T, version string) *releaseFake {
	f := &releaseFake{}
	f.version.Store(version)
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		v := f.version.Load().(string)
		body := script(v)
		sum := sha256.Sum256([]byte(body))
		switch r.URL.Path {
		case "/releases/latest":
			http.Redirect(w, r, "/releases/tag/"+v, http.StatusFound)
		case "/releases/download/" + v + "/yt-dlp":
			_, _ = w.Write([]byte(body))
		case "/releases/download/" + v + "/SHA2-256SUMS":
			h := hex.EncodeToString(sum[:])
			if f.badSum.Load() {
				h = strings.Repeat("0", 64)
			}
			_, _ = fmt.Fprintf(w, "%s  yt-dlp.exe\n%s  yt-dlp\n", strings.Repeat("a", 64), h)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

type harness struct {
	t    *testing.T
	ctx  context.Context
	db   *db.Database
	jobs *jobs.Service
	svc  *Service
	dir  string
}

func newHarness(t *testing.T, releaseBase string) *harness {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	d, err := db.Open(ctx, filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	ev := events.New(d, nil)
	j := jobs.New(d, ev, live.New(), jobs.Config{LogDir: t.TempDir()})
	h := &harness{t: t, ctx: ctx, db: d, jobs: j, dir: dir}
	h.svc = New(d, ev, j, settings.New(d, ev), Config{DataDir: dir, ReleaseBase: releaseBase})
	if err := h.svc.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if err := j.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		j.Stop()
		_ = d.Close()
	})
	return h
}

func (h *harness) update(force bool) models.Job {
	h.t.Helper()
	j, err := h.svc.EnqueueUpdate(h.ctx, force, jobs.Options{})
	if err != nil {
		h.t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		res, err := h.db.GetJob(h.ctx, j.ID)
		if err != nil {
			h.t.Fatal(err)
		}
		if res != nil && !res.Active() {
			return *res
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatal("update did not finish")
	return models.Job{}
}

func TestUpdateInstallsAndReplaces(t *testing.T) {
	fake := newReleaseFake(t, "2026.11.01")
	h := newHarness(t, fake.srv.URL+"/releases")
	bin := filepath.Join(h.dir, "bin", "yt-dlp")

	if h.svc.Installed() {
		t.Fatal("installed before update")
	}
	if j := h.update(false); j.State != models.JobStateOK {
		t.Fatalf("install: %s %v", j.State, j.Error)
	}
	if v := h.svc.Version(h.ctx); v.Version != "2026.11.01" {
		t.Fatalf("version %+v", v)
	}
	real1, err := h.svc.Binary()
	if err != nil || filepath.Base(real1) != "yt-dlp-2026.11.01" {
		t.Fatalf("binary %s %v", real1, err)
	}

	before := fake.hits.Load()
	if j := h.update(false); j.State != models.JobStateOK || j.Result == nil || !strings.Contains(*j.Result, "aktuell") {
		t.Fatalf("no-op update: %s %v", j.State, j.Result)
	}
	if n := fake.hits.Load() - before; n != 1 {
		t.Fatalf("no-op update made %d requests, want only /latest", n)
	}

	fake.version.Store("2026.11.20")
	if j := h.update(false); j.State != models.JobStateOK {
		t.Fatalf("update: %s %v", j.State, j.Error)
	}
	if v := h.svc.Version(h.ctx); v.Version != "2026.11.20" {
		t.Fatalf("version after update %+v", v)
	}
	if _, err := os.Stat(real1); err != nil {
		t.Fatal("previous version removed while a download may still run it")
	}
	release := h.svc.UseBinary(real1)
	fake.version.Store("2026.11.25")
	h.update(false)
	if _, err := os.Stat(real1); err != nil {
		t.Fatal("version in use removed")
	}
	release()
	fake.version.Store("2026.11.26")
	h.update(false)
	if _, err := os.Stat(real1); !os.IsNotExist(err) {
		t.Fatal("version before the previous one kept")
	}
	if fi, err := os.Lstat(bin); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("binary is not a symlink: %v", err)
	}

	st, err := h.svc.Status(h.ctx)
	if err != nil || st.State.Version != "2026.11.26" || st.State.Latest != "2026.11.26" || st.State.Error != "" || st.State.InstalledAt == nil {
		t.Fatalf("%+v %v", st.State, err)
	}
	evs, err := h.db.ListEvents(h.ctx, db.EventFilter{Types: []models.EventType{models.EventYtdlpUpdated}}, 10, 0)
	if err != nil || len(evs) != 4 {
		t.Fatalf("events %d %v", len(evs), err)
	}
}

func TestUpdateRejectsBadChecksum(t *testing.T) {
	fake := newReleaseFake(t, "2026.11.01")
	fake.badSum.Store(true)
	h := newHarness(t, fake.srv.URL+"/releases")
	j := h.update(false)
	if j.State != models.JobStateFailed || j.Error == nil || !strings.Contains(*j.Error, "Prüfsumme") {
		t.Fatalf("%s %v", j.State, j.Error)
	}
	if h.svc.Installed() {
		t.Fatal("installed despite bad checksum")
	}
	entries, _ := os.ReadDir(filepath.Join(h.dir, "bin"))
	if len(entries) != 0 {
		t.Fatalf("leftovers: %v", entries)
	}
	st, _ := h.svc.Status(h.ctx)
	if !strings.Contains(st.State.Error, "Prüfsumme") {
		t.Fatalf("state error %q", st.State.Error)
	}
}

func TestPresetsSeedAndUsage(t *testing.T) {
	h := newHarness(t, "http://127.0.0.1:1/releases")
	rows, err := h.svc.Presets(h.ctx)
	if err != nil || len(rows) != 3 {
		t.Fatalf("%d presets, %v", len(rows), err)
	}
	mp3 := rows[1]
	if mp3.Name != "mp3" {
		t.Fatalf("order %s", mp3.Name)
	}
	if err := h.svc.DeletePreset(h.ctx, mp3.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.Init(h.ctx); err != nil {
		t.Fatal(err)
	}
	if rows, _ := h.svc.Presets(h.ctx); len(rows) != 2 {
		t.Fatal("deleted default preset came back")
	}

	if _, err := h.svc.CreatePreset(h.ctx, PresetInput{Name: "mkv-best", Args: "-x"}, nil); err == nil {
		t.Fatal("duplicate name accepted")
	}
	if _, err := h.svc.CreatePreset(h.ctx, PresetInput{Name: "bad", Args: "--cookies x"}, nil); err == nil {
		t.Fatal("managed option accepted")
	}
	p, err := h.svc.CreatePreset(h.ctx, PresetInput{Name: "opus", Args: "-x --audio-format opus"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	pl := models.Playlist{ID: models.NewPlaylistID(), Name: "Musik", Enabled: true, CreatedAt: now, UpdatedAt: now}
	if err := h.db.CreatePlaylist(h.ctx, pl, nil); err != nil {
		t.Fatal(err)
	}
	task := models.DownloadTask{ID: models.NewDownloadTaskID(), Name: "Audio", Enabled: true, PresetID: p.ID, OutputTemplate: "%(title)s.%(ext)s",
		TargetPath: "/dl", ArchivePath: "/dl/a.archive", CreatedAt: now, UpdatedAt: now}
	if err := h.db.SavePlaylistDownload(h.ctx, models.NewPlaylistDownload(pl.ID), []models.DownloadTask{task}); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.DeletePreset(h.ctx, p.ID, nil); err == nil || !strings.Contains(err.Error(), "Musik · Audio") {
		t.Fatalf("delete of used preset: %v", err)
	}
	changed, err := h.svc.UpdatePreset(h.ctx, p.ID, PresetInput{Name: "opus", Args: "-x --audio-format opus"}, nil)
	if err != nil || changed {
		t.Fatalf("unchanged update: %v %v", changed, err)
	}
}

func TestCookiesStoredPrivately(t *testing.T) {
	h := newHarness(t, "http://127.0.0.1:1/releases")
	if h.svc.Cookies() != nil || h.svc.CookiesFile() != "" {
		t.Fatal("cookies before upload")
	}
	exp := time.Now().Add(100 * 24 * time.Hour).Unix()
	data := "# Netscape HTTP Cookie File\n" + cookieLine(".youtube.com", "LOGIN_INFO", exp) + "\n"
	if _, err := h.svc.SaveCookies(h.ctx, []byte(data), nil); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(h.svc.CookiesPath())
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v %v", fi.Mode(), err)
	}
	st := h.svc.Cookies()
	if st == nil || st.State != CookiesOK || st.Info.ExpiresAt.Unix() != exp {
		t.Fatalf("%+v", st)
	}
	evs, err := h.db.ListEvents(h.ctx, db.EventFilter{Types: []models.EventType{models.EventYtdlpCookies}}, 10, 0)
	if err != nil || len(evs) != 1 || strings.Contains(evs[0].Text+fmt.Sprint(evs[0].Details), "secret-value") {
		t.Fatalf("events %+v %v", evs, err)
	}
	if _, err := h.svc.SaveCookies(h.ctx, []byte("nope"), nil); err == nil {
		t.Fatal("invalid file accepted")
	}
	if err := h.svc.DeleteCookies(h.ctx, nil); err != nil || h.svc.Cookies() != nil {
		t.Fatalf("delete: %v", err)
	}
}

func TestSaveSettingsHidesProxy(t *testing.T) {
	h := newHarness(t, "http://127.0.0.1:1/releases")
	changed, err := h.svc.SaveSettings(h.ctx, SettingsInput{RateLimit: "1M", SleepRequests: "2", SleepInterval: "5", Proxy: "socks5://user:hunter2@h:1"}, nil)
	if err != nil || len(changed) != 2 {
		t.Fatalf("%v %v", changed, err)
	}
	s, _ := h.svc.Settings(h.ctx)
	if s.Proxy != "socks5://user:hunter2@h:1" || s.RateLimit != "1M" {
		t.Fatalf("%+v", s)
	}
	changed, err = h.svc.SaveSettings(h.ctx, SettingsInput{RateLimit: "1M", SleepRequests: "2", SleepInterval: "5"}, nil)
	if err != nil || len(changed) != 0 {
		t.Fatalf("empty proxy field changed something: %v %v", changed, err)
	}
	evs, err := h.db.ListEvents(h.ctx, db.EventFilter{Types: []models.EventType{models.EventSettingChanged}}, 10, 0)
	if err != nil || len(evs) != 2 {
		t.Fatalf("events %d %v", len(evs), err)
	}
	for _, e := range evs {
		if strings.Contains(e.Text+fmt.Sprint(e.Details), "hunter2") {
			t.Fatalf("proxy leaked: %s", e.Text)
		}
	}
}

func TestRelativeDataDirResolvesBinary(t *testing.T) {
	h := newHarness(t, "http://127.0.0.1:1/releases")
	s := New(h.db, nil, jobs.New(h.db, nil, live.New(), jobs.Config{}), nil, Config{DataDir: "rel/data"})
	if !filepath.IsAbs(s.conf.Binary) || !strings.HasSuffix(s.conf.Binary, "rel/data/bin/yt-dlp") {
		t.Fatalf("binary %q", s.conf.Binary)
	}
}
