package views

import (
	"context"

	"yotto"
	"yotto/api/reqctx"
	"yotto/models"
	"yotto/webassets"
)

func currentAccount(ctx context.Context) *models.Account {
	return reqctx.Account(ctx)
}

func csrfToken(ctx context.Context) string {
	return reqctx.CSRF(ctx)
}

func asset(name string) string {
	return webassets.URL(name)
}

func pageTitle(title string) string {
	if title == "" {
		return "yotto"
	}
	return title + " · yotto"
}

func shortCommit() string {
	return yotto.ShortCommit()
}
