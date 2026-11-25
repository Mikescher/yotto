package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yotto/models"
	"yotto/services/media"
)

// ffmpegProcesses counts running processes whose command line mentions marker (Linux /proc).
func ffmpegProcesses(t *testing.T, marker string) int {
	t.Helper()
	dirs, err := filepath.Glob("/proc/[0-9]*/cmdline")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, d := range dirs {
		b, err := os.ReadFile(d)
		if err != nil {
			continue
		}
		if bytes.Contains(b, []byte("ffmpeg")) && bytes.Contains(b, []byte(marker)) {
			n++
		}
	}
	return n
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestLiveTranscode(t *testing.T) {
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

	// long enough that the transcode is still running when the client goes away
	name := "live-" + strings.ReplaceAll(t.Name(), "/", "_") + ".mkv"
	cmd := exec.Command("ffmpeg", "-v", "error", "-nostdin", "-y", "-f", "lavfi", "-i", "testsrc2=duration=300:size=1280x720:rate=5",
		"-f", "lavfi", "-i", "sine=duration=300:sample_rate=8000", "-c:v", "mpeg4", "-q:v", "20", "-c:a", "mp2", "-shortest", name)
	cmd.Dir = lib.Path
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, out)
	}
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
	liveURL := base + app.MediaURLs.Sign("/media/live/"+string(v.ID), acc.ID)

	open := func(offset string) (*http.Response, context.CancelFunc) {
		t.Helper()
		rctx, cancel := context.WithCancel(ctx)
		req, err := http.NewRequestWithContext(rctx, http.MethodGet, liveURL+"&t="+offset, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		return resp, cancel
	}

	start := time.Now()
	resp, cancel := open("150")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "video/mp4" || resp.Header.Get("Accept-Ranges") != "none" ||
		resp.ContentLength != -1 {
		t.Fatalf("live response: %d %v", resp.StatusCode, resp.Header)
	}
	head := make([]byte, 8)
	if _, err := io.ReadFull(resp.Body, head); err != nil || string(head[4:8]) != "ftyp" {
		t.Fatalf("stream must start with an MP4 header: %q %v", head, err)
	}
	t.Logf("first bytes after %s", time.Since(start))
	if _, err := io.ReadFull(resp.Body, make([]byte, 256<<10)); err != nil {
		t.Fatalf("stream data: %v", err)
	}
	if n := ffmpegProcesses(t, name); n != 1 || app.Media.LiveRunning() != 1 {
		t.Fatalf("%d ffmpeg processes, %d live slots while streaming", n, app.Media.LiveRunning())
	}

	// with the limit reached, another viewer waits briefly and then gets 503
	if err := app.DB.SetSetting(ctx, models.SettingTranscodeLiveLimit, "1"); err != nil {
		t.Fatal(err)
	}
	busy, cancelBusy := open("0")
	body, _ := io.ReadAll(busy.Body)
	_ = busy.Body.Close()
	cancelBusy()
	if busy.StatusCode != http.StatusServiceUnavailable || busy.Header.Get("Retry-After") == "" || !strings.Contains(string(body), "belegt") {
		t.Fatalf("over the limit: %d %q", busy.StatusCode, body)
	}

	// the client goes away (seek, page change): ffmpeg and its slot end
	cancel()
	_ = resp.Body.Close()
	waitFor(t, "ffmpeg to end after the client left", func() bool { return ffmpegProcesses(t, name) == 0 && app.Media.LiveRunning() == 0 })

	// a paused player (no reads) holds the slot; shutting down ends ffmpeg anyway
	resp, cancel = open("10")
	defer cancel()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("restart: %d", resp.StatusCode)
	}
	if _, err := io.ReadFull(resp.Body, make([]byte, 64<<10)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if ffmpegProcesses(t, name) != 1 {
		t.Fatal("a paused stream keeps its ffmpeg")
	}
	app.BeginStop()
	waitFor(t, "ffmpeg to end on shutdown", func() bool { return ffmpegProcesses(t, name) == 0 && app.Media.LiveRunning() == 0 })
	_ = resp.Body.Close()
}

func TestCachedTranscodeRoutes(t *testing.T) {
	c, pw, app := setupApp(t)
	pid, _ := libraryFixture(t, app)
	v := videoByTitle(t, app, pid, "Über Alles")
	login(t, c, pw)

	location := func(path string) string {
		t.Helper()
		rec := c.get(path)
		if rec.Code != http.StatusFound {
			t.Fatalf("%s: %d", path, rec.Code)
		}
		return rec.Header().Get("Location")
	}
	if rec := c.get("/media/transcode/" + string(v.ID)); rec.Code != http.StatusNotFound {
		t.Fatalf("no cached transcode: %d", rec.Code)
	}
	if l := location("/go/" + string(v.ID) + "/transcode"); !strings.HasPrefix(l, "/media/live/"+string(v.ID)+"?") {
		t.Fatalf("without cache /go leads to the live stream: %q", l)
	}
	watch := c.get("/watch/" + string(v.ID)).Body.String()
	if !strings.Contains(watch, `&#34;live&#34;:&#34;/media/live/`+string(v.ID)) || strings.Contains(watch, "Transcode kommt") ||
		!strings.Contains(watch, `data-player-bar`) || !strings.Contains(watch, "nicht gecacht") {
		t.Fatal("watch page lacks the live transcode")
	}

	p := media.DefaultTranscodeSettings().Build()
	meta, _ := json.Marshal(models.TranscodeMeta{Format: p.Format, Sig: p.Sig})
	e := putCacheFile(t, app.DB, app.Conf.CacheDir, models.CacheEntry{
		VideoID: v.ID, Kind: models.CacheKindTranscode, Variant: p.Variant, Path: new(media.CachePath(models.CacheKindTranscode, v.ID, p.Variant, p.Ext())),
		Meta: new(string(meta)), SourceSize: v.Size, SourceMTime: v.MTime, CreatedAt: time.UnixMilli(1_790_000_000_000),
	}, "0123456789")

	req := httptest.NewRequest(http.MethodGet, "/media/transcode/"+string(v.ID), nil)
	req.Header.Set("Range", "bytes=2-5")
	rec := c.do(req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "2345" || rec.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("range on cached transcode: %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}
	got, err := app.DB.GetCacheEntry(context.Background(), v.ID, e.Kind, e.Variant)
	if err != nil || got.LastAccessAt == nil {
		t.Fatalf("playback must record the access: %+v %v", got, err)
	}
	if l := location("/go/" + string(v.ID) + "/transcode"); !strings.HasPrefix(l, "/media/transcode/"+string(v.ID)+"?") {
		t.Fatalf("with cache /go leads to the file: %q", l)
	}
	watch = c.get("/watch/" + string(v.ID)).Body.String()
	if !strings.Contains(watch, `&#34;cached&#34;:&#34;/media/transcode/`+string(v.ID)+`?v=`+e.Version()) || !strings.Contains(watch, "gecacht, H.264/MP4") {
		t.Fatal("watch page lacks the cached transcode")
	}

	// other settings: the file is outdated and no longer served
	if err := app.DB.SetSetting(context.Background(), models.SettingTranscodeCRF, "18"); err != nil {
		t.Fatal(err)
	}
	if rec := c.get("/media/transcode/" + string(v.ID)); rec.Code != http.StatusNotFound {
		t.Fatalf("outdated transcode served: %d", rec.Code)
	}
}
