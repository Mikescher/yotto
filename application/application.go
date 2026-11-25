package application

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"os"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/auth"
	"yotto/services/events"
	"yotto/services/library"
	"yotto/services/playlists"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

type Application struct {
	Conf yotto.Config

	DB        *db.Database
	Events    *events.Service
	Auth      *auth.Service
	Playlists *playlists.Service
	Library   *library.Service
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

	ev := events.New(database)

	stopping, beginStop := context.WithCancel(context.Background())

	app := &Application{
		stopping:    stopping,
		beginStopFn: beginStop,
		Conf:        conf,
		DB:          database,
		Events:      ev,
		Auth:        auth.New(database, ev),
		Playlists:   playlists.New(database, ev),
		Library:     library.New(database, ev),
	}

	if err := app.initSettings(ctx); err != nil {
		beginStop()
		_ = database.Close()
		return nil, err
	}

	return app, nil
}

func (a *Application) initSettings(ctx context.Context) error {
	secret, err := a.DB.InitSetting(ctx, models.SettingHMACSecret, randomSecret())
	if err != nil {
		return err
	}
	a.hmacSecret, err = base64.RawStdEncoding.DecodeString(secret)
	if err != nil || len(a.hmacSecret) < 32 {
		return exerr.New(yotto.ErrConfig, "invalid hmac secret in settings").Build()
	}
	a.MediaURLs = auth.NewMediaSigner(a.hmacSecret)

	if _, err := a.DB.InitSetting(ctx, models.SettingDryRun, "false"); err != nil {
		return err
	}

	if _, err := a.DB.InitSetting(ctx, models.SettingLibraryScanInterval, "360"); err != nil {
		return err
	}

	return nil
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

// StartBackground starts the background work: library scans now and periodically.
func (a *Application) StartBackground(ctx context.Context) {
	a.Library.Start(ctx)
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
	a.Library.Stop()
	return a.DB.Close()
}

func randomSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawStdEncoding.EncodeToString(b)
}
