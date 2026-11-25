package handler

import (
	"net/http"

	"yotto"
	"yotto/views"

	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
)

func (h Handler) LibraryPage(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, _, errResp := pctx.Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	return views.Render(ctx, views.LibraryPage())
}

func (h Handler) AdminOverviewPage(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, _, errResp := pctx.Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	schema, err := h.app.DB.SchemaVersion(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	dryRun, err := h.app.DryRun(ctx)
	if err != nil {
		return ginext.Error(err)
	}

	return views.Render(ctx, views.AdminOverviewPage(views.AdminOverviewData{
		Version:       yotto.Version,
		Commit:        yotto.CommitHash,
		CommitTime:    yotto.CommitTime,
		Branch:        yotto.BranchName,
		ConfNS:        h.app.Conf.Namespace,
		SchemaVersion: schema,
		DryRun:        dryRun,
	}))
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
