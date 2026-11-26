package auth

import (
	"context"
	"strings"
	"testing"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

func testPlaylist(t *testing.T, d *db.Database, name string, sort int64) models.PlaylistID {
	t.Helper()
	p := models.Playlist{ID: models.NewPlaylistID(), Name: name, Sort: sort, Enabled: true, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := d.CreatePlaylist(context.Background(), p, nil); err != nil {
		t.Fatal(err)
	}
	return p.ID
}

func TestAccountManagement(t *testing.T) {
	ctx := context.Background()
	s, d := newTestService(t)
	admin, _, err := s.EnsureInitialAdmin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	kids := testPlaylist(t, d, "Kids", 1)
	anime := testPlaylist(t, d, "Anime", 2)
	fav := testPlaylist(t, d, "Favorites", 3)

	in := AccountInput{Name: " Kinder ", Password: "kinder-pw", Role: models.AccountRoleViewer, Playlists: []models.PlaylistID{anime, kids, "PLYunknown", kids}}
	acc, err := s.CreateAccount(ctx, in, &admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if acc.Name != "Kinder" || acc.AllPlaylists || len(acc.Playlists) != 2 || acc.Playlists[0] != kids || acc.Playlists[1] != anime {
		t.Fatalf("created: %+v", acc)
	}

	loaded, err := s.LoadAccount(ctx, acc.ID)
	if err != nil || loaded == nil || !loaded.CanSee(kids) || !loaded.CanSee(anime) || loaded.CanSee(fav) {
		t.Fatalf("scope: %+v %v", loaded, err)
	}

	for name, bad := range map[string]AccountInput{
		"duplicate password": {Name: "Other", Password: "kinder-pw", Role: models.AccountRoleViewer},
		"admin's password":   {Name: "Other", Password: admin.Password, Role: models.AccountRoleViewer},
		"duplicate name":     {Name: "Kinder", Password: "another-pw", Role: models.AccountRoleViewer},
		"short password":     {Name: "Other", Password: "abc", Role: models.AccountRoleViewer},
		"no name":            {Name: " ", Password: "another-pw", Role: models.AccountRoleViewer},
		"bad role":           {Name: "Other", Password: "another-pw", Role: "root"},
	} {
		if _, err := s.CreateAccount(ctx, bad, &admin.ID); !exerr.IsType(err, yotto.ErrValidation) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.CreateAccount(ctx, AccountInput{Name: "Other", Password: "kinder-pw", Role: models.AccountRoleViewer}, nil); err == nil ||
		!strings.Contains(exerr.FromError(err).Message, "eindeutig") {
		t.Errorf("duplicate password message: %v", err)
	}

	// the login maps the password to the account and its scope
	token, got, err := s.Login(ctx, "kinder-pw", "ua", "1.2.3.4")
	if err != nil || got.ID != acc.ID {
		t.Fatalf("login: %v", err)
	}
	other, _, err := s.Login(ctx, "kinder-pw", "ua2", "1.2.3.4")
	if err != nil {
		t.Fatal(err)
	}
	res, _, err := s.Resolve(ctx, token)
	if err != nil || res == nil || res.CanSee(fav) || !res.CanSee(kids) {
		t.Fatalf("resolved scope: %+v %v", res, err)
	}

	// playlist changes apply with the next request and keep the sessions
	r, err := s.UpdateAccount(ctx, acc.ID, AccountInput{Name: "Kinder", Password: "kinder-pw", Role: models.AccountRoleViewer, Playlists: []models.PlaylistID{kids}}, &admin.ID, "")
	if err != nil || !r.Changed || r.SessionsEnded != 0 {
		t.Fatalf("update scope: %+v %v", r, err)
	}
	if res, _, _ := s.Resolve(ctx, token); res == nil || res.CanSee(anime) {
		t.Fatal("revoked playlist still visible")
	}
	if r, err := s.UpdateAccount(ctx, acc.ID, AccountInput{Name: "Kinder", Password: "kinder-pw", Role: models.AccountRoleViewer, Playlists: []models.PlaylistID{kids}}, &admin.ID, ""); err != nil || r.Changed {
		t.Fatalf("no-op update: %+v %v", r, err)
	}

	// a new password ends all sessions of the account; editing one's own account keeps the current one
	r, err = s.UpdateAccount(ctx, acc.ID, AccountInput{Name: "Kinder", Password: "neues-pw", Role: models.AccountRoleViewer, Playlists: []models.PlaylistID{kids}}, &admin.ID, other)
	if err != nil || r.SessionsEnded != 1 {
		t.Fatalf("password change: %+v %v", r, err)
	}
	if res, _, _ := s.Resolve(ctx, token); res != nil {
		t.Fatal("session survived the password change")
	}
	if res, _, _ := s.Resolve(ctx, other); res == nil {
		t.Fatal("kept session was ended")
	}
	if _, _, err := s.Login(ctx, "kinder-pw", "ua", "1.2.3.5"); !exerr.IsType(err, yotto.ErrWrongPassword) {
		t.Fatalf("old password still works: %v", err)
	}

	pw, err := s.RegeneratePassword(ctx, acc.ID, &admin.ID, "")
	if err != nil || len(pw) != passwordLength {
		t.Fatalf("regenerate: %q %v", pw, err)
	}
	if res, _, _ := s.Resolve(ctx, other); res != nil {
		t.Fatal("session survived the regenerated password")
	}

	// the last admin can neither be demoted nor deleted; nobody demotes or deletes themselves
	demote := AccountInput{Name: admin.Name, Password: admin.Password, Role: models.AccountRoleViewer}
	if _, err := s.UpdateAccount(ctx, admin.ID, demote, nil, ""); !exerr.IsType(err, yotto.ErrValidation) {
		t.Fatalf("last admin demoted: %v", err)
	}
	if err := s.DeleteAccount(ctx, admin.ID, nil); !exerr.IsType(err, yotto.ErrValidation) {
		t.Fatalf("last admin deleted: %v", err)
	}
	second, err := s.CreateAccount(ctx, AccountInput{Name: "Zweiter", Password: "zweiter-pw", Role: models.AccountRoleAdmin, Playlists: []models.PlaylistID{kids}}, &admin.ID)
	if err != nil || !second.AllPlaylists || len(second.Playlists) != 0 {
		t.Fatalf("second admin: %+v %v", second, err)
	}
	if _, err := s.UpdateAccount(ctx, admin.ID, demote, &admin.ID, ""); !exerr.IsType(err, yotto.ErrValidation) {
		t.Fatalf("self demotion: %v", err)
	}
	if err := s.DeleteAccount(ctx, admin.ID, &admin.ID); !exerr.IsType(err, yotto.ErrValidation) {
		t.Fatalf("self deletion: %v", err)
	}
	if err := s.DeleteAccount(ctx, admin.ID, &second.ID); err != nil {
		t.Fatalf("delete admin with another admin left: %v", err)
	}

	if err := s.DeleteAccount(ctx, acc.ID, &second.ID); err != nil {
		t.Fatal(err)
	}
	if a, err := s.LoadAccount(ctx, acc.ID); err != nil || a != nil {
		t.Fatalf("deleted account loads: %v %v", a, err)
	}

	evs, err := d.ListRecentEvents(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[models.EventType]int{}
	for _, e := range evs {
		seen[e.Type]++
		for _, secret := range []string{"kinder-pw", "neues-pw", pw, "zweiter-pw"} {
			if strings.Contains(e.Text, secret) || (e.Details != nil && strings.Contains(*e.Details, secret)) {
				t.Errorf("event %s leaks a password: %s", e.Type, e.Text)
			}
		}
	}
	if seen[models.EventAccountCreated] != 3 || seen[models.EventAccountUpdated] != 2 || seen[models.EventAccountDeleted] != 2 || seen[models.EventAccountPasswordReset] != 1 {
		t.Errorf("events: %v", seen)
	}
}

func TestAnonymousAccess(t *testing.T) {
	ctx := context.Background()
	s, d := newTestService(t)
	kids := testPlaylist(t, d, "Kids", 1)
	fav := testPlaylist(t, d, "Favorites", 2)

	if a, err := s.Anonymous(ctx); err != nil || a != nil {
		t.Fatalf("anonymous must be off by default: %v %v", a, err)
	}
	if a, err := s.LoadAccount(ctx, models.AnonymousAccountID); err != nil || a != nil {
		t.Fatalf("anonymous account loads while off: %v %v", a, err)
	}

	changed, err := s.SetAnonymous(ctx, AnonymousConfig{Enabled: true, Playlists: []models.PlaylistID{kids}}, nil)
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	a, err := s.LoadAccount(ctx, models.AnonymousAccountID)
	if err != nil || a == nil || !a.IsAnonymous() || a.IsAdmin() || !a.CanSee(kids) || a.CanSee(fav) {
		t.Fatalf("anonymous: %+v %v", a, err)
	}
	if changed, err := s.SetAnonymous(ctx, AnonymousConfig{Enabled: true, Playlists: []models.PlaylistID{kids}}, nil); err != nil || changed {
		t.Fatalf("no-op: %v %v", changed, err)
	}
	if _, err := s.SetAnonymous(ctx, AnonymousConfig{Enabled: true, AllPlaylists: true}, nil); err != nil {
		t.Fatal(err)
	}
	if a, _ := s.Anonymous(ctx); a == nil || !a.CanSee(fav) {
		t.Fatal("anonymous with all playlists")
	}
}
