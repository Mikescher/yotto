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

// CacheKindStats aggregates the cache index of one playlist (or of the whole cache) and kind.
//   - Files/Size: entries with a file belonging to the playlist's file hashes, thumbnails only in the variants of
//     its videos' sources (a file shared by two playlists counts in both; the total counts it once).
//   - OK: present videos with a file (thumb: variant s of the current source; transcode: usable by the given
//     profile or legacy).
//   - Errors: present videos whose last attempt failed.
//   - Orphans/OrphanSize (total only): files no present video has (see cacheOwnerSQL), and transcodes no profile
//     uses any more.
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

// cacheUsableSQL: a file the player would use (transcodes: current profile and settings, or legacy).
const cacheUsableSQL = `(c.kind <> 'transcode' OR c.variant = 'legacy' OR (c.variant = :tv AND json_extract(c.meta, '$.sig') = :sig))`

// cacheOwnerSQL: video v has entry c, i.e. its file hash and, for thumbnails, the variant of its current source.
const cacheOwnerSQL = `v.file_hash = c.hash AND (c.kind <> 'thumb' OR c.variant IN ('s-' || v.thumb_sig, 'm-' || v.thumb_sig))`

// cacheOrphanSQL: what "Verwaiste löschen" removes (see media.orphanFile).
const cacheOrphanSQL = `(NOT EXISTS (SELECT 1 FROM videos v WHERE ` + cacheOwnerSQL + ` AND v.missing_since IS NULL) OR NOT ` + cacheUsableSQL + `)`

// CacheStats aggregates cache_entries per playlist and kind, for the cache page; tv/sig are variant and signature
// of the current transcode profile. Orphans are not assigned to playlists (see CacheTotals).
func (d *Database) CacheStats(ctx context.Context, tv string, sig string) ([]CacheKindStats, error) {
	files, err := sq.QueryAll[CacheKindStats](ctx, d.sq, `
		SELECT playlist_id, kind, COUNT(path) AS files,
		       COALESCE(SUM(CASE WHEN path IS NOT NULL THEN size END), 0) AS size,
		       0 AS ok, 0 AS errors, 0 AS orphans, 0 AS orphan_size
		FROM (SELECT pv.playlist_id, c.kind, c.path, c.size
		      FROM (SELECT DISTINCT playlist_id, file_hash FROM videos WHERE file_hash IS NOT NULL) pv
		      JOIN cache_entries c ON c.hash = pv.file_hash AND c.kind <> 'thumb'
		      UNION ALL
		      SELECT pv.playlist_id, c.kind, c.path, c.size
		      FROM (SELECT DISTINCT playlist_id, file_hash, thumb_sig FROM videos WHERE file_hash IS NOT NULL AND thumb_sig IS NOT NULL) pv
		      JOIN cache_entries c ON c.hash = pv.file_hash AND c.kind = 'thumb' AND c.variant IN ('s-' || pv.thumb_sig, 'm-' || pv.thumb_sig))
		GROUP BY playlist_id, kind`, sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to aggregate the cache index")
	}
	cover, err := sq.QueryAll[CacheKindStats](ctx, d.sq, `
		SELECT v.playlist_id, c.kind, 0 AS files, 0 AS size,
		       COALESCE(SUM(c.path IS NOT NULL AND `+cacheUsableSQL+`), 0) AS ok,
		       COALESCE(SUM(c.path IS NULL AND `+cacheUsableSQL+`), 0) AS errors,
		       0 AS orphans, 0 AS orphan_size
		FROM videos v JOIN cache_entries c ON c.hash = v.file_hash AND (c.kind <> 'thumb' OR c.variant = 's-' || v.thumb_sig)
		WHERE v.missing_since IS NULL AND v.file_hash IS NOT NULL
		GROUP BY v.playlist_id, c.kind`, sq.PP{"tv": tv, "sig": sig}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to aggregate the cache index")
	}
	type key struct {
		pid  models.PlaylistID
		kind models.CacheKind
	}
	idx := make(map[key]int, len(files))
	for i, f := range files {
		idx[key{f.PlaylistID, f.Kind}] = i
	}
	for _, c := range cover {
		i, ok := idx[key{c.PlaylistID, c.Kind}]
		if !ok {
			files = append(files, c)
			continue
		}
		files[i].OK, files[i].Errors = c.OK, c.Errors
	}
	return files, nil
}

// CacheTotals aggregates the whole index per kind (PlaylistID empty): files counted once, plus the orphans.
func (d *Database) CacheTotals(ctx context.Context, tv string, sig string) ([]CacheKindStats, error) {
	r, err := sq.QueryAll[CacheKindStats](ctx, d.sq, `
		SELECT '' AS playlist_id, c.kind, COUNT(c.path) AS files,
		       COALESCE(SUM(CASE WHEN c.path IS NOT NULL THEN c.size END), 0) AS size,
		       0 AS ok, 0 AS errors,
		       COALESCE(SUM(c.path IS NOT NULL AND `+cacheOrphanSQL+`), 0) AS orphans,
		       COALESCE(SUM(CASE WHEN c.path IS NOT NULL AND `+cacheOrphanSQL+` THEN c.size END), 0) AS orphan_size
		FROM cache_entries c
		GROUP BY c.kind`, sq.PP{"tv": tv, "sig": sig}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to aggregate the cache index")
	}
	return r, nil
}

// CacheFileRow is an indexed entry with the number of videos that have it (see cacheOwnerSQL).
type CacheFileRow struct {
	Hash      string           `db:"hash"`
	Kind      models.CacheKind `db:"kind"`
	Variant   string           `db:"variant"`
	Path      *string          `db:"path"`
	Size      int64            `db:"size"`
	Meta      *string          `db:"meta"`
	CreatedAt int64            `db:"created_at"`
	// Videos counts all rows that have the entry (also missing ones), Present those on disk.
	Videos  int64 `db:"videos"`
	Present int64 `db:"present"`
}

const cacheFileSelect = `
	SELECT c.hash, c.kind, c.variant, c.path, c.size, c.meta, c.created_at,
	       (SELECT COUNT(*) FROM videos v WHERE ` + cacheOwnerSQL + `) AS videos,
	       (SELECT COUNT(*) FROM videos v WHERE ` + cacheOwnerSQL + ` AND v.missing_since IS NULL) AS present
	FROM cache_entries c`

// ListCacheFiles returns every entry (also failures) with its video counts; times stay unix millis for comparison.
func (d *Database) ListCacheFiles(ctx context.Context) ([]CacheFileRow, error) {
	r, err := sq.QueryAll[CacheFileRow](ctx, d.sq, cacheFileSelect, sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to list cache entries")
	}
	return r, nil
}

// GetCacheFile is ListCacheFiles for one entry; nil if it does not exist.
func (d *Database) GetCacheFile(ctx context.Context, hash string, kind models.CacheKind, variant string) (*CacheFileRow, error) {
	r, err := sq.QuerySingleOpt[CacheFileRow](ctx, d.sq, cacheFileSelect+` WHERE c.hash = :h AND c.kind = :k AND c.variant = :v`,
		sq.PP{"h": hash, "k": kind, "v": variant}, sq.SModeExtended, sq.Safe)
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
func (d *Database) SetCacheEntrySize(ctx context.Context, hash string, kind models.CacheKind, variant string, size int64) error {
	_, err := d.exec(ctx, "UPDATE cache_entries SET size = :sz WHERE hash = :h AND kind = :k AND variant = :v",
		sq.PP{"h": hash, "k": kind, "v": variant, "sz": size})
	return err
}
