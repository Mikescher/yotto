package handler

import (
	"context"
	"errors"
	"net/http"
	"path"
	"strconv"
	"sync/atomic"
	"time"

	"yotto/db"
	"yotto/services/media"

	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
)

// MediaTranscode serves the cached transcode of the current file and profile with range support;
// 404 when there is none (the player then streams live).
func (h Handler) MediaTranscode(pctx ginext.PreContext) ginext.HTTPResponse {
	var u idURI
	ctx, g, errResp := pctx.URI(&u).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	notFound := ginext.Text(http.StatusNotFound, "no cached transcode")
	vf, err := h.playableVideo(ctx, u.ID)
	if err != nil {
		return ginext.Error(err)
	}
	if vf == nil {
		return notFound
	}
	e, err := h.app.Media.CachedTranscode(ctx, vf.ID, vf.Size, vf.MTime)
	if err != nil {
		return ginext.Error(err)
	}
	if e == nil {
		return notFound
	}
	f, err := openInRoot(h.app.Media.CacheDir(), *e.Path)
	if err != nil {
		return notFound
	}
	if g.Request.Method == http.MethodGet {
		if err := h.app.Media.TouchTranscode(ctx, *e); err != nil {
			log.Warn().Err(err).Str("video", string(vf.ID)).Msg("Failed to record transcode access")
		}
	}
	return ginext.Seekable(path.Base(*e.Path), media.TranscodeContentType(*e), stopStream(h.app.Stopping(), g, f)).
		WithHeader("Cache-Control", "private, no-transform").
		WithHeader("ETag", `"`+e.Version()+`"`).
		WithHeader("X-Content-Type-Options", "nosniff")
}

// MediaLive transcodes the video live from ?t=<seconds>; a seek in the player restarts it. The stream has no
// length and no ranges. ffmpeg ends with the request (client gone, server stopping).
func (h Handler) MediaLive(pctx ginext.PreContext) ginext.HTTPResponse {
	var u idURI
	ctx, g, errResp := pctx.URI(&u).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	vf, err := h.playableVideo(ctx, u.ID)
	if err != nil {
		return ginext.Error(err)
	}
	if vf == nil {
		return ginext.Text(http.StatusNotFound, "video not found")
	}
	offset, _ := strconv.ParseFloat(g.Query("t"), 64)
	if offset < 0 || offset != offset || offset > 1e7 {
		offset = 0
	}
	return &liveResponse{h: h, vf: *vf, offset: offset}
}

// liveIdleTimeout ends a live transcode whose client accepted no data for that long (a paused player keeps the
// connection open and ffmpeg blocks on the pipe): ffmpeg is killed and the live slot freed. The player restarts the
// stream at its position when it plays on.
const liveIdleTimeout = 90 * time.Second

type liveResponse struct {
	h      Handler
	vf     db.VideoFile
	offset float64
}

func (r *liveResponse) Write(g *gin.Context) {
	ctx, cancel := context.WithCancel(g.Request.Context())
	defer cancel()
	rc := http.NewResponseController(g.Writer)
	// the deadline unblocks a write that hangs on a paused player
	abort := func() {
		cancel()
		_ = rc.SetWriteDeadline(time.Now())
	}
	stop := context.AfterFunc(r.h.app.Stopping(), abort)
	defer stop()

	src := media.Source{ID: r.vf.ID, PlaylistID: r.vf.PlaylistID, Root: r.vf.Root, RelPath: r.vf.RelPath, Size: r.vf.Size, MTime: r.vf.MTime}
	ls, err := r.h.app.Media.StartLive(ctx, src, r.offset)
	if errors.Is(err, media.ErrLiveLimit) {
		g.Header("Retry-After", "5")
		g.Header("Cache-Control", "no-store")
		g.String(http.StatusServiceUnavailable, "Alle Live-Transcodes sind belegt. Bitte gleich noch einmal versuchen.")
		return
	}
	if err != nil {
		if ctx.Err() == nil {
			log.Error().Err(err).Str("video", string(r.vf.ID)).Msg("Failed to start live transcode")
			g.String(http.StatusInternalServerError, "live transcode failed")
		}
		return
	}
	defer ls.Close()

	h := g.Writer.Header()
	h.Set("Content-Type", ls.Profile.ContentType())
	h.Set("Cache-Control", "no-store")
	h.Set("Accept-Ranges", "none")
	h.Set("X-Accel-Buffering", "no")
	h.Set("X-Content-Type-Options", "nosniff")

	start := time.Now()
	w := &firstByteWriter{w: g.Writer}
	w.last.Store(start.UnixNano())
	stopWatch := watchIdle(liveIdleTimeout, w.lastWrite, abort)
	err = ls.Run(ctx, w)
	idle := stopWatch()
	ev := log.Debug().Str("video", string(r.vf.ID)).Float64("offset", r.offset).Int64("bytes", w.n).Dur("duration", time.Since(start))
	if w.n > 0 {
		ev = ev.Dur("first_byte", w.first.Sub(start))
	}
	switch {
	case idle:
		ev.Msg("Live transcode stopped: client idle")
	case err == nil:
		ev.Msg("Live transcode finished")
	case ctx.Err() != nil || w.err != nil:
		ev.Msg("Live transcode ended by client")
	case w.n == 0:
		log.Warn().Err(err).Str("video", string(r.vf.ID)).Msg("Live transcode failed")
		h.Set("Content-Type", "text/plain; charset=utf-8")
		g.String(http.StatusBadGateway, "Transcode fehlgeschlagen: "+media.ErrorText(err))
	default:
		log.Warn().Err(err).Str("video", string(r.vf.ID)).Msg("Live transcode broke off")
	}
}

func (r *liveResponse) WithHeader(string, string) ginext.HTTPResponse { return r }

func (r *liveResponse) WithCookie(string, string, int, string, string, bool, bool) ginext.HTTPResponse {
	return r
}

func (r *liveResponse) IsSuccess() bool { return true }

// firstByteWriter sends the status line with the first bytes of the stream (so a failing ffmpeg can still
// answer with an error) and flushes every chunk: the player should not wait for a full buffer.
type firstByteWriter struct {
	w     gin.ResponseWriter
	n     int64
	first time.Time
	// err is the first failed write: the client is gone
	err error
	// last is the end of the last successful write (unix nanos)
	last atomic.Int64
}

func (f *firstByteWriter) lastWrite() time.Time {
	return time.Unix(0, f.last.Load())
}

// watchIdle calls onIdle once when lastWrite lies more than timeout back. stop ends the watch and returns only when
// onIdle cannot run any more (it touches the response, which must not happen after the handler); fired reports
// whether it ran.
func watchIdle(timeout time.Duration, lastWrite func() time.Time, onIdle func()) (stop func() (fired bool)) {
	quit := make(chan struct{})
	done := make(chan struct{})
	var idle bool
	go func() {
		defer close(done)
		t := time.NewTicker(max(timeout/6, 10*time.Millisecond))
		defer t.Stop()
		for {
			select {
			case <-quit:
				return
			case now := <-t.C:
				if now.Sub(lastWrite()) > timeout {
					idle = true
					onIdle()
					return
				}
			}
		}
	}()
	return func() bool {
		close(quit)
		<-done
		return idle
	}
}

func (f *firstByteWriter) Write(p []byte) (int, error) {
	if f.n == 0 {
		f.first = time.Now()
		f.w.WriteHeader(http.StatusOK)
	}
	n, err := f.w.Write(p)
	f.n += int64(n)
	if err != nil {
		f.err = err
		return n, err
	}
	f.w.Flush()
	f.last.Store(time.Now().UnixNano())
	return n, nil
}
