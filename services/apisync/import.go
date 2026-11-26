package apisync

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/tvc"
)

// HistorySnapshot is one historical TVC file.
type HistorySnapshot struct {
	Name   string
	At     time.Time
	Videos []tvc.Video
}

// ImportResult summarises an import of TVC history.
type ImportResult struct {
	// Prepended: snapshots older than the stored state; Appended: newer ones replayed onto it
	Prepended int
	Appended  int
	// Covered: snapshots within the time span the database already holds; AfterSync: newer than the state of a
	// playlist the API sync already keeps; Skipped: empty snapshots
	Covered   []string
	AfterSync []string
	Skipped   []string
	// From and To are the times of the first and last applied snapshot.
	From, To time.Time
	// counted over all applied snapshots, the first one of an empty playlist excluded
	Added, Removed, TitleChanges int
	// state after the import
	Items, Present, Unavailable, Gone int
	TitleRows                         int
	Changed                           bool
}

func (r ImportResult) Applied() int {
	return r.Prepended + r.Appended
}

// history is the API state of a playlist held in memory while snapshots are replayed.
type history struct {
	pid    models.PlaylistID
	items  map[string]models.YTItem
	titles map[string][]models.YTItemTitle
}

func newHistory(pid models.PlaylistID) *history {
	return &history{pid: pid, items: map[string]models.YTItem{}, titles: map[string][]models.YTItemTitle{}}
}

func (h *history) list() []models.YTItem {
	return slices.Collect(maps.Values(h.items))
}

// apply runs the diff of the API sync against the state and stores the result like SaveYTItems.
func (h *history) apply(s Snapshot) Diff {
	d := computeDiff(h.pid, h.list(), s)
	for _, it := range d.items {
		h.items[it.VideoID] = it
	}
	for _, op := range d.titles {
		rows := h.titles[op.VideoID]
		switch {
		case len(rows) > 0 && !op.New:
			rows[len(rows)-1].SeenTo = s.At
		case len(rows) > 0 && rows[len(rows)-1].SeenFrom.Equal(s.At):
			rows[len(rows)-1].Title, rows[len(rows)-1].SeenTo = op.Title, s.At
		default:
			rows = append(rows, models.YTItemTitle{PlaylistID: h.pid, VideoID: op.VideoID, Title: op.Title, SeenFrom: s.At, SeenTo: s.At, Source: s.Source})
		}
		h.titles[op.VideoID] = rows
	}
	return d
}

// span is the time the stored state covers: the first sighting of any item to the last one.
func (h *history) span() (time.Time, time.Time, bool) {
	var from, to time.Time
	for _, it := range h.items {
		if from.IsZero() || it.FirstSeen.Before(from) {
			from = it.FirstSeen
		}
		if it.LastSeen.After(to) {
			to = it.LastSeen
		}
	}
	return from, to, len(h.items) > 0
}

// prepend puts the older history o in front of the stored state h. The stored rows stay authoritative; o adds the
// earlier first sighting, the earlier titles and the videos that were gone before the stored state begins. A video
// still listed at the end of o but missing from h was removed at the first stored sighting (cutoff).
func (h *history) prepend(o *history, cutoff time.Time) {
	for id, old := range o.items {
		cur, ok := h.items[id]
		if !ok {
			if old.RemovedAt == nil {
				old.RemovedAt = new(cutoff)
			}
			h.items[id] = old
			h.titles[id] = o.titles[id]
			continue
		}
		if old.FirstSeen.Before(cur.FirstSeen) {
			cur.FirstSeen, cur.Source = old.FirstSeen, old.Source
			h.items[id] = cur
		}
		before, after := o.titles[id], h.titles[id]
		if len(before) > 0 && len(after) > 0 && before[len(before)-1].Title == after[0].Title {
			merged := before[len(before)-1]
			merged.SeenTo = after[0].SeenTo
			before = append(before[:len(before)-1:len(before)-1], merged)
			after = after[1:]
		}
		h.titles[id] = append(slices.Clone(before), after...)
	}
}

func (h *history) sortedTitles() []models.YTItemTitle {
	var res []models.YTItemTitle
	for _, id := range slices.Sorted(maps.Keys(h.titles)) {
		res = append(res, h.titles[id]...)
	}
	return res
}

func (h *history) sortedItems() []models.YTItem {
	res := h.list()
	sort.Slice(res, func(i, j int) bool { return res[i].VideoID < res[j].VideoID })
	return res
}

// ImportHistory replays historical TVC snapshots into the API state of a playlist with the diff of the API sync
// (source "import"): first sightings, removals, unavailability and the title history. It sends no notifications and
// writes a single summary event.
//
// Snapshots older than the stored state are put in front of it; newer ones are replayed onto it only while the API
// sync has never run for the playlist (afterwards the sync and its own TVC files carry the state). Snapshots within
// the stored span are already covered, so a second run changes nothing.
func ImportHistory(ctx context.Context, d *db.Database, ev *events.Service, pid models.PlaylistID, snaps []HistorySnapshot, dryRun bool) (ImportResult, error) {
	var res ImportResult
	snaps = slices.Clone(snaps)
	sort.SliceStable(snaps, func(i, j int) bool { return snaps[i].At.Before(snaps[j].At) })

	items, err := d.ListYTItems(ctx, pid)
	if err != nil {
		return res, err
	}
	titles, err := d.ListPlaylistYTItemTitles(ctx, pid)
	if err != nil {
		return res, err
	}
	apiData, err := d.HasAPIYTData(ctx, pid)
	if err != nil {
		return res, err
	}

	cur := newHistory(pid)
	for _, it := range items {
		cur.items[it.VideoID] = it
	}
	for _, t := range titles {
		cur.titles[t.VideoID] = append(cur.titles[t.VideoID], t)
	}
	from, to, stored := cur.span()

	var older, newer []HistorySnapshot
	for _, s := range snaps {
		switch {
		case len(s.Videos) == 0:
			res.Skipped = append(res.Skipped, s.Name)
		case !stored || s.At.Before(from):
			older = append(older, s)
		case s.At.After(to) && !apiData:
			newer = append(newer, s)
		case s.At.After(to):
			res.AfterSync = append(res.AfterSync, s.Name)
		default:
			res.Covered = append(res.Covered, s.Name)
		}
	}

	count := func(df Diff) {
		if df.Initial {
			return
		}
		res.Added += len(df.Added)
		res.Removed += len(df.Removed)
		res.TitleChanges += len(df.TitleChanged)
	}
	snapshot := func(s HistorySnapshot) Snapshot {
		snap := Snapshot{At: s.At, Source: models.YTSourceImport, Entries: make([]Entry, len(s.Videos))}
		for i, v := range s.Videos {
			snap.Entries[i] = Entry{VideoID: v.ID, Title: v.Title}
		}
		return snap
	}

	if len(older) > 0 {
		o := newHistory(pid)
		for _, s := range older {
			count(o.apply(snapshot(s)))
		}
		if stored {
			cur.prepend(o, from)
		} else {
			cur = o
		}
	}
	for _, s := range newer {
		count(cur.apply(snapshot(s)))
	}

	res.Prepended, res.Appended = len(older), len(newer)
	applied := append(slices.Clone(older), newer...)
	if len(applied) > 0 {
		res.From, res.To = applied[0].At, applied[len(applied)-1].At
	}
	res.Changed = len(applied) > 0
	for _, it := range cur.items {
		res.Items++
		switch {
		case it.RemovedAt != nil:
			res.Gone++
		case it.UnavailableSince != nil:
			res.Unavailable++
		default:
			res.Present++
		}
	}
	for _, rows := range cur.titles {
		res.TitleRows += len(rows)
	}

	if !res.Changed || dryRun {
		return res, nil
	}
	if err := d.ReplaceYTHistory(ctx, pid, cur.sortedItems(), cur.sortedTitles()); err != nil {
		return res, err
	}
	return res, ev.Write(ctx, events.Entry{
		Type:       models.EventYTImported,
		Text:       fmt.Sprintf("TVC history imported: %d snapshots (%s – %s)", len(applied), res.From.Format(time.DateOnly), res.To.Format(time.DateOnly)),
		PlaylistID: new(string(pid)),
		Details: map[string]any{
			"snapshots": len(applied), "from": applied[0].Name, "to": applied[len(applied)-1].Name,
			"prepended": res.Prepended, "appended": res.Appended, "covered": len(res.Covered) + len(res.AfterSync),
			"added": res.Added, "removed": res.Removed, "titles": res.TitleChanges,
			"items": res.Items, "present": res.Present, "unavailable": res.Unavailable, "gone": res.Gone,
		},
	})
}
