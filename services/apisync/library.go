package apisync

import (
	"strings"

	"yotto/models"
)

// LibraryView joins the API state of a playlist into its library list.
type LibraryView struct {
	Videos []models.VideoListItem
	// Gone counts local videos removed or unavailable on YouTube (or, without a library, such entries)
	Gone    int
	Pending int
}

// AnnotateLibrary links the local videos to their YouTube entries and appends a placeholder for every entry still
// listed on YouTube that has no local file and is not in archived (downloaded once, then deleted or moved), if
// withPending.
func AnnotateLibrary(vids []models.VideoListItem, items []models.YTItem, archived map[string]bool, withPending bool) LibraryView {
	byID := make(map[string]*models.YTItem, len(items))
	for i := range items {
		byID[items[i].VideoID] = &items[i]
	}
	local := make(map[string]bool, len(vids))
	res := LibraryView{Videos: vids}
	for i := range res.Videos {
		v := &res.Videos[i]
		if v.Extractor == nil || v.ExtractorID == nil || !strings.EqualFold(*v.Extractor, "youtube") {
			continue
		}
		local[*v.ExtractorID] = true
		if it, ok := byID[*v.ExtractorID]; ok {
			v.YT = it
			if v.GoneOnYT() {
				res.Gone++
			}
		}
	}
	if !withPending {
		return res
	}
	for i := range items {
		it := &items[i]
		if local[it.VideoID] || archived[it.VideoID] || it.RemovedAt != nil || it.UnavailableSince != nil {
			continue
		}
		p := Placeholder(it)
		p.Pending = true
		res.Videos = append(res.Videos, p)
		res.Pending++
	}
	return res
}

// APIOnlyLibrary lists every entry the YouTube playlist ever had, as placeholders, except videos taken off the
// playlist while YouTube still had them. Entries now titled "Deleted video" or "Private video" show the last real
// title of their title history.
func APIOnlyLibrary(items []models.YTItem, titles []models.YTItemTitle) LibraryView {
	real := map[string]string{}
	for _, t := range titles {
		if !IsDeletionMarker(t.Title) {
			real[t.VideoID] = t.Title
		}
	}
	res := LibraryView{Videos: make([]models.VideoListItem, 0, len(items))}
	for i := range items {
		if items[i].RemovedAt != nil && !items[i].Gone() {
			continue
		}
		p := Placeholder(&items[i])
		if t, ok := real[p.YT.VideoID]; ok && IsDeletionMarker(p.Title) {
			p.Title = t
		}
		if p.GoneOnYT() {
			res.Gone++
		}
		res.Videos = append(res.Videos, p)
	}
	return res
}

// Placeholder is the card of a YouTube entry without a local file.
func Placeholder(it *models.YTItem) models.VideoListItem {
	v := models.VideoListItem{
		ID:          models.VideoID("yt:" + it.VideoID),
		PlaylistID:  it.PlaylistID,
		Extractor:   new("youtube"),
		ExtractorID: new(it.VideoID),
		Title:       it.Title,
		FirstSeenAt: it.FirstSeen,
		YT:          it,
		Placeholder: true,
	}
	if it.ChannelTitle != "" {
		v.Uploader = new(it.ChannelTitle)
	}
	if it.PublishedAt != nil {
		v.UploadDate = new(it.PublishedAt.UTC().Format("20060102"))
	}
	if it.DurationMS != nil {
		v.Duration = new(float64(*it.DurationMS) / 1000)
	}
	return v
}
