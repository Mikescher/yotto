package models

import "time"

type Event struct {
	ID         EventID    `db:"id"`
	Type       EventType  `db:"type"`
	PlaylistID *string    `db:"playlist_id"`
	VideoID    *string    `db:"video_id"`
	JobID      *string    `db:"job_id"`
	AccountID  *AccountID `db:"account_id"`
	Text       string     `db:"text"`
	Details    *string    `db:"details"`
	CreatedAt  time.Time  `db:"created_at"`
}
