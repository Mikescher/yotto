package middleware

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"

	"yotto/api/reqctx"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
)

const (
	CSRFCookieName = "yotto_csrf"
	CSRFHeaderName = "X-CSRF-Token"
	CSRFFormField  = "_csrf"

	csrfCookieMaxAge = 400 * 24 * 60 * 60 // seconds; browsers cap cookie lifetime at 400 days
)

// CSRF implements the double-submit pattern: an HttpOnly random cookie whose value every mutating request
// must repeat in the X-CSRF-Token header or the _csrf form field. Pages expose the token via reqctx.CSRF.
// Cross-site requests are rejected as well.
func (mw *Middleware) CSRF() gin.HandlerFunc {
	return func(g *gin.Context) {
		token := mw.ensureCSRFToken(g)

		switch g.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			g.Next()
			return
		}

		if crossSite(g) {
			rejectCSRF(g, "cross-origin request")
			return
		}

		sent := g.GetHeader(CSRFHeaderName)
		if sent == "" {
			sent = g.PostForm(CSRFFormField)
		}
		if sent == "" || subtle.ConstantTimeCompare([]byte(sent), []byte(token)) != 1 {
			rejectCSRF(g, "missing or invalid csrf token")
			return
		}

		g.Next()
	}
}

func (mw *Middleware) ensureCSRFToken(g *gin.Context) string {
	token, err := g.Cookie(CSRFCookieName)
	if err != nil || len(token) < 32 {
		token = newCSRFToken()
		http.SetCookie(g.Writer, &http.Cookie{
			Name:     CSRFCookieName,
			Value:    token,
			Path:     "/",
			MaxAge:   csrfCookieMaxAge,
			Secure:   mw.app.Conf.CookieSecure,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
		})
	}
	reqctx.SetCSRF(g, token)
	return token
}

// crossSite prefers Sec-Fetch-Site, which the browser derives from the page origin and is therefore independent
// of the Host header a reverse proxy forwards. Origin vs. Host is only the fallback for browsers without it.
func crossSite(g *gin.Context) bool {
	switch g.GetHeader("Sec-Fetch-Site") {
	case "same-origin", "none":
		return false
	case "":
	default:
		return true
	}

	origin := g.GetHeader("Origin")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return true
	}
	host := g.Request.Host
	if fwd := g.GetHeader("X-Forwarded-Host"); fwd != "" {
		host, _, _ = strings.Cut(fwd, ",")
		host = strings.TrimSpace(host)
	}
	return u.Host != host
}

func rejectCSRF(g *gin.Context, reason string) {
	log.Warn().Str("path", g.Request.URL.Path).Str("ip", g.ClientIP()).Str("reason", reason).Msg("CSRF check failed")
	if isAPIRequest(g) {
		g.AbortWithStatusJSON(http.StatusForbidden, gin.H{"errorcode": "CSRF_TOKEN_INVALID", "message": reason})
		return
	}
	g.Data(http.StatusForbidden, "text/plain; charset=utf-8", []byte("403 - "+reason+", please reload the page and try again"))
	g.Abort()
}

func newCSRFToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
