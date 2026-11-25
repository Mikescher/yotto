// Package events writes and reads the change log (table events).
package events

import (
	"context"
	"encoding/json"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/live"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

// LiveEvent is published on the broker after every written event.
const LiveEvent = "event"

type Service struct {
	db   *db.Database
	live *live.Broker
	now  func() time.Time
}

// New creates the service; lb may be nil (no live messages).
func New(d *db.Database, lb *live.Broker) *Service {
	return &Service{db: d, live: lb, now: time.Now}
}

type Entry struct {
	Type models.EventType
	// Text is English, like log messages; the UI labels the type in German.
	Text       string
	PlaylistID *string
	VideoID    *string
	// JobID and AccountID default to the job from the context (WithJob).
	JobID     *string
	AccountID *models.AccountID
	// marshalled to JSON
	Details any
	// Videos are linked to the event, so the history of each of them finds it (summary events).
	Videos []models.VideoID
}

type jobCtxKey struct{}

type jobCtx struct {
	jobID     string
	accountID *models.AccountID
}

// WithJob marks ctx as running inside a job: events written with it reference the job and its account.
func WithJob(ctx context.Context, jobID string, accountID *models.AccountID) context.Context {
	return context.WithValue(ctx, jobCtxKey{}, jobCtx{jobID: jobID, accountID: accountID})
}

func (s *Service) Write(ctx context.Context, e Entry) error {
	if jc, ok := ctx.Value(jobCtxKey{}).(jobCtx); ok {
		if e.JobID == nil {
			e.JobID = new(jc.jobID)
		}
		if e.AccountID == nil {
			e.AccountID = jc.accountID
		}
	}

	ev := models.Event{
		ID:         models.NewEventID(),
		Type:       e.Type,
		PlaylistID: e.PlaylistID,
		VideoID:    e.VideoID,
		JobID:      e.JobID,
		AccountID:  e.AccountID,
		Text:       e.Text,
		CreatedAt:  s.now(),
	}

	if e.Details != nil {
		bin, err := json.Marshal(e.Details)
		if err != nil {
			return exerr.Wrap(err, "failed to marshal event details").WithType(yotto.ErrInternal).Str("type", string(e.Type)).Build()
		}
		ev.Details = new(string(bin))
	}

	if err := s.db.InsertEventWithVideos(ctx, ev, e.Videos); err != nil {
		return exerr.Wrap(err, "failed to write event").Str("type", string(e.Type)).Build()
	}

	if s.live != nil {
		s.live.Publish(LiveEvent, liveMessage{ID: string(ev.ID), Type: ev.Type, PlaylistID: ev.PlaylistID})
	}
	return nil
}

type liveMessage struct {
	ID         string           `json:"id"`
	Type       models.EventType `json:"type"`
	PlaylistID *string          `json:"playlist"`
}

// VideoEvents is the history of one video (watch page, tab "Verlauf"), newest first.
func (s *Service) VideoEvents(ctx context.Context, id models.VideoID, limit int) ([]models.Event, error) {
	return s.db.ListVideoEvents(ctx, id, limit)
}
