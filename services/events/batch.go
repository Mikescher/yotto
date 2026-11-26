package events

import (
	"context"
	"fmt"
	"sync"

	"yotto/models"
)

const (
	// DefaultBatchThreshold: up to this many entries of one type and playlist are written one by one,
	// more become a single summary event.
	DefaultBatchThreshold = 10
	// DefaultBatchMaxItems caps the item details a summary event keeps; all videos are still linked.
	DefaultBatchMaxItems = 500
)

// summaryTexts are the texts of summary events; %d is the number of entries.
var summaryTexts = map[models.EventType]string{
	models.EventVideoFound:        "%d new videos",
	models.EventVideoReturned:     "%d videos are back",
	models.EventVideoMissing:      "%d video files disappeared",
	models.EventVideoTitleChanged: "%d titles changed",
	models.EventThumbCreated:      "%d thumbnails created",
	models.EventPreviewCreated:    "%d previews created",
	models.EventTranscodeCached:   "%d transcodes cached",
	models.EventJobFailed:         "%d jobs failed",
	models.EventYTAdded:           "%d videos new in the YouTube playlist",
	models.EventYTRemoved:         "%d videos removed on YouTube",
	models.EventYTTitleChanged:    "%d YouTube titles changed",
	models.EventVideoDownloaded:   "%d videos downloaded",
	models.EventDuplicateSkipped:  "%d duplicates skipped",
	models.EventThumbExported:     "%d thumbnails exported",
}

func SummaryText(t models.EventType, n int) string {
	if f, ok := summaryTexts[t]; ok {
		return fmt.Sprintf(f, n)
	}
	return fmt.Sprintf("%d × %s", n, t)
}

// Summary is the Details JSON of a summary event.
type Summary struct {
	Count int `json:"count"`
	// Items are the details of the first DefaultBatchMaxItems entries.
	Items []any `json:"items"`
}

// Batch collects events and writes them on Flush, summarised per type and playlist.
// A job run gets one from jobs.Run.Events(); it is flushed when the job ends. Safe for concurrent use.
type Batch struct {
	svc       *Service
	threshold int
	maxItems  int

	mu     sync.Mutex
	groups map[batchKey]*batchGroup
	order  []batchKey
}

type batchKey struct {
	typ      models.EventType
	playlist string
}

type batchGroup struct {
	playlistID *string
	entries    []Entry
}

func (s *Service) NewBatch() *Batch {
	return &Batch{svc: s, threshold: DefaultBatchThreshold, maxItems: DefaultBatchMaxItems, groups: map[batchKey]*batchGroup{}}
}

// WithLimits overrides threshold and the item cap of summary events (tests, special jobs).
func (b *Batch) WithLimits(threshold int, maxItems int) *Batch {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.threshold, b.maxItems = threshold, maxItems
	return b
}

func (b *Batch) Add(e Entry) {
	k := batchKey{typ: e.Type}
	if e.PlaylistID != nil {
		k.playlist = *e.PlaylistID
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	g, ok := b.groups[k]
	if !ok {
		g = &batchGroup{playlistID: e.PlaylistID}
		b.groups[k] = g
		b.order = append(b.order, k)
	}
	g.entries = append(g.entries, e)
}

// Len is the number of collected, not yet written entries.
func (b *Batch) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, g := range b.groups {
		n += len(g.entries)
	}
	return n
}

// Flush writes the collected entries and empties the batch; a failing write does not stop the others,
// the first error is returned.
func (b *Batch) Flush(ctx context.Context) error {
	b.mu.Lock()
	groups, order, threshold, maxItems := b.groups, b.order, b.threshold, b.maxItems
	b.groups, b.order = map[batchKey]*batchGroup{}, nil
	b.mu.Unlock()

	var first error
	write := func(e Entry) {
		if err := b.svc.Write(ctx, e); err != nil && first == nil {
			first = err
		}
	}
	for _, k := range order {
		g := groups[k]
		if len(g.entries) <= threshold {
			for _, e := range g.entries {
				write(e)
			}
			continue
		}
		write(summarize(k.typ, g, maxItems))
	}
	return first
}

func summarize(typ models.EventType, g *batchGroup, maxItems int) Entry {
	sum := Summary{Count: len(g.entries)}
	var videos []models.VideoID
	seen := map[models.VideoID]bool{}
	addVideo := func(v models.VideoID) {
		if !seen[v] {
			seen[v] = true
			videos = append(videos, v)
		}
	}
	var job *string
	var account *models.AccountID
	for i, e := range g.entries {
		if i < maxItems {
			sum.Items = append(sum.Items, e.Details)
		}
		if e.VideoID != nil {
			addVideo(models.VideoID(*e.VideoID))
		}
		for _, v := range e.Videos {
			addVideo(v)
		}
		if job == nil {
			job = e.JobID
		}
		if account == nil {
			account = e.AccountID
		}
	}
	return Entry{
		Type:       typ,
		Text:       SummaryText(typ, len(g.entries)),
		PlaylistID: g.playlistID,
		JobID:      job,
		AccountID:  account,
		Details:    sum,
		Videos:     videos,
	}
}
