// Package httpx holds what the clients of external HTTP services share: the error of a non-2xx response,
// redaction of URLs for logs and errors, and retry with exponential backoff.
package httpx

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// StatusError is a non-2xx response. Clients wrap it with exerr; errors.As finds it through the wrapping.
type StatusError struct {
	Method string
	// URL is redacted: no user info, no query.
	URL    string
	Status int
	// Reason is the service's machine-readable error code, if it sends one ("quotaExceeded", "invalid_api_key").
	Reason string
	// Message is the service's error text, shortened.
	Message string
	// RetryAfter from the Retry-After header (0 = none).
	RetryAfter time.Duration
	// Temporary marks a status that is normally final as worth repeating (YouTube's 403 rateLimitExceeded).
	Temporary bool
}

func (e *StatusError) Error() string {
	s := e.Method + " " + e.URL + ": HTTP " + strconv.Itoa(e.Status)
	if e.Reason != "" {
		s += " " + e.Reason
	}
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}

// AsStatus finds a StatusError in err's chain.
func AsStatus(err error) (*StatusError, bool) {
	var se *StatusError
	if errors.As(err, &se) && se != nil {
		return se, true
	}
	return nil, false
}

// NewStatusError builds the error of resp; reason and message come from the service's error body (may be empty).
func NewStatusError(resp *http.Response, reason string, message string) *StatusError {
	e := &StatusError{Status: resp.StatusCode, Reason: reason, Message: Shorten(message, 300)}
	if resp.Request != nil {
		e.Method = resp.Request.Method
		e.URL = Redact(resp.Request.URL)
	}
	if v := strings.TrimSpace(resp.Header.Get("Retry-After")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			e.RetryAfter = time.Duration(n) * time.Second
		} else if t, err := http.ParseTime(v); err == nil {
			e.RetryAfter = max(time.Until(t), 0)
		}
	}
	return e
}

var errRedirect = errors.New("redirect")

// WithoutCrossHostRedirects returns a copy of hc that refuses redirects to another host. Go drops only
// Authorization and Cookie on such a redirect; keys in other headers or in a re-sent body (307/308) would leak.
func WithoutCrossHostRedirects(hc *http.Client) *http.Client {
	c := *hc
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("%w: stopped after 10 redirects", errRedirect)
		}
		if req.URL.Scheme != via[0].URL.Scheme || req.URL.Host != via[0].URL.Host {
			return fmt.Errorf("%w: refused redirect to %s", errRedirect, Redact(req.URL))
		}
		return nil
	}
	return &c
}

// Redact returns scheme://host/path: user info and query (API keys) are dropped.
func Redact(u *url.URL) string {
	if u == nil {
		return ""
	}
	c := url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath}
	return c.String()
}

// RedactError removes credentials and query from the URL inside a *url.Error (http.Client errors print it).
func RedactError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		if u, perr := url.Parse(ue.URL); perr == nil {
			return &url.Error{Op: ue.Op, URL: Redact(u), Err: ue.Err}
		}
		return &url.Error{Op: ue.Op, URL: "(url)", Err: ue.Err}
	}
	return err
}

// Shorten cuts s to at most n runes, the last one being "…".
func Shorten(s string, n int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n < 1 {
		return ""
	}
	return string(r[:n-1]) + "…"
}

// Retryable reports whether a failed request may succeed when repeated: network errors and timeouts,
// 408, 425, 429 and 5xx except 501. A cancelled ctx is never retryable.
func Retryable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if se, ok := AsStatus(err); ok {
		if se.Temporary {
			return true
		}
		switch se.Status {
		case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests:
			return true
		case http.StatusNotImplemented:
			return false
		default:
			return se.Status >= 500
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var certErr *tls.CertificateVerificationError
	var uaErr x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var invErr x509.CertificateInvalidError
	if errors.As(err, &certErr) || errors.As(err, &uaErr) || errors.As(err, &hostErr) || errors.As(err, &invErr) || errors.Is(err, errRedirect) {
		return false
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	var ue *url.Error
	return errors.As(err, &ue)
}

// Backoff retries with exponentially growing waits: Initial, 2×Initial, … capped at Max.
type Backoff struct {
	// Attempts in total, including the first (< 1 = 1).
	Attempts int
	Initial  time.Duration
	Max      time.Duration
	// OnRetry is called before each wait (e.g. to log it); optional.
	OnRetry func(attempt int, wait time.Duration, err error)
	// Retryable decides which errors are repeated; nil = httpx.Retryable.
	Retryable func(err error) bool
}

// MaxRetryAfter bounds a server's Retry-After; asked to wait longer, Do gives up instead.
const MaxRetryAfter = 5 * time.Minute

// Do runs fn until it succeeds, returns a non-retryable error (b.Retryable) or the attempts are used up.
// A Retry-After of a StatusError extends the wait beyond Max (a retry before it would fail again), up to
// MaxRetryAfter.
func (b Backoff) Do(ctx context.Context, fn func(ctx context.Context) error) error {
	attempts := max(b.Attempts, 1)
	retryable := b.Retryable
	if retryable == nil {
		retryable = Retryable
	}
	wait := b.Initial
	for attempt := 1; ; attempt++ {
		err := fn(ctx)
		if err == nil || attempt >= attempts || !retryable(err) || ctx.Err() != nil {
			return err
		}
		w := wait
		if b.Max > 0 && w > b.Max {
			w = b.Max
		}
		if se, ok := AsStatus(err); ok && se.RetryAfter > w {
			if se.RetryAfter > MaxRetryAfter {
				return err
			}
			w = se.RetryAfter
		}
		if b.OnRetry != nil {
			b.OnRetry(attempt, w, err)
		}
		t := time.NewTimer(w)
		select {
		case <-ctx.Done():
			t.Stop()
			return err
		case <-t.C:
		}
		wait *= 2
	}
}

// NewClient is an http.Client with an overall timeout per request (0 = none, for streams).
func NewClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout}
}
