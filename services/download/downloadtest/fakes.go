// Package downloadtest has in-memory fakes of the services a download talks to (WebDAV, SCN) for tests.
package downloadtest

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
)

// DAV is an in-memory WebDAV server: a folder tree below /dav/, user "mike", password "pw".
type DAV struct {
	srv      *httptest.Server
	mu       sync.Mutex
	files    map[string][]byte
	dirs     map[string]bool
	puts     []string
	failGets map[string]int
}

func NewDAV(t *testing.T) *DAV {
	f := &DAV{files: map[string][]byte{}, dirs: map[string]bool{"": true}, failGets: map[string]int{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func parentOf(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[:i]
	}
	return ""
}

func (f *DAV) Add(rel string, content []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[rel] = content
	for p := parentOf(rel); p != ""; p = parentOf(p) {
		f.dirs[p] = true
	}
}

func (f *DAV) relOf(p string) string {
	return strings.Trim(strings.TrimPrefix(p, "/dav"), "/")
}

func (f *DAV) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u, p, ok := r.BasicAuth(); !ok || u != "mike" || p != "pw" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	rel := f.relOf(r.URL.Path)
	switch r.Method {
	case "PROPFIND":
		_, _ = io.Copy(io.Discard, r.Body)
		if !f.dirs[rel] && f.files[rel] == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var sb strings.Builder
		sb.WriteString(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:">`)
		entry := func(p string, dir bool) {
			href := "/dav/" + (&url.URL{Path: p}).EscapedPath()
			rt := "<d:resourcetype/>"
			if dir {
				href += "/"
				rt = "<d:resourcetype><d:collection/></d:resourcetype>"
			}
			sb.WriteString("<d:response><d:href>" + href + "</d:href><d:propstat><d:prop>" + rt +
				"</d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>")
		}
		entry(rel, f.dirs[rel])
		if r.Header.Get("Depth") == "1" {
			for p := range f.files {
				if parentOf(p) == rel {
					entry(p, false)
				}
			}
		}
		sb.WriteString("</d:multistatus>")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, sb.String())
	case http.MethodGet:
		if code := f.failGets[rel]; code != 0 {
			w.WriteHeader(code)
			return
		}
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
		b, _ := io.ReadAll(r.Body)
		f.files[rel] = b
		f.puts = append(f.puts, rel)
		w.WriteHeader(http.StatusCreated)
	case "MKCOL":
		if f.dirs[rel] {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if !f.dirs[parentOf(rel)] {
			w.WriteHeader(http.StatusConflict)
			return
		}
		f.dirs[rel] = true
		w.WriteHeader(http.StatusCreated)
	case "MOVE":
		du, err := url.Parse(r.Header.Get("Destination"))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		dst := f.relOf(du.Path)
		b, ok := f.files[rel]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if _, exists := f.files[dst]; exists && r.Header.Get("Overwrite") == "F" {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		delete(f.files, rel)
		f.files[dst] = b
		w.WriteHeader(http.StatusCreated)
	case http.MethodDelete:
		if _, ok := f.files[rel]; !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		delete(f.files, rel)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *DAV) PutCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.puts)
}

func (f *DAV) File(rel string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.files[rel]
	return b, ok
}

func (f *DAV) List(dir string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var res []string
	for p := range f.files {
		if parentOf(p) == dir {
			res = append(res, p[len(dir)+1:])
		}
	}
	slices.Sort(res)
	return res
}

type SCN struct {
	srv      *httptest.Server
	mu       sync.Mutex
	messages []map[string]any
	seen     map[string]bool
}

func NewSCN(t *testing.T) *SCN {
	f := &SCN{seen: map[string]bool{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		id, _ := body["msg_id"].(string)
		suppress := f.seen[id]
		if !suppress {
			f.seen[id] = true
			f.messages = append(f.messages, body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "suppress_send": suppress, "scn_msg_id": "M"})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *SCN) Titles(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var res []string
	for _, m := range f.messages {
		if s, _ := m["title"].(string); strings.HasPrefix(s, prefix) {
			res = append(res, s)
		}
	}
	return res
}

// URL is the WebDAV base URL of a connection.
func (f *DAV) URL() string {
	return f.srv.URL + "/dav/"
}

// FailGet makes GET of rel answer with status code.
func (f *DAV) FailGet(rel string, code int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failGets[rel] = code
}

// URL is the server URL of an SCN connection.
func (f *SCN) URL() string {
	return f.srv.URL + "/"
}
