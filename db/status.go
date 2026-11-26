package db

import (
	"context"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

func (d *Database) GetStatusState(ctx context.Context, key string) (*models.StatusState, error) {
	r, err := sq.QuerySingleOpt[models.StatusState](ctx, d.sq, "SELECT * FROM status_states WHERE key = :k", sq.PP{"k": key}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query status")
	}
	return r, nil
}

func (d *Database) ListStatusStates(ctx context.Context, onlyFailing bool) ([]models.StatusState, error) {
	q := "SELECT * FROM status_states"
	if onlyFailing {
		q += " WHERE failing = 1"
	}
	r, err := sq.QueryAll[models.StatusState](ctx, d.sq, q+" ORDER BY since DESC", sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query status")
	}
	return r, nil
}

func (d *Database) SaveStatusState(ctx context.Context, s models.StatusState) error {
	_, err := d.exec(ctx, `
		INSERT INTO status_states (key, kind, label, playlist_id, job_type, failing, error, since, last_at, last_job_id)
		VALUES (:k, :kind, :l, :pid, :jt, :f, :e, :s, :la, :j)
		ON CONFLICT (key) DO UPDATE SET kind = excluded.kind, label = excluded.label, playlist_id = excluded.playlist_id,
			job_type = excluded.job_type, failing = excluded.failing, error = excluded.error, since = excluded.since,
			last_at = excluded.last_at, last_job_id = excluded.last_job_id`,
		sq.PP{"k": s.Key, "kind": s.Kind, "l": s.Label, "pid": s.PlaylistID, "jt": s.JobType, "f": boolInt(s.Failing),
			"e": s.Error, "s": s.Since.UnixMilli(), "la": s.LastAt.UnixMilli(), "j": s.LastJobID})
	return err
}

func (d *Database) DeleteStatusState(ctx context.Context, key string) error {
	_, err := d.exec(ctx, "DELETE FROM status_states WHERE key = :k", sq.PP{"k": key})
	return err
}

// MarkScheduleSuccessFor sets last_success_at of every schedule that enqueues exactly this job type and params
// and returns their keys.
func (d *Database) MarkScheduleSuccessFor(ctx context.Context, jobType string, params string, at int64) ([]string, error) {
	type row struct {
		Key string `db:"key"`
	}
	rows, err := sq.QueryAll[row](ctx, d.sq, "SELECT key FROM schedules WHERE job_type = :jt AND params = :p", sq.PP{"jt": jobType, "p": params}, sq.SModeFast, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query schedules")
	}
	keys := make([]string, 0, len(rows))
	for _, r := range rows {
		if _, err := d.exec(ctx, "UPDATE schedules SET last_success_at = :t WHERE key = :k", sq.PP{"k": r.Key, "t": at}); err != nil {
			return nil, err
		}
		keys = append(keys, r.Key)
	}
	return keys, nil
}

// HasActiveJob reports whether a job of this type and params is queued or running.
func (d *Database) HasActiveJob(ctx context.Context, jobType string, params string) (bool, error) {
	n, err := d.queryInt(ctx, "SELECT COUNT(*) FROM jobs WHERE type = :t AND params = :p AND state IN ('queued', 'running')", sq.PP{"t": jobType, "p": params})
	return n > 0, err
}
