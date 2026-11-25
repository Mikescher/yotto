package db

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"

	"yotto"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"github.com/rs/zerolog/log"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

var rexMigrationName = regexp.MustCompile(`^(\d{4})_[a-z0-9_]+\.sql$`)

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
	tx, err := d.xdb.BeginTxx(ctx, nil)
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
