package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"yotto/services/httpx"
)

const testKey = "sk-TEST-SECRET-KEY-123"

func newTestClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(Config{APIKey: testKey, Model: "gpt-test", BaseURL: srv.URL + "/v1/"}, Options{
		Retry: httpx.Backoff{Attempts: 3, Initial: time.Millisecond, Max: 5 * time.Millisecond},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// lastBody keeps the decoded request body; the handler goroutine and the test both access it.
type lastBody struct {
	mu sync.Mutex
	v  map[string]any
}

func (b *lastBody) set(r *http.Request) {
	var v map[string]any
	_ = json.NewDecoder(r.Body).Decode(&v)
	b.mu.Lock()
	b.v = v
	b.mu.Unlock()
}

func (b *lastBody) get() map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.v
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func completion(content string) map[string]any {
	return map[string]any{
		"id": "chatcmpl-1", "object": "chat.completion", "model": "gpt-test-2025",
		"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
			"message": map[string]any{"role": "assistant", "content": content, "refusal": nil}}},
		"usage": map[string]any{"prompt_tokens": 42, "completion_tokens": 7, "total_tokens": 49},
	}
}

func openAIError(w http.ResponseWriter, status int, typ, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{"message": msg, "type": typ, "param": nil, "code": code}})
}

type dupAnswer struct {
	Duplicate  bool    `json:"duplicate"`
	Confidence float64 `json:"confidence"`
	Reason     string  `json:"reason"`
}

var dupSchema = &Schema{Name: "duplicate_check", Schema: map[string]any{
	"type": "object",
	"properties": map[string]any{
		"duplicate":  map[string]any{"type": "boolean"},
		"confidence": map[string]any{"type": "number"},
		"reason":     map[string]any{"type": "string"},
	},
	"required":             []string{"duplicate", "confidence", "reason"},
	"additionalProperties": false,
}}

func TestCompleteJSONRequestShape(t *testing.T) {
	var rec lastBody
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+testKey {
			t.Errorf("authorization %q", got)
		}
		if r.URL.RawQuery != "" {
			t.Errorf("query %q", r.URL.RawQuery)
		}
		rec.set(r)
		writeJSON(w, 200, completion(`{"duplicate":true,"confidence":0.9,"reason":"same title"}`))
	})

	temp := 0.0
	v, res, err := CompleteJSON[dupAnswer](context.Background(), c, Request{
		System: "sys", User: "usr", Schema: dupSchema, MaxTokens: 300, Temperature: &temp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !v.Duplicate || v.Confidence != 0.9 || v.Reason != "same title" {
		t.Fatalf("answer %+v", v)
	}
	if res.Model != "gpt-test-2025" || res.PromptTokens != 42 || res.CompletionTokens != 7 || res.FinishReason != "stop" || res.Refusal != "" {
		t.Fatalf("response %+v", res)
	}
	body := rec.get()

	if body["model"] != "gpt-test" || body["max_completion_tokens"] != 300.0 || body["temperature"] != 0.0 {
		t.Fatalf("body %v", body)
	}
	if _, ok := body["max_tokens"]; ok {
		t.Fatal("max_tokens must not be sent")
	}
	msgs := body["messages"].([]any)
	if len(msgs) != 2 || msgs[0].(map[string]any)["role"] != "system" || msgs[0].(map[string]any)["content"] != "sys" ||
		msgs[1].(map[string]any)["role"] != "user" || msgs[1].(map[string]any)["content"] != "usr" {
		t.Fatalf("messages %v", msgs)
	}
	rf := body["response_format"].(map[string]any)
	js := rf["json_schema"].(map[string]any)
	schema := js["schema"].(map[string]any)
	if rf["type"] != "json_schema" || js["name"] != "duplicate_check" || js["strict"] != true ||
		schema["additionalProperties"] != false || len(schema["required"].([]any)) != 3 {
		t.Fatalf("response_format %v", rf)
	}
}

func TestCompleteOptionalFieldsOmitted(t *testing.T) {
	var rec lastBody
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		rec.set(r)
		writeJSON(w, 200, completion("hello"))
	})
	res, err := c.Complete(context.Background(), Request{User: "hi"})
	if err != nil || res.Content != "hello" {
		t.Fatalf("%v %+v", err, res)
	}
	body := rec.get()
	for _, k := range []string{"temperature", "max_completion_tokens", "response_format"} {
		if _, ok := body[k]; ok {
			t.Errorf("%s sent", k)
		}
	}
	if msgs := body["messages"].([]any); len(msgs) != 1 {
		t.Errorf("messages %v", msgs)
	}
}

func TestCompleteJSONRefusalAndInvalid(t *testing.T) {
	var answer atomic.Value
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, answer.Load())
	})

	refusal := completion("")
	msg := refusal["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	msg["content"], msg["refusal"] = nil, "I can't help with that."
	answer.Store(refusal)
	_, res, err := CompleteJSON[dupAnswer](context.Background(), c, Request{User: "x", Schema: dupSchema})
	if err == nil || res.Refusal != "I can't help with that." {
		t.Fatalf("refusal: %v %+v", err, res)
	}

	answer.Store(completion(`{"duplicate":tru`))
	if _, _, err := CompleteJSON[dupAnswer](context.Background(), c, Request{User: "x", Schema: dupSchema}); err == nil {
		t.Fatal("invalid JSON accepted")
	}

	if _, _, err := CompleteJSON[dupAnswer](context.Background(), c, Request{User: "x"}); err == nil {
		t.Fatal("missing schema accepted")
	}
}

func TestInvalidKey(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		openAIError(w, 401, "invalid_request_error", "invalid_api_key", "Incorrect API key provided: "+testKey+". You can find your API key at https://platform.openai.com/account/api-keys.")
	})
	err := c.Ping(context.Background())
	if err == nil {
		t.Fatal("expected error")
	}
	se, ok := httpx.AsStatus(err)
	if !ok || se.Status != 401 || Reason(err) != "invalid_api_key" {
		t.Fatalf("status error %v %v", se, ok)
	}
	if strings.Contains(err.Error(), testKey) || strings.Contains(se.Message, testKey) {
		t.Fatalf("key leaked: %s", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls %d", calls.Load())
	}
}

func TestReasonFallbackToType(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 400, map[string]any{"error": map[string]any{"message": "bad", "type": "invalid_request_error", "code": nil}})
	})
	_, err := c.Complete(context.Background(), Request{User: "x"})
	if Reason(err) != "invalid_request_error" {
		t.Fatalf("reason %q", Reason(err))
	}
}

func TestInsufficientQuotaNotRetried(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		openAIError(w, 429, "insufficient_quota", "insufficient_quota", "You exceeded your current quota, please check your plan and billing details.")
	})
	_, err := c.Complete(context.Background(), Request{User: "x"})
	if Reason(err) != "insufficient_quota" || calls.Load() != 1 {
		t.Fatalf("reason=%q calls=%d", Reason(err), calls.Load())
	}
}

func TestRateLimitRetried(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			openAIError(w, 429, "requests", "rate_limit_exceeded", "Rate limit reached for requests")
			return
		}
		writeJSON(w, 200, completion("ok"))
	})
	res, err := c.Complete(context.Background(), Request{User: "x"})
	if err != nil || res.Content != "ok" || calls.Load() != 3 {
		t.Fatalf("err=%v calls=%d", err, calls.Load())
	}

	calls.Store(-10)
	_, err = c.Complete(context.Background(), Request{User: "x"})
	if Reason(err) != "rate_limit_exceeded" || calls.Load() != -7 {
		t.Fatalf("exhausted: reason=%q calls=%d", Reason(err), calls.Load())
	}
}

func TestPing(t *testing.T) {
	var answer atomic.Value
	var rec lastBody
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		rec.set(r)
		writeJSON(w, 200, completion(answer.Load().(string)))
	})

	answer.Store(`{"ok":true}`)
	if err := c.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	body := rec.get()
	rf := body["response_format"].(map[string]any)["json_schema"].(map[string]any)
	if rf["strict"] != true || rf["schema"].(map[string]any)["additionalProperties"] != false || body["max_completion_tokens"] == nil {
		t.Fatalf("ping request %v", body)
	}

	for _, a := range []string{`{"ok":false}`, `{}`, `not json`, ``} {
		answer.Store(a)
		if err := c.Ping(context.Background()); err == nil {
			t.Errorf("ping accepted %q", a)
		}
	}
}

func TestNewValidation(t *testing.T) {
	if _, err := New(Config{Model: "m"}, Options{}); err == nil {
		t.Fatal("empty key accepted")
	}
	if _, err := New(Config{APIKey: "k"}, Options{}); err == nil {
		t.Fatal("empty model accepted")
	}
	if _, err := New(Config{APIKey: "k", Model: "m", BaseURL: "localhost:8080"}, Options{}); err == nil {
		t.Fatal("bad base url accepted")
	}
	c, err := New(Config{APIKey: "k", Model: "m"}, Options{})
	if err != nil || c.base != DefaultBaseURL || c.retry.Attempts != 3 || c.retry.Max != 30*time.Second || c.http.Timeout != 120*time.Second {
		t.Fatalf("defaults: %v %+v", err, c)
	}
}
