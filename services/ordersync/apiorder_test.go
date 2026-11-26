package ordersync

import (
	"context"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"yotto/db"
	"yotto/models"
)

func TestMovedIDs(t *testing.T) {
	cases := []struct {
		prev, cur []string
		want      int
	}{
		{[]string{"a", "b", "c"}, []string{"a", "b", "c"}, 0},
		{[]string{"a", "b", "c"}, []string{"x", "a", "b", "c"}, 0},
		{[]string{"a", "b", "c", "d"}, []string{"d", "a", "b", "c"}, 1},
		{[]string{"a", "b", "c", "d"}, []string{"a", "c", "b", "d"}, 1},
		{[]string{"a", "b", "c", "d"}, []string{"d", "c", "b", "a"}, 3},
	}
	for _, c := range cases {
		if got := MovedIDs(c.prev, c.cur); len(got) != c.want {
			t.Errorf("%v → %v: moved %v, want %d", c.prev, c.cur, got, c.want)
		}
	}
	if got := MovedIDs([]string{"a", "b", "c", "d"}, []string{"d", "a", "b", "c"}); !slices.Equal(got, []string{"d"}) {
		t.Errorf("moved %v", got)
	}
}

func entryIDs(entries []models.OrderEntry) string {
	var ids []string
	for _, e := range entries {
		if e.Kind == models.OrderLineEntry {
			ids = append(ids, e.EntryID)
		} else {
			ids = append(ids, "#")
		}
	}
	return strings.Join(ids, " ")
}

func TestPlaceByAPI(t *testing.T) {
	var entries []models.OrderEntry
	for i, l := range Parse("youtube a\n# c\nyoutube b\nfilename x.mkv\nyoutube c\nyoutube n\n") {
		entries = append(entries, toEntries("P", i, []Line{l}, nil)...)
	}
	placed, n, changed := placeByAPI(entries, []string{"a", "n", "b", "c"}, map[string]bool{"n": true})
	if !changed || n != 1 || entryIDs(placed) != "a n # b x.mkv c" {
		t.Fatalf("after a: %s (%d, %v)", entryIDs(placed), n, changed)
	}
	placed, _, _ = placeByAPI(entries, []string{"n", "a", "b", "c"}, map[string]bool{"n": true})
	if entryIDs(placed) != "n a # b x.mkv c" {
		t.Fatalf("before a: %s", entryIDs(placed))
	}
	if _, _, changed := placeByAPI(entries, []string{"a", "b", "c", "n"}, map[string]bool{"n": true}); changed {
		t.Fatal("already in place")
	}
	placed, n, _ = placeByAPI(entries, []string{"c", "b", "a", "n"}, map[string]bool{"c": true, "a": true})
	if n != 2 || entryIDs(placed) != "# c b a x.mkv n" {
		t.Fatalf("moves: %s", entryIDs(placed))
	}
	if _, _, changed := placeByAPI(entries, []string{"a", "b"}, map[string]bool{"zzz": true}); changed {
		t.Fatal("unknown id")
	}
}

func enableAPISync(t *testing.T, d *db.Database, pid models.PlaylistID, reverse bool, seq []string) {
	t.Helper()
	ctx := context.Background()
	cfg := models.NewPlaylistAPISync(pid)
	cfg.Enabled, cfg.ReverseOrder = true, reverse
	if err := d.SavePlaylistAPISyncConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	items := make([]models.YTItem, len(seq))
	for i, id := range seq {
		pos := i
		if reverse {
			pos = len(seq) - 1 - i
		}
		items[i] = models.YTItem{PlaylistID: pid, VideoID: id, Position: pos, PositionRev: len(seq) - 1 - pos, Title: id,
			Source: models.YTSourceAPI, FirstSeen: now, LastSeen: now}
	}
	if err := d.SaveYTItems(ctx, pid, items, nil, now, models.YTSourceAPI); err != nil {
		t.Fatal(err)
	}
}

func youtubeIDs(text string) []string {
	var res []string
	for _, l := range Parse(text) {
		if l.Kind == models.OrderLineEntry && strings.EqualFold(l.Extractor, "youtube") && !slices.Contains(res, l.ID) {
			res = append(res, l.ID)
		}
	}
	return res
}

// An unchanged YouTube playlist never changes the exported file, even when the file order differs from YouTube.
func TestApplyAPIOrderKeepsLegacyFiles(t *testing.T) {
	ctx := context.Background()
	d, svc := setup(t)
	for name, text := range legacyFiles(t) {
		pid := createPlaylist(t, d, strings.TrimSuffix(name, ".txt"))
		if _, err := svc.Import(ctx, pid, name, text, nil); err != nil {
			t.Fatal(err)
		}
		seq := youtubeIDs(text)
		rand.New(rand.NewPCG(1, 2)).Shuffle(len(seq), func(i, j int) { seq[i], seq[j] = seq[j], seq[i] })
		enableAPISync(t, d, pid, false, seq)
		for _, prev := range [][]string{nil, seq} {
			n, err := svc.ApplyAPIOrder(ctx, pid, prev, seq)
			if err != nil || n != 0 {
				t.Fatalf("%s: %d %v", name, n, err)
			}
		}
		if out, err := svc.Export(ctx, pid); err != nil || out != text {
			t.Errorf("%s: export changed (%v)", name, err)
		}
		vids, err := d.ListLibraryVideos(ctx, pid)
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.RankVideos(ctx, pid, vids); err != nil {
			t.Fatal(err)
		}
	}
}

func TestApplyAPIOrderMovesAndInserts(t *testing.T) {
	ctx := context.Background()
	d, svc := setup(t)
	pid := createPlaylist(t, d, "Musik")
	file := "youtube  a\nyoutube  b\nyoutube  c\nfilename curated.mkv\nyoutube  d\n"
	if _, err := svc.Import(ctx, pid, "Musik.txt", file, nil); err != nil {
		t.Fatal(err)
	}
	prev := []string{"a", "b", "c", "d"}
	enableAPISync(t, d, pid, false, prev)

	// d moved to the front on YouTube: only its line moves, the other lines keep their text
	n, err := svc.ApplyAPIOrder(ctx, pid, prev, []string{"d", "a", "b", "c"})
	if err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	out, _ := svc.Export(ctx, pid)
	if out != "youtube  d\nyoutube  a\nyoutube  b\nyoutube  c\nfilename curated.mkv\n" {
		t.Fatalf("moved:\n%s", out)
	}

	// a new video downloaded before the sync was appended by the scan; the sync puts it at its YouTube place
	addVideo(t, d, pid, "n.webm", "youtube", "n", "N", time.Now())
	if added, err := svc.AppendMissing(ctx, pid); err != nil || len(added) != 1 {
		t.Fatalf("%v %v", added, err)
	}
	if _, err := svc.ApplyAPIOrder(ctx, pid, []string{"d", "a", "b", "c"}, []string{"d", "a", "n", "b", "c"}); err != nil {
		t.Fatal(err)
	}
	out, _ = svc.Export(ctx, pid)
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 6 || !strings.HasPrefix(lines[2], "youtube  n ") || !strings.Contains(lines[2], "// (auto-add) N (n.webm)") {
		t.Fatalf("inserted:\n%s", out)
	}
}

// With API data the scan places new lines at the YouTube position directly; a playlist growing at the top (reversed)
// appends them as before.
func TestAppendMissingUsesAPIPosition(t *testing.T) {
	ctx := context.Background()
	d, svc := setup(t)
	t0 := time.Now()

	fwd := createPlaylist(t, d, "Forward")
	if _, err := svc.Import(ctx, fwd, "F.txt", "youtube  a\nyoutube  c\n", nil); err != nil {
		t.Fatal(err)
	}
	enableAPISync(t, d, fwd, false, []string{"a", "b", "c"})
	addVideo(t, d, fwd, "b.mkv", "youtube", "b", "B", t0)
	if _, err := svc.AppendMissing(ctx, fwd); err != nil {
		t.Fatal(err)
	}
	entries, _ := d.ListOrderEntries(ctx, fwd)
	if entryIDs(entries) != "a b c" {
		t.Fatalf("forward: %s", entryIDs(entries))
	}

	rev := createPlaylist(t, d, "Reverse")
	if _, err := svc.Import(ctx, rev, "R.txt", "youtube  a\nyoutube  b\n", nil); err != nil {
		t.Fatal(err)
	}
	// YouTube lists the newest first: c, b, a
	enableAPISync(t, d, rev, true, []string{"a", "b", "c"})
	addVideo(t, d, rev, "c.mkv", "youtube", "c", "C", t0)
	if _, err := svc.AppendMissing(ctx, rev); err != nil {
		t.Fatal(err)
	}
	entries, _ = d.ListOrderEntries(ctx, rev)
	if entryIDs(entries) != "a b c" {
		t.Fatalf("reverse: %s", entryIDs(entries))
	}
}

func TestRankByAPIWithoutOrderFile(t *testing.T) {
	ctx := context.Background()
	d, svc := setup(t)
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)
	pid := createPlaylist(t, d, "Kids")
	enableAPISync(t, d, pid, true, []string{"old", "mid", "new"})
	n := addVideo(t, d, pid, "n.mkv", "youtube", "new", "N", t0)
	o := addVideo(t, d, pid, "o.mkv", "youtube", "old", "O", t0.Add(time.Hour))
	m := addVideo(t, d, pid, "m.mkv", "youtube", "mid", "M", t0)
	cur := addVideo(t, d, pid, "curated.mkv", "", "", "Curated", t0.Add(-time.Hour))
	vids, err := d.ListLibraryVideos(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RankVideos(ctx, pid, vids); err != nil {
		t.Fatal(err)
	}
	rank := map[models.VideoID]int{}
	for _, v := range vids {
		rank[v.ID] = v.OrderRank
	}
	if rank[o] != 0 || rank[m] != 1 || rank[n] != 2 || rank[cur] != 3 {
		t.Fatalf("rank %v", rank)
	}
}
