package handler

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"time"

	"yotto"
	"yotto/api/reqctx"
	"yotto/models"
	"yotto/services/fsprobe"
	"yotto/services/jobs"
	"yotto/services/playlists"
	"yotto/views"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
)

var playlistFlash = map[string]string{
	"created":   "Playlist angelegt, der Ordner wird im Hintergrund gescannt.",
	"saved":     "Gespeichert.",
	"unchanged": "Keine Änderungen.",
	"deleted":   "Playlist gelöscht.",
	"scan":      "Scan gestartet.",
	"media":     "Erzeugen von Thumbnails und Previews gestartet.",
	"scanall":   "Scan aller Bibliotheken gestartet.",
}

type playlistURI struct {
	ID models.PlaylistID `uri:"id" binding:"required"`
}

type playlistForm struct {
	Name            string `form:"name"`
	Group           string `form:"group"`
	YoutubePlaylist string `form:"youtube_playlist"`
	Enabled         bool   `form:"enabled"`

	LibEnabled           bool   `form:"lib_enabled"`
	LibPath              string `form:"lib_path"`
	LibView              string `form:"lib_view"`
	LibSort              string `form:"lib_sort"`
	LibWidth             string `form:"lib_width"`
	LibMode              string `form:"lib_mode"`
	LibTitleFromFilename bool   `form:"lib_title_from_filename"`
	LibRecursion         int    `form:"lib_recursion"`
	LibFilter            string `form:"lib_filter"`
	LibPregenThumbs      bool   `form:"lib_pregen_thumbs"`
	LibPregenPreviews    bool   `form:"lib_pregen_previews"`
	LibPregenTranscodes  bool   `form:"lib_pregen_transcodes"`
}

func (f playlistForm) input() playlists.Input {
	lib := models.NewPlaylistLibrary("")
	lib.Enabled = f.LibEnabled
	lib.Path = f.LibPath
	lib.DefaultView = models.LibraryView(f.LibView)
	lib.DefaultSort = models.LibrarySort(f.LibSort)
	lib.DefaultWidth = models.LibraryWidth(f.LibWidth)
	lib.DefaultPlayMode = models.PlayMode(f.LibMode)
	lib.TitleFromFilename = f.LibTitleFromFilename
	lib.RecursionDepth = f.LibRecursion
	lib.FileFilter = f.LibFilter
	lib.PregenThumbs = f.LibPregenThumbs
	lib.PregenPreviews = f.LibPregenPreviews
	lib.PregenTranscodes = f.LibPregenTranscodes
	return playlists.Input{Name: f.Name, Group: f.Group, YoutubePlaylistID: f.YoutubePlaylist, Enabled: f.Enabled, Library: lib}
}

func actorID(ctx context.Context) *models.AccountID {
	if acc := reqctx.Account(ctx); acc != nil {
		return &acc.ID
	}
	return nil
}

func playlistsURL(id models.PlaylistID, msg string) string {
	u := "/admin/playlists"
	if id != "" {
		u += "/" + string(id)
	}
	if msg != "" {
		u += "?msg=" + url.QueryEscape(msg)
	}
	if id != "" {
		u += "#detail"
	}
	return u
}

// renderPlaylists renders the list with an optional detail form below it.
func (h Handler) renderPlaylists(ctx context.Context, status int, sel *views.PlaylistForm, msg string) ginext.HTTPResponse {
	overviews, err := h.app.DB.ListPlaylistOverviews(ctx)
	if err != nil {
		return ginext.Error(err)
	}

	states, err := h.app.Library.ScanStates(ctx)
	if err != nil {
		return ginext.Error(err)
	}

	d := views.AdminPlaylistsData{Selected: sel}
	if txt, ok := playlistFlash[msg]; ok {
		d.Flash = txt
	}
	groups := map[string]bool{}
	for _, o := range overviews {
		row := views.PlaylistRow{PlaylistOverview: o, ScanState: states[o.ID]}
		if sel != nil && sel.ID == o.ID {
			row.Selected = true
			sel.VideoCount, sel.MissingCount, sel.TotalSize = o.VideoCount, o.MissingCount, o.TotalSize
		}
		d.Rows = append(d.Rows, row)
		if o.Group != "" {
			groups[o.Group] = true
		}
	}
	for g := range groups {
		d.Groups = append(d.Groups, g)
	}
	sort.Strings(d.Groups)

	if sel != nil {
		sel.PathState = pathState(sel.Library.Path)
		sel.ScanState = states[sel.ID]
		if !sel.IsNew() {
			n, err := h.app.DB.CountVideoSidecarErrors(ctx, sel.ID)
			if err != nil {
				return ginext.Error(err)
			}
			sel.SidecarErrors = n
		}
	}

	return views.RenderStatus(ctx, status, views.AdminPlaylistsPage(d))
}

func pathState(p string) string {
	if p == "" {
		return ""
	}
	st, ok := fsprobe.StatTimeout(p, 500*time.Millisecond)
	switch {
	case !ok:
		return "hung"
	case !st.Exists:
		return "missing"
	case !st.IsDir:
		return "notdir"
	default:
		return "ok"
	}
}

func formFromInput(id models.PlaylistID, in playlists.Input) *views.PlaylistForm {
	return &views.PlaylistForm{
		ID:                id,
		Name:              in.Name,
		Group:             in.Group,
		YoutubePlaylistID: in.YoutubePlaylistID,
		Enabled:           in.Enabled,
		Library:           in.Library,
	}
}

func (h Handler) loadPlaylistForm(ctx context.Context, id models.PlaylistID) (*views.PlaylistForm, error) {
	p, err := h.app.DB.GetPlaylist(ctx, id)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, exerr.New(yotto.ErrEntityNotFound, "playlist not found").Str("id", string(id)).Build()
	}
	lib, err := h.app.DB.GetPlaylistLibrary(ctx, id)
	if err != nil {
		return nil, err
	}
	f := &views.PlaylistForm{ID: p.ID, Name: p.Name, Group: p.Group, Enabled: p.Enabled}
	if p.YoutubePlaylistID != nil {
		f.YoutubePlaylistID = *p.YoutubePlaylistID
	}
	if lib != nil {
		f.Library = *lib
	} else {
		f.Library = models.NewPlaylistLibrary(id)
		f.Library.Enabled = false
	}
	return f, nil
}

type flashQuery struct {
	Msg string `form:"msg"`
}

func (h Handler) AdminPlaylistsPage(pctx ginext.PreContext) ginext.HTTPResponse {
	var q flashQuery
	ctx, _, errResp := pctx.Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	return h.renderPlaylists(ctx, http.StatusOK, nil, q.Msg)
}

func (h Handler) AdminPlaylistNewPage(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, _, errResp := pctx.Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	return h.renderPlaylists(ctx, http.StatusOK, &views.PlaylistForm{Enabled: true, Library: models.NewPlaylistLibrary("")}, "")
}

func (h Handler) AdminPlaylistPage(pctx ginext.PreContext) ginext.HTTPResponse {
	var u playlistURI
	var q flashQuery
	ctx, _, errResp := pctx.URI(&u).Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	f, err := h.loadPlaylistForm(ctx, u.ID)
	if err != nil {
		if exerr.IsType(err, yotto.ErrEntityNotFound) {
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	return h.renderPlaylists(ctx, http.StatusOK, f, q.Msg)
}

func (h Handler) AdminPlaylistCreate(pctx ginext.PreContext) ginext.HTTPResponse {
	var f playlistForm
	ctx, _, errResp := pctx.Form(&f).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	in := f.input()
	p, err := h.app.Playlists.Create(ctx, in, actorID(ctx))
	if err != nil {
		if exerr.IsType(err, yotto.ErrValidation) {
			form := formFromInput("", in)
			form.Error = exerr.FromError(err).Message
			return h.renderPlaylists(ctx, http.StatusOK, form, "")
		}
		return ginext.Error(err)
	}
	if in.Library.Enabled {
		if _, err := h.app.Library.EnqueueScan(ctx, p.ID, jobs.Options{AccountID: actorID(ctx)}); err != nil {
			return ginext.Error(err)
		}
	}
	return ginext.Redirect(http.StatusSeeOther, playlistsURL(p.ID, "created"))
}

func (h Handler) AdminPlaylistUpdate(pctx ginext.PreContext) ginext.HTTPResponse {
	var u playlistURI
	var f playlistForm
	ctx, _, errResp := pctx.URI(&u).Form(&f).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	in := f.input()
	_, changed, err := h.app.Playlists.Update(ctx, u.ID, in, actorID(ctx))
	if err != nil {
		if exerr.IsType(err, yotto.ErrValidation) {
			form := formFromInput(u.ID, in)
			form.Error = exerr.FromError(err).Message
			return h.renderPlaylists(ctx, http.StatusOK, form, "")
		}
		return ginext.Error(err)
	}
	if len(changed) == 0 {
		return ginext.Redirect(http.StatusSeeOther, playlistsURL(u.ID, "unchanged"))
	}
	if in.Library.Enabled {
		if _, err := h.app.Library.EnqueueScan(ctx, u.ID, jobs.Options{AccountID: actorID(ctx)}); err != nil {
			return ginext.Error(err)
		}
	}
	return ginext.Redirect(http.StatusSeeOther, playlistsURL(u.ID, "saved"))
}

func (h Handler) AdminPlaylistDelete(pctx ginext.PreContext) ginext.HTTPResponse {
	var u playlistURI
	ctx, _, errResp := pctx.URI(&u).IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if err := h.app.Playlists.Delete(ctx, u.ID, actorID(ctx)); err != nil {
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, playlistsURL("", "deleted"))
}

func (h Handler) AdminPlaylistMove(pctx ginext.PreContext) ginext.HTTPResponse {
	type form struct {
		Dir string `form:"dir"`
	}
	var u playlistURI
	var f form
	ctx, _, errResp := pctx.URI(&u).Form(&f).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	dir := 1
	if f.Dir == "up" {
		dir = -1
	}
	if err := h.app.Playlists.Move(ctx, u.ID, dir, actorID(ctx)); err != nil {
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, playlistsURL("", ""))
}

func (h Handler) AdminPlaylistScan(pctx ginext.PreContext) ginext.HTTPResponse {
	var u playlistURI
	ctx, _, errResp := pctx.URI(&u).IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if _, err := h.app.Library.EnqueueScan(ctx, u.ID, jobs.Options{AccountID: actorID(ctx)}); err != nil {
		if exerr.IsType(err, yotto.ErrEntityNotFound) {
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, playlistsURL(u.ID, "scan"))
}

func (h Handler) AdminPlaylistsScanAll(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, _, errResp := pctx.IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if _, err := h.app.Library.EnqueueAllScans(ctx, jobs.Options{AccountID: actorID(ctx)}); err != nil {
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, playlistsURL("", "scanall"))
}

// AdminPlaylistMedia queues thumbnails and previews for all videos of the playlist, regardless of the pregeneration
// switches, and retries stored failures.
func (h Handler) AdminPlaylistMedia(pctx ginext.PreContext) ginext.HTTPResponse {
	var u playlistURI
	ctx, _, errResp := pctx.URI(&u).IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if _, err := h.app.Media.EnqueuePlaylist(ctx, u.ID, true, true, jobs.Options{AccountID: actorID(ctx)}); err != nil {
		if exerr.IsType(err, yotto.ErrEntityNotFound) {
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, playlistsURL(u.ID, "media"))
}
