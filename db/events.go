package db

import (
	"context"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

func (d *Database) InsertEvent(ctx context.Context, e models.Event) error {
	if _, err := sq.InsertSingle(ctx, d.sq, "events", e); err != nil {
		return dbErr(err, "failed to insert event")
	}
	return nil
}

func (d *Database) ListRecentEvents(ctx context.Context, limit int) ([]models.Event, error) {
	r, err := sq.QueryAll[models.Event](ctx, d.sq, "SELECT * FROM events ORDER BY created_at DESC, id DESC LIMIT :lim", sq.PP{"lim": limit}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query events")
	}
	return r, nil
}
