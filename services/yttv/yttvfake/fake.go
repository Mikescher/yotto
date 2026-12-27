// Package yttvfake is a stand-in for youtube.com as package yttv uses it: TV page, device login and playlists.
package yttvfake

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const (
	RefreshToken = "refresh-geheim"
	UserCode     = "ABC-DEF-GHI"
	accessToken  = "access-geheim"
	pageSize     = 15
)

type Video struct {
	ID, Title string
}

type Fake struct {
	URL string

	mu       sync.Mutex
	lists    map[string][]Video
	tokenErr string
	// failPage answers this page (1-based) of every playlist with 400
	failPage int
}

// New starts the fake; logins are pending until Confirm.
func New(t *testing.T) *Fake {
	f := &Fake{lists: map[string][]Video{}, tokenErr: "authorization_pending"}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	f.URL = srv.URL
	return f
}

func (f *Fake) SetPlaylist(id string, videos []Video) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists[id] = slices.Clone(videos)
}

// Confirm lets logins and token refreshes succeed.
func (f *Fake) Confirm() { f.FailTokens("") }

// FailTokens answers token requests with an OAuth error code.
func (f *Fake) FailTokens(code string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokenErr = code
}

func (f *Fake) FailPage(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failPage = n
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var body map[string]any
	if r.Method == http.MethodPost {
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}
	str := func(k string) string { s, _ := body[k].(string); return s }
	switch r.URL.Path {
	case "/tv":
		_, _ = w.Write([]byte(`<html><script id="base-js" src="/s/tv/base.js" nonce="x"></script></html>`))
	case "/s/tv/base.js":
		_, _ = w.Write([]byte(`var a={clientId:"tv-id",b:"tv-secret"};`))
	case "/o/oauth2/device/code":
		if str("client_id") != "tv-id" {
			reply(w, http.StatusOK, map[string]any{"error": "invalid_client"})
			return
		}
		reply(w, http.StatusOK, map[string]any{"device_code": "dev", "user_code": UserCode, "verification_url": "https://www.google.com/device", "interval": 1, "expires_in": 1800})
	case "/o/oauth2/token":
		switch {
		case str("client_id") != "tv-id" || str("client_secret") != "tv-secret":
			reply(w, http.StatusUnauthorized, map[string]any{"error": "invalid_client"})
		case f.tokenErr != "":
			reply(w, http.StatusOK, map[string]any{"error": f.tokenErr})
		case str("code") == "dev":
			reply(w, http.StatusOK, map[string]any{"access_token": accessToken, "refresh_token": RefreshToken, "expires_in": 65518})
		case str("refresh_token") == RefreshToken:
			reply(w, http.StatusOK, map[string]any{"access_token": accessToken, "expires_in": 65518})
		default:
			reply(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
		}
	case "/youtubei/v1/browse":
		f.browse(w, r, str("browseId"), str("continuation"))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *Fake) browse(w http.ResponseWriter, r *http.Request, browseID string, cont string) {
	id, start := strings.TrimPrefix(browseID, "VL"), 0
	if cont != "" {
		pid, off, _ := strings.Cut(cont, "@")
		id = pid
		start, _ = strconv.Atoi(off)
	}
	list, ok := f.lists[id]
	if !ok || r.Header.Get("Authorization") != "Bearer "+accessToken {
		reply(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": 404, "message": "Requested entity was not found.", "status": "NOT_FOUND",
			"errors": []any{map[string]any{"reason": "notFound"}}}})
		return
	}
	if f.failPage == start/pageSize+1 {
		reply(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": 400, "message": "Precondition check failed.", "status": "FAILED_PRECONDITION"}})
		return
	}
	end := min(start+pageSize, len(list))
	contents := []any{}
	for _, v := range list[start:end] {
		contents = append(contents, map[string]any{"tileRenderer": map[string]any{
			"contentId": v.ID, "contentType": "TILE_CONTENT_TYPE_VIDEO",
			"metadata": map[string]any{"tileMetadataRenderer": map[string]any{"title": map[string]any{"simpleText": v.Title},
				"lines": []any{map[string]any{"lineRenderer": map[string]any{}}}}},
		}})
	}
	inner := map[string]any{"contents": contents}
	if end < len(list) {
		inner["continuations"] = []any{map[string]any{"nextContinuationData": map[string]any{"continuation": id + "@" + strconv.Itoa(end)}}}
	}
	if cont != "" {
		reply(w, http.StatusOK, map[string]any{"continuationContents": map[string]any{"playlistVideoListContinuation": inner}})
		return
	}
	reply(w, http.StatusOK, map[string]any{"contents": map[string]any{"tvBrowseRenderer": map[string]any{"content": map[string]any{
		"tvSurfaceContentRenderer": map[string]any{"content": map[string]any{"twoColumnRenderer": map[string]any{
			"rightColumn": map[string]any{"playlistVideoListRenderer": inner}}}}}}}})
}
