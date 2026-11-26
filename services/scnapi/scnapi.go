// Package scnapi sends SimpleCloudNotifier messages with the request format and error types of goext/scn,
// but with a configurable server URL and http.Client (goext/scn hard-codes both).
package scnapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"yotto"
	"yotto/services/httpx"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/scn"
)

const DefaultServerURL = "https://simplecloudnotifier.de/"

type Message struct {
	Title   string
	Content string
	// Channel "" = the key's default channel on the server
	Channel    string
	SenderName string
	Priority   *int
	// MessageID makes retries idempotent: the server drops a second message with the same id.
	MessageID string
	Time      *time.Time
}

type Client struct {
	Key       string
	ServerURL string
	HTTP      *http.Client
}

func New(key string, serverURL string, hc *http.Client) (*Client, error) {
	if strings.TrimSpace(key) == "" {
		return nil, exerr.New(yotto.ErrValidation, "SCN: Key fehlt.").Build()
	}
	if serverURL == "" {
		serverURL = DefaultServerURL
	}
	if u, err := url.Parse(serverURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, exerr.New(yotto.ErrValidation, "SCN: Server-URL muss mit http:// oder https:// beginnen.").Build()
	}
	if hc == nil {
		hc = httpx.NewClient(15 * time.Second)
	}
	// the key is in the body, which a 307/308 would re-send to another host
	return &Client{Key: key, ServerURL: serverURL, HTTP: httpx.WithoutCrossHostRedirects(hc)}, nil
}

// Send posts one message. Errors carry an *httpx.StatusError for HTTP failures; the exerr type is one of goext/scn's
// (ErrAuthFailed 401, ErrQuota 403, ErrBadRequest 400, ErrInternalServerErr 500, ErrOther) or yotto.ErrExternal for
// network errors.
func (c *Client) Send(ctx context.Context, m Message) (scn.MessageResponse, error) {
	body := map[string]any{"key": c.Key, "title": m.Title}
	if m.Channel != "" {
		body["channel"] = m.Channel
	}
	if m.Content != "" {
		body["content"] = m.Content
	}
	if m.SenderName != "" {
		body["sender_name"] = m.SenderName
	}
	if m.Priority != nil {
		body["priority"] = *m.Priority
	}
	if m.Time != nil {
		body["timestamp"] = m.Time.Unix()
	}
	if m.MessageID != "" {
		body["msg_id"] = m.MessageID
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return scn.MessageResponse{}, exerr.Wrap(err, "failed to encode scn message").Build()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.ServerURL, bytes.NewReader(raw))
	if err != nil {
		return scn.MessageResponse{}, exerr.Wrap(err, "failed to create scn request").WithType(yotto.ErrValidation).Build()
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return scn.MessageResponse{}, exerr.Wrap(httpx.RedactError(err), "scn request failed").WithType(yotto.ErrExternal).Build()
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		var mr scn.MessageResponse
		if err := json.Unmarshal(data, &mr); err != nil {
			return mr, exerr.Wrap(err, "invalid scn response").WithType(yotto.ErrExternal).Build()
		}
		return mr, nil
	}

	msg := ""
	var er scn.MessageErrResponse
	if json.Unmarshal(data, &er) == nil {
		msg = er.Message
	}
	se := httpx.NewStatusError(resp, "", msg)
	typ := scn.ErrOther
	switch resp.StatusCode {
	case http.StatusBadRequest:
		typ = scn.ErrBadRequest
	case http.StatusUnauthorized:
		typ = scn.ErrAuthFailed
	case http.StatusForbidden:
		typ = scn.ErrQuota
	case http.StatusInternalServerError:
		typ = scn.ErrInternalServerErr
	}
	return scn.MessageResponse{}, exerr.Wrap(se, "scn send failed").WithType(typ).Build()
}
