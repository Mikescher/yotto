package db

import (
	"context"
	"time"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

func (d *Database) GetPlaylistThumbExport(ctx context.Context, pid models.PlaylistID) (*models.PlaylistThumbExport, error) {
	r, err := sq.QuerySingleOpt[models.PlaylistThumbExport](ctx, d.sq, "SELECT * FROM playlist_thumbexport WHERE playlist_id = :pid", sq.PP{"pid": pid}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query playlist thumbexport")
	}
	return r, nil
}

func (d *Database) ListPlaylistThumbExports(ctx context.Context) ([]models.PlaylistThumbExport, error) {
	r, err := sq.QueryAll[models.PlaylistThumbExport](ctx, d.sq, "SELECT e.* FROM playlist_thumbexport e JOIN playlists p ON p.id = e.playlist_id ORDER BY p.sort, p.group_name, p.name", sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query playlist thumbexports")
	}
	return r, nil
}

// SavePlaylistThumbExport inserts or updates the configuration; the run state is kept.
func (d *Database) SavePlaylistThumbExport(ctx context.Context, e models.PlaylistThumbExport) error {
	_, err := d.sq.Exec(ctx, `
		INSERT INTO playlist_thumbexport (playlist_id, enabled, connection_id, target_path, format, mode, updated_at)
		VALUES (:pid, :en, :c, :p, :f, :m, :t)
		ON CONFLICT (playlist_id) DO UPDATE SET enabled = excluded.enabled, connection_id = excluded.connection_id,
			target_path = excluded.target_path, format = excluded.format, mode = excluded.mode, updated_at = excluded.updated_at`,
		sq.PP{"pid": e.PlaylistID, "en": boolInt(e.Enabled), "c": e.ConnectionID, "p": e.TargetPath, "f": string(e.Format),
			"m": string(e.Mode), "t": e.UpdatedAt.UnixMilli()})
	if err != nil {
		return dbErr(err, "failed to save playlist thumbexport")
	}
	return nil
}

// SetThumbExportResult records a finished run: errText nil = success.
func (d *Database) SetThumbExportResult(ctx context.Context, pid models.PlaylistID, at time.Time, errText *string) error {
	sqlstr := "UPDATE playlist_thumbexport SET last_run_at = :t, last_error = :e WHERE playlist_id = :pid"
	if errText == nil {
		sqlstr = "UPDATE playlist_thumbexport SET last_run_at = :t, last_success_at = :t, last_error = NULL WHERE playlist_id = :pid"
	}
	_, err := d.exec(ctx, sqlstr, sq.PP{"pid": pid, "t": at.UnixMilli(), "e": errText})
	return err
}

// thumbExportPending selects present videos without thumbnail sidecar whose current thumbnail m was made from a
// frame and that have no export record for the current file and the target expression; join adds tables.
func thumbExportPending(join string, target string) string {
	return `
	FROM videos v
	JOIN cache_entries t ON t.video_id = v.id AND t.kind = 'thumb' AND t.variant = 'm' ` + join + `
	WHERE v.missing_since IS NULL AND v.thumb_path IS NULL
	  AND t.path IS NOT NULL AND t.source_size = v.size AND t.source_mtime = v.mtime
	  AND COALESCE(json_extract(t.meta, '$.source'), '') = ''
	  AND NOT EXISTS (SELECT 1 FROM thumbexport_items x
	                  WHERE x.video_id = v.id AND x.target = ` + target + ` AND x.source_size = v.size AND x.source_mtime = v.mtime)`
}

// ListThumbExportCandidates returns the videos of a playlist whose thumbnail is still to be exported to target.
func (d *Database) ListThumbExportCandidates(ctx context.Context, pid models.PlaylistID, target string) ([]models.ThumbExportCandidate, error) {
	r, err := sq.QueryAll[models.ThumbExportCandidate](ctx, d.sq, `
		SELECT v.id, v.rel_path, v.title, v.size, v.mtime, t.path AS thumb_path, t.meta AS thumb_meta `+
		thumbExportPending("", ":target")+` AND v.playlist_id = :pid ORDER BY v.rel_path`,
		sq.PP{"pid": pid, "target": target}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query thumbexport candidates")
	}
	return r, nil
}

// CountThumbExportPending maps playlists with a thumbnail-export module to their number of candidates.
func (d *Database) CountThumbExportPending(ctx context.Context) (map[models.PlaylistID]int64, error) {
	type row struct {
		PlaylistID models.PlaylistID `db:"playlist_id"`
		N          int64             `db:"n"`
	}
	rows, err := sq.QueryAll[row](ctx, d.sq, `
		SELECT v.playlist_id, COUNT(*) AS n `+
		thumbExportPending("JOIN playlist_thumbexport e ON e.playlist_id = v.playlist_id", "(COALESCE(e.connection_id, '') || '|' || e.target_path)")+`
		GROUP BY v.playlist_id`, sq.PP{}, sq.SModeFast, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to count thumbexport candidates")
	}
	res := make(map[models.PlaylistID]int64, len(rows))
	for _, r := range rows {
		res[r.PlaylistID] = r.N
	}
	return res, nil
}

// RecordThumbExport stores that the thumbnail of a video is in the target (result 'exported' or 'exists').
func (d *Database) RecordThumbExport(ctx context.Context, c models.ThumbExportCandidate, target string, path string, result string, at time.Time) error {
	_, err := d.exec(ctx, `
		INSERT INTO thumbexport_items (video_id, target, path, result, source_size, source_mtime, created_at)
		VALUES (:vid, :tg, :p, :r, :ss, :sm, :at)
		ON CONFLICT (video_id) DO UPDATE SET target = excluded.target, path = excluded.path, result = excluded.result,
			source_size = excluded.source_size, source_mtime = excluded.source_mtime, created_at = excluded.created_at`,
		sq.PP{"vid": c.VideoID, "tg": target, "p": path, "r": result, "ss": c.Size, "sm": c.MTime.UnixMilli(), "at": at.UnixMilli()})
	return err
}
