package ordersync

import (
	"path"
	"sort"
	"strings"
	"time"

	"yotto/models"
)

// Matcher finds the order line of a video like OrderEntry.IsMatch: case-insensitive on extractor + id or on the
// file name (with or without extension). Several matching lines: the last one wins.
type Matcher struct {
	byKey  map[string]int
	byName map[string]int
}

func NewMatcher(entries []models.OrderEntry) *Matcher {
	m := &Matcher{byKey: map[string]int{}, byName: map[string]int{}}
	for _, e := range entries {
		if e.Kind == models.OrderLineEntry {
			m.add(e.Extractor, e.EntryID, e.Line)
		}
	}
	return m
}

func fold(s string) string {
	return strings.ToLower(s)
}

// add keys "filename"/"filepath" case-sensitively, like the legacy constants comparison.
func (m *Matcher) add(extractor string, id string, line int) {
	switch extractor {
	case ExtractorFilename:
		m.byName[fold(id)] = max(m.byName[fold(id)], line+1)
	case ExtractorFilepath:
	default:
		k := fold(extractor) + " " + fold(id)
		m.byKey[k] = max(m.byKey[k], line+1)
	}
}

// Match returns the line of the last matching entry.
func (m *Matcher) Match(extractor *string, extractorID *string, relPath string) (int, bool) {
	best := 0
	if extractor != nil && extractorID != nil && *extractor != "" && *extractorID != "" {
		best = max(best, m.byKey[fold(*extractor)+" "+fold(*extractorID)])
	}
	name := path.Base(relPath)
	best = max(best, m.byName[fold(name)])
	if ext := path.Ext(name); ext != "" {
		best = max(best, m.byName[fold(strings.TrimSuffix(name, ext))])
	}
	return best - 1, best > 0
}

// Rank sets OrderRank of every video to its position in the playlist order: matched videos by their line, the others
// after them by first appearance in the library (as if they had been appended in that order). Ties keep the file order.
func Rank(entries []models.OrderEntry, vids []models.VideoListItem) {
	m := NewMatcher(entries)
	type key struct {
		idx   int
		line  int
		found bool
	}
	keys := make([]key, len(vids))
	for i, v := range vids {
		l, ok := m.Match(v.Extractor, v.ExtractorID, v.RelPath)
		keys[i] = key{idx: i, line: l, found: ok}
	}
	sort.SliceStable(keys, func(a, b int) bool {
		ka, kb := keys[a], keys[b]
		va, vb := &vids[ka.idx], &vids[kb.idx]
		switch {
		case ka.found != kb.found:
			return ka.found
		case ka.found && ka.line != kb.line:
			return ka.line < kb.line
		case !ka.found && !va.FirstSeenAt.Equal(vb.FirstSeenAt):
			return va.FirstSeenAt.Before(vb.FirstSeenAt)
		case va.RelPath != vb.RelPath:
			return va.RelPath < vb.RelPath
		}
		return va.ID < vb.ID
	})
	for rank, k := range keys {
		vids[k.idx].OrderRank = rank
	}
}

// AutoAddDateFormat is the date of appended lines (yyyy-MM-dd HH:mm, local time).
const AutoAddDateFormat = "2006-01-02 15:04"

// autoAddLine is the line OrderingList.GetOrderingOrInsert appends for a video without entry.
func autoAddLine(extractor *string, extractorID *string, relPath string, title string, now time.Time) Line {
	file := path.Base(relPath)
	date := now.Format(AutoAddDateFormat)
	switch {
	case extractor != nil && extractorID != nil && *extractor != "" && *extractorID != "":
		return Line{Kind: models.OrderLineEntry, Extractor: *extractor, ID: *extractorID, Date: date, Comment: "(auto-add) " + title + " (" + file + ")"}
	case title != "" && title != file:
		return Line{Kind: models.OrderLineEntry, Extractor: ExtractorFilename, ID: file, Date: date, Comment: "(auto-add) " + title}
	default:
		return Line{Kind: models.OrderLineEntry, Extractor: ExtractorFilename, ID: file, Date: date, Comment: "(auto-add)"}
	}
}
