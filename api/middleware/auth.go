package middleware

import (
	"net/http"
	"net/url"

	"yotto/api/reqctx"
	"yotto/services/auth"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
)

// Session resolves the session cookie (if any) into the current account; without a valid session the request
// runs as the anonymous viewer while "Bibliothek ohne Login" is on.
func (mw *Middleware) Session() gin.HandlerFunc {
	return func(g *gin.Context) {
		if !mw.resolveSession(g) {
			mw.resolveAnonymous(g)
		}
		g.Next()
	}
}

func (mw *Middleware) resolveAnonymous(g *gin.Context) {
	acc, err := mw.app.Auth.Anonymous(g.Request.Context())
	if err != nil {
		log.Error().Err(err).Msg("Failed to resolve anonymous access")
		return
	}
	if acc != nil {
		reqctx.SetAccount(g, acc)
	}
}

func (mw *Middleware) resolveSession(g *gin.Context) bool {
	g.SetSameSite(http.SameSiteLaxMode)

	token, err := g.Cookie(auth.SessionCookieName)
	if err != nil || token == "" {
		return false
	}

	acc, refreshed, err := mw.app.Auth.Resolve(g.Request.Context(), token)
	if err != nil {
		log.Error().Err(err).Msg("Failed to resolve session")
		return false
	}
	if acc == nil {
		return false
	}

	reqctx.SetAccount(g, acc)
	reqctx.SetSessionToken(g, token)
	if acc.IsAdmin() {
		sum := mw.app.Jobs.Summary()
		reqctx.SetJobCounts(g, reqctx.JobCounts{Running: sum.Running, Queued: sum.Queued})
	}

	// the cookie's Max-Age has to slide together with the session's expires_at
	if refreshed {
		http.SetCookie(g.Writer, &http.Cookie{
			Name:     auth.SessionCookieName,
			Value:    token,
			Path:     "/",
			MaxAge:   int(auth.SessionLifetime.Seconds()),
			Secure:   mw.app.Conf.CookieSecure,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
		})
	}
	return true
}

func (mw *Middleware) RequireLogin() gin.HandlerFunc {
	return func(g *gin.Context) {
		if reqctx.Account(g) == nil {
			denyUnauthenticated(g)
			return
		}
		g.Next()
	}
}

func (mw *Middleware) RequireAdmin() gin.HandlerFunc {
	return func(g *gin.Context) {
		acc := reqctx.Account(g)
		if acc == nil || acc.IsAnonymous() {
			denyUnauthenticated(g)
			return
		}
		if !acc.IsAdmin() {
			if isAPIRequest(g) {
				g.AbortWithStatusJSON(http.StatusForbidden, gin.H{"errorcode": "FORBIDDEN", "message": "admin role required"})
			} else {
				g.Data(http.StatusForbidden, "text/plain; charset=utf-8", []byte("403 - admin role required"))
				g.Abort()
			}
			return
		}
		g.Next()
	}
}

func denyUnauthenticated(g *gin.Context) {
	if isAPIRequest(g) {
		g.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"errorcode": "UNAUTHORIZED", "message": "login required"})
		return
	}
	target := "/login"
	if g.Request.Method == http.MethodGet && g.Request.URL.RequestURI() != "/" {
		target += "?next=" + url.QueryEscape(g.Request.URL.RequestURI())
	}
	g.Redirect(http.StatusSeeOther, target)
	g.Abort()
}

// MediaAuth lets a request through with a session or with a valid media URL signature (see auth.MediaSigner).
// A signature acts as the account it was issued for, so permission checks stay the same.
func (mw *Middleware) MediaAuth() gin.HandlerFunc {
	return func(g *gin.Context) {
		cur := reqctx.Account(g)
		if cur != nil && !cur.IsAnonymous() {
			g.Next()
			return
		}
		q := g.Request.URL.Query()
		if !auth.HasSignature(q) && cur != nil {
			g.Next()
			return
		}
		if !auth.HasSignature(q) {
			g.Data(http.StatusUnauthorized, "text/plain; charset=utf-8", []byte("401 - login or signed URL required"))
			g.Abort()
			return
		}
		acc, err := mw.app.Auth.LoadAccount(g.Request.Context(), auth.SignedAccount(q))
		if err != nil {
			log.Error().Err(err).Msg("Failed to load account of media signature")
			g.Data(http.StatusInternalServerError, "text/plain; charset=utf-8", []byte("500 - internal error"))
			g.Abort()
			return
		}
		if acc == nil {
			g.Data(http.StatusForbidden, "text/plain; charset=utf-8", []byte("403 - invalid or expired link"))
			g.Abort()
			return
		}
		if err := mw.app.MediaURLs.Verify(g.Request.URL.Path, q, *acc); err != nil {
			log.Debug().Err(err).Str("path", g.Request.URL.Path).Msg("Rejected media signature")
			g.Data(http.StatusForbidden, "text/plain; charset=utf-8", []byte("403 - invalid or expired link"))
			g.Abort()
			return
		}
		reqctx.SetAccount(g, acc)
		g.Next()
	}
}
