package middleware

import (
	"strings"

	"yotto/application"

	"github.com/gin-gonic/gin"
)

type Middleware struct {
	app *application.Application
}

func New(app *application.Application) *Middleware {
	return &Middleware{app: app}
}

func isAPIRequest(g *gin.Context) bool {
	return g.Request.URL.Path == "/api" || strings.HasPrefix(g.Request.URL.Path, "/api/")
}
