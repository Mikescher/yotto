package db

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"yotto"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"github.com/rs/zerolog/log"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

var rexMigrationName = regexp.MustCompile(`^(\d{4})_[a-z0-9_]+\.sql$`)

// foreignKeysOff as the first line of a migration runs it with foreign keys off (needed to rebuild a referenced
// table); violations it leaves behind fail the migration.
const foreignKeysOff = "-- foreign_keys: off\n"

type migration struct {
	Version int
	Name    string
	SQL     string
}

func loadMigrations() ([]migration, error) {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return nil, exerr.Wrap(err, "failed to list migrations").WithType(yotto.ErrMigration).Build()
	}

	res := make([]migration, 0, len(entries))
	for _, e := range entries {
		m := rexMigrationName.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, exerr.New(yotto.ErrMigration, "invalid migration filename").Str("name", e.Name()).Build()
		}
		v, err := strconv.Atoi(m[1])
		if err != nil {
			return nil, exerr.Wrap(err, "invalid migration version").WithType(yotto.ErrMigration).Str("name", e.Name()).Build()
		}
		data, err := migrationFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			return nil, exerr.Wrap(err, "failed to read migration").WithType(yotto.ErrMigration).Str("name", e.Name()).Build()
		}
		res = append(res, migration{Version: v, Name: e.Name(), SQL: string(data)})
	}

	sort.Slice(res, func(i, j int) bool { return res[i].Version < res[j].Version })

	for i, m := range res {
		if m.Version != i+1 {
			return nil, exerr.New(yotto.ErrMigration, "migration versions must be consecutive, starting at 1").Str("name", m.Name).Int("expected", i+1).Build()
		}
	}

	return res, nil
}

// migrate runs on the raw sqlx handle: migration SQL must not go through sq's named-parameter parsing.
func (d *Database) migrate(ctx context.Context) error {
	migrations, err := loadMigrations()
	if err != nil {
		return err
	}

	var current int
	if err := d.xdb.GetContext(ctx, &current, "PRAGMA user_version"); err != nil {
		return exerr.Wrap(err, "failed to read user_version").WithType(yotto.ErrMigration).Build()
	}

	if current > len(migrations) {
		return exerr.New(yotto.ErrMigration, "database schema is newer than this binary").Int("dbVersion", current).Int("binaryVersion", len(migrations)).Build()
	}

	for _, m := range migrations[current:] {
		applied, err := d.applyMigration(ctx, m)
		if err != nil {
			return err
		}
		if applied {
			log.Info().Int("version", m.Version).Str("name", m.Name).Msg("Applied DB migration")
		}
	}

	return nil
}

// applyMigration re-checks user_version inside the (immediate, i.e. write-locked) transaction, so a second
// process starting at the same time (e.g. reset-password next to serve) skips what the first one applied.
func (d *Database) applyMigration(ctx context.Context, m migration) (bool, error) {
	conn, err := d.xdb.Connx(ctx)
	if err != nil {
		return false, exerr.Wrap(err, "failed to get migration connection").WithType(yotto.ErrMigration).Str("name", m.Name).Build()
	}
	defer func() { _ = conn.Close() }()

	noFK := strings.HasPrefix(m.SQL, foreignKeysOff)
	if noFK {
		// a no-op inside a transaction, so it has to happen before BEGIN
		if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
			return false, exerr.Wrap(err, "failed to switch foreign keys off").WithType(yotto.ErrMigration).Str("name", m.Name).Build()
		}
		defer func() { _, _ = conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA foreign_keys = ON") }()
	}

	tx, err := conn.BeginTxx(ctx, nil)
	if err != nil {
		return false, exerr.Wrap(err, "failed to begin migration transaction").WithType(yotto.ErrMigration).Str("name", m.Name).Build()
	}
	defer func() { _ = tx.Rollback() }()

	var current int
	if err := tx.GetContext(ctx, &current, "PRAGMA user_version"); err != nil {
		return false, exerr.Wrap(err, "failed to read user_version").WithType(yotto.ErrMigration).Str("name", m.Name).Build()
	}
	if current >= m.Version {
		return false, nil
	}
	if current != m.Version-1 {
		return false, exerr.New(yotto.ErrMigration, "unexpected schema version before migration").Str("name", m.Name).Int("dbVersion", current).Build()
	}

	if _, err := tx.ExecContext(ctx, m.SQL); err != nil {
		return false, exerr.Wrap(err, "failed to apply migration").WithType(yotto.ErrMigration).Str("name", m.Name).Build()
	}

	if noFK {
		var broken int
		if err := tx.GetContext(ctx, &broken, "SELECT COUNT(*) FROM pragma_foreign_key_check"); err != nil {
			return false, exerr.Wrap(err, "failed to check foreign keys").WithType(yotto.ErrMigration).Str("name", m.Name).Build()
		}
		if broken > 0 {
			return false, exerr.New(yotto.ErrMigration, "migration breaks foreign keys").Str("name", m.Name).Int("rows", broken).Build()
		}
	}

	// user_version lives in the db header and is rolled back together with the transaction
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", m.Version)); err != nil {
		return false, exerr.Wrap(err, "failed to set user_version").WithType(yotto.ErrMigration).Str("name", m.Name).Build()
	}

	if err := tx.Commit(); err != nil {
		return false, exerr.Wrap(err, "failed to commit migration").WithType(yotto.ErrMigration).Str("name", m.Name).Build()
	}

	return true, nil
}

func (d *Database) SchemaVersion(ctx context.Context) (int, error) {
	v, err := d.queryInt(ctx, "PRAGMA user_version", nil)
	return int(v), err
}
