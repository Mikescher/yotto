package library

import (
	"context"

	"yotto/models"
	"yotto/services/events"
)

type eventVideo struct {
	ID       models.VideoID `json:"id"`
	Title    string         `json:"title"`
	Path     string         `json:"path"`
	OldTitle string         `json:"oldTitle,omitempty"`
}

// writeScanEvents writes one event per video, or one summary per kind once a kind exceeds the batch threshold.
func (s *Service) writeScanEvents(ctx context.Context, pl models.Playlist, found, returned, missing, titles []eventVideo) error {
	groups := []struct {
		typ    models.EventType
		vids   []eventVideo
		single func(v eventVideo) string
	}{
		{models.EventVideoFound, found, func(v eventVideo) string { return "New video: " + v.Title }},
		{models.EventVideoReturned, returned, func(v eventVideo) string { return "Video is back: " + v.Title }},
		{models.EventVideoMissing, missing, func(v eventVideo) string { return "Video file disappeared: " + v.Title }},
		{models.EventVideoTitleChanged, titles, func(v eventVideo) string { return "Title changed: " + v.OldTitle + " → " + v.Title }},
	}

	b := s.events.NewBatch()
	pid := new(string(pl.ID))
	for _, g := range groups {
		for _, v := range g.vids {
			b.Add(events.Entry{
				Type:       g.typ,
				Text:       g.single(v),
				PlaylistID: pid,
				VideoID:    new(string(v.ID)),
				Details:    v,
			})
		}
	}
	// the scan is committed; its events must be written even if the job is being cancelled
	return b.Flush(context.WithoutCancel(ctx))
}
