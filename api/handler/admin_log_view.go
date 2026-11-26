package handler

import (
	"context"
	"net/http"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/views"

	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
)

func (h Handler) AdminLogPage(pctx ginext.PreContext) ginext.HTTPResponse {
	type query struct {
		Type     string `form:"type"`
		Playlist string `form:"playlist"`
		Range    string `form:"range"`
		Page     int    `form:"page"`
		Fragment string `form:"fragment"`
	}
	var q query
	ctx, _, errResp := pctx.Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	f := views.LogFilter{Type: q.Type, Playlist: q.Playlist, Range: q.Range, Page: max(q.Page, 1)}
	if !views.ValidLogRange(f.Range) {
		f.Range = views.DefaultLogRange
	}
	if f.Type != "" && !models.EventType(f.Type).Valid() {
		f.Type = ""
	}

	ef := db.EventFilter{PlaylistID: f.Playlist, Since: f.Since(time.Now())}
	if f.Type != "" {
		ef.Types = []models.EventType{models.EventType(f.Type)}
	}
	total, err := h.app.DB.CountEvents(ctx, ef)
	if err != nil {
		return ginext.Error(err)
	}
	pages := int((total + views.LogPageSize - 1) / views.LogPageSize)
	if f.Page > max(pages, 1) {
		f.Page = max(pages, 1)
	}
	evs, err := h.app.DB.ListEvents(ctx, ef, views.LogPageSize, (f.Page-1)*views.LogPageSize)
	if err != nil {
		return ginext.Error(err)
	}
	names, pls, err := h.eventNames(ctx)
	if err != nil {
		return ginext.Error(err)
	}

	d := views.AdminLogData{Filter: f, Rows: views.BuildEventRows(evs, names), Total: total, Pages: pages}
	if q.Fragment == "list" {
		return views.Render(ctx, views.LogList(d))
	}
	for _, t := range models.EventTypeValues() {
		d.Types = append(d.Types, views.Option{Value: string(t), Label: t.Description()})
	}
	for _, p := range pls {
		d.Playlists = append(d.Playlists, views.Option{Value: string(p.ID), Label: p.FullName()})
	}
	return views.RenderStatus(ctx, http.StatusOK, views.AdminLogPage(d))
}

// eventNames loads what event rows need to show names instead of IDs.
func (h Handler) eventNames(ctx context.Context) (views.EventNames, []models.Playlist, error) {
	pls, err := h.app.DB.ListPlaylists(ctx)
	if err != nil {
		return views.EventNames{}, nil, err
	}
	accs, err := h.app.DB.AccountNames(ctx)
	if err != nil {
		return views.EventNames{}, nil, err
	}
	n := views.EventNames{Playlists: make(map[string]string, len(pls)), Accounts: accs}
	for _, p := range pls {
		n.Playlists[string(p.ID)] = p.FullName()
	}
	return n, pls, nil
}
