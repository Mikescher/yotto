package db

import (
	"context"
	"time"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

func (d *Database) GetPlaylistAPISync(ctx context.Context, pid models.PlaylistID) (*models.PlaylistAPISync, error) {
	r, err := sq.QuerySingleOpt[models.PlaylistAPISync](ctx, d.sq, "SELECT * FROM playlist_apisync WHERE playlist_id = :pid", sq.PP{"pid": pid}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query playlist api sync")
	}
	return r, nil
}

func (d *Database) ListPlaylistAPISyncs(ctx context.Context) ([]models.PlaylistAPISync, error) {
	r, err := sq.QueryAll[models.PlaylistAPISync](ctx, d.sq, "SELECT a.* FROM playlist_apisync a JOIN playlists p ON p.id = a.playlist_id ORDER BY p.sort, p.group_name, p.name", sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query playlist api syncs")
	}
	return r, nil
}

// SavePlaylistAPISyncConfig inserts or updates the configuration; the sync state is kept.
func (d *Database) SavePlaylistAPISyncConfig(ctx context.Context, a models.PlaylistAPISync) error {
	_, err := d.exec(ctx, `
		INSERT INTO playlist_apisync (playlist_id, enabled, connection_id, account_connection_id, reverse_order, notify, notify_verified, dry_run, tvc_enabled, tvc_connection_id, tvc_folder, updated_at)
		VALUES (:pid, :en, :cid, :acid, :rev, :nt, :nv, :dry, :tvc, :tcid, :tf, :t)
		ON CONFLICT (playlist_id) DO UPDATE SET
			enabled = excluded.enabled, connection_id = excluded.connection_id, account_connection_id = excluded.account_connection_id, reverse_order = excluded.reverse_order,
			notify = excluded.notify, notify_verified = excluded.notify_verified, dry_run = excluded.dry_run, tvc_enabled = excluded.tvc_enabled,
			tvc_connection_id = excluded.tvc_connection_id, tvc_folder = excluded.tvc_folder, updated_at = excluded.updated_at`,
		sq.PP{
			"pid": a.PlaylistID, "en": boolInt(a.Enabled), "cid": a.ConnectionID, "acid": a.AccountConnectionID, "rev": boolInt(a.ReverseOrder),
			"nt": boolInt(a.Notify), "nv": boolInt(a.NotifyVerified), "dry": boolInt(a.DryRun), "tvc": boolInt(a.TVCEnabled), "tcid": a.TVCConnectionID,
			"tf": a.TVCFolder, "t": a.UpdatedAt.UnixMilli(),
		})
	return err
}

// SetAPISyncResult records a finished sync: errText nil = success; changed bumps last_change_at.
func (d *Database) SetAPISyncResult(ctx context.Context, pid models.PlaylistID, at time.Time, errText *string, changed bool) error {
	sqlstr := "UPDATE playlist_apisync SET last_sync_at = :t, last_error = :e WHERE playlist_id = :pid"
	if errText == nil {
		sqlstr = "UPDATE playlist_apisync SET last_sync_at = :t, last_success_at = :t, last_error = NULL WHERE playlist_id = :pid"
		if changed {
			sqlstr = "UPDATE playlist_apisync SET last_sync_at = :t, last_success_at = :t, last_change_at = :t, last_error = NULL WHERE playlist_id = :pid"
		}
	}
	_, err := d.exec(ctx, sqlstr, sq.PP{"pid": pid, "t": at.UnixMilli(), "e": errText})
	return err
}

func (d *Database) SetAPISyncTVC(ctx context.Context, pid models.PlaylistID, file string, at time.Time) error {
	_, err := d.exec(ctx, "UPDATE playlist_apisync SET tvc_last_file = :f, tvc_last_at = :t WHERE playlist_id = :pid",
		sq.PP{"pid": pid, "f": file, "t": at.UnixMilli()})
	return err
}

// ListYTItems returns all items of a playlist, removed ones included, by position.
func (d *Database) ListYTItems(ctx context.Context, pid models.PlaylistID) ([]models.YTItem, error) {
	r, err := sq.QueryAll[models.YTItem](ctx, d.sq, "SELECT * FROM yt_items WHERE playlist_id = :pid ORDER BY position, video_id", sq.PP{"pid": pid}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query yt items")
	}
	return r, nil
}

func (d *Database) ListYTItemTitles(ctx context.Context, pid models.PlaylistID, videoID string) ([]models.YTItemTitle, error) {
	r, err := sq.QueryAll[models.YTItemTitle](ctx, d.sq, "SELECT * FROM yt_item_titles WHERE playlist_id = :pid AND video_id = :vid ORDER BY seen_from",
		sq.PP{"pid": pid, "vid": videoID}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query yt item titles")
	}
	return r, nil
}

// YTCounts are the numbers of a playlist's API state.
type YTCounts struct {
	PlaylistID  models.PlaylistID `db:"playlist_id"`
	Present     int64             `db:"present"`
	Unavailable int64             `db:"unavailable"`
	Removed     int64             `db:"removed"`
}

func (d *Database) CountYTItems(ctx context.Context) (map[models.PlaylistID]YTCounts, error) {
	rows, err := sq.QueryAll[YTCounts](ctx, d.sq, `
		SELECT playlist_id,
		       SUM(removed_at IS NULL AND unavailable_since IS NULL) AS present,
		       SUM(removed_at IS NULL AND unavailable_since IS NOT NULL) AS unavailable,
		       SUM(removed_at IS NOT NULL) AS removed
		FROM yt_items GROUP BY playlist_id`, sq.PP{}, sq.SModeFast, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to count yt items")
	}
	res := make(map[models.PlaylistID]YTCounts, len(rows))
	for _, r := range rows {
		res[r.PlaylistID] = r
	}
	return res, nil
}

// YTTitleOp records the title of an item at a sighting: a title different from the current row starts a new row,
// the same title extends the current one.
type YTTitleOp struct {
	VideoID string
	Title   string
	New     bool
}

// SaveYTItems writes the items (insert or full update) and their title rows in one transaction.
func (d *Database) SaveYTItems(ctx context.Context, pid models.PlaylistID, items []models.YTItem, titles []YTTitleOp, at time.Time, source string) error {
	return d.Tx(ctx, func(q sq.Queryable) error {
		for _, it := range items {
			if _, err := q.Exec(ctx, `
				INSERT INTO yt_items (playlist_id, video_id, position, position_rev, extra_positions, title, channel_id, channel_title,
				                      privacy_status, duration_ms, published_at, added_at, details_at, source, first_seen, last_seen,
				                      removed_at, removed_available, unavailable_since)
				VALUES (:pid, :vid, :pos, :rev, :xp, :title, :cid, :ct, :ps, :dur, :pub, :add, :det, :src, :fs, :ls, :rm, :ra, :un)
				ON CONFLICT (playlist_id, video_id) DO UPDATE SET
					position = excluded.position, position_rev = excluded.position_rev, extra_positions = excluded.extra_positions,
					title = excluded.title, channel_id = excluded.channel_id, channel_title = excluded.channel_title,
					privacy_status = excluded.privacy_status, duration_ms = excluded.duration_ms, published_at = excluded.published_at,
					added_at = excluded.added_at, details_at = excluded.details_at, last_seen = excluded.last_seen,
					removed_at = excluded.removed_at, removed_available = excluded.removed_available, unavailable_since = excluded.unavailable_since`,
				sq.PP{
					"pid": pid, "vid": it.VideoID, "pos": it.Position, "rev": it.PositionRev, "xp": it.ExtraPositions, "title": it.Title,
					"cid": it.ChannelID, "ct": it.ChannelTitle, "ps": it.PrivacyStatus, "dur": it.DurationMS,
					"pub": unixMilliPtr(it.PublishedAt), "add": unixMilliPtr(it.AddedAt), "det": unixMilliPtr(it.DetailsAt),
					"src": it.Source, "fs": it.FirstSeen.UnixMilli(), "ls": it.LastSeen.UnixMilli(),
					"rm": unixMilliPtr(it.RemovedAt), "ra": boolInt(it.RemovedAvailable), "un": unixMilliPtr(it.UnavailableSince),
				}); err != nil {
				return dbErr(err, "failed to save yt item")
			}
		}
		for _, op := range titles {
			pp := sq.PP{"pid": pid, "vid": op.VideoID, "title": op.Title, "t": at.UnixMilli(), "src": source}
			sqlstr := `UPDATE yt_item_titles SET seen_to = :t WHERE playlist_id = :pid AND video_id = :vid
				AND seen_from = (SELECT MAX(seen_from) FROM yt_item_titles WHERE playlist_id = :pid AND video_id = :vid)`
			if op.New {
				sqlstr = `INSERT INTO yt_item_titles (playlist_id, video_id, title, seen_from, seen_to, source) VALUES (:pid, :vid, :title, :t, :t, :src)
					ON CONFLICT (playlist_id, video_id, seen_from) DO UPDATE SET title = excluded.title, seen_to = excluded.seen_to`
			}
			if _, err := q.Exec(ctx, sqlstr, pp); err != nil {
				return dbErr(err, "failed to save yt item title")
			}
		}
		return nil
	})
}

// YTOrder is the current playlist order (removed videos left out) as video ids: ascending API position, or
// descending for playlists that grow at the top.
func (d *Database) YTOrder(ctx context.Context, pid models.PlaylistID, reverse bool) ([]string, error) {
	dir := "ASC"
	if reverse {
		dir = "DESC"
	}
	type row struct {
		VideoID string `db:"video_id"`
	}
	rows, err := sq.QueryAll[row](ctx, d.sq, "SELECT video_id FROM yt_items WHERE playlist_id = :pid AND removed_at IS NULL ORDER BY position "+dir+", video_id",
		sq.PP{"pid": pid}, sq.SModeFast, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query yt order")
	}
	res := make([]string, len(rows))
	for i, r := range rows {
		res[i] = r.VideoID
	}
	return res, nil
}

func (d *Database) AddAPIQuota(ctx context.Context, conn models.ConnectionID, day string, units int64) error {
	if units <= 0 {
		return nil
	}
	_, err := d.exec(ctx, `INSERT INTO api_quota (connection_id, day, units) VALUES (:c, :d, :u)
		ON CONFLICT (connection_id, day) DO UPDATE SET units = units + excluded.units`, sq.PP{"c": conn, "d": day, "u": units})
	return err
}

type APIQuota struct {
	ConnectionID models.ConnectionID `db:"connection_id"`
	Name         string              `db:"name"`
	Units        int64               `db:"units"`
}

// ListAPIQuota returns the units spent on day per connection (connections deleted since are named by their id).
func (d *Database) ListAPIQuota(ctx context.Context, day string) ([]APIQuota, error) {
	r, err := sq.QueryAll[APIQuota](ctx, d.sq, `SELECT q.connection_id, COALESCE(c.name, q.connection_id) AS name, q.units
		FROM api_quota q LEFT JOIN connections c ON c.id = q.connection_id WHERE q.day = :d ORDER BY name`, sq.PP{"d": day}, sq.SModeFast, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query api quota")
	}
	return r, nil
}

// YTSortKeys maps every video id the API ever listed for the playlist to its sort key in playlist order: the
// position, or for playlists that grow at the top the distance from the end. Removed videos keep their last key.
func (d *Database) YTSortKeys(ctx context.Context, pid models.PlaylistID, reverse bool) (map[string]int, error) {
	type row struct {
		VideoID string `db:"video_id"`
		Key     int    `db:"k"`
	}
	col := "position"
	if reverse {
		col = "position_rev"
	}
	rows, err := sq.QueryAll[row](ctx, d.sq, "SELECT video_id, "+col+" AS k FROM yt_items WHERE playlist_id = :pid", sq.PP{"pid": pid}, sq.SModeFast, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query yt sort keys")
	}
	res := make(map[string]int, len(rows))
	for _, r := range rows {
		res[r.VideoID] = r.Key
	}
	return res, nil
}

// VideosByYoutubeID maps the YouTube ids of a playlist's local videos to their video ids.
func (d *Database) VideosByYoutubeID(ctx context.Context, pid models.PlaylistID) (map[string][]models.VideoID, error) {
	type row struct {
		YoutubeID string         `db:"youtube_id"`
		ID        models.VideoID `db:"id"`
	}
	rows, err := sq.QueryAll[row](ctx, d.sq, "SELECT youtube_id, id FROM videos WHERE playlist_id = :pid AND youtube_id IS NOT NULL", sq.PP{"pid": pid}, sq.SModeFast, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query videos by youtube id")
	}
	res := map[string][]models.VideoID{}
	for _, r := range rows {
		res[r.YoutubeID] = append(res[r.YoutubeID], r.ID)
	}
	return res, nil
}

// ListPlaylistYTItemTitles returns the title rows of all items of a playlist by video and seen_from.
func (d *Database) ListPlaylistYTItemTitles(ctx context.Context, pid models.PlaylistID) ([]models.YTItemTitle, error) {
	r, err := sq.QueryAll[models.YTItemTitle](ctx, d.sq, "SELECT * FROM yt_item_titles WHERE playlist_id = :pid ORDER BY video_id, seen_from",
		sq.PP{"pid": pid}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query yt item titles")
	}
	return r, nil
}

// HasAPIYTData reports whether the API sync has stored anything for the playlist (a run, or rows of source api).
func (d *Database) HasAPIYTData(ctx context.Context, pid models.PlaylistID) (bool, error) {
	type row struct {
		N int64 `db:"n"`
	}
	r, err := sq.QuerySingle[row](ctx, d.sq, `SELECT
			(SELECT COUNT(*) FROM playlist_apisync WHERE playlist_id = :pid AND last_sync_at IS NOT NULL)
			+ (SELECT COUNT(*) FROM yt_items WHERE playlist_id = :pid AND source = 'api')
			+ (SELECT COUNT(*) FROM yt_item_titles WHERE playlist_id = :pid AND source = 'api') AS n`,
		sq.PP{"pid": pid}, sq.SModeFast, sq.Safe)
	if err != nil {
		return false, dbErr(err, "failed to query api sync state")
	}
	return r.N > 0, nil
}

// ReplaceYTHistory writes the complete state of a playlist's items (all columns, first_seen and source included) and
// replaces all its title rows, in one transaction. Items not listed are kept.
func (d *Database) ReplaceYTHistory(ctx context.Context, pid models.PlaylistID, items []models.YTItem, titles []models.YTItemTitle) error {
	return d.Tx(ctx, func(q sq.Queryable) error {
		for _, it := range items {
			if _, err := q.Exec(ctx, `
				INSERT INTO yt_items (playlist_id, video_id, position, position_rev, extra_positions, title, channel_id, channel_title,
				                      privacy_status, duration_ms, published_at, added_at, details_at, source, first_seen, last_seen,
				                      removed_at, removed_available, unavailable_since)
				VALUES (:pid, :vid, :pos, :rev, :xp, :title, :cid, :ct, :ps, :dur, :pub, :add, :det, :src, :fs, :ls, :rm, :ra, :un)
				ON CONFLICT (playlist_id, video_id) DO UPDATE SET
					position = excluded.position, position_rev = excluded.position_rev, extra_positions = excluded.extra_positions,
					title = excluded.title, channel_id = excluded.channel_id, channel_title = excluded.channel_title,
					privacy_status = excluded.privacy_status, duration_ms = excluded.duration_ms, published_at = excluded.published_at,
					added_at = excluded.added_at, details_at = excluded.details_at, source = excluded.source,
					first_seen = excluded.first_seen, last_seen = excluded.last_seen,
					removed_at = excluded.removed_at, removed_available = excluded.removed_available, unavailable_since = excluded.unavailable_since`,
				sq.PP{
					"pid": pid, "vid": it.VideoID, "pos": it.Position, "rev": it.PositionRev, "xp": it.ExtraPositions, "title": it.Title,
					"cid": it.ChannelID, "ct": it.ChannelTitle, "ps": it.PrivacyStatus, "dur": it.DurationMS,
					"pub": unixMilliPtr(it.PublishedAt), "add": unixMilliPtr(it.AddedAt), "det": unixMilliPtr(it.DetailsAt),
					"src": it.Source, "fs": it.FirstSeen.UnixMilli(), "ls": it.LastSeen.UnixMilli(),
					"rm": unixMilliPtr(it.RemovedAt), "ra": boolInt(it.RemovedAvailable), "un": unixMilliPtr(it.UnavailableSince),
				}); err != nil {
				return dbErr(err, "failed to save yt item")
			}
		}
		if _, err := q.Exec(ctx, "DELETE FROM yt_item_titles WHERE playlist_id = :pid", sq.PP{"pid": pid}); err != nil {
			return dbErr(err, "failed to clear yt item titles")
		}
		for _, t := range titles {
			if _, err := q.Exec(ctx, `INSERT INTO yt_item_titles (playlist_id, video_id, title, seen_from, seen_to, source)
				VALUES (:pid, :vid, :title, :from, :to, :src)`,
				sq.PP{"pid": pid, "vid": t.VideoID, "title": t.Title, "from": t.SeenFrom.UnixMilli(), "to": t.SeenTo.UnixMilli(), "src": t.Source}); err != nil {
				return dbErr(err, "failed to save yt item title")
			}
		}
		return nil
	})
}

// GetYTItem returns the entry of a video in a playlist's API state, nil if there is none.
func (d *Database) GetYTItem(ctx context.Context, pid models.PlaylistID, videoID string) (*models.YTItem, error) {
	r, err := sq.QuerySingleOpt[models.YTItem](ctx, d.sq, "SELECT * FROM yt_items WHERE playlist_id = :pid AND video_id = :vid",
		sq.PP{"pid": pid, "vid": videoID}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query yt item")
	}
	return r, nil
}
