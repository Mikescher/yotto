package models

import "time"

type Session struct {
	// SHA-256 (hex) of the cookie value; the raw token is never stored.
	TokenHash  string    `db:"token_hash"`
	AccountID  AccountID `db:"account_id"`
	CreatedAt  time.Time `db:"created_at"`
	ExpiresAt  time.Time `db:"expires_at"`
	LastSeenAt time.Time `db:"last_seen_at"`
	UserAgent  string    `db:"user_agent"`
	IP         string    `db:"ip"`
}
