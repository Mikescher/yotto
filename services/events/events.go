package events

import (
	"context"
	"encoding/json"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

type Service struct {
	db *db.Database
}

func New(d *db.Database) *Service {
	return &Service{db: d}
}

type Entry struct {
	Type       models.EventType
	Text       string
	PlaylistID *string
	VideoID    *string
	JobID      *string
	AccountID  *models.AccountID
	// marshalled to JSON
	Details any
}

func (s *Service) Write(ctx context.Context, e Entry) error {
	ev := models.Event{
		ID:         models.NewEventID(),
		Type:       e.Type,
		PlaylistID: e.PlaylistID,
		VideoID:    e.VideoID,
		JobID:      e.JobID,
		AccountID:  e.AccountID,
		Text:       e.Text,
		CreatedAt:  time.Now(),
	}

	if e.Details != nil {
		bin, err := json.Marshal(e.Details)
		if err != nil {
			return exerr.Wrap(err, "failed to marshal event details").WithType(yotto.ErrInternal).Str("type", string(e.Type)).Build()
		}
		ev.Details = new(string(bin))
	}

	if err := s.db.InsertEvent(ctx, ev); err != nil {
		return exerr.Wrap(err, "failed to write event").Str("type", string(e.Type)).Build()
	}
	return nil
}
