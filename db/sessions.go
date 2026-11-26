package db

import (
	"context"
	"time"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

func (d *Database) CreateSession(ctx context.Context, s models.Session) error {
	if _, err := sq.InsertSingle(ctx, d.sq, "sessions", s); err != nil {
		return dbErr(err, "failed to insert session")
	}
	return nil
}

// GetSession returns nil for unknown and expired sessions.
func (d *Database) GetSession(ctx context.Context, tokenHash string, now time.Time) (*models.Session, error) {
	s, err := sq.QuerySingleOpt[models.Session](ctx, d.sq, "SELECT * FROM sessions WHERE token_hash = :h AND expires_at > :now", sq.PP{"h": tokenHash, "now": now.UnixMilli()}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query session")
	}
	return s, nil
}

func (d *Database) TouchSession(ctx context.Context, tokenHash string, lastSeen time.Time, expires time.Time) error {
	_, err := d.exec(ctx, "UPDATE sessions SET last_seen_at = :ls, expires_at = :ex WHERE token_hash = :h", sq.PP{"h": tokenHash, "ls": lastSeen.UnixMilli(), "ex": expires.UnixMilli()})
	return err
}

func (d *Database) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := d.exec(ctx, "DELETE FROM sessions WHERE token_hash = :h", sq.PP{"h": tokenHash})
	return err
}

func (d *Database) DeleteSessionsOfAccount(ctx context.Context, id models.AccountID) (int64, error) {
	return d.exec(ctx, "DELETE FROM sessions WHERE account_id = :id", sq.PP{"id": id})
}

func (d *Database) DeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error) {
	return d.exec(ctx, "DELETE FROM sessions WHERE expires_at <= :now", sq.PP{"now": now.UnixMilli()})
}

// DeleteOtherSessionsOfAccount ends all sessions of the account except the one with keepHash.
func (d *Database) DeleteOtherSessionsOfAccount(ctx context.Context, id models.AccountID, keepHash string) (int64, error) {
	return d.exec(ctx, "DELETE FROM sessions WHERE account_id = :id AND token_hash != :keep", sq.PP{"id": id, "keep": keepHash})
}

func (d *Database) CountSessionsOfAccount(ctx context.Context, id models.AccountID, now time.Time) (int64, error) {
	return d.queryInt(ctx, "SELECT COUNT(*) FROM sessions WHERE account_id = :id AND expires_at > :now", sq.PP{"id": id, "now": now.UnixMilli()})
}
