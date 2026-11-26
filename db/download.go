package db

import (
	"context"
	"time"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

func (d *Database) ListPresets(ctx context.Context) ([]models.YtdlpPreset, error) {
	r, err := sq.QueryAll[models.YtdlpPreset](ctx, d.sq, "SELECT * FROM ytdlp_presets ORDER BY name", sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query presets")
	}
	return r, nil
}

func (d *Database) GetPreset(ctx context.Context, id models.PresetID) (*models.YtdlpPreset, error) {
	r, err := sq.QuerySingleOpt[models.YtdlpPreset](ctx, d.sq, "SELECT * FROM ytdlp_presets WHERE id = :id", sq.PP{"id": id}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query preset")
	}
	return r, nil
}

func (d *Database) GetPresetByName(ctx context.Context, name string) (*models.YtdlpPreset, error) {
	r, err := sq.QuerySingleOpt[models.YtdlpPreset](ctx, d.sq, "SELECT * FROM ytdlp_presets WHERE name = :n", sq.PP{"n": name}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query preset")
	}
	return r, nil
}

func (d *Database) InsertPreset(ctx context.Context, p models.YtdlpPreset) error {
	if _, err := sq.InsertSingle(ctx, d.sq, "ytdlp_presets", p); err != nil {
		return dbErr(err, "failed to insert preset")
	}
	return nil
}

func (d *Database) UpdatePreset(ctx context.Context, p models.YtdlpPreset) error {
	if _, err := sq.UpdateSingle(ctx, d.sq, "ytdlp_presets", p, "id"); err != nil {
		return dbErr(err, "failed to update preset")
	}
	return nil
}

func (d *Database) DeletePreset(ctx context.Context, id models.PresetID) error {
	_, err := d.exec(ctx, "DELETE FROM ytdlp_presets WHERE id = :id", sq.PP{"id": id})
	return err
}

func (d *Database) GetPlaylistDownload(ctx context.Context, pid models.PlaylistID) (*models.PlaylistDownload, error) {
	r, err := sq.QuerySingleOpt[models.PlaylistDownload](ctx, d.sq, "SELECT * FROM playlist_download WHERE playlist_id = :pid", sq.PP{"pid": pid}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query playlist download")
	}
	return r, nil
}

func (d *Database) ListPlaylistDownloads(ctx context.Context) ([]models.PlaylistDownload, error) {
	r, err := sq.QueryAll[models.PlaylistDownload](ctx, d.sq, "SELECT m.* FROM playlist_download m JOIN playlists p ON p.id = m.playlist_id ORDER BY p.sort, p.group_name, p.name", sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query playlist downloads")
	}
	return r, nil
}

// ListDownloadTasks returns the tasks of one playlist (pid non-nil) or of all playlists, in form order.
func (d *Database) ListDownloadTasks(ctx context.Context, pid *models.PlaylistID) ([]models.DownloadTask, error) {
	sqlstr := "SELECT t.* FROM download_tasks t JOIN playlists p ON p.id = t.playlist_id ORDER BY p.sort, p.group_name, p.name, t.sort, t.name"
	pp := sq.PP{}
	if pid != nil {
		sqlstr = "SELECT * FROM download_tasks WHERE playlist_id = :pid ORDER BY sort, name"
		pp["pid"] = *pid
	}
	r, err := sq.QueryAll[models.DownloadTask](ctx, d.sq, sqlstr, pp, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query download tasks")
	}
	return r, nil
}

func (d *Database) GetDownloadTask(ctx context.Context, id models.DownloadTaskID) (*models.DownloadTask, error) {
	r, err := sq.QuerySingleOpt[models.DownloadTask](ctx, d.sq, "SELECT * FROM download_tasks WHERE id = :id", sq.PP{"id": id}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query download task")
	}
	return r, nil
}

// SavePlaylistDownload stores the module configuration and replaces the task list of the playlist in one
// transaction: tasks with a known id are updated (run state kept), new ids inserted, missing ones deleted.
func (d *Database) SavePlaylistDownload(ctx context.Context, m models.PlaylistDownload, tasks []models.DownloadTask) error {
	return d.Tx(ctx, func(q sq.Queryable) error {
		if _, err := q.Exec(ctx, `
			INSERT INTO playlist_download (playlist_id, enabled, notify, dry_run, updated_at,
				dedup_enabled, dedup_scope, dedup_threshold, dedup_connection_id, dedup_dry_run)
			VALUES (:pid, :en, :nt, :dry, :t, :den, :dsc, :dth, :dcn, :ddry)
			ON CONFLICT (playlist_id) DO UPDATE SET
				enabled = excluded.enabled, notify = excluded.notify, dry_run = excluded.dry_run, updated_at = excluded.updated_at,
				dedup_enabled = excluded.dedup_enabled, dedup_scope = excluded.dedup_scope, dedup_threshold = excluded.dedup_threshold,
				dedup_connection_id = excluded.dedup_connection_id, dedup_dry_run = excluded.dedup_dry_run`,
			sq.PP{"pid": m.PlaylistID, "en": boolInt(m.Enabled), "nt": boolInt(m.Notify), "dry": boolInt(m.DryRun), "t": m.UpdatedAt.UnixMilli(),
				"den": boolInt(m.DedupEnabled), "dsc": string(m.DedupScope), "dth": m.DedupThreshold, "dcn": m.DedupConnectionID, "ddry": boolInt(m.DedupDryRun)}); err != nil {
			return dbErr(err, "failed to save playlist download")
		}
		existing, err := sq.QueryAll[models.DownloadTask](ctx, q, "SELECT * FROM download_tasks WHERE playlist_id = :pid", sq.PP{"pid": m.PlaylistID}, sq.SModeExtended, sq.Safe)
		if err != nil {
			return dbErr(err, "failed to query download tasks")
		}
		keep := map[models.DownloadTaskID]bool{}
		for _, t := range tasks {
			keep[t.ID] = true
		}
		// deletes first: a renamed task may take over the name of a removed one
		for _, t := range existing {
			if !keep[t.ID] {
				if _, err := q.Exec(ctx, "DELETE FROM download_tasks WHERE id = :id", sq.PP{"id": t.ID}); err != nil {
					return dbErr(err, "failed to delete download task")
				}
			}
		}
		known := map[models.DownloadTaskID]bool{}
		for _, t := range existing {
			known[t.ID] = true
		}
		// two passes avoid UNIQUE (playlist_id, name) conflicts when tasks swap names
		for _, t := range tasks {
			if known[t.ID] {
				if _, err := q.Exec(ctx, "UPDATE download_tasks SET name = :n WHERE id = :id", sq.PP{"id": t.ID, "n": "\x00" + string(t.ID)}); err != nil {
					return dbErr(err, "failed to rename download task")
				}
			}
		}
		for _, t := range tasks {
			t.PlaylistID = m.PlaylistID
			pp := sq.PP{
				"id": t.ID, "pid": t.PlaylistID, "n": t.Name, "en": boolInt(t.Enabled), "sort": t.Sort, "preset": t.PresetID,
				"tpl": t.OutputTemplate, "tc": t.TargetConnectionID, "tp": t.TargetPath, "ac": t.ArchiveConnectionID, "ap": t.ArchivePath,
				"t": t.UpdatedAt.UnixMilli(), "c": t.CreatedAt.UnixMilli(),
			}
			sqlstr := `UPDATE download_tasks SET name = :n, enabled = :en, sort = :sort, preset_id = :preset, output_template = :tpl,
				target_connection_id = :tc, target_path = :tp, archive_connection_id = :ac, archive_path = :ap, updated_at = :t
				WHERE id = :id AND playlist_id = :pid`
			if !known[t.ID] {
				sqlstr = `INSERT INTO download_tasks (id, playlist_id, name, enabled, sort, preset_id, output_template, target_connection_id,
				                                      target_path, archive_connection_id, archive_path, created_at, updated_at)
					VALUES (:id, :pid, :n, :en, :sort, :preset, :tpl, :tc, :tp, :ac, :ap, :c, :t)`
			}
			if _, err := q.Exec(ctx, sqlstr, pp); err != nil {
				return dbErr(err, "failed to save download task")
			}
		}
		return nil
	})
}

// SetDownloadTaskResult records a finished run of a task: errText nil = success.
func (d *Database) SetDownloadTaskResult(ctx context.Context, id models.DownloadTaskID, at time.Time, errText *string) error {
	sqlstr := "UPDATE download_tasks SET last_run_at = :t, last_error = :e WHERE id = :id"
	if errText == nil {
		sqlstr = "UPDATE download_tasks SET last_run_at = :t, last_success_at = :t, last_error = NULL WHERE id = :id"
	}
	_, err := d.exec(ctx, sqlstr, sq.PP{"id": id, "t": at.UnixMilli(), "e": errText})
	return err
}

// CountTasksByPreset returns the number of download tasks per preset.
func (d *Database) CountTasksByPreset(ctx context.Context) (map[models.PresetID]int64, error) {
	type row struct {
		PresetID models.PresetID `db:"preset_id"`
		N        int64           `db:"n"`
	}
	rows, err := sq.QueryAll[row](ctx, d.sq, "SELECT preset_id, COUNT(*) AS n FROM download_tasks GROUP BY preset_id", sq.PP{}, sq.SModeFast, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to count tasks by preset")
	}
	res := make(map[models.PresetID]int64, len(rows))
	for _, r := range rows {
		res[r.PresetID] = r.N
	}
	return res, nil
}

// SetDownloadArchiveIDs replaces the recorded archive content of a task.
func (d *Database) SetDownloadArchiveIDs(ctx context.Context, id models.DownloadTaskID, videoIDs []string) error {
	return d.Tx(ctx, func(q sq.Queryable) error {
		if _, err := q.Exec(ctx, "DELETE FROM download_archive_ids WHERE task_id = :id", sq.PP{"id": id}); err != nil {
			return dbErr(err, "failed to clear archive ids")
		}
		for _, v := range videoIDs {
			if _, err := q.Exec(ctx, "INSERT OR IGNORE INTO download_archive_ids (task_id, video_id) VALUES (:id, :v)", sq.PP{"id": id, "v": v}); err != nil {
				return dbErr(err, "failed to insert archive id")
			}
		}
		return nil
	})
}

// ArchivedVideoIDs returns the YouTube video ids in the archive of any download task of the playlist.
func (d *Database) ArchivedVideoIDs(ctx context.Context, pid models.PlaylistID) (map[string]bool, error) {
	type row struct {
		VideoID string `db:"video_id"`
	}
	rows, err := sq.QueryAll[row](ctx, d.sq, "SELECT DISTINCT a.video_id FROM download_archive_ids a JOIN download_tasks t ON t.id = a.task_id WHERE t.playlist_id = :pid",
		sq.PP{"pid": pid}, sq.SModeFast, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to list archived video ids")
	}
	res := make(map[string]bool, len(rows))
	for _, r := range rows {
		res[r.VideoID] = true
	}
	return res, nil
}
