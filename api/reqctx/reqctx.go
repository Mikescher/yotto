// Package reqctx stores per-request values as gin keys. ginext copies gin keys into the handler's
// AppContext, so the values are readable from any context.Context derived from it (e.g. in templ components).
package reqctx

import (
	"context"

	"yotto/models"

	"github.com/gin-gonic/gin"
)

type key int

const (
	keyAccount key = iota
	keyCSRF
	keySessionToken
)

func SetAccount(g *gin.Context, a *models.Account) { g.Set(keyAccount, a) }
func SetCSRF(g *gin.Context, token string)         { g.Set(keyCSRF, token) }
func SetSessionToken(g *gin.Context, token string) { g.Set(keySessionToken, token) }

func Account(ctx context.Context) *models.Account {
	if v, ok := value(ctx, keyAccount).(*models.Account); ok {
		return v
	}
	return nil
}

func CSRF(ctx context.Context) string {
	if v, ok := value(ctx, keyCSRF).(string); ok {
		return v
	}
	return ""
}

func SessionToken(ctx context.Context) string {
	if v, ok := value(ctx, keySessionToken).(string); ok {
		return v
	}
	return ""
}

// gin.Context.Value only resolves string keys from its key map, so read it directly.
func value(ctx context.Context, k key) any {
	if ctx == nil {
		return nil
	}
	if g, ok := ctx.(*gin.Context); ok {
		v, _ := g.Get(k)
		return v
	}
	return ctx.Value(k)
}
