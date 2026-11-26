package webdav

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"yotto/services/httpx"
)

const (
	testPrefix = "/remote.php/dav/files/u/"
	testUser   = "u"
	testPass   = "s3cret-app-pw"
)

var testMod = time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)

// fakeDAV is an in-memory WebDAV server below testPrefix with Nextcloud-like status codes.
type fakeDAV struct {
	mu    sync.Mutex
	files map[string][]byte
	dirs  map[string]bool
	// style of PROPFIND responses: 0 = "d:" + absolute-path hrefs, 1 = "D:" + full-URL hrefs, 2 = default namespace.
	style    int
	failNext map[string]int
	reqs     []string
	putTE    []string
	srvURL   string
}

func newFake() *fakeDAV {
	return &fakeDAV{files: map[string][]byte{}, dirs: map[string]bool{"": true}, failNext: map[string]int{}}
}

func (f *fakeDAV) addFile(rel string, content string) {
	f.files[rel] = []byte(content)
	for p := parentOf(rel); p != ""; p = parentOf(p) {
		f.dirs[p] = true
	}
}

func (f *fakeDAV) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.reqs)
}

func (f *fakeDAV) methods() []string {
	var out []string
	for _, r := range f.requests() {
		out = append(out, strings.SplitN(r, " ", 2)[0])
	}
	return out
}

func (f *fakeDAV) relOf(p string) (string, bool) {
	if !strings.HasPrefix(p+"/", testPrefix) {
		return "", false
	}
	return strings.Trim(strings.TrimPrefix(p, strings.TrimSuffix(testPrefix, "/")), "/"), true
}

func (f *fakeDAV) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if u, p, ok := r.BasicAuth(); !ok || u != testUser || p != testPass {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `<?xml version="1.0"?><d:error xmlns:d="DAV:" xmlns:s="http://sabredav.org/ns"><s:exception>Sabre\DAV\Exception\NotAuthenticated</s:exception><s:message>No public access to this resource.</s:message></d:error>`)
		return
	}
	rel, ok := f.relOf(r.URL.Path)
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	f.reqs = append(f.reqs, r.Method+" "+rel)
	if f.failNext[r.Method] > 0 {
		f.failNext[r.Method]--
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}

	switch r.Method {
	case "PROPFIND":
		f.propfind(w, r, rel)
	case http.MethodGet:
		b, ok := f.files[rel]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(b)
	case http.MethodPut:
		if !f.dirs[parentOf(rel)] {
			w.WriteHeader(http.StatusConflict)
			return
		}
		f.putTE = append(f.putTE, strings.Join(r.TransferEncoding, ","))
		b, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.files[rel] = b
		w.WriteHeader(http.StatusCreated)
	case "MKCOL":
		if f.dirs[rel] || f.files[rel] != nil {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if !f.dirs[parentOf(rel)] {
			w.WriteHeader(http.StatusConflict)
			return
		}
		f.dirs[rel] = true
		w.WriteHeader(http.StatusCreated)
	case http.MethodDelete:
		if !f.exists(rel) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		f.removeTree(rel)
		w.WriteHeader(http.StatusNoContent)
	case "MOVE":
		du, err := url.Parse(r.Header.Get("Destination"))
		if err != nil || du.Host != r.Host {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		to, ok := f.relOf(du.Path)
		if !ok || !f.exists(rel) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if !f.dirs[parentOf(to)] {
			w.WriteHeader(http.StatusConflict)
			return
		}
		if f.exists(to) {
			if r.Header.Get("Overwrite") == "F" {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			f.removeTree(to)
		}
		if b, ok := f.files[rel]; ok {
			f.files[to] = b
		}
		for k, b := range f.files {
			if strings.HasPrefix(k, rel+"/") {
				f.files[to+strings.TrimPrefix(k, rel)] = b
			}
		}
		for k := range f.dirs {
			if k == rel || strings.HasPrefix(k, rel+"/") {
				f.dirs[to+strings.TrimPrefix(k, rel)] = true
			}
		}
		f.removeTree(rel)
		w.WriteHeader(http.StatusCreated)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *fakeDAV) exists(rel string) bool {
	_, isFile := f.files[rel]
	return isFile || f.dirs[rel]
}

func (f *fakeDAV) removeTree(rel string) {
	for k := range f.files {
		if k == rel || strings.HasPrefix(k, rel+"/") {
			delete(f.files, k)
		}
	}
	for k := range f.dirs {
		if k == rel || strings.HasPrefix(k, rel+"/") {
			delete(f.dirs, k)
		}
	}
}

func (f *fakeDAV) href(rel string, dir bool) string {
	h := strings.TrimSuffix(testPrefix, "/")
	if rel != "" {
		for s := range strings.SplitSeq(rel, "/") {
			h += "/" + url.PathEscape(s)
		}
	}
	if dir {
		h += "/"
	}
	if f.style == 1 {
		h = f.srvURL + h
	}
	return h
}

func (f *fakeDAV) propfind(w http.ResponseWriter, r *http.Request, rel string) {
	_, _ = io.Copy(io.Discard, r.Body)
	if !f.exists(rel) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	p := "d:"
	open := `<d:multistatus xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns">`
	switch f.style {
	case 1:
		p = "D:"
		open = `<D:multistatus xmlns:D="DAV:">`
	case 2:
		p = ""
		open = `<multistatus xmlns="DAV:">`
	}
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + open)
	write := func(rel string) {
		_, isFile := f.files[rel]
		sb.WriteString("<" + p + "response><" + p + "href>" + f.href(rel, !isFile) + "</" + p + "href>")
		sb.WriteString("<" + p + "propstat><" + p + "prop>")
		sb.WriteString("<" + p + "getlastmodified>" + testMod.Format(http.TimeFormat) + "</" + p + "getlastmodified>")
		sb.WriteString("<" + p + "getetag>&quot;etag-" + fmt.Sprint(len(rel)) + "&quot;</" + p + "getetag>")
		if isFile {
			sb.WriteString("<" + p + "resourcetype/>")
			_, _ = fmt.Fprintf(&sb, "<%sgetcontentlength>%d</%sgetcontentlength>", p, len(f.files[rel]), p)
		} else {
			sb.WriteString("<" + p + "resourcetype><" + p + "collection/></" + p + "resourcetype>")
		}
		sb.WriteString("</" + p + "prop><" + p + "status>HTTP/1.1 200 OK</" + p + "status></" + p + "propstat>")
		if isFile {
			sb.WriteString("<" + p + "propstat><" + p + "prop><" + p + "getcontenttype>text/plain</" + p + "getcontenttype></" + p + "prop><" + p + "status>HTTP/1.1 200 OK</" + p + "status></" + p + "propstat>")
		} else {
			sb.WriteString("<" + p + "propstat><" + p + "prop><" + p + "getcontentlength/><" + p + "getcontenttype/></" + p + "prop><" + p + "status>HTTP/1.1 404 Not Found</" + p + "status></" + p + "propstat>")
		}
		sb.WriteString("</" + p + "response>")
	}
	write(rel)
	if r.Header.Get("Depth") == "1" && f.dirs[rel] {
		for k := range f.files {
			if parentOf(k) == rel {
				write(k)
			}
		}
		for k := range f.dirs {
			if k != "" && k != rel && parentOf(k) == rel {
				write(k)
			}
		}
	}
	sb.WriteString("</" + p + "multistatus>")
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusMultiStatus)
	_, _ = io.WriteString(w, sb.String())
}

func (f *fakeDAV) setFail(method string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failNext[method] = n
}

func (f *fakeDAV) file(rel string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return string(f.files[rel])
}

func (f *fakeDAV) has(rel string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.files[rel]
	return ok
}

func (f *fakeDAV) te() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.putTE)
}

func (f *fakeDAV) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.files))
	for k := range f.files {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logs) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

func setup(t *testing.T, f *fakeDAV, mod func(*Config, *Options)) (*Client, *logs) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	f.srvURL = srv.URL
	lg := &logs{}
	cfg := Config{URL: srv.URL + strings.TrimSuffix(testPrefix, "/"), User: testUser, Password: testPass}
	o := Options{Logf: lg.logf, Retry: httpx.Backoff{Attempts: 3, Initial: time.Millisecond, Max: 5 * time.Millisecond}}
	if mod != nil {
		mod(&cfg, &o)
	}
	c, err := New(cfg, o)
	if err != nil {
		t.Fatal(err)
	}
	return c, lg
}

func entryPaths(es []Entry) []string {
	out := make([]string, 0, len(es))
	for _, e := range es {
		out = append(out, e.Path)
	}
	return out
}

const rawDir = "Videos/Youtube/Anime[Raw]"

func TestListSpecialChars(t *testing.T) {
	for style := range 3 {
		t.Run(fmt.Sprint("style", style), func(t *testing.T) {
			f := newFake()
			f.style = style
			f.addFile(rawDir+"/a b ä#.mkv", "12345")
			f.addFile(rawDir+"/x?%25.txt", "x")
			f.addFile(rawDir+"/sub dir/inner.txt", "inner")
			f.addFile("top.json", "{}")
			c, _ := setup(t, f, nil)

			es, err := c.List(t.Context(), rawDir)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{rawDir + "/a b ä#.mkv", rawDir + "/sub dir", rawDir + "/x?%25.txt"}
			if got := entryPaths(es); !slices.Equal(got, want) {
				t.Fatalf("paths = %q, want %q", got, want)
			}
			e := es[0]
			if e.Name != "a b ä#.mkv" || e.IsDir || e.Size != 5 || !e.ModTime.Equal(testMod) || e.ETag == "" || e.ContentType != "text/plain" {
				t.Fatalf("file entry = %+v", e)
			}
			if d := es[1]; !d.IsDir || d.Name != "sub dir" || d.Size != 0 {
				t.Fatalf("dir entry = %+v", d)
			}

			root, err := c.List(t.Context(), "")
			if err != nil {
				t.Fatal(err)
			}
			if got := entryPaths(root); !slices.Equal(got, []string{"Videos", "top.json"}) {
				t.Fatalf("root = %q", got)
			}
			n, err := c.Ping(t.Context())
			if err != nil || n != 2 {
				t.Fatalf("Ping = %d, %v", n, err)
			}
		})
	}
}

func TestStat(t *testing.T) {
	f := newFake()
	f.addFile(rawDir+"/a b ä#.mkv", "12345")
	c, _ := setup(t, f, nil)

	e, err := c.Stat(t.Context(), "/"+rawDir+"/a b ä#.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if e.Path != rawDir+"/a b ä#.mkv" || e.Size != 5 || e.IsDir {
		t.Fatalf("entry = %+v", e)
	}
	d, err := c.Stat(t.Context(), rawDir+"/")
	if err != nil || !d.IsDir || d.Name != "Anime[Raw]" {
		t.Fatalf("dir = %+v, %v", d, err)
	}

	_, err = c.Stat(t.Context(), rawDir+"/missing.mkv")
	if !IsNotFound(err) {
		t.Fatalf("want not found, got %v", err)
	}
	if IsNotFound(nil) {
		t.Fatal("IsNotFound(nil)")
	}
}

func TestGet(t *testing.T) {
	f := newFake()
	content := strings.Repeat("0123456789", 100_000)
	f.addFile(rawDir+"/big #1.bin", content)
	c, _ := setup(t, f, nil)

	rc, err := c.Get(t.Context(), rawDir+"/big #1.bin")
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || string(b) != content {
		t.Fatalf("read %d bytes, err %v", len(b), err)
	}

	_, err = c.Get(t.Context(), "nope.txt")
	if !IsNotFound(err) {
		t.Fatalf("want not found, got %v", err)
	}
}

func TestPutCreatesFolders(t *testing.T) {
	f := newFake()
	c, _ := setup(t, f, nil)

	p := "A/B [x]/ä#/c d.txt"
	if err := c.Put(t.Context(), p, bytes.NewReader([]byte("hello")), 5); err != nil {
		t.Fatal(err)
	}
	if f.file(p) != "hello" {
		t.Fatalf("stored = %q", f.file(p))
	}
	if got := f.methods(); !slices.Equal(got, []string{"MKCOL", "MKCOL", "MKCOL", "PUT"}) {
		t.Fatalf("requests = %q", f.requests())
	}

	before := len(f.requests())
	if err := c.Put(t.Context(), "A/B [x]/ä#/second.txt", strings.NewReader("2"), 1); err != nil {
		t.Fatal(err)
	}
	if got := f.requests()[before:]; len(got) != 1 || !strings.HasPrefix(got[0], "PUT ") {
		t.Fatalf("second upload requests = %q", got)
	}

	// unknown size is sent chunked; empty body works
	if err := c.Put(t.Context(), "A/chunked.txt", struct{ io.Reader }{strings.NewReader("chunk")}, -1); err != nil {
		t.Fatal(err)
	}
	if err := c.Put(t.Context(), "A/empty.txt", strings.NewReader(""), 0); err != nil {
		t.Fatal(err)
	}
	if f.file("A/chunked.txt") != "chunk" || !f.has("A/empty.txt") {
		t.Fatalf("files = %v", f.snapshot())
	}
	if f.te()[len(f.te())-2] != "chunked" {
		t.Fatalf("transfer encodings = %q", f.te())
	}
}

func TestPutAfterFolderRemovedOnServer(t *testing.T) {
	f := newFake()
	c, _ := setup(t, f, nil)
	if err := c.Put(t.Context(), "X/Y/a.txt", strings.NewReader("a"), 1); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.removeTree("X")
	f.mu.Unlock()
	if err := c.Put(t.Context(), "X/Y/b.txt", strings.NewReader("b"), 1); err != nil {
		t.Fatal(err)
	}
	if f.file("X/Y/b.txt") != "b" {
		t.Fatalf("files = %v", f.snapshot())
	}
}

func TestPutFile(t *testing.T) {
	f := newFake()
	c, _ := setup(t, f, nil)
	local := filepath.Join(t.TempDir(), "in.mkv")
	if err := os.WriteFile(local, []byte("video-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.setFail("PUT", 1)
	if err := c.PutFile(t.Context(), rawDir+"/out [1].mkv", local); err != nil {
		t.Fatal(err)
	}
	if f.file(rawDir+"/out [1].mkv") != "video-data" {
		t.Fatalf("files = %v", f.snapshot())
	}
	if f.te()[0] != "" {
		t.Fatalf("PutFile must send Content-Length, transfer encoding %q", f.te()[0])
	}
	if err := c.PutFile(t.Context(), "x", filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("expected error for missing local file")
	}
}

func TestDelete(t *testing.T) {
	f := newFake()
	f.addFile("d/a#.txt", "a")
	c, _ := setup(t, f, nil)
	if err := c.Delete(t.Context(), "d/a#.txt"); err != nil {
		t.Fatal(err)
	}
	if f.has("d/a#.txt") {
		t.Fatal("file still there")
	}
	if err := c.Delete(t.Context(), "d/a#.txt"); err != nil {
		t.Fatalf("deleting a missing file: %v", err)
	}
	if err := c.Delete(t.Context(), ""); err == nil {
		t.Fatal("deleting the base folder must fail")
	}
}

func TestMove(t *testing.T) {
	f := newFake()
	f.addFile("in/a ä.txt", "A")
	f.addFile("in/b.txt", "B")
	c, _ := setup(t, f, nil)

	if err := c.Move(t.Context(), "in/a ä.txt", "out/[new]/a #2.txt", false); err != nil {
		t.Fatal(err)
	}
	if f.file("out/[new]/a #2.txt") != "A" || f.has("in/a ä.txt") {
		t.Fatalf("files = %v", f.snapshot())
	}

	err := c.Move(t.Context(), "in/b.txt", "out/[new]/a #2.txt", false)
	if se, ok := httpx.AsStatus(err); !ok || se.Status != http.StatusPreconditionFailed {
		t.Fatalf("want 412, got %v", err)
	}
	if err := c.Move(t.Context(), "in/b.txt", "out/[new]/a #2.txt", true); err != nil {
		t.Fatal(err)
	}
	if f.file("out/[new]/a #2.txt") != "B" {
		t.Fatalf("files = %v", f.snapshot())
	}
	if err := c.Move(t.Context(), "in/missing", "x", true); !IsNotFound(err) {
		t.Fatalf("want not found, got %v", err)
	}
}

func TestDryRun(t *testing.T) {
	f := newFake()
	f.addFile("d/a.txt", "a")
	c, lg := setup(t, f, func(_ *Config, o *Options) { o.DryRun = true })

	if _, err := c.List(t.Context(), "d"); err != nil {
		t.Fatal(err)
	}
	rc, err := c.Get(t.Context(), "d/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	_ = rc.Close()

	local := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(local, []byte("123"), 0o600); err != nil {
		t.Fatal(err)
	}
	checks := []error{
		c.Put(t.Context(), "n/x.txt", strings.NewReader("x"), 1),
		c.PutFile(t.Context(), "n/y.txt", local),
		c.MkdirAll(t.Context(), "n/m"),
		c.Delete(t.Context(), "d/a.txt"),
		c.Move(t.Context(), "d/a.txt", "n/a.txt", true),
	}
	for i, err := range checks {
		if err != nil {
			t.Fatalf("op %d: %v", i, err)
		}
	}
	if got := f.methods(); !slices.Equal(got, []string{"PROPFIND", "GET"}) {
		t.Fatalf("requests = %q", f.requests())
	}
	l := lg.all()
	for _, want := range []string{"Dry-Run: würde hochladen: n/x.txt", "Dry-Run: würde hochladen: n/y.txt", "Dry-Run: würde Ordner anlegen: n/m", "Dry-Run: würde löschen: d/a.txt", "Dry-Run: würde verschieben: d/a.txt → n/a.txt"} {
		if !strings.Contains(l, want) {
			t.Errorf("log misses %q:\n%s", want, l)
		}
	}
}

func TestWrongPassword(t *testing.T) {
	f := newFake()
	c, lg := setup(t, f, func(cfg *Config, _ *Options) { cfg.Password = "wrong-pw-value" })

	_, err := c.List(t.Context(), "")
	se, ok := httpx.AsStatus(err)
	if !ok || se.Status != http.StatusUnauthorized {
		t.Fatalf("want 401, got %v", err)
	}
	if strings.Contains(err.Error(), "wrong-pw-value") || strings.Contains(se.Error(), "wrong-pw-value") {
		t.Fatalf("password in error: %s", err)
	}
	if se.Reason != "NotAuthenticated" {
		t.Fatalf("reason = %q", se.Reason)
	}
	if lg.all() != "" {
		t.Fatalf("401 must not be retried: %s", lg.all())
	}
	if err := c.Put(t.Context(), "a.txt", strings.NewReader("a"), 1); err == nil {
		t.Fatal("expected error")
	}
}

func TestRetry(t *testing.T) {
	f := newFake()
	f.addFile("a.txt", "a")
	c, lg := setup(t, f, nil)

	f.setFail("PROPFIND", 2)
	es, err := c.List(t.Context(), "")
	if err != nil || len(es) != 1 {
		t.Fatalf("List = %v, %v", es, err)
	}
	if got := strings.Count(lg.all(), "neuer Versuch"); got != 2 {
		t.Fatalf("retry logs = %d:\n%s", got, lg.all())
	}

	f.setFail("GET", 1)
	rc, err := c.Get(t.Context(), "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	_ = rc.Close()

	f.setFail("PROPFIND", 5)
	_, err = c.List(t.Context(), "")
	if se, ok := httpx.AsStatus(err); !ok || se.Status != http.StatusServiceUnavailable {
		t.Fatalf("want 503 after attempts, got %v", err)
	}
}

func TestPutNonSeekableNotRetried(t *testing.T) {
	f := newFake()
	c, _ := setup(t, f, nil)

	f.setFail("PUT", 1)
	err := c.Put(t.Context(), "a.txt", struct{ io.Reader }{strings.NewReader("abc")}, 3)
	if se, ok := httpx.AsStatus(err); !ok || se.Status != http.StatusServiceUnavailable {
		t.Fatalf("want 503, got %v", err)
	}
	if got := f.methods(); !slices.Equal(got, []string{"PUT"}) {
		t.Fatalf("requests = %q", f.requests())
	}

	f.setFail("PUT", 1)
	r := strings.NewReader("xxabc")
	_, _ = r.Seek(2, io.SeekStart)
	if err := c.Put(t.Context(), "b.txt", r, 3); err != nil {
		t.Fatal(err)
	}
	if f.file("b.txt") != "abc" {
		t.Fatalf("seekable retry stored %q", f.file("b.txt"))
	}
}

func TestValidation(t *testing.T) {
	for _, u := range []string{"", "ftp://x/y", "https://user:pw@cloud.example.com/dav/", "https:///nohost", "https://x/dav?x=1"} {
		_, err := New(Config{URL: u}, Options{})
		if err == nil {
			t.Errorf("New(%q) should fail", u)
		} else if strings.Contains(err.Error(), "pw@") {
			t.Errorf("credentials in error: %s", err)
		}
	}
	c, err := New(Config{URL: "https://cloud.example.com/remote.php/dav/files/m%20x"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if c.baseURL != "https://cloud.example.com/remote.php/dav/files/m%20x/" || c.basePath != "/remote.php/dav/files/m x/" {
		t.Fatalf("base = %q %q", c.baseURL, c.basePath)
	}
	if got := c.urlFor("a b/[Raw]#?%ä", false); got != "https://cloud.example.com/remote.php/dav/files/m%20x/a%20b/%5BRaw%5D%23%3F%25%C3%A4" {
		t.Fatalf("urlFor = %q", got)
	}
	ctx := context.Background()
	if _, err := c.Stat(ctx, "a/../b"); err == nil {
		t.Fatal(".. must be rejected")
	}
	if err := c.Put(ctx, "../x", strings.NewReader(""), 0); err == nil {
		t.Fatal(".. must be rejected")
	}
}

// A redirect must not turn a write into a GET that reports success.
func TestWriteRedirectFails(t *testing.T) {
	var got []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.Method+" "+r.URL.Path)
		mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/old/") {
			http.Redirect(w, r, "/new/"+strings.TrimPrefix(r.URL.Path, "/old/"), http.StatusMovedPermanently)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	c, err := New(Config{URL: srv.URL + "/old/", User: "u", Password: "p"}, Options{Retry: httpx.Backoff{Attempts: 1}})
	if err != nil {
		t.Fatal(err)
	}
	c.dirs.Store("d", struct{}{})
	err = c.Put(t.Context(), "d/a.mp4", strings.NewReader("abc"), 3)
	if se, ok := httpx.AsStatus(err); !ok || se.Status != http.StatusMovedPermanently {
		t.Fatalf("Put: want 301 error, got %v", err)
	}
	if err := c.Delete(t.Context(), "x"); err == nil {
		t.Fatal("Delete: redirect must fail")
	}
	for _, r := range got {
		if strings.HasPrefix(r, "GET ") {
			t.Fatalf("redirect followed: %q", got)
		}
	}
}

func TestDeleteMultiStatusFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:"><d:response><d:href>/dav/x/locked</d:href><d:status>HTTP/1.1 423 Locked</d:status></d:response></d:multistatus>`))
	}))
	t.Cleanup(srv.Close)
	c, err := New(Config{URL: srv.URL + "/dav/"}, Options{Retry: httpx.Backoff{Attempts: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(t.Context(), "x"); err == nil {
		t.Fatal("Delete with 207 must fail")
	}
	if err := c.Move(t.Context(), "x", "y", false); err == nil {
		t.Fatal("Move with 207 must fail")
	}
}

// The server answers before reading the body; the retry must send the whole file again, unaffected by the
// transport still reading the first attempt's body (run with -race).
func TestPutRetryEarlyResponse(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789abcdef"), 1<<18)
	var mu sync.Mutex
	attempts := 0
	var stored []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		n := attempts
		mu.Unlock()
		if n == 1 {
			w.Header().Set("Connection", "close")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		stored = b
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(srv.Close)
	c, err := New(Config{URL: srv.URL + "/dav/"}, Options{Retry: httpx.Backoff{Attempts: 3, Initial: time.Millisecond}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "f.bin")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.PutFile(t.Context(), "f.bin", path); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if attempts != 2 || !bytes.Equal(stored, data) {
		t.Fatalf("attempts %d, stored %d bytes, want %d", attempts, len(stored), len(data))
	}
}

func TestDryRunDrainsPipe(t *testing.T) {
	f := newFake()
	c, _ := setup(t, f, func(_ *Config, o *Options) { o.DryRun = true })
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		_, err := pw.Write(bytes.Repeat([]byte("x"), 1<<20))
		_ = pw.Close()
		done <- err
	}()
	if err := c.Put(t.Context(), "p.bin", pr, -1); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("writer blocked")
	}
	if len(f.requests()) != 0 {
		t.Fatalf("dry-run sent %q", f.requests())
	}
}
