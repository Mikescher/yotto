package views

import (
	"bytes"
	"context"
	"net/http"
	"strconv"
	"time"

	"yotto"
	"yotto/db"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
	"github.com/a-h/templ"
)

// Placeholders emitted by the layout footer and substituted after rendering, when all timings are known.
const (
	PlaceholderDBTime     = "@@YOTTO_TIMING_DB@@"
	PlaceholderDBCount    = "@@YOTTO_TIMING_DBCOUNT@@"
	PlaceholderRenderTime = "@@YOTTO_TIMING_RENDER@@"
	PlaceholderTotalTime  = "@@YOTTO_TIMING_TOTAL@@"
)

func Render(ctx context.Context, comp templ.Component) ginext.HTTPResponse {
	return RenderStatus(ctx, http.StatusOK, comp)
}

func RenderStatus(ctx context.Context, status int, comp templ.Component) ginext.HTTPResponse {
	var buf bytes.Buffer

	renderStart := time.Now()
	if err := comp.Render(ctx, &buf); err != nil {
		return ginext.Error(exerr.Wrap(err, "failed to render page").WithType(yotto.ErrRender).Build())
	}
	renderTime := time.Since(renderStart)

	var dbTime, total time.Duration
	var dbCount int
	if t := db.TimingFromContext(ctx); t != nil {
		dbTime = t.DBTime()
		dbCount = t.DBCount()
		total = time.Since(t.Start)
	}

	out := buf.Bytes()
	out = bytes.ReplaceAll(out, []byte(PlaceholderDBTime), []byte(FormatDuration(dbTime)))
	out = bytes.ReplaceAll(out, []byte(PlaceholderDBCount), []byte(strconv.Itoa(dbCount)))
	out = bytes.ReplaceAll(out, []byte(PlaceholderRenderTime), []byte(FormatDuration(renderTime)))
	out = bytes.ReplaceAll(out, []byte(PlaceholderTotalTime), []byte(FormatDuration(total)))

	return ginext.Data(status, "text/html; charset=utf-8", out).WithHeader("Cache-Control", "no-store")
}

func FormatDuration(d time.Duration) string {
	switch {
	case d < time.Millisecond:
		return strconv.FormatFloat(float64(d)/float64(time.Millisecond), 'f', 2, 64) + "ms"
	case d < 10*time.Second:
		return strconv.FormatFloat(float64(d)/float64(time.Millisecond), 'f', 1, 64) + "ms"
	default:
		return strconv.FormatFloat(d.Seconds(), 'f', 1, 64) + "s"
	}
}
