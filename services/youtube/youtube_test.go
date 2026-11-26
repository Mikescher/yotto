package youtube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"yotto/services/httpx"
)

const testKey = "AIzaTEST-SECRET-KEY"

func newTestClient(t *testing.T, h http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(Config{APIKey: testKey, BaseURL: srv.URL + "/youtube/v3/"}, Options{
		Retry: httpx.Backoff{Attempts: 3, Initial: time.Millisecond, Max: 5 * time.Millisecond},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c, srv
}

func checkAuth(t *testing.T, r *http.Request) {
	t.Helper()
	if got := r.Header.Get("X-Goog-Api-Key"); got != testKey {
		t.Errorf("api key header = %q", got)
	}
	if strings.Contains(r.URL.RawQuery, testKey) || r.URL.Query().Has("key") {
		t.Errorf("api key in query: %s", r.URL.RawQuery)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func googleError(w http.ResponseWriter, status int, reason, msg, st string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{
		"code": status, "message": msg, "status": st,
		"errors": []any{map[string]any{"reason": reason, "domain": "youtube.quota", "message": msg}},
	}})
}

func plItem(pos int, id, title string, published bool) map[string]any {
	cd := map[string]any{"videoId": id}
	if published {
		cd["videoPublishedAt"] = "2020-01-02T03:04:05Z"
	}
	sn := map[string]any{
		"publishedAt": "2024-05-06T07:08:09Z", "title": title, "description": "d " + id, "position": pos,
		"resourceId": map[string]any{"kind": "youtube#video", "videoId": id},
	}
	st := "public"
	if published {
		sn["videoOwnerChannelId"] = "UC" + id
		sn["videoOwnerChannelTitle"] = "Channel " + id
	} else {
		st = "privacyStatusUnspecified"
	}
	return map[string]any{"snippet": sn, "contentDetails": cd, "status": map[string]any{"privacyStatus": st}}
}

func TestPlaylistItemsPaging(t *testing.T) {
	pages := map[string]map[string]any{
		"":   {"nextPageToken": "p2", "items": []any{plItem(0, "a", "A", true), plItem(1, "b", "B", true)}},
		"p2": {"nextPageToken": "p3", "items": []any{plItem(2, "c", "Deleted video", false)}},
		"p3": {"items": []any{plItem(3, "d", "D", true)}},
	}
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkAuth(t, r)
		q := r.URL.Query()
		if r.URL.Path != "/youtube/v3/playlistItems" || q.Get("playlistId") != "PL1" || q.Get("maxResults") != "50" ||
			q.Get("part") != "snippet,contentDetails,status" {
			t.Errorf("unexpected request %s", r.URL)
		}
		writeJSON(w, 200, pages[q.Get("pageToken")])
	})

	var sizes []int
	if err := c.PlaylistItemsPages(context.Background(), "PL1", func(p []PlaylistItem) error {
		sizes = append(sizes, len(p))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(sizes) != "[2 1 1]" {
		t.Fatalf("page sizes %v", sizes)
	}

	items, err := c.PlaylistItems(context.Background(), "PL1")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 || c.QuotaUsed() != 6 {
		t.Fatalf("items=%d quota=%d", len(items), c.QuotaUsed())
	}
	a := items[0]
	if a.VideoID != "a" || a.Position != 0 || a.Title != "A" || a.ChannelID != "UCa" || a.ChannelTitle != "Channel a" ||
		a.PrivacyStatus != "public" || a.VideoPublishedAt == nil || !a.VideoPublishedAt.Equal(time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)) ||
		!a.AddedAt.Equal(time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC)) {
		t.Fatalf("item a: %+v", a)
	}
	del := items[2]
	if del.VideoID != "c" || del.Title != "Deleted video" || del.VideoPublishedAt != nil || del.ChannelID != "" || del.Position != 2 {
		t.Fatalf("deleted item: %+v", del)
	}
}

func TestPlaylistItemsRepeatedToken(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"nextPageToken": "same", "items": []any{}})
	})
	if _, err := c.PlaylistItems(context.Background(), "PL1"); err == nil {
		t.Fatal("expected error for a repeated page token")
	}
	if c.QuotaUsed() != 2 {
		t.Fatalf("quota %d", c.QuotaUsed())
	}
}

func TestVideosBatching(t *testing.T) {
	var calls atomic.Int32
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkAuth(t, r)
		calls.Add(1)
		q := r.URL.Query()
		if r.URL.Path != "/youtube/v3/videos" || q.Get("part") != "snippet,contentDetails,status,statistics" {
			t.Errorf("unexpected request %s", r.URL)
		}
		ids := strings.Split(q.Get("id"), ",")
		if len(ids) > 50 {
			t.Errorf("batch of %d ids", len(ids))
		}
		var items []any
		for _, id := range ids {
			if id == "unknown" {
				continue
			}
			stats := map[string]any{"viewCount": "1234", "likeCount": "56"}
			if id == "v0" {
				stats = map[string]any{"viewCount": "7"}
			}
			items = append(items, map[string]any{
				"id":             id,
				"snippet":        map[string]any{"publishedAt": "2021-02-03T04:05:06Z", "title": "T " + id, "channelId": "UCx", "channelTitle": "X"},
				"contentDetails": map[string]any{"duration": "PT1H2M3S"},
				"status":         map[string]any{"privacyStatus": "public"},
				"statistics":     stats,
			})
		}
		writeJSON(w, 200, map[string]any{"items": items})
	})

	ids := []string{"unknown"}
	for i := range 60 {
		ids = append(ids, fmt.Sprintf("v%d", i))
	}
	ids = append(ids, "v0", "")
	vs, err := c.Videos(context.Background(), ids)
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || c.QuotaUsed() != 2 || len(vs) != 60 {
		t.Fatalf("calls=%d quota=%d videos=%d", calls.Load(), c.QuotaUsed(), len(vs))
	}
	var v0, v1 Video
	for _, v := range vs {
		switch v.ID {
		case "v0":
			v0 = v
		case "v1":
			v1 = v
		}
	}
	if v1.Duration != time.Hour+2*time.Minute+3*time.Second || v1.ViewCount == nil || *v1.ViewCount != 1234 ||
		v1.LikeCount == nil || *v1.LikeCount != 56 || v1.Title != "T v1" || !v1.PublishedAt.Equal(time.Date(2021, 2, 3, 4, 5, 6, 0, time.UTC)) {
		t.Fatalf("v1: %+v", v1)
	}
	if v0.ViewCount == nil || *v0.ViewCount != 7 || v0.LikeCount != nil {
		t.Fatalf("v0 counts: %v %v", v0.ViewCount, v0.LikeCount)
	}

	vs, err = c.Videos(context.Background(), nil)
	if err != nil || len(vs) != 0 || calls.Load() != 2 {
		t.Fatalf("empty ids: %v %v calls=%d", vs, err, calls.Load())
	}
}

func TestInvalidKey(t *testing.T) {
	var calls atomic.Int32
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		googleError(w, 400, "keyInvalid", "API key not valid. Please pass a valid API key.", "INVALID_ARGUMENT")
	})
	err := c.Ping(context.Background())
	if err == nil {
		t.Fatal("expected error")
	}
	se, ok := httpx.AsStatus(err)
	if !ok || se.Status != 400 || Reason(err) != "keyInvalid" {
		t.Fatalf("status error: %v %v", se, ok)
	}
	if strings.Contains(err.Error(), testKey) {
		t.Fatalf("key leaked: %s", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls %d", calls.Load())
	}
}

func TestReasonFallbackToStatus(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 403, map[string]any{"error": map[string]any{"code": 403, "message": "disabled", "status": "PERMISSION_DENIED"}})
	})
	if r := Reason(c.Ping(context.Background())); r != "PERMISSION_DENIED" {
		t.Fatalf("reason %q", r)
	}
}

func TestQuotaExceededNotRetried(t *testing.T) {
	for _, status := range []int{403, 429} {
		var calls atomic.Int32
		c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			googleError(w, status, "quotaExceeded", "The request cannot be completed because you have exceeded your quota.", "RESOURCE_EXHAUSTED")
		})
		_, err := c.PlaylistItems(context.Background(), "PL1")
		if Reason(err) != "quotaExceeded" || calls.Load() != 1 {
			t.Fatalf("status %d: reason=%q calls=%d err=%v", status, Reason(err), calls.Load(), err)
		}
	}
}

func TestRetryOn503(t *testing.T) {
	var calls atomic.Int32
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			googleError(w, 503, "backendError", "Backend Error", "UNAVAILABLE")
			return
		}
		writeJSON(w, 200, map[string]any{"items": []any{map[string]any{"id": pingVideoID}}})
	})
	if err := c.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || c.QuotaUsed() != 2 {
		t.Fatalf("calls=%d quota=%d", calls.Load(), c.QuotaUsed())
	}
}

func TestNetworkErrorRedacted(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	base := srv.URL
	srv.Close()
	c, err := New(Config{APIKey: testKey, BaseURL: base}, Options{Retry: httpx.Backoff{Attempts: 2, Initial: time.Millisecond}})
	if err != nil {
		t.Fatal(err)
	}
	err = c.Ping(context.Background())
	if err == nil || strings.Contains(err.Error(), testKey) {
		t.Fatalf("err %v", err)
	}
	if c.QuotaUsed() != 2 {
		t.Fatalf("network error not retried: %d", c.QuotaUsed())
	}
}

func TestNewValidation(t *testing.T) {
	if _, err := New(Config{APIKey: " "}, Options{}); err == nil {
		t.Fatal("empty key accepted")
	}
	if _, err := New(Config{APIKey: "k", BaseURL: "ftp://x"}, Options{}); err == nil {
		t.Fatal("bad base url accepted")
	}
	c, err := New(Config{APIKey: "k"}, Options{})
	if err != nil || c.base != DefaultBaseURL || c.retry.Attempts != 3 || c.http.Timeout != 30*time.Second {
		t.Fatalf("defaults: %v %+v", err, c)
	}
}

func TestCallbackErrorStopsPaging(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"nextPageToken": "next" + r.URL.Query().Get("pageToken"), "items": []any{}})
	})
	stop := errors.New("stop")
	if err := c.PlaylistItemsPages(context.Background(), "PL1", func([]PlaylistItem) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("err %v", err)
	}
	if c.QuotaUsed() != 1 {
		t.Fatalf("quota %d", c.QuotaUsed())
	}
}

func TestParseDuration(t *testing.T) {
	ok := map[string]time.Duration{
		"PT0S":       0,
		"P0D":        0,
		"PT15S":      15 * time.Second,
		"PT4M13S":    4*time.Minute + 13*time.Second,
		"PT1H2M3S":   time.Hour + 2*time.Minute + 3*time.Second,
		"PT2H":       2 * time.Hour,
		"PT10M":      10 * time.Minute,
		"P1DT2H":     26 * time.Hour,
		"P1DT0H0M1S": 24*time.Hour + time.Second,
		"P2W":        14 * 24 * time.Hour,
		"PT1.5S":     1500 * time.Millisecond,
		"PT1M0,25S":  time.Minute + 250*time.Millisecond,
	}
	for in, want := range ok {
		got, err := ParseDuration(in)
		if err != nil || got != want {
			t.Errorf("ParseDuration(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "P", "PT", "1H", "PT1H2", "P1Y", "P1M", "PT1S2M", "PT1D", "P1H", "PT1.5M", "PTT1S", "PT-1S", "PT1H1H", "P1DT"} {
		if _, err := ParseDuration(in); err == nil {
			t.Errorf("ParseDuration(%q) accepted", in)
		}
	}
}

// A 200 without an items list (proxy, captive portal) must never read as an empty playlist.
func TestMissingItemsIsError(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{})
	})
	if items, err := c.PlaylistItems(context.Background(), "PL1"); err == nil {
		t.Fatalf("want error, got %d items", len(items))
	}
	if _, err := c.Videos(context.Background(), []string{"a"}); err == nil {
		t.Fatal("Videos: want error")
	}
	c2, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"items": []any{}})
	})
	if items, err := c2.PlaylistItems(context.Background(), "PL1"); err != nil || len(items) != 0 {
		t.Fatalf("empty playlist: %v %v", items, err)
	}
}

func TestRateLimit403Retried(t *testing.T) {
	var calls atomic.Int32
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			googleError(w, 403, "rateLimitExceeded", "Rate Limit Exceeded", "")
			return
		}
		writeJSON(w, 200, map[string]any{"items": []any{}})
	})
	if _, err := c.PlaylistItems(context.Background(), "PL1"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestReasonFromErrorInfo(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 400, map[string]any{"error": map[string]any{
			"code": 400, "message": "API key not valid. Please pass a valid API key.", "status": "INVALID_ARGUMENT",
			"errors":  []any{map[string]any{"reason": "badRequest", "domain": "global"}},
			"details": []any{map[string]any{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": "API_KEY_INVALID"}},
		}})
	})
	err := c.Ping(context.Background())
	if Reason(err) != "API_KEY_INVALID" {
		t.Fatalf("reason %q (%v)", Reason(err), err)
	}
}

func TestKeyNotSentOnCrossHostRedirect(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Goog-Api-Key") != "" {
			leaked.Store(true)
		}
		writeJSON(w, 200, map[string]any{"items": []any{}})
	}))
	t.Cleanup(other.Close)
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound)
	})
	if err := c.Ping(context.Background()); err == nil {
		t.Fatal("cross-host redirect must fail")
	}
	if leaked.Load() {
		t.Fatal("api key sent to the redirect target")
	}
}

func TestParseDurationOverflow(t *testing.T) {
	for _, s := range []string{"PT9223372036.9S", "P7000000WT9000000000000S", "PT4611686018427387904S"} {
		if d, err := ParseDuration(s); err == nil {
			t.Errorf("ParseDuration(%q) = %v, want error", s, d)
		}
	}
}
