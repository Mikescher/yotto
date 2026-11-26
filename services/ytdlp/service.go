// Package ytdlp keeps yt-dlp installed and up to date, holds the presets and the global options of the yt-dlp page
// (rate limit, sleep, proxy, cookie file) and builds the command lines of download tasks.
package ytdlp

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/jobs"
	"yotto/services/settings"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const (
	PoolYtdlp     = "ytdlp"
	TypeUpdate    = "ytdlp.update"
	UpdateCron    = "15 5 * * *"
	cookiesMaxLen = 2 << 20
)

type Config struct {
	DataDir string
	// Binary is the stable path of yt-dlp (a symlink to the versioned file); default <DataDir>/bin/yt-dlp.
	Binary string
	// ReleaseBase defaults to DefaultReleaseBase; tests point it at a fake.
	ReleaseBase string
	HTTPClient  *http.Client
}

type Service struct {
	db       *db.Database
	events   *events.Service
	jobs     *jobs.Service
	settings *settings.Service
	conf     Config
	http     *http.Client
	now      func() time.Time

	versions *versionCache

	inUseMu sync.Mutex
	inUse   map[string]int

	updateJob *jobs.Type[UpdateParams]
}

func New(d *db.Database, ev *events.Service, j *jobs.Service, set *settings.Service, conf Config) *Service {
	if conf.Binary == "" {
		conf.Binary = filepath.Join(conf.DataDir, "bin", "yt-dlp")
	}
	// processes run with their own working directory: relative paths would resolve against it
	if abs, err := filepath.Abs(conf.Binary); err == nil {
		conf.Binary = abs
	}
	if abs, err := filepath.Abs(conf.DataDir); err == nil {
		conf.DataDir = abs
	}
	if conf.ReleaseBase == "" {
		conf.ReleaseBase = DefaultReleaseBase
	}
	conf.ReleaseBase = strings.TrimRight(conf.ReleaseBase, "/")
	cl := conf.HTTPClient
	if cl == nil {
		cl = &http.Client{Timeout: httpTimeout}
	}
	s := &Service{db: d, events: ev, jobs: j, settings: set, conf: conf, http: cl, now: time.Now, versions: newVersionCache(conf.DataDir)}
	s.registerJobs(j)
	return s
}

func (s *Service) registerJobs(j *jobs.Service) {
	j.RegisterPool(jobs.Pool{Name: PoolYtdlp, Label: "yt-dlp-Update", DefaultParallelism: 1})
	s.updateJob = jobs.Register(j, jobs.Definition[UpdateParams]{
		Type:  TypeUpdate,
		Label: "yt-dlp-Update",
		Pool:  PoolYtdlp,
		Describe: func(ctx context.Context, p UpdateParams) (jobs.Meta, error) {
			return jobs.Meta{Key: TypeUpdate, Title: "yt-dlp aktualisieren"}, nil
		},
		Run:          s.runUpdate,
		ManualStart:  true,
		ReportStatus: true,
	})
	j.DeclareSchedule(TypeUpdate, TypeUpdate, UpdateParams{}, UpdateCron, nil)
}

func (s *Service) EnqueueUpdate(ctx context.Context, force bool, o jobs.Options) (models.Job, error) {
	j, _, err := s.updateJob.Enqueue(ctx, UpdateParams{Force: force}, o)
	return j, err
}

// EnsureInstalled queues an installation when the binary is missing (server start).
func (s *Service) EnsureInstalled(ctx context.Context) error {
	if s.Installed() {
		return nil
	}
	_, err := s.EnqueueUpdate(ctx, false, jobs.Options{Trigger: models.JobTriggerStartup})
	return err
}

// Init stores the defaults of the global options and creates the default presets once.
func (s *Service) Init(ctx context.Context) error {
	defaults := map[models.SettingKey]string{
		models.SettingYtdlpGlobalArgs:       "",
		models.SettingYtdlpRateLimit:        "500K",
		models.SettingYtdlpSleepRequests:    "2",
		models.SettingYtdlpSleepInterval:    "5",
		models.SettingYtdlpMaxSleepInterval: "",
		models.SettingYtdlpProxy:            "",
	}
	for k, v := range defaults {
		if _, err := s.db.InitSetting(ctx, k, v); err != nil {
			return err
		}
	}
	return s.seedPresets(ctx)
}

// ---- global options ----

func (s *Service) setting(ctx context.Context, k models.SettingKey) (string, error) {
	v, _, err := s.db.GetSetting(ctx, k)
	return v, err
}

// Settings returns the global options including the proxy secret.
func (s *Service) Settings(ctx context.Context) (Settings, error) {
	var res Settings
	for k, dst := range map[models.SettingKey]*string{
		models.SettingYtdlpGlobalArgs:       &res.GlobalArgs,
		models.SettingYtdlpRateLimit:        &res.RateLimit,
		models.SettingYtdlpSleepRequests:    &res.SleepRequests,
		models.SettingYtdlpSleepInterval:    &res.SleepInterval,
		models.SettingYtdlpMaxSleepInterval: &res.MaxSleepInterval,
		models.SettingYtdlpProxy:            &res.Proxy,
	} {
		v, err := s.setting(ctx, k)
		if err != nil {
			return Settings{}, err
		}
		*dst = v
	}
	return res, nil
}

// SettingsInput is the form of the global options; an empty Proxy keeps the stored one unless ProxyClear.
type SettingsInput struct {
	GlobalArgs       string
	RateLimit        string
	SleepRequests    string
	SleepInterval    string
	MaxSleepInterval string
	Proxy            string
	ProxyClear       bool
}

var (
	rexRate    = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?[KMGTkmgt]?$`)
	rexSeconds = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
)

func validateProxy(v string) error {
	u, err := url.Parse(v)
	if err != nil || u.Host == "" {
		return validationErr("Proxy: erwartet wird eine URL wie socks5://host:port oder http://user:pass@host:port.")
	}
	switch u.Scheme {
	case "http", "https", "socks4", "socks4a", "socks5", "socks5h":
		return nil
	}
	return validationErr("Proxy: Schema http, https, socks4, socks4a, socks5 oder socks5h erwartet.")
}

// NormalizeSettings validates the input against the stored proxy and returns the values to store.
func NormalizeSettings(in SettingsInput, storedProxy string) (Settings, error) {
	out := Settings{
		GlobalArgs:       strings.TrimSpace(strings.ReplaceAll(in.GlobalArgs, "\r\n", "\n")),
		RateLimit:        strings.TrimSpace(in.RateLimit),
		SleepRequests:    strings.TrimSpace(in.SleepRequests),
		SleepInterval:    strings.TrimSpace(in.SleepInterval),
		MaxSleepInterval: strings.TrimSpace(in.MaxSleepInterval),
		Proxy:            storedProxy,
	}
	if _, err := ValidateUserArgs(out.GlobalArgs); err != nil {
		return Settings{}, validationErr("Globale Argumente: " + exerr.FromError(err).Message)
	}
	if out.RateLimit != "" && !rexRate.MatchString(out.RateLimit) {
		return Settings{}, validationErr("Rate-Limit: Zahl mit optionaler Einheit K, M oder G (Bytes pro Sekunde), z. B. 500K.")
	}
	for _, f := range []struct{ label, v string }{
		{"Sleep zwischen Requests", out.SleepRequests}, {"Sleep vor Downloads", out.SleepInterval}, {"Maximaler Sleep", out.MaxSleepInterval},
	} {
		if f.v != "" && !rexSeconds.MatchString(f.v) {
			return Settings{}, validationErr(f.label + ": Sekunden als Zahl, z. B. 5 oder 1.5.")
		}
	}
	if out.MaxSleepInterval != "" {
		if out.SleepInterval == "" {
			return Settings{}, validationErr("Maximaler Sleep braucht „Sleep vor Downloads“ als Minimum.")
		}
		lo, _ := strconv.ParseFloat(out.SleepInterval, 64)
		hi, _ := strconv.ParseFloat(out.MaxSleepInterval, 64)
		if hi < lo {
			return Settings{}, validationErr("Maximaler Sleep muss mindestens so groß wie „Sleep vor Downloads“ sein.")
		}
	}
	switch p := strings.TrimSpace(in.Proxy); {
	case in.ProxyClear:
		out.Proxy = ""
	case p != "":
		if err := validateProxy(p); err != nil {
			return Settings{}, err
		}
		out.Proxy = p
	}
	return out, nil
}

// SaveSettings stores the changed global options and writes one change event each (the proxy only as set/empty).
func (s *Service) SaveSettings(ctx context.Context, in SettingsInput, actor *models.AccountID) ([]string, error) {
	cur, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	next, err := NormalizeSettings(in, cur.Proxy)
	if err != nil {
		return nil, err
	}
	secret := func(v string) string {
		if v == "" {
			return ""
		}
		return "(set)"
	}
	fields := []struct {
		key      models.SettingKey
		label    string
		old, new string
		shownOld string
		shownNew string
	}{
		{models.SettingYtdlpGlobalArgs, "yt-dlp: Globale Argumente", cur.GlobalArgs, next.GlobalArgs, cur.GlobalArgs, next.GlobalArgs},
		{models.SettingYtdlpRateLimit, "yt-dlp: Rate-Limit", cur.RateLimit, next.RateLimit, cur.RateLimit, next.RateLimit},
		{models.SettingYtdlpSleepRequests, "yt-dlp: Sleep zwischen Requests", cur.SleepRequests, next.SleepRequests, cur.SleepRequests, next.SleepRequests},
		{models.SettingYtdlpSleepInterval, "yt-dlp: Sleep vor Downloads", cur.SleepInterval, next.SleepInterval, cur.SleepInterval, next.SleepInterval},
		{models.SettingYtdlpMaxSleepInterval, "yt-dlp: Maximaler Sleep", cur.MaxSleepInterval, next.MaxSleepInterval, cur.MaxSleepInterval, next.MaxSleepInterval},
		{models.SettingYtdlpProxy, "yt-dlp: Proxy", cur.Proxy, next.Proxy, secret(cur.Proxy), secret(next.Proxy)},
	}
	wctx := context.WithoutCancel(ctx)
	var changed []string
	for _, f := range fields {
		if f.old == f.new {
			continue
		}
		if err := s.db.SetSetting(wctx, f.key, f.new); err != nil {
			return changed, err
		}
		shownNew := f.shownNew
		if f.key == models.SettingYtdlpProxy && f.old != "" && f.new != "" {
			shownNew = "(changed)"
		}
		if err := s.settings.WriteChangeEvent(wctx, settings.Change{Key: string(f.key), Label: f.label, Old: f.shownOld, New: shownNew}, actor); err != nil {
			return changed, err
		}
		changed = append(changed, string(f.key))
	}
	return changed, nil
}

// ---- cookies ----

// CookiesPath is where the uploaded cookie file lives (0600, never served).
func (s *Service) CookiesPath() string {
	return filepath.Join(s.conf.DataDir, "ytdlp", "cookies.txt")
}

type CookieStatus struct {
	Info       CookieInfo
	State      CookieState
	UploadedAt time.Time
	Size       int64
	// Error is set when the stored file cannot be read or parsed.
	Error string
}

// Cookies describes the stored cookie file; nil if there is none.
func (s *Service) Cookies() *CookieStatus {
	p := s.CookiesPath()
	fi, err := os.Stat(p)
	if err != nil {
		return nil
	}
	st := &CookieStatus{UploadedAt: fi.ModTime(), Size: fi.Size()}
	data, err := os.ReadFile(p)
	if err != nil {
		st.Error = "Datei nicht lesbar"
		st.State = CookiesNoLogin
		return st
	}
	info, err := ParseCookies(data)
	if err != nil {
		st.Error = exerr.FromError(err).Message
	}
	st.Info = info
	st.State = info.State(s.now())
	return st
}

// CookiesFile is the path to pass to yt-dlp, "" when no file was uploaded.
func (s *Service) CookiesFile() string {
	if _, err := os.Stat(s.CookiesPath()); err != nil {
		return ""
	}
	return s.CookiesPath()
}

// SaveCookies validates and stores an uploaded cookie file.
func (s *Service) SaveCookies(ctx context.Context, data []byte, actor *models.AccountID) (CookieInfo, error) {
	if len(data) > cookiesMaxLen {
		return CookieInfo{}, validationErr("Cookie-Datei ist größer als 2 MB.")
	}
	info, err := ParseCookies(data)
	if err != nil {
		return info, err
	}
	p := s.CookiesPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return info, exerr.Wrap(err, "failed to create cookie directory").WithType(yotto.ErrFilesystem).Build()
	}
	if err := os.Chmod(filepath.Dir(p), 0o700); err != nil {
		return info, exerr.Wrap(err, "failed to chmod cookie directory").WithType(yotto.ErrFilesystem).Build()
	}
	tmp := p + ".upload"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return info, exerr.Wrap(err, "failed to write cookie file").WithType(yotto.ErrFilesystem).Build()
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return info, exerr.Wrap(err, "failed to chmod cookie file").WithType(yotto.ErrFilesystem).Build()
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return info, exerr.Wrap(err, "failed to store cookie file").WithType(yotto.ErrFilesystem).Build()
	}
	details := map[string]any{"cookies": info.Total, "youtube": info.YouTube, "login_cookies": len(info.Auth)}
	text := "yt-dlp cookie file uploaded: " + strconv.Itoa(info.Total) + " cookies"
	if info.ExpiresAt != nil {
		details["expires"] = info.ExpiresAt.Format(time.RFC3339)
		text += ", login expires " + info.ExpiresAt.Format(time.DateOnly)
	}
	return info, s.events.Write(context.WithoutCancel(ctx), events.Entry{Type: models.EventYtdlpCookies, Text: text, AccountID: actor, Details: details})
}

func (s *Service) DeleteCookies(ctx context.Context, actor *models.AccountID) error {
	if err := os.Remove(s.CookiesPath()); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return exerr.Wrap(err, "failed to delete cookie file").WithType(yotto.ErrFilesystem).Build()
	}
	return s.events.Write(context.WithoutCancel(ctx), events.Entry{Type: models.EventYtdlpCookies, Text: "yt-dlp cookie file deleted", AccountID: actor})
}

// ---- status ----

// Status is what the yt-dlp page and the overview show.
type Status struct {
	Binary    string
	Installed bool
	Tool      ToolInfo
	Deno      ToolInfo
	State     State
	// Updating: an update job is queued or running.
	Updating bool
}

func (s *Service) Status(ctx context.Context) (Status, error) {
	st, err := s.loadState(ctx)
	if err != nil {
		return Status{}, err
	}
	active, err := s.jobs.ActiveKeys(ctx, TypeUpdate)
	if err != nil {
		return Status{}, err
	}
	_, updating := active[TypeUpdate]
	return Status{
		Binary:    s.conf.Binary,
		Installed: s.Installed(),
		Tool:      s.Version(ctx),
		Deno:      s.DenoVersion(ctx),
		State:     st,
		Updating:  updating,
	}, nil
}

// ToolInfo is a probed version; Error is set when the program could not be run.
type ToolInfo struct {
	Version string
	Error   string
}

const versionTTL = 10 * time.Minute

type versionEntry struct {
	info    ToolInfo
	expires time.Time
}

type versionCache struct {
	dir     string
	mu      sync.Mutex
	entries map[string]versionEntry
}

func newVersionCache(dir string) *versionCache {
	return &versionCache{dir: dir, entries: map[string]versionEntry{}}
}

func (c *versionCache) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = map[string]versionEntry{}
}

func (c *versionCache) get(ctx context.Context, key string, probe func(ctx context.Context) ToolInfo) ToolInfo {
	c.mu.Lock()
	if e, ok := c.entries[key]; ok && time.Now().Before(e.expires) {
		c.mu.Unlock()
		return e.info
	}
	c.mu.Unlock()
	info := probe(ctx)
	if ctx.Err() != nil {
		return info
	}
	c.mu.Lock()
	c.entries[key] = versionEntry{info: info, expires: time.Now().Add(versionTTL)}
	c.mu.Unlock()
	return info
}

// Version probes the installed yt-dlp (cached; reset by an update).
func (s *Service) Version(ctx context.Context) ToolInfo {
	bin, err := filepath.EvalSymlinks(s.conf.Binary)
	if err != nil {
		return ToolInfo{Error: "nicht installiert"}
	}
	return s.versions.get(ctx, "yt-dlp:"+bin, func(ctx context.Context) ToolInfo {
		v, err := probeVersion(ctx, s.versions.dir, bin)
		if err != nil || v == "" {
			return ToolInfo{Error: "startet nicht"}
		}
		return ToolInfo{Version: v}
	})
}

// DenoVersion probes deno from PATH, the JavaScript runtime yt-dlp needs for YouTube.
func (s *Service) DenoVersion(ctx context.Context) ToolInfo {
	return s.versions.get(ctx, "deno", func(ctx context.Context) ToolInfo {
		v, err := probeVersion(ctx, s.versions.dir, "deno")
		if err != nil || v == "" {
			return ToolInfo{Error: "nicht gefunden"}
		}
		// "deno 2.9.8 (stable, release, x86_64-unknown-linux-gnu)"
		if f := strings.Fields(v); len(f) >= 2 && f[0] == "deno" {
			v = f[1]
		}
		return ToolInfo{Version: v}
	})
}
