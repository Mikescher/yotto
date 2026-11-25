package db

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"yotto"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/langext"
	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
	_ "github.com/glebarez/go-sqlite"
	"github.com/jmoiron/sqlx"
)

type Database struct {
	sq  sq.DB
	xdb *sqlx.DB
}

// Open opens (and creates) the SQLite file and applies all pending migrations.
func Open(ctx context.Context, path string) (*Database, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, exerr.Wrap(err, "failed to create db directory").WithType(yotto.ErrFilesystem).Str("path", path).Build()
	}

	// the driver runs these on every new pool connection, in this order; busy_timeout first so the others already wait on locks
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(15000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "synchronous(NORMAL)")
	// write transactions take the lock up front; deferred upgrades fail with SQLITE_BUSY instead of waiting
	q.Add("_txlock", "immediate")

	dsn := "file:" + path + "?" + q.Encode()

	xdb, err := sqlx.Open("sqlite", dsn)
	if err != nil {
		return nil, exerr.Wrap(err, "failed to open sqlite").WithType(yotto.ErrDatabase).Str("path", path).Build()
	}

	xdb.SetMaxOpenConns(8)
	xdb.SetMaxIdleConns(8)
	xdb.SetConnMaxIdleTime(5 * time.Minute)

	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := xdb.PingContext(pctx); err != nil {
		_ = xdb.Close()
		return nil, exerr.Wrap(err, "failed to ping sqlite").WithType(yotto.ErrDatabase).Str("path", path).Build()
	}

	d := &Database{
		sq:  sq.NewDB(xdb, sq.DBOptions{RegisterDefaultConverter: langext.PTrue}),
		xdb: xdb,
	}
	d.sq.AddListener(timingListener())

	if err := d.migrate(ctx); err != nil {
		_ = xdb.Close()
		return nil, err
	}

	return d, nil
}

func (d *Database) Close() error {
	if err := d.xdb.Close(); err != nil {
		return exerr.Wrap(err, "failed to close db").WithType(yotto.ErrDatabase).Build()
	}
	return nil
}

func (d *Database) Ping(ctx context.Context) error {
	if err := d.sq.Ping(ctx); err != nil {
		return exerr.Wrap(err, "db ping failed").WithType(yotto.ErrDatabase).Build()
	}
	return nil
}

func (d *Database) SQ() sq.DB {
	return d.sq
}
