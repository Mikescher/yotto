package db

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"yotto/models"

	"github.com/jmoiron/sqlx"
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

// Rebuilding the connections table must keep the references of the modules and leave foreign keys enforced.
func TestConnectionsRebuildKeepsReferences(t *testing.T) {
	ctx := context.Background()
	migs, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	xdb, err := sqlx.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "old.db")+"?_pragma=foreign_keys(1)&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = xdb.Close() }()
	xdb.SetMaxOpenConns(1)
	d := &Database{xdb: xdb}
	for _, m := range migs[:20] {
		if _, err := d.applyMigration(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	xdb.MustExec(`INSERT INTO connections (id, type, name, config, created_at, updated_at) VALUES ('C1', 'youtube', 'YT', '{"api_key":"k"}', 1, 2), ('C2', 'webdav', 'Cloud', '{}', 1, 2);
		INSERT INTO playlists (id, name, sort, created_at, updated_at) VALUES ('P1', 'A', 1, 1, 1);
		INSERT INTO playlist_apisync (playlist_id, connection_id, tvc_connection_id, updated_at) VALUES ('P1', 'C1', 'C2', 1);
		INSERT INTO playlist_thumbexport (playlist_id, connection_id, updated_at) VALUES ('P1', 'C2', 1);`)
	for _, m := range migs[20:] {
		if _, err := d.applyMigration(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := xdb.Get(&n, `SELECT COUNT(*) FROM playlist_apisync a JOIN connections c ON c.id = a.connection_id JOIN connections w ON w.id = a.tvc_connection_id
		JOIN playlist_thumbexport t ON t.connection_id = w.id WHERE c.config = '{"api_key":"k"}'`); err != nil || n != 1 {
		t.Fatalf("references after the rebuild: %d %v", n, err)
	}
	if _, err := xdb.Exec("DELETE FROM connections WHERE id = 'C2'"); err == nil {
		t.Fatal("foreign keys are not enforced after the migration")
	}
	if _, err := xdb.Exec("INSERT INTO connections (id, type, name, created_at, updated_at) VALUES ('C3', 'youtube_account', 'Ich', 1, 1)"); err != nil {
		t.Fatal(err)
	}

	bad := migration{Version: len(migs) + 1, Name: "bad.sql", SQL: foreignKeysOff + "DELETE FROM playlists;"}
	if _, err := d.applyMigration(ctx, bad); err == nil {
		t.Fatal("a migration that leaves dangling references was applied")
	}
	if err := xdb.Get(&n, "SELECT COUNT(*) FROM playlists"); err != nil || n != 1 {
		t.Fatalf("failed migration not rolled back: %d %v", n, err)
	}
	if err := xdb.Get(&n, "PRAGMA foreign_keys"); err != nil || n != 1 {
		t.Fatalf("foreign_keys = %d %v", n, err)
	}
}
