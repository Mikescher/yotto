package handler

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/gin-gonic/gin"
)

// stopStream wraps f so that the response ends as soon as the server starts shutting down: reads fail and a
// write blocked on a slow client (VLC, paused player) is released by a write deadline in the past.
// Without it http.Server.Shutdown waits for every open stream until its timeout.
func stopStream(stopping context.Context, g *gin.Context, f *os.File) *streamFile {
	rc := http.NewResponseController(g.Writer)
	stop := context.AfterFunc(stopping, func() {
		_ = rc.SetWriteDeadline(time.Now())
	})
	return &streamFile{f: f, stopping: stopping, stop: stop}
}

var errServerStopping = errors.New("server is shutting down")

// streamFile is an io.ReadSeekCloser; ginext.Seekable closes it after the response was written.
type streamFile struct {
	f        *os.File
	stopping context.Context
	stop     func() bool
}

func (s *streamFile) Read(p []byte) (int, error) {
	if s.stopping.Err() != nil {
		return 0, errServerStopping
	}
	return s.f.Read(p)
}

func (s *streamFile) Seek(offset int64, whence int) (int64, error) {
	return s.f.Seek(offset, whence)
}

func (s *streamFile) Close() error {
	s.stop()
	return s.f.Close()
}
