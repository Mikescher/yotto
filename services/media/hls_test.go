package media

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"yotto/models"
)

func TestHLSSegments(t *testing.T) {
	cases := []struct {
		dur  float64
		want []float64
	}{
		{0, nil},
		{-3, nil},
		{0.05, []float64{0.05}},
		{4.5, []float64{4.5}},
		{6, []float64{6}},
		{6.05, []float64{6}},
		{6.2, []float64{6, 6.2 - 6}},
		{20.5, []float64{6, 6, 6, 2.5}},
	}
	for _, c := range cases {
		got := HLSSegments(c.dur)
		if len(got) != len(c.want) {
			t.Errorf("%v: %v, want %v", c.dur, got, c.want)
			continue
		}
		for i := range got {
			if d := got[i] - c.want[i]; d > 1e-9 || d < -1e-9 {
				t.Errorf("%v: %v, want %v", c.dur, got, c.want)
			}
		}
	}

	pl := HLSPlaylist(20.5, func(i int) string { return "/s/" + strconv.Itoa(i) + ".ts?x=1" })
	want := "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:6\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:VOD\n" +
		"#EXT-X-INDEPENDENT-SEGMENTS\n#EXTINF:6.000,\n/s/0.ts?x=1\n#EXTINF:6.000,\n/s/1.ts?x=1\n#EXTINF:6.000,\n/s/2.ts?x=1\n" +
		"#EXTINF:2.500,\n/s/3.ts?x=1\n#EXT-X-ENDLIST\n"
	if pl != want {
		t.Errorf("playlist:\n%s", pl)
	}
}

func TestHLSArgs(t *testing.T) {
	ts := DefaultTranscodeSettings()
	ts.Profile = ProfileVP9
	args := ts.HLSProfile().HLSArgs("/lib/in.mkv", 7)
	for k, v := range map[string]string{
		"-ss": "42", "-i": "/lib/in.mkv", "-c:v": "libx264", "-c:a": "aac", "-output_ts_offset": "43", "-f": "hls",
		"-hls_time": "6", "-start_number": "7", "-hls_segment_type": "mpegts", "-hls_flags": "temp_file",
	} {
		if got := argAfter(args, k); got != v {
			t.Errorf("%s = %q, want %q (%v)", k, got, v, args)
		}
	}
	if argIndex(args, "-ss") > argIndex(args, "-i") || argIndex(args, "-readrate") > argIndex(args, "-i") {
		t.Error("seeking and read rate are input options")
	}
	if !strings.Contains(argAfter(args, "-force_key_frames"), "n_forced*"+strconv.Itoa(keyframeSeconds)) || HLSSegmentSeconds%keyframeSeconds != 0 {
		t.Error("segment boundaries must fall on forced keyframes")
	}

	for sid, ok := range map[string]bool{"ABCDEFGH23456789": true, "abc": false, "ABCDEFGH-2345678": false, "../../etc": false, "": false} {
		if ValidHLSSession(sid) != ok {
			t.Errorf("ValidHLSSession(%q) != %v", sid, ok)
		}
	}
}

func encoderCount(t *testing.T, marker string) int {
	t.Helper()
	dirs, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	n := 0
	for _, d := range dirs {
		b, err := os.ReadFile(d)
		if err == nil && strings.Contains(string(b), "ffmpeg") && strings.Contains(string(b), marker) && strings.Contains(string(b), "hls") {
			n++
		}
	}
	return n
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestHLSSessions covers the encoder lifecycle: segments with continuous timestamps across restarts, idle stop,
// eviction for another viewer and the end of the file.
func TestHLSSessions(t *testing.T) {
	requireFFmpeg(t)
	if _, err := os.Stat("/proc/self/cmdline"); err != nil {
		t.Skip("needs /proc")
	}
	f := newFixture(t)
	name := "hls-sessions.mkv"
	f.ffmpeg("-f", "lavfi", "-i", "testsrc2=duration=200:size=320x180:rate=10", "-f", "lavfi", "-i", "sine=duration=200:sample_rate=8000",
		"-c:v", "mpeg4", "-q:v", "20", "-c:a", "mp2", "-shortest", name)
	st, err := os.Stat(filepath.Join(f.root, name))
	if err != nil {
		t.Fatal(err)
	}
	src := Source{ID: models.NewVideoID(), PlaylistID: f.pl.ID, Root: f.root, RelPath: name, Size: st.Size(), MTime: st.ModTime()}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.media.StartHLS(ctx)
	count := len(HLSSegments(200))
	now := time.Now()
	f.media.now = func() time.Time { return now }

	segment := func(sid string, n int) string {
		t.Helper()
		fh, err := f.media.HLSSegment(context.Background(), sid, src, count, n)
		if err != nil {
			t.Fatalf("%s segment %d: %v", sid, n, err)
		}
		_ = fh.Close()
		return fh.Name()
	}
	startOf := func(file string) float64 {
		t.Helper()
		out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=start_time", "-of", "csv=p=0", file).Output()
		if err != nil {
			t.Fatal(err)
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	// segment 5 from an encoder that started at 0 and from one restarted at 5 sit at the same place in time
	a5 := startOf(segment("AAAAAAAA", 5))
	b5 := startOf(segment("BBBBBBBB", 5))
	if d := a5 - b5; d > 0.001 || d < -0.001 || a5 < 30 || a5 > 33 {
		t.Errorf("segment 5 starts at %.3f / %.3f", a5, b5)
	}
	if n := encoderCount(t, name); n != 2 || f.media.LiveRunning() != 2 {
		t.Fatalf("%d encoders, %d slots", n, f.media.LiveRunning())
	}

	// the limit is reached: a third viewer takes the slot of the session idle for longer than hlsEvictIdle
	setSetting(t, f.db, models.SettingTranscodeLiveLimit, "2")
	now = now.Add(hlsEvictIdle + time.Second)
	segment("BBBBBBBB", 6)
	segment("CCCCCCCC", 20)
	if n := encoderCount(t, name); n != 2 || f.media.LiveRunning() != 2 {
		t.Fatalf("after eviction: %d encoders, %d slots", n, f.media.LiveRunning())
	}
	// the evicted viewer comes back: its encoder restarts (evicting the next idle one)
	now = now.Add(hlsEvictIdle + time.Second)
	segment("CCCCCCCC", 21)
	segment("AAAAAAAA", 9)

	// no requests for hlsProcIdle: the encoders stop, the sessions stay
	f.media.hlsSweep(now.Add(hlsProcIdle+time.Second), false)
	waitUntil(t, "idle encoders to stop", func() bool { return encoderCount(t, name) == 0 && f.media.LiveRunning() == 0 })
	if ids := f.media.hlsSessionIDs(); !slices.Equal(ids, []string{"AAAAAAAA", "BBBBBBBB", "CCCCCCCC"}) {
		t.Fatalf("sessions %v", ids)
	}

	// the last segment is shorter; nothing exists beyond it
	segment("AAAAAAAA", count-1)
	if _, err := f.media.HLSSegment(context.Background(), "AAAAAAAA", src, count, count); err == nil {
		t.Error("segment beyond the end")
	}
	if _, err := f.media.HLSSegment(context.Background(), "AAAAAAAA", Source{ID: "VIDother", Root: f.root, RelPath: name}, count, 0); err == nil {
		t.Error("a session serves only its own video")
	}

	// a waiting request ends with its context; the encoder keeps running for the session
	wctx, wcancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer wcancel()
	if _, err := f.media.HLSSegment(wctx, "DDDDDDDD", src, count, 30); err == nil {
		t.Error("a request whose context ended got a segment")
	}

	// sessions idle for hlsSessionIdle disappear with their files; shutdown stops every encoder
	f.media.hlsSweep(now.Add(hlsSessionIdle+time.Minute), false)
	if ids := f.media.hlsSessionIDs(); len(ids) != 0 {
		t.Errorf("idle sessions left: %v", ids)
	}
	if dirs, _ := filepath.Glob(filepath.Join(f.media.tmpBase(), "hls-*")); len(dirs) != 0 {
		t.Errorf("session dirs left: %v", dirs)
	}
	segment("EEEEEEEE", 3)
	cancel()
	waitUntil(t, "encoders to stop on shutdown", func() bool { return encoderCount(t, name) == 0 && f.media.LiveRunning() == 0 })
	waitUntil(t, "session dirs to be removed", func() bool {
		dirs, _ := filepath.Glob(filepath.Join(f.media.tmpBase(), "hls-*"))
		return len(dirs) == 0
	})
}

// TestHLSStalledEncoder: a request does not wait longer than hlsSegmentWait for an encoder that produces nothing, and a
// session the janitor dropped while a request held it is looked up again instead of encoding into a deleted directory.
func TestHLSStalledEncoder(t *testing.T) {
	f := newFixture(t)
	stall := filepath.Join(t.TempDir(), "ffmpeg-stall.sh")
	if err := os.WriteFile(stall, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.media.conf.FFmpeg = stall
	if err := os.WriteFile(filepath.Join(f.root, "stall.mkv"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(f.root, "stall.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	src := Source{ID: models.NewVideoID(), PlaylistID: f.pl.ID, Root: f.root, RelPath: "stall.mkv", Size: st.Size(), MTime: st.ModTime()}
	ctx, cancel := context.WithCancel(context.Background())
	f.media.StartHLS(ctx)
	defer func() {
		cancel()
		f.media.WaitHLSStopped(5 * time.Second)
	}()

	old := hlsSegmentWait
	hlsSegmentWait = 300 * time.Millisecond
	defer func() { hlsSegmentWait = old }()
	started := time.Now()
	if _, err := f.media.HLSSegment(context.Background(), "STALLED1", src, 10, 0); !errors.Is(err, ErrHLSTimeout) {
		t.Fatalf("stalled encoder: %v", err)
	}
	if d := time.Since(started); d > 3*time.Second {
		t.Errorf("waited %v", d)
	}

	ss, err := f.media.hlsSession("STALLED1", src)
	if err != nil {
		t.Fatal(err)
	}
	f.media.hlsSweep(time.Now().Add(hlsSessionIdle+time.Minute), false)
	if !ss.removed || fileExists(ss.dir) {
		t.Fatalf("session not removed: %v", ss.removed)
	}
	if _, err := f.media.HLSSegment(context.Background(), "STALLED1", src, 10, 0); !errors.Is(err, ErrHLSTimeout) {
		t.Fatalf("after removal: %v", err)
	}
	if ids := f.media.hlsSessionIDs(); !slices.Equal(ids, []string{"STALLED1"}) {
		t.Errorf("sessions %v", ids)
	}

	cancel()
	f.media.WaitHLSStopped(5 * time.Second)
	if f.media.LiveRunning() != 0 {
		t.Errorf("%d live slots after shutdown", f.media.LiveRunning())
	}
	if dirs, _ := filepath.Glob(filepath.Join(f.media.tmpBase(), "hls-*")); len(dirs) != 0 {
		t.Errorf("session dirs left: %v", dirs)
	}
}

// TestHLSPauseAhead: the janitor pauses an encoder far ahead of the last request, a request close to it resumes it.
func TestHLSPauseAhead(t *testing.T) {
	requireFFmpeg(t)
	f := newFixture(t)
	name := "hls-pause.mkv"
	f.ffmpeg("-f", "lavfi", "-i", "testsrc2=duration=200:size=320x180:rate=10", "-f", "lavfi", "-i", "sine=duration=200:sample_rate=8000",
		"-c:v", "mpeg4", "-q:v", "20", "-c:a", "mp2", "-shortest", name)
	st, err := os.Stat(filepath.Join(f.root, name))
	if err != nil {
		t.Fatal(err)
	}
	src := Source{ID: models.NewVideoID(), PlaylistID: f.pl.ID, Root: f.root, RelPath: name, Size: st.Size(), MTime: st.ModTime()}
	ctx, cancel := context.WithCancel(context.Background())
	f.media.StartHLS(ctx)
	defer func() {
		cancel()
		f.media.WaitHLSStopped(5 * time.Second)
	}()

	oldPause, oldResume := hlsPauseAhead, hlsResumeAhead
	hlsPauseAhead, hlsResumeAhead = 2, 1
	defer func() { hlsPauseAhead, hlsResumeAhead = oldPause, oldResume }()

	count := len(HLSSegments(200))
	fh, err := f.media.HLSSegment(context.Background(), "PAUSEAHD", src, count, 0)
	if err != nil {
		t.Fatal(err)
	}
	_ = fh.Close()
	ss, err := f.media.hlsSession("PAUSEAHD", src)
	if err != nil {
		t.Fatal(err)
	}
	// highest completed segment; requests delete segments behind them
	top := func() int {
		m, _ := filepath.Glob(filepath.Join(ss.dir, "seg-*.ts"))
		res := -1
		for _, file := range m {
			if i, ok := segIndex(filepath.Base(file)); ok {
				res = max(res, i)
			}
		}
		return res
	}
	waitUntil(t, "encoder ahead", func() bool { return top() > 3 })

	f.media.hlsSweep(time.Now(), false)
	ss.mu.Lock()
	p := ss.proc
	ss.mu.Unlock()
	if !p.ctrl.Paused() {
		t.Fatal("encoder not paused")
	}
	time.Sleep(300 * time.Millisecond)
	before := top()
	time.Sleep(time.Second)
	if after := top(); after != before {
		t.Fatalf("paused encoder wrote segments (%d -> %d)", before, after)
	}

	// still far ahead of segment 1: stays paused
	fh, err = f.media.HLSSegment(context.Background(), "PAUSEAHD", src, count, 1)
	if err != nil {
		t.Fatal(err)
	}
	_ = fh.Close()
	if !p.ctrl.Paused() {
		t.Fatal("resumed although far ahead")
	}

	fh, err = f.media.HLSSegment(context.Background(), "PAUSEAHD", src, count, before)
	if err != nil {
		t.Fatal(err)
	}
	_ = fh.Close()
	if p.ctrl.Paused() {
		t.Fatal("encoder not resumed")
	}
	waitUntil(t, "segments after resume", func() bool { return top() > before })
	ss.mu.Lock()
	same := ss.proc == p
	ss.mu.Unlock()
	if !same {
		t.Error("resume restarted the encoder")
	}
}
