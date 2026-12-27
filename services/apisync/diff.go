package apisync

import (
	"encoding/json"
	"sort"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/ordersync"
)

// Titles YouTube shows for entries whose video is gone; a change *to* one of them counts as a real removal.
var deletionMarkers = map[string]bool{"Deleted video": true, "Private video": true}

const reasonRemoved = "removed"

func IsDeletionMarker(title string) bool {
	return deletionMarkers[title]
}

// Entry is one playlist entry of a snapshot: from the API (with metadata) or from a TVC file (id and title only).
type Entry struct {
	VideoID       string
	Title         string
	ChannelID     string
	ChannelTitle  string
	PrivacyStatus string
	AddedAt       *time.Time
	PublishedAt   *time.Time
}

// Snapshot is the playlist as seen at one moment.
type Snapshot struct {
	Entries []Entry
	At      time.Time
	Source  string
}

type Change struct {
	VideoID  string `json:"yt"`
	Title    string `json:"title"`
	OldTitle string `json:"old_title,omitempty"`
	// Reason of a removal: reasonRemoved (id gone) or the marker title
	Reason string `json:"reason,omitempty"`
	// Readded: the video had been removed before
	Readded bool `json:"readded,omitempty"`
	// LastSeen of the previous state; identifies a removal for the notification id
	LastSeen time.Time `json:"-"`
	// Available: the video left the playlist but YouTube still has it (only set by verifyRemoved)
	Available bool `json:"available,omitempty"`
	// Notified: a notification was queued for this removal
	Notified bool `json:"-"`
}

// Diff is the result of comparing a snapshot with the stored state.
type Diff struct {
	// Initial: there was no stored state, the snapshot is the baseline
	Initial bool
	Added   []Change
	// Removed lists every real removal by the rule of tvc-youtube-playlists: the id is gone, or the title changed to a
	// deletion marker from a normal one. Already marked entries that stay marked are not listed again.
	Removed      []Change
	TitleChanged []Change
	Moved        []string
	// Prev and Cur are the present ids by first position, before and after.
	Prev []string
	Cur  []string

	// rows to store and title rows to open or extend
	items  []models.YTItem
	titles []db.YTTitleOp
}

func (d Diff) Changed() bool {
	return len(d.Added) > 0 || len(d.Removed) > 0 || len(d.TitleChanged) > 0 || len(d.Moved) > 0
}

// computeDiff compares snapshot s with the stored items of a playlist and derives the rows to store.
func computeDiff(pid models.PlaylistID, old []models.YTItem, s Snapshot) Diff {
	byID := make(map[string]models.YTItem, len(old))
	var prev []models.YTItem
	for _, it := range old {
		byID[it.VideoID] = it
		if it.RemovedAt == nil {
			prev = append(prev, it)
		}
	}
	sort.SliceStable(prev, func(i, j int) bool { return prev[i].Position < prev[j].Position })
	d := Diff{Initial: len(old) == 0}
	for _, it := range prev {
		d.Prev = append(d.Prev, it.VideoID)
	}

	type occ struct {
		entry     Entry
		positions []int
	}
	var order []string
	occs := map[string]*occ{}
	for i, e := range s.Entries {
		if o, ok := occs[e.VideoID]; ok {
			o.positions = append(o.positions, i)
			o.entry = e
			continue
		}
		occs[e.VideoID] = &occ{entry: e, positions: []int{i}}
		order = append(order, e.VideoID)
	}
	n := len(s.Entries)
	at := s.At

	for _, id := range order {
		o := occs[id]
		e := o.entry
		row, known := byID[id]
		if !known {
			row = models.YTItem{PlaylistID: pid, VideoID: id, Source: s.Source, FirstSeen: at}
		}
		present := known && row.RemovedAt == nil
		oldTitle := row.Title

		row.Position = o.positions[0]
		row.PositionRev = n - 1 - o.positions[0]
		row.ExtraPositions = nil
		if len(o.positions) > 1 {
			raw, _ := json.Marshal(o.positions[1:])
			row.ExtraPositions = new(string(raw))
		}
		row.Title = e.Title
		if e.ChannelID != "" || e.ChannelTitle != "" || s.Source == models.YTSourceAPI {
			row.ChannelID, row.ChannelTitle = e.ChannelID, e.ChannelTitle
		}
		if e.PrivacyStatus != "" {
			row.PrivacyStatus = e.PrivacyStatus
		}
		if e.AddedAt != nil {
			row.AddedAt = e.AddedAt
		}
		if e.PublishedAt != nil {
			row.PublishedAt = e.PublishedAt
		}
		row.LastSeen = at
		row.RemovedAt = nil
		row.RemovedAvailable = false
		if IsDeletionMarker(e.Title) {
			if row.UnavailableSince == nil || !present {
				row.UnavailableSince = &at
			}
		} else {
			row.UnavailableSince = nil
		}
		d.items = append(d.items, row)
		d.titles = append(d.titles, db.YTTitleOp{VideoID: id, Title: e.Title, New: !known || oldTitle != e.Title})

		switch {
		case !present:
			c := Change{VideoID: id, Title: e.Title, Readded: known}
			if known && oldTitle != e.Title {
				c.OldTitle = oldTitle
			}
			d.Added = append(d.Added, c)
		case oldTitle == e.Title:
		case IsDeletionMarker(e.Title) && !IsDeletionMarker(oldTitle):
			d.Removed = append(d.Removed, Change{VideoID: id, Title: oldTitle, Reason: e.Title, LastSeen: byID[id].LastSeen})
		default:
			d.TitleChanged = append(d.TitleChanged, Change{VideoID: id, Title: e.Title, OldTitle: oldTitle})
		}
	}

	for _, it := range prev {
		if _, ok := occs[it.VideoID]; ok {
			continue
		}
		d.Removed = append(d.Removed, Change{VideoID: it.VideoID, Title: it.Title, Reason: reasonRemoved, LastSeen: it.LastSeen})
		it.RemovedAt = &at
		it.RemovedAvailable = false
		d.items = append(d.items, it)
	}

	d.Cur = order
	if !d.Initial {
		d.Moved = ordersync.MovedIDs(d.Prev, d.Cur)
	}
	return d
}

// tvcVideos renders the present items in API order, a video listed twice at each of its positions.
func tvcVideos(items []models.YTItem) []tvcEntry {
	var res []tvcEntry
	for _, it := range items {
		if it.RemovedAt != nil {
			continue
		}
		res = append(res, tvcEntry{pos: it.Position, id: it.VideoID, title: it.Title})
		if it.ExtraPositions != nil {
			var extra []int
			_ = json.Unmarshal([]byte(*it.ExtraPositions), &extra)
			for _, p := range extra {
				res = append(res, tvcEntry{pos: p, id: it.VideoID, title: it.Title})
			}
		}
	}
	sort.SliceStable(res, func(i, j int) bool { return res[i].pos < res[j].pos })
	return res
}

type tvcEntry struct {
	pos   int
	id    string
	title string
}
