package application

import (
	"context"

	"yotto/services/overview"
	"yotto/services/ytdlp"
)

func toolFunc(fn func(ctx context.Context) ytdlp.ToolInfo) func(ctx context.Context) overview.ToolVersion {
	return func(ctx context.Context) overview.ToolVersion {
		v := fn(ctx)
		return overview.ToolVersion{Version: v.Version, Error: v.Error}
	}
}

// ytdlpProblems reports a missing yt-dlp or deno and an expiring cookie file, once any download module is on.
func (a *Application) ytdlpProblems(ctx context.Context) ([]overview.Problem, error) {
	mods, err := a.DB.ListPlaylistDownloads(ctx)
	if err != nil {
		return nil, err
	}
	used := false
	for _, m := range mods {
		used = used || m.Enabled
	}
	st, err := a.Ytdlp.Status(ctx)
	if err != nil {
		return nil, err
	}
	var res []overview.Problem
	add := func(state overview.CellState, title string, detail string) {
		res = append(res, overview.Problem{State: state, Kind: "yt-dlp", Title: title, Detail: detail, Href: "/admin/ytdlp"})
	}
	if !st.Installed && !st.Updating {
		detail := "Der Update-Job installiert es."
		if st.State.Error != "" {
			detail = st.State.Error
		}
		add(overview.CellBad, "yt-dlp ist nicht installiert", detail)
	}
	if used && st.Deno.Error != "" {
		add(overview.CellWarn, "deno nicht gefunden", "yt-dlp braucht eine JavaScript-Runtime für YouTube.")
	}
	if c := a.Ytdlp.Cookies(); c != nil {
		switch c.State {
		case ytdlp.CookiesExpired:
			add(overview.CellBad, "Cookies abgelaufen", "Neue cookies.txt hochladen; YouTube verlangt sonst eine Anmeldung.")
		case ytdlp.CookiesExpiring:
			add(overview.CellWarn, "Cookies laufen bald ab", "Anmelde-Cookies gültig bis "+c.Info.ExpiresAt.Format("02.01.2006"))
		case ytdlp.CookiesNoLogin:
			add(overview.CellWarn, "Cookies ohne YouTube-Anmeldung", "Die Cookie-Datei enthält keine Anmelde-Cookies mit Ablaufdatum.")
		}
	}
	return res, nil
}
