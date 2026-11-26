package api

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"yotto/models"
)

func TestHLS(t *testing.T) {
	for _, p := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skip(p + " not installed")
		}
	}
	if _, err := os.Stat("/proc/self/cmdline"); err != nil {
		t.Skip("needs /proc")
	}
	c, _, app := setupApp(t)
	pid, _ := libraryFixture(t, app)
	ctx := context.Background()
	lib, err := app.DB.GetPlaylistLibrary(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}

	// long enough that the encoder (30 s burst, then 1.5 × real time) is still running during the test
	name := "hls-" + strings.ReplaceAll(t.Name(), "/", "_") + ".mkv"
	cmd := exec.Command("ffmpeg", "-v", "error", "-nostdin", "-y", "-f", "lavfi", "-i", "testsrc2=duration=300:size=640x360:rate=5",
		"-f", "lavfi", "-i", "sine=duration=300:sample_rate=8000", "-c:v", "mpeg4", "-q:v", "20", "-c:a", "mp2", "-shortest", name)
	cmd.Dir = lib.Path
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, out)
	}
	writeFile(t, filepath.Join(lib.Path, strings.TrimSuffix(name, ".mkv")+".info.json"), `{"id":"hls1","title":"HLS","duration":300}`)
	if _, err := app.Library.Scan(ctx, pid, nil); err != nil {
		t.Fatal(err)
	}
	v := videoByFile(t, app, pid, name)
	acc, err := app.DB.GetFirstAdmin(ctx)
	if err != nil || acc == nil {
		t.Fatal(acc, err)
	}

	r := c.r
	if _, err := r.ListenAndServe(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.httpServer.Close() })
	base := "http://127.0.0.1:" + r.Port()

	// no cookie: the signed playlist URL alone must reach every segment
	type reply struct {
		code   int
		header http.Header
		body   []byte
	}
	get := func(u string) reply {
		t.Helper()
		resp, err := http.Get(base + u)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return reply{resp.StatusCode, resp.Header, b}
	}
	var signedPlaylist string
	playlist := func() []string {
		t.Helper()
		if signedPlaylist == "" {
			signedPlaylist = app.MediaURLs.Sign("/media/hls/"+string(v.ID)+"/index.m3u8", *acc)
		}
		resp := get(signedPlaylist)
		if resp.code != http.StatusOK || resp.header.Get("Content-Type") != "application/vnd.apple.mpegurl" ||
			resp.header.Get("Cache-Control") != "no-store" {
			t.Fatalf("playlist: %d %v", resp.code, resp.header)
		}
		var segs []string
		sc := bufio.NewScanner(bytes.NewReader(resp.body))
		for sc.Scan() {
			if l := sc.Text(); l != "" && !strings.HasPrefix(l, "#") {
				segs = append(segs, l)
			}
		}
		return segs
	}
	signedPlaylist = app.MediaURLs.Sign("/media/hls/"+string(v.ID)+"/index.m3u8", *acc)
	// a fresh signature from the handler would carry a later expiry
	time.Sleep(1100 * time.Millisecond)
	segs := playlist()
	if len(segs) != 50 {
		t.Fatalf("%d segments for 300 s", len(segs))
	}
	u, err := url.Parse(segs[0])
	if err != nil || !strings.HasPrefix(u.Path, "/media/hls/"+string(v.ID)+"/") || u.Query().Get("s") == "" {
		t.Fatalf("segment URI %q", segs[0])
	}
	// the playlist passes its own signature on: a link cannot renew itself, and it opens nothing but this video's HLS
	pu, _ := url.Parse(signedPlaylist)
	if u.Query().Get("e") != pu.Query().Get("e") || u.Query().Get("s") != pu.Query().Get("s") {
		t.Errorf("segment signature %q differs from the playlist's %q", u.RawQuery, pu.RawQuery)
	}
	for _, p := range []string{"/media/file/", "/media/download/", "/media/live/", "/media/thumb/"} {
		if resp := get(p + string(v.ID) + "?" + u.RawQuery); resp.code != http.StatusForbidden {
			t.Errorf("HLS signature on %s: %d", p, resp.code)
		}
	}

	resp := get(segs[0])
	if resp.code != http.StatusOK || resp.header.Get("Content-Type") != "video/mp2t" || len(resp.body) == 0 || resp.body[0] != 0x47 ||
		resp.header.Get("Content-Length") != strconv.Itoa(len(resp.body)) {
		t.Fatalf("segment 0: %d %v (%d bytes)", resp.code, resp.header, len(resp.body))
	}
	if n := ffmpegProcesses(t, name); n != 1 || app.Media.LiveRunning() != 1 {
		t.Fatalf("%d encoders, %d live slots", n, app.Media.LiveRunning())
	}
	if resp := get(segs[1]); resp.code != http.StatusOK {
		t.Fatalf("segment 1: %d", resp.code)
	}
	// a seek far ahead restarts the session's encoder there instead of starting a second one
	if resp := get(segs[40]); resp.code != http.StatusOK {
		t.Fatalf("segment 40: %d", resp.code)
	}
	if n := ffmpegProcesses(t, name); n != 1 || app.Media.LiveRunning() != 1 {
		t.Fatalf("after a seek: %d encoders, %d live slots", n, app.Media.LiveRunning())
	}

	bad := []string{
		strings.Replace(segs[0], "-0.ts", "-50.ts", 1),
		strings.Replace(segs[0], "-0.ts", "-01.ts", 1),
		strings.Replace(segs[0], ".ts", ".mp4", 1),
	}
	for _, b := range bad {
		if resp := get(b); resp.code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", b, resp.code)
		}
	}
	other := videoByFile(t, app, pid, "plain.mp4")
	if resp := get(strings.Replace(segs[0], string(v.ID), string(other.ID), 1)); resp.code != http.StatusForbidden {
		t.Errorf("segment of another video with this signature: %d", resp.code)
	}

	// the slot is taken by a viewer who just requested a segment: a second viewer waits briefly, then gets 503
	if err := app.DB.SetSetting(ctx, models.SettingTranscodeLiveLimit, "1"); err != nil {
		t.Fatal(err)
	}
	second := playlist()
	resp = get(second[10])
	if resp.code != http.StatusServiceUnavailable || resp.header.Get("Retry-After") == "" || !strings.Contains(string(resp.body), "belegt") {
		t.Fatalf("over the limit: %d %q", resp.code, resp.body)
	}

	app.BeginStop()
	waitFor(t, "the encoder to end on shutdown", func() bool { return ffmpegProcesses(t, name) == 0 && app.Media.LiveRunning() == 0 })
}
