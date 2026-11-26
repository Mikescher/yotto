// Package nonet keeps test binaries off the network: only loopback connections get through.
// Import it from _test.go files only; every test package calls Main from its TestMain.
package nonet

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	installOnce sync.Once

	mu      sync.Mutex
	blocked []string
)

// Main installs the guard, runs the tests and fails the binary if anything tried to leave the machine,
// also when the caller swallowed the error (e.g. a notification sent from a background job).
func Main(m *testing.M) {
	Install()
	code := m.Run()
	if b := Blocked(); len(b) > 0 {
		fmt.Fprintf(os.Stderr, "nonet: %d outgoing connection(s) blocked, tests must not use the network:\n", len(b))
		for _, a := range b {
			fmt.Fprintf(os.Stderr, "  %s\n", a)
		}
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

// Install replaces http.DefaultTransport and net.DefaultResolver and restricts subprocesses (git, yt-dlp, ffmpeg)
// through their environment. Transports cloned from http.DefaultTransport afterwards inherit the guard.
func Install() {
	installOnce.Do(func() {
		dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.Proxy = nil
		tr.DialTLSContext = nil
		tr.DialContext = func(ctx context.Context, network string, addr string) (net.Conn, error) {
			if err := Check(network, addr); err != nil {
				return nil, err
			}
			return dialer.DialContext(ctx, network, addr)
		}
		http.DefaultTransport = tr

		// Every DNS query is refused, also to a stub resolver on 127.0.0.53; /etc/hosts still answers.
		net.DefaultResolver = &net.Resolver{
			PreferGo: true,
			Dial: func(ctx context.Context, network string, addr string) (net.Conn, error) {
				return nil, block("DNS query via " + addr)
			},
		}

		for k, v := range map[string]string{
			"GIT_ALLOW_PROTOCOL": "file",
			// port 9 (discard) on loopback: proxy-aware tools fail fast instead of reaching the internet
			"http_proxy": "http://127.0.0.1:9", "https_proxy": "http://127.0.0.1:9", "all_proxy": "http://127.0.0.1:9",
			"HTTP_PROXY": "http://127.0.0.1:9", "HTTPS_PROXY": "http://127.0.0.1:9", "ALL_PROXY": "http://127.0.0.1:9",
			"no_proxy": "localhost,127.0.0.1,::1", "NO_PROXY": "localhost,127.0.0.1,::1",
		} {
			_ = os.Setenv(k, v)
		}
	})
}

// Check returns an error unless addr (host:port) is a loopback address.
func Check(network string, addr string) error {
	if !strings.HasPrefix(network, "tcp") && !strings.HasPrefix(network, "udp") {
		return nil
	}
	host, _, err := net.SplitHostPort(addr)
	if err == nil {
		if host == "localhost" {
			return nil
		}
		if ip, err := netip.ParseAddr(host); err == nil && ip.Unmap().IsLoopback() {
			return nil
		}
	}
	return block(network + " " + addr)
}

func block(what string) error {
	mu.Lock()
	blocked = append(blocked, what)
	mu.Unlock()
	return fmt.Errorf("nonet: blocked %s: tests must not connect to anything but loopback", what)
}

// Blocked lists the connection attempts refused so far.
func Blocked() []string {
	mu.Lock()
	defer mu.Unlock()
	return append([]string(nil), blocked...)
}
