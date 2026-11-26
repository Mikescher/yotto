package auth

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"yotto"
	"yotto/db"
	"yotto/services/events"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

func newTestService(t *testing.T) (*Service, *db.Database) {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return New(d, events.New(d, nil)), d
}

func TestInitialAdminAndLogin(t *testing.T) {
	ctx := context.Background()
	s, d := newTestService(t)

	acc, pw, err := s.EnsureInitialAdmin(ctx)
	if err != nil || acc == nil || len(pw) != passwordLength {
		t.Fatalf("initial admin: %v %q %v", acc, pw, err)
	}
	if again, _, err := s.EnsureInitialAdmin(ctx); err != nil || again != nil {
		t.Fatalf("second call must not create an account: %v %v", again, err)
	}

	if _, _, err := s.Login(ctx, "wrong", "ua", "1.2.3.4"); !exerr.IsType(err, yotto.ErrWrongPassword) {
		t.Fatalf("expected wrong password, got %v", err)
	}

	token, got, err := s.Login(ctx, pw, "ua", "1.2.3.4")
	if err != nil || got.ID != acc.ID || token == "" {
		t.Fatalf("login: %v %v", got, err)
	}
	if _, got, err := s.Login(ctx, " "+pw+" ", "ua", "1.2.3.4"); err != nil || got.ID != acc.ID {
		t.Fatalf("login with surrounding spaces: %v %v", got, err)
	}

	resolved, _, err := s.Resolve(ctx, token)
	if err != nil || resolved == nil || resolved.ID != acc.ID {
		t.Fatalf("resolve: %v %v", resolved, err)
	}
	if r, _, _ := s.Resolve(ctx, token+"x"); r != nil {
		t.Fatal("unknown token must not resolve")
	}

	evs, err := d.ListRecentEvents(ctx, 10)
	if err != nil || len(evs) != 1 {
		t.Fatalf("expected one account.created event, got %d %v", len(evs), err)
	}

	if err := s.Logout(ctx, token); err != nil {
		t.Fatal(err)
	}
	if r, _, _ := s.Resolve(ctx, token); r != nil {
		t.Fatal("logged out token must not resolve")
	}
}

func TestLoginRateLimit(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestService(t)
	_, pw, _ := s.EnsureInitialAdmin(ctx)

	for range 10 {
		_, _, _ = s.Login(ctx, "wrong", "", "9.9.9.9")
	}
	if _, _, err := s.Login(ctx, pw, "", "9.9.9.9"); !exerr.IsType(err, yotto.ErrRateLimited) {
		t.Fatalf("expected rate limit even with correct password, got %v", err)
	}
	if _, _, err := s.Login(ctx, pw, "", "8.8.8.8"); err != nil {
		t.Fatalf("other ip must still log in: %v", err)
	}
}

func TestResetPassword(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestService(t)

	acc, pw, err := s.ResetPassword(ctx, "")
	if err != nil || acc == nil || pw == "" {
		t.Fatalf("reset on empty db must create an admin: %v %v", acc, err)
	}

	token, _, err := s.Login(ctx, pw, "", "1.1.1.1")
	if err != nil {
		t.Fatal(err)
	}

	acc2, pw2, err := s.ResetPassword(ctx, "admin")
	if err != nil || acc2.ID != acc.ID || pw2 == pw {
		t.Fatalf("reset: %v %q %v", acc2, pw2, err)
	}
	if r, _, _ := s.Resolve(ctx, token); r != nil {
		t.Fatal("reset must end existing sessions")
	}
	if _, _, err := s.Login(ctx, pw, "", "1.1.1.1"); err == nil {
		t.Fatal("old password must not work")
	}
	if _, _, err := s.Login(ctx, pw2, "", "1.1.1.1"); err != nil {
		t.Fatalf("new password: %v", err)
	}

	if _, _, err := s.ResetPassword(ctx, "nobody"); !exerr.IsType(err, yotto.ErrEntityNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}

func TestSessionTouch(t *testing.T) {
	ctx := context.Background()
	s, d := newTestService(t)
	_, pw, _ := s.EnsureInitialAdmin(ctx)

	base := time.Now()
	s.now = func() time.Time { return base }
	token, _, err := s.Login(ctx, pw, "", "1.1.1.1")
	if err != nil {
		t.Fatal(err)
	}

	if _, refreshed, _ := s.Resolve(ctx, token); refreshed {
		t.Fatal("a fresh session must not be rewritten on every request")
	}

	s.now = func() time.Time { return base.Add(time.Hour) }
	if r, err := s.SessionAccount(ctx, token); err != nil || r == nil {
		t.Fatalf("session account: %v %v", r, err)
	}
	if _, refreshed, _ := s.Resolve(ctx, token); !refreshed {
		t.Fatal("SessionAccount must not touch the session, the next request has to send the cookie again")
	}

	s.now = func() time.Time { return base.Add(SessionLifetime - time.Minute) }
	if r, refreshed, _ := s.Resolve(ctx, token); r == nil || !refreshed {
		t.Fatalf("session must still be valid and be refreshed: %v %v", r, refreshed)
	}

	sess, err := d.GetSession(ctx, HashToken(token), base.Add(SessionLifetime+time.Hour))
	if err != nil || sess == nil {
		t.Fatalf("resolve must extend the session: %v %v", sess, err)
	}
}
