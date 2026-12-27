// Package yttv reads playlists of a signed-in YouTube account through InnerTube, YouTube's internal API, as the TV
// app does. It reaches what the Data API never returns: Watch Later (WL). The interface is undocumented; only the TV
// client accepts these OAuth tokens. Deleted and private videos are left out of the lists.
package yttv

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"yotto"
	"yotto/services/httpx"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"github.com/google/uuid"
)

const (
	DefaultBaseURL = "https://www.youtube.com"
	// WatchLater is the id of the "Watch Later" playlist of the signed-in account.
	WatchLater = "WL"

	clientName    = "TVHTML5"
	clientVersion = "7.20260707.07.00"
	userAgent     = "Mozilla/5.0 (ChromiumStylePlatform) Cobalt/Version"
	scope         = "http://gdata.youtube.com https://www.googleapis.com/auth/youtube-paid-content"

	// a page has 15 entries, a playlist at most 5000
	maxPages     = 1000
	pageDelay    = 200 * time.Millisecond
	maxBodyBytes = 32 << 20
)

var (
	// ErrPending: the user has not entered the code yet.
	ErrPending = errors.New("authorization pending")
	// ErrSlowDown: like ErrPending, but poll less often.
	ErrSlowDown = errors.New("slow down")
)

var (
	rexScript   = regexp.MustCompile(`<script\s+id="base-js"\s+src="([^"]+)"`)
	rexIdentity = regexp.MustCompile(`clientId:"([^"]+)",[^"]*?:"([^"]+)"`)
)

type Options struct {
	// "" = DefaultBaseURL
	BaseURL string
	// nil = client with a 30s timeout
	HTTPClient *http.Client
	// Attempts == 0 = {Attempts: 3, Initial: 2s, Max: 20s}
	Retry httpx.Backoff
}

type Client struct {
	base  string
	http  *http.Client
	retry httpx.Backoff
}

func New(o Options) *Client {
	c := &Client{base: strings.TrimRight(o.BaseURL, "/"), http: o.HTTPClient, retry: o.Retry}
	if c.base == "" {
		c.base = DefaultBaseURL
	}
	if c.http == nil {
		c.http = httpx.NewClient(30 * time.Second)
	}
	c.http = httpx.WithoutCrossHostRedirects(c.http)
	if c.retry.Attempts == 0 {
		c.retry = httpx.Backoff{Attempts: 3, Initial: 2 * time.Second, Max: 20 * time.Second}
	}
	return c
}

// Identity is the OAuth client of the TV app. A refresh token only works with the identity it was issued to.
type Identity struct {
	ClientID     string
	ClientSecret string
}

// Identity reads the OAuth client from the script of youtube.com/tv.
func (c *Client) Identity(ctx context.Context) (Identity, error) {
	page, err := c.do(ctx, http.MethodGet, c.base+"/tv", nil, "")
	if err != nil {
		return Identity{}, exerr.Wrap(err, "failed to load the YouTube TV page").WithType(yotto.ErrExternal).Build()
	}
	m := rexScript.FindSubmatch(page)
	if m == nil {
		return Identity{}, errStructure("YouTube TV page without script")
	}
	base, err := url.Parse(c.base + "/")
	if err != nil {
		return Identity{}, exerr.Wrap(err, "invalid base url").WithType(yotto.ErrConfig).Build()
	}
	src, err := base.Parse(string(m[1]))
	if err != nil {
		return Identity{}, errStructure("invalid script url on the YouTube TV page")
	}
	script, err := c.do(ctx, http.MethodGet, src.String(), nil, "")
	if err != nil {
		return Identity{}, exerr.Wrap(err, "failed to load the YouTube TV script").WithType(yotto.ErrExternal).Build()
	}
	id := rexIdentity.FindSubmatch(script)
	if id == nil {
		return Identity{}, errStructure("no OAuth client in the YouTube TV script")
	}
	return Identity{ClientID: string(id[1]), ClientSecret: string(id[2])}, nil
}

// DeviceCode is a started login: the user enters UserCode at URL while the caller polls RefreshToken.
type DeviceCode struct {
	Code      string
	UserCode  string
	URL       string
	Interval  time.Duration
	ExpiresIn time.Duration
}

func (c *Client) RequestCode(ctx context.Context, id Identity) (DeviceCode, error) {
	var res struct {
		DeviceCode      string `json:"device_code"`
		UserCode        string `json:"user_code"`
		VerificationURL string `json:"verification_url"`
		Interval        int    `json:"interval"`
		ExpiresIn       int    `json:"expires_in"`
	}
	err := c.post(ctx, "/o/oauth2/device/code", map[string]any{
		"client_id": id.ClientID, "scope": scope, "device_id": uuid.NewString(), "device_model": "ytlr::",
	}, "", &res)
	if err != nil {
		return DeviceCode{}, exerr.Wrap(err, "failed to request a device code").WithType(yotto.ErrExternal).Build()
	}
	if res.DeviceCode == "" || res.UserCode == "" || res.ExpiresIn <= 0 || !strings.HasPrefix(res.VerificationURL, "https://") {
		return DeviceCode{}, errStructure("incomplete device code response")
	}
	return DeviceCode{Code: res.DeviceCode, UserCode: res.UserCode, URL: res.VerificationURL,
		Interval: time.Duration(max(res.Interval, 1)) * time.Second, ExpiresIn: time.Duration(res.ExpiresIn) * time.Second}, nil
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
}

// RefreshToken exchanges a device code; ErrPending or ErrSlowDown until the user has confirmed it.
func (c *Client) RefreshToken(ctx context.Context, id Identity, deviceCode string) (string, error) {
	res, err := c.token(ctx, map[string]any{
		"client_id": id.ClientID, "client_secret": id.ClientSecret, "code": deviceCode, "grant_type": "http://oauth.net/grant_type/device/1.0",
	})
	if se, ok := httpx.AsStatus(err); ok {
		switch se.Reason {
		case "authorization_pending":
			return "", ErrPending
		case "slow_down":
			return "", ErrSlowDown
		}
	}
	if err != nil {
		return "", exerr.Wrap(err, "failed to get a refresh token").WithType(yotto.ErrExternal).Build()
	}
	if res.RefreshToken == "" {
		return "", errStructure("token response without refresh token")
	}
	return res.RefreshToken, nil
}

func (c *Client) accessToken(ctx context.Context, id Identity, refreshToken string) (string, error) {
	res, err := c.token(ctx, map[string]any{
		"client_id": id.ClientID, "client_secret": id.ClientSecret, "refresh_token": refreshToken, "grant_type": "refresh_token",
	})
	if err != nil {
		return "", exerr.Wrap(err, "failed to refresh the access token").WithType(yotto.ErrExternal).Build()
	}
	if res.AccessToken == "" {
		return "", errStructure("token response without access token")
	}
	return res.AccessToken, nil
}

func (c *Client) token(ctx context.Context, body map[string]any) (tokenResponse, error) {
	var res tokenResponse
	err := c.post(ctx, "/o/oauth2/token", body, "", &res)
	return res, err
}

// Account reads playlists as a signed-in user.
type Account struct {
	c       *Client
	id      Identity
	refresh string
	access  string
}

func (c *Client) Account(id Identity, refreshToken string) *Account {
	return &Account{c: c, id: id, refresh: refreshToken}
}

type Item struct {
	VideoID string
	// Title may be translated to English.
	Title string
}

type page struct {
	items []Item
	next  string
}

// Check signs in and reads the first page of Watch Later.
func (a *Account) Check(ctx context.Context) error {
	_, err := a.browse(ctx, map[string]any{"browseId": "VL" + WatchLater}, true)
	return err
}

// Playlist lists all videos of a playlist in order. A page that fails or looks unfamiliar is an error, never a
// shorter list.
func (a *Account) Playlist(ctx context.Context, playlistID string) ([]Item, error) {
	var res []Item
	body := map[string]any{"browseId": "VL" + playlistID}
	seen := map[string]bool{}
	for n := 1; ; n++ {
		if n > maxPages {
			return nil, exerr.New(yotto.ErrExternal, "playlist has too many pages").Str("playlist", playlistID).Int("pages", maxPages).Build()
		}
		p, err := a.browse(ctx, body, n == 1)
		if err != nil {
			return nil, exerr.Wrap(err, "failed to list playlist").WithType(yotto.ErrExternal).Str("playlist", playlistID).Int("page", n).Build()
		}
		res = append(res, p.items...)
		if p.next == "" {
			return res, nil
		}
		if seen[p.next] {
			return nil, exerr.New(yotto.ErrExternal, "playlist paging repeats a page token").Str("playlist", playlistID).Int("page", n).Build()
		}
		seen[p.next] = true
		body = map[string]any{"continuation": p.next}
		select {
		case <-ctx.Done():
			return nil, exerr.Wrap(ctx.Err(), "listing cancelled").WithType(yotto.ErrExternal).Build()
		case <-time.After(pageDelay):
		}
	}
}

func (a *Account) browse(ctx context.Context, body map[string]any, first bool) (page, error) {
	if a.access == "" {
		t, err := a.c.accessToken(ctx, a.id, a.refresh)
		if err != nil {
			return page{}, err
		}
		a.access = t
	}
	body["context"] = map[string]any{"client": map[string]any{"clientName": clientName, "clientVersion": clientVersion, "hl": "en"}}
	var doc map[string]any
	if err := a.c.post(ctx, "/youtubei/v1/browse?prettyPrint=false", body, a.access, &doc); err != nil {
		return page{}, err
	}
	if first && len(find(doc, "playlistVideoListRenderer")) == 0 {
		return page{}, errStructure("response without a video list")
	}
	var p page
	for _, v := range find(doc, "tileRenderer") {
		t, _ := v.(map[string]any)
		if typ, _ := t["contentType"].(string); typ != "TILE_CONTENT_TYPE_VIDEO" {
			continue
		}
		id, _ := t["contentId"].(string)
		title := ""
		if m := find(t["metadata"], "title"); len(m) > 0 {
			title = text(m[0])
		}
		if id == "" || title == "" {
			return page{}, errStructure("video entry without id or title")
		}
		p.items = append(p.items, Item{VideoID: id, Title: title})
	}
	if c := find(doc, "nextContinuationData"); len(c) > 0 {
		m, _ := c[0].(map[string]any)
		if p.next, _ = m["continuation"].(string); p.next == "" {
			return page{}, errStructure("continuation without token")
		}
	}
	if !first && len(p.items) == 0 {
		return page{}, errStructure("continuation page without videos")
	}
	return p, nil
}

// find returns the values of all keys named key below v. Lists keep their order; it does not look inside a match.
func find(v any, key string) []any {
	var res []any
	switch x := v.(type) {
	case map[string]any:
		if m, ok := x[key]; ok {
			return []any{m}
		}
		for _, c := range x {
			res = append(res, find(c, key)...)
		}
	case []any:
		for _, c := range x {
			res = append(res, find(c, key)...)
		}
	}
	return res
}

func text(v any) string {
	m, _ := v.(map[string]any)
	if s, ok := m["simpleText"].(string); ok {
		return s
	}
	runs, _ := m["runs"].([]any)
	var sb strings.Builder
	for _, r := range runs {
		rm, _ := r.(map[string]any)
		s, _ := rm["text"].(string)
		sb.WriteString(s)
	}
	return sb.String()
}

func errStructure(msg string) error {
	return exerr.New(yotto.ErrExternal, "unexpected YouTube response: "+msg).Build()
}

func (c *Client) post(ctx context.Context, path string, body map[string]any, bearer string, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return exerr.Wrap(err, "failed to encode request").Build()
	}
	var res []byte
	err = c.retry.Do(ctx, func(ctx context.Context) error {
		res, err = c.do(ctx, http.MethodPost, c.base+path, raw, bearer)
		return err
	})
	if err != nil {
		return err
	}
	if err := json.Unmarshal(res, out); err != nil {
		return exerr.Wrap(err, "invalid JSON response from YouTube").WithType(yotto.ErrExternal).Build()
	}
	return nil
}

func (c *Client) do(ctx context.Context, method string, u string, body []byte, bearer string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return nil, exerr.Wrap(err, "invalid request").Build()
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept-Language", "en-US")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, httpx.RedactError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, httpx.RedactError(err)
	}
	if len(raw) > maxBodyBytes {
		return nil, errStructure(fmt.Sprintf("more than %d bytes", maxBodyBytes))
	}
	reason, msg := apiError(raw)
	// the OAuth endpoints report errors with status 200 as well
	if reason != "" || resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, httpx.NewStatusError(resp, reason, msg)
	}
	return raw, nil
}

// apiError reads both error formats: OAuth {"error":"invalid_grant"} (or error_code) and InnerTube
// {"error":{"message":…,"status":…,"errors":[{"reason":…}]}}.
func apiError(raw []byte) (string, string) {
	var res struct {
		Error       json.RawMessage `json:"error"`
		ErrorCode   string          `json:"error_code"`
		Description string          `json:"error_description"`
	}
	if json.Unmarshal(raw, &res) != nil {
		return "", ""
	}
	if len(res.Error) == 0 {
		return res.ErrorCode, res.Description
	}
	var code string
	if json.Unmarshal(res.Error, &code) == nil {
		return code, res.Description
	}
	var api struct {
		Message string `json:"message"`
		Status  string `json:"status"`
		Errors  []struct {
			Reason string `json:"reason"`
		} `json:"errors"`
	}
	if json.Unmarshal(res.Error, &api) != nil {
		return "unknown", ""
	}
	reason := api.Status
	if len(api.Errors) > 0 && api.Errors[0].Reason != "" {
		reason = api.Errors[0].Reason
	}
	if reason == "" {
		reason = "unknown"
	}
	return reason, api.Message
}
