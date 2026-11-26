package handler

import (
	"context"
	"io"
	"net/http"
	"time"

	"yotto"
	"yotto/models"
	"yotto/services/jobs"
	"yotto/services/ytdlp"
	"yotto/views"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
)

var ytdlpFlash = map[string]string{
	"saved":          "Gespeichert.",
	"unchanged":      "Keine Änderungen.",
	"update":         "Update gestartet; der Fortschritt steht unter Jobs.",
	"preset-created": "Preset angelegt.",
	"preset-deleted": "Preset gelöscht.",
	"cookies":        "Cookie-Datei gespeichert.",
	"cookies-del":    "Cookie-Datei gelöscht.",
}

type presetURI struct {
	ID models.PresetID `uri:"id" binding:"required"`
}

type presetFormData struct {
	Name        string `form:"name"`
	Args        string `form:"args"`
	Description string `form:"description"`
}

type ytdlpSettingsFormData struct {
	GlobalArgs       string `form:"global_args"`
	RateLimit        string `form:"rate_limit"`
	SleepRequests    string `form:"sleep_requests"`
	SleepInterval    string `form:"sleep_interval"`
	MaxSleepInterval string `form:"max_sleep_interval"`
	Proxy            string `form:"proxy"`
	ProxyClear       bool   `form:"proxy_clear"`
}

func ytdlpURL(msg string, anchor string) string {
	u := "/admin/ytdlp"
	if msg != "" {
		u += "?msg=" + msg
	}
	if anchor != "" {
		u += "#" + anchor
	}
	return u
}

// renderYtdlp builds the page; settings (if non-nil) override the stored global options after a failed save.
func (h Handler) renderYtdlp(ctx context.Context, status int, sel *views.PresetForm, settings *views.YtdlpSettingsForm, msg string, errAt string, errText string) ginext.HTTPResponse {
	st, err := h.app.Ytdlp.Status(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	presets, err := h.app.Ytdlp.Presets(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	d := views.AdminYtdlpData{Status: st, Presets: presets, Selected: sel, Flash: ytdlpFlash[msg], ErrorAt: errAt, Error: errText,
		Cookies: h.app.Ytdlp.Cookies(), Now: time.Now()}
	stored, err := h.app.Ytdlp.Settings(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	if settings != nil {
		d.Settings = *settings
	} else {
		d.Settings = views.YtdlpSettingsForm{GlobalArgs: stored.GlobalArgs, RateLimit: stored.RateLimit, SleepRequests: stored.SleepRequests,
			SleepInterval: stored.SleepInterval, MaxSleepInterval: stored.MaxSleepInterval}
	}
	d.Settings.ProxySet = stored.Proxy != ""
	if sel != nil && !sel.IsNew() {
		for _, p := range presets {
			if p.ID == sel.ID {
				sel.Usages = p.Usages
			}
		}
	}

	var example *ytdlp.PresetRow
	for i, p := range presets {
		if example == nil || (sel != nil && p.ID == sel.ID) {
			example = &presets[i]
		}
	}
	if example != nil {
		args, err := ytdlp.BuildArgs(ytdlp.BuildInput{
			PresetArgs: example.Args, Settings: stored, CookiesFile: h.app.Ytdlp.CookiesFile(),
			ArchiveFile: "<job>/archive.txt", OutputDir: "<job>", OutputTemplate: "%(upload_date)s - %(title)s.%(ext)s", PlaylistID: "<playlist>",
		})
		if err == nil {
			d.Example, d.ExampleName = "yt-dlp "+ytdlp.QuoteArgs(ytdlp.Redact(args)), example.Name
		}
	}
	return views.RenderStatus(ctx, status, views.AdminYtdlpPage(d))
}

func (h Handler) AdminYtdlpPage(pctx ginext.PreContext) ginext.HTTPResponse {
	var q flashQuery
	ctx, _, errResp := pctx.Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()
	return h.renderYtdlp(ctx, http.StatusOK, nil, nil, q.Msg, "", "")
}

func (h Handler) AdminYtdlpUpdate(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, _, errResp := pctx.IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()
	if _, err := h.app.Ytdlp.EnqueueUpdate(ctx, false, jobs.Options{AccountID: actorID(ctx)}); err != nil {
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, ytdlpURL("update", "install"))
}

func (h Handler) AdminYtdlpSettings(pctx ginext.PreContext) ginext.HTTPResponse {
	var f ytdlpSettingsFormData
	ctx, _, errResp := pctx.Form(&f).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()
	changed, err := h.app.Ytdlp.SaveSettings(ctx, ytdlp.SettingsInput{
		GlobalArgs: f.GlobalArgs, RateLimit: f.RateLimit, SleepRequests: f.SleepRequests, SleepInterval: f.SleepInterval,
		MaxSleepInterval: f.MaxSleepInterval, Proxy: f.Proxy, ProxyClear: f.ProxyClear,
	}, actorID(ctx))
	if err != nil {
		if exerr.IsType(err, yotto.ErrValidation) {
			in := &views.YtdlpSettingsForm{GlobalArgs: f.GlobalArgs, RateLimit: f.RateLimit, SleepRequests: f.SleepRequests,
				SleepInterval: f.SleepInterval, MaxSleepInterval: f.MaxSleepInterval}
			return h.renderYtdlp(ctx, http.StatusOK, nil, in, "", "settings", exerr.FromError(err).Message)
		}
		return ginext.Error(err)
	}
	if len(changed) == 0 {
		return ginext.Redirect(http.StatusSeeOther, ytdlpURL("unchanged", "settings"))
	}
	return ginext.Redirect(http.StatusSeeOther, ytdlpURL("saved", "settings"))
}

func (h Handler) AdminYtdlpCookiesUpload(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, g, errResp := pctx.IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()
	fh, err := g.FormFile("cookies")
	if err != nil {
		return h.renderYtdlp(ctx, http.StatusOK, nil, nil, "", "cookies", "Keine Datei ausgewählt.")
	}
	file, err := fh.Open()
	if err != nil {
		return ginext.Error(exerr.Wrap(err, "failed to open upload").WithType(yotto.ErrValidation).Build())
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, 4<<20))
	if err != nil {
		return ginext.Error(exerr.Wrap(err, "failed to read upload").WithType(yotto.ErrValidation).Build())
	}
	if _, err := h.app.Ytdlp.SaveCookies(ctx, data, actorID(ctx)); err != nil {
		if exerr.IsType(err, yotto.ErrValidation) {
			return h.renderYtdlp(ctx, http.StatusOK, nil, nil, "", "cookies", exerr.FromError(err).Message)
		}
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, ytdlpURL("cookies", "cookies"))
}

func (h Handler) AdminYtdlpCookiesDelete(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, _, errResp := pctx.IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()
	if err := h.app.Ytdlp.DeleteCookies(ctx, actorID(ctx)); err != nil {
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, ytdlpURL("cookies-del", "cookies"))
}

func (h Handler) AdminPresetNewPage(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, _, errResp := pctx.Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()
	return h.renderYtdlp(ctx, http.StatusOK, &views.PresetForm{}, nil, "", "", "")
}

func (h Handler) AdminPresetPage(pctx ginext.PreContext) ginext.HTTPResponse {
	var u presetURI
	var q flashQuery
	ctx, _, errResp := pctx.URI(&u).Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()
	p, err := h.app.DB.GetPreset(ctx, u.ID)
	if err != nil {
		return ginext.Error(err)
	}
	if p == nil {
		return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
	}
	return h.renderYtdlp(ctx, http.StatusOK, &views.PresetForm{ID: p.ID, Name: p.Name, Args: p.Args, Description: p.Description}, nil, q.Msg, "", "")
}

func (h Handler) AdminPresetCreate(pctx ginext.PreContext) ginext.HTTPResponse {
	var f presetFormData
	ctx, _, errResp := pctx.Form(&f).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()
	p, err := h.app.Ytdlp.CreatePreset(ctx, ytdlp.PresetInput{Name: f.Name, Args: f.Args, Description: f.Description}, actorID(ctx))
	if err != nil {
		if exerr.IsType(err, yotto.ErrValidation) {
			form := &views.PresetForm{Name: f.Name, Args: f.Args, Description: f.Description, Error: exerr.FromError(err).Message}
			return h.renderYtdlp(ctx, http.StatusOK, form, nil, "", "", "")
		}
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, "/admin/ytdlp/presets/"+string(p.ID)+"?msg=preset-created#preset")
}

func (h Handler) AdminPresetUpdate(pctx ginext.PreContext) ginext.HTTPResponse {
	var u presetURI
	var f presetFormData
	ctx, _, errResp := pctx.URI(&u).Form(&f).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()
	changed, err := h.app.Ytdlp.UpdatePreset(ctx, u.ID, ytdlp.PresetInput{Name: f.Name, Args: f.Args, Description: f.Description}, actorID(ctx))
	if err != nil {
		switch {
		case exerr.IsType(err, yotto.ErrValidation):
			form := &views.PresetForm{ID: u.ID, Name: f.Name, Args: f.Args, Description: f.Description, Error: exerr.FromError(err).Message}
			return h.renderYtdlp(ctx, http.StatusOK, form, nil, "", "", "")
		case exerr.IsType(err, yotto.ErrEntityNotFound):
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	msg := "saved"
	if !changed {
		msg = "unchanged"
	}
	return ginext.Redirect(http.StatusSeeOther, "/admin/ytdlp/presets/"+string(u.ID)+"?msg="+msg+"#preset")
}

func (h Handler) AdminPresetDelete(pctx ginext.PreContext) ginext.HTTPResponse {
	var u presetURI
	ctx, _, errResp := pctx.URI(&u).IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()
	if err := h.app.Ytdlp.DeletePreset(ctx, u.ID, actorID(ctx)); err != nil {
		switch {
		case exerr.IsType(err, yotto.ErrValidation):
			p, _ := h.app.DB.GetPreset(ctx, u.ID)
			form := &views.PresetForm{ID: u.ID, Error: exerr.FromError(err).Message}
			if p != nil {
				form.Name, form.Args, form.Description = p.Name, p.Args, p.Description
			}
			return h.renderYtdlp(ctx, http.StatusOK, form, nil, "", "", "")
		case exerr.IsType(err, yotto.ErrEntityNotFound):
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, ytdlpURL("preset-deleted", "presets"))
}
