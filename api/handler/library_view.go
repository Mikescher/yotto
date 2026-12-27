package handler

import (
	"context"
	"net/http"
	"strings"
	"time"

	"yotto/api/reqctx"
	"yotto/models"
	"yotto/services/apisync"
	"yotto/services/library"
	"yotto/views"

	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
	"github.com/gin-gonic/gin"
)

// lastPlaylistCookie remembers the playlist "/" opens.
const lastPlaylistCookie = "yotto_pl"

const searchLimit = 500

type idURI struct {
	ID string `uri:"id" binding:"required"`
}

// visiblePlaylists are the playlists the current account may browse, in display order.
func (h Handler) visiblePlaylists(ctx context.Context) ([]models.PlaylistOverview, error) {
	acc := reqctx.Account(ctx)
	if acc == nil {
		return nil, nil
	}
	all, err := h.app.DB.ListPlaylistOverviews(ctx)
	if err != nil {
		return nil, err
	}
	res := make([]models.PlaylistOverview, 0, len(all))
	for _, p := range all {
		if p.Browsable() && canBrowse(acc, p.ID, p.Enabled, true) {
			res = append(res, p)
		}
	}
	return res, nil
}

// listedPlaylists drops the unlisted playlists, except current (the one whose page is open).
func listedPlaylists(pls []models.PlaylistOverview, current models.PlaylistID) []models.PlaylistOverview {
	res := make([]models.PlaylistOverview, 0, len(pls))
	for _, p := range pls {
		if !p.Unlisted || p.ID == current {
			res = append(res, p)
		}
	}
	return res
}

// canBrowse is the one visibility rule for pages, fragments, JSON and media of a playlist.
func canBrowse(acc *models.Account, pid models.PlaylistID, playlistEnabled bool, libraryEnabled bool) bool {
	return acc != nil && playlistEnabled && libraryEnabled && acc.CanSee(pid)
}

// libraryState applies the shareable query parameters (view, sort, seed, width) on top of the defaults.
func libraryState(g *gin.Context, def views.LibraryState) views.LibraryState {
	s := def
	if v := models.LibraryView(g.Query("view")); v.Valid() {
		s.View = library.ListView(v)
	}
	if v := models.LibrarySort(g.Query("sort")); v.Valid() {
		s.Sort = library.ListSort(v)
	}
	if v := models.LibraryWidth(g.Query("width")); v.Valid() {
		s.Width = v
	}
	if s.Sort == models.LibrarySortRandom {
		s.Seed = g.Query("seed")
	}
	return s
}

func (h Handler) LibraryIndex(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, g, errResp := pctx.Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	pls, err := h.visiblePlaylists(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	pls = listedPlaylists(pls, "")
	if len(pls) == 0 {
		return views.Render(ctx, views.LibraryEmptyPage())
	}

	target := pls[0].ID
	if last, err := g.Cookie(lastPlaylistCookie); err == nil {
		for _, p := range pls {
			if string(p.ID) == last {
				target = p.ID
			}
		}
	}
	return ginext.Redirect(http.StatusFound, "/p/"+string(target))
}

func (h Handler) PlaylistPage(pctx ginext.PreContext) ginext.HTTPResponse {
	var u idURI
	ctx, g, errResp := pctx.URI(&u).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	pls, err := h.visiblePlaylists(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	var cur *models.PlaylistOverview
	for i := range pls {
		if string(pls[i].ID) == u.ID {
			cur = &pls[i]
		}
	}
	if cur == nil {
		return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
	}

	items, err := h.app.DB.ListYTItems(ctx, cur.ID)
	if err != nil {
		return ginext.Error(err)
	}
	var lv apisync.LibraryView
	var def views.LibraryState
	if cur.APIOnly() {
		titles, err := h.app.DB.ListPlaylistYTItemTitles(ctx, cur.ID)
		if err != nil {
			return ginext.Error(err)
		}
		lv = apisync.APIOnlyLibrary(items, titles)
		def = views.LibraryState{View: models.LibraryViewCompact, Sort: models.LibrarySortOrderAsc, Width: models.LibraryWidthNormal, Mode: models.PlayModeAuto}
		if cur.APISync.ReverseOrder {
			def.Sort = models.LibrarySortOrderDesc
		}
	} else {
		vids, err := h.app.DB.ListLibraryVideos(ctx, cur.ID)
		if err != nil {
			return ginext.Error(err)
		}
		archived, err := h.app.DB.ArchivedVideoIDs(ctx, cur.ID)
		if err != nil {
			return ginext.Error(err)
		}
		lv = apisync.AnnotateLibrary(vids, items, archived, cur.HasSyncedAPI())
		lib := cur.Library
		def = views.LibraryState{
			View:  library.ListView(lib.DefaultView),
			Sort:  library.ListSort(lib.DefaultSort),
			Width: library.ListWidth(lib.DefaultWidth),
			Mode:  library.ListPlayMode(lib.DefaultPlayMode),
		}
	}
	vids := lv.Videos
	if err := h.app.Order.RankVideos(ctx, cur.ID, vids); err != nil {
		return ginext.Error(err)
	}
	state := libraryState(g, def)
	library.SortVideos(vids, state.Sort, state.Seed)

	states, err := h.app.Library.ScanStates(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	d := views.LibraryPageData{
		Picker:    views.BuildPicker(listedPlaylists(pls, cur.ID), states, cur.ID),
		Key:       string(cur.ID),
		Base:      "/p/" + string(cur.ID),
		Defaults:  def,
		State:     state,
		Videos:    vids,
		Now:       time.Now(),
		Playlist:  cur,
		ScanState: states[cur.ID],
		WithDesc:  state.View == models.LibraryViewDetailed,
		HasYT:     len(items) > 0,
		YTGone:    lv.Gone,
		YTPending: lv.Pending,
	}
	resp := views.Render(ctx, views.LibraryPage(d))
	if cur.Unlisted {
		return resp
	}
	return resp.
		WithCookie(lastPlaylistCookie, string(cur.ID), 365*24*3600, "/", "", h.app.Conf.CookieSecure, true)
}

func (h Handler) SearchPage(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, g, errResp := pctx.Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	pls, err := h.visiblePlaylists(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	pls = listedPlaylists(pls, "")

	q := strings.TrimSpace(g.Query("q"))
	ids := make([]models.PlaylistID, 0, len(pls))
	names := make(map[models.PlaylistID]string, len(pls))
	for _, p := range pls {
		if !p.HasLibrary() {
			continue
		}
		ids = append(ids, p.ID)
		names[p.ID] = p.FullName()
	}
	vids, truncated, err := h.app.DB.SearchVideos(ctx, strings.Fields(q), ids, searchLimit)
	if err != nil {
		return ginext.Error(err)
	}

	def := views.LibraryState{View: models.LibraryViewDetailed, Sort: models.LibrarySortDateDesc, Width: models.LibraryWidthNormal, Mode: models.PlayModeAuto}
	state := libraryState(g, def)
	if library.IsOrderSort(state.Sort) {
		state.Sort = def.Sort
	}
	library.SortVideos(vids, state.Sort, state.Seed)

	states, err := h.app.Library.ScanStates(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	d := views.LibraryPageData{
		Picker:        views.BuildPicker(pls, states, ""),
		Key:           "search",
		Base:          "/search",
		Defaults:      def,
		State:         state,
		Videos:        vids,
		Now:           time.Now(),
		Query:         q,
		Truncated:     truncated,
		PlaylistNames: names,
		WithDesc:      true,
	}
	return views.Render(ctx, views.LibraryPage(d))
}
