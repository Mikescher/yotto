package middleware

import (
	"net/http"
	"net/url"

	"yotto/api/reqctx"
	"yotto/services/auth"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
)

// Session resolves the session cookie (if any) into the current account.
func (mw *Middleware) Session() gin.HandlerFunc {
	return func(g *gin.Context) {
		g.SetSameSite(http.SameSiteLaxMode)

		token, err := g.Cookie(auth.SessionCookieName)
		if err != nil || token == "" {
			g.Next()
			return
		}

		acc, err := mw.app.Auth.Resolve(g.Request.Context(), token)
		if err != nil {
			log.Error().Err(err).Msg("Failed to resolve session")
			g.Next()
			return
		}
		if acc != nil {
			reqctx.SetAccount(g, acc)
			reqctx.SetSessionToken(g, token)
		}

		g.Next()
	}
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
		if acc == nil {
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
