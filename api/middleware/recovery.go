package middleware

import (
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"

	"yotto"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"github.com/gin-gonic/gin"
)

// Recovery catches panics in middlewares; panics inside ginext handlers are already turned into error responses by ginext.
func (mw *Middleware) Recovery() gin.HandlerFunc {
	return func(g *gin.Context) {
		defer func() {
			if rec := recover(); rec != nil {
				if err, ok := rec.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					panic(rec)
				}
				exerr.New(yotto.ErrPanic, "panic in middleware").
					Str("panic", fmt.Sprintf("%v", rec)).
					Str("trace", string(debug.Stack())).
					Str("path", g.Request.URL.Path).
					Print()
				if !g.Writer.Written() {
					g.AbortWithStatus(http.StatusInternalServerError)
				} else {
					g.Abort()
				}
			}
		}()
		g.Next()
	}
}
