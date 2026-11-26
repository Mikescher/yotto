package ordersync

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"yotto/models"
	"yotto/services/events"
	"yotto/services/jobs"
)

const extractorYoutube = "youtube"

// MovedIDs returns the ids present in both sequences whose relative order changed from prev to cur: everything
// outside a longest common subsequence of the shared ids, in cur order.
func MovedIDs(prev []string, cur []string) []string {
	inPrev := make(map[string]int, len(prev))
	for i, id := range prev {
		if _, ok := inPrev[id]; !ok {
			inPrev[id] = i
		}
	}
	seen := map[string]bool{}
	var ids []string
	var pos []int
	for _, id := range cur {
		if p, ok := inPrev[id]; ok && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
			pos = append(pos, p)
		}
	}
	keep := lis(pos)
	var res []string
	for i, id := range ids {
		if !keep[i] {
			res = append(res, id)
		}
	}
	return res
}

// lis marks one longest strictly increasing subsequence of v.
func lis(v []int) []bool {
	tails := []int{}
	prev := make([]int, len(v))
	for i, x := range v {
		j := sort.Search(len(tails), func(k int) bool { return v[tails[k]] >= x })
		if j > 0 {
			prev[i] = tails[j-1]
		} else {
			prev[i] = -1
		}
		if j == len(tails) {
			tails = append(tails, i)
		} else {
			tails[j] = i
		}
	}
	keep := make([]bool, len(v))
	if len(tails) > 0 {
		for i := tails[len(tails)-1]; i >= 0; i = prev[i] {
			keep[i] = true
		}
	}
	return keep
}

func youtubeKey(e models.OrderEntry) (string, bool) {
	if e.Kind != models.OrderLineEntry || !strings.EqualFold(e.Extractor, extractorYoutube) {
		return "", false
	}
	return fold(e.EntryID), true
}

// placeByAPI moves the effective (last) youtube line of every id of move that is in seq to its place in seq: right
// after the line of the nearest preceding id that has one, else right before the nearest following one, else to the
// end. All other lines keep their relative order. It returns the new lines, the number of lines placed and whether the
// order changed.
func placeByAPI(entries []models.OrderEntry, seq []string, move map[string]bool) ([]models.OrderEntry, int, bool) {
	inSeq := make(map[string]bool, len(seq))
	for _, id := range seq {
		inSeq[fold(id)] = true
	}
	last := map[string]int{}
	for i, e := range entries {
		if k, ok := youtubeKey(e); ok {
			last[k] = i
		}
	}
	taken := map[string]models.OrderEntry{}
	removed := map[int]bool{}
	for id := range move {
		k := fold(id)
		if i, ok := last[k]; ok && inSeq[k] {
			taken[k] = entries[i]
			removed[i] = true
		}
	}
	if len(taken) == 0 {
		return entries, 0, false
	}
	placed := len(taken)
	rest := make([]models.OrderEntry, 0, len(entries))
	for i, e := range entries {
		if !removed[i] {
			rest = append(rest, e)
		}
	}
	positions := func() map[string]int {
		m := map[string]int{}
		for i, e := range rest {
			if k, ok := youtubeKey(e); ok {
				m[k] = i
			}
		}
		return m
	}
	for i, id := range seq {
		e, ok := taken[fold(id)]
		if !ok {
			continue
		}
		pos := positions()
		at := -1
		for j := i - 1; j >= 0 && at < 0; j-- {
			if p, ok := pos[fold(seq[j])]; ok {
				at = p + 1
			}
		}
		for j := i + 1; j < len(seq) && at < 0; j++ {
			if _, waiting := taken[fold(seq[j])]; waiting {
				continue
			}
			if p, ok := pos[fold(seq[j])]; ok {
				at = p
			}
		}
		if at < 0 {
			at = len(rest)
		}
		rest = append(rest[:at], append([]models.OrderEntry{e}, rest[at:]...)...)
		delete(taken, fold(id))
	}
	changed := false
	for i := range rest {
		if rest[i].Line != entries[i].Line {
			changed = true
			break
		}
	}
	return rest, placed, changed
}

func renumber(entries []models.OrderEntry) {
	for i := range entries {
		entries[i].Line = i
	}
}

// apiOrder is the current YouTube order of a playlist with enabled API sync, nil otherwise.
func (s *Service) apiOrder(ctx context.Context, pid models.PlaylistID) ([]string, error) {
	cfg, err := s.db.GetPlaylistAPISync(ctx, pid)
	if err != nil || cfg == nil || !cfg.Enabled {
		return nil, err
	}
	return s.db.YTOrder(ctx, pid, cfg.ReverseOrder)
}

// ApplyAPIOrder carries a change of the YouTube order (prev → cur, both in playlist order) over to the order lines:
// lines of moved videos and of videos new on YouTube are placed by placeByAPI, all others stay where they are, so an
// unchanged YouTube playlist never changes the order file. Without prev (first sync) nothing moves. It returns the
// number of lines placed; the caller queues the export (PushIfEnabled).
func (s *Service) ApplyAPIOrder(ctx context.Context, pid models.PlaylistID, prev []string, cur []string) (int, error) {
	if len(prev) == 0 {
		return 0, nil
	}
	move := map[string]bool{}
	for _, id := range MovedIDs(prev, cur) {
		move[id] = true
	}
	known := make(map[string]bool, len(prev))
	for _, id := range prev {
		known[id] = true
	}
	for _, id := range cur {
		if !known[id] {
			move[id] = true
		}
	}
	if len(move) == 0 {
		return 0, nil
	}

	defer s.lock(pid)()
	entries, err := s.db.ListOrderEntries(ctx, pid)
	if err != nil {
		return 0, err
	}
	placed, n, changed := placeByAPI(entries, cur, move)
	if !changed {
		return 0, nil
	}
	renumber(placed)
	if err := s.db.RewriteOrderEntries(ctx, pid, placed, time.Now()); err != nil {
		return 0, err
	}
	return n, s.events.Write(ctx, events.Entry{
		Type:       models.EventOrderReordered,
		Text:       fmt.Sprintf("Order: %d lines placed at their YouTube position", n),
		PlaylistID: new(string(pid)),
		Details:    map[string]any{"lines": n},
	})
}

// PushIfEnabled queues the export of a playlist whose order module is enabled.
func (s *Service) PushIfEnabled(ctx context.Context, pid models.PlaylistID, o jobs.Options) error {
	cfg, err := s.db.GetPlaylistOrder(ctx, pid)
	if err != nil || cfg == nil || !cfg.Enabled {
		return err
	}
	_, err = s.EnqueuePush(ctx, pid, o)
	return err
}

// RankByAPI fills OrderRank from the YouTube sort keys (see db.YTSortKeys): videos with a key by key, the others after
// them by first appearance in the library, ties by path.
func RankByAPI(keys map[string]int, vids []models.VideoListItem) {
	type key struct {
		idx   int
		k     int
		found bool
	}
	ks := make([]key, len(vids))
	for i, v := range vids {
		ks[i].idx = i
		if v.Extractor != nil && v.ExtractorID != nil && strings.EqualFold(*v.Extractor, extractorYoutube) {
			ks[i].k, ks[i].found = keys[*v.ExtractorID]
		}
	}
	sort.SliceStable(ks, func(a, b int) bool {
		ka, kb := ks[a], ks[b]
		va, vb := &vids[ka.idx], &vids[kb.idx]
		switch {
		case ka.found != kb.found:
			return ka.found
		case ka.found && ka.k != kb.k:
			return ka.k < kb.k
		case !va.FirstSeenAt.Equal(vb.FirstSeenAt):
			return va.FirstSeenAt.Before(vb.FirstSeenAt)
		case va.RelPath != vb.RelPath:
			return va.RelPath < vb.RelPath
		}
		return va.ID < vb.ID
	})
	for rank, k := range ks {
		vids[k.idx].OrderRank = rank
	}
}
