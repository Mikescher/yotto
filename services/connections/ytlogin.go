package connections

import (
	"context"
	"errors"
	"time"

	"yotto"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/yttv"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"github.com/rs/zerolog/log"
)

// LiveYouTubeLogin is published when a login of a YouTube account ends, successfully or not.
const LiveYouTubeLogin = "connection.login"

// YouTubeLogin is a login waiting for the user to enter UserCode at URL, or a failed one (Error set).
type YouTubeLogin struct {
	UserCode  string
	URL       string
	ExpiresAt time.Time
	Error     string
}

type ytLogin struct {
	YouTubeLogin
	cancel context.CancelFunc
}

func (s *Service) tvClient() *yttv.Client {
	return yttv.New(yttv.Options{BaseURL: s.TVBaseURL, HTTPClient: s.conf.HTTPClient})
}

// YouTubeAccount reads playlists as the signed-in account of connection id.
func (s *Service) YouTubeAccount(ctx context.Context, id models.ConnectionID) (*yttv.Account, error) {
	cfg, c, err := Load[YouTubeAccountConfig](ctx, s, id, models.ConnectionTypeYouTubeAccount)
	if err != nil {
		return nil, err
	}
	return s.youtubeAccount(cfg, c)
}

func (s *Service) youtubeAccount(cfg YouTubeAccountConfig, c models.Connection) (*yttv.Account, error) {
	if cfg.RefreshToken == "" {
		return nil, exerr.New(yotto.ErrConfig, "Verbindung „"+c.Name+"“ ist nicht angemeldet.").Str("connection", string(c.ID)).Build()
	}
	return s.tvClient().Account(yttv.Identity{ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret}, cfg.RefreshToken), nil
}

// YouTubeLogin is the running or failed login of a connection.
func (s *Service) YouTubeLogin(id models.ConnectionID) (YouTubeLogin, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.logins[id]
	if !ok {
		return YouTubeLogin{}, false
	}
	return l.YouTubeLogin, true
}

// StartYouTubeLogin requests a code and waits in the background until the user has entered it; a login already
// waiting is replaced. The stored login stays valid until the new one succeeds.
func (s *Service) StartYouTubeLogin(ctx context.Context, id models.ConnectionID, actor *models.AccountID) error {
	c, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if c.Type != models.ConnectionTypeYouTubeAccount {
		return exerr.New(yotto.ErrValidation, "Nur YouTube-Konten haben eine Anmeldung.").Build()
	}
	cl := s.tvClient()
	ident, err := cl.Identity(ctx)
	if err != nil {
		return err
	}
	code, err := cl.RequestCode(ctx, ident)
	if err != nil {
		return err
	}

	base := s.conf.Stopping
	if base == nil {
		base = context.Background()
	}
	lctx, cancel := context.WithTimeout(base, code.ExpiresIn)
	l := &ytLogin{YouTubeLogin: YouTubeLogin{UserCode: code.UserCode, URL: code.URL, ExpiresAt: time.Now().Add(code.ExpiresIn)}, cancel: cancel}
	s.mu.Lock()
	if old := s.logins[id]; old != nil {
		old.cancel()
	}
	s.logins[id] = l
	s.mu.Unlock()

	go func() {
		defer cancel()
		s.finishLogin(lctx, id, l, s.awaitLogin(lctx, cl, ident, code, id, actor))
	}()
	return nil
}

func (s *Service) awaitLogin(ctx context.Context, cl *yttv.Client, ident yttv.Identity, code yttv.DeviceCode, id models.ConnectionID, actor *models.AccountID) error {
	wait := code.Interval
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		token, err := cl.RefreshToken(ctx, ident, code.Code)
		switch {
		case errors.Is(err, yttv.ErrPending):
		case errors.Is(err, yttv.ErrSlowDown):
			wait += 5 * time.Second
		case err != nil:
			return err
		default:
			return s.storeLogin(ctx, id, ident, token, actor)
		}
	}
}

func (s *Service) storeLogin(ctx context.Context, id models.ConnectionID, ident yttv.Identity, token string, actor *models.AccountID) error {
	c, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	raw, err := encode(map[string]string{"client_id": ident.ClientID, "client_secret": ident.ClientSecret, "refresh_token": token})
	if err != nil {
		return err
	}
	if err := s.db.UpdateConnectionConfig(ctx, id, c.Name, raw, time.Now()); err != nil {
		return err
	}
	if err := s.events.Write(ctx, events.Entry{
		Type:      models.EventConnectionLogin,
		Text:      "YouTube account signed in: " + c.Name,
		AccountID: actor,
		Details:   map[string]any{"id": c.ID, "name": c.Name},
	}); err != nil {
		return err
	}
	_, err = s.Test(ctx, id)
	return err
}

// finishLogin forgets a successful login and keeps a failed one with its error; a replaced one is already gone.
func (s *Service) finishLogin(ctx context.Context, id models.ConnectionID, l *ytLogin, err error) {
	s.mu.Lock()
	if s.logins[id] != l {
		s.mu.Unlock()
		return
	}
	switch {
	case err == nil:
		delete(s.logins, id)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		l.Error = "Der Code ist abgelaufen."
	default:
		l.Error = Explain(models.ConnectionTypeYouTubeAccount, err)
	}
	s.mu.Unlock()
	if err != nil {
		log.Warn().Err(err).Str("connection", string(id)).Msg("YouTube login failed")
	}
	if s.conf.Live != nil {
		s.conf.Live.Publish(LiveYouTubeLogin, map[string]any{"id": id})
	}
}

// keepStored copies the internal fields of a type, which no form sends, from the stored values.
func keepStored(spec TypeSpec, stored map[string]string, values map[string]string) {
	for _, k := range spec.Internal {
		if v := stored[k]; v != "" {
			values[k] = v
		}
	}
}
