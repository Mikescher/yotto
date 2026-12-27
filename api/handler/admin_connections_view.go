package handler

import (
	"context"
	"net/http"
	"strings"

	"yotto"
	"yotto/models"
	"yotto/services/connections"
	"yotto/views"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
)

var connectionFlash = map[string]string{
	"created":   "Verbindung angelegt.",
	"saved":     "Gespeichert.",
	"unchanged": "Keine Änderungen.",
	"deleted":   "Verbindung gelöscht.",
	"tested":    "",
	"key":       "Neuer SSH-Key erzeugt. Den Public Key als Deploy-Key mit Schreibrecht im Repo eintragen.",
}

type connectionURI struct {
	ID models.ConnectionID `uri:"id" binding:"required"`
}

type newConnectionQuery struct {
	Type string `form:"type"`
}

func connectionsURL(id models.ConnectionID, msg string) string {
	u := "/admin/connections"
	if id != "" {
		u += "/" + string(id)
	}
	if msg != "" {
		u += "?msg=" + msg
	}
	if id != "" {
		u += "#detail"
	}
	return u
}

func (h Handler) renderConnections(ctx context.Context, sel *views.ConnectionForm, msg string) ginext.HTTPResponse {
	list, err := h.app.Conns.List(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	usages, err := h.app.Conns.Usages(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	d := views.AdminConnectionsData{Selected: sel, Flash: connectionFlash[msg]}
	for _, c := range list {
		d.Rows = append(d.Rows, views.ConnectionRow{Connection: c, Usages: usages[c.ID], Selected: sel != nil && sel.ID == c.ID})
	}
	if sel != nil && !sel.IsNew() {
		h.withLogin(sel)
		sel.Usages = usages[sel.ID]
	}
	return views.Render(ctx, views.AdminConnectionsPage(d))
}

// connectionForm fills the form from the stored connection; secrets are only flagged as set.
func connectionForm(c models.Connection) *views.ConnectionForm {
	spec, _ := connections.Spec(c.Type)
	f := &views.ConnectionForm{ID: c.ID, Spec: spec, Name: c.Name, Values: map[string]string{}, SecretSet: map[string]bool{},
		LastTestOK: c.LastTestOK, LastTestAt: c.LastTestAt}
	if c.LastTestResult != nil {
		f.LastTestResult = *c.LastTestResult
	}
	vals := connections.Values(c)
	for _, fl := range spec.Fields {
		if fl.Secret {
			f.SecretSet[fl.Name] = vals[fl.Name] != ""
		} else {
			f.Values[fl.Name] = vals[fl.Name]
		}
	}
	if c.Type == models.ConnectionTypeGit {
		key, err := connections.PublicKeyOf(vals["ssh_key"])
		if err != nil {
			f.KeyError = exerr.FromError(err).Message
		}
		f.Key = key
	}
	f.SignedIn = vals["refresh_token"] != ""
	return f
}

// withLogin adds the login state of a YouTube account.
func (h Handler) withLogin(f *views.ConnectionForm) *views.ConnectionForm {
	if l, ok := h.app.Conns.YouTubeLogin(f.ID); ok {
		f.Login = &l
	}
	return f
}

func (h Handler) AdminConnectionsPage(pctx ginext.PreContext) ginext.HTTPResponse {
	var q flashQuery
	ctx, _, errResp := pctx.Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()
	return h.renderConnections(ctx, nil, q.Msg)
}

func (h Handler) AdminConnectionNewPage(pctx ginext.PreContext) ginext.HTTPResponse {
	var q newConnectionQuery
	ctx, _, errResp := pctx.Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	spec, ok := connections.Spec(models.ConnectionType(q.Type))
	if !ok {
		spec = connections.Types[0]
	}
	f := &views.ConnectionForm{Spec: spec, Values: map[string]string{}}
	for _, fl := range spec.Fields {
		if !fl.Secret {
			f.Values[fl.Name] = fl.Default
		}
	}
	return h.renderConnections(ctx, f, "")
}

func (h Handler) AdminConnectionPage(pctx ginext.PreContext) ginext.HTTPResponse {
	var u connectionURI
	var q flashQuery
	ctx, _, errResp := pctx.URI(&u).Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	c, err := h.app.Conns.Get(ctx, u.ID)
	if err != nil {
		if exerr.IsType(err, yotto.ErrEntityNotFound) {
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	return h.renderConnections(ctx, connectionForm(c), q.Msg)
}

// connectionInput reads name and the "f.<field>" values of the posted form.
func connectionInput(g interface{ PostFormValue(string) string }, spec connections.TypeSpec) (string, map[string]string) {
	in := map[string]string{}
	for _, fl := range spec.Fields {
		in[fl.Name] = g.PostFormValue("f." + fl.Name)
	}
	return g.PostFormValue("name"), in
}

// failedForm re-renders the posted (non-secret) values with the error.
func failedForm(id models.ConnectionID, spec connections.TypeSpec, name string, in map[string]string, secretSet map[string]bool, err error) *views.ConnectionForm {
	f := &views.ConnectionForm{ID: id, Spec: spec, Name: name, Values: map[string]string{}, SecretSet: secretSet, Error: exerr.FromError(err).Message}
	for _, fl := range spec.Fields {
		if !fl.Secret {
			f.Values[fl.Name] = strings.TrimSpace(in[fl.Name])
		}
	}
	return f
}

func (h Handler) AdminConnectionCreate(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, g, errResp := pctx.Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	spec, ok := connections.Spec(models.ConnectionType(g.Request.PostFormValue("type")))
	if !ok {
		return ginext.Error(exerr.New(yotto.ErrValidation, "Unbekannter Verbindungstyp.").Build())
	}
	name, in := connectionInput(g.Request, spec)
	c, err := h.app.Conns.Create(ctx, spec.Type, name, in, actorID(ctx))
	if err != nil {
		if exerr.IsType(err, yotto.ErrValidation) {
			return h.renderConnections(ctx, failedForm("", spec, name, in, nil, err), "")
		}
		return ginext.Error(err)
	}
	if g.Request.PostFormValue("then") == "test" {
		return h.testAndRedirect(ctx, c.ID)
	}
	return ginext.Redirect(http.StatusSeeOther, connectionsURL(c.ID, "created"))
}

func (h Handler) AdminConnectionUpdate(pctx ginext.PreContext) ginext.HTTPResponse {
	var u connectionURI
	ctx, g, errResp := pctx.URI(&u).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	cur, err := h.app.Conns.Get(ctx, u.ID)
	if err != nil {
		return ginext.Error(err)
	}
	stored := connectionForm(cur)
	name, in := connectionInput(g.Request, stored.Spec)
	changed, err := h.app.Conns.Update(ctx, u.ID, name, in, actorID(ctx))
	if err != nil {
		if exerr.IsType(err, yotto.ErrValidation) {
			f := failedForm(u.ID, stored.Spec, name, in, stored.SecretSet, err)
			f.Key, f.KeyError, f.SignedIn = stored.Key, stored.KeyError, stored.SignedIn
			return h.renderConnections(ctx, f, "")
		}
		return ginext.Error(err)
	}
	if g.Request.PostFormValue("then") == "test" {
		return h.testAndRedirect(ctx, u.ID)
	}
	msg := "saved"
	if !changed {
		msg = "unchanged"
	}
	return ginext.Redirect(http.StatusSeeOther, connectionsURL(u.ID, msg))
}

func (h Handler) testAndRedirect(ctx context.Context, id models.ConnectionID) ginext.HTTPResponse {
	if _, err := h.app.Conns.Test(ctx, id); err != nil {
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, connectionsURL(id, "tested"))
}

func (h Handler) AdminConnectionDelete(pctx ginext.PreContext) ginext.HTTPResponse {
	var u connectionURI
	ctx, _, errResp := pctx.URI(&u).IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if err := h.app.Conns.Delete(ctx, u.ID, actorID(ctx)); err != nil {
		if exerr.IsType(err, yotto.ErrValidation) {
			c, gerr := h.app.Conns.Get(ctx, u.ID)
			if gerr != nil {
				return ginext.Error(gerr)
			}
			f := connectionForm(c)
			f.Error = exerr.FromError(err).Message
			return h.renderConnections(ctx, f, "")
		}
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, connectionsURL("", "deleted"))
}

func (h Handler) AdminConnectionKey(pctx ginext.PreContext) ginext.HTTPResponse {
	var u connectionURI
	ctx, _, errResp := pctx.URI(&u).IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if _, err := h.app.Conns.GenerateGitKey(ctx, u.ID, actorID(ctx)); err != nil {
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, connectionsURL(u.ID, "key"))
}

// AdminConnectionLogin starts the login of a YouTube account.
func (h Handler) AdminConnectionLogin(pctx ginext.PreContext) ginext.HTTPResponse {
	var u connectionURI
	ctx, _, errResp := pctx.URI(&u).IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if err := h.app.Conns.StartYouTubeLogin(ctx, u.ID, actorID(ctx)); err != nil {
		c, gerr := h.app.Conns.Get(ctx, u.ID)
		if gerr != nil {
			return ginext.Error(gerr)
		}
		f := connectionForm(c)
		f.Error = connections.Explain(models.ConnectionTypeYouTubeAccount, err)
		return h.renderConnections(ctx, f, "")
	}
	return ginext.Redirect(http.StatusSeeOther, connectionsURL(u.ID, ""))
}

// AdminConnectionLoginState is the live fragment of a YouTube account's login.
func (h Handler) AdminConnectionLoginState(pctx ginext.PreContext) ginext.HTTPResponse {
	var u connectionURI
	ctx, _, errResp := pctx.URI(&u).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	c, err := h.app.Conns.Get(ctx, u.ID)
	if err != nil {
		if exerr.IsType(err, yotto.ErrEntityNotFound) {
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	return views.Render(ctx, views.YouTubeLoginBox(*h.withLogin(connectionForm(c))))
}
