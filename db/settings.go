package db

import (
	"context"
	"time"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

type settingRow struct {
	Key       string    `db:"key"`
	Value     string    `db:"value"`
	UpdatedAt time.Time `db:"updated_at"`
}

func (d *Database) GetSetting(ctx context.Context, key models.SettingKey) (string, bool, error) {
	r, err := sq.QuerySingleOpt[settingRow](ctx, d.sq, "SELECT * FROM settings WHERE key = :k", sq.PP{"k": string(key)}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return "", false, dbErr(err, "failed to read setting")
	}
	if r == nil {
		return "", false, nil
	}
	return r.Value, true, nil
}

func (d *Database) SetSetting(ctx context.Context, key models.SettingKey, value string) error {
	_, err := d.exec(ctx, `
		INSERT INTO settings (key, value, updated_at) VALUES (:k, :v, :t)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		sq.PP{"k": string(key), "v": value, "t": time.Now().UnixMilli()})
	return err
}

// InitSetting stores value only if the key does not exist yet and returns the stored value.
func (d *Database) InitSetting(ctx context.Context, key models.SettingKey, value string) (string, error) {
	_, err := d.exec(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (:k, :v, :t) ON CONFLICT (key) DO NOTHING`,
		sq.PP{"k": string(key), "v": value, "t": time.Now().UnixMilli()})
	if err != nil {
		return "", err
	}
	v, _, err := d.GetSetting(ctx, key)
	return v, err
}

func (d *Database) DeleteSetting(ctx context.Context, key models.SettingKey) error {
	_, err := d.exec(ctx, "DELETE FROM settings WHERE key = :k", sq.PP{"k": string(key)})
	return err
}
