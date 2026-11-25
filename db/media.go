package db

import (
	"context"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

func (d *Database) GetVideoProbe(ctx context.Context, id models.VideoID) (*models.VideoProbe, error) {
	r, err := sq.QuerySingleOpt[models.VideoProbe](ctx, d.sq, "SELECT * FROM video_probes WHERE video_id = :id", sq.PP{"id": id}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query video probe")
	}
	return r, nil
}

func (d *Database) ListVideoProbes(ctx context.Context, pid models.PlaylistID) ([]models.VideoProbe, error) {
	r, err := sq.QueryAll[models.VideoProbe](ctx, d.sq, "SELECT p.* FROM video_probes p JOIN videos v ON v.id = p.video_id WHERE v.playlist_id = :pid", sq.PP{"pid": pid}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query video probes")
	}
	return r, nil
}

func (d *Database) UpsertVideoProbe(ctx context.Context, p models.VideoProbe) error {
	_, err := d.exec(ctx, `
		INSERT INTO video_probes (video_id, source_size, source_mtime, duration, container, vcodec, acodec, width, height, fps, bitrate, error, probed_at)
		VALUES (:vid, :ss, :sm, :dur, :ct, :vc, :ac, :w, :h, :fps, :br, :err, :at)
		ON CONFLICT (video_id) DO UPDATE SET
			source_size = excluded.source_size, source_mtime = excluded.source_mtime, duration = excluded.duration,
			container = excluded.container, vcodec = excluded.vcodec, acodec = excluded.acodec, width = excluded.width,
			height = excluded.height, fps = excluded.fps, bitrate = excluded.bitrate, error = excluded.error, probed_at = excluded.probed_at`,
		sq.PP{
			"vid": p.VideoID, "ss": p.SourceSize, "sm": p.SourceMTime.UnixMilli(), "dur": p.Duration, "ct": p.Container,
			"vc": p.VCodec, "ac": p.ACodec, "w": p.Width, "h": p.Height, "fps": p.FPS, "br": p.Bitrate, "err": p.Error,
			"at": p.ProbedAt.UnixMilli(),
		})
	return err
}

func (d *Database) ListCacheEntries(ctx context.Context, id models.VideoID) ([]models.CacheEntry, error) {
	r, err := sq.QueryAll[models.CacheEntry](ctx, d.sq, "SELECT * FROM cache_entries WHERE video_id = :id ORDER BY kind, variant", sq.PP{"id": id}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query cache entries")
	}
	return r, nil
}

// ListPlaylistCacheEntries returns the entries of the given kinds for all videos of a playlist.
func (d *Database) ListPlaylistCacheEntries(ctx context.Context, pid models.PlaylistID, kinds []models.CacheKind) ([]models.CacheEntry, error) {
	pp := sq.PP{"pid": pid}
	r, err := sq.QueryAll[models.CacheEntry](ctx, d.sq, `
		SELECT c.* FROM cache_entries c JOIN videos v ON v.id = c.video_id
		WHERE v.playlist_id = :pid AND c.kind IN (`+inList(pp, "k", kinds)+`)`, pp, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query cache entries")
	}
	return r, nil
}

func (d *Database) GetCacheEntry(ctx context.Context, id models.VideoID, kind models.CacheKind, variant string) (*models.CacheEntry, error) {
	r, err := sq.QuerySingleOpt[models.CacheEntry](ctx, d.sq, "SELECT * FROM cache_entries WHERE video_id = :id AND kind = :k AND variant = :v",
		sq.PP{"id": id, "k": kind, "v": variant}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query cache entry")
	}
	return r, nil
}

// UpsertCacheEntry inserts or replaces the entry; last_access_at is kept.
func (d *Database) UpsertCacheEntry(ctx context.Context, e models.CacheEntry) error {
	_, err := d.exec(ctx, `
		INSERT INTO cache_entries (video_id, kind, variant, path, size, meta, source_size, source_mtime, error, created_at)
		VALUES (:vid, :k, :v, :p, :sz, :m, :ss, :sm, :err, :at)
		ON CONFLICT (video_id, kind, variant) DO UPDATE SET
			path = excluded.path, size = excluded.size, meta = excluded.meta, source_size = excluded.source_size,
			source_mtime = excluded.source_mtime, error = excluded.error, created_at = excluded.created_at`,
		sq.PP{
			"vid": e.VideoID, "k": e.Kind, "v": e.Variant, "p": e.Path, "sz": e.Size, "m": e.Meta, "ss": e.SourceSize,
			"sm": e.SourceMTime.UnixMilli(), "err": e.Error, "at": e.CreatedAt.UnixMilli(),
		})
	return err
}

// MediaCoverage counts per playlist the present videos and those with a current thumbnail / preview / probe
// (generated from the current file) and the failed ones.
type MediaCoverage struct {
	PlaylistID   models.PlaylistID `db:"playlist_id"`
	Videos       int64             `db:"videos"`
	Thumbs       int64             `db:"thumbs"`
	Previews     int64             `db:"previews"`
	ThumbErrors  int64             `db:"thumb_errors"`
	PreviewError int64             `db:"preview_errors"`
	Probes       int64             `db:"probes"`
}

func (d *Database) ListMediaCoverage(ctx context.Context) ([]MediaCoverage, error) {
	r, err := sq.QueryAll[MediaCoverage](ctx, d.sq, `
		SELECT v.playlist_id,
		       COUNT(*) AS videos,
		       COALESCE(SUM(t.path IS NOT NULL AND t.source_size = v.size AND t.source_mtime = v.mtime), 0) AS thumbs,
		       COALESCE(SUM(t.path IS NULL AND t.source_size = v.size AND t.source_mtime = v.mtime), 0) AS thumb_errors,
		       COALESCE(SUM(p.path IS NOT NULL AND p.source_size = v.size AND p.source_mtime = v.mtime), 0) AS previews,
		       COALESCE(SUM(p.path IS NULL AND p.source_size = v.size AND p.source_mtime = v.mtime), 0) AS preview_errors,
		       COALESCE(SUM(pr.source_size = v.size AND pr.source_mtime = v.mtime), 0) AS probes
		FROM videos v
		LEFT JOIN cache_entries t ON t.video_id = v.id AND t.kind = 'thumb' AND t.variant = 's'
		LEFT JOIN cache_entries p ON p.video_id = v.id AND p.kind = 'preview' AND p.variant = ''
		LEFT JOIN video_probes pr ON pr.video_id = v.id
		WHERE v.missing_since IS NULL
		GROUP BY v.playlist_id`, sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query media coverage")
	}
	return r, nil
}
