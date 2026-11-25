package handler

import (
	"net/http"

	"yotto"
	"yotto/models"
	"yotto/services/jobs"
	"yotto/views"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
)

type videoMediaForm struct {
	Force bool   `form:"force"`
	Tab   string `form:"tab"`
}

// AdminVideoMedia queues probe, thumbnails and preview of one video (missing ones, all with force=1)
// and returns to the timeline tab (or the metadata tab, tab=info) of its watch page.
func (h Handler) AdminVideoMedia(pctx ginext.PreContext) ginext.HTTPResponse {
	var u idURI
	var f videoMediaForm
	ctx, _, errResp := pctx.URI(&u).Form(&f).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if _, err := h.app.Media.EnqueueVideo(ctx, models.VideoID(u.ID), f.Force, jobs.Options{AccountID: actorID(ctx)}); err != nil {
		if exerr.IsType(err, yotto.ErrEntityNotFound) {
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	tab := "timeline"
	if f.Tab == "info" {
		tab = "info"
	}
	return ginext.Redirect(http.StatusSeeOther, "/watch/"+u.ID+"?tab="+tab+"#tabs")
}

// AdminVideoTranscode queues a transcode of one video into the cache and returns to its metadata tab.
func (h Handler) AdminVideoTranscode(pctx ginext.PreContext) ginext.HTTPResponse {
	var u idURI
	ctx, _, errResp := pctx.URI(&u).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if _, err := h.app.Media.EnqueueVideoTranscode(ctx, models.VideoID(u.ID), jobs.Options{AccountID: actorID(ctx)}); err != nil {
		if exerr.IsType(err, yotto.ErrEntityNotFound) {
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, "/watch/"+u.ID+"?tab=info#tabs")
}
