package handler

import (
	"context"
	"net/http"
	"time"

	"yotto"
	"yotto/api/reqctx"
	"yotto/models"
	"yotto/services/auth"
	"yotto/views"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
	"github.com/gin-gonic/gin"
)

var accessFlash = map[string]string{
	"created":   "Zugang angelegt.",
	"saved":     "Gespeichert.",
	"ended":     "Gespeichert. Andere Geräte dieses Zugangs wurden abgemeldet.",
	"unchanged": "Keine Änderungen.",
	"deleted":   "Zugang gelöscht.",
	"password":  "Neues Passwort erzeugt. Andere Geräte dieses Zugangs wurden abgemeldet.",
	"anon":      "Bibliothek ohne Login gespeichert.",
}

type accountURI struct {
	ID models.AccountID `uri:"id" binding:"required"`
}

func accessURL(id models.AccountID, msg string) string {
	u := "/admin/access"
	if id != "" {
		u += "/" + string(id)
	}
	if msg != "" {
		u += "?msg=" + msg
	}
	if id != "" {
		u += "#detail"
	} else if msg == "anon" {
		u += "#anonymous"
	}
	return u
}

func (h Handler) renderAccess(ctx context.Context, sel *views.AccountForm, anon *views.AnonymousForm, msg string) ginext.HTTPResponse {
	accs, err := h.app.DB.ListAccounts(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	scopes, err := h.app.DB.ListAllAccountPlaylists(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	pls, err := h.app.DB.ListPlaylists(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	names := make(map[models.PlaylistID]string, len(pls))
	for _, p := range pls {
		names[p.ID] = p.FullName()
	}
	me := reqctx.Account(ctx)

	d := views.AdminAccessData{Selected: sel, Playlists: pls, Flash: accessFlash[msg]}
	for _, a := range accs {
		row := views.AccessRow{Account: a, Selected: sel != nil && sel.ID == a.ID, Self: me != nil && me.ID == a.ID}
		for _, p := range scopes[a.ID] {
			row.PlaylistNames = append(row.PlaylistNames, names[p])
		}
		d.Rows = append(d.Rows, row)
	}
	if anon != nil {
		d.Anonymous = *anon
	} else {
		cfg, err := h.app.Auth.AnonymousConfig(ctx)
		if err != nil {
			return ginext.Error(err)
		}
		d.Anonymous = views.AnonymousForm{Enabled: cfg.Enabled, AllPlaylists: cfg.AllPlaylists, Playlists: idSet(cfg.Playlists)}
	}
	return views.Render(ctx, views.AdminAccessPage(d))
}

func idSet(ids []models.PlaylistID) map[models.PlaylistID]bool {
	m := make(map[models.PlaylistID]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

func (h Handler) accountForm(ctx context.Context, a models.Account) (*views.AccountForm, error) {
	pls, err := h.app.DB.GetAccountPlaylists(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	n, err := h.app.DB.CountSessionsOfAccount(ctx, a.ID, time.Now())
	if err != nil {
		return nil, err
	}
	me := reqctx.Account(ctx)
	return &views.AccountForm{
		ID: a.ID, Name: a.Name, Password: a.Password, Role: a.Role, AllPlaylists: a.AllPlaylists || a.IsAdmin(),
		Playlists: idSet(pls), CreatedAt: &a.CreatedAt, LastLoginAt: a.LastLoginAt, Sessions: n, Self: me != nil && me.ID == a.ID,
	}, nil
}

// accountInput reads the posted form; "scope" = all|some, one "playlist" value per checked playlist.
func accountInput(g *gin.Context) auth.AccountInput {
	return auth.AccountInput{
		Name:         g.PostForm("name"),
		Password:     g.PostForm("password"),
		Role:         models.AccountRole(g.PostForm("role")),
		AllPlaylists: g.PostForm("scope") != "some",
		Playlists:    playlistIDs(g.PostFormArray("playlist")),
	}
}

func playlistIDs(raw []string) []models.PlaylistID {
	res := make([]models.PlaylistID, 0, len(raw))
	for _, r := range raw {
		res = append(res, models.PlaylistID(r))
	}
	return res
}

func failedAccountForm(id models.AccountID, in auth.AccountInput, err error) *views.AccountForm {
	return &views.AccountForm{ID: id, Name: in.Name, Password: in.Password, Role: in.Role, AllPlaylists: in.AllPlaylists,
		Playlists: idSet(in.Playlists), Error: exerr.FromError(err).Message}
}

func (h Handler) AdminAccessPage(pctx ginext.PreContext) ginext.HTTPResponse {
	var q flashQuery
	ctx, _, errResp := pctx.Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()
	return h.renderAccess(ctx, nil, nil, q.Msg)
}

func (h Handler) AdminAccountNewPage(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, _, errResp := pctx.Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	pw, err := h.app.Auth.GeneratePassword(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	return h.renderAccess(ctx, &views.AccountForm{Password: pw, Role: models.AccountRoleViewer, AllPlaylists: false, Playlists: map[models.PlaylistID]bool{}}, nil, "")
}

func (h Handler) AdminAccountPage(pctx ginext.PreContext) ginext.HTTPResponse {
	var u accountURI
	var q flashQuery
	ctx, _, errResp := pctx.URI(&u).Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	a, err := h.app.DB.GetAccount(ctx, u.ID)
	if err != nil {
		return ginext.Error(err)
	}
	if a == nil {
		return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
	}
	f, err := h.accountForm(ctx, *a)
	if err != nil {
		return ginext.Error(err)
	}
	return h.renderAccess(ctx, f, nil, q.Msg)
}

func (h Handler) AdminAccountCreate(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, g, errResp := pctx.Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	in := accountInput(g)
	acc, err := h.app.Auth.CreateAccount(ctx, in, actorID(ctx))
	if err != nil {
		if exerr.IsType(err, yotto.ErrValidation) {
			return h.renderAccess(ctx, failedAccountForm("", in, err), nil, "")
		}
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, accessURL(acc.ID, "created"))
}

func (h Handler) AdminAccountUpdate(pctx ginext.PreContext) ginext.HTTPResponse {
	var u accountURI
	ctx, g, errResp := pctx.URI(&u).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	in := accountInput(g)
	res, err := h.app.Auth.UpdateAccount(ctx, u.ID, in, actorID(ctx), h.ownToken(ctx, u.ID))
	if err != nil {
		switch {
		case exerr.IsType(err, yotto.ErrValidation):
			f := failedAccountForm(u.ID, in, err)
			if cur, gerr := h.app.DB.GetAccount(ctx, u.ID); gerr == nil && cur != nil {
				f.CreatedAt, f.LastLoginAt = &cur.CreatedAt, cur.LastLoginAt
				f.Self = actorID(ctx) != nil && *actorID(ctx) == u.ID
			}
			return h.renderAccess(ctx, f, nil, "")
		case exerr.IsType(err, yotto.ErrEntityNotFound):
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	msg := "saved"
	switch {
	case !res.Changed:
		msg = "unchanged"
	case res.SessionsEnded > 0:
		msg = "ended"
	}
	return ginext.Redirect(http.StatusSeeOther, accessURL(u.ID, msg))
}

// ownToken is the session to keep when admins change their own account.
func (h Handler) ownToken(ctx context.Context, id models.AccountID) string {
	if me := reqctx.Account(ctx); me != nil && me.ID == id {
		return reqctx.SessionToken(ctx)
	}
	return ""
}

func (h Handler) AdminAccountPassword(pctx ginext.PreContext) ginext.HTTPResponse {
	var u accountURI
	ctx, _, errResp := pctx.URI(&u).IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if _, err := h.app.Auth.RegeneratePassword(ctx, u.ID, actorID(ctx), h.ownToken(ctx, u.ID)); err != nil {
		if exerr.IsType(err, yotto.ErrEntityNotFound) {
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, accessURL(u.ID, "password"))
}

func (h Handler) AdminAccountDelete(pctx ginext.PreContext) ginext.HTTPResponse {
	var u accountURI
	ctx, _, errResp := pctx.URI(&u).IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if err := h.app.Auth.DeleteAccount(ctx, u.ID, actorID(ctx)); err != nil {
		switch {
		case exerr.IsType(err, yotto.ErrValidation):
			a, gerr := h.app.DB.GetAccount(ctx, u.ID)
			if gerr != nil || a == nil {
				return ginext.Error(err)
			}
			f, ferr := h.accountForm(ctx, *a)
			if ferr != nil {
				return ginext.Error(ferr)
			}
			f.Error = exerr.FromError(err).Message
			return h.renderAccess(ctx, f, nil, "")
		case exerr.IsType(err, yotto.ErrEntityNotFound):
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, accessURL("", "deleted"))
}

func (h Handler) AdminAccessAnonymous(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, g, errResp := pctx.Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	cfg := auth.AnonymousConfig{
		Enabled:      g.PostForm("enabled") != "",
		AllPlaylists: g.PostForm("scope") != "some",
		Playlists:    playlistIDs(g.PostFormArray("playlist")),
	}
	if _, err := h.app.Auth.SetAnonymous(ctx, cfg, actorID(ctx)); err != nil {
		if exerr.IsType(err, yotto.ErrValidation) {
			return h.renderAccess(ctx, nil, &views.AnonymousForm{Enabled: cfg.Enabled, AllPlaylists: cfg.AllPlaylists,
				Playlists: idSet(cfg.Playlists), Error: exerr.FromError(err).Message}, "")
		}
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, accessURL("", "anon"))
}
