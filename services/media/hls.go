package media

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"yotto"
	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/cmdext"
	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"github.com/rs/zerolog/log"
)

const (
	// HLSSegmentSeconds is the length of every HLS segment but the last; a multiple of keyframeSeconds, so each
	// segment starts with a forced keyframe.
	HLSSegmentSeconds = 6

	// hlsTSOffset (seconds) shifts every segment's timestamps; without it the AAC priming samples of a stream
	// starting at 0 would be negative and ffmpeg would shift that stream differently from one starting later.
	hlsTSOffset = 1

	// a request at most this many segments ahead of the encoder waits for it instead of restarting it there
	hlsLead = 3
	// produced segments further behind the last request are deleted
	hlsKeepBehind = 5

	// ffmpeg reads the first seconds at full speed, then at this multiple of real time; after a pause it catches up
	// at full speed with that pace
	hlsBurstSeconds = 30
	hlsReadRate     = 1.5

	// ffmpeg of a session without segment requests for that long is stopped (paused player, closed tab)
	hlsProcIdle = 60 * time.Second
	// a session idle for that long gives up its ffmpeg when another viewer needs the live slot
	hlsEvictIdle = 15 * time.Second
	// a session idle for that long is removed together with its segments
	hlsSessionIdle = 10 * time.Minute
	hlsJanitorTick = 5 * time.Second
	hlsPoll        = 100 * time.Millisecond
)

// the janitor pauses an encoder more than hlsPauseAhead segments ahead of the last request; a request resumes it
// once it is at most hlsResumeAhead segments ahead
var (
	hlsPauseAhead  = 20
	hlsResumeAhead = 10
)

// hlsSegmentWait bounds how long one segment request waits for the encoder; below hlsProcIdle, so the janitor
// never stops an encoder somebody is waiting for.
var hlsSegmentWait = 30 * time.Second

var (
	// ErrHLSSegmentMissing: ffmpeg ended without writing the segment (the file is shorter than its probed duration).
	ErrHLSSegmentMissing = errors.New("hls segment missing")
	// ErrHLSTimeout: the encoder did not produce the segment within hlsSegmentWait.
	ErrHLSTimeout = errors.New("hls segment timeout")
)

// HLSSegments are the segment durations of the VOD playlist of a video of dur seconds. A remainder below 0.1 s
// gets no segment of its own: it may hold no frame at all.
func HLSSegments(dur float64) []float64 {
	if !(dur > 0) || dur > 1e7 {
		return nil
	}
	n := int(dur / HLSSegmentSeconds)
	res := make([]float64, n, n+1)
	for i := range res {
		res[i] = HLSSegmentSeconds
	}
	if rem := dur - float64(n*HLSSegmentSeconds); rem >= 0.1 || n == 0 {
		res = append(res, rem)
	}
	return res
}

// HLSPlaylist is the VOD media playlist (MPEG-TS segments, HLS version 3) for a video of dur seconds;
// segURI returns the URI of segment i.
func HLSPlaylist(dur float64, segURI func(i int) string) string {
	segs := HLSSegments(dur)
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:" + strconv.Itoa(HLSSegmentSeconds) + "\n")
	b.WriteString("#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-INDEPENDENT-SEGMENTS\n")
	for i, d := range segs {
		b.WriteString("#EXTINF:" + strconv.FormatFloat(d, 'f', 3, 64) + ",\n" + segURI(i) + "\n")
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String()
}

// ValidHLSSession reports whether sid can name a session: the playlist mints it, a segment URI carries it back.
func ValidHLSSession(sid string) bool {
	if len(sid) < 8 || len(sid) > 32 {
		return false
	}
	for _, r := range sid {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

func hlsSegName(n int) string {
	return "seg-" + strconv.Itoa(n) + ".ts"
}

type hlsManager struct {
	mu       sync.Mutex
	sessions map[string]*hlsSession
	// ffmpeg processes end with it (server stopping)
	base context.Context
	// closed once the janitor stopped every encoder at shutdown; nil until StartHLS
	stopped chan struct{}
}

// hlsSession is one player's HLS stream of one video: a working directory with the segments and at most one
// ffmpeg that encodes consecutive segments from some start segment. A seek outside of what it produces restarts it.
type hlsSession struct {
	id    string
	video models.VideoID
	size  int64
	mtime time.Time
	dir   string

	mu sync.Mutex
	// unix nanos of the last segment request
	last atomic.Int64
	// segment of the last request
	want int
	proc *hlsProc
	// the janitor dropped the session and its directory; a request holding it looks the session up again
	removed bool
}

type hlsProc struct {
	start int
	// first segment at or after start that is not complete yet; only the session's request goroutines move it
	next   int
	ctrl   *cmdext.ProcessControl
	cancel context.CancelFunc
	done   chan struct{}
	// valid after done: ffmpeg failed (not cancelled by yotto)
	err error
	// valid after done: yotto stopped it (restart, idle, eviction, shutdown)
	cancelled atomic.Bool
}

func (p *hlsProc) ended() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *hlsProc) stop() {
	p.cancelled.Store(true)
	p.cancel()
	<-p.done
}

// StartHLS starts the janitor that stops idle HLS encoders and removes idle sessions; every encoder ends with ctx.
func (s *Service) StartHLS(ctx context.Context) {
	stopped := make(chan struct{})
	s.hls.mu.Lock()
	s.hls.base = ctx
	s.hls.stopped = stopped
	s.hls.mu.Unlock()
	go func() {
		t := time.NewTicker(hlsJanitorTick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				s.hlsSweep(time.Now(), true)
				close(stopped)
				return
			case now := <-t.C:
				s.hlsSweep(now, false)
			}
		}
	}()
}

// WaitHLSStopped blocks until the encoders are gone after the context of StartHLS ended, at most timeout.
func (s *Service) WaitHLSStopped(timeout time.Duration) {
	s.hls.mu.Lock()
	stopped := s.hls.stopped
	s.hls.mu.Unlock()
	if stopped == nil {
		return
	}
	select {
	case <-stopped:
	case <-time.After(timeout):
		log.Warn().Msg("HLS encoders did not stop in time")
	}
}

func (s *Service) hlsBase() context.Context {
	s.hls.mu.Lock()
	defer s.hls.mu.Unlock()
	if s.hls.base == nil {
		return context.Background()
	}
	return s.hls.base
}

// HLSRunning is the number of HLS sessions with a running encoder.
func (s *Service) HLSRunning() int {
	n := 0
	for _, ss := range s.hlsList() {
		ss.mu.Lock()
		if ss.proc != nil && !ss.proc.ended() {
			n++
		}
		ss.mu.Unlock()
	}
	return n
}

func (s *Service) hlsList() []*hlsSession {
	s.hls.mu.Lock()
	defer s.hls.mu.Unlock()
	res := make([]*hlsSession, 0, len(s.hls.sessions))
	for _, ss := range s.hls.sessions {
		res = append(res, ss)
	}
	return res
}

// hlsSweep stops encoders nobody requested segments from, pauses encoders far ahead of their player and removes
// sessions idle for long; all = shutdown.
func (s *Service) hlsSweep(now time.Time, all bool) {
	for _, ss := range s.hlsList() {
		ss.mu.Lock()
		// read under the lock: a request stores last before it takes the lock
		idle := now.Sub(time.Unix(0, ss.last.Load()))
		if p := ss.proc; p != nil && !p.ended() {
			if all || idle > hlsProcIdle {
				p.stop()
			} else if !p.ctrl.Paused() {
				ss.advanceLocked()
				if p.next-ss.want > hlsPauseAhead {
					if err := p.ctrl.Pause(); err != nil && !errors.Is(err, cmdext.ErrNotRunning) {
						log.Warn().Err(err).Str("session", ss.id).Msg("Failed to pause HLS encoder")
					}
				}
			}
		}
		remove := all || idle > hlsSessionIdle
		if remove {
			ss.removed = true
			s.hls.mu.Lock()
			if s.hls.sessions[ss.id] == ss {
				delete(s.hls.sessions, ss.id)
			}
			s.hls.mu.Unlock()
		}
		ss.mu.Unlock()
		if remove {
			if err := os.RemoveAll(ss.dir); err != nil {
				log.Warn().Err(err).Str("dir", ss.dir).Msg("Failed to remove HLS session dir")
			}
		}
	}
}

// hlsEvict stops the encoder of the session (other than self) that has gone longest without a request, if that is
// longer than hlsEvictIdle. Its player either got everything it needs or comes back and restarts it.
func (s *Service) hlsEvict(self *hlsSession, now time.Time) {
	var victim *hlsSession
	var oldest int64
	for _, ss := range s.hlsList() {
		if ss == self {
			continue
		}
		last := ss.last.Load()
		if now.Sub(time.Unix(0, last)) <= hlsEvictIdle || (victim != nil && last >= oldest) {
			continue
		}
		// TryLock: the victim's lock may be held by a request that waits for a slot itself
		if !ss.mu.TryLock() {
			continue
		}
		running := ss.proc != nil && !ss.proc.ended()
		ss.mu.Unlock()
		if running {
			victim, oldest = ss, last
		}
	}
	if victim == nil || !victim.mu.TryLock() {
		return
	}
	defer victim.mu.Unlock()
	if p := victim.proc; p != nil && !p.ended() {
		log.Debug().Str("video", string(victim.video)).Str("session", victim.id).Msg("HLS encoder evicted for another viewer")
		p.stop()
	}
}

func (s *Service) hlsSession(sid string, src Source) (*hlsSession, error) {
	s.hls.mu.Lock()
	defer s.hls.mu.Unlock()
	if s.hls.sessions == nil {
		s.hls.sessions = map[string]*hlsSession{}
	}
	if ss := s.hls.sessions[sid]; ss != nil {
		if ss.video == src.ID {
			return ss, nil
		}
		return nil, exerr.New(yotto.ErrEntityNotFound, "hls session belongs to another video").Str("session", sid).NoLog().Build()
	}
	base := s.tmpBase()
	if err := os.MkdirAll(base, 0o755); err != nil {
		return nil, exerr.Wrap(err, "failed to create temp dir").WithType(yotto.ErrFilesystem).Str("dir", base).Build()
	}
	dir, err := os.MkdirTemp(base, "hls-"+string(src.ID)+"-*")
	if err != nil {
		return nil, exerr.Wrap(err, "failed to create HLS session dir").WithType(yotto.ErrFilesystem).Str("dir", base).Build()
	}
	ss := &hlsSession{id: sid, video: src.ID, size: src.Size, mtime: src.MTime, dir: dir}
	ss.last.Store(s.now().UnixNano())
	s.hls.sessions[sid] = ss
	return ss, nil
}

// HLSSegment opens segment n of the HLS stream sid of src (count segments in all), encoding it if needed. It waits
// for the encoder, but not longer than ctx and hlsSegmentWait (ErrHLSTimeout). ErrLiveLimit: no live slot became free.
// The caller closes the file.
func (s *Service) HLSSegment(ctx context.Context, sid string, src Source, count int, n int) (*os.File, error) {
	if n < 0 || n >= count {
		return nil, exerr.New(yotto.ErrEntityNotFound, "hls segment out of range").Int("segment", n).NoLog().Build()
	}
	input, err := src.abs(src.RelPath)
	if err != nil {
		return nil, err
	}
	ss, err := s.hlsSession(sid, src)
	if err != nil {
		return nil, err
	}
	wctx, cancel := context.WithTimeout(ctx, hlsSegmentWait)
	defer cancel()
	for {
		ss.last.Store(s.now().UnixNano())
		ss.mu.Lock()
		if ss.removed {
			ss.mu.Unlock()
			if ss, err = s.hlsSession(sid, src); err != nil {
				return nil, err
			}
			continue
		}
		file := filepath.Join(ss.dir, hlsSegName(n))
		if ss.size != src.Size || !ss.mtime.Equal(src.MTime) {
			// the file changed under the session: nothing produced so far is valid
			ss.resetLocked()
			ss.size, ss.mtime = src.Size, src.MTime
		}
		ss.want = n
		if p := ss.proc; p != nil && !p.ended() && p.ctrl.Paused() {
			ss.advanceLocked()
			if p.next-n <= hlsResumeAhead {
				if err := p.ctrl.Resume(); err != nil && !errors.Is(err, cmdext.ErrNotRunning) {
					log.Warn().Err(err).Str("session", ss.id).Msg("Failed to resume HLS encoder")
				}
			}
		}
		if f, err := os.Open(file); err == nil {
			ss.dropBehindLocked(n)
			ss.mu.Unlock()
			return f, nil
		}
		p := ss.proc
		if p != nil {
			ss.advanceLocked()
		}
		switch {
		case p != nil && !p.ended() && n >= p.next && n < p.next+hlsLead:
		case p != nil && p.ended() && !p.cancelled.Load() && n >= p.next:
			ss.mu.Unlock()
			if p.err != nil {
				return nil, p.err
			}
			return nil, exerr.Wrap(ErrHLSSegmentMissing, "ffmpeg ended before the segment").WithType(yotto.ErrEntityNotFound).Int("segment", n).NoLog().Build()
		default:
			p, err = s.restartHLS(ctx, ss, input, n)
			if err != nil {
				ss.mu.Unlock()
				return nil, err
			}
		}
		ss.mu.Unlock()

		if err := waitForSegment(wctx, file, p.done); err != nil {
			if ctx.Err() == nil {
				return nil, exerr.Wrap(ErrHLSTimeout, "encoder too slow").WithType(yotto.ErrProcess).Int("segment", n).NoLog().Build()
			}
			return nil, err
		}
	}
}

// waitForSegment returns once file exists or the encoder ended; an error only when ctx ended.
func waitForSegment(ctx context.Context, file string, done <-chan struct{}) error {
	t := time.NewTicker(hlsPoll)
	defer t.Stop()
	for !fileExists(file) {
		select {
		case <-ctx.Done():
			return exerr.Wrap(ctx.Err(), "request ended while waiting for the hls segment").WithType(yotto.ErrProcess).NoLog().Build()
		case <-done:
			return nil
		case <-t.C:
		}
	}
	return nil
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// advanceLocked moves proc.next past the segments the encoder completed.
func (ss *hlsSession) advanceLocked() {
	p := ss.proc
	for fileExists(filepath.Join(ss.dir, hlsSegName(p.next))) {
		p.next++
	}
}

// dropBehindLocked deletes produced segments far behind n; a seek back encodes them again.
func (ss *hlsSession) dropBehindLocked(n int) {
	des, err := os.ReadDir(ss.dir)
	if err != nil {
		return
	}
	for _, de := range des {
		if i, ok := segIndex(de.Name()); ok && i < n-hlsKeepBehind {
			_ = os.Remove(filepath.Join(ss.dir, de.Name()))
		}
	}
}

func segIndex(name string) (int, bool) {
	rest, ok := strings.CutPrefix(name, "seg-")
	if !ok {
		return 0, false
	}
	rest, ok = strings.CutSuffix(rest, ".ts")
	if !ok {
		return 0, false
	}
	i, err := strconv.Atoi(rest)
	return i, err == nil
}

// resetLocked stops the encoder and deletes everything it wrote.
func (ss *hlsSession) resetLocked() {
	if ss.proc != nil && !ss.proc.ended() {
		ss.proc.stop()
	}
	ss.proc = nil
	des, err := os.ReadDir(ss.dir)
	if err != nil {
		return
	}
	for _, de := range des {
		_ = os.Remove(filepath.Join(ss.dir, de.Name()))
	}
}

// restartHLS replaces the session's encoder by one starting at segment n; the live slot is taken anew (with
// eviction of an idle HLS encoder when all are busy). Called with ss.mu held.
func (s *Service) restartHLS(ctx context.Context, ss *hlsSession, input string, n int) (*hlsProc, error) {
	ss.resetLocked()
	base := s.hlsBase()
	if base.Err() != nil {
		return nil, exerr.New(yotto.ErrProcess, "server is stopping").NoLog().Build()
	}
	ts, err := s.TranscodeSettings(ctx)
	if err != nil {
		return nil, err
	}
	limit := max(ts.LiveLimit, 1)
	release, ok := s.live.acquire(ctx, limit, 0)
	if !ok {
		s.hlsEvict(ss, s.now())
		release, ok = s.live.acquire(ctx, limit, LiveWait)
	}
	if !ok {
		return nil, exerr.Wrap(ErrLiveLimit, "too many live transcodes").WithType(yotto.ErrProcess).Int("limit", ts.LiveLimit).NoLog().Build()
	}

	pctx, cancel := context.WithCancel(base)
	p := &hlsProc{start: n, next: n, ctrl: cmdext.NewProcessControl(), cancel: cancel, done: make(chan struct{})}
	ss.proc = p
	args := ts.HLSProfile().HLSArgs(input, n)
	go func() {
		defer close(p.done)
		defer release()
		defer cancel()
		started := time.Now()
		stderr := newTail(errStderrLines)
		_, err := cmdext.Runner(s.conf.FFmpeg).
			Args(args).
			Context(pctx).
			KillProcessGroup().
			Control(p.ctrl).
			InheritEnv().
			Dir(ss.dir).
			ListenStderr(stderr.add).
			FailOnExitCode().
			Run()
		ev := log.Debug().Str("video", string(ss.video)).Str("session", ss.id).Int("start", n).Dur("duration", time.Since(started))
		switch {
		case err == nil:
			ev.Msg("HLS encoder finished")
		case p.cancelled.Load() || pctx.Err() != nil || errors.Is(err, cmdext.ErrCanceled):
			p.cancelled.Store(true)
			ev.Msg("HLS encoder stopped")
		default:
			msg := "hls transcode failed"
			if t := stderr.String(); t != "" {
				msg += ": " + t
			}
			p.err = exerr.Wrap(err, msg).WithType(yotto.ErrProcess).NoLog().Build()
			log.Warn().Err(err).Str("video", string(ss.video)).Int("start", n).Str("stderr", stderr.String()).Msg("HLS encoder failed")
		}
	}()
	return p, nil
}

// HLSProfile is the profile of HLS streams: always H.264/AAC (the only codecs every HLS client plays) with the
// resolution, preset and CRF of the settings; VP9 and custom arguments apply to the other transcodes only.
func (t TranscodeSettings) HLSProfile() TranscodeProfile {
	t.Profile = ProfileH264
	t.CustomArgs = ""
	return t.Build()
}

// HLSArgs is the ffmpeg command line of an HLS encoder from segment start on. Input seeking (-ss before -i) is
// frame accurate when transcoding, the output timestamps are shifted to the segment's place in the video, and the
// keyframes forced every keyframeSeconds make the muxer cut exactly at the segment boundaries of HLSSegments.
func (p TranscodeProfile) HLSArgs(input string, start int) []string {
	at := start * HLSSegmentSeconds
	args := []string{
		"-hide_banner", "-nostdin", "-v", "error",
		"-readrate", strconv.FormatFloat(hlsReadRate, 'f', -1, 64), "-readrate_initial_burst", strconv.Itoa(hlsBurstSeconds),
		"-ss", strconv.Itoa(at), "-i", input,
	}
	args = append(args, p.encodeArgs(true)...)
	return append(args,
		"-output_ts_offset", strconv.Itoa(at+hlsTSOffset),
		"-f", "hls", "-hls_time", strconv.Itoa(HLSSegmentSeconds), "-hls_list_size", "0", "-hls_flags", "temp_file",
		"-hls_segment_type", "mpegts", "-start_number", strconv.Itoa(start), "-hls_segment_filename", "seg-%d.ts",
		"index.m3u8",
	)
}

// hlsSessionIDs lists the open sessions (tests).
func (s *Service) hlsSessionIDs() []string {
	ids := make([]string, 0)
	for _, ss := range s.hlsList() {
		ids = append(ids, ss.id)
	}
	slices.Sort(ids)
	return ids
}
