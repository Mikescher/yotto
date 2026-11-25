package handler

import (
	"net/http"

	"yotto"

	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
)

func (h Handler) Health(pctx ginext.PreContext) ginext.HTTPResponse {
	type response struct {
		Status     string `json:"status"`
		DB         string `json:"db"`
		Version    string `json:"version"`
		Commit     string `json:"commit"`
		CommitTime string `json:"commitTime"`
		Branch     string `json:"branch"`
	}

	ctx, _, errResp := pctx.Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	status, dbStatus, code := "ok", "ok", http.StatusOK
	if err := h.app.DB.Ping(ctx); err != nil {
		status, dbStatus, code = "degraded", "error: "+err.Error(), http.StatusServiceUnavailable
	}

	return ginext.JSON(code, response{
		Status:     status,
		DB:         dbStatus,
		Version:    yotto.Version,
		Commit:     yotto.CommitHash,
		CommitTime: yotto.CommitTime,
		Branch:     yotto.BranchName,
	})
}
