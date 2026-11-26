package handler

import (
	"net/http"
	"strings"

	"yotto"
	"yotto/api/reqctx"
	"yotto/services/auth"
	"yotto/views"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
)

func (h Handler) LoginPage(pctx ginext.PreContext) ginext.HTTPResponse {
	type query struct {
		Next string `form:"next"`
	}

	var q query
	ctx, _, errResp := pctx.Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if acc := reqctx.Account(ctx); acc != nil && !acc.IsAnonymous() {
		return ginext.Redirect(http.StatusSeeOther, safeNext(q.Next))
	}

	return views.Render(ctx, views.LoginPage("", q.Next))
}

func (h Handler) LoginSubmit(pctx ginext.PreContext) ginext.HTTPResponse {
	type form struct {
		Password string `form:"password"`
		Next     string `form:"next"`
	}

	var f form
	ctx, g, errResp := pctx.Form(&f).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	token, _, err := h.app.Auth.Login(ctx, f.Password, g.Request.UserAgent(), g.ClientIP())
	if err != nil {
		switch {
		case exerr.IsType(err, yotto.ErrRateLimited):
			return views.RenderStatus(ctx, http.StatusTooManyRequests, views.LoginPage("Zu viele Fehlversuche, bitte später erneut versuchen.", f.Next))
		case exerr.IsType(err, yotto.ErrWrongPassword):
			return views.RenderStatus(ctx, http.StatusUnauthorized, views.LoginPage("Falsches Passwort.", f.Next))
		default:
			return ginext.Error(err)
		}
	}

	return ginext.Redirect(http.StatusSeeOther, safeNext(f.Next)).
		WithCookie(auth.SessionCookieName, token, int(auth.SessionLifetime.Seconds()), "/", "", h.app.Conf.CookieSecure, true)
}

func (h Handler) Logout(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, _, errResp := pctx.IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if err := h.app.Auth.Logout(ctx, reqctx.SessionToken(ctx)); err != nil {
		return ginext.Error(err)
	}

	return ginext.Redirect(http.StatusSeeOther, "/login").
		WithCookie(auth.SessionCookieName, "", -1, "/", "", h.app.Conf.CookieSecure, true)
}

// safeNext only allows local absolute paths as redirect target. Browsers drop tabs and newlines from URLs and
// read a backslash as "/", so either could turn the target into a protocol-relative URL ("//evil.example").
func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") {
		return "/"
	}
	for _, c := range next {
		if c < 0x20 || c == 0x7f || c == '\\' {
			return "/"
		}
	}
	return next
}
