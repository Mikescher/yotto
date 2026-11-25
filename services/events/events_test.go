package events

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/live"
)

func newService(t *testing.T) (*Service, *db.Database) {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return New(d, nil), d
}

func videoEntry(typ models.EventType, pid string, i int) Entry {
	vid := "VID" + strconv.Itoa(i)
	return Entry{Type: typ, Text: "video " + strconv.Itoa(i), PlaylistID: new(pid), VideoID: new(vid), Details: map[string]any{"id": vid}}
}

func TestBatchSummarisesPerTypeAndPlaylist(t *testing.T) {
	svc, d := newService(t)
	ctx := context.Background()

	b := svc.NewBatch().WithLimits(3, 4)
	for i := range 6 {
		b.Add(videoEntry(models.EventPreviewCreated, "PL1", i))
	}
	for i := range 2 {
		b.Add(videoEntry(models.EventPreviewCreated, "PL2", 100+i))
	}
	for i := range 3 {
		b.Add(videoEntry(models.EventThumbCreated, "PL1", 200+i))
	}
	if b.Len() != 11 {
		t.Fatalf("len: %d", b.Len())
	}
	if err := b.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if b.Len() != 0 {
		t.Fatalf("batch not emptied: %d", b.Len())
	}

	evs, err := d.ListRecentEvents(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	// PL1 previews: 1 summary; PL2 previews: 2 single; PL1 thumbs: 3 single (= threshold)
	if len(evs) != 6 {
		t.Fatalf("events: %d", len(evs))
	}
	var sum *models.Event
	for _, e := range evs {
		if e.Type == models.EventPreviewCreated && e.VideoID == nil {
			sum = &e
		}
	}
	if sum == nil || sum.Text != "6 previews created" || *sum.PlaylistID != "PL1" {
		t.Fatalf("summary: %+v", sum)
	}
	var det Summary
	if err := json.Unmarshal([]byte(*sum.Details), &det); err != nil || det.Count != 6 || len(det.Items) != 4 {
		t.Fatalf("summary details: %+v %v", det, err)
	}

	// every video of the summary finds it in its history, beyond the item cap
	hist, err := svc.VideoEvents(ctx, "VID5", 10)
	if err != nil || len(hist) != 1 || hist[0].ID != sum.ID {
		t.Fatalf("history VID5: %+v %v", hist, err)
	}
	hist, err = svc.VideoEvents(ctx, "VID100", 10)
	if err != nil || len(hist) != 1 || hist[0].VideoID == nil || *hist[0].VideoID != "VID100" {
		t.Fatalf("history VID100: %+v %v", hist, err)
	}
}

func TestWriteTakesJobFromContext(t *testing.T) {
	svc, d := newService(t)
	lb := live.New()
	svc.live = lb
	sub := lb.Subscribe()
	defer sub.Close()

	acc := models.AccountID("ACC1")
	ctx := WithJob(context.Background(), "JOB1", &acc)
	if err := svc.Write(ctx, Entry{Type: models.EventJobFailed, Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Write(ctx, Entry{Type: models.EventJobFailed, Text: "y", JobID: new("JOB2")}); err != nil {
		t.Fatal(err)
	}
	evs, _ := d.ListRecentEvents(context.Background(), 10)
	jobs := map[string]bool{}
	for _, e := range evs {
		if e.JobID == nil || e.AccountID == nil || *e.AccountID != acc {
			t.Fatalf("event without job/account: %+v", e)
		}
		jobs[*e.JobID] = true
	}
	if !jobs["JOB1"] || !jobs["JOB2"] {
		t.Fatalf("jobs: %v", jobs)
	}
	select {
	case m := <-sub.C:
		if m.Kind != LiveEvent {
			t.Fatalf("live kind: %s", m.Kind)
		}
	default:
		t.Fatal("no live message")
	}
}

func TestListFilterAndPagination(t *testing.T) {
	svc, d := newService(t)
	ctx := context.Background()

	base := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	for i := range 25 {
		svc.now = func() time.Time { return base.Add(time.Duration(i) * time.Hour) }
		typ := models.EventVideoFound
		if i%5 == 0 {
			typ = models.EventSettingChanged
		}
		pid := "PL1"
		if i%2 == 1 {
			pid = "PL2"
		}
		if err := svc.Write(ctx, Entry{Type: typ, Text: strconv.Itoa(i), PlaylistID: new(pid)}); err != nil {
			t.Fatal(err)
		}
	}

	count := func(f db.EventFilter) int64 {
		n, err := d.CountEvents(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(db.EventFilter{}); n != 25 {
		t.Errorf("all: %d", n)
	}
	if n := count(db.EventFilter{Types: []models.EventType{models.EventSettingChanged}}); n != 5 {
		t.Errorf("by type: %d", n)
	}
	if n := count(db.EventFilter{PlaylistID: "PL2"}); n != 12 {
		t.Errorf("by playlist: %d", n)
	}
	since, until := base.Add(10*time.Hour), base.Add(20*time.Hour)
	if n := count(db.EventFilter{Since: &since, Until: &until}); n != 10 {
		t.Errorf("range: %d", n)
	}
	if n := count(db.EventFilter{Types: []models.EventType{models.EventVideoFound}, PlaylistID: "PL1", Since: &since}); n != 6 {
		t.Errorf("combined: %d", n)
	}

	var seen []string
	for off := 0; off < 30; off += 10 {
		page, err := d.ListEvents(ctx, db.EventFilter{}, 10, off)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range page {
			seen = append(seen, e.Text)
		}
	}
	if len(seen) != 25 || seen[0] != "24" || seen[24] != "0" {
		t.Fatalf("pages: %v", seen)
	}
}
