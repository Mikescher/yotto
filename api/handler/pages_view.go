package handler

import (
	"context"
	"net/http"
	"time"

	"yotto"
	"yotto/views"

	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
)

func (h Handler) AdminOverviewPage(pctx ginext.PreContext) ginext.HTTPResponse {
	type query struct {
		Fragment string `form:"fragment"`
	}
	var q query
	ctx, _, errResp := pctx.Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	d, err := h.overviewData(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	if q.Fragment == "main" {
		return views.Render(ctx, views.OverviewMain(d))
	}
	return views.Render(ctx, views.AdminOverviewPage(d))
}

func (h Handler) overviewData(ctx context.Context) (views.AdminOverviewData, error) {
	now := time.Now()
	ov := h.app.Overview

	schema, err := h.app.DB.SchemaVersion(ctx)
	if err != nil {
		return views.AdminOverviewData{}, err
	}
	dryRun, err := h.app.DryRun(ctx)
	if err != nil {
		return views.AdminOverviewData{}, err
	}
	d := views.AdminOverviewData{
		Version:       yotto.Version,
		Commit:        yotto.CommitHash,
		CommitTime:    yotto.CommitTime,
		ConfNS:        h.app.Conf.Namespace,
		SchemaVersion: schema,
		DryRun:        dryRun,
		Now:           now,
		System:        ov.System(ctx),
	}

	if d.Figures, err = ov.Figures(ctx, now); err != nil {
		return d, err
	}
	if d.Quota, err = h.app.APISync.QuotaToday(ctx); err != nil {
		return d, err
	}
	matrix, problems, err := ov.Health(ctx)
	if err != nil {
		return d, err
	}
	d.Matrix = matrix
	jobProblems, err := ov.JobProblems(ctx, now)
	if err != nil {
		return d, err
	}

	names, _, err := h.eventNames(ctx)
	if err != nil {
		return d, err
	}
	for _, p := range append(problems, jobProblems...) {
		row := views.ProblemRow{Problem: p}
		if p.PlaylistID != nil {
			row.Playlist = names.Playlists[string(*p.PlaylistID)]
		}
		d.Problems = append(d.Problems, row)
	}

	evs, err := h.app.DB.ListRecentEvents(ctx, views.RecentEventCount)
	if err != nil {
		return d, err
	}
	d.Recent = views.BuildEventRows(evs, names)
	return d, nil
}

func (h Handler) NotFound(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, g, errResp := pctx.Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if isAPIPath(g.Request.URL.Path) {
		return ginext.JSON(http.StatusNotFound, map[string]any{"errorcode": "ROUTE_NOT_FOUND", "method": g.Request.Method, "path": g.Request.URL.Path})
	}
	return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
}

// AdminPlaceholderPage renders a nav entry whose page arrives in a later milestone.
func (h Handler) AdminPlaceholderPage(it views.AdminNavItem) ginext.WHandlerFunc {
	return func(pctx ginext.PreContext) ginext.HTTPResponse {
		ctx, _, errResp := pctx.Start()
		if errResp != nil {
			return *errResp
		}
		defer ctx.Cancel()

		return views.Render(ctx, views.AdminPlaceholderPage(it))
	}
}
