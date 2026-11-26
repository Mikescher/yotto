package library

import (
	"hash/fnv"
	"math"
	"sort"
	"strings"
	"time"

	"yotto/models"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

// NewWindow is how long a video counts as "neu" after it appeared in the library.
const NewWindow = 30 * 24 * time.Hour

// IsNew uses the earlier of first scan and file mtime: the initial scan of an existing folder must not mark everything as new.
func IsNew(v models.VideoListItem, now time.Time) bool {
	t := v.FirstSeenAt
	if !v.MTime.IsZero() && v.MTime.Before(t) {
		t = v.MTime
	}
	return now.Sub(t) < NewWindow
}

func ListView(v models.LibraryView) models.LibraryView {
	if !v.Valid() {
		return models.LibraryViewGrid
	}
	return v
}

// ListSort is a sort the library can apply; unknown values fall back to date.
func ListSort(s models.LibrarySort) models.LibrarySort {
	if !s.Valid() {
		return models.LibrarySortDateDesc
	}
	return s
}

// IsOrderSort: the playlist order sorts need OrderRank (ordersync.Rank) and only exist within one playlist.
func IsOrderSort(s models.LibrarySort) bool {
	return s == models.LibrarySortOrderAsc || s == models.LibrarySortOrderDesc
}

// ListPlayMode is the mode the player uses; unknown values fall back to auto.
func ListPlayMode(m models.PlayMode) models.PlayMode {
	if !m.Valid() {
		return models.PlayModeAuto
	}
	return m
}

func ListWidth(w models.LibraryWidth) models.LibraryWidth {
	if !w.Valid() {
		return models.LibraryWidthNormal
	}
	return w
}

// RandomKey orders videos for the random sort. web/ts/controllers/library.ts computes the same FNV-1a value
// (over seed + id, both ASCII) so server and client shuffle identically.
func RandomKey(seed string, id models.VideoID) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(seed))
	_, _ = h.Write([]byte(id))
	return h.Sum32()
}

// DurationSeconds rounds a duration to whole seconds; the client sorts and filters by this value (data-du).
func DurationSeconds(d float64) int {
	return int(math.Round(d))
}

// SortVideos sorts in place; mode must be normalised with ListSort. Missing values sort last. The order sorts
// expect OrderRank to be filled.
func SortVideos(vids []models.VideoListItem, mode models.LibrarySort, seed string) {
	coll := collate.New(language.German, collate.IgnoreCase, collate.Numeric)
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	cmpStr := func(a, b string) int {
		switch {
		case a == b:
			return 0
		case a == "":
			return 1
		case b == "":
			return -1
		}
		return coll.CompareString(a, b)
	}
	byTitle := func(a, b *models.VideoListItem) int {
		if c := coll.CompareString(a.Title, b.Title); c != 0 {
			return c
		}
		return strings.Compare(a.RelPath, b.RelPath)
	}
	byDate := func(a, b *models.VideoListItem, desc bool) int {
		da, db := str(a.UploadDate), str(b.UploadDate)
		switch {
		case da == db:
			return byTitle(a, b)
		case da == "":
			return 1
		case db == "":
			return -1
		case desc:
			return strings.Compare(db, da)
		default:
			return strings.Compare(da, db)
		}
	}

	var cmp func(a, b *models.VideoListItem) int
	switch mode {
	case models.LibrarySortOrderAsc:
		cmp = func(a, b *models.VideoListItem) int { return a.OrderRank - b.OrderRank }
	case models.LibrarySortOrderDesc:
		cmp = func(a, b *models.VideoListItem) int { return b.OrderRank - a.OrderRank }
	case models.LibrarySortDateAsc:
		cmp = func(a, b *models.VideoListItem) int { return byDate(a, b, false) }
	case models.LibrarySortTitle:
		cmp = byTitle
	case models.LibrarySortDuration:
		cmp = func(a, b *models.VideoListItem) int {
			switch {
			case a.Duration == nil && b.Duration == nil:
				return byTitle(a, b)
			case a.Duration == nil:
				return 1
			case b.Duration == nil:
				return -1
			case DurationSeconds(*a.Duration) != DurationSeconds(*b.Duration):
				return DurationSeconds(*b.Duration) - DurationSeconds(*a.Duration)
			}
			return byTitle(a, b)
		}
	case models.LibrarySortUploader:
		cmp = func(a, b *models.VideoListItem) int {
			if c := cmpStr(str(a.Uploader), str(b.Uploader)); c != 0 {
				return c
			}
			return byDate(a, b, true)
		}
	case models.LibrarySortFilename:
		cmp = func(a, b *models.VideoListItem) int {
			if c := coll.CompareString(a.RelPath, b.RelPath); c != 0 {
				return c
			}
			return strings.Compare(a.RelPath, b.RelPath)
		}
	case models.LibrarySortRandom:
		cmp = func(a, b *models.VideoListItem) int {
			ka, kb := RandomKey(seed, a.ID), RandomKey(seed, b.ID)
			switch {
			case ka < kb:
				return -1
			case ka > kb:
				return 1
			}
			return strings.Compare(string(a.ID), string(b.ID))
		}
	default:
		cmp = func(a, b *models.VideoListItem) int { return byDate(a, b, true) }
	}

	sort.SliceStable(vids, func(i, j int) bool { return cmp(&vids[i], &vids[j]) < 0 })
}
