package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/events"

	"git.blackforestbytes.com/BlackForestBytes/goext/cryptext"
	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/langext"
	"github.com/rs/zerolog/log"
)

const (
	SessionCookieName = "yotto_session"
	SessionLifetime   = 90 * 24 * time.Hour

	// last_seen_at / expires_at are only rewritten when older than this, so normal browsing does not write on every request
	sessionTouchInterval = 10 * time.Minute

	passwordLength = 16
)

type Service struct {
	db      *db.Database
	events  *events.Service
	limiter *LoginLimiter
	now     func() time.Time
}

func New(d *db.Database, ev *events.Service) *Service {
	return &Service{
		db:      d,
		events:  ev,
		limiter: NewLoginLimiter(15*time.Minute, 10, 100),
		now:     time.Now,
	}
}

// EnsureInitialAdmin creates the first admin account on an empty database.
// The generated password is returned (and logged) exactly once.
func (s *Service) EnsureInitialAdmin(ctx context.Context) (*models.Account, string, error) {
	n, err := s.db.CountAccounts(ctx)
	if err != nil {
		return nil, "", err
	}
	if n > 0 {
		return nil, "", nil
	}

	acc, pw, err := s.createAdmin(ctx, "admin")
	if err != nil {
		return nil, "", err
	}

	log.Warn().Str("account", acc.Name).Str("password", pw).Msg("Created initial admin account - this password is only shown once")

	return acc, pw, nil
}

func (s *Service) createAdmin(ctx context.Context, name string) (*models.Account, string, error) {
	pw, err := s.uniquePassword(ctx)
	if err != nil {
		return nil, "", err
	}

	acc := models.Account{
		ID:           models.NewAccountID(),
		Name:         name,
		Password:     pw,
		Role:         models.AccountRoleAdmin,
		AllPlaylists: true,
		CreatedAt:    s.now(),
	}
	if err := s.db.CreateAccount(ctx, acc); err != nil {
		return nil, "", err
	}

	if err := s.events.Write(ctx, events.Entry{
		Type:      models.EventAccountCreated,
		Text:      "Account '" + acc.Name + "' (admin) created",
		AccountID: &acc.ID,
	}); err != nil {
		return nil, "", err
	}

	return &acc, pw, nil
}

// ResetPassword sets a new generated password for the named account (or the first admin if name is empty),
// ends all its sessions and returns the new password. On an empty database an admin is created instead.
func (s *Service) ResetPassword(ctx context.Context, name string) (*models.Account, string, error) {
	var acc *models.Account
	var err error
	if name == "" {
		acc, err = s.db.GetFirstAdmin(ctx)
	} else {
		acc, err = s.db.GetAccountByName(ctx, name)
	}
	if err != nil {
		return nil, "", err
	}

	if acc == nil {
		if name != "" {
			return nil, "", exerr.New(yotto.ErrEntityNotFound, "account not found").Str("name", name).Build()
		}
		return s.createAdmin(ctx, "admin")
	}

	pw, err := s.uniquePassword(ctx)
	if err != nil {
		return nil, "", err
	}
	if err := s.db.SetAccountPassword(ctx, acc.ID, pw); err != nil {
		return nil, "", err
	}
	if _, err := s.db.DeleteSessionsOfAccount(ctx, acc.ID); err != nil {
		return nil, "", err
	}
	if err := s.events.Write(ctx, events.Entry{
		Type:      models.EventAccountPasswordReset,
		Text:      "Password of account '" + acc.Name + "' reset",
		AccountID: &acc.ID,
	}); err != nil {
		return nil, "", err
	}

	acc.Password = pw
	return acc, pw, nil
}

func (s *Service) uniquePassword(ctx context.Context) (string, error) {
	for range 16 {
		pw := cryptext.PronouncablePassword(passwordLength)
		other, err := s.db.GetAccountByPassword(ctx, pw)
		if err != nil {
			return "", err
		}
		if other == nil {
			return pw, nil
		}
	}
	return "", exerr.New(yotto.ErrInternal, "failed to generate a unique password").Build()
}

// Login checks the password and creates a session. The returned token is the raw cookie value.
func (s *Service) Login(ctx context.Context, password string, userAgent string, ip string) (string, *models.Account, error) {
	now := s.now()

	if !s.limiter.Allowed(ip, now) {
		return "", nil, exerr.New(yotto.ErrRateLimited, "too many failed login attempts").Str("ip", ip).NoLog().Build()
	}

	if password == "" {
		s.limiter.Fail(ip, now)
		return "", nil, exerr.New(yotto.ErrWrongPassword, "wrong password").NoLog().Build()
	}

	acc, err := s.db.GetAccountByPassword(ctx, password)
	if err != nil {
		return "", nil, err
	}
	// saved passwords are trimmed; phone keyboards like to append a space
	if trimmed := strings.TrimSpace(password); acc == nil && trimmed != password && trimmed != "" {
		if acc, err = s.db.GetAccountByPassword(ctx, trimmed); err != nil {
			return "", nil, err
		}
	}
	if acc == nil {
		s.limiter.Fail(ip, now)
		log.Warn().Str("ip", ip).Msg("Failed login attempt")
		return "", nil, exerr.New(yotto.ErrWrongPassword, "wrong password").NoLog().Build()
	}

	s.limiter.Success(ip)

	token, err := randomToken()
	if err != nil {
		return "", nil, err
	}

	sess := models.Session{
		TokenHash:  HashToken(token),
		AccountID:  acc.ID,
		CreatedAt:  now,
		ExpiresAt:  now.Add(SessionLifetime),
		LastSeenAt: now,
		UserAgent:  langext.StrLimit(userAgent, 512, ""),
		IP:         ip,
	}
	if err := s.db.CreateSession(ctx, sess); err != nil {
		return "", nil, err
	}
	if err := s.db.SetAccountLastLogin(ctx, acc.ID, now); err != nil {
		return "", nil, err
	}
	if _, err := s.db.DeleteExpiredSessions(ctx, now); err != nil {
		return "", nil, err
	}

	log.Info().Str("account", acc.Name).Str("ip", ip).Msg("Login")

	return token, acc, nil
}

func (s *Service) Logout(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	return s.db.DeleteSession(ctx, HashToken(token))
}

// Resolve returns the account of a valid session token, or nil if the token is unknown or expired.
// refreshed reports that the session's expiry was extended, so the cookie has to be sent again.
func (s *Service) Resolve(ctx context.Context, token string) (acc *models.Account, refreshed bool, err error) {
	if token == "" {
		return nil, false, nil
	}

	now := s.now()
	hash := HashToken(token)
	acc, sess, err := s.sessionAccount(ctx, hash, now)
	if err != nil || acc == nil {
		return nil, false, err
	}

	if now.Sub(sess.LastSeenAt) > sessionTouchInterval {
		if err := s.db.TouchSession(ctx, hash, now, now.Add(SessionLifetime)); err != nil {
			return nil, false, err
		}
		refreshed = true
	}

	return acc, refreshed, nil
}

// SessionAccount is Resolve without extending the session: for re-checks of long-lived requests (SSE), which
// cannot send the refreshed cookie and would otherwise keep the cookie from ever sliding.
func (s *Service) SessionAccount(ctx context.Context, token string) (*models.Account, error) {
	if token == "" {
		return nil, nil
	}
	acc, _, err := s.sessionAccount(ctx, HashToken(token), s.now())
	return acc, err
}

func (s *Service) sessionAccount(ctx context.Context, hash string, now time.Time) (*models.Account, *models.Session, error) {
	sess, err := s.db.GetSession(ctx, hash, now)
	if err != nil || sess == nil {
		return nil, nil, err
	}
	acc, err := s.LoadAccount(ctx, sess.AccountID)
	if err != nil || acc == nil {
		return nil, nil, err
	}
	return acc, sess, nil
}

func HashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", exerr.Wrap(err, "failed to generate token").WithType(yotto.ErrInternal).Build()
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
