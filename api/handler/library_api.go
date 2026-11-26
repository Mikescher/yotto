package handler

import (
	"net/http"
	"strings"

	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
)

// PlaylistDescriptions maps video ID → start of the description (whitespace collapsed), for the detailed view.
func (h Handler) PlaylistDescriptions(pctx ginext.PreContext) ginext.HTTPResponse {
	var u idURI
	ctx, _, errResp := pctx.URI(&u).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	pls, err := h.visiblePlaylists(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	visible := false
	for _, p := range pls {
		visible = visible || (string(p.ID) == u.ID && p.HasLibrary())
	}
	if !visible {
		return ginext.JSON(http.StatusNotFound, map[string]any{"errorcode": "PLAYLIST_NOT_FOUND"})
	}

	rows, err := h.app.DB.ListDescriptionHeads(ctx, models.PlaylistID(u.ID))
	if err != nil {
		return ginext.Error(err)
	}
	res := make(map[models.VideoID]string, len(rows))
	for _, r := range rows {
		if s := strings.Join(strings.Fields(r.DescHead), " "); s != "" {
			res[r.ID] = s
		}
	}
	return ginext.JSON(http.StatusOK, res).WithHeader("Cache-Control", "no-store")
}
