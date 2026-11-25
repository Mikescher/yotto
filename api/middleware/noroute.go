package middleware

import (
	"yotto/db"

	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
	"github.com/gin-gonic/gin"
)

// ginext runs the NoRoute handler without any route middleware. These engine listeners give it what the
// layout needs (timing, session, csrf token) and the request log line. FullPath is empty only when no route matched.

func (mw *Middleware) BeforeNoRoute(g *gin.Context) {
	if g.FullPath() != "" {
		return
	}
	attachTiming(g)
	mw.resolveSession(g)
	mw.ensureCSRFToken(g)
}

func (mw *Middleware) AfterNoRoute(g *gin.Context, resp ginext.HTTPResponse) {
	if g.FullPath() != "" {
		return
	}
	v, _ := g.Get(db.TimingKey)
	t, ok := v.(*db.RequestTiming)
	if !ok {
		return
	}
	status := 0
	if ir, ok := resp.(ginext.InspectableHTTPResponse); ok {
		status = ir.Statuscode()
	}
	logRequest(g, t.Start, status, -1)
}
