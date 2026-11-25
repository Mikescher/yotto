package handler

import (
	"context"
	"net/http"
	"strings"
	"time"

	"yotto/api/reqctx"
	"yotto/models"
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
// Per-account restrictions arrive with M8; until then a non-admin needs all_playlists.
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
		if canBrowse(acc, p.Enabled, p.Library != nil && p.Library.Enabled) {
			res = append(res, p)
		}
	}
	return res, nil
}

func canBrowse(acc *models.Account, playlistEnabled bool, libraryEnabled bool) bool {
	return acc != nil && playlistEnabled && libraryEnabled && (acc.IsAdmin() || acc.AllPlaylists)
}

func (h Handler) scanStates(pls []models.PlaylistOverview) map[models.PlaylistID]string {
	res := make(map[models.PlaylistID]string, len(pls))
	for _, p := range pls {
		if st := h.app.Library.State(p.ID); st != library.ScanStateIdle {
			res[p.ID] = string(st)
		}
	}
	return res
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

	vids, err := h.app.DB.ListLibraryVideos(ctx, cur.ID)
	if err != nil {
		return ginext.Error(err)
	}

	lib := cur.Library
	def := views.LibraryState{
		View:  library.ListView(lib.DefaultView),
		Sort:  library.ListSort(lib.DefaultSort),
		Width: library.ListWidth(lib.DefaultWidth),
		Mode:  library.ListPlayMode(lib.DefaultPlayMode),
	}
	state := libraryState(g, def)
	library.SortVideos(vids, state.Sort, state.Seed)

	states := h.scanStates(pls)
	d := views.LibraryPageData{
		Picker:    views.BuildPicker(pls, states, cur.ID),
		Key:       string(cur.ID),
		Base:      "/p/" + string(cur.ID),
		Defaults:  def,
		State:     state,
		Videos:    vids,
		Now:       time.Now(),
		Playlist:  cur,
		ScanState: states[cur.ID],
		WithDesc:  state.View == models.LibraryViewDetailed,
	}
	return views.Render(ctx, views.LibraryPage(d)).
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

	q := strings.TrimSpace(g.Query("q"))
	ids := make([]models.PlaylistID, 0, len(pls))
	names := make(map[models.PlaylistID]string, len(pls))
	for _, p := range pls {
		ids = append(ids, p.ID)
		names[p.ID] = p.FullName()
	}
	vids, truncated, err := h.app.DB.SearchVideos(ctx, strings.Fields(q), ids, searchLimit)
	if err != nil {
		return ginext.Error(err)
	}

	def := views.LibraryState{View: models.LibraryViewDetailed, Sort: models.LibrarySortDateDesc, Width: models.LibraryWidthNormal, Mode: models.PlayModeAuto}
	state := libraryState(g, def)
	library.SortVideos(vids, state.Sort, state.Seed)

	d := views.LibraryPageData{
		Picker:        views.BuildPicker(pls, h.scanStates(pls), ""),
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

// WatchPage is a placeholder until the player exists.
func (h Handler) WatchPage(pctx ginext.PreContext) ginext.HTTPResponse {
	var u idURI
	ctx, _, errResp := pctx.URI(&u).Start()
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
	for i := range pls {
		if pls[i].ID == v.PlaylistID {
			return views.Render(ctx, views.WatchPlaceholderPage(*v, pls[i]))
		}
	}
	return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
}
