package handler

import (
	"context"
	"net/http"
	"net/url"

	"yotto"
	"yotto/models"
	"yotto/views"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
)

// dedupPageLimit is the number of decisions the page shows (newest first).
const dedupPageLimit = 200

var dedupFlash = map[string]string{
	"released": "Freigegeben: der nächste Download-Lauf lädt das Video.",
}

func (h Handler) renderDedup(ctx context.Context, status int, pid models.PlaylistID, flash string, errMsg string) ginext.HTTPResponse {
	p, err := h.app.DB.GetPlaylist(ctx, pid)
	if err != nil {
		return ginext.Error(err)
	}
	if p == nil {
		return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
	}
	d := views.AdminDedupData{Playlist: *p, Limit: dedupPageLimit, Flash: dedupFlash[flash], Error: errMsg}
	if d.Config, err = h.app.DB.GetPlaylistDownload(ctx, pid); err != nil {
		return ginext.Error(err)
	}
	if d.Counts, err = h.app.DB.CountDedupDecisions(ctx, pid); err != nil {
		return ginext.Error(err)
	}
	rows, err := h.app.DB.ListDedupDecisions(ctx, pid, dedupPageLimit)
	if err != nil {
		return ginext.Error(err)
	}
	tasks, err := h.app.DB.ListDownloadTasks(ctx, &pid)
	if err != nil {
		return ginext.Error(err)
	}
	names := map[models.DownloadTaskID]string{}
	for _, t := range tasks {
		names[t.ID] = t.Name
	}
	for _, r := range rows {
		d.Rows = append(d.Rows, views.NewDedupRow(r, names[r.TaskID]))
	}
	return views.RenderStatus(ctx, status, views.AdminDedupPage(d))
}

// AdminPlaylistDedupPage lists the auto-dedup decisions of a playlist.
func (h Handler) AdminPlaylistDedupPage(pctx ginext.PreContext) ginext.HTTPResponse {
	var u playlistURI
	var q flashQuery
	ctx, _, errResp := pctx.URI(&u).Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	return h.renderDedup(ctx, http.StatusOK, u.ID, q.Msg, "")
}

type dedupURI struct {
	ID       models.PlaylistID      `uri:"id" binding:"required"`
	Decision models.DedupDecisionID `uri:"decision" binding:"required"`
}

// AdminPlaylistDedupOverride releases a skipped duplicate ("trotzdem herunterladen") and opens the queued download.
func (h Handler) AdminPlaylistDedupOverride(pctx ginext.PreContext) ginext.HTTPResponse {
	var u dedupURI
	ctx, _, errResp := pctx.URI(&u).IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	j, err := h.app.Dedup.Override(ctx, u.ID, u.Decision, actorID(ctx))
	switch {
	case exerr.IsType(err, yotto.ErrEntityNotFound):
		return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
	case exerr.IsType(err, yotto.ErrValidation):
		return h.renderDedup(ctx, http.StatusConflict, u.ID, "", exerr.FromError(err).Message)
	case err != nil:
		return ginext.Error(err)
	case j != nil:
		return ginext.Redirect(http.StatusSeeOther, "/admin/jobs/"+string(j.ID)+"#detail")
	}
	return ginext.Redirect(http.StatusSeeOther, "/admin/playlists/"+string(u.ID)+"/dedup?msg="+url.QueryEscape("released"))
}
