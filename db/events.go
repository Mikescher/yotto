package db

import (
	"context"
	"strings"
	"time"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

func (d *Database) InsertEvent(ctx context.Context, e models.Event) error {
	return d.InsertEventWithVideos(ctx, e, nil)
}

// InsertEventWithVideos writes the event and links every listed video to it (event_videos).
func (d *Database) InsertEventWithVideos(ctx context.Context, e models.Event, videos []models.VideoID) error {
	if len(videos) == 0 {
		if _, err := sq.InsertSingle(ctx, d.sq, "events", e); err != nil {
			return dbErr(err, "failed to insert event")
		}
		return nil
	}
	return d.Tx(ctx, func(q sq.Queryable) error {
		if _, err := sq.InsertSingle(ctx, q, "events", e); err != nil {
			return dbErr(err, "failed to insert event")
		}
		for _, v := range videos {
			if _, err := q.Exec(ctx, "INSERT OR IGNORE INTO event_videos (video_id, event_id) VALUES (:v, :e)", sq.PP{"v": v, "e": e.ID}); err != nil {
				return dbErr(err, "failed to link event video")
			}
		}
		return nil
	})
}

func (d *Database) ListRecentEvents(ctx context.Context, limit int) ([]models.Event, error) {
	return d.ListEvents(ctx, EventFilter{}, limit, 0)
}

type EventFilter struct {
	Types      []models.EventType
	PlaylistID string
	// Since is inclusive, Until exclusive; nil = open.
	Since *time.Time
	Until *time.Time
}

func (f EventFilter) where(pp sq.PP) string {
	where := []string{"1 = 1"}
	if len(f.Types) > 0 {
		where = append(where, "type IN ("+inList(pp, "t", f.Types)+")")
	}
	if f.PlaylistID != "" {
		pp["pid"] = f.PlaylistID
		where = append(where, "playlist_id = :pid")
	}
	if f.Since != nil {
		pp["since"] = f.Since.UnixMilli()
		where = append(where, "created_at >= :since")
	}
	if f.Until != nil {
		pp["until"] = f.Until.UnixMilli()
		where = append(where, "created_at < :until")
	}
	return strings.Join(where, " AND ")
}

// ListEvents returns matching events, newest first. Ties within a millisecond are broken by rowid (insertion order):
// event IDs are random.
func (d *Database) ListEvents(ctx context.Context, f EventFilter, limit int, offset int) ([]models.Event, error) {
	pp := sq.PP{"lim": limit, "off": offset}
	r, err := sq.QueryAll[models.Event](ctx, d.sq, "SELECT * FROM events WHERE "+f.where(pp)+" ORDER BY created_at DESC, rowid DESC LIMIT :lim OFFSET :off", pp, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query events")
	}
	return r, nil
}

func (d *Database) CountEvents(ctx context.Context, f EventFilter) (int64, error) {
	pp := sq.PP{}
	return d.queryInt(ctx, "SELECT COUNT(*) FROM events WHERE "+f.where(pp), pp)
}

// ListVideoEvents returns the events about one video, including summary events that cover it, newest first.
func (d *Database) ListVideoEvents(ctx context.Context, id models.VideoID, limit int) ([]models.Event, error) {
	r, err := sq.QueryAll[models.Event](ctx, d.sq, `
		SELECT * FROM events
		WHERE video_id = :v OR id IN (SELECT event_id FROM event_videos WHERE video_id = :v)
		ORDER BY created_at DESC, rowid DESC LIMIT :lim`, sq.PP{"v": id, "lim": limit}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, dbErr(err, "failed to query video events")
	}
	return r, nil
}
