package db

import (
	"context"
	"time"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

func (d *Database) ListPlaylists(ctx context.Context) ([]models.Playlist, error) {
	r, err := sq.QueryAll[models.Playlist](ctx, d.sq, "SELECT * FROM playlists ORDER BY sort, group_name, name", sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query playlists")
	}
	return r, nil
}

func (d *Database) GetPlaylist(ctx context.Context, id models.PlaylistID) (*models.Playlist, error) {
	r, err := sq.QuerySingleOpt[models.Playlist](ctx, d.sq, "SELECT * FROM playlists WHERE id = :id", sq.PP{"id": id}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query playlist")
	}
	return r, nil
}

func (d *Database) GetPlaylistByName(ctx context.Context, group string, name string) (*models.Playlist, error) {
	r, err := sq.QuerySingleOpt[models.Playlist](ctx, d.sq, "SELECT * FROM playlists WHERE group_name = :g AND name = :n", sq.PP{"g": group, "n": name}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query playlist")
	}
	return r, nil
}

func (d *Database) NextPlaylistSort(ctx context.Context) (int64, error) {
	v, err := d.queryInt(ctx, "SELECT COALESCE(MAX(sort), 0) FROM playlists", sq.PP{})
	if err != nil {
		return 0, err
	}
	return v + 10, nil
}

// CreatePlaylist inserts the playlist and, if lib is non-nil, its library module.
func (d *Database) CreatePlaylist(ctx context.Context, p models.Playlist, lib *models.PlaylistLibrary) error {
	return d.Tx(ctx, func(q sq.Queryable) error {
		if _, err := sq.InsertSingle(ctx, q, "playlists", p); err != nil {
			return dbErr(err, "failed to insert playlist")
		}
		if lib != nil {
			if _, err := sq.InsertSingle(ctx, q, "playlist_library", *lib); err != nil {
				return dbErr(err, "failed to insert playlist library")
			}
		}
		return nil
	})
}

func (d *Database) UpdatePlaylist(ctx context.Context, p models.Playlist) error {
	if _, err := sq.UpdateSingle(ctx, d.sq, "playlists", p, "id"); err != nil {
		return dbErr(err, "failed to update playlist")
	}
	return nil
}

func (d *Database) DeletePlaylist(ctx context.Context, id models.PlaylistID) error {
	_, err := d.exec(ctx, "DELETE FROM playlists WHERE id = :id", sq.PP{"id": id})
	return err
}

// MovePlaylist swaps the sort index with the neighbour above (dir < 0) or below (dir > 0).
func (d *Database) MovePlaylist(ctx context.Context, id models.PlaylistID, dir int) error {
	return d.Tx(ctx, func(q sq.Queryable) error {
		all, err := sq.QueryAll[models.Playlist](ctx, q, "SELECT * FROM playlists ORDER BY sort, group_name, name", sq.PP{}, sq.SModeExtended, sq.Safe)
		if err != nil {
			return dbErr(err, "failed to query playlists")
		}
		idx := -1
		for i, p := range all {
			if p.ID == id {
				idx = i
			}
		}
		other := idx + dir
		if idx < 0 || other < 0 || other >= len(all) {
			return nil
		}
		all[idx], all[other] = all[other], all[idx]
		// renumber everything: duplicate sort values would make a plain swap a no-op
		for i, p := range all {
			if _, err := q.Exec(ctx, "UPDATE playlists SET sort = :s WHERE id = :id", sq.PP{"s": int64(i+1) * 10, "id": p.ID}); err != nil {
				return dbErr(err, "failed to update playlist sort")
			}
		}
		return nil
	})
}

func (d *Database) GetPlaylistLibrary(ctx context.Context, id models.PlaylistID) (*models.PlaylistLibrary, error) {
	r, err := sq.QuerySingleOpt[models.PlaylistLibrary](ctx, d.sq, "SELECT * FROM playlist_library WHERE playlist_id = :id", sq.PP{"id": id}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query playlist library")
	}
	return r, nil
}

func (d *Database) ListPlaylistLibraries(ctx context.Context) ([]models.PlaylistLibrary, error) {
	r, err := sq.QueryAll[models.PlaylistLibrary](ctx, d.sq, "SELECT l.* FROM playlist_library l JOIN playlists p ON p.id = l.playlist_id ORDER BY p.sort, p.group_name, p.name", sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query playlist libraries")
	}
	return r, nil
}

// SavePlaylistLibrary inserts or replaces the module config; scan status columns are kept.
func (d *Database) SavePlaylistLibrary(ctx context.Context, l models.PlaylistLibrary) error {
	_, err := d.exec(ctx, `
		INSERT INTO playlist_library (playlist_id, enabled, path, default_view, default_sort, default_width, default_play_mode,
		                              title_from_filename, recursion_depth, file_filter, pregen_thumbs, pregen_previews, pregen_transcodes, updated_at)
		VALUES (:pid, :en, :path, :view, :sort, :width, :mode, :tff, :rec, :filter, :pt, :pp, :ptc, :t)
		ON CONFLICT (playlist_id) DO UPDATE SET
			enabled = excluded.enabled, path = excluded.path, default_view = excluded.default_view, default_sort = excluded.default_sort,
			default_width = excluded.default_width, default_play_mode = excluded.default_play_mode, title_from_filename = excluded.title_from_filename,
			recursion_depth = excluded.recursion_depth, file_filter = excluded.file_filter, pregen_thumbs = excluded.pregen_thumbs,
			pregen_previews = excluded.pregen_previews, pregen_transcodes = excluded.pregen_transcodes, updated_at = excluded.updated_at`,
		sq.PP{
			"pid": l.PlaylistID, "en": boolInt(l.Enabled), "path": l.Path, "view": l.DefaultView, "sort": l.DefaultSort,
			"width": l.DefaultWidth, "mode": l.DefaultPlayMode, "tff": boolInt(l.TitleFromFilename), "rec": l.RecursionDepth,
			"filter": l.FileFilter, "pt": boolInt(l.PregenThumbs), "pp": boolInt(l.PregenPreviews), "ptc": boolInt(l.PregenTranscodes),
			"t": l.UpdatedAt.UnixMilli(),
		})
	return err
}

func (d *Database) SetLibraryScanResult(ctx context.Context, id models.PlaylistID, at time.Time, dur time.Duration, scanErr *string) error {
	_, err := d.exec(ctx, "UPDATE playlist_library SET last_scan_at = :at, last_scan_ms = :ms, last_scan_error = :err WHERE playlist_id = :id",
		sq.PP{"at": at.UnixMilli(), "ms": dur.Milliseconds(), "err": scanErr, "id": id})
	return err
}

type videoStatsRow struct {
	PlaylistID models.PlaylistID `db:"playlist_id"`
	Present    int64             `db:"present"`
	Missing    int64             `db:"missing"`
	Size       int64             `db:"size"`
}

func (d *Database) ListPlaylistOverviews(ctx context.Context) ([]models.PlaylistOverview, error) {
	pls, err := d.ListPlaylists(ctx)
	if err != nil {
		return nil, err
	}
	libs, err := d.ListPlaylistLibraries(ctx)
	if err != nil {
		return nil, err
	}
	stats, err := sq.QueryAll[videoStatsRow](ctx, d.sq, `
		SELECT playlist_id,
		       SUM(missing_since IS NULL)                          AS present,
		       SUM(missing_since IS NOT NULL)                      AS missing,
		       COALESCE(SUM(CASE WHEN missing_since IS NULL THEN size END), 0) AS size
		FROM videos GROUP BY playlist_id`, sq.PP{}, sq.SModeFast, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query video stats")
	}

	syncs, err := d.ListPlaylistAPISyncs(ctx)
	if err != nil {
		return nil, err
	}
	yt, err := d.CountYTItems(ctx)
	if err != nil {
		return nil, err
	}
	dls, err := d.ListPlaylistDownloads(ctx)
	if err != nil {
		return nil, err
	}
	tasks, err := d.ListDownloadTasks(ctx, nil)
	if err != nil {
		return nil, err
	}
	dlMap := make(map[models.PlaylistID]models.PlaylistDownload, len(dls))
	for _, m := range dls {
		dlMap[m.PlaylistID] = m
	}
	taskCount := map[models.PlaylistID]int{}
	for _, t := range tasks {
		taskCount[t.PlaylistID]++
	}
	syncMap := make(map[models.PlaylistID]models.PlaylistAPISync, len(syncs))
	for _, a := range syncs {
		syncMap[a.PlaylistID] = a
	}

	libMap := make(map[models.PlaylistID]models.PlaylistLibrary, len(libs))
	for _, l := range libs {
		libMap[l.PlaylistID] = l
	}
	statMap := make(map[models.PlaylistID]videoStatsRow, len(stats))
	for _, s := range stats {
		statMap[s.PlaylistID] = s
	}

	res := make([]models.PlaylistOverview, 0, len(pls))
	for _, p := range pls {
		o := models.PlaylistOverview{Playlist: p}
		if l, ok := libMap[p.ID]; ok {
			o.Library = &l
		}
		if s, ok := statMap[p.ID]; ok {
			o.VideoCount, o.MissingCount, o.TotalSize = s.Present, s.Missing, s.Size
		}
		if a, ok := syncMap[p.ID]; ok {
			o.APISync = &a
		}
		if m, ok := dlMap[p.ID]; ok {
			o.Download = &m
		}
		o.DownloadTasks = taskCount[p.ID]
		if c, ok := yt[p.ID]; ok {
			o.YTListed, o.YTGone = c.Present+c.Unavailable, c.Removed
		}
		res = append(res, o)
	}
	return res, nil
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
