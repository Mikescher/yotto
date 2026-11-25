package db

import (
	"context"
	"database/sql"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

// Tx runs fn in a write transaction; any error from fn rolls it back.
func (d *Database) Tx(ctx context.Context, fn func(q sq.Queryable) error) error {
	tx, err := d.sq.BeginTransaction(ctx, sql.LevelDefault)
	if err != nil {
		return dbErr(err, "failed to begin transaction")
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return dbErr(err, "failed to commit transaction")
	}
	return nil
}
