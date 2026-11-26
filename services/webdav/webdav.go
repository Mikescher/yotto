// Package webdav is a small WebDAV client (target: Nextcloud) for listing, streaming down and uploading files
// below one base folder.
package webdav

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/langext"

	"yotto"
	"yotto/services/httpx"
)

type Config struct {
	// URL of the base folder, e.g. https://cloud.example.com/remote.php/dav/files/mike/ (no user info).
	URL      string
	User     string
	Password string
}

type Options struct {
	// HTTPClient nil = a client without overall timeout (streams) but with dial/TLS/response-header timeouts.
	HTTPClient *http.Client
	// DryRun: write operations only log what they would do; reads run normally.
	DryRun bool
	Logf   func(format string, args ...any)
	// Retry zero value = {Attempts: 4, Initial: 2s, Max: 30s}. OnRetry is replaced by the client's logging.
	Retry httpx.Backoff
}

type Entry struct {
	// Path is relative to the base folder, decoded, '/'-separated, without leading or trailing slash.
	Path        string
	Name        string
	IsDir       bool
	Size        int64
	ModTime     time.Time
	ETag        string
	ContentType string
}

var ErrNotFound = errors.New("webdav: not found")

// IsNotFound reports whether err is ErrNotFound or a 404 response.
func IsNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrNotFound) {
		return true
	}
	se, ok := httpx.AsStatus(err)
	return ok && se.Status == http.StatusNotFound
}

type Client struct {
	// baseURL is scheme://host/escaped-path/ (always with trailing slash).
	baseURL string
	// basePath is the decoded path of the base folder with trailing slash.
	basePath string
	user     string
	password string
	hc       *http.Client
	dryRun   bool
	logf     func(format string, args ...any)
	retry    httpx.Backoff
	// dirs holds folders (relative paths) known to exist, so repeated uploads into one folder need no MKCOL.
	dirs sync.Map
}

func New(cfg Config, o Options) (*Client, error) {
	raw := strings.TrimSpace(cfg.URL)
	if raw == "" {
		return nil, exerr.New(yotto.ErrValidation, "WebDAV-URL fehlt").Build()
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, exerr.New(yotto.ErrValidation, "WebDAV-URL ist ungültig").Build()
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, exerr.New(yotto.ErrValidation, "WebDAV-URL muss mit http:// oder https:// beginnen").Build()
	}
	if u.Host == "" {
		return nil, exerr.New(yotto.ErrValidation, "WebDAV-URL enthält keinen Host").Build()
	}
	if u.User != nil {
		return nil, exerr.New(yotto.ErrValidation, "WebDAV-URL darf keine Zugangsdaten enthalten (Benutzer und Passwort separat angeben)").Build()
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, exerr.New(yotto.ErrValidation, "WebDAV-URL darf keine Query und kein Fragment enthalten").Build()
	}

	escPath := u.EscapedPath()
	if !strings.HasSuffix(escPath, "/") {
		escPath += "/"
	}
	basePath := u.Path
	if !strings.HasSuffix(basePath, "/") {
		basePath += "/"
	}

	hc := o.HTTPClient
	if hc == nil {
		hc = defaultHTTPClient()
	}
	hc = noRedirects(hc)
	retry := o.Retry
	if retry.Attempts == 0 && retry.Initial == 0 && retry.Max == 0 {
		retry = httpx.Backoff{Attempts: 4, Initial: 2 * time.Second, Max: 30 * time.Second}
	}
	logf := o.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}

	return &Client{
		baseURL:  u.Scheme + "://" + u.Host + escPath,
		basePath: basePath,
		user:     cfg.User,
		password: cfg.Password,
		hc:       hc,
		dryRun:   o.DryRun,
		logf:     logf,
		retry:    retry,
	}, nil
}

// noRedirects returns a copy of hc that hands 3xx responses back: Go would follow a redirect of PUT, MKCOL, DELETE or
// MOVE as a GET and report its 200 as success.
func noRedirects(hc *http.Client) *http.Client {
	c := *hc
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

func defaultHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			DialContext:         dialer.DialContext,
			ForceAttemptHTTP2:   true,
			TLSHandshakeTimeout: 30 * time.Second,
			// Counted after the request body is sent: Nextcloud may need minutes to finalise a multi-GB upload.
			ResponseHeaderTimeout: 5 * time.Minute,
			IdleConnTimeout:       90 * time.Second,
			MaxIdleConnsPerHost:   4,
		},
	}
}

// cleanPath normalises a caller path to "a/b/c" (no leading/trailing slash) and rejects "..".
func cleanPath(p string) (string, error) {
	segs := make([]string, 0, 8)
	for s := range strings.SplitSeq(p, "/") {
		switch s {
		case "", ".":
			continue
		case "..":
			return "", exerr.New(yotto.ErrValidation, "WebDAV-Pfad darf kein '..' enthalten").Str("path", p).Build()
		}
		segs = append(segs, s)
	}
	return strings.Join(segs, "/"), nil
}

func escapePath(rel string) string {
	if rel == "" {
		return ""
	}
	segs := strings.Split(rel, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

func (c *Client) urlFor(rel string, dir bool) string {
	u := c.baseURL + escapePath(rel)
	if dir && rel != "" {
		u += "/"
	}
	return u
}

type request struct {
	method string
	rel    string
	dir    bool
	header map[string]string
	// body is created per attempt; nil = no body.
	body func() (io.Reader, int64, error)
	// ok lists additional accepted statuses besides 2xx.
	ok []int
}

// do sends one request. On a status that is neither 2xx nor in r.ok the body is consumed and a StatusError returned.
func (c *Client) do(ctx context.Context, r request) (*http.Response, error) {
	var body io.Reader
	size := int64(0)
	if r.body != nil {
		b, n, err := r.body()
		if err != nil {
			return nil, err
		}
		body, size = b, n
	}

	req, err := http.NewRequestWithContext(ctx, r.method, c.urlFor(r.rel, r.dir), nil)
	if err != nil {
		return nil, exerr.Wrap(err, "failed to build WebDAV request").WithType(yotto.ErrInternal).Str("method", r.method).Str("path", r.rel).Build()
	}
	if body != nil {
		if size == 0 {
			req.Body = http.NoBody
		} else {
			// NopCloser: the transport closes Request.Body, which would close the caller's file before a retry.
			req.Body = io.NopCloser(body)
		}
		req.ContentLength = size
	}
	if c.user != "" || c.password != "" {
		req.SetBasicAuth(c.user, c.password)
	}
	for k, v := range r.header {
		req.Header.Set(k, v)
	}

	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, exerr.Wrap(httpx.RedactError(err), "WebDAV request failed").WithType(yotto.ErrExternal).Str("method", r.method).Str("path", r.rel).Build()
	}
	if (resp.StatusCode >= 200 && resp.StatusCode < 300) || containsInt(r.ok, resp.StatusCode) {
		return resp, nil
	}
	reason, msg := readErrorBody(resp.Body)
	_ = resp.Body.Close()
	se := httpx.NewStatusError(resp, reason, msg)
	return nil, exerr.Wrap(se, "WebDAV request failed").WithType(yotto.ErrExternal).Str("method", r.method).Str("path", r.rel).Int("status", resp.StatusCode).Build()
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// readErrorBody extracts exception and message of a Sabre/Nextcloud error document, else returns the shortened text.
func readErrorBody(r io.Reader) (string, string) {
	b, _ := io.ReadAll(io.LimitReader(r, 4096))
	_, _ = io.Copy(io.Discard, io.LimitReader(r, 64*1024))
	var doc struct {
		Exception string `xml:"exception"`
		Message   string `xml:"message"`
	}
	if bytes.HasPrefix(bytes.TrimSpace(b), []byte("<")) && xml.Unmarshal(b, &doc) == nil && (doc.Exception != "" || doc.Message != "") {
		ex := doc.Exception
		if i := strings.LastIndex(ex, `\`); i >= 0 {
			ex = ex[i+1:]
		}
		return strings.TrimSpace(ex), strings.TrimSpace(doc.Message)
	}
	if bytes.HasPrefix(bytes.TrimSpace(b), []byte("<")) {
		return "", ""
	}
	return "", httpx.Shorten(string(b), 300)
}

func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	_ = resp.Body.Close()
}

func (c *Client) withRetry(ctx context.Context, method, rel string, fn func(ctx context.Context) error) error {
	b := c.retry
	b.OnRetry = func(_ int, wait time.Duration, err error) {
		msg := err.Error()
		if se, ok := httpx.AsStatus(err); ok {
			msg = se.Error()
		}
		c.logf("WebDAV %s %s: %s, neuer Versuch in %s", method, "/"+rel, msg, wait)
	}
	return b.Do(ctx, fn)
}

// doRetry sends a request with retries and closes the response.
func (c *Client) doRetry(ctx context.Context, r request) (int, error) {
	status := 0
	err := c.withRetry(ctx, r.method, r.rel, func(ctx context.Context) error {
		resp, err := c.do(ctx, r)
		if err != nil {
			return err
		}
		status = resp.StatusCode
		drain(resp)
		return nil
	})
	return status, err
}

// ---- PROPFIND -------------------------------------------------------------------------------------------------------

const propfindBody = `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/><d:getcontentlength/><d:getlastmodified/><d:getetag/><d:getcontenttype/></d:prop></d:propfind>`

// Tags without namespace match the local name in any namespace (servers use d:, D: or a default namespace).
type multistatus struct {
	Responses []msResponse `xml:"response"`
}

type msResponse struct {
	Href     string       `xml:"href"`
	Status   string       `xml:"status"`
	Propstat []msPropstat `xml:"propstat"`
}

type msPropstat struct {
	Status string `xml:"status"`
	Prop   struct {
		ResourceType struct {
			Collection *struct{} `xml:"collection"`
		} `xml:"resourcetype"`
		ContentLength string `xml:"getcontentlength"`
		LastModified  string `xml:"getlastmodified"`
		ETag          string `xml:"getetag"`
		ContentType   string `xml:"getcontenttype"`
	} `xml:"prop"`
}

// statusOK reports whether a "HTTP/1.1 200 OK" status line is 2xx; an empty line counts as ok.
func statusOK(line string) bool {
	f := strings.Fields(line)
	if len(f) < 2 {
		return true
	}
	n, err := strconv.Atoi(f[1])
	return err != nil || (n >= 200 && n < 300)
}

func (c *Client) propfind(ctx context.Context, rel string, depth string, dir bool) ([]Entry, error) {
	r := request{
		method: "PROPFIND",
		rel:    rel,
		dir:    dir,
		header: map[string]string{"Depth": depth, "Content-Type": "application/xml; charset=utf-8"},
		body: func() (io.Reader, int64, error) {
			return strings.NewReader(propfindBody), int64(len(propfindBody)), nil
		},
	}
	var entries []Entry
	err := c.withRetry(ctx, r.method, rel, func(ctx context.Context) error {
		resp, err := c.do(ctx, r)
		if err != nil {
			return err
		}
		defer drain(resp)
		if resp.StatusCode != http.StatusMultiStatus {
			se := httpx.NewStatusError(resp, "", "expected 207 Multi-Status")
			return exerr.Wrap(se, "unexpected WebDAV PROPFIND response").WithType(yotto.ErrExternal).Str("path", rel).Int("status", resp.StatusCode).Build()
		}
		var ms multistatus
		if err := xml.NewDecoder(resp.Body).Decode(&ms); err != nil {
			return exerr.Wrap(err, "failed to parse WebDAV PROPFIND response").WithType(yotto.ErrExternal).Str("path", rel).Build()
		}
		entries, err = c.toEntries(ms)
		return err
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

func (c *Client) toEntries(ms multistatus) ([]Entry, error) {
	out := make([]Entry, 0, len(ms.Responses))
	for _, r := range ms.Responses {
		if !statusOK(r.Status) {
			continue
		}
		rel, err := c.relFromHref(r.Href)
		if err != nil {
			return nil, err
		}
		e := Entry{Path: rel, Name: path.Base("/" + rel)}
		if rel == "" {
			e.Name = ""
		}
		for _, ps := range r.Propstat {
			if !statusOK(ps.Status) {
				continue
			}
			p := ps.Prop
			if p.ResourceType.Collection != nil {
				e.IsDir = true
			}
			if v := strings.TrimSpace(p.ContentLength); v != "" {
				if n, err := strconv.ParseInt(v, 10, 64); err == nil {
					e.Size = n
				}
			}
			if v := strings.TrimSpace(p.LastModified); v != "" {
				if t, err := http.ParseTime(v); err == nil {
					e.ModTime = t
				}
			}
			if v := strings.TrimSpace(p.ETag); v != "" {
				e.ETag = v
			}
			if v := strings.TrimSpace(p.ContentType); v != "" {
				e.ContentType = v
			}
		}
		if strings.HasSuffix(strings.TrimSpace(r.Href), "/") {
			e.IsDir = true
		}
		out = append(out, e)
	}
	return out, nil
}

// relFromHref turns an href (absolute path or full URL, percent-encoded) into a path relative to the base folder.
func (c *Client) relFromHref(href string) (string, error) {
	h := strings.TrimSpace(href)
	if i := strings.Index(h, "://"); i >= 0 {
		rest := h[i+3:]
		if j := strings.IndexByte(rest, '/'); j >= 0 {
			h = rest[j:]
		} else {
			h = "/"
		}
	}
	if i := strings.IndexByte(h, '?'); i >= 0 {
		h = h[:i]
	}
	dec, err := url.PathUnescape(h)
	if err != nil {
		dec = h
	}
	if !strings.HasSuffix(dec, "/") {
		dec += "/"
	}
	if !strings.HasPrefix(dec, c.basePath) {
		return "", exerr.New(yotto.ErrExternal, "WebDAV href outside of the base folder").Str("href", href).Str("base", c.basePath).Build()
	}
	return strings.Trim(strings.TrimPrefix(dec, c.basePath), "/"), nil
}

// List returns the entries directly inside dir ("" = base folder), without dir itself, sorted by Path.
func (c *Client) List(ctx context.Context, dir string) ([]Entry, error) {
	rel, err := cleanPath(dir)
	if err != nil {
		return nil, err
	}
	all, err := c.propfind(ctx, rel, "1", true)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(all))
	for _, e := range all {
		if e.Path == rel {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// Stat returns the entry at p; a missing entry gives an error matching IsNotFound.
func (c *Client) Stat(ctx context.Context, p string) (*Entry, error) {
	rel, err := cleanPath(p)
	if err != nil {
		return nil, err
	}
	all, err := c.propfind(ctx, rel, "0", false)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].Path == rel {
			return &all[i], nil
		}
	}
	return nil, exerr.Wrap(ErrNotFound, "WebDAV entry not found").WithType(yotto.ErrExternal).Str("path", rel).Build()
}

// Ping checks connection and credentials by listing the base folder; it returns the number of entries.
func (c *Client) Ping(ctx context.Context) (int, error) {
	entries, err := c.List(ctx, "")
	if err != nil {
		return 0, err
	}
	return len(entries), nil
}

// ---- GET ------------------------------------------------------------------------------------------------------------

// Get streams the file at p. The caller closes the body; only the request itself is retried.
func (c *Client) Get(ctx context.Context, p string) (io.ReadCloser, error) {
	rel, err := cleanPath(p)
	if err != nil {
		return nil, err
	}
	r := request{method: http.MethodGet, rel: rel}
	var body io.ReadCloser
	err = c.withRetry(ctx, r.method, rel, func(ctx context.Context) error {
		resp, err := c.do(ctx, r) //nolint:bodyclose // the body is handed to the caller
		if err != nil {
			return err
		}
		body = resp.Body
		return nil
	})
	if err != nil {
		return nil, err
	}
	return body, nil
}

// ---- writes ---------------------------------------------------------------------------------------------------------

func parentOf(rel string) string {
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		return rel[:i]
	}
	return ""
}

// forget drops rel and everything below it from the known-folders cache.
func (c *Client) forget(rel string) {
	c.dirs.Range(func(k, _ any) bool {
		s := k.(string)
		if rel == "" || s == rel || strings.HasPrefix(s, rel+"/") {
			c.dirs.Delete(k)
		}
		return true
	})
}

// MkdirAll creates dir and all missing parents (MKCOL per segment).
func (c *Client) MkdirAll(ctx context.Context, dir string) error {
	rel, err := cleanPath(dir)
	if err != nil {
		return err
	}
	if rel == "" {
		return nil
	}
	if c.dryRun {
		c.logf("Dry-Run: würde Ordner anlegen: %s", rel)
		return nil
	}
	return c.mkdirAll(ctx, rel)
}

func (c *Client) mkdirAll(ctx context.Context, rel string) error {
	if rel == "" {
		return nil
	}
	if _, ok := c.dirs.Load(rel); ok {
		return nil
	}
	segs := strings.Split(rel, "/")
	for i := range segs {
		cur := strings.Join(segs[:i+1], "/")
		if _, ok := c.dirs.Load(cur); ok {
			continue
		}
		// 405 Method Not Allowed = something exists at cur (a folder, or a file, which the next request then reports).
		_, err := c.doRetry(ctx, request{method: "MKCOL", rel: cur, dir: true, ok: []int{http.StatusMethodNotAllowed}})
		if err != nil {
			return err
		}
		c.dirs.Store(cur, struct{}{})
	}
	return nil
}

// Put uploads body to p (size < 0 = unknown, sent chunked) and creates missing parent folders.
// It retries only if body is an io.ReaderAt and io.Seeker (a file) with known size: each attempt reads its own section
// from the position at the call, since the transport may still read the previous attempt's body after a response.
// In dry-run a body that is no io.Seeker (a pipe) is drained, so its writer does not block.
func (c *Client) Put(ctx context.Context, p string, body io.Reader, size int64) error {
	rel, err := cleanPath(p)
	if err != nil {
		return err
	}
	if rel == "" {
		return exerr.New(yotto.ErrValidation, "WebDAV-Zielpfad fehlt").Build()
	}
	if c.dryRun {
		sz := "unbekannte Größe"
		if size >= 0 {
			sz = langext.FormatBytes(size)
		}
		c.logf("Dry-Run: würde hochladen: %s (%s)", rel, sz)
		if _, ok := body.(io.Seeker); !ok {
			_, _ = io.Copy(io.Discard, body)
		}
		return nil
	}

	seeker, isSeeker := body.(io.Seeker)
	readerAt, isReaderAt := body.(io.ReaderAt)
	seekable := isSeeker && isReaderAt && size >= 0
	var start int64
	if seekable {
		if start, err = seeker.Seek(0, io.SeekCurrent); err != nil {
			seekable = false
		}
	}
	r := request{
		method: http.MethodPut,
		rel:    rel,
		body: func() (io.Reader, int64, error) {
			if seekable {
				return io.NewSectionReader(readerAt, start, size), size, nil
			}
			return body, size, nil
		},
	}

	put := func() error {
		if !seekable {
			resp, err := c.do(ctx, r)
			if err != nil {
				return err
			}
			drain(resp)
			return nil
		}
		_, err := c.doRetry(ctx, r)
		return err
	}

	parent := parentOf(rel)
	if err := c.mkdirAll(ctx, parent); err != nil {
		return err
	}
	err = put()
	if se, ok := httpx.AsStatus(err); ok && (se.Status == http.StatusConflict || se.Status == http.StatusNotFound) {
		// A cached folder was removed on the server in the meantime; any ancestor may be gone too.
		c.forget(parent)
		for a := parentOf(parent); a != ""; a = parentOf(a) {
			c.dirs.Delete(a)
		}
		if !seekable {
			return err
		}
		if err := c.mkdirAll(ctx, parent); err != nil {
			return err
		}
		err = put()
	}
	return err
}

// PutFile uploads the local file at localPath to p (retryable, with Content-Length).
func (c *Client) PutFile(ctx context.Context, p string, localPath string) error {
	f, err := os.Open(localPath)
	if err != nil {
		return exerr.Wrap(err, "failed to open file for upload").WithType(yotto.ErrFilesystem).Str("file", localPath).Build()
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return exerr.Wrap(err, "failed to stat file for upload").WithType(yotto.ErrFilesystem).Str("file", localPath).Build()
	}
	if st.IsDir() {
		return exerr.New(yotto.ErrFilesystem, "upload source is a directory").Str("file", localPath).Build()
	}
	return c.Put(ctx, p, f, st.Size())
}

// Delete removes the file or folder at p; a missing entry is not an error.
func (c *Client) Delete(ctx context.Context, p string) error {
	rel, err := cleanPath(p)
	if err != nil {
		return err
	}
	if rel == "" {
		return exerr.New(yotto.ErrValidation, "Der WebDAV-Basisordner kann nicht gelöscht werden").Build()
	}
	if c.dryRun {
		c.logf("Dry-Run: würde löschen: %s", rel)
		return nil
	}
	c.forget(rel)
	status, err := c.doRetry(ctx, request{method: http.MethodDelete, rel: rel, ok: []int{http.StatusNotFound}})
	if err == nil && status == http.StatusMultiStatus {
		return exerr.New(yotto.ErrExternal, "WebDAV DELETE failed for part of the folder (207 Multi-Status)").Str("path", rel).Build()
	}
	return err
}

// Move renames from to to and creates the parent folder of to. With overwrite=false an existing target fails (412).
func (c *Client) Move(ctx context.Context, from, to string, overwrite bool) error {
	relFrom, err := cleanPath(from)
	if err != nil {
		return err
	}
	relTo, err := cleanPath(to)
	if err != nil {
		return err
	}
	if relFrom == "" || relTo == "" {
		return exerr.New(yotto.ErrValidation, "WebDAV-Quell- und Zielpfad dürfen nicht leer sein").Build()
	}
	if c.dryRun {
		c.logf("Dry-Run: würde verschieben: %s → %s", relFrom, relTo)
		return nil
	}
	if err := c.mkdirAll(ctx, parentOf(relTo)); err != nil {
		return err
	}
	ow := "F"
	if overwrite {
		ow = "T"
	}
	c.forget(relFrom)
	c.forget(relTo)
	status, err := c.doRetry(ctx, request{
		method: "MOVE",
		rel:    relFrom,
		header: map[string]string{"Destination": c.urlFor(relTo, false), "Overwrite": ow},
	})
	if err == nil && status == http.StatusMultiStatus {
		return exerr.New(yotto.ErrExternal, "WebDAV MOVE failed for part of the folder (207 Multi-Status)").Str("from", relFrom).Str("to", relTo).Build()
	}
	return err
}
