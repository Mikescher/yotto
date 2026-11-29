package httpx

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

func TestStatusErrorThroughExerr(t *testing.T) {
	se := &StatusError{Method: "GET", URL: "https://x/y", Status: 401}
	err := exerr.Wrap(exerr.Wrap(se, "inner").Build(), "outer").Build()
	got, ok := AsStatus(err)
	if !ok || got.Status != 401 {
		t.Fatalf("AsStatus = %v, %v", got, ok)
	}
	if Retryable(err) {
		t.Fatal("401 must not be retryable")
	}
	if !Retryable(exerr.Wrap(&StatusError{Status: 503}, "x").Build()) {
		t.Fatal("503 must be retryable")
	}
}

func TestRedactError(t *testing.T) {
	err := &url.Error{Op: "Get", URL: "https://user:pw@example.com/a/b?key=SECRET", Err: errors.New("boom")}
	s := RedactError(err).Error()
	if strings.Contains(s, "SECRET") || strings.Contains(s, "pw") || !strings.Contains(s, "example.com/a/b") {
		t.Fatalf("not redacted: %s", s)
	}
}

func TestBackoff(t *testing.T) {
	n := 0
	var waits []time.Duration
	b := Backoff{Attempts: 4, Initial: time.Millisecond, Max: 3 * time.Millisecond, OnRetry: func(_ int, w time.Duration, _ error) { waits = append(waits, w) }}
	err := b.Do(context.Background(), func(context.Context) error {
		n++
		if n < 3 {
			return &StatusError{Status: http.StatusBadGateway}
		}
		return nil
	})
	if err != nil || n != 3 {
		t.Fatalf("err=%v n=%d", err, n)
	}
	if len(waits) != 2 || waits[0] != time.Millisecond || waits[1] != 2*time.Millisecond {
		t.Fatalf("waits %v", waits)
	}

	n = 0
	err = b.Do(context.Background(), func(context.Context) error {
		n++
		return &StatusError{Status: http.StatusForbidden}
	})
	if err == nil || n != 1 {
		t.Fatalf("non-retryable: err=%v n=%d", err, n)
	}
}

func TestBackoffHonoursRetryAfterBeyondMax(t *testing.T) {
	var waits []time.Duration
	b := Backoff{Attempts: 2, Initial: time.Millisecond, Max: 2 * time.Millisecond,
		OnRetry: func(_ int, w time.Duration, _ error) { waits = append(waits, w) }}
	n := 0
	err := b.Do(context.Background(), func(context.Context) error {
		n++
		if n == 1 {
			return &StatusError{Status: 429, RetryAfter: 20 * time.Millisecond}
		}
		return nil
	})
	if err != nil || len(waits) != 1 || waits[0] != 20*time.Millisecond {
		t.Fatalf("err %v waits %v", err, waits)
	}

	n = 0
	err = b.Do(context.Background(), func(context.Context) error {
		n++
		return &StatusError{Status: 429, RetryAfter: MaxRetryAfter + time.Second}
	})
	if err == nil || n != 1 {
		t.Fatalf("retry-after beyond MaxRetryAfter: n=%d err=%v", n, err)
	}
}

func TestShortenKeepsLimit(t *testing.T) {
	for _, tc := range []struct {
		in   string
		n    int
		want string
	}{
		{"abc", 3, "abc"},
		{"abcd", 3, "ab…"},
		{"äöüß", 2, "ä…"},
		{" ab ", 2, "ab"},
	} {
		if got := Shorten(tc.in, tc.n); got != tc.want || len([]rune(got)) > tc.n {
			t.Errorf("Shorten(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
		}
	}
}
