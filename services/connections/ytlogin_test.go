package connections

import (
	"strings"
	"testing"
	"time"

	"yotto/models"
	"yotto/services/yttv/yttvfake"
)

func waitLogin(t *testing.T, s *Service, id models.ConnectionID, done func(l YouTubeLogin, ok bool) bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if done(s.YouTubeLogin(id)) {
			return
		}
	}
	t.Fatal("login state not reached")
}

func TestYouTubeLogin(t *testing.T) {
	ctx := t.Context()
	d, s := setup(t)
	f := yttvfake.New(t)
	f.SetPlaylist("WL", []yttvfake.Video{{ID: "a", Title: "A"}})
	s.TVBaseURL = f.URL
	c := create(t, s, models.ConnectionTypeYouTubeAccount, "Ich", nil)
	expect(t, test(t, s, c.ID), false, "nicht angemeldet")

	if err := s.StartYouTubeLogin(ctx, c.ID, nil); err != nil {
		t.Fatal(err)
	}
	if l, ok := s.YouTubeLogin(c.ID); !ok || l.UserCode != yttvfake.UserCode || l.Error != "" {
		t.Fatalf("waiting login %+v", l)
	}
	f.FailTokens("access_denied")
	waitLogin(t, s, c.ID, func(l YouTubeLogin, ok bool) bool { return ok && strings.Contains(l.Error, "abgelehnt") })

	// a second login replaces the failed one
	f.Confirm()
	if err := s.StartYouTubeLogin(ctx, c.ID, nil); err != nil {
		t.Fatal(err)
	}
	waitLogin(t, s, c.ID, func(_ YouTubeLogin, ok bool) bool { return !ok })
	expect(t, test(t, s, c.ID), true, "Watch Later ist lesbar")

	// renaming keeps the login; form values cannot replace it
	if _, err := s.Update(ctx, c.ID, "Mein Konto", map[string]string{"refresh_token": "fremd"}, nil); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load[YouTubeAccountConfig](ctx, s, c.ID, models.ConnectionTypeYouTubeAccount)
	if err != nil || cfg.RefreshToken != yttvfake.RefreshToken || cfg.ClientID != "tv-id" {
		t.Fatalf("login after renaming: %v", err)
	}

	evs, err := d.ListRecentEvents(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	logins := 0
	for _, e := range evs {
		if e.Type == models.EventConnectionLogin {
			logins++
		}
		if e.Details != nil && (strings.Contains(*e.Details, "geheim") || strings.Contains(*e.Details, "tv-secret")) {
			t.Fatalf("secret in event %s", *e.Details)
		}
	}
	if logins != 1 {
		t.Fatalf("%d login events", logins)
	}

	other := create(t, s, models.ConnectionTypeSCN, "SCN", map[string]string{"key": "k"})
	if err := s.StartYouTubeLogin(ctx, other.ID, nil); err == nil {
		t.Fatal("login for an SCN connection")
	}
}
