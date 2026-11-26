package media

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"yotto"

	"git.blackforestbytes.com/BlackForestBytes/goext/cmdext"
	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

// LiveWait is how long a new live transcode waits for a free slot. A seek restarts the stream, and the browser's
// abort of the old request reaches the server only shortly after the new request.
const LiveWait = 3 * time.Second

var ErrLiveLimit = errors.New("too many live transcodes")

type liveLimiter struct {
	mu      sync.Mutex
	running int
	// closed and replaced whenever a slot frees up
	changed chan struct{}
}

func (l *liveLimiter) acquire(ctx context.Context, limit int, wait time.Duration) (func(), bool) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		l.mu.Lock()
		if l.running < limit {
			l.running++
			l.mu.Unlock()
			var once sync.Once
			return func() { once.Do(l.release) }, true
		}
		ch := l.changed
		l.mu.Unlock()
		select {
		case <-ch:
		case <-timer.C:
			return nil, false
		case <-ctx.Done():
			return nil, false
		}
	}
}

func (l *liveLimiter) release() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.running--
	close(l.changed)
	l.changed = make(chan struct{})
}

// LiveRunning is the number of live transcodes in progress.
func (s *Service) LiveRunning() int {
	s.live.mu.Lock()
	defer s.live.mu.Unlock()
	return s.live.running
}

// LiveStream is a prepared live transcode of one video; Run streams it.
type LiveStream struct {
	s       *Service
	Profile TranscodeProfile
	// work is the working directory of ffmpeg, removed by Close
	work    string
	input   string
	offset  float64
	release func()
}

// StartLive takes a live slot (waiting up to LiveWait) and prepares the transcode of src from offset seconds.
// It fails with ErrLiveLimit when all slots stay busy. Call Close when done.
func (s *Service) StartLive(ctx context.Context, src Source, offset float64) (*LiveStream, error) {
	ts, err := s.TranscodeSettings(ctx)
	if err != nil {
		return nil, err
	}
	input, err := src.abs(src.RelPath)
	if err != nil {
		return nil, err
	}
	release, ok := s.live.acquire(ctx, max(ts.LiveLimit, 1), LiveWait)
	if !ok {
		return nil, exerr.Wrap(ErrLiveLimit, "too many live transcodes").WithType(yotto.ErrProcess).Int("limit", ts.LiveLimit).NoLog().Build()
	}
	work, cleanup, err := s.tmpDir("live-" + string(src.ID))
	if err != nil {
		release()
		return nil, err
	}
	return &LiveStream{s: s, Profile: ts.Build(), work: work, input: input, offset: max(offset, 0), release: func() {
		cleanup()
		release()
	}}, nil
}

func (l *LiveStream) Close() {
	l.release()
}

// Run writes the transcode to w until ffmpeg ends, ctx ends or a write fails (client gone); ffmpeg and its
// process group are killed in the latter cases. A failure message carries the last lines of ffmpeg's stderr.
func (l *LiveStream) Run(ctx context.Context, w io.Writer) error {
	stderr := newTail(errStderrLines)
	_, err := cmdext.Runner(l.s.conf.FFmpeg).
		Args(l.Profile.LiveArgs(l.input, l.offset)).
		Context(ctx).
		KillProcessGroup().
		InheritEnv().
		Dir(l.work).
		DisableOutputBuffering().
		StdoutWriter(w).
		ListenStderr(stderr.add).
		FailOnExitCode().
		Run()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil || errors.Is(err, cmdext.ErrCanceled) {
		return exerr.Wrap(err, "live transcode cancelled").WithType(yotto.ErrProcess).NoLog().Build()
	}
	msg := "live transcode failed"
	if t := stderr.String(); t != "" {
		msg += ": " + t
	}
	// the handler logs it with the request context
	return exerr.Wrap(err, msg).WithType(yotto.ErrProcess).NoLog().Build()
}
