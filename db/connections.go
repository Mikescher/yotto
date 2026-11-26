package db

import (
	"context"
	"time"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

func (d *Database) ListConnections(ctx context.Context) ([]models.Connection, error) {
	r, err := sq.QueryAll[models.Connection](ctx, d.sq, "SELECT * FROM connections ORDER BY type, name COLLATE NOCASE", sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query connections")
	}
	return r, nil
}

func (d *Database) GetConnection(ctx context.Context, id models.ConnectionID) (*models.Connection, error) {
	r, err := sq.QuerySingleOpt[models.Connection](ctx, d.sq, "SELECT * FROM connections WHERE id = :id", sq.PP{"id": id}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query connection")
	}
	return r, nil
}

func (d *Database) GetConnectionByName(ctx context.Context, name string) (*models.Connection, error) {
	r, err := sq.QuerySingleOpt[models.Connection](ctx, d.sq, "SELECT * FROM connections WHERE name = :n", sq.PP{"n": name}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query connection")
	}
	return r, nil
}

func (d *Database) InsertConnection(ctx context.Context, c models.Connection) error {
	return insertConnection(ctx, d.sq, c)
}

func insertConnection(ctx context.Context, q sq.Queryable, c models.Connection) error {
	if _, err := sq.InsertSingle(ctx, q, "connections", c); err != nil {
		return dbErr(err, "failed to insert connection")
	}
	return nil
}

// UpdateConnectionConfig stores name and config; the last test result is kept.
func (d *Database) UpdateConnectionConfig(ctx context.Context, id models.ConnectionID, name string, config string, at time.Time) error {
	_, err := d.exec(ctx, "UPDATE connections SET name = :n, config = :c, updated_at = :t WHERE id = :id",
		sq.PP{"id": id, "n": name, "c": config, "t": at.UnixMilli()})
	return err
}

func (d *Database) SetConnectionTest(ctx context.Context, id models.ConnectionID, ok bool, result string, at time.Time) error {
	_, err := d.exec(ctx, "UPDATE connections SET last_test_ok = :ok, last_test_result = :r, last_test_at = :t WHERE id = :id",
		sq.PP{"id": id, "ok": boolInt(ok), "r": result, "t": at.UnixMilli()})
	return err
}

func (d *Database) DeleteConnection(ctx context.Context, id models.ConnectionID) error {
	_, err := d.exec(ctx, "DELETE FROM connections WHERE id = :id", sq.PP{"id": id})
	return err
}

// MigrateSettingsToConnection inserts c, stores its id under setting and deletes the old setting keys, atomically.
func (d *Database) MigrateSettingsToConnection(ctx context.Context, c models.Connection, setting models.SettingKey, old []models.SettingKey) error {
	return d.Tx(ctx, func(q sq.Queryable) error {
		if err := insertConnection(ctx, q, c); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `
			INSERT INTO settings (key, value, updated_at) VALUES (:k, :v, :t)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			sq.PP{"k": string(setting), "v": string(c.ID), "t": c.CreatedAt.UnixMilli()}); err != nil {
			return dbErr(err, "failed to store connection setting")
		}
		for _, k := range old {
			if _, err := q.Exec(ctx, "DELETE FROM settings WHERE key = :k", sq.PP{"k": string(k)}); err != nil {
				return dbErr(err, "failed to delete migrated setting")
			}
		}
		return nil
	})
}

func (d *Database) DeleteSettings(ctx context.Context, keys []models.SettingKey) error {
	for _, k := range keys {
		if _, err := d.exec(ctx, "DELETE FROM settings WHERE key = :k", sq.PP{"k": string(k)}); err != nil {
			return err
		}
	}
	return nil
}
