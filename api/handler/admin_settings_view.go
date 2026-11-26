package handler

import (
	"context"
	"net/http"
	"strings"

	"yotto"
	"yotto/application"
	"yotto/models"
	"yotto/services/jobs"
	"yotto/services/notify"
	"yotto/services/settings"
	"yotto/views"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
)

func (h Handler) AdminSettingsPage(pctx ginext.PreContext) ginext.HTTPResponse {
	var q flashQuery
	ctx, _, errResp := pctx.Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	d, err := h.settingsData(ctx, nil, nil)
	if err != nil {
		return ginext.Error(err)
	}
	switch q.Msg {
	case "saved":
		d.Flash = "Gespeichert."
	case "unchanged":
		d.Flash = "Keine Änderungen."
	case "key":
		d.Flash = "Neuer SSH-Key erzeugt. Den Public Key als Deploy-Key mit Schreibrecht im Order-Repo eintragen."
	}
	return views.Render(ctx, views.AdminSettingsPage(d))
}

// settingsData builds the page; input (if non-nil) overrides the stored values, e.g. after a failed validation.
func (h Handler) settingsData(ctx context.Context, input map[models.SettingKey]string, schedInput map[string]scheduleInput) (views.AdminSettingsData, error) {
	vals, err := h.app.Settings.Values(ctx)
	if err != nil {
		return views.AdminSettingsData{}, err
	}
	d := views.AdminSettingsData{ForceDryRun: h.app.Conf.ForceDryRun, Namespace: h.app.Conf.Namespace,
		OrderSection: application.SectionOrder, NotifySection: application.SectionNotify}
	fields, err := h.app.Settings.ResolvedFields(ctx)
	if err != nil {
		return views.AdminSettingsData{}, err
	}
	idx := map[string]int{}
	for _, f := range fields {
		v := vals[f.Key]
		if iv, ok := input[f.Key]; ok {
			v = iv
		}
		i, ok := idx[f.Section]
		if !ok {
			i = len(d.Sections)
			idx[f.Section] = i
			d.Sections = append(d.Sections, views.SettingsSection{Name: f.Section})
		}
		d.Sections[i].Fields = append(d.Sections[i].Fields, views.SettingField{Field: f, Value: v})
	}

	scheds, err := h.app.Jobs.Schedules(ctx)
	if err != nil {
		return views.AdminSettingsData{}, err
	}
	failing, err := h.app.Notify.FailingStates(ctx)
	if err != nil {
		return views.AdminSettingsData{}, err
	}
	for _, s := range scheds {
		row := views.ScheduleRow{ScheduleInfo: s, CronInput: s.Cron, EnabledInput: s.Enabled}
		for _, st := range failing {
			if st.Kind == models.StatusKindOverdue && st.Key == notify.OverdueKey(s.Key) {
				row.Overdue = &st
			}
		}
		if in, ok := schedInput[s.Key]; ok {
			row.CronInput, row.EnabledInput = in.cron, in.enabled
		}
		d.Schedules = append(d.Schedules, row)
	}
	return d, nil
}

type scheduleInput struct {
	cron    string
	enabled bool
}

func (h Handler) AdminSettingsSave(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, g, errResp := pctx.Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if err := g.Request.ParseForm(); err != nil {
		return ginext.Error(exerr.Wrap(err, "failed to parse form").WithType(yotto.ErrValidation).Build())
	}
	form := g.Request.PostForm

	input := map[models.SettingKey]string{}
	for _, f := range h.app.Settings.Fields() {
		name := "s." + string(f.Key)
		switch {
		case f.Kind == settings.KindBool:
			input[f.Key] = form.Get(name)
		case form.Has(name):
			input[f.Key] = form.Get(name)
		}
	}

	scheds, err := h.app.Jobs.Schedules(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	schedInput := map[string]scheduleInput{}
	for _, s := range scheds {
		if !form.Has("c." + s.Key) {
			continue
		}
		schedInput[s.Key] = scheduleInput{cron: strings.TrimSpace(form.Get("c." + s.Key)), enabled: form.Get("e."+s.Key) != ""}
	}

	fail := func(err error) ginext.HTTPResponse {
		if !exerr.IsType(err, yotto.ErrValidation) {
			return ginext.Error(err)
		}
		d, derr := h.settingsData(ctx, input, schedInput)
		if derr != nil {
			return ginext.Error(derr)
		}
		d.Error = exerr.FromError(err).Message
		return views.Render(ctx, views.AdminSettingsPage(d))
	}

	fields, err := h.app.Settings.ResolvedFields(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	// validate everything before anything is stored
	for _, f := range fields {
		if v, ok := input[f.Key]; ok {
			if _, err := f.Normalize(v); err != nil {
				return fail(err)
			}
		}
	}
	for _, s := range scheds {
		if in, ok := schedInput[s.Key]; ok {
			if _, err := jobs.ParseCron(in.cron); err != nil {
				return fail(exerr.New(yotto.ErrValidation, s.TypeLabel+": "+exerr.FromError(err).Message).Build())
			}
		}
	}

	changes, err := h.app.Settings.Save(ctx, input, actorID(ctx))
	if err != nil {
		return fail(err)
	}
	n := len(changes)
	for _, s := range scheds {
		in, ok := schedInput[s.Key]
		if !ok || (in.cron == s.Cron && in.enabled == s.Enabled) {
			continue
		}
		if err := h.app.Jobs.UpdateSchedule(ctx, s.Key, in.cron, in.enabled); err != nil {
			return fail(err)
		}
		c := settings.Change{Key: "schedule." + s.Key, Label: "Zeitplan " + s.TypeLabel, Old: scheduleText(s.Cron, s.Enabled), New: scheduleText(in.cron, in.enabled)}
		if err := h.app.Settings.WriteChangeEvent(ctx, c, actorID(ctx)); err != nil {
			return ginext.Error(err)
		}
		n++
	}

	msg := "saved"
	if n == 0 {
		msg = "unchanged"
	}
	return ginext.Redirect(http.StatusSeeOther, "/admin/settings?msg="+msg)
}

func scheduleText(cron string, enabled bool) string {
	if !enabled {
		return cron + " (inactive)"
	}
	return cron
}
