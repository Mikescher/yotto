package connections

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"yotto/db"
	"yotto/models"
	"yotto/services/events"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/scn"
)

func setup(t *testing.T) (*db.Database, *Service) {
	return setupSCN(t, func(ctx context.Context, key string, m SCNMessage) (scn.MessageResponse, error) {
		t.Fatal("unexpected SCN send")
		return scn.MessageResponse{}, nil
	})
}

func setupSCN(t *testing.T, send SCNSender) (*db.Database, *Service) {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d, New(d, events.New(d, nil), Config{DataDir: t.TempDir(), SCNSender: send})
}

func create(t *testing.T, s *Service, typ models.ConnectionType, name string, values map[string]string) models.Connection {
	t.Helper()
	c, err := s.Create(context.Background(), typ, name, values, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func test(t *testing.T, s *Service, id models.ConnectionID) TestResult {
	t.Helper()
	res, err := s.Test(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func expect(t *testing.T, res TestResult, ok bool, msg string) {
	t.Helper()
	if res.OK != ok || !strings.Contains(res.Message, msg) {
		t.Fatalf("test result %+v, want ok=%v with %q", res, ok, msg)
	}
}

func TestSecretsAndEvents(t *testing.T) {
	ctx := context.Background()
	d, s := setup(t)
	if _, err := s.Create(ctx, models.ConnectionTypeWebDAV, "Cloud", map[string]string{"url": "https://cloud.example/dav/", "user": "u"}, nil); err == nil {
		t.Fatal("missing password accepted")
	}
	if _, err := s.Create(ctx, models.ConnectionTypeWebDAV, "Cloud", map[string]string{"url": "ftp://x", "user": "u", "password": "p"}, nil); err == nil {
		t.Fatal("ftp url accepted")
	}
	c := create(t, s, models.ConnectionTypeWebDAV, "Cloud", map[string]string{"url": "https://cloud.example/dav/", "user": "u", "password": "geheim-1"})
	if _, err := s.Create(ctx, models.ConnectionTypeSCN, "Cloud", map[string]string{"key": "k"}, nil); err == nil {
		t.Fatal("duplicate name accepted")
	}

	// an empty secret keeps the stored one
	changed, err := s.Update(ctx, c.ID, "Cloud", map[string]string{"url": "https://cloud.example/dav/", "user": "u2"}, nil)
	if err != nil || !changed {
		t.Fatalf("update: %v %v", changed, err)
	}
	cfg, _, err := Load[WebDAVConfig](ctx, s, c.ID, models.ConnectionTypeWebDAV)
	if err != nil || cfg.Password != "geheim-1" || cfg.User != "u2" {
		t.Fatalf("config: %+v %v", cfg, err)
	}
	if changed, err := s.Update(ctx, c.ID, "Cloud", map[string]string{"url": "https://cloud.example/dav/", "user": "u2"}, nil); err != nil || changed {
		t.Fatalf("no-op update: %v %v", changed, err)
	}
	if _, err := s.Update(ctx, c.ID, "Cloud", map[string]string{"url": "https://cloud.example/dav/", "user": "u2", "password": "geheim-2"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Git(ctx, c.ID); err == nil {
		t.Fatal("WebDAV connection read as Git")
	}

	evs, err := d.ListRecentEvents(ctx, 10)
	if err != nil || len(evs) != 3 {
		t.Fatalf("events: %d %v", len(evs), err)
	}
	for _, e := range evs {
		if strings.Contains(e.Text, "geheim") || (e.Details != nil && strings.Contains(*e.Details, "geheim")) {
			t.Fatalf("secret in event: %+v", e)
		}
	}
}

func TestDeleteBlockedWhileUsed(t *testing.T) {
	ctx := context.Background()
	_, s := setup(t)
	c := create(t, s, models.ConnectionTypeSCN, "SCN", map[string]string{"key": "k"})
	used := true
	s.RegisterUsage(func(context.Context) ([]Usage, error) {
		if !used {
			return nil, nil
		}
		return []Usage{{ConnectionID: c.ID, Label: "Benachrichtigungen"}}, nil
	})
	if err := s.Delete(ctx, c.ID, nil); err == nil || !strings.Contains(err.Error(), "Benachrichtigungen") {
		t.Fatalf("delete while used: %v", err)
	}
	used = false
	if err := s.Delete(ctx, c.ID, nil); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.List(ctx); len(list) != 0 {
		t.Fatal("not deleted")
	}
}

const davListing = `<?xml version="1.0"?>
<d:multistatus xmlns:d="DAV:">
 <d:response><d:href>/dav/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
 <d:response><d:href>/dav/Videos/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
 <d:response><d:href>/dav/a.txt</d:href><d:propstat><d:prop><d:resourcetype/><d:getcontentlength>3</d:getcontentlength></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
</d:multistatus>`

func TestWebDAV(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "mike" || p != "app-pass" {
			w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method != "PROPFIND" || r.URL.Path != "/dav/" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(davListing))
	}))
	defer srv.Close()
	ctx := context.Background()
	_, s := setup(t)

	ok := create(t, s, models.ConnectionTypeWebDAV, "ok", map[string]string{"url": srv.URL + "/dav/", "user": "mike", "password": "app-pass"})
	expect(t, test(t, s, ok.ID), true, "2 Einträge")
	c, _ := s.Get(ctx, ok.ID)
	if c.LastTestOK == nil || !*c.LastTestOK || c.LastTestAt == nil || !strings.Contains(*c.LastTestResult, "2 Einträge") {
		t.Fatalf("stored result: %+v", c)
	}

	bad := create(t, s, models.ConnectionTypeWebDAV, "bad", map[string]string{"url": srv.URL + "/dav/", "user": "mike", "password": "falsch"})
	res := test(t, s, bad.ID)
	expect(t, res, false, "Benutzername oder Passwort falsch")
	if strings.Contains(res.Message, "falsch\"") || strings.Contains(res.Message, srv.URL) {
		t.Fatalf("message leaks details: %q", res.Message)
	}

	missing := create(t, s, models.ConnectionTypeWebDAV, "missing", map[string]string{"url": srv.URL + "/nope/", "user": "mike", "password": "app-pass"})
	expect(t, test(t, s, missing.ID), false, "Ordner nicht gefunden")

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	refused := create(t, s, models.ConnectionTypeWebDAV, "refused", map[string]string{"url": "http://" + addr + "/dav/", "user": "mike", "password": "app-pass"})
	expect(t, test(t, s, refused.ID), false, "Verbindung abgelehnt")
}

func TestSCN(t *testing.T) {
	var got []SCNMessage
	_, s := setupSCN(t, func(ctx context.Context, key string, m SCNMessage) (scn.MessageResponse, error) {
		if key != "send-key" {
			return scn.MessageResponse{}, exerr.New(scn.ErrAuthFailed, "Failed to authenticate user").Build()
		}
		got = append(got, m)
		return scn.MessageResponse{Success: true, SCNMessageID: "1"}, nil
	})

	ok := create(t, s, models.ConnectionTypeSCN, "ok", map[string]string{"key": "send-key"})
	expect(t, test(t, s, ok.ID), true, "Testnachricht gesendet (Kanal YOTTO)")
	if len(got) != 1 || got[0].Channel != "YOTTO" || got[0].SenderName != "yotto" {
		t.Fatalf("sent: %+v", got)
	}
	bad := create(t, s, models.ConnectionTypeSCN, "bad", map[string]string{"key": "wrong"})
	expect(t, test(t, s, bad.ID), false, "SCN-Key ungültig")
}

func gitT(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestGit(t *testing.T) {
	base := t.TempDir()
	remote := filepath.Join(base, "order.git")
	gitT(t, base, "init", "--bare", "-b", "master", remote)
	_, s := setup(t)

	empty := create(t, s, models.ConnectionTypeGit, "empty", map[string]string{"remote": remote})
	expect(t, test(t, s, empty.ID), true, "gibt es noch nicht")

	work := filepath.Join(base, "work")
	gitT(t, base, "clone", remote, work)
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitT(t, work, "add", "a.txt")
	gitT(t, work, "commit", "-m", "init")
	gitT(t, work, "push", "origin", "HEAD:master")
	expect(t, test(t, s, empty.ID), true, "Branch master auf ")

	missing := create(t, s, models.ConnectionTypeGit, "missing", map[string]string{"remote": filepath.Join(base, "nope.git")})
	expect(t, test(t, s, missing.ID), false, "Repository nicht gefunden")

	if _, err := s.Create(context.Background(), models.ConnectionTypeGit, "creds", map[string]string{"remote": "https://user:pw@example.com/x.git"}, nil); err == nil {
		t.Fatal("credentials in remote accepted")
	}

	// key generation: only the public key is exposed, the key file of the test is removed again
	info, err := s.GenerateGitKey(context.Background(), empty.ID, nil)
	if err != nil || !strings.HasPrefix(info.PublicKey, "ssh-ed25519 ") {
		t.Fatalf("key: %+v %v", info, err)
	}
	cfg, err := s.Git(context.Background(), empty.ID)
	if err != nil || !strings.Contains(cfg.SSHKey, "OPENSSH PRIVATE KEY") || cfg.Branch != DefaultBranch {
		t.Fatalf("git config: %v", err)
	}
	expect(t, test(t, s, empty.ID), true, "Branch master auf ")
	entries, _ := os.ReadDir(filepath.Join(s.conf.DataDir, "git"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "test_") {
			t.Fatalf("key file left behind: %s", e.Name())
		}
	}
}

func TestYouTube(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") != "" {
			t.Error("key in query")
		}
		switch r.Header.Get("X-Goog-Api-Key") {
		case "good":
			_, _ = w.Write([]byte(`{"items":[{"id":"jNQXAC9IVRw"}]}`))
		case "quota":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":403,"message":"quota","errors":[{"reason":"quotaExceeded"}]}}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":400,"message":"API key not valid. Please pass a valid API key.","errors":[{"reason":"badRequest"}],"status":"INVALID_ARGUMENT"}}`))
		}
	}))
	defer srv.Close()
	_, s := setup(t)
	for key, want := range map[string]string{"good": "API-Key gültig", "quota": "Kontingent", "wrong": "API-Key ungültig"} {
		c := create(t, s, models.ConnectionTypeYouTube, key, map[string]string{"api_key": key, "base_url": srv.URL})
		expect(t, test(t, s, c.ID), key == "good", want)
	}
}

func TestLLM(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch {
		case r.Header.Get("Authorization") != "Bearer sk-good":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"Incorrect API key provided","type":"invalid_request_error","code":"invalid_api_key"}}`))
		case body["model"] != "mini":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"message":"The model does not exist","type":"invalid_request_error","code":"model_not_found"}}`))
		default:
			_, _ = w.Write([]byte(`{"model":"mini","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"{\"ok\":true}"}}],"usage":{"prompt_tokens":5,"completion_tokens":3}}`))
		}
	}))
	defer srv.Close()
	_, s := setup(t)
	for name, v := range map[string][3]string{
		"ok":    {"sk-good", "mini", "Modell mini antwortet"},
		"key":   {"sk-bad", "mini", "API-Key ungültig"},
		"model": {"sk-good", "maxi", "Modell nicht gefunden"},
	} {
		c := create(t, s, models.ConnectionTypeLLM, name, map[string]string{"api_key": v[0], "model": v[1], "base_url": srv.URL + "/v1"})
		res := test(t, s, c.ID)
		expect(t, res, name == "ok", v[2])
		if strings.Contains(res.Message, v[0]) {
			t.Fatalf("key in message: %q", res.Message)
		}
	}
}
