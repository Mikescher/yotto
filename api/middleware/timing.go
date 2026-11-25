package middleware

import (
	"context"

	"yotto/db"

	"github.com/gin-gonic/gin"
)

// Timing attaches a request timing; the sq listener adds DB time, views.Render reads it for the footer.
// It is stored as gin key (copied into handler contexts by ginext) and in the request context
// (gin.Context.Value only resolves non-string keys through the request context).
func (mw *Middleware) Timing() gin.HandlerFunc {
	return func(g *gin.Context) {
		attachTiming(g)
		g.Next()
	}
}

func attachTiming(g *gin.Context) *db.RequestTiming {
	t := db.NewRequestTiming()
	g.Set(db.TimingKey, t)
	g.Request = g.Request.WithContext(context.WithValue(g.Request.Context(), db.TimingKey, t))
	return t
}
