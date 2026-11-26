package db

import (
	"context"
	"time"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

// EnsureSchedule inserts s unless a schedule with its key exists; an existing one keeps its cron and state.
func (d *Database) EnsureSchedule(ctx context.Context, s models.Schedule) error {
	_, err := d.exec(ctx, `
		INSERT INTO schedules (key, job_type, params, playlist_id, cron, enabled, created_at, updated_at)
		VALUES (:k, :jt, :p, :pid, :c, :e, :t, :t)
		ON CONFLICT (key) DO NOTHING`,
		sq.PP{"k": s.Key, "jt": s.JobType, "p": s.Params, "pid": s.PlaylistID, "c": s.Cron, "e": s.Enabled, "t": time.Now().UnixMilli()})
	return err
}

func (d *Database) ListSchedules(ctx context.Context) ([]models.Schedule, error) {
	r, err := sq.QueryAll[models.Schedule](ctx, d.sq, "SELECT * FROM schedules ORDER BY key", sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query schedules")
	}
	return r, nil
}

func (d *Database) GetSchedule(ctx context.Context, key string) (*models.Schedule, error) {
	r, err := sq.QuerySingleOpt[models.Schedule](ctx, d.sq, "SELECT * FROM schedules WHERE key = :k", sq.PP{"k": key}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query schedule")
	}
	return r, nil
}

// UpsertSchedule inserts s or replaces type, params, playlist, cron and enabled flag of the existing one and resets
// its next run; run history is kept.
func (d *Database) UpsertSchedule(ctx context.Context, s models.Schedule, next *time.Time) error {
	_, err := d.exec(ctx, `
		INSERT INTO schedules (key, job_type, params, playlist_id, cron, enabled, next_run_at, created_at, updated_at)
		VALUES (:k, :jt, :p, :pid, :c, :e, :n, :t, :t)
		ON CONFLICT (key) DO UPDATE SET job_type = excluded.job_type, params = excluded.params, playlist_id = excluded.playlist_id,
			cron = excluded.cron, enabled = excluded.enabled, next_run_at = excluded.next_run_at, updated_at = excluded.updated_at`,
		sq.PP{"k": s.Key, "jt": s.JobType, "p": s.Params, "pid": s.PlaylistID, "c": s.Cron, "e": boolInt(s.Enabled), "n": unixMilliPtr(next), "t": time.Now().UnixMilli()})
	return err
}

// UpdateScheduleConfig changes cron and enabled flag and resets the next run.
func (d *Database) UpdateScheduleConfig(ctx context.Context, key string, cron string, enabled bool, next *time.Time) error {
	_, err := d.exec(ctx, "UPDATE schedules SET cron = :c, enabled = :e, next_run_at = :n, updated_at = :t WHERE key = :k",
		sq.PP{"k": key, "c": cron, "e": enabled, "n": unixMilliPtr(next), "t": time.Now().UnixMilli()})
	return err
}

func (d *Database) SetScheduleNextRun(ctx context.Context, key string, next *time.Time) error {
	_, err := d.exec(ctx, "UPDATE schedules SET next_run_at = :n WHERE key = :k", sq.PP{"k": key, "n": unixMilliPtr(next)})
	return err
}

func (d *Database) MarkScheduleRun(ctx context.Context, key string, at time.Time, next *time.Time, jobID models.JobID) error {
	_, err := d.exec(ctx, "UPDATE schedules SET last_run_at = :t, next_run_at = :n, last_job_id = :j WHERE key = :k",
		sq.PP{"k": key, "t": at.UnixMilli(), "n": unixMilliPtr(next), "j": jobID})
	return err
}

func (d *Database) MarkScheduleSuccess(ctx context.Context, key string, at time.Time) error {
	_, err := d.exec(ctx, "UPDATE schedules SET last_success_at = :t WHERE key = :k", sq.PP{"k": key, "t": at.UnixMilli()})
	return err
}

func unixMilliPtr(t *time.Time) *int64 {
	if t == nil {
		return nil
	}
	return new(t.UnixMilli())
}
