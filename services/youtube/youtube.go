// Package youtube is a client for the YouTube Data API v3, authenticated with an API key.
package youtube

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"

	"yotto"
	"yotto/services/httpx"
)

const DefaultBaseURL = "https://www.googleapis.com/youtube/v3"

const (
	pageSize = 50
	maxPages = 2000
	// "Me at the zoo", the first YouTube video; used as a stable target for Ping.
	pingVideoID = "jNQXAC9IVRw"

	maxBodyBytes      = 16 << 20
	maxErrorBodyBytes = 1 << 20
)

type Config struct {
	APIKey string
	// "" = DefaultBaseURL
	BaseURL string
}

type Options struct {
	// nil = client with a 30s timeout
	HTTPClient *http.Client
	// Attempts == 0 = {Attempts: 3, Initial: 2s, Max: 20s}
	Retry httpx.Backoff
}

type Client struct {
	key   string
	base  string
	http  *http.Client
	retry httpx.Backoff
	quota atomic.Int64
}

func New(cfg Config, o Options) (*Client, error) {
	key := strings.TrimSpace(cfg.APIKey)
	if key == "" {
		return nil, exerr.New(yotto.ErrValidation, "Es ist kein YouTube-API-Key hinterlegt.").Build()
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = DefaultBaseURL
	}
	if u, err := url.Parse(base); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, exerr.New(yotto.ErrValidation, "Die Basis-URL der YouTube-API ist ungültig.").Build()
	}
	hc := o.HTTPClient
	if hc == nil {
		hc = httpx.NewClient(30 * time.Second)
	}
	hc = httpx.WithoutCrossHostRedirects(hc)
	retry := o.Retry
	if retry.Attempts == 0 {
		retry.Attempts, retry.Initial, retry.Max = 3, 2*time.Second, 20*time.Second
	}
	return &Client{key: key, base: base, http: hc, retry: retry}, nil
}

// QuotaUsed is the number of quota units spent by this client: 1 per list request sent, retries included.
func (c *Client) QuotaUsed() int64 {
	return c.quota.Load()
}

// Reason is the API's error reason ("quotaExceeded", "keyInvalid", …) of a failed call, "" if there is none.
func Reason(err error) string {
	if se, ok := httpx.AsStatus(err); ok {
		return se.Reason
	}
	return ""
}

type PlaylistItem struct {
	VideoID     string
	Position    int
	Title       string
	Description string
	// ChannelID/ChannelTitle are the video owner's (videoOwnerChannelId), not the playlist owner's.
	ChannelID    string
	ChannelTitle string
	// AddedAt is when the video was added to the playlist.
	AddedAt time.Time
	// nil for deleted and private videos
	VideoPublishedAt *time.Time
	PrivacyStatus    string
}

type Video struct {
	ID           string
	Title        string
	Description  string
	ChannelID    string
	ChannelTitle string
	PublishedAt  time.Time
	// 0 for live streams and premieres that have not ended (API value P0D)
	Duration      time.Duration
	PrivacyStatus string
	// nil if hidden by the owner
	ViewCount *int64
	LikeCount *int64
}

type apiPlaylistItems struct {
	NextPageToken string `json:"nextPageToken"`
	// Items is nil when the response has none at all (not even []): not an API response, never an empty playlist.
	Items []struct {
		Snippet struct {
			PublishedAt            string `json:"publishedAt"`
			Title                  string `json:"title"`
			Description            string `json:"description"`
			Position               int    `json:"position"`
			VideoOwnerChannelID    string `json:"videoOwnerChannelId"`
			VideoOwnerChannelTitle string `json:"videoOwnerChannelTitle"`
			ResourceID             struct {
				VideoID string `json:"videoId"`
			} `json:"resourceId"`
		} `json:"snippet"`
		ContentDetails struct {
			VideoID          string `json:"videoId"`
			VideoPublishedAt string `json:"videoPublishedAt"`
		} `json:"contentDetails"`
		Status struct {
			PrivacyStatus string `json:"privacyStatus"`
		} `json:"status"`
	} `json:"items"`
}

type apiVideos struct {
	Items []struct {
		ID      string `json:"id"`
		Snippet struct {
			PublishedAt  string `json:"publishedAt"`
			ChannelID    string `json:"channelId"`
			Title        string `json:"title"`
			Description  string `json:"description"`
			ChannelTitle string `json:"channelTitle"`
		} `json:"snippet"`
		ContentDetails struct {
			Duration string `json:"duration"`
		} `json:"contentDetails"`
		Status struct {
			PrivacyStatus string `json:"privacyStatus"`
		} `json:"status"`
		Statistics struct {
			ViewCount *string `json:"viewCount"`
			LikeCount *string `json:"likeCount"`
		} `json:"statistics"`
	} `json:"items"`
}

type apiError struct {
	Error struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
		Errors  []struct {
			Reason string `json:"reason"`
		} `json:"errors"`
		// ErrorInfo of newer responses: errors[].reason is then often just "badRequest", the detail says API_KEY_INVALID
		Details []struct {
			Type   string `json:"@type"`
			Reason string `json:"reason"`
		} `json:"details"`
	} `json:"error"`
}

func (ae apiError) reason() string {
	reason := ""
	if len(ae.Error.Errors) > 0 {
		reason = ae.Error.Errors[0].Reason
	}
	if reason == "" || reason == "badRequest" || reason == "forbidden" {
		for _, d := range ae.Error.Details {
			if d.Reason != "" && strings.HasSuffix(d.Type, "google.rpc.ErrorInfo") {
				return d.Reason
			}
		}
	}
	if reason == "" {
		reason = ae.Error.Status
	}
	return reason
}

func errNoItems() error {
	return exerr.New(yotto.ErrExternal, "YouTube API response has no items list").Build()
}

// PlaylistItemsPages calls fn with each page (up to 50 items) of the playlist, in playlist order.
// An error from fn stops the paging and is returned as is. The pages form the playlist only if the result is nil:
// a later page may still fail, so nothing may be concluded (e.g. deletions) from the pages seen before.
func (c *Client) PlaylistItemsPages(ctx context.Context, playlistID string, fn func(page []PlaylistItem) error) error {
	if strings.TrimSpace(playlistID) == "" {
		return exerr.New(yotto.ErrValidation, "Es ist keine Playlist-ID angegeben.").Build()
	}
	seen := map[string]bool{}
	token := ""
	for page := 1; ; page++ {
		if page > maxPages {
			return exerr.New(yotto.ErrExternal, "playlist has too many pages").Str("playlist", playlistID).Int("pages", maxPages).Build()
		}
		q := url.Values{}
		q.Set("part", "snippet,contentDetails,status")
		q.Set("playlistId", playlistID)
		q.Set("maxResults", strconv.Itoa(pageSize))
		if token != "" {
			q.Set("pageToken", token)
		}
		var res apiPlaylistItems
		if err := c.get(ctx, "playlistItems", q, &res); err != nil {
			return exerr.Wrap(err, "failed to list playlist items").WithType(yotto.ErrExternal).Str("playlist", playlistID).Int("page", page).Build()
		}
		if res.Items == nil {
			return exerr.Wrap(errNoItems(), "failed to list playlist items").Str("playlist", playlistID).Int("page", page).Build()
		}
		items := make([]PlaylistItem, 0, len(res.Items))
		for _, it := range res.Items {
			vid := it.ContentDetails.VideoID
			if vid == "" {
				vid = it.Snippet.ResourceID.VideoID
			}
			items = append(items, PlaylistItem{
				VideoID:          vid,
				Position:         it.Snippet.Position,
				Title:            it.Snippet.Title,
				Description:      it.Snippet.Description,
				ChannelID:        it.Snippet.VideoOwnerChannelID,
				ChannelTitle:     it.Snippet.VideoOwnerChannelTitle,
				AddedAt:          parseTime(it.Snippet.PublishedAt),
				VideoPublishedAt: parseTimePtr(it.ContentDetails.VideoPublishedAt),
				PrivacyStatus:    it.Status.PrivacyStatus,
			})
		}
		if err := fn(items); err != nil {
			return err
		}
		if res.NextPageToken == "" {
			return nil
		}
		if seen[res.NextPageToken] {
			return exerr.New(yotto.ErrExternal, "playlist paging repeats a page token").Str("playlist", playlistID).Int("page", page).Build()
		}
		seen[res.NextPageToken] = true
		token = res.NextPageToken
	}
}

func (c *Client) PlaylistItems(ctx context.Context, playlistID string) ([]PlaylistItem, error) {
	var all []PlaylistItem
	err := c.PlaylistItemsPages(ctx, playlistID, func(page []PlaylistItem) error {
		all = append(all, page...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return all, nil
}

// Videos fetches the given videos in batches of 50 (1 quota unit each). Unknown, deleted and private videos are
// absent from the result; duplicate and empty ids are dropped.
func (c *Client) Videos(ctx context.Context, ids []string) ([]Video, error) {
	uniq := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			uniq = append(uniq, id)
		}
	}
	var out []Video
	for start := 0; start < len(uniq); start += pageSize {
		batch := uniq[start:min(start+pageSize, len(uniq))]
		q := url.Values{}
		q.Set("part", "snippet,contentDetails,status,statistics")
		q.Set("id", strings.Join(batch, ","))
		var res apiVideos
		if err := c.get(ctx, "videos", q, &res); err != nil {
			return nil, exerr.Wrap(err, "failed to list videos").WithType(yotto.ErrExternal).Int("ids", len(batch)).Build()
		}
		if res.Items == nil {
			return nil, exerr.Wrap(errNoItems(), "failed to list videos").Int("ids", len(batch)).Build()
		}
		for _, it := range res.Items {
			d, _ := ParseDuration(it.ContentDetails.Duration)
			out = append(out, Video{
				ID:            it.ID,
				Title:         it.Snippet.Title,
				Description:   it.Snippet.Description,
				ChannelID:     it.Snippet.ChannelID,
				ChannelTitle:  it.Snippet.ChannelTitle,
				PublishedAt:   parseTime(it.Snippet.PublishedAt),
				Duration:      d,
				PrivacyStatus: it.Status.PrivacyStatus,
				ViewCount:     parseCount(it.Statistics.ViewCount),
				LikeCount:     parseCount(it.Statistics.LikeCount),
			})
		}
	}
	return out, nil
}

// Ping checks key and API access for exactly 1 quota unit.
func (c *Client) Ping(ctx context.Context) error {
	q := url.Values{}
	q.Set("part", "id")
	q.Set("id", pingVideoID)
	var res struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := c.get(ctx, "videos", q, &res); err != nil {
		return exerr.Wrap(err, "YouTube API connection test failed").WithType(yotto.ErrExternal).Build()
	}
	return nil
}

func (c *Client) get(ctx context.Context, endpoint string, q url.Values, out any) error {
	u := c.base + "/" + endpoint + "?" + q.Encode()
	var body []byte
	var final error
	err := c.retry.Do(ctx, func(ctx context.Context) error {
		b, err := c.once(ctx, u)
		if err != nil {
			switch Reason(err) {
			case "quotaExceeded", "dailyLimitExceeded", "RESOURCE_EXHAUSTED":
				// may come as 429, which httpx would retry; spending more quota cannot help
				final = err
				return nil
			}
			return err
		}
		body = b
		return nil
	})
	if final != nil {
		return final
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return exerr.Wrap(err, "invalid JSON response from YouTube API").WithType(yotto.ErrExternal).Str("endpoint", endpoint).Build()
	}
	return nil
}

func (c *Client) once(ctx context.Context, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	// header, not the key query parameter: http.Client errors print the URL
	req.Header.Set("X-Goog-Api-Key", c.key)
	req.Header.Set("Accept", "application/json")

	c.quota.Add(1)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, httpx.RedactError(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		reason, msg := "", ""
		var ae apiError
		if json.Unmarshal(raw, &ae) == nil && (ae.Error.Message != "" || ae.Error.Status != "" || len(ae.Error.Errors) > 0) {
			msg = ae.Error.Message
			reason = ae.reason()
		} else {
			msg = string(raw)
		}
		se := httpx.NewStatusError(resp, reason, strings.ReplaceAll(msg, c.key, "***"))
		// Google sends per-minute limits as 403 as well; only the daily quota is final
		se.Temporary = reason == "rateLimitExceeded" || reason == "userRateLimitExceeded"
		return nil, se
	}

	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, httpx.RedactError(err)
	}
	return b, nil
}

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func parseTimePtr(s string) *time.Time {
	if s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil
	}
	return &t
}

func parseCount(s *string) *int64 {
	if s == nil {
		return nil
	}
	n, err := strconv.ParseInt(*s, 10, 64)
	if err != nil {
		return nil
	}
	return &n
}
