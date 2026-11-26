package db

import (
	"context"
	"time"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

func (d *Database) GetPlaylistOrder(ctx context.Context, pid models.PlaylistID) (*models.PlaylistOrder, error) {
	r, err := sq.QuerySingleOpt[models.PlaylistOrder](ctx, d.sq, "SELECT * FROM playlist_order WHERE playlist_id = :pid", sq.PP{"pid": pid}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query playlist order")
	}
	return r, nil
}

func (d *Database) ListPlaylistOrders(ctx context.Context) ([]models.PlaylistOrder, error) {
	r, err := sq.QueryAll[models.PlaylistOrder](ctx, d.sq, "SELECT o.* FROM playlist_order o JOIN playlists p ON p.id = o.playlist_id ORDER BY p.sort, p.group_name, p.name", sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query playlist orders")
	}
	return r, nil
}

// SavePlaylistOrderConfig inserts or updates enabled and filename; the sync state is kept.
func (d *Database) SavePlaylistOrderConfig(ctx context.Context, o models.PlaylistOrder) error {
	return savePlaylistOrderConfig(ctx, d.sq, o)
}

func savePlaylistOrderConfig(ctx context.Context, q sq.Queryable, o models.PlaylistOrder) error {
	_, err := q.Exec(ctx, `
		INSERT INTO playlist_order (playlist_id, enabled, filename, updated_at) VALUES (:pid, :en, :fn, :t)
		ON CONFLICT (playlist_id) DO UPDATE SET enabled = excluded.enabled, filename = excluded.filename, updated_at = excluded.updated_at`,
		sq.PP{"pid": o.PlaylistID, "en": boolInt(o.Enabled), "fn": o.Filename, "t": o.UpdatedAt.UnixMilli()})
	if err != nil {
		return dbErr(err, "failed to save playlist order")
	}
	return nil
}

func (d *Database) ListOrderEntries(ctx context.Context, pid models.PlaylistID) ([]models.OrderEntry, error) {
	r, err := sq.QueryAll[models.OrderEntry](ctx, d.sq, "SELECT * FROM order_entries WHERE playlist_id = :pid ORDER BY line", sq.PP{"pid": pid}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query order entries")
	}
	return r, nil
}

// CountOrderEntries maps playlists to their number of entry lines (comments not counted).
func (d *Database) CountOrderEntries(ctx context.Context) (map[models.PlaylistID]int64, error) {
	type row struct {
		PlaylistID models.PlaylistID `db:"playlist_id"`
		N          int64             `db:"n"`
	}
	rows, err := sq.QueryAll[row](ctx, d.sq, "SELECT playlist_id, COUNT(*) AS n FROM order_entries WHERE kind = 'entry' GROUP BY playlist_id", sq.PP{}, sq.SModeFast, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to count order entries")
	}
	res := make(map[models.PlaylistID]int64, len(rows))
	for _, r := range rows {
		res[r.PlaylistID] = r.N
	}
	return res, nil
}

// ReplaceOrderEntries swaps all lines of a playlist and stores the module config and the file format (import).
func (d *Database) ReplaceOrderEntries(ctx context.Context, cfg models.PlaylistOrder, entries []models.OrderEntry, at time.Time) error {
	return d.Tx(ctx, func(q sq.Queryable) error {
		if err := savePlaylistOrderConfig(ctx, q, cfg); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, "UPDATE playlist_order SET src_bom = :bom, src_eol = :eol, src_final_eol = :fin WHERE playlist_id = :pid",
			sq.PP{"bom": boolInt(cfg.SrcBOM), "eol": cfg.SrcEOL, "fin": boolInt(cfg.SrcFinalEOL), "pid": cfg.PlaylistID}); err != nil {
			return dbErr(err, "failed to save order file format")
		}
		if _, err := q.Exec(ctx, "DELETE FROM order_entries WHERE playlist_id = :pid", sq.PP{"pid": cfg.PlaylistID}); err != nil {
			return dbErr(err, "failed to delete order entries")
		}
		if err := insertOrderEntries(ctx, q, entries); err != nil {
			return err
		}
		return touchOrder(ctx, q, cfg.PlaylistID, at)
	})
}

// AppendOrderEntries adds the lines build returns after the current last line; build gets the first free line number.
// It creates the module row if missing and returns the number of added lines.
func (d *Database) AppendOrderEntries(ctx context.Context, pid models.PlaylistID, build func(next int) []models.OrderEntry, at time.Time) (int, error) {
	n := 0
	err := d.Tx(ctx, func(q sq.Queryable) error {
		next, err := queryIntQ(ctx, q, "SELECT COALESCE(MAX(line) + 1, 0) FROM order_entries WHERE playlist_id = :pid", sq.PP{"pid": pid})
		if err != nil {
			return err
		}
		entries := build(int(next))
		n = len(entries)
		if n == 0 {
			return nil
		}
		if err := insertOrderEntries(ctx, q, entries); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `INSERT INTO playlist_order (playlist_id, updated_at) VALUES (:pid, :t) ON CONFLICT (playlist_id) DO NOTHING`,
			sq.PP{"pid": pid, "t": at.UnixMilli()}); err != nil {
			return dbErr(err, "failed to create playlist order")
		}
		return touchOrder(ctx, q, pid, at)
	})
	return n, err
}

func insertOrderEntries(ctx context.Context, q sq.Queryable, entries []models.OrderEntry) error {
	if len(entries) == 0 {
		return nil
	}
	if _, err := sq.InsertMultiple(ctx, q, "order_entries", entries, 200); err != nil {
		return dbErr(err, "failed to insert order entries")
	}
	return nil
}

func touchOrder(ctx context.Context, q sq.Queryable, pid models.PlaylistID, at time.Time) error {
	if _, err := q.Exec(ctx, "UPDATE playlist_order SET changed_at = :t WHERE playlist_id = :pid", sq.PP{"t": at.UnixMilli(), "pid": pid}); err != nil {
		return dbErr(err, "failed to update playlist order")
	}
	return nil
}

// SetOrderSynced records that the repository file matched the entries as of `at` (the start of the push);
// commit is set when this run committed the file.
func (d *Database) SetOrderSynced(ctx context.Context, pid models.PlaylistID, at time.Time, commit *string) error {
	pp := sq.PP{"pid": pid, "t": at.UnixMilli(), "c": commit, "now": time.Now().UnixMilli()}
	sqlstr := "UPDATE playlist_order SET synced_at = :t, last_error = NULL WHERE playlist_id = :pid"
	if commit != nil {
		sqlstr = "UPDATE playlist_order SET synced_at = :t, last_error = NULL, last_commit = :c, last_commit_at = :now WHERE playlist_id = :pid"
	}
	_, err := d.exec(ctx, sqlstr, pp)
	return err
}

func (d *Database) SetOrderError(ctx context.Context, pid models.PlaylistID, msg string) error {
	_, err := d.exec(ctx, "UPDATE playlist_order SET last_error = :e WHERE playlist_id = :pid", sq.PP{"e": msg, "pid": pid})
	return err
}

// RewriteOrderEntries replaces the lines of a playlist (reordered or with lines inserted); config and file format are
// kept.
func (d *Database) RewriteOrderEntries(ctx context.Context, pid models.PlaylistID, entries []models.OrderEntry, at time.Time) error {
	return d.Tx(ctx, func(q sq.Queryable) error {
		if _, err := q.Exec(ctx, "DELETE FROM order_entries WHERE playlist_id = :pid", sq.PP{"pid": pid}); err != nil {
			return dbErr(err, "failed to delete order entries")
		}
		if err := insertOrderEntries(ctx, q, entries); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `INSERT INTO playlist_order (playlist_id, updated_at) VALUES (:pid, :t) ON CONFLICT (playlist_id) DO NOTHING`,
			sq.PP{"pid": pid, "t": at.UnixMilli()}); err != nil {
			return dbErr(err, "failed to create playlist order")
		}
		return touchOrder(ctx, q, pid, at)
	})
}
