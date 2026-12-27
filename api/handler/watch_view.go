package handler

import (
	"net/http"
	"slices"
	"strings"

	"yotto/api/reqctx"
	"yotto/models"
	"yotto/services/library"
	"yotto/services/media"
	"yotto/views"

	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
	"github.com/gin-gonic/gin"
)

const upNextCount = 12

type watchURI struct {
	ID   string `uri:"id" binding:"required"`
	Mode string `uri:"mode"`
}

// WatchPage renders player, metadata and "Weiter in …". ?sort=&seed= choose the order of the up-next list,
// ?tab= the open tab, ?t= the start offset; ?fragment=upnext returns only the up-next list.
func (h Handler) WatchPage(pctx ginext.PreContext) ginext.HTTPResponse {
	var u idURI
	ctx, g, errResp := pctx.URI(&u).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	v, err := h.app.DB.GetVideo(ctx, models.VideoID(u.ID))
	if err != nil {
		return ginext.Error(err)
	}
	if v == nil {
		return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
	}
	pls, err := h.visiblePlaylists(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	var pl *models.PlaylistOverview
	for i := range pls {
		if pls[i].ID == v.PlaylistID {
			pl = &pls[i]
		}
	}
	if pl == nil || !pl.HasLibrary() {
		return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
	}

	upNext, err := h.upNext(ctx, g, *v, *pl)
	if err != nil {
		return ginext.Error(err)
	}
	if g.Query("fragment") == "upnext" {
		return views.Render(ctx, views.UpNext(upNext))
	}

	states, err := h.app.Library.ScanStates(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	probe, err := h.app.DB.GetVideoProbe(ctx, v.ID)
	if err != nil {
		return ginext.Error(err)
	}
	entries, err := h.app.DB.ListCacheEntries(ctx, v.CacheHash())
	if err != nil {
		return ginext.Error(err)
	}
	isAdmin := reqctx.Account(ctx).IsAdmin()
	mediaJob, transcodeJob := false, false
	if isAdmin {
		if mediaJob, err = h.app.Media.VideoJobActive(ctx, v.ID); err != nil {
			return ginext.Error(err)
		}
		if transcodeJob, err = h.app.Media.TranscodeJobActive(ctx, v.ID); err != nil {
			return ginext.Error(err)
		}
	}
	ts, err := h.app.Media.TranscodeSettings(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	prof := ts.Build()
	tc := views.TranscodeInfo{Profile: prof.Variant, LiveType: prof.MimeType(), Job: transcodeJob}
	if e := media.UsableTranscode(entries, prof); e != nil {
		tc.Cached, tc.CachedType = e, media.TranscodeMimeType(*e)
	}

	history, err := h.watchHistory(ctx, *v)
	if err != nil {
		return ginext.Error(err)
	}

	d := views.WatchPageData{
		History:      history,
		Probe:        probe,
		CacheEntries: entries,
		MediaJob:     mediaJob,
		Transcode:    tc,
		IsAdmin:      isAdmin,
		Video:        *v,
		Playlist:     *pl,
		Picker:       views.BuildPicker(listedPlaylists(pls, pl.ID), states, pl.ID),
		DefaultMode:  library.ListPlayMode(pl.Library.DefaultPlayMode),
		Tab:          views.ValidWatchTab(g.Query("tab")),
		StartAt:      parseStartAt(g.Query("t")),
		UpNext:       upNext,
	}
	if d.Duration() > 0 && v.MissingSince == nil {
		d.Transcode.HLS = h.app.MediaURLs.Sign("/media/hls/"+string(v.ID)+"/"+hlsPlaylistFile, *reqctx.Account(ctx))
	}
	return views.Render(ctx, views.WatchPage(d))
}

const historyEventLimit = 200

func (h Handler) watchHistory(ctx *ginext.AppContext, v models.Video) (views.WatchHistory, error) {
	var item *models.YTItem
	var titles []models.YTItemTitle
	if v.YoutubeID != nil && *v.YoutubeID != "" {
		var err error
		if item, err = h.app.DB.GetYTItem(ctx, v.PlaylistID, *v.YoutubeID); err != nil {
			return views.WatchHistory{}, err
		}
		if titles, err = h.app.DB.ListYTItemTitles(ctx, v.PlaylistID, *v.YoutubeID); err != nil {
			return views.WatchHistory{}, err
		}
	}
	evs, err := h.app.Events.VideoEvents(ctx, v.ID, historyEventLimit)
	if err != nil {
		return views.WatchHistory{}, err
	}
	// e.g. a duplicate skipped in another playlist names that playlist's video
	acc := reqctx.Account(ctx)
	evs = slices.DeleteFunc(evs, func(e models.Event) bool {
		return e.PlaylistID != nil && !acc.CanSee(models.PlaylistID(*e.PlaylistID))
	})
	return views.BuildWatchHistory(item, titles, evs), nil
}

// parseStartAt accepts seconds ("95") and YouTube-style values ("1m35s", "95s").
func parseStartAt(s string) int {
	if s == "" {
		return 0
	}
	total, cur := 0, 0
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			cur = cur*10 + int(r-'0')
			if cur > 1_000_000 {
				return 0
			}
		case r == 'h':
			total, cur = total+cur*3600, 0
		case r == 'm':
			total, cur = total+cur*60, 0
		case r == 's':
			total, cur = total+cur, 0
		default:
			return 0
		}
	}
	return total + cur
}

func (h Handler) upNext(ctx *ginext.AppContext, g *gin.Context, v models.Video, pl models.PlaylistOverview) (views.UpNextData, error) {
	def := library.ListSort(pl.Library.DefaultSort)
	sort, seed := def, ""
	if s := models.LibrarySort(g.Query("sort")); s.Valid() {
		sort = library.ListSort(s)
	}
	if sort == models.LibrarySortRandom {
		seed = g.Query("seed")
	}

	d := views.UpNextData{VideoID: v.ID, Playlist: pl, Sort: sort, Seed: seed, SortQuery: views.UpNextSortQuery(sort, seed, def)}

	vids, err := h.app.DB.ListLibraryVideos(ctx, pl.ID)
	if err != nil {
		return d, err
	}
	if err := h.app.Order.RankVideos(ctx, pl.ID, vids); err != nil {
		return d, err
	}
	library.SortVideos(vids, sort, seed)

	idx := -1
	for i := range vids {
		if vids[i].ID == v.ID {
			idx = i
			break
		}
	}
	d.Total = len(vids)
	d.Position = idx + 1
	n := min(upNextCount, len(vids)-1)
	if idx < 0 {
		n = min(upNextCount, len(vids))
	}
	for i := 1; i <= n; i++ {
		d.Items = append(d.Items, vids[(idx+i+len(vids))%len(vids)])
	}
	return d, nil
}

// Go sends the browser to a video in one of the external modes; links to it are minted on click, so the
// signed URL is always fresh. Without a source URL "youtube" falls back to the watch page.
func (h Handler) Go(pctx ginext.PreContext) ginext.HTTPResponse {
	var u watchURI
	ctx, g, errResp := pctx.URI(&u).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	vf, err := h.playableVideo(ctx, u.ID)
	if err != nil {
		return ginext.Error(err)
	}
	if vf == nil {
		return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
	}
	acc := reqctx.Account(ctx)

	var target string
	switch models.PlayMode(u.Mode) {
	case models.PlayModeFile:
		target = h.app.MediaURLs.Sign("/media/file/"+string(vf.ID), *acc)
	case models.PlayModeTranscode:
		e, err := h.app.Media.CachedTranscode(ctx, strOrEmpty(vf.FileHash))
		if err != nil {
			return ginext.Error(err)
		}
		if e != nil {
			target = h.app.MediaURLs.Sign("/media/transcode/"+string(vf.ID), *acc)
		} else {
			target = h.app.MediaURLs.Sign("/media/live/"+string(vf.ID), *acc)
		}
	case models.PlayModeDownload:
		target = h.app.MediaURLs.Sign("/media/download/"+string(vf.ID), *acc)
	case models.PlayModeVLC:
		target = "vlc://" + requestOrigin(g) + h.app.MediaURLs.Sign("/media/file/"+string(vf.ID), *acc)
	case models.PlayModeYouTube:
		v, err := h.app.DB.GetVideo(ctx, vf.ID)
		if err != nil {
			return ginext.Error(err)
		}
		target = v.SourceURL()
		if target == "" {
			target = "/watch/" + string(vf.ID)
		}
	default:
		return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
	}
	return ginext.Redirect(http.StatusFound, target).WithHeader("Cache-Control", "no-store")
}

// requestOrigin is scheme://host as the browser sees it; behind the reverse proxy from X-Forwarded-Proto/-Host.
func requestOrigin(g *gin.Context) string {
	scheme := "http"
	if g.Request.TLS != nil {
		scheme = "https"
	}
	if p := firstHeaderValue(g.GetHeader("X-Forwarded-Proto")); p == "http" || p == "https" {
		scheme = p
	}
	host := g.Request.Host
	if fwd := firstHeaderValue(g.GetHeader("X-Forwarded-Host")); fwd != "" {
		host = fwd
	}
	return scheme + "://" + host
}

func firstHeaderValue(v string) string {
	first, _, _ := strings.Cut(v, ",")
	return strings.TrimSpace(first)
}
