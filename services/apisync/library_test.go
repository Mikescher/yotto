package apisync

import (
	"testing"
	"time"

	"yotto/models"
)

func TestAnnotateLibraryPending(t *testing.T) {
	yt := "youtube"
	local := "loc00000001"
	vids := []models.VideoListItem{{Extractor: &yt, ExtractorID: &local}}
	now := time.Now()
	items := []models.YTItem{
		{VideoID: local, Title: "local"},
		{VideoID: "new00000001", Title: "new"},
		{VideoID: "arc00000001", Title: "downloaded, then deleted"},
		{VideoID: "rem00000001", Title: "removed", RemovedAt: &now},
	}
	lv := AnnotateLibrary(vids, items, map[string]bool{"arc00000001": true}, true)
	if lv.Pending != 1 || len(lv.Videos) != 2 || lv.Videos[1].YT == nil || lv.Videos[1].YT.VideoID != "new00000001" {
		t.Fatalf("pending %d, videos %+v", lv.Pending, lv.Videos)
	}
}
