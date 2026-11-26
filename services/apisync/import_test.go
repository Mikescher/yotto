package apisync

import (
	"testing"
	"time"

	"yotto/models"
	"yotto/services/events"
	"yotto/services/tvc"
)

func snap(name string, at time.Time, videos ...string) HistorySnapshot {
	s := HistorySnapshot{Name: name, At: at}
	for i := 0; i+1 < len(videos); i += 2 {
		s.Videos = append(s.Videos, tvc.Video{ID: videos[i], Title: videos[i+1]})
	}
	return s
}

func (h *harness) titles(id string) []models.YTItemTitle {
	h.t.Helper()
	rows, err := h.db.ListYTItemTitles(h.ctx, h.pid, id)
	if err != nil {
		h.t.Fatal(err)
	}
	return rows
}

func (h *harness) importHistory(snaps ...HistorySnapshot) ImportResult {
	h.t.Helper()
	res, err := ImportHistory(h.ctx, h.db, events.New(h.db, nil), h.pid, snaps, false)
	if err != nil {
		h.t.Fatal(err)
	}
	return res
}

func titleList(rows []models.YTItemTitle) []string {
	res := make([]string, len(rows))
	for i, r := range rows {
		res[i] = r.Title
	}
	return res
}

func day(n int) time.Time {
	return time.Date(2015, 4, 5, 19, 24, 0, 0, time.UTC).AddDate(0, 0, n)
}

func TestImportHistoryReplaysSnapshots(t *testing.T) {
	h := newHarness(t)
	snaps := []HistorySnapshot{
		snap("c", day(2), "a", "A2", "b", "Deleted video", "d", "D"),
		snap("a", day(0), "a", "A", "b", "B", "c", "C"),
		snap("b", day(1), "a", "A2", "b", "B", "c", "C"),
		snap("e", day(3)),
	}
	res := h.importHistory(snaps...)
	if res.Applied() != 3 || len(res.Skipped) != 1 || res.Added != 1 || res.Removed != 2 || res.TitleChanges != 1 {
		t.Fatalf("result %+v", res)
	}

	a := h.item("a")
	if !a.FirstSeen.Equal(day(0)) || a.Title != "A2" || a.Source != models.YTSourceImport || a.RemovedAt != nil {
		t.Fatalf("a %+v", a)
	}
	if got := titleList(h.titles("a")); len(got) != 2 || got[0] != "A" || got[1] != "A2" {
		t.Fatalf("titles a %q", got)
	}
	if rows := h.titles("a"); !rows[0].SeenTo.Equal(day(0)) || !rows[1].SeenFrom.Equal(day(1)) || !rows[1].SeenTo.Equal(day(2)) {
		t.Fatalf("title dates %+v", rows)
	}
	if b := h.item("b"); b.UnavailableSince == nil || !b.UnavailableSince.Equal(day(2)) || b.RemovedAt != nil {
		t.Fatalf("b %+v", b)
	}
	if c := h.item("c"); c.RemovedAt == nil || !c.RemovedAt.Equal(day(2)) || !c.LastSeen.Equal(day(1)) {
		t.Fatalf("c %+v", c)
	}
	if d := h.item("d"); !d.FirstSeen.Equal(day(2)) {
		t.Fatalf("d %+v", d)
	}
	if h.eventCount(models.EventYTImported) != 1 || h.eventCount(models.EventYTRemoved) != 0 || len(h.scn.Titles("")) != 0 {
		t.Fatal("an import writes one summary event and notifies nobody")
	}

	again := h.importHistory(snaps...)
	if again.Changed || again.Applied() != 0 || len(again.Covered) != 3 {
		t.Fatalf("second run %+v", again)
	}
	if h.eventCount(models.EventYTImported) != 1 {
		t.Fatal("second run wrote an event")
	}

	// newer files are replayed onto an imported state as long as the API sync never ran
	more := h.importHistory(append(snaps, snap("f", day(4), "a", "A3", "d", "D"))...)
	if more.Appended != 1 || more.Removed != 1 {
		t.Fatalf("appended %+v", more)
	}
	if got := titleList(h.titles("a")); len(got) != 3 || got[2] != "A3" {
		t.Fatalf("titles a %q", got)
	}
	if b := h.item("b"); b.RemovedAt == nil || !b.RemovedAt.Equal(day(4)) {
		t.Fatalf("b %+v", b)
	}
}

func TestImportHistoryBeforeAPISync(t *testing.T) {
	h := newHarness(t)
	h.yt.set([]ytVideo{{"a", "A2"}, {"n", "N"}})
	h.mustSucceed(h.sync())
	first := h.now

	res := h.importHistory(
		snap("1", first.AddDate(0, 0, -3), "a", "A", "x", "X"),
		snap("2", first.AddDate(0, 0, -2), "a", "A2", "x", "X"),
		snap("3", first.AddDate(0, 0, 1), "a", "Other"),
	)
	if res.Prepended != 2 || len(res.AfterSync) != 1 {
		t.Fatalf("result %+v", res)
	}
	a := h.item("a")
	if !a.FirstSeen.Equal(first.AddDate(0, 0, -3)) || a.Source != models.YTSourceImport || a.Title != "A2" || !a.LastSeen.Equal(first) {
		t.Fatalf("a %+v", a)
	}
	rows := h.titles("a")
	if got := titleList(rows); len(got) != 2 || got[0] != "A" || got[1] != "A2" {
		t.Fatalf("titles a %q", got)
	}
	if !rows[1].SeenFrom.Equal(first.AddDate(0, 0, -2)) || !rows[1].SeenTo.Equal(first) {
		t.Fatalf("merged row %+v", rows[1])
	}
	if x := h.item("x"); x.RemovedAt == nil || !x.RemovedAt.Equal(first) {
		t.Fatalf("x was gone at the first sync: %+v", x)
	}
	if n := h.item("n"); !n.FirstSeen.Equal(first) || n.Source != models.YTSourceAPI {
		t.Fatalf("n %+v", n)
	}

	// the next sync goes on from the merged state and reports nothing old
	h.mustSucceed(h.sync())
	if len(h.scn.Titles("")) != 0 {
		t.Fatalf("SCN %q", h.scn.Titles(""))
	}
	if again := h.importHistory(snap("1", first.AddDate(0, 0, -3), "a", "A", "x", "X")); again.Changed {
		t.Fatalf("second run %+v", again)
	}
}
