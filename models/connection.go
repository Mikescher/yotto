package models

import "time"

type Connection struct {
	ID   ConnectionID   `db:"id"`
	Type ConnectionType `db:"type"`
	Name string         `db:"name"`
	// Config is the JSON object of the type's fields, secrets included.
	Config         string     `db:"config"`
	LastTestOK     *bool      `db:"last_test_ok"`
	LastTestResult *string    `db:"last_test_result"`
	LastTestAt     *time.Time `db:"last_test_at"`
	CreatedAt      time.Time  `db:"created_at"`
	UpdatedAt      time.Time  `db:"updated_at"`
}

// StatusState is the last known result of a monitored subject (see services/notify).
type StatusState struct {
	Key        string      `db:"key"`
	Kind       StatusKind  `db:"kind"`
	Label      string      `db:"label"`
	PlaylistID *PlaylistID `db:"playlist_id"`
	JobType    string      `db:"job_type"`
	Failing    bool        `db:"failing"`
	Error      *string     `db:"error"`
	Since      time.Time   `db:"since"`
	LastAt     time.Time   `db:"last_at"`
	LastJobID  *JobID      `db:"last_job_id"`
}
