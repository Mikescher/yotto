package auth

import (
	"context"
	"errors"
	"slices"
	"strings"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/events"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

// MinPasswordLength applies to passwords typed in the admin UI; generated ones have passwordLength.
const MinPasswordLength = 6

// AnonymousName is shown in the top bar for the viewer of "Bibliothek ohne Login".
const AnonymousName = "Gast"

// AccountInput is the editable part of an account. Playlists only count for viewers without AllPlaylists.
type AccountInput struct {
	Name         string
	Password     string
	Role         models.AccountRole
	AllPlaylists bool
	Playlists    []models.PlaylistID
}

// LoadAccount returns the account with its playlist scope, nil for unknown accounts and for the anonymous
// viewer while "Bibliothek ohne Login" is off.
func (s *Service) LoadAccount(ctx context.Context, id models.AccountID) (*models.Account, error) {
	if id == models.AnonymousAccountID {
		return s.Anonymous(ctx)
	}
	acc, err := s.db.GetAccount(ctx, id)
	if err != nil || acc == nil {
		return nil, err
	}
	if !acc.IsAdmin() && !acc.AllPlaylists {
		if acc.Playlists, err = s.db.GetAccountPlaylists(ctx, acc.ID); err != nil {
			return nil, err
		}
	}
	return acc, nil
}

// AnonymousConfig is the setting "Bibliothek ohne Login".
type AnonymousConfig struct {
	Enabled      bool
	AllPlaylists bool
	Playlists    []models.PlaylistID
}

func (s *Service) AnonymousConfig(ctx context.Context) (AnonymousConfig, error) {
	en, _, err := s.db.GetSetting(ctx, models.SettingAnonymousEnabled)
	if err != nil {
		return AnonymousConfig{}, err
	}
	pls, _, err := s.db.GetSetting(ctx, models.SettingAnonymousPlaylists)
	if err != nil {
		return AnonymousConfig{}, err
	}
	cfg := AnonymousConfig{Enabled: en == "true"}
	if pls == "*" {
		cfg.AllPlaylists = true
	} else {
		for p := range strings.SplitSeq(pls, ",") {
			if p = strings.TrimSpace(p); p != "" {
				cfg.Playlists = append(cfg.Playlists, models.PlaylistID(p))
			}
		}
	}
	return cfg, nil
}

// Anonymous is the pseudo account of requests without session, nil while "Bibliothek ohne Login" is off.
func (s *Service) Anonymous(ctx context.Context) (*models.Account, error) {
	cfg, err := s.AnonymousConfig(ctx)
	if err != nil || !cfg.Enabled {
		return nil, err
	}
	return &models.Account{
		ID:           models.AnonymousAccountID,
		Name:         AnonymousName,
		Role:         models.AccountRoleViewer,
		AllPlaylists: cfg.AllPlaylists,
		Playlists:    cfg.Playlists,
	}, nil
}

// SetAnonymous stores the setting and writes an event; changed is false when nothing differs.
func (s *Service) SetAnonymous(ctx context.Context, cfg AnonymousConfig, actor *models.AccountID) (bool, error) {
	cur, err := s.AnonymousConfig(ctx)
	if err != nil {
		return false, err
	}
	all, err := s.db.ListPlaylists(ctx)
	if err != nil {
		return false, err
	}
	cfg.Playlists = existingPlaylists(cfg.Playlists, all)
	if cfg.AllPlaylists {
		cfg.Playlists = nil
	}
	if cur.Enabled == cfg.Enabled && cur.AllPlaylists == cfg.AllPlaylists && sameIDs(existingPlaylists(cur.Playlists, all), cfg.Playlists) {
		return false, nil
	}

	en, pls := "false", "*"
	if cfg.Enabled {
		en = "true"
	}
	if !cfg.AllPlaylists {
		ids := make([]string, len(cfg.Playlists))
		for i, p := range cfg.Playlists {
			ids[i] = string(p)
		}
		pls = strings.Join(ids, ",")
	}
	wctx := context.WithoutCancel(ctx)
	if err := s.db.SetSetting(wctx, models.SettingAnonymousEnabled, en); err != nil {
		return false, err
	}
	if err := s.db.SetSetting(wctx, models.SettingAnonymousPlaylists, pls); err != nil {
		return false, err
	}

	text := "Library without login disabled"
	if cfg.Enabled {
		text = "Library without login enabled (playlists: " + scopeText(cfg.AllPlaylists, cfg.Playlists, all) + ")"
	}
	return true, s.events.Write(wctx, events.Entry{
		Type:      models.EventAnonymousAccess,
		Text:      text,
		AccountID: actor,
		Details:   map[string]any{"enabled": cfg.Enabled, "playlists": scopeText(cfg.AllPlaylists, cfg.Playlists, all)},
	})
}

// GeneratePassword returns a pronounceable password no account uses yet.
func (s *Service) GeneratePassword(ctx context.Context) (string, error) {
	return s.uniquePassword(ctx)
}

func (s *Service) normalize(ctx context.Context, in AccountInput) (AccountInput, []models.Playlist, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Password = strings.TrimSpace(in.Password)
	switch {
	case in.Name == "":
		return in, nil, validation("Name fehlt.")
	case len([]rune(in.Name)) > 64:
		return in, nil, validation("Name ist zu lang (höchstens 64 Zeichen).")
	case len([]rune(in.Password)) < MinPasswordLength:
		return in, nil, validation("Passwort ist zu kurz (mindestens 6 Zeichen).")
	case len(in.Password) > 256:
		return in, nil, validation("Passwort ist zu lang.")
	case !in.Role.Valid():
		return in, nil, validation("Unbekannte Rolle.")
	}
	all, err := s.db.ListPlaylists(ctx)
	if err != nil {
		return in, nil, err
	}
	in.Playlists = existingPlaylists(in.Playlists, all)
	if in.Role == models.AccountRoleAdmin || in.AllPlaylists {
		in.AllPlaylists = true
		in.Playlists = nil
	}
	return in, all, nil
}

func conflictError(ctx context.Context, q sq.Queryable, self models.AccountID, in AccountInput) error {
	col, err := db.AccountConflictQ(ctx, q, self, in.Name, in.Password)
	if err != nil {
		return err
	}
	switch col {
	case "password":
		return validation("Dieses Passwort hat schon ein anderer Zugang. Passwörter müssen eindeutig sein, weil das Passwort beim Login den Zugang bestimmt.")
	case "name":
		return validation("Es gibt schon einen Zugang mit diesem Namen.")
	}
	return nil
}

func (s *Service) CreateAccount(ctx context.Context, in AccountInput, actor *models.AccountID) (*models.Account, error) {
	in, all, err := s.normalize(ctx, in)
	if err != nil {
		return nil, err
	}
	acc := models.Account{
		ID:           models.NewAccountID(),
		Name:         in.Name,
		Password:     in.Password,
		Role:         in.Role,
		AllPlaylists: in.AllPlaylists,
		CreatedAt:    s.now(),
		Playlists:    in.Playlists,
	}
	wctx := context.WithoutCancel(ctx)
	err = s.db.Tx(wctx, func(q sq.Queryable) error {
		if err := conflictError(wctx, q, "", in); err != nil {
			return err
		}
		if err := db.InsertAccountQ(wctx, q, acc); err != nil {
			return uniqueAsValidation(err)
		}
		return db.SetAccountPlaylistsQ(wctx, q, acc.ID, acc.Playlists)
	})
	if err != nil {
		return nil, err
	}
	scope := scopeText(acc.AllPlaylists, acc.Playlists, all)
	return &acc, s.events.Write(wctx, events.Entry{
		Type:      models.EventAccountCreated,
		Text:      "Account '" + acc.Name + "' (" + string(acc.Role) + ") created, playlists: " + scope,
		AccountID: actor,
		Details:   map[string]any{"account": acc.ID, "name": acc.Name, "role": acc.Role, "playlists": scope},
	})
}

// UpdateResult tells the handler what happened; SessionsEnded counts the sessions that were closed.
type UpdateResult struct {
	Changed       bool
	SessionsEnded int64
}

// UpdateAccount saves the account. A new password or role ends the account's sessions, except the one of
// keepToken (the admin editing their own account stays logged in); playlist changes apply with the next request.
func (s *Service) UpdateAccount(ctx context.Context, id models.AccountID, in AccountInput, actor *models.AccountID, keepToken string) (UpdateResult, error) {
	in, all, err := s.normalize(ctx, in)
	if err != nil {
		return UpdateResult{}, err
	}
	wctx := context.WithoutCancel(ctx)
	oldPls, err := s.db.GetAccountPlaylists(ctx, id)
	if err != nil {
		return UpdateResult{}, err
	}
	var old models.Account
	err = s.db.Tx(wctx, func(q sq.Queryable) error {
		cur, err := db.GetAccountQ(wctx, q, id)
		if err != nil {
			return err
		}
		if cur == nil {
			return exerr.New(yotto.ErrEntityNotFound, "account not found").Str("id", string(id)).Build()
		}
		old = *cur
		if cur.IsAdmin() && in.Role != models.AccountRoleAdmin {
			if actor != nil && *actor == id {
				return validation("Den eigenen Zugang kann man nicht herabstufen; das muss ein anderer Admin tun.")
			}
			n, err := db.CountAdminsQ(wctx, q)
			if err != nil {
				return err
			}
			if n <= 1 {
				return validation("Der letzte Admin kann nicht herabgestuft werden.")
			}
		}
		if err := conflictError(wctx, q, id, in); err != nil {
			return err
		}
		next := models.Account{ID: id, Name: in.Name, Password: in.Password, Role: in.Role, AllPlaylists: in.AllPlaylists}
		if err := db.UpdateAccountQ(wctx, q, next); err != nil {
			return uniqueAsValidation(err)
		}
		return db.SetAccountPlaylistsQ(wctx, q, id, in.Playlists)
	})
	if err != nil {
		return UpdateResult{}, err
	}

	oldScope := scopeText(old.AllPlaylists || old.IsAdmin(), existingPlaylists(oldPls, all), all)
	newScope := scopeText(in.AllPlaylists, in.Playlists, all)
	changes := map[string]any{}
	var parts []string
	if old.Name != in.Name {
		changes["name"] = [2]string{old.Name, in.Name}
		parts = append(parts, "name '"+old.Name+"' → '"+in.Name+"'")
	}
	if old.Role != in.Role {
		changes["role"] = [2]string{string(old.Role), string(in.Role)}
		parts = append(parts, "role "+string(old.Role)+" → "+string(in.Role))
	}
	if oldScope != newScope {
		changes["playlists"] = [2]string{oldScope, newScope}
		parts = append(parts, "playlists "+oldScope+" → "+newScope)
	}
	pwChanged := old.Password != in.Password
	if pwChanged {
		changes["password"] = "(changed)"
		parts = append(parts, "password changed")
	}
	if len(parts) == 0 {
		return UpdateResult{}, nil
	}

	res := UpdateResult{Changed: true}
	if pwChanged || old.Role != in.Role {
		if res.SessionsEnded, err = s.endSessions(wctx, id, keepToken); err != nil {
			return res, err
		}
		changes["sessionsEnded"] = res.SessionsEnded
	}
	return res, s.events.Write(wctx, events.Entry{
		Type:      models.EventAccountUpdated,
		Text:      "Account '" + in.Name + "' changed: " + strings.Join(parts, ", "),
		AccountID: actor,
		Details:   map[string]any{"account": id, "changes": changes},
	})
}

// RegeneratePassword gives the account a new generated password and ends its other sessions.
func (s *Service) RegeneratePassword(ctx context.Context, id models.AccountID, actor *models.AccountID, keepToken string) (string, error) {
	acc, err := s.db.GetAccount(ctx, id)
	if err != nil {
		return "", err
	}
	if acc == nil {
		return "", exerr.New(yotto.ErrEntityNotFound, "account not found").Str("id", string(id)).Build()
	}
	pw, err := s.uniquePassword(ctx)
	if err != nil {
		return "", err
	}
	wctx := context.WithoutCancel(ctx)
	if err := s.db.SetAccountPassword(wctx, id, pw); err != nil {
		return "", uniqueAsValidation(err)
	}
	n, err := s.endSessions(wctx, id, keepToken)
	if err != nil {
		return "", err
	}
	return pw, s.events.Write(wctx, events.Entry{
		Type:      models.EventAccountPasswordReset,
		Text:      "Password of account '" + acc.Name + "' regenerated",
		AccountID: actor,
		Details:   map[string]any{"account": id, "sessionsEnded": n},
	})
}

func (s *Service) endSessions(ctx context.Context, id models.AccountID, keepToken string) (int64, error) {
	if keepToken == "" {
		return s.db.DeleteSessionsOfAccount(ctx, id)
	}
	return s.db.DeleteOtherSessionsOfAccount(ctx, id, HashToken(keepToken))
}

// DeleteAccount removes the account; its sessions and playlist rows go with it (ON DELETE CASCADE).
func (s *Service) DeleteAccount(ctx context.Context, id models.AccountID, actor *models.AccountID) error {
	wctx := context.WithoutCancel(ctx)
	var acc *models.Account
	err := s.db.Tx(wctx, func(q sq.Queryable) error {
		var err error
		if acc, err = db.GetAccountQ(wctx, q, id); err != nil {
			return err
		}
		if acc == nil {
			return exerr.New(yotto.ErrEntityNotFound, "account not found").Str("id", string(id)).Build()
		}
		if actor != nil && *actor == id {
			return validation("Den eigenen Zugang kann man nicht löschen; das muss ein anderer Admin tun.")
		}
		if acc.IsAdmin() {
			n, err := db.CountAdminsQ(wctx, q)
			if err != nil {
				return err
			}
			if n <= 1 {
				return validation("Der letzte Admin kann nicht gelöscht werden.")
			}
		}
		return db.DeleteAccountQ(wctx, q, id)
	})
	if err != nil {
		return err
	}
	return s.events.Write(wctx, events.Entry{
		Type:      models.EventAccountDeleted,
		Text:      "Account '" + acc.Name + "' (" + string(acc.Role) + ") deleted",
		AccountID: actor,
		Details:   map[string]any{"account": id, "name": acc.Name},
	})
}

func validation(msg string) error {
	return exerr.New(yotto.ErrValidation, msg).NoLog().Build()
}

// uniqueAsValidation turns a UNIQUE violation that slipped past the pre-check (concurrent save) into the form error.
func uniqueAsValidation(err error) error {
	msg := ""
	for e := err; e != nil; e = errors.Unwrap(e) {
		msg += " " + e.Error()
	}
	switch {
	case strings.Contains(msg, "accounts.password"):
		return validation("Dieses Passwort hat schon ein anderer Zugang. Passwörter müssen eindeutig sein, weil das Passwort beim Login den Zugang bestimmt.")
	case strings.Contains(msg, "accounts.name"):
		return validation("Es gibt schon einen Zugang mit diesem Namen.")
	}
	return err
}

// existingPlaylists keeps the known IDs of ids, deduplicated, in playlist order.
func existingPlaylists(ids []models.PlaylistID, all []models.Playlist) []models.PlaylistID {
	var res []models.PlaylistID
	for _, p := range all {
		if slices.Contains(ids, p.ID) {
			res = append(res, p.ID)
		}
	}
	return res
}

func sameIDs(a, b []models.PlaylistID) bool {
	return slices.Equal(a, b)
}

func scopeText(allPlaylists bool, ids []models.PlaylistID, all []models.Playlist) string {
	if allPlaylists {
		return "all"
	}
	if len(ids) == 0 {
		return "none"
	}
	names := make([]string, 0, len(ids))
	for _, p := range all {
		if slices.Contains(ids, p.ID) {
			names = append(names, p.FullName())
		}
	}
	return strings.Join(names, ", ")
}
