package db

import (
	"context"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

// PlaylistVideoCount counts the videos of a playlist: present files and files marked missing.
type PlaylistVideoCount struct {
	PlaylistID models.PlaylistID `db:"playlist_id"`
	Present    int64             `db:"present"`
	Missing    int64             `db:"missing"`
}

func (d *Database) CountVideosPerPlaylist(ctx context.Context) ([]PlaylistVideoCount, error) {
	r, err := sq.QueryAll[PlaylistVideoCount](ctx, d.sq, `
		SELECT playlist_id, SUM(missing_since IS NULL) AS present, SUM(missing_since IS NOT NULL) AS missing
		FROM videos GROUP BY playlist_id`, sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to count videos")
	}
	return r, nil
}

// CacheKindStats aggregates the cache index of one playlist and kind.
//   - Files/Size: all entries with a file.
//   - OK: present videos with a current file (thumb: variant s; transcode: usable by the given profile or legacy).
//   - Errors: present videos whose last attempt for the current file failed.
//   - Orphans/OrphanSize: files of videos marked missing, and transcodes no profile uses any more.
type CacheKindStats struct {
	PlaylistID models.PlaylistID `db:"playlist_id"`
	Kind       models.CacheKind  `db:"kind"`
	Files      int64             `db:"files"`
	Size       int64             `db:"size"`
	OK         int64             `db:"ok"`
	Errors     int64             `db:"errors"`
	Orphans    int64             `db:"orphans"`
	OrphanSize int64             `db:"orphan_size"`
}

// cacheFreshSQL: the entry was made from the current file of its video.
const cacheFreshSQL = `(c.source_size = v.size AND c.source_mtime = v.mtime)`

// cacheUsableSQL: a file the player would use (transcodes: current profile and settings, or legacy).
const cacheUsableSQL = `(c.kind <> 'transcode' OR c.variant = 'legacy' OR (c.variant = :tv AND json_extract(c.meta, '$.sig') = :sig))`

// CacheStats aggregates cache_entries per playlist and kind, for the cache page; tv/sig are variant and signature
// of the current transcode profile. One pass over the index, no file system access.
func (d *Database) CacheStats(ctx context.Context, tv string, sig string) ([]CacheKindStats, error) {
	r, err := sq.QueryAll[CacheKindStats](ctx, d.sq, `
		SELECT v.playlist_id, c.kind,
		       COUNT(c.path) AS files,
		       COALESCE(SUM(CASE WHEN c.path IS NOT NULL THEN c.size END), 0) AS size,
		       COALESCE(SUM(c.path IS NOT NULL AND v.missing_since IS NULL AND (c.kind <> 'thumb' OR c.variant = 's') AND `+cacheFreshSQL+` AND `+cacheUsableSQL+`), 0) AS ok,
		       COALESCE(SUM(c.path IS NULL AND v.missing_since IS NULL AND (c.kind <> 'thumb' OR c.variant = 's') AND
		                     `+cacheFreshSQL+` AND `+cacheUsableSQL+`), 0) AS errors,
		       COALESCE(SUM(c.path IS NOT NULL AND (v.missing_since IS NOT NULL OR
		                     (c.kind = 'transcode' AND NOT (`+cacheFreshSQL+` AND `+cacheUsableSQL+`)))), 0) AS orphans,
		       COALESCE(SUM(CASE WHEN c.path IS NOT NULL AND (v.missing_since IS NOT NULL OR
		                     (c.kind = 'transcode' AND NOT (`+cacheFreshSQL+` AND `+cacheUsableSQL+`))) THEN c.size END), 0) AS orphan_size
		FROM cache_entries c JOIN videos v ON v.id = c.video_id
		GROUP BY v.playlist_id, c.kind`, sq.PP{"tv": tv, "sig": sig}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to aggregate the cache index")
	}
	return r, nil
}

// CacheFileRow is an indexed file with the state of its video.
type CacheFileRow struct {
	VideoID      models.VideoID    `db:"video_id"`
	PlaylistID   models.PlaylistID `db:"playlist_id"`
	Kind         models.CacheKind  `db:"kind"`
	Variant      string            `db:"variant"`
	Path         *string           `db:"path"`
	Size         int64             `db:"size"`
	Meta         *string           `db:"meta"`
	SourceSize   int64             `db:"source_size"`
	SourceMTime  int64             `db:"source_mtime"`
	CreatedAt    int64             `db:"created_at"`
	VideoSize    int64             `db:"video_size"`
	VideoMTime   int64             `db:"video_mtime"`
	VideoMissing *int64            `db:"video_missing"`
}

const cacheFileSelect = `
	SELECT c.video_id, v.playlist_id, c.kind, c.variant, c.path, c.size, c.meta, c.source_size, c.source_mtime, c.created_at,
	       v.size AS video_size, v.mtime AS video_mtime, v.missing_since AS video_missing
	FROM cache_entries c JOIN videos v ON v.id = c.video_id`

// ListCacheFiles returns every entry (also failures) with its video state; times stay unix millis for comparison.
func (d *Database) ListCacheFiles(ctx context.Context) ([]CacheFileRow, error) {
	r, err := sq.QueryAll[CacheFileRow](ctx, d.sq, cacheFileSelect, sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to list cache entries")
	}
	return r, nil
}

// GetCacheFile is ListCacheFiles for one entry; nil if it does not exist.
func (d *Database) GetCacheFile(ctx context.Context, id models.VideoID, kind models.CacheKind, variant string) (*CacheFileRow, error) {
	r, err := sq.QuerySingleOpt[CacheFileRow](ctx, d.sq, cacheFileSelect+` WHERE c.video_id = :id AND c.kind = :k AND c.variant = :v`,
		sq.PP{"id": id, "k": kind, "v": variant}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query cache entry")
	}
	return r, nil
}

// CachePathIndexed reports whether an entry references the file (path relative to the cache dir).
func (d *Database) CachePathIndexed(ctx context.Context, rel string) (bool, error) {
	n, err := d.queryInt(ctx, "SELECT COUNT(*) FROM cache_entries WHERE path = :p", sq.PP{"p": rel})
	return n > 0, err
}

// SetCacheEntrySize corrects the indexed size of a file.
func (d *Database) SetCacheEntrySize(ctx context.Context, id models.VideoID, kind models.CacheKind, variant string, size int64) error {
	_, err := d.exec(ctx, "UPDATE cache_entries SET size = :sz WHERE video_id = :id AND kind = :k AND variant = :v",
		sq.PP{"id": id, "k": kind, "v": variant, "sz": size})
	return err
}
