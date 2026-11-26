package db

import (
	"context"
	"time"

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

func (d *Database) ListCacheEntries(ctx context.Context, hash string) ([]models.CacheEntry, error) {
	if hash == "" {
		return nil, nil
	}
	r, err := sq.QueryAll[models.CacheEntry](ctx, d.sq, "SELECT * FROM cache_entries WHERE hash = :h ORDER BY kind, variant", sq.PP{"h": hash}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query cache entries")
	}
	return r, nil
}

// ListPlaylistCacheEntries returns the entries of the given kinds for the file hashes of all videos of a playlist.
func (d *Database) ListPlaylistCacheEntries(ctx context.Context, pid models.PlaylistID, kinds []models.CacheKind) ([]models.CacheEntry, error) {
	pp := sq.PP{"pid": pid}
	r, err := sq.QueryAll[models.CacheEntry](ctx, d.sq, `
		SELECT c.* FROM cache_entries c
		WHERE c.hash IN (SELECT file_hash FROM videos WHERE playlist_id = :pid AND file_hash IS NOT NULL)
		  AND c.kind IN (`+inList(pp, "k", kinds)+`)`, pp, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query cache entries")
	}
	return r, nil
}

func (d *Database) GetCacheEntry(ctx context.Context, hash string, kind models.CacheKind, variant string) (*models.CacheEntry, error) {
	if hash == "" {
		return nil, nil
	}
	r, err := sq.QuerySingleOpt[models.CacheEntry](ctx, d.sq, "SELECT * FROM cache_entries WHERE hash = :h AND kind = :k AND variant = :v",
		sq.PP{"h": hash, "k": kind, "v": variant}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query cache entry")
	}
	return r, nil
}

// UpsertCacheEntry inserts or replaces the entry; last_access_at is kept.
func (d *Database) UpsertCacheEntry(ctx context.Context, e models.CacheEntry) error {
	_, err := d.exec(ctx, `
		INSERT INTO cache_entries (hash, kind, variant, path, size, meta, error, created_at)
		VALUES (:h, :k, :v, :p, :sz, :m, :err, :at)
		ON CONFLICT (hash, kind, variant) DO UPDATE SET
			path = excluded.path, size = excluded.size, meta = excluded.meta, error = excluded.error, created_at = excluded.created_at`,
		sq.PP{
			"h": e.Hash, "k": e.Kind, "v": e.Variant, "p": e.Path, "sz": e.Size, "m": e.Meta, "err": e.Error,
			"at": e.CreatedAt.UnixMilli(),
		})
	return err
}

// MediaCoverage counts per playlist the present videos, those with a file hash, those with a thumbnail / preview
// (or a stored failure) for their file, and those with a probe of the current file.
type MediaCoverage struct {
	PlaylistID   models.PlaylistID `db:"playlist_id"`
	Videos       int64             `db:"videos"`
	Hashed       int64             `db:"hashed"`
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
		       COALESCE(SUM(v.file_hash IS NOT NULL), 0) AS hashed,
		       COALESCE(SUM(t.path IS NOT NULL), 0) AS thumbs,
		       COALESCE(SUM(t.hash IS NOT NULL AND t.path IS NULL), 0) AS thumb_errors,
		       COALESCE(SUM(p.path IS NOT NULL), 0) AS previews,
		       COALESCE(SUM(p.hash IS NOT NULL AND p.path IS NULL), 0) AS preview_errors,
		       COALESCE(SUM(pr.source_size = v.size AND pr.source_mtime = v.mtime), 0) AS probes
		FROM videos v
		LEFT JOIN cache_entries t ON t.hash = v.file_hash AND t.kind = 'thumb' AND t.variant = 's-' || v.thumb_sig
		LEFT JOIN cache_entries p ON p.hash = v.file_hash AND p.kind = 'preview' AND p.variant = ''
		LEFT JOIN video_probes pr ON pr.video_id = v.id
		WHERE v.missing_since IS NULL
		GROUP BY v.playlist_id`, sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query media coverage")
	}
	return r, nil
}

// TouchCacheEntry records an access for the LRU order.
func (d *Database) TouchCacheEntry(ctx context.Context, hash string, kind models.CacheKind, variant string, at time.Time) error {
	_, err := d.exec(ctx, "UPDATE cache_entries SET last_access_at = :at WHERE hash = :h AND kind = :k AND variant = :v",
		sq.PP{"h": hash, "k": kind, "v": variant, "at": at.UnixMilli()})
	return err
}

func (d *Database) DeleteCacheEntry(ctx context.Context, hash string, kind models.CacheKind, variant string) error {
	_, err := d.exec(ctx, "DELETE FROM cache_entries WHERE hash = :h AND kind = :k AND variant = :v",
		sq.PP{"h": hash, "k": kind, "v": variant})
	return err
}

// TranscodeCacheRow is a transcode entry together with the videos that have its file hash.
type TranscodeCacheRow struct {
	Hash         string     `db:"hash"`
	Variant      string     `db:"variant"`
	Path         *string    `db:"path"`
	Size         int64      `db:"size"`
	Meta         *string    `db:"meta"`
	Error        *string    `db:"error"`
	CreatedAt    time.Time  `db:"created_at"`
	LastAccessAt *time.Time `db:"last_access_at"`
	// Videos counts all rows with the hash (also missing ones), Present those on disk.
	Videos  int64 `db:"videos"`
	Present int64 `db:"present"`
	// VideoMTime is the newest mtime (unix millis) of those videos; nil without any.
	VideoMTime *int64 `db:"video_mtime"`
}

func (d *Database) ListTranscodeCache(ctx context.Context) ([]TranscodeCacheRow, error) {
	r, err := sq.QueryAll[TranscodeCacheRow](ctx, d.sq, `
		SELECT c.hash, c.variant, c.path, c.size, c.meta, c.error, c.created_at, c.last_access_at,
		       COUNT(v.id) AS videos, COALESCE(SUM(v.missing_since IS NULL), 0) AS present, MAX(v.mtime) AS video_mtime
		FROM cache_entries c LEFT JOIN videos v ON v.file_hash = c.hash
		WHERE c.kind = 'transcode'
		GROUP BY c.hash, c.variant`, sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query transcode cache")
	}
	return r, nil
}

// SetVideoHash stores the file hash computed for size/mtime, but only while the row still describes that file
// version; false means the scanner saw another version meanwhile.
func (d *Database) SetVideoHash(ctx context.Context, id models.VideoID, hash string, size int64, mtime time.Time) (bool, error) {
	n, err := d.exec(ctx, `
		UPDATE videos SET file_hash = :h, file_hash_size = :s, file_hash_mtime = :m
		WHERE id = :id AND size = :s AND mtime = :m`,
		sq.PP{"id": id, "h": hash, "s": size, "m": mtime.UnixMilli()})
	if err != nil {
		return false, err
	}
	return n > 0, nil
}
