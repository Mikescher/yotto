package handler

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"time"

	"yotto/services/jobs"
	"yotto/services/live"

	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
	"github.com/gin-gonic/gin"
)

// keeps proxies from closing an idle stream
const ssePingInterval = 25 * time.Second

// Events is the SSE stream of live messages (/api/events). The first message is the current jobs summary.
func (h Handler) Events(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, _, errResp := pctx.Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	return &sseResponse{broker: h.app.Live, stopping: h.app.Stopping(), initial: func() (string, any) {
		return jobs.LiveSummary, h.app.Jobs.Summary()
	}}
}

type sseResponse struct {
	broker   *live.Broker
	stopping context.Context
	initial  func() (string, any)
}

func (r *sseResponse) Write(g *gin.Context) {
	sub := r.broker.Subscribe()
	defer sub.Close()

	rc := http.NewResponseController(g.Writer)
	// a write blocked on a dead client must not hold up the shutdown; the grace lets a live stream end cleanly
	stop := context.AfterFunc(r.stopping, func() { _ = rc.SetWriteDeadline(time.Now().Add(time.Second)) })
	defer stop()

	w := g.Writer
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	kind, data := r.initial()
	first, err := live.Encode(kind, data)
	if err != nil {
		return
	}
	if _, err := io.WriteString(w, "retry: 3000\n\n"); err != nil {
		return
	}
	if !writeSSE(w, first) {
		return
	}

	ping := time.NewTicker(ssePingInterval)
	defer ping.Stop()
	reqDone := g.Request.Context().Done()
	for {
		select {
		case <-reqDone:
			return
		case <-r.stopping.Done():
			return
		case <-ping.C:
			if _, err := io.WriteString(w, ": ping "+strconv.FormatInt(time.Now().Unix(), 10)+"\n\n"); err != nil {
				return
			}
			w.Flush()
		case m := <-sub.C:
			if !writeSSE(w, m) {
				return
			}
		}
	}
}

func writeSSE(w gin.ResponseWriter, m live.Message) bool {
	if _, err := io.WriteString(w, "event: "+m.Kind+"\ndata: "+string(m.Data)+"\n\n"); err != nil {
		return false
	}
	w.Flush()
	return true
}

func (r *sseResponse) WithHeader(string, string) ginext.HTTPResponse { return r }

func (r *sseResponse) WithCookie(string, string, int, string, string, bool, bool) ginext.HTTPResponse {
	return r
}

func (r *sseResponse) IsSuccess() bool { return true }
