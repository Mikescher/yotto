package library

import (
	"context"
	"fmt"

	"yotto/models"
	"yotto/services/events"
)

// up to this many videos get one event each; more are written as one summary event per scan
const bulkEventThreshold = 10

// a summary event lists at most this many videos in its details
const bulkEventMaxVideos = 500

type eventVideo struct {
	ID       models.VideoID `json:"id"`
	Title    string         `json:"title"`
	Path     string         `json:"path"`
	OldTitle string         `json:"oldTitle,omitempty"`
}

func (s *Service) writeScanEvents(ctx context.Context, pl models.Playlist, found, returned, missing, titles []eventVideo) error {
	groups := []struct {
		typ    models.EventType
		vids   []eventVideo
		single func(v eventVideo) string
		bulk   string
	}{
		{models.EventVideoFound, found, func(v eventVideo) string { return "New video: " + v.Title }, "%d new videos"},
		{models.EventVideoReturned, returned, func(v eventVideo) string { return "Video is back: " + v.Title }, "%d videos are back"},
		{models.EventVideoMissing, missing, func(v eventVideo) string { return "Video file disappeared: " + v.Title }, "%d video files disappeared"},
		{models.EventVideoTitleChanged, titles, func(v eventVideo) string { return "Title changed: " + v.OldTitle + " → " + v.Title }, "%d titles changed"},
	}

	pid := new(string(pl.ID))
	for _, g := range groups {
		if len(g.vids) == 0 {
			continue
		}
		if len(g.vids) <= bulkEventThreshold {
			for _, v := range g.vids {
				if err := s.events.Write(ctx, events.Entry{
					Type:       g.typ,
					Text:       g.single(v),
					PlaylistID: pid,
					VideoID:    new(string(v.ID)),
					Details:    v,
				}); err != nil {
					return err
				}
			}
			continue
		}
		listed := g.vids[:min(len(g.vids), bulkEventMaxVideos)]
		if err := s.events.Write(ctx, events.Entry{
			Type:       g.typ,
			Text:       fmt.Sprintf(g.bulk, len(g.vids)),
			PlaylistID: pid,
			Details:    map[string]any{"count": len(g.vids), "videos": listed},
		}); err != nil {
			return err
		}
	}
	return nil
}
