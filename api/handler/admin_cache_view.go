package handler

import (
	"context"
	"net/http"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/jobs"
	"yotto/services/media"
	"yotto/views"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
)

// AdminCachePage shows the cache figures per playlist, read from the index only.
func (h Handler) AdminCachePage(pctx ginext.PreContext) ginext.HTTPResponse {
	type query struct {
		Fragment string `form:"fragment"`
	}
	var q query
	ctx, _, errResp := pctx.Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	d, err := h.cacheData(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	if q.Fragment == "main" {
		return views.Render(ctx, views.CacheMain(d))
	}
	return views.Render(ctx, views.AdminCachePage(d))
}

func (h Handler) cacheData(ctx context.Context) (views.AdminCacheData, error) {
	d := views.AdminCacheData{Disk: h.app.Overview.CacheDisk()}
	var err error
	if d.Figures, err = h.app.Media.CacheFiguresSnapshot(ctx); err != nil {
		return d, err
	}
	pls, err := h.app.DB.ListPlaylists(ctx)
	if err != nil {
		return d, err
	}
	libs, err := h.app.DB.ListPlaylistLibraries(ctx)
	if err != nil {
		return d, err
	}
	active, err := h.app.Media.ActivePlaylists(ctx)
	if err != nil {
		return d, err
	}
	byPL := make(map[models.PlaylistID]models.PlaylistLibrary, len(libs))
	for _, l := range libs {
		byPL[l.PlaylistID] = l
	}
	for _, p := range pls {
		lib, ok := byPL[p.ID]
		if !ok {
			continue
		}
		d.Rows = append(d.Rows, views.CacheRow{Playlist: p, Library: lib, Fig: d.Figures.Playlists[p.ID], Active: active[p.ID]})
	}

	last, err := h.app.DB.ListJobs(ctx, db.JobFilter{
		Types:  []string{media.TypeCacheReconcile},
		States: []models.JobState{models.JobStateOK, models.JobStateFailed},
		Limit:  1,
	})
	if err != nil {
		return d, err
	}
	if len(last) > 0 {
		d.LastReconcile = &last[0]
	}
	for typ, dst := range map[string]*bool{media.TypeCacheReconcile: &d.Reconciling, media.TypeCacheOrphans: &d.CleaningOrphans} {
		keys, err := h.app.Jobs.ActiveKeys(ctx, typ)
		if err != nil {
			return d, err
		}
		*dst = len(keys) > 0
	}
	return d, nil
}

type cacheGenerateForm struct {
	Playlist string `form:"playlist"`
}

// AdminCacheGenerate queues generation of everything missing for one playlist or all active libraries.
func (h Handler) AdminCacheGenerate(pctx ginext.PreContext) ginext.HTTPResponse {
	var f cacheGenerateForm
	ctx, _, errResp := pctx.Form(&f).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if _, err := h.app.Media.EnqueueMissing(ctx, models.PlaylistID(f.Playlist), jobs.Options{AccountID: actorID(ctx)}); err != nil {
		if exerr.IsType(err, yotto.ErrEntityNotFound) {
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, "/admin/cache")
}

func (h Handler) AdminCacheReconcile(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, _, errResp := pctx.Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if _, err := h.app.Media.EnqueueCacheReconcile(ctx, jobs.Options{AccountID: actorID(ctx)}); err != nil {
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, "/admin/cache")
}

func (h Handler) AdminCacheOrphans(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, _, errResp := pctx.Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if _, err := h.app.Media.EnqueueCacheOrphans(ctx, jobs.Options{AccountID: actorID(ctx)}); err != nil {
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, "/admin/cache")
}
