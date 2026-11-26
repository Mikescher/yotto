package nonet

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) { Main(m) }

// forget drops the attempts a test provoked on purpose, so Main does not fail the binary for them.
func forget(t *testing.T, n int) {
	t.Helper()
	mu.Lock()
	defer mu.Unlock()
	if len(blocked) != n {
		t.Errorf("blocked %d attempts, want %d: %v", len(blocked), n, blocked)
	}
	blocked = nil
}

func TestExternalIsBlocked(t *testing.T) {
	for _, u := range []string{"http://192.0.2.1/", "https://simplecloudnotifier.de/", "http://[2001:db8::1]:8080/"} {
		resp, err := http.Get(u)
		if err == nil {
			_ = resp.Body.Close()
			t.Fatalf("%s: request went through", u)
		}
		if !strings.Contains(err.Error(), "nonet: blocked") {
			t.Errorf("%s: %v", u, err)
		}
	}
	forget(t, 3)

	resp, err := (&http.Client{Transport: http.DefaultTransport.(*http.Transport).Clone()}).Get("http://192.0.2.1/")
	if err == nil {
		_ = resp.Body.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "nonet: blocked") {
		t.Errorf("cloned transport: %v", err)
	}
	forget(t, 1)

	if _, err := net.DefaultResolver.LookupHost(context.Background(), "example.com"); err == nil {
		t.Error("DNS lookup went through")
	}
	if len(Blocked()) == 0 {
		t.Error("DNS lookup not recorded")
	}
	forget(t, len(Blocked()))
}

func TestLoopbackWorks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") }))
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if b, _ := io.ReadAll(resp.Body); string(b) != "ok" {
		t.Fatalf("body %q", b)
	}
	for _, a := range []string{"127.0.0.1:80", "[::1]:80", "localhost:80", "127.1.2.3:80"} {
		if err := Check("tcp", a); err != nil {
			t.Errorf("%s: %v", a, err)
		}
	}
	forget(t, 0)
}

// Every test package must install the guard, and no production package may import it.
func TestEveryTestPackageUsesGuard(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	type pkg struct{ hasTests, hasMain bool }
	pkgs := map[string]*pkg{}
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && (strings.HasPrefix(d.Name(), "_") || strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || d.Name() == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, filepath.Dir(path))
		if pkgs[rel] == nil {
			pkgs[rel] = &pkg{}
		}
		if !strings.HasSuffix(path, "_test.go") {
			if strings.Contains(string(src), `"yotto/internal/nonet"`) {
				t.Errorf("%s: production code imports nonet", path)
			}
			return nil
		}
		pkgs[rel].hasTests = true
		pkgs[rel].hasMain = pkgs[rel].hasMain || strings.Contains(string(src), "nonet.Main(m)") || rel == filepath.Join("internal", "nonet")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for rel, p := range pkgs {
		if p.hasTests && !p.hasMain {
			t.Errorf("%s: TestMain must call nonet.Main(m)", rel)
		}
	}
}
