package db

import (
	"context"
	"strconv"
	"strings"
	"time"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

// EnqueueJob inserts j (state queued) unless a queued job with the same key exists; that one is returned instead,
// with its priority raised to j's if j's is higher. The bool reports whether j was inserted.
func (d *Database) EnqueueJob(ctx context.Context, j models.Job) (models.Job, bool, error) {
	var res models.Job
	var created bool
	err := d.Tx(ctx, func(q sq.Queryable) error {
		if j.Key != nil {
			ex, err := sq.QuerySingleOpt[models.Job](ctx, q, "SELECT * FROM jobs WHERE key = :k AND state = 'queued'", sq.PP{"k": *j.Key}, sq.SModeExtended, sq.Safe)
			if err != nil {
				return dbErr(err, "failed to query queued job")
			}
			if ex != nil {
				if j.Priority > ex.Priority {
					if _, err := q.Exec(ctx, "UPDATE jobs SET priority = :p WHERE id = :id", sq.PP{"p": j.Priority, "id": ex.ID}); err != nil {
						return dbErr(err, "failed to raise job priority")
					}
					ex.Priority = j.Priority
				}
				res = *ex
				return nil
			}
		}
		num, err := queryIntQ(ctx, q, "SELECT COALESCE(MAX(num), 0) + 1 FROM jobs", sq.PP{})
		if err != nil {
			return err
		}
		j.Num = num
		j.State = models.JobStateQueued
		if _, err := sq.InsertSingle(ctx, q, "jobs", j); err != nil {
			return dbErr(err, "failed to insert job")
		}
		res, created = j, true
		return nil
	})
	return res, created, err
}

func (d *Database) GetJob(ctx context.Context, id models.JobID) (*models.Job, error) {
	r, err := sq.QuerySingleOpt[models.Job](ctx, d.sq, "SELECT * FROM jobs WHERE id = :id", sq.PP{"id": id}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query job")
	}
	return r, nil
}

// NextQueuedJobs returns queued jobs of the given types in dispatch order.
func (d *Database) NextQueuedJobs(ctx context.Context, types []string, limit int) ([]models.Job, error) {
	if len(types) == 0 {
		return nil, nil
	}
	pp := sq.PP{"lim": limit}
	in := inList(pp, "t", types)
	r, err := sq.QueryAll[models.Job](ctx, d.sq, "SELECT * FROM jobs WHERE state = 'queued' AND type IN ("+in+") ORDER BY priority DESC, created_at, num LIMIT :lim", pp, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query queued jobs")
	}
	return r, nil
}

// QueuedJobByKey is the queued job with this key, nil if there is none.
func (d *Database) QueuedJobByKey(ctx context.Context, key string) (*models.Job, error) {
	r, err := sq.QuerySingleOpt[models.Job](ctx, d.sq, "SELECT * FROM jobs WHERE key = :k AND state = 'queued'", sq.PP{"k": key}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query queued job")
	}
	return r, nil
}

// UpdateQueuedJob replaces params and title of a job that is still queued; false if it is not.
func (d *Database) UpdateQueuedJob(ctx context.Context, id models.JobID, params string, title string) (bool, error) {
	n, err := d.exec(ctx, "UPDATE jobs SET params = :p, title = :t WHERE id = :id AND state = 'queued'", sq.PP{"id": id, "p": params, "t": title})
	return n > 0, err
}

// ClaimJob moves a queued job to running; false if it is no longer queued (e.g. cancelled meanwhile).
func (d *Database) ClaimJob(ctx context.Context, id models.JobID, now time.Time) (bool, error) {
	n, err := d.exec(ctx, "UPDATE jobs SET state = 'running', started_at = :t, progress = NULL, progress_text = NULL WHERE id = :id AND state = 'queued'",
		sq.PP{"id": id, "t": now.UnixMilli()})
	return n > 0, err
}

func (d *Database) SetJobProgress(ctx context.Context, id models.JobID, progress *float64, text *string) error {
	_, err := d.exec(ctx, "UPDATE jobs SET progress = :p, progress_text = :t WHERE id = :id AND state = 'running'", sq.PP{"id": id, "p": progress, "t": text})
	return err
}

// FinishJob sets the final state of a running job.
func (d *Database) FinishJob(ctx context.Context, id models.JobID, state models.JobState, progress *float64, progressText *string, result *string, errText *string, now time.Time) error {
	_, err := d.exec(ctx, `UPDATE jobs SET state = :s, progress = :p, progress_text = :pt, result = :r, error = :e, finished_at = :t WHERE id = :id AND state = 'running'`,
		sq.PP{"id": id, "s": state, "p": progress, "pt": progressText, "r": result, "e": errText, "t": now.UnixMilli()})
	return err
}

// CancelQueuedJob cancels a job that has not started yet; false if it is not queued.
func (d *Database) CancelQueuedJob(ctx context.Context, id models.JobID, reason string, now time.Time) (bool, error) {
	n, err := d.exec(ctx, "UPDATE jobs SET state = 'cancelled', error = :e, finished_at = :t WHERE id = :id AND state = 'queued'",
		sq.PP{"id": id, "e": reason, "t": now.UnixMilli()})
	return n > 0, err
}

// CancelRunningJobs marks every running job as cancelled; used at startup for jobs a previous process left behind.
func (d *Database) CancelRunningJobs(ctx context.Context, reason string, now time.Time) (int64, error) {
	return d.exec(ctx, "UPDATE jobs SET state = 'cancelled', error = :e, finished_at = :t WHERE state = 'running'",
		sq.PP{"e": reason, "t": now.UnixMilli()})
}

type JobFilter struct {
	Types  []string
	States []models.JobState
	Since  *time.Time
	Limit  int
}

// ListJobs returns the newest jobs first; active jobs are always included regardless of Since.
func (d *Database) ListJobs(ctx context.Context, f JobFilter) ([]models.Job, error) {
	pp := sq.PP{"lim": f.Limit}
	where := []string{"1 = 1"}
	if len(f.Types) > 0 {
		where = append(where, "type IN ("+inList(pp, "t", f.Types)+")")
	}
	if len(f.States) > 0 {
		where = append(where, "state IN ("+inList(pp, "s", f.States)+")")
	}
	if f.Since != nil {
		pp["since"] = f.Since.UnixMilli()
		where = append(where, "(created_at >= :since OR state IN ('queued', 'running'))")
	}
	r, err := sq.QueryAll[models.Job](ctx, d.sq, "SELECT * FROM jobs WHERE "+strings.Join(where, " AND ")+" ORDER BY num DESC LIMIT :lim", pp, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query jobs")
	}
	return r, nil
}

type JobCounts struct {
	Queued  int64
	Running int64
}

func (d *Database) CountActiveJobs(ctx context.Context) (JobCounts, error) {
	type row struct {
		State models.JobState `db:"state"`
		N     int64           `db:"n"`
	}
	r, err := sq.QueryAll[row](ctx, d.sq, "SELECT state, COUNT(*) AS n FROM jobs WHERE state IN ('queued', 'running') GROUP BY state", sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return JobCounts{}, dbErr(err, "failed to count jobs")
	}
	var c JobCounts
	for _, x := range r {
		switch x.State {
		case models.JobStateQueued:
			c.Queued = x.N
		case models.JobStateRunning:
			c.Running = x.N
		}
	}
	return c, nil
}

func (d *Database) CountFailedJobsSince(ctx context.Context, since time.Time) (int64, error) {
	return d.queryInt(ctx, "SELECT COUNT(*) FROM jobs WHERE state = 'failed' AND finished_at >= :t", sq.PP{"t": since.UnixMilli()})
}

// ActiveJobKeys maps the key of every queued or running job of the type to its state (running wins).
func (d *Database) ActiveJobKeys(ctx context.Context, typ string) (map[string]models.JobState, error) {
	type row struct {
		Key   string          `db:"key"`
		State models.JobState `db:"state"`
	}
	r, err := sq.QueryAll[row](ctx, d.sq, "SELECT key, state FROM jobs WHERE type = :t AND key IS NOT NULL AND state IN ('queued', 'running')", sq.PP{"t": typ}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query active jobs")
	}
	res := make(map[string]models.JobState, len(r))
	for _, x := range r {
		if res[x.Key] != models.JobStateRunning {
			res[x.Key] = x.State
		}
	}
	return res, nil
}

// PreviousFinishedJob is the last finished job with the same key before the given one.
func (d *Database) PreviousFinishedJob(ctx context.Context, key string, before models.Job) (*models.Job, error) {
	r, err := sq.QuerySingleOpt[models.Job](ctx, d.sq, "SELECT * FROM jobs WHERE key = :k AND id != :id AND finished_at IS NOT NULL AND state IN ('ok', 'failed') AND num < :num ORDER BY num DESC LIMIT 1",
		sq.PP{"k": key, "id": before.ID, "num": before.Num}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query previous job")
	}
	return r, nil
}

// DeleteFinishedJobsBefore deletes finished jobs that ended before t and returns their IDs (for the log files).
func (d *Database) DeleteFinishedJobsBefore(ctx context.Context, t time.Time) ([]models.JobID, error) {
	var ids []models.JobID
	err := d.Tx(ctx, func(q sq.Queryable) error {
		type row struct {
			ID models.JobID `db:"id"`
		}
		r, err := sq.QueryAll[row](ctx, q, "SELECT id FROM jobs WHERE state IN ('ok', 'failed', 'cancelled') AND finished_at < :t", sq.PP{"t": t.UnixMilli()}, sq.SModeExtended, sq.Safe)
		if err != nil {
			return dbErr(err, "failed to query old jobs")
		}
		if _, err := q.Exec(ctx, "DELETE FROM jobs WHERE state IN ('ok', 'failed', 'cancelled') AND finished_at < :t", sq.PP{"t": t.UnixMilli()}); err != nil {
			return dbErr(err, "failed to delete old jobs")
		}
		for _, x := range r {
			ids = append(ids, x.ID)
		}
		return nil
	})
	return ids, err
}

func inList[T any](pp sq.PP, prefix string, vals []T) string {
	keys := make([]string, 0, len(vals))
	for i, v := range vals {
		k := prefix + strconv.Itoa(i)
		pp[k] = v
		keys = append(keys, ":"+k)
	}
	return strings.Join(keys, ", ")
}

// JobStatesOf returns the state of each existing job among ids; deleted jobs are missing from the map.
func (d *Database) JobStatesOf(ctx context.Context, ids []models.JobID) (map[models.JobID]models.JobState, error) {
	type row struct {
		ID    models.JobID    `db:"id"`
		State models.JobState `db:"state"`
	}
	res := make(map[models.JobID]models.JobState, len(ids))
	for start := 0; start < len(ids); start += 500 {
		chunk := ids[start:min(start+500, len(ids))]
		pp := sq.PP{}
		r, err := sq.QueryAll[row](ctx, d.sq, "SELECT id, state FROM jobs WHERE id IN ("+inList(pp, "id", chunk)+")", pp, sq.SModeExtended, sq.Safe)
		if err != nil {
			return nil, dbErr(err, "failed to query job states")
		}
		for _, x := range r {
			res[x.ID] = x.State
		}
	}
	return res, nil
}
