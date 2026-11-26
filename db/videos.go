package db

import (
	"context"
	"strconv"
	"strings"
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

// UpdateVideo writes the scanned state of a video. The file hash is kept while size/mtime still match the ones it
// was computed for, else cleared; v's hash fields are ignored. Call it inside the scan's write transaction, so a
// hash stored meanwhile is not lost.
func UpdateVideo(ctx context.Context, q sq.Queryable, v models.Video) error {
	type hashRow struct {
		FileHash      *string `db:"file_hash"`
		FileHashSize  *int64  `db:"file_hash_size"`
		FileHashMTime *int64  `db:"file_hash_mtime"`
	}
	cur, err := sq.QuerySingleOpt[hashRow](ctx, q, "SELECT file_hash, file_hash_size, file_hash_mtime FROM videos WHERE id = :id", sq.PP{"id": v.ID}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return dbErr(err, "failed to query video")
	}
	v.FileHash, v.FileHashSize, v.FileHashMTime = nil, nil, nil
	if cur != nil && cur.FileHash != nil && cur.FileHashSize != nil && cur.FileHashMTime != nil &&
		*cur.FileHashSize == v.Size && *cur.FileHashMTime == v.MTime.UnixMilli() {
		v.FileHash, v.FileHashSize, v.FileHashMTime = cur.FileHash, cur.FileHashSize, new(time.UnixMilli(*cur.FileHashMTime))
	}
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

// videoListColumns select from videoListFrom; ffprobe values fill in what info.json does not have.
const videoListColumns = `v.id, v.playlist_id, v.rel_path, v.size, v.mtime, v.scan_sig, v.extractor, v.extractor_id, v.title, substr(v.description, 1, 240) AS desc_head,
	v.upload_date, COALESCE(v.duration, pr.duration) AS duration, v.uploader, v.view_count, COALESCE(v.width, pr.width) AS width,
	COALESCE(v.height, pr.height) AS height, v.thumb_path, v.first_seen_at,
	ts.created_at AS thumb_s_at, tm.created_at AS thumb_m_at, pv.created_at AS preview_at, pv.meta AS preview_meta`

const videoListFrom = `videos v
	LEFT JOIN video_probes pr ON pr.video_id = v.id
	LEFT JOIN cache_entries ts ON ts.hash = v.file_hash AND ts.kind = 'thumb' AND ts.variant = 's-' || v.thumb_sig AND ts.path IS NOT NULL
	LEFT JOIN cache_entries tm ON tm.hash = v.file_hash AND tm.kind = 'thumb' AND tm.variant = 'm-' || v.thumb_sig AND tm.path IS NOT NULL
	LEFT JOIN cache_entries pv ON pv.hash = v.file_hash AND pv.kind = 'preview' AND pv.variant = '' AND pv.path IS NOT NULL`

// ListLibraryVideos returns the videos of a playlist that are present on disk.
func (d *Database) ListLibraryVideos(ctx context.Context, pid models.PlaylistID) ([]models.VideoListItem, error) {
	r, err := sq.QueryAll[models.VideoListItem](ctx, d.sq, "SELECT "+videoListColumns+" FROM "+videoListFrom+" WHERE v.playlist_id = :pid AND v.missing_since IS NULL ORDER BY v.rel_path", sq.PP{"pid": pid}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query videos")
	}
	return r, nil
}

// SearchVideos finds present videos in the given playlists whose title, uploader, file path or extractor ID contain
// every term (folded like Fold, so case and diacritics are ignored). It returns at most limit rows and whether more matched.
func (d *Database) SearchVideos(ctx context.Context, terms []string, pids []models.PlaylistID, limit int) ([]models.VideoListItem, bool, error) {
	if len(terms) == 0 || len(pids) == 0 {
		return nil, false, nil
	}
	pp := sq.PP{"lim": limit + 1}
	in := make([]string, 0, len(pids))
	for i, pid := range pids {
		k := "p" + strconv.Itoa(i)
		pp[k] = pid
		in = append(in, ":"+k)
	}
	where := []string{"v.missing_since IS NULL", "v.playlist_id IN (" + strings.Join(in, ", ") + ")"}
	for i, t := range terms {
		k := "t" + strconv.Itoa(i)
		pp[k] = "%" + likeEscaper.Replace(Fold(t)) + "%"
		where = append(where, "yotto_fold(v.title || ' ' || COALESCE(v.uploader, '') || ' ' || v.rel_path || ' ' || COALESCE(v.extractor_id, '')) LIKE :"+k+` ESCAPE '\'`)
	}
	sqlstr := "SELECT " + videoListColumns + " FROM " + videoListFrom + " JOIN playlists p ON p.id = v.playlist_id WHERE " + strings.Join(where, " AND ") +
		" ORDER BY v.upload_date DESC, p.sort, v.rel_path LIMIT :lim"
	r, err := sq.QueryAll[models.VideoListItem](ctx, d.sq, sqlstr, pp, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, false, dbErr(err, "failed to search videos")
	}
	if len(r) > limit {
		return r[:limit], true, nil
	}
	return r, false, nil
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// VideoFile locates a video and its sidecars on disk.
type VideoFile struct {
	ID              models.VideoID    `db:"id"`
	PlaylistID      models.PlaylistID `db:"playlist_id"`
	RelPath         string            `db:"rel_path"`
	Size            int64             `db:"size"`
	MTime           time.Time         `db:"mtime"`
	ThumbPath       *string           `db:"thumb_path"`
	ThumbSig        *string           `db:"thumb_sig"`
	ScanSig         string            `db:"scan_sig"`
	FileHash        *string           `db:"file_hash"`
	MissingSince    *time.Time        `db:"missing_since"`
	Root            string            `db:"root"`
	PlaylistEnabled bool              `db:"playlist_enabled"`
	LibraryEnabled  bool              `db:"library_enabled"`
}

func (d *Database) GetVideoFile(ctx context.Context, id models.VideoID) (*VideoFile, error) {
	r, err := sq.QuerySingleOpt[VideoFile](ctx, d.sq, `
		SELECT v.id, v.playlist_id, v.rel_path, v.size, v.mtime, v.thumb_path, v.thumb_sig, v.scan_sig, v.file_hash, v.missing_since, l.path AS root,
		       p.enabled AS playlist_enabled, l.enabled AS library_enabled
		FROM videos v
		JOIN playlists p ON p.id = v.playlist_id
		JOIN playlist_library l ON l.playlist_id = v.playlist_id
		WHERE v.id = :id`, sq.PP{"id": id}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query video file")
	}
	return r, nil
}

type VideoDescHead struct {
	ID       models.VideoID `db:"id"`
	DescHead string         `db:"desc_head"`
}

// ListDescriptionHeads returns the description start of every present video that has one; the detailed view loads it on demand.
func (d *Database) ListDescriptionHeads(ctx context.Context, pid models.PlaylistID) ([]VideoDescHead, error) {
	r, err := sq.QueryAll[VideoDescHead](ctx, d.sq, "SELECT id, substr(description, 1, 240) AS desc_head FROM videos WHERE playlist_id = :pid AND missing_since IS NULL AND description IS NOT NULL AND description != ''", sq.PP{"pid": pid}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query descriptions")
	}
	return r, nil
}

// ClaimPlaylistLibrary is the first statement of a scan's write transaction: it takes SQLite's write lock, so the
// playlist cannot be deleted until the transaction ends, and reports whether its library module still exists.
func ClaimPlaylistLibrary(ctx context.Context, q sq.Queryable, pid models.PlaylistID) (bool, error) {
	res, err := q.Exec(ctx, "UPDATE playlist_library SET updated_at = updated_at WHERE playlist_id = :pid", sq.PP{"pid": pid})
	if err != nil {
		return false, dbErr(err, "failed to lock playlist library")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, dbErr(err, "failed to lock playlist library")
	}
	return n > 0, nil
}
