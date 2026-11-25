package views

import (
	"context"
	"strings"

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

func versionLabel() string {
	if yotto.Version == "" {
		return "dev"
	}
	return yotto.Version
}

func commitTooltip() string {
	parts := []string{"yotto " + versionLabel()}
	if yotto.BranchName != "" {
		parts = append(parts, yotto.BranchName)
	}
	if yotto.CommitTime != "" {
		parts = append(parts, yotto.CommitTime)
	}
	return strings.Join(parts, " · ")
}

func roleLabel(a *models.Account) string {
	if a.IsAdmin() {
		return "Admin"
	}
	return "Zuschauer"
}
