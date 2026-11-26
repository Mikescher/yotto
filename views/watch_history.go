package views

import (
	"encoding/json"
	"slices"
	"time"

	"yotto/models"
	"yotto/services/apisync"
)

// WatchHistory is the content of the tab "Verlauf".
type WatchHistory struct {
	// Item is the entry of the video in the playlist's YouTube state; Titles its title rows, newest first.
	Item   *models.YTItem
	Titles []models.YTItemTitle
	Events []HistoryEvent
}

type HistoryEvent struct {
	models.Event
	// Notified: a removal the API sync sent a notification for
	Notified bool
}

func BuildWatchHistory(item *models.YTItem, titles []models.YTItemTitle, evs []models.Event) WatchHistory {
	h := WatchHistory{Item: item, Titles: slices.Clone(titles)}
	slices.Reverse(h.Titles)
	for _, e := range evs {
		he := HistoryEvent{Event: e}
		if e.Type == models.EventYTRemoved && e.Details != nil {
			var det struct {
				Notified bool `json:"notified"`
			}
			if json.Unmarshal([]byte(*e.Details), &det) == nil {
				he.Notified = det.Notified
			}
		}
		h.Events = append(h.Events, he)
	}
	return h
}

func histDate(t time.Time) string {
	return t.Local().Format("2006-01-02")
}

// titleSpan is "2023-03-30 – 2025-10-20", one date for a single sighting.
func titleSpan(t models.YTItemTitle) string {
	from, to := histDate(t.SeenFrom), histDate(t.SeenTo)
	if from == to {
		return from
	}
	return from + " – " + to
}

func ytSourceLabel(src string) string {
	if src == models.YTSourceImport {
		return "TVC-Historie"
	}
	return "API-Sync"
}

func isDeletionMarker(title string) bool {
	return apisync.IsDeletionMarker(title)
}
