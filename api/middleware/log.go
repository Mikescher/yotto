package middleware

import (
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

func (mw *Middleware) Log() gin.HandlerFunc {
	return func(g *gin.Context) {
		start := time.Now()
		g.Next()
		logRequest(g, start, g.Writer.Status(), g.Writer.Size())
	}
}

func logRequest(g *gin.Context, start time.Time, status int, size int) {
	path := g.Request.URL.Path
	if raw := g.Request.URL.RawQuery; raw != "" {
		path = path + "?" + raw
	}

	latency := time.Since(start)
	if latency > time.Minute {
		latency = latency.Truncate(time.Second)
	}

	var ev *zerolog.Event
	switch {
	case status >= 500:
		ev = log.Error() //nolint:zerologlint
	case g.Request.URL.Path == "/api/health":
		ev = log.Debug() //nolint:zerologlint
	default:
		ev = log.Info() //nolint:zerologlint
	}

	ev.
		Str("client_ip", g.ClientIP()).
		Str("method", g.Request.Method).
		Int("status_code", status).
		Int("body_size", size).
		Str("path", path).
		Str("latency", latency.String()).
		Msg("Served request")
}
