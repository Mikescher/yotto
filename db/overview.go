package db

import (
	"context"
	"time"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

// PreviewCoverage counts present videos and those of them with a preview generated from the current file.
func (d *Database) PreviewCoverage(ctx context.Context) (withPreview int64, present int64, err error) {
	type row struct {
		Present int64 `db:"present"`
		Preview int64 `db:"preview"`
	}
	r, err := sq.QuerySingle[row](ctx, d.sq, `
		SELECT COUNT(*) AS present,
		       COALESCE(SUM(EXISTS (SELECT 1 FROM cache_entries c
		                            WHERE c.video_id = v.id AND c.kind = 'preview' AND c.path IS NOT NULL
		                              AND c.source_size = v.size AND c.source_mtime = v.mtime)), 0) AS preview
		FROM videos v WHERE v.missing_since IS NULL`, sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return 0, 0, dbErr(err, "failed to query preview coverage")
	}
	return r.Preview, r.Present, nil
}

func (d *Database) CacheSize(ctx context.Context) (int64, error) {
	return d.queryInt(ctx, "SELECT COALESCE(SUM(size), 0) FROM cache_entries WHERE path IS NOT NULL", sq.PP{})
}

// ListOpenJobFailures returns failed jobs since t that are the last finished (ok/failed) job of their key,
// i.e. failures not resolved by a later run; newest first.
func (d *Database) ListOpenJobFailures(ctx context.Context, since time.Time, excludeTypes []string, limit int) ([]models.Job, error) {
	pp := sq.PP{"since": since.UnixMilli(), "lim": limit}
	excl := ""
	if len(excludeTypes) > 0 {
		excl = " AND j.type NOT IN (" + inList(pp, "x", excludeTypes) + ")"
	}
	r, err := sq.QueryAll[models.Job](ctx, d.sq, `
		SELECT j.* FROM jobs j
		WHERE j.state = 'failed' AND j.finished_at >= :since`+excl+`
		  AND NOT EXISTS (SELECT 1 FROM jobs k WHERE k.key = j.key AND k.num > j.num AND k.state IN ('ok', 'failed'))
		ORDER BY j.num DESC LIMIT :lim`, pp, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query job failures")
	}
	return r, nil
}

// AccountNames maps every account ID to its name.
func (d *Database) AccountNames(ctx context.Context) (map[models.AccountID]string, error) {
	type row struct {
		ID   models.AccountID `db:"id"`
		Name string           `db:"name"`
	}
	r, err := sq.QueryAll[row](ctx, d.sq, "SELECT id, name FROM accounts", sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query accounts")
	}
	res := make(map[models.AccountID]string, len(r))
	for _, x := range r {
		res[x.ID] = x.Name
	}
	return res, nil
}
