package application

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"os"
	"strconv"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/apisync"
	"yotto/services/auth"
	"yotto/services/connections"
	"yotto/services/dedup"
	"yotto/services/download"
	"yotto/services/events"
	"yotto/services/jobs"
	"yotto/services/library"
	"yotto/services/live"
	"yotto/services/media"
	"yotto/services/notify"
	"yotto/services/ordersync"
	"yotto/services/overview"
	"yotto/services/playlists"
	"yotto/services/settings"
	"yotto/services/thumbexport"
	"yotto/services/ytdlp"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

type Application struct {
	Conf yotto.Config

	DB        *db.Database
	Events    *events.Service
	Live      *live.Broker
	Jobs      *jobs.Service
	Settings  *settings.Service
	Auth      *auth.Service
	Playlists *playlists.Service
	Library   *library.Service
	Media     *media.Service
	Order     *ordersync.Service
	Conns     *connections.Service
	Notify    *notify.Service
	APISync   *apisync.Service
	Ytdlp     *ytdlp.Service
	Download  *download.Service
	Dedup     *dedup.Service
	ThumbExp  *thumbexport.Service
	Overview  *overview.Service
	MediaURLs *auth.MediaSigner

	hmacSecret []byte

	stopping    context.Context
	beginStopFn context.CancelFunc
}

// New creates the data directories, opens and migrates the database and wires the services.
func New(ctx context.Context, conf yotto.Config) (*Application, error) {
	for _, dir := range []string{conf.DataDir, conf.CacheDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, exerr.Wrap(err, "failed to create directory").WithType(yotto.ErrFilesystem).Str("dir", dir).Build()
		}
	}

	database, err := db.Open(ctx, conf.DBPath())
	if err != nil {
		return nil, err
	}

	lb := live.New()
	ev := events.New(database, lb)

	stopping, beginStop := context.WithCancel(context.Background())

	app := &Application{
		stopping:    stopping,
		beginStopFn: beginStop,
		Conf:        conf,
		DB:          database,
		Events:      ev,
		Live:        lb,
		Settings:    settings.New(database, ev),
		Auth:        auth.New(database, ev),
		Playlists:   playlists.New(database, ev),
	}
	app.Jobs = jobs.New(database, ev, app.Live, jobs.Config{
		LogDir: conf.JobLogDir(),
		DryRun: app.DryRun,
	})
	app.Conns = connections.New(database, ev, connections.Config{DataDir: conf.DataDir, Live: lb, Stopping: stopping})
	app.Notify = notify.New(database, ev, app.Jobs, app.Conns, notify.Config{})
	app.Library = library.New(database, ev, app.Jobs)
	app.Media = media.New(database, app.Jobs, media.Config{CacheDir: conf.CacheDir, TmpDir: conf.TmpDir(), Live: app.Live})
	app.Library.AfterChanges = app.Media.AfterScan
	app.Media.StartHLS(stopping)
	app.Order = ordersync.New(database, ev, app.Jobs, app.Conns, conf.DataDir)
	app.Conns.RegisterUsage(app.Order.Usages)
	app.Library.AfterScan = app.Order.AfterScan
	app.APISync = apisync.New(database, ev, app.Jobs, app.Conns, app.Notify, app.Order)
	app.Ytdlp = ytdlp.New(database, ev, app.Jobs, app.Settings, ytdlp.Config{DataDir: conf.DataDir})
	app.Download = download.New(database, ev, app.Jobs, app.Conns, app.Ytdlp, app.Notify, app.Library, download.Config{TmpDir: conf.TmpDir(), ReservedDirs: []string{conf.DataDir, conf.CacheDir}})
	app.Dedup = dedup.New(database, ev, app.Jobs, app.Conns, app.Notify, app.Download)
	app.ThumbExp = thumbexport.New(database, app.Jobs, app.Conns, app.Library, thumbexport.Config{TmpDir: conf.TmpDir(), CacheDir: conf.CacheDir,
		ReservedDirs: []string{conf.DataDir, conf.CacheDir}})
	app.Media.AfterThumbs = app.ThumbExp.AfterThumbs
	app.Playlists.Schedules = app.Jobs
	app.Playlists.ReservedDirs = []string{conf.DataDir, conf.CacheDir}
	app.Overview = overview.New(database, app.Jobs, conf)
	app.Overview.RegisterModule(app.Library.HealthModule())
	app.Overview.RegisterModule(app.Media.HealthModule())
	app.Overview.RegisterModule(app.Order.HealthModule())
	app.Overview.RegisterModule(app.APISync.HealthModule())
	app.Overview.RegisterModule(app.Download.HealthModule())
	app.Overview.RegisterModule(app.ThumbExp.HealthModule())
	app.Overview.RegisterProblemSource(app.Notify.Problems)
	app.Overview.RegisterProblemSource(app.ytdlpProblems)
	app.Overview.RegisterTool("yt-dlp", toolFunc(app.Ytdlp.Version))
	app.Overview.RegisterTool("deno", toolFunc(app.Ytdlp.DenoVersion))
	if conf.IsLocalNamespace() {
		app.Jobs.RegisterDevJobs()
	}
	app.registerSettings()

	if err := app.initSettings(ctx); err != nil {
		beginStop()
		_ = database.Close()
		return nil, err
	}

	return app, nil
}

func (a *Application) initSettings(ctx context.Context) error {
	if err := a.Order.MigrateRepoSettings(ctx); err != nil {
		return err
	}
	secret, err := a.DB.InitSetting(ctx, models.SettingHMACSecret, randomSecret())
	if err != nil {
		return err
	}
	a.hmacSecret, err = base64.RawStdEncoding.DecodeString(secret)
	if err != nil || len(a.hmacSecret) < 32 {
		return exerr.New(yotto.ErrConfig, "invalid hmac secret in settings").Build()
	}
	a.MediaURLs = auth.NewMediaSigner(a.hmacSecret)

	if err := a.Settings.Init(ctx); err != nil {
		return err
	}
	if err := a.Ytdlp.Init(ctx); err != nil {
		return err
	}
	return a.Jobs.PersistSchedules(ctx)
}

const (
	SectionGeneral     = "Allgemein"
	SectionJobs        = "Jobs"
	SectionParallelism = "Parallelität"
	SectionTranscode   = "Transcode"
	SectionOrder       = "Order-Repository"
	SectionNotify      = "Benachrichtigungen"
)

func (a *Application) registerSettings() {
	a.Settings.Register(settings.Field{
		Key:     models.SettingDryRun,
		Section: SectionGeneral,
		Label:   "Dry-Run",
		Hint:    "Jobs laufen, aber nichts wird hochgeladen, committet oder gesendet.",
		Kind:    settings.KindBool,
		Default: "false",
	})
	a.Settings.Register(settings.Field{
		Key:     models.SettingJobRetentionDays,
		Section: SectionJobs,
		Label:   "Aufbewahrung",
		Hint:    "Beendete Jobs und ihre Logs werden danach gelöscht; das Änderungslog bleibt.",
		Kind:    settings.KindInt,
		Default: strconv.Itoa(jobs.DefaultJobRetentionDays),
		Min:     1,
		Max:     3650,
		Unit:    "Tage",
	})
	a.Settings.Register(settings.Field{
		Key:     models.SettingJobLogLimitMB,
		Section: SectionJobs,
		Label:   "Job-Logs gesamt",
		Hint:    "Liegen die Logs darüber, löscht „Alte Jobs löschen“ (täglich) die ältesten Logs beendeter Jobs; ein einzelnes Log endet bei 20 MB.",
		Kind:    settings.KindInt,
		Default: strconv.Itoa(jobs.DefaultJobLogLimitMB),
		Min:     50,
		Max:     1_000_000,
		Unit:    "MB",
	})
	a.Media.RegisterSettings(a.Settings, SectionTranscode)
	a.Notify.RegisterSettings(a.Settings, SectionNotify)
	a.Order.RegisterSettings(a.Settings, SectionOrder)
	for _, p := range a.Jobs.Pools() {
		a.Settings.Register(settings.Field{
			Key:     models.SettingJobParallelism(p.Name),
			Section: SectionParallelism,
			Label:   p.Label,
			Kind:    settings.KindInt,
			Default: strconv.Itoa(p.DefaultParallelism),
			Min:     1,
			Max:     32,
			Unit:    "gleichzeitig",
			Apply: func(ctx context.Context, v string) error {
				n, _ := strconv.Atoi(v)
				return a.Jobs.SetParallelism(ctx, p.Name, n)
			},
		})
	}
}

// HMACSecret is the server secret for signatures.
func (a *Application) HMACSecret() []byte {
	return a.hmacSecret
}

func (a *Application) DryRun(ctx context.Context) (bool, error) {
	if a.Conf.ForceDryRun {
		return true, nil
	}
	v, _, err := a.DB.GetSetting(ctx, models.SettingDryRun)
	if err != nil {
		return false, err
	}
	return v == "true", nil
}

// StartBackground starts job queue and scheduler and queues the startup scan of all libraries.
func (a *Application) StartBackground(ctx context.Context) error {
	a.Download.CleanTmp()
	if err := a.Jobs.Start(ctx); err != nil {
		return err
	}
	a.Overview.WarmUp(a.stopping)
	a.Notify.Start(a.stopping)
	a.Media.RefreshCacheFigures()
	if err := a.Media.CleanupOldLayout(ctx); err != nil {
		return err
	}
	if err := a.Ytdlp.EnsureInstalled(ctx); err != nil {
		return err
	}
	return a.Library.EnqueueStartupScan(ctx)
}

// Stopping is cancelled once the server starts shutting down; open media streams end on it.
func (a *Application) Stopping() context.Context {
	return a.stopping
}

// BeginStop cancels Stopping; call it before shutting down the HTTP server.
func (a *Application) BeginStop() {
	a.beginStopFn()
}

func (a *Application) Stop() error {
	a.beginStopFn()
	a.Media.WaitHLSStopped(5 * time.Second)
	a.Jobs.Stop()
	return a.DB.Close()
}

func randomSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawStdEncoding.EncodeToString(b)
}
