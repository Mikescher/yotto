package yttv

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"yotto/services/httpx"
	"yotto/services/yttv/yttvfake"
)

func client(base string) *Client {
	return New(Options{BaseURL: base, Retry: httpx.Backoff{Attempts: 1}})
}

func TestLoginAndPlaylist(t *testing.T) {
	ctx := t.Context()
	f := yttvfake.New(t)
	c := client(f.URL)
	id, err := c.Identity(ctx)
	if err != nil || id != (Identity{"tv-id", "tv-secret"}) {
		t.Fatalf("identity %+v %v", id, err)
	}
	code, err := c.RequestCode(ctx, id)
	if err != nil || code.UserCode != yttvfake.UserCode {
		t.Fatalf("code %+v %v", code, err)
	}
	if _, err := c.RefreshToken(ctx, id, code.Code); !errors.Is(err, ErrPending) {
		t.Fatalf("pending: %v", err)
	}
	f.FailTokens("slow_down")
	if _, err := c.RefreshToken(ctx, id, code.Code); !errors.Is(err, ErrSlowDown) {
		t.Fatalf("slow down: %v", err)
	}
	f.Confirm()
	tok, err := c.RefreshToken(ctx, id, code.Code)
	if err != nil || tok != yttvfake.RefreshToken {
		t.Fatalf("token: %v", err)
	}

	var want []yttvfake.Video
	for i := range 38 {
		want = append(want, yttvfake.Video{ID: fmt.Sprintf("v%02d", i), Title: fmt.Sprintf("Video %d", i)})
	}
	f.SetPlaylist(WatchLater, want)
	acc := c.Account(id, tok)
	if err := acc.Check(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := acc.Playlist(ctx, WatchLater)
	if err != nil || len(got) != len(want) {
		t.Fatalf("%d entries, %v", len(got), err)
	}
	for i := range got {
		if got[i].VideoID != want[i].ID || got[i].Title != want[i].Title {
			t.Fatalf("entry %d: %+v", i, got[i])
		}
	}

	f.FailPage(3)
	if got, err := acc.Playlist(ctx, WatchLater); err == nil || got != nil {
		t.Fatalf("a failed page returned %d entries", len(got))
	}
}

func TestRevokedToken(t *testing.T) {
	f := yttvfake.New(t)
	f.Confirm()
	err := client(f.URL).Account(Identity{"tv-id", "tv-secret"}, "alt").Check(t.Context())
	if se, ok := httpx.AsStatus(err); !ok || se.Reason != "invalid_grant" {
		t.Fatalf("revoked token: %v", err)
	}
	if strings.Contains(err.Error(), "tv-secret") {
		t.Fatal("secret in the error")
	}
}

// A changed layout must fail instead of looking like an empty or shorter playlist.
func TestUnfamiliarResponse(t *testing.T) {
	for name, page := range map[string]string{
		"no list":     `{"contents":{"somethingNew":{}}}`,
		"no video id": `{"playlistVideoListRenderer":{"contents":[{"tileRenderer":{"contentType":"TILE_CONTENT_TYPE_VIDEO","metadata":{"title":{"simpleText":"x"}}}}]}}`,
		"no title":    `{"playlistVideoListRenderer":{"contents":[{"tileRenderer":{"contentType":"TILE_CONTENT_TYPE_VIDEO","contentId":"x"}}]}}`,
		"no json":     `<html>`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/token") {
				_, _ = w.Write([]byte(`{"access_token":"a"}`))
				return
			}
			_, _ = w.Write([]byte(page))
		}))
		if _, err := client(srv.URL).Account(Identity{}, "r").Playlist(t.Context(), "PL1"); err == nil {
			t.Errorf("%s: accepted", name)
		}
		srv.Close()
	}
}
