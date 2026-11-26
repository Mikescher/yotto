package handler

import (
	"crypto/rand"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"yotto"
	"yotto/api/reqctx"
	"yotto/db"
	"yotto/services/auth"
	"yotto/services/media"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
	"github.com/rs/zerolog/log"
)

type hlsURI struct {
	ID   string `uri:"id" binding:"required"`
	File string `uri:"file" binding:"required"`
}

const hlsPlaylistFile = "index.m3u8"

// MediaHLS serves the HLS transcode of a video: /media/hls/<id>/index.m3u8 is a VOD playlist whose segment URIs
// (/media/hls/<id>/<session>-<n>.ts) carry a new session ID and a signature for the whole /media/hls/<id>/ scope,
// so players that send no cookie with media requests (iOS) still load them.
func (h Handler) MediaHLS(pctx ginext.PreContext) ginext.HTTPResponse {
	var u hlsURI
	ctx, g, errResp := pctx.URI(&u).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	notFound := ginext.Text(http.StatusNotFound, "video not found")
	vf, err := h.playableVideo(ctx, u.ID)
	if err != nil {
		return ginext.Error(err)
	}
	if vf == nil {
		return notFound
	}
	dur, err := h.videoDuration(ctx, *vf)
	if err != nil {
		return ginext.Error(err)
	}
	if dur <= 0 {
		return ginext.Text(http.StatusNotFound, "Die Länge des Videos ist unbekannt (noch keine ffprobe-Daten).")
	}
	segs := len(media.HLSSegments(dur))

	if u.File == hlsPlaylistFile {
		acc := reqctx.Account(ctx)
		base := "/media/hls/" + string(vf.ID) + "/"
		// a signed request hands its own signature on, so a link cannot renew itself past its expiry
		var query string
		if q := g.Request.URL.Query(); auth.HasSignature(q) && h.app.MediaURLs.Verify(g.Request.URL.Path, q, *acc) == nil {
			query = url.Values{"a": {q.Get("a")}, "e": {q.Get("e")}, "s": {q.Get("s")}}.Encode()
		} else {
			_, query, _ = strings.Cut(h.app.MediaURLs.Sign(base+hlsPlaylistFile, *acc), "?")
		}
		sid := newHLSSession()
		body := media.HLSPlaylist(dur, func(i int) string {
			return base + sid + "-" + strconv.Itoa(i) + ".ts?" + query
		})
		return ginext.Data(http.StatusOK, "application/vnd.apple.mpegurl", []byte(body)).
			WithHeader("Cache-Control", "no-store")
	}

	sid, n, ok := parseHLSSegment(u.File)
	if !ok || n >= segs {
		return ginext.Text(http.StatusNotFound, "segment not found")
	}
	src := media.Source{ID: vf.ID, PlaylistID: vf.PlaylistID, Root: vf.Root, RelPath: vf.RelPath, Size: vf.Size, MTime: vf.MTime}
	f, err := h.app.Media.HLSSegment(g.Request.Context(), sid, src, segs, n)
	switch {
	case errors.Is(err, media.ErrLiveLimit):
		return ginext.Text(http.StatusServiceUnavailable, "Alle Live-Transcodes sind belegt. Bitte gleich noch einmal versuchen.").
			WithHeader("Retry-After", "5").WithHeader("Cache-Control", "no-store")
	case g.Request.Context().Err() != nil:
		return ginext.Text(http.StatusServiceUnavailable, "request ended")
	case errors.Is(err, media.ErrHLSTimeout):
		return ginext.Text(http.StatusGatewayTimeout, "Das Segment wurde nicht rechtzeitig fertig.").
			WithHeader("Retry-After", "2").WithHeader("Cache-Control", "no-store")
	case errors.Is(err, media.ErrHLSSegmentMissing) || exerr.IsType(err, yotto.ErrEntityNotFound):
		return ginext.Text(http.StatusNotFound, "segment not found")
	case err != nil:
		log.Warn().Err(err).Str("video", string(vf.ID)).Int("segment", n).Msg("HLS segment failed")
		return ginext.Text(http.StatusBadGateway, "Transcode fehlgeschlagen: "+media.ErrorText(err)).WithHeader("Cache-Control", "no-store")
	}
	return ginext.Seekable(u.File, "video/mp2t", stopStream(h.app.Stopping(), g, f)).
		WithHeader("Cache-Control", "private, max-age=600").
		WithHeader("X-Content-Type-Options", "nosniff")
}

// videoDuration is the exact length (ffprobe of the current file), else the one from info.json; 0 = unknown.
func (h Handler) videoDuration(ctx *ginext.AppContext, vf db.VideoFile) (float64, error) {
	p, err := h.app.DB.GetVideoProbe(ctx, vf.ID)
	if err != nil {
		return 0, err
	}
	if p != nil && p.Error == nil && p.Duration != nil && *p.Duration > 0 && p.Fresh(vf.Size, vf.MTime) {
		return *p.Duration, nil
	}
	v, err := h.app.DB.GetVideo(ctx, vf.ID)
	if err != nil || v == nil || v.Duration == nil {
		return 0, err
	}
	return *v.Duration, nil
}

// parseHLSSegment splits "<session>-<n>.ts".
func parseHLSSegment(file string) (string, int, bool) {
	name, ok := strings.CutSuffix(file, ".ts")
	if !ok {
		return "", 0, false
	}
	sid, num, ok := strings.Cut(name, "-")
	if !ok || !media.ValidHLSSession(sid) || num == "" || len(num) > 7 {
		return "", 0, false
	}
	n, err := strconv.Atoi(num)
	if err != nil || n < 0 || strconv.Itoa(n) != num {
		return "", 0, false
	}
	return sid, n, true
}

func newHLSSession() string {
	return rand.Text()[:16]
}
