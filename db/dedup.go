package db

import (
	"context"
	"time"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

// DedupRefVideo is a library video as the dedup prefilter compares it.
type DedupRefVideo struct {
	ID         models.VideoID    `db:"id"`
	PlaylistID models.PlaylistID `db:"playlist_id"`
	YoutubeID  *string           `db:"youtube_id"`
	Title      string            `db:"title"`
	Uploader   *string           `db:"uploader"`
	Duration   *float64          `db:"duration"`
	UploadDate *string           `db:"upload_date"`
	DescHead   *string           `db:"desc_head"`
}

// ListDedupRefVideos returns the present videos of the given playlists' enabled libraries (nil = all enabled
// libraries).
func (d *Database) ListDedupRefVideos(ctx context.Context, pids []models.PlaylistID) ([]DedupRefVideo, error) {
	sqlstr := `
		SELECT v.id, v.playlist_id, v.youtube_id, v.title, v.uploader, v.duration, v.upload_date, substr(v.description, 1, 400) AS desc_head
		FROM videos v
		JOIN playlist_library l ON l.playlist_id = v.playlist_id AND l.enabled = 1
		WHERE v.missing_since IS NULL`
	pp := sq.PP{}
	if pids != nil {
		if len(pids) == 0 {
			return nil, nil
		}
		sqlstr += " AND v.playlist_id IN (" + inList(pp, "p", pids) + ")"
	}
	r, err := sq.QueryAll[DedupRefVideo](ctx, d.sq, sqlstr, pp, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query dedup reference videos")
	}
	return r, nil
}

// ListYTItemsAll returns the entries of every playlist's API state (one row per playlist and video).
func (d *Database) ListYTItemsAll(ctx context.Context) ([]models.YTItem, error) {
	r, err := sq.QueryAll[models.YTItem](ctx, d.sq, "SELECT * FROM yt_items", sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query yt items")
	}
	return r, nil
}

func (d *Database) ListDedupDecisions(ctx context.Context, pid models.PlaylistID, limit int) ([]models.DedupDecision, error) {
	r, err := sq.QueryAll[models.DedupDecision](ctx, d.sq,
		"SELECT * FROM dedup_decisions WHERE playlist_id = :pid ORDER BY updated_at DESC, id LIMIT :lim",
		sq.PP{"pid": pid, "lim": limit}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query dedup decisions")
	}
	return r, nil
}

// DedupCounts are the decisions of one playlist by outcome; Overridden counts all overridden ones.
type DedupCounts struct {
	Total      int64 `db:"total"`
	Duplicate  int64 `db:"duplicate"`
	Keep       int64 `db:"keep"`
	Error      int64 `db:"error"`
	Overridden int64 `db:"overridden"`
}

func (d *Database) CountDedupDecisions(ctx context.Context, pid models.PlaylistID) (DedupCounts, error) {
	r, err := sq.QuerySingle[DedupCounts](ctx, d.sq, `
		SELECT count(*) AS total,
		       coalesce(sum(decision = 'duplicate' AND overridden = 0), 0) AS duplicate,
		       coalesce(sum(decision = 'keep'), 0) AS keep,
		       coalesce(sum(decision = 'error'), 0) AS error,
		       coalesce(sum(overridden), 0) AS overridden
		FROM dedup_decisions WHERE playlist_id = :pid`, sq.PP{"pid": pid}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return DedupCounts{}, dbErr(err, "failed to count dedup decisions")
	}
	return r, nil
}

// ListPlaylistDedupDecisions returns all decisions of a playlist, for the download hook.
func (d *Database) ListPlaylistDedupDecisions(ctx context.Context, pid models.PlaylistID) ([]models.DedupDecision, error) {
	r, err := sq.QueryAll[models.DedupDecision](ctx, d.sq, "SELECT * FROM dedup_decisions WHERE playlist_id = :pid", sq.PP{"pid": pid}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query dedup decisions")
	}
	return r, nil
}

func (d *Database) GetDedupDecision(ctx context.Context, id models.DedupDecisionID) (*models.DedupDecision, error) {
	r, err := sq.QuerySingleOpt[models.DedupDecision](ctx, d.sq, "SELECT * FROM dedup_decisions WHERE id = :id", sq.PP{"id": id}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query dedup decision")
	}
	return r, nil
}

// SaveDedupDecision inserts the decision or replaces the evaluation of the stored one of the same task and video;
// override state and creation time of a stored one are kept. It returns the stored id.
func (d *Database) SaveDedupDecision(ctx context.Context, x models.DedupDecision) (models.DedupDecisionID, error) {
	var id models.DedupDecisionID
	err := d.Tx(ctx, func(q sq.Queryable) error {
		cur, err := sq.QuerySingleOpt[models.DedupDecision](ctx, q, "SELECT * FROM dedup_decisions WHERE task_id = :t AND video_id = :v",
			sq.PP{"t": x.TaskID, "v": x.VideoID}, sq.SModeExtended, sq.Safe)
		if err != nil {
			return dbErr(err, "failed to query dedup decision")
		}
		if cur == nil {
			id = x.ID
			if _, err := sq.InsertSingle(ctx, q, "dedup_decisions", x); err != nil {
				return dbErr(err, "failed to insert dedup decision")
			}
			return nil
		}
		id = cur.ID
		x.ID, x.CreatedAt = cur.ID, cur.CreatedAt
		x.Overridden, x.OverriddenAt, x.OverriddenBy, x.RestoredAt = cur.Overridden, cur.OverriddenAt, cur.OverriddenBy, cur.RestoredAt
		if x.ArchivedAt == nil {
			x.ArchivedAt = cur.ArchivedAt
		}
		if _, err := sq.UpdateSingle(ctx, q, "dedup_decisions", x, "id"); err != nil {
			return dbErr(err, "failed to update dedup decision")
		}
		return nil
	})
	return id, err
}

func (d *Database) SetDedupArchived(ctx context.Context, ids []models.DedupDecisionID, at time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	pp := sq.PP{"t": at.UnixMilli()}
	_, err := d.exec(ctx, "UPDATE dedup_decisions SET archived_at = :t, updated_at = :t WHERE id IN ("+inList(pp, "i", ids)+")", pp)
	return err
}

func (d *Database) SetDedupRestored(ctx context.Context, ids []models.DedupDecisionID, at time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	pp := sq.PP{"t": at.UnixMilli()}
	_, err := d.exec(ctx, "UPDATE dedup_decisions SET restored_at = :t, updated_at = :t WHERE id IN ("+inList(pp, "i", ids)+")", pp)
	return err
}

// OverrideDedup marks every not yet overridden decision of the video in the playlist as overridden and returns them.
func (d *Database) OverrideDedup(ctx context.Context, pid models.PlaylistID, videoID string, at time.Time, by *models.AccountID) ([]models.DedupDecision, error) {
	var res []models.DedupDecision
	err := d.Tx(ctx, func(q sq.Queryable) error {
		var err error
		res, err = sq.QueryAll[models.DedupDecision](ctx, q, "SELECT * FROM dedup_decisions WHERE playlist_id = :pid AND video_id = :v AND overridden = 0",
			sq.PP{"pid": pid, "v": videoID}, sq.SModeExtended, sq.Safe)
		if err != nil {
			return dbErr(err, "failed to query dedup decisions")
		}
		if _, err := q.Exec(ctx, "UPDATE dedup_decisions SET overridden = 1, overridden_at = :t, overridden_by = :by, updated_at = :t WHERE playlist_id = :pid AND video_id = :v AND overridden = 0",
			sq.PP{"pid": pid, "v": videoID, "t": at.UnixMilli(), "by": by}); err != nil {
			return dbErr(err, "failed to override dedup decisions")
		}
		return nil
	})
	return res, err
}
