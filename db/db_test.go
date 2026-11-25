package db

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"yotto/models"
)

func openTestDB(t *testing.T) (*Database, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	d, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d, path
}

func TestMigrationsApplyAndAreIdempotent(t *testing.T) {
	ctx := context.Background()
	d, path := openTestDB(t)

	migs, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}

	v, err := d.SchemaVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v != len(migs) {
		t.Fatalf("schema version %d, want %d", v, len(migs))
	}
	_ = d.Close()

	d2, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = d2.Close() }()
	v2, err := d2.SchemaVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v2 != v {
		t.Fatalf("schema version changed on reopen: %d -> %d", v, v2)
	}
}

func TestPragmas(t *testing.T) {
	ctx := context.Background()
	d, _ := openTestDB(t)

	var mode string
	if err := d.xdb.GetContext(ctx, &mode, "PRAGMA journal_mode"); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" {
		t.Errorf("journal_mode = %q", mode)
	}
	fk, err := d.queryInt(ctx, "PRAGMA foreign_keys", nil)
	if err != nil {
		t.Fatal(err)
	}
	if fk != 1 {
		t.Errorf("foreign_keys = %d", fk)
	}
}

func TestSettings(t *testing.T) {
	ctx := context.Background()
	d, _ := openTestDB(t)

	if _, ok, err := d.GetSetting(ctx, models.SettingSiteTitle); err != nil || ok {
		t.Fatalf("expected missing setting, got ok=%v err=%v", ok, err)
	}

	v, err := d.InitSetting(ctx, models.SettingSiteTitle, "a")
	if err != nil || v != "a" {
		t.Fatalf("init: %q %v", v, err)
	}
	v, err = d.InitSetting(ctx, models.SettingSiteTitle, "b")
	if err != nil || v != "a" {
		t.Fatalf("init must not overwrite: %q %v", v, err)
	}
	if err := d.SetSetting(ctx, models.SettingSiteTitle, "c"); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := d.GetSetting(ctx, models.SettingSiteTitle); v != "c" {
		t.Fatalf("got %q", v)
	}
}

func TestAccountsAndSessions(t *testing.T) {
	ctx := context.Background()
	d, _ := openTestDB(t)

	created := time.UnixMilli(time.Now().UnixMilli())
	acc := models.Account{
		ID:           models.NewAccountID(),
		Name:         "admin",
		Password:     "secret",
		Role:         models.AccountRoleAdmin,
		AllPlaylists: true,
		CreatedAt:    created,
	}
	if err := d.CreateAccount(ctx, acc); err != nil {
		t.Fatal(err)
	}

	dup := acc
	dup.ID = models.NewAccountID()
	dup.Name = "other"
	if err := d.CreateAccount(ctx, dup); err == nil {
		t.Fatal("duplicate password must be rejected")
	}

	got, err := d.GetAccountByPassword(ctx, "secret")
	if err != nil || got == nil {
		t.Fatalf("lookup: %v %v", got, err)
	}
	if got.ID != acc.ID || got.Role != models.AccountRoleAdmin || !got.AllPlaylists || !got.CreatedAt.Equal(created) || got.LastLoginAt != nil {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}

	login := time.UnixMilli(time.Now().UnixMilli())
	if err := d.SetAccountLastLogin(ctx, acc.ID, login); err != nil {
		t.Fatal(err)
	}
	got, _ = d.GetAccount(ctx, acc.ID)
	if got.LastLoginAt == nil || !got.LastLoginAt.Equal(login) {
		t.Fatalf("last login: %v", got.LastLoginAt)
	}

	now := time.Now()
	sess := models.Session{TokenHash: "h1", AccountID: acc.ID, CreatedAt: now, ExpiresAt: now.Add(time.Hour), LastSeenAt: now}
	if err := d.CreateSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
	if s, err := d.GetSession(ctx, "h1", now); err != nil || s == nil {
		t.Fatalf("session: %v %v", s, err)
	}
	if s, err := d.GetSession(ctx, "h1", now.Add(2*time.Hour)); err != nil || s != nil {
		t.Fatalf("expired session must not resolve: %v %v", s, err)
	}

	bad := sess
	bad.TokenHash = "h2"
	bad.AccountID = models.NewAccountID()
	if err := d.CreateSession(ctx, bad); err == nil {
		t.Fatal("session for unknown account must violate the foreign key")
	}

	n, err := d.DeleteSessionsOfAccount(ctx, acc.ID)
	if err != nil || n != 1 {
		t.Fatalf("delete sessions: %d %v", n, err)
	}
}

func TestEvents(t *testing.T) {
	ctx := context.Background()
	d, _ := openTestDB(t)

	details := `{"a":1}`
	e := models.Event{ID: models.NewEventID(), Type: models.EventSettingChanged, Text: "x", Details: &details, CreatedAt: time.Now()}
	if err := d.InsertEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	evs, err := d.ListRecentEvents(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].ID != e.ID || evs[0].Details == nil || *evs[0].Details != details || evs[0].PlaylistID != nil {
		t.Fatalf("unexpected events: %+v", evs)
	}
}

func TestTimingListener(t *testing.T) {
	d, _ := openTestDB(t)

	rt := NewRequestTiming()
	ctx := context.WithValue(context.Background(), TimingKey, rt)
	if _, _, err := d.GetSetting(ctx, models.SettingDryRun); err != nil {
		t.Fatal(err)
	}
	if rt.DBCount() != 1 || rt.DBTime() <= 0 {
		t.Fatalf("timing not recorded: count=%d time=%v", rt.DBCount(), rt.DBTime())
	}
}

func TestPragmasOnEveryPoolConnection(t *testing.T) {
	ctx := context.Background()
	d, _ := openTestDB(t)

	for i := range 3 {
		conn, err := d.xdb.Connx(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()

		var fk, busy int
		if err := conn.GetContext(ctx, &fk, "PRAGMA foreign_keys"); err != nil {
			t.Fatal(err)
		}
		if err := conn.GetContext(ctx, &busy, "PRAGMA busy_timeout"); err != nil {
			t.Fatal(err)
		}
		if fk != 1 || busy != 15000 {
			t.Errorf("connection %d: foreign_keys=%d busy_timeout=%d", i, fk, busy)
		}
	}
}

func TestFailedMigrationRollsBack(t *testing.T) {
	ctx := context.Background()
	d, _ := openTestDB(t)

	before, err := d.SchemaVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}

	bad := migration{Version: before + 1, Name: "9999_bad.sql", SQL: "CREATE TABLE half_applied (a INTEGER); CREATE TABLE settings (a INTEGER);"}
	if _, err := d.applyMigration(ctx, bad); err == nil {
		t.Fatal("migration must fail")
	}

	after, err := d.SchemaVersion(ctx)
	if err != nil || after != before {
		t.Fatalf("user_version changed: %d -> %d (%v)", before, after, err)
	}
	n, err := d.queryInt(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE name = 'half_applied'", nil)
	if err != nil || n != 0 {
		t.Fatalf("first statement of the failed migration was kept: %d %v", n, err)
	}

	applied, err := d.applyMigration(ctx, migration{Version: before, Name: "already.sql", SQL: "CREATE TABLE settings (a INTEGER);"})
	if err != nil || applied {
		t.Fatalf("an applied version must be skipped: %v %v", applied, err)
	}
}
