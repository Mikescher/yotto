package db

import (
	"context"
	"time"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

// VideoScanState is what the scanner needs to decide whether a file changed.
type VideoScanState struct {
	ID           models.VideoID `db:"id"`
	RelPath      string         `db:"rel_path"`
	ScanSig      string         `db:"scan_sig"`
	Title        string         `db:"title"`
	MissingSince *time.Time     `db:"missing_since"`
	FirstSeenAt  time.Time      `db:"first_seen_at"`
}

func (d *Database) ListVideoScanStates(ctx context.Context, pid models.PlaylistID) ([]VideoScanState, error) {
	r, err := sq.QueryAll[VideoScanState](ctx, d.sq, "SELECT id, rel_path, scan_sig, title, missing_since, first_seen_at FROM videos WHERE playlist_id = :pid", sq.PP{"pid": pid}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query videos")
	}
	return r, nil
}

func InsertVideo(ctx context.Context, q sq.Queryable, v models.Video) error {
	if _, err := sq.InsertSingle(ctx, q, "videos", v); err != nil {
		return dbErr(err, "failed to insert video")
	}
	return nil
}

func UpdateVideo(ctx context.Context, q sq.Queryable, v models.Video) error {
	if _, err := sq.UpdateSingle(ctx, q, "videos", v, "id"); err != nil {
		return dbErr(err, "failed to update video")
	}
	return nil
}

func SetVideoPresent(ctx context.Context, q sq.Queryable, id models.VideoID) error {
	if _, err := q.Exec(ctx, "UPDATE videos SET missing_since = NULL WHERE id = :id", sq.PP{"id": id}); err != nil {
		return dbErr(err, "failed to update video")
	}
	return nil
}

func SetVideoMissing(ctx context.Context, q sq.Queryable, id models.VideoID, t time.Time) error {
	if _, err := q.Exec(ctx, "UPDATE videos SET missing_since = :t WHERE id = :id AND missing_since IS NULL", sq.PP{"t": t.UnixMilli(), "id": id}); err != nil {
		return dbErr(err, "failed to update video")
	}
	return nil
}

func (d *Database) GetVideo(ctx context.Context, id models.VideoID) (*models.Video, error) {
	r, err := sq.QuerySingleOpt[models.Video](ctx, d.sq, "SELECT * FROM videos WHERE id = :id", sq.PP{"id": id}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query video")
	}
	return r, nil
}

// ListVideos returns all videos of a playlist, including missing ones.
func (d *Database) ListVideos(ctx context.Context, pid models.PlaylistID) ([]models.Video, error) {
	r, err := sq.QueryAll[models.Video](ctx, d.sq, "SELECT * FROM videos WHERE playlist_id = :pid ORDER BY rel_path", sq.PP{"pid": pid}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query videos")
	}
	return r, nil
}

func (d *Database) CountVideoSidecarErrors(ctx context.Context, pid models.PlaylistID) (int64, error) {
	return d.queryInt(ctx, "SELECT COUNT(*) FROM videos WHERE playlist_id = :pid AND sidecar_error IS NOT NULL AND missing_since IS NULL", sq.PP{"pid": pid})
}
