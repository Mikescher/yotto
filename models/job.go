package models

import "time"

type Job struct {
	ID           JobID       `db:"id"`
	Num          int64       `db:"num"`
	Type         string      `db:"type"`
	Key          *string     `db:"key"`
	State        JobState    `db:"state"`
	Priority     int         `db:"priority"`
	Trigger      JobTrigger  `db:"trigger"`
	Title        string      `db:"title"`
	Params       string      `db:"params"`
	PlaylistID   *PlaylistID `db:"playlist_id"`
	VideoID      *VideoID    `db:"video_id"`
	AccountID    *AccountID  `db:"account_id"`
	ParentID     *JobID      `db:"parent_id"`
	RetryOf      *JobID      `db:"retry_of"`
	ScheduleKey  *string     `db:"schedule_key"`
	Progress     *float64    `db:"progress"`
	ProgressText *string     `db:"progress_text"`
	Result       *string     `db:"result"`
	Error        *string     `db:"error"`
	CreatedAt    time.Time   `db:"created_at"`
	StartedAt    *time.Time  `db:"started_at"`
	FinishedAt   *time.Time  `db:"finished_at"`
}

func (j Job) Active() bool {
	return j.State == JobStateQueued || j.State == JobStateRunning
}

// Duration is the run time so far (running) or in total (finished); zero while queued.
func (j Job) Duration(now time.Time) time.Duration {
	if j.StartedAt == nil {
		return 0
	}
	if j.FinishedAt != nil {
		return j.FinishedAt.Sub(*j.StartedAt)
	}
	return now.Sub(*j.StartedAt)
}

type Schedule struct {
	Key           string      `db:"key"`
	JobType       string      `db:"job_type"`
	Params        string      `db:"params"`
	PlaylistID    *PlaylistID `db:"playlist_id"`
	Cron          string      `db:"cron"`
	Enabled       bool        `db:"enabled"`
	NextRunAt     *time.Time  `db:"next_run_at"`
	LastRunAt     *time.Time  `db:"last_run_at"`
	LastSuccessAt *time.Time  `db:"last_success_at"`
	LastJobID     *JobID      `db:"last_job_id"`
	CreatedAt     time.Time   `db:"created_at"`
	UpdatedAt     time.Time   `db:"updated_at"`
}

// CacheEntry indexes one generated file below the cache dir; the cache page reads only this table.
type CacheEntry struct {
	VideoID      VideoID    `db:"video_id"`
	Kind         CacheKind  `db:"kind"`
	Variant      string     `db:"variant"`
	Path         *string    `db:"path"`
	Size         int64      `db:"size"`
	Meta         *string    `db:"meta"`
	SourceSize   int64      `db:"source_size"`
	SourceMTime  time.Time  `db:"source_mtime"`
	Error        *string    `db:"error"`
	CreatedAt    time.Time  `db:"created_at"`
	LastAccessAt *time.Time `db:"last_access_at"`
}
