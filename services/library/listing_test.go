package library

import (
	"testing"
	"time"

	"yotto/models"
)

func TestSortVideos(t *testing.T) {
	s := func(v string) *string { return &v }
	f := func(v float64) *float64 { return &v }
	vids := []models.VideoListItem{
		{ID: "VID1", Title: "b 10", RelPath: "c.mkv", UploadDate: s("20200101"), Duration: f(60), Uploader: s("Zed")},
		{ID: "VID2", Title: "B 9", RelPath: "a.mkv", UploadDate: nil, Duration: nil, Uploader: nil},
		{ID: "VID3", Title: "Ärger", RelPath: "b10.mkv", UploadDate: s("20210101"), Duration: f(600), Uploader: s("anna")},
		{ID: "VID4", Title: "zebra", RelPath: "b9.mkv", UploadDate: s("20190101"), Duration: f(60), Uploader: s("Zed")},
	}
	order := func() string {
		out := ""
		for _, v := range vids {
			out += string(v.ID[3:])
		}
		return out
	}
	for mode, want := range map[models.LibrarySort]string{
		models.LibrarySortDateDesc: "3142",
		models.LibrarySortDateAsc:  "4132",
		models.LibrarySortTitle:    "3214",
		models.LibrarySortDuration: "3142",
		models.LibrarySortUploader: "3142",
		models.LibrarySortFilename: "2431",
	} {
		SortVideos(vids, mode, "")
		if got := order(); got != want {
			t.Errorf("%s: got %s, want %s", mode, got, want)
		}
	}

	SortVideos(vids, models.LibrarySortRandom, "seed")
	first := order()
	SortVideos(vids, models.LibrarySortTitle, "")
	SortVideos(vids, models.LibrarySortRandom, "seed")
	if order() != first {
		t.Error("random sort is not deterministic for a seed")
	}
}

func TestSortDurationRoundsLikeClient(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	// 59.6 and 60.4 are both 60 s on the cards (data-du), so the title decides
	vids := []models.VideoListItem{
		{ID: "VID1", Title: "b", RelPath: "b.mkv", Duration: f(60.4)},
		{ID: "VID2", Title: "a", RelPath: "a.mkv", Duration: f(59.6)},
		{ID: "VID3", Title: "c", RelPath: "c.mkv", Duration: f(60.5)},
	}
	SortVideos(vids, models.LibrarySortDuration, "")
	if got := string(vids[0].ID + vids[1].ID + vids[2].ID); got != "VID3VID2VID1" {
		t.Fatalf("got %s", got)
	}
}

func TestRandomKeyIsFNV1a(t *testing.T) {
	// the client (web/ts/controllers/library.ts) hashes the same way
	if got := RandomKey("a", ""); got != 0xe40c292c {
		t.Fatalf("got %#x", got)
	}
}

func TestIsNew(t *testing.T) {
	now := time.Now()
	old := now.Add(-400 * 24 * time.Hour)
	if IsNew(models.VideoListItem{FirstSeenAt: now, MTime: old}, now) {
		t.Error("first scan of an old file must not count as new")
	}
	if !IsNew(models.VideoListItem{FirstSeenAt: now.Add(-time.Hour), MTime: now}, now) {
		t.Error("recent file should be new")
	}
}

func TestListFallbacks(t *testing.T) {
	if ListView(models.LibraryViewTimeline) != models.LibraryViewTimeline || ListView("x") != models.LibraryViewGrid || ListSort(models.LibrarySortOrderAsc) != models.LibrarySortOrderAsc || ListSort("x") != models.LibrarySortDateDesc ||
		ListPlayMode(models.PlayModeTranscode) != models.PlayModeTranscode || ListPlayMode("x") != models.PlayModeAuto || ListWidth("x") != models.LibraryWidthNormal {
		t.Error("fallbacks")
	}
}

func TestSortOrder(t *testing.T) {
	vids := []models.VideoListItem{{ID: "VID1", OrderRank: 2}, {ID: "VID2", OrderRank: 0}, {ID: "VID3", OrderRank: 1}}
	SortVideos(vids, models.LibrarySortOrderAsc, "")
	if got := string(vids[0].ID + vids[1].ID + vids[2].ID); got != "VID2VID3VID1" {
		t.Fatalf("asc: %s", got)
	}
	SortVideos(vids, models.LibrarySortOrderDesc, "")
	if got := string(vids[0].ID + vids[1].ID + vids[2].ID); got != "VID1VID3VID2" {
		t.Fatalf("desc: %s", got)
	}
}
