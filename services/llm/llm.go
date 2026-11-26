// Package llm is a client for OpenAI-compatible Chat Completions APIs.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"

	"yotto"
	"yotto/services/httpx"
)

const DefaultBaseURL = "https://api.openai.com/v1"

const (
	maxBodyBytes      = 8 << 20
	maxErrorBodyBytes = 1 << 20
	snippetRunes      = 120
)

type Config struct {
	APIKey string
	Model  string
	// "" = DefaultBaseURL
	BaseURL string
}

type Options struct {
	// nil = client with a 120s timeout
	HTTPClient *http.Client
	// Attempts == 0 = {Attempts: 3, Initial: 2s, Max: 30s}
	Retry httpx.Backoff
}

type Client struct {
	key   string
	model string
	base  string
	http  *http.Client
	retry httpx.Backoff
}

func New(cfg Config, o Options) (*Client, error) {
	key := strings.TrimSpace(cfg.APIKey)
	if key == "" {
		return nil, exerr.New(yotto.ErrValidation, "Es ist kein API-Key für das Sprachmodell hinterlegt.").Build()
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		return nil, exerr.New(yotto.ErrValidation, "Es ist kein Modell für das Sprachmodell angegeben.").Build()
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = DefaultBaseURL
	}
	if u, err := url.Parse(base); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, exerr.New(yotto.ErrValidation, "Die Basis-URL des Sprachmodells ist ungültig.").Build()
	}
	hc := o.HTTPClient
	if hc == nil {
		hc = httpx.NewClient(120 * time.Second)
	}
	retry := o.Retry
	if retry.Attempts == 0 {
		retry.Attempts, retry.Initial, retry.Max = 3, 2*time.Second, 30*time.Second
	}
	return &Client{key: key, model: model, base: base, http: hc, retry: retry}, nil
}

// Reason is the API's error code ("invalid_api_key", "insufficient_quota", …) of a failed call, "" if there is none.
func Reason(err error) string {
	if se, ok := httpx.AsStatus(err); ok {
		return se.Reason
	}
	return ""
}

// Schema is a JSON schema for structured output. Strict mode requires every property to be listed in
// "required" and "additionalProperties": false on every object.
type Schema struct {
	Name   string
	Schema map[string]any
}

type Request struct {
	System string
	User   string
	// nil = plain text answer
	Schema *Schema
	// 0 = not sent. Reasoning models count reasoning tokens against it.
	MaxTokens int
	// nil = not sent; some models reject any value other than the default
	Temperature *float64
}

type Response struct {
	Content          string
	Model            string
	PromptTokens     int
	CompletionTokens int
	// "stop", "length" (MaxTokens reached), "content_filter", …
	FinishReason string
	// set when the model declined to answer; Content is empty then
	Refusal string
}

type apiMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type apiJSONSchema struct {
	Name   string         `json:"name"`
	Strict bool           `json:"strict"`
	Schema map[string]any `json:"schema"`
}

type apiResponseFormat struct {
	Type       string         `json:"type"`
	JSONSchema *apiJSONSchema `json:"json_schema,omitempty"`
}

type apiRequest struct {
	Model               string             `json:"model"`
	Messages            []apiMessage       `json:"messages"`
	ResponseFormat      *apiResponseFormat `json:"response_format,omitempty"`
	MaxCompletionTokens int                `json:"max_completion_tokens,omitempty"`
	Temperature         *float64           `json:"temperature,omitempty"`
}

type apiResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content *string `json:"content"`
			Refusal *string `json:"refusal"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

type apiError struct {
	Error struct {
		Message string          `json:"message"`
		Type    string          `json:"type"`
		Code    json.RawMessage `json:"code"`
	} `json:"error"`
}

// Complete sends one chat completion. A refusal is not an error: it is returned in Response.Refusal.
func (c *Client) Complete(ctx context.Context, req Request) (Response, error) {
	body := apiRequest{Model: c.model, MaxCompletionTokens: max(req.MaxTokens, 0), Temperature: req.Temperature}
	if req.System != "" {
		body.Messages = append(body.Messages, apiMessage{Role: "system", Content: req.System})
	}
	body.Messages = append(body.Messages, apiMessage{Role: "user", Content: req.User})
	if req.Schema != nil {
		body.ResponseFormat = &apiResponseFormat{Type: "json_schema", JSONSchema: &apiJSONSchema{Name: req.Schema.Name, Strict: true, Schema: req.Schema.Schema}}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return Response{}, exerr.Wrap(err, "failed to encode chat completion request").WithType(yotto.ErrInternal).Build()
	}

	var raw []byte
	var final error
	err = c.retry.Do(ctx, func(ctx context.Context) error {
		b, err := c.once(ctx, payload)
		if err != nil {
			if Reason(err) == "insufficient_quota" {
				// a 429 that httpx would retry, but the account is out of credit
				final = err
				return nil
			}
			return err
		}
		raw = b
		return nil
	})
	if final != nil {
		err = final
	}
	if err != nil {
		return Response{}, exerr.Wrap(err, "chat completion failed").WithType(yotto.ErrExternal).Str("model", c.model).Build()
	}

	var res apiResponse
	if err := json.Unmarshal(raw, &res); err != nil {
		return Response{}, exerr.Wrap(err, "invalid JSON response from chat completion API").WithType(yotto.ErrExternal).Str("model", c.model).Str("body", httpx.Shorten(string(raw), snippetRunes)).Build()
	}
	if len(res.Choices) == 0 {
		return Response{}, exerr.New(yotto.ErrExternal, "chat completion response has no choices").Str("model", c.model).Build()
	}
	ch := res.Choices[0]
	out := Response{
		Model:            res.Model,
		PromptTokens:     res.Usage.PromptTokens,
		CompletionTokens: res.Usage.CompletionTokens,
		FinishReason:     ch.FinishReason,
	}
	if ch.Message.Content != nil {
		out.Content = *ch.Message.Content
	}
	if ch.Message.Refusal != nil {
		out.Refusal = *ch.Message.Refusal
	}
	return out, nil
}

// CompleteJSON runs a structured-output request (req.Schema is required) and decodes the answer into T.
func CompleteJSON[T any](ctx context.Context, c *Client, req Request) (T, Response, error) {
	var zero T
	if req.Schema == nil {
		return zero, Response{}, exerr.New(yotto.ErrInternal, "CompleteJSON needs a schema").Build()
	}
	res, err := c.Complete(ctx, req)
	if err != nil {
		return zero, res, err
	}
	if res.Refusal != "" {
		return zero, res, exerr.New(yotto.ErrExternal, "model refused to answer").Str("model", c.model).Str("refusal", httpx.Shorten(res.Refusal, snippetRunes)).Build()
	}
	var v T
	if err := json.Unmarshal([]byte(res.Content), &v); err != nil {
		return zero, res, exerr.Wrap(err, "model answer is not valid JSON").WithType(yotto.ErrExternal).
			Str("model", c.model).Str("finishReason", res.FinishReason).Str("content", httpx.Shorten(res.Content, snippetRunes)).Build()
	}
	return v, res, nil
}

// Ping checks key, model and structured-output support with a tiny request.
func (c *Client) Ping(ctx context.Context) error {
	type pong struct {
		OK *bool `json:"ok"`
	}
	v, res, err := CompleteJSON[pong](ctx, c, Request{
		System: "You are a connection test. Answer with the requested JSON only.",
		User:   `Reply with {"ok": true}.`,
		Schema: &Schema{Name: "ping", Schema: map[string]any{
			"type":                 "object",
			"properties":           map[string]any{"ok": map[string]any{"type": "boolean"}},
			"required":             []string{"ok"},
			"additionalProperties": false,
		}},
		// reasoning models spend part of this on reasoning; too small a limit yields an empty answer
		MaxTokens: 1024,
	})
	if err != nil {
		return exerr.Wrap(err, "LLM connection test failed").WithType(yotto.ErrExternal).Build()
	}
	if v.OK == nil || !*v.OK {
		return exerr.New(yotto.ErrExternal, "LLM connection test: unexpected answer").Str("model", c.model).Str("content", httpx.Shorten(res.Content, snippetRunes)).Build()
	}
	return nil
}

func (c *Client) once(ctx context.Context, payload []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, httpx.RedactError(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		reason, msg := "", ""
		var ae apiError
		if json.Unmarshal(raw, &ae) == nil && (ae.Error.Message != "" || ae.Error.Type != "") {
			msg = ae.Error.Message
			// code is a string at OpenAI, a number or null at some compatible servers
			if json.Unmarshal(ae.Error.Code, &reason) != nil && len(ae.Error.Code) > 0 && string(ae.Error.Code) != "null" {
				reason = string(ae.Error.Code)
			}
			if reason == "" {
				reason = ae.Error.Type
			}
		} else {
			msg = string(raw)
		}
		return nil, httpx.NewStatusError(resp, reason, c.scrub(msg))
	}

	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, httpx.RedactError(err)
	}
	return b, nil
}

// scrub removes the key from service messages: OpenAI echoes a masked key ("sk-ab***cd"), other servers may echo it whole.
func (c *Client) scrub(msg string) string {
	return strings.ReplaceAll(msg, c.key, "***")
}
