package handler

import (
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"yotto"
	"yotto/api/reqctx"
	"yotto/db"
	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
)

var videoTypes = map[string]string{
	".mp4":  "video/mp4",
	".m4v":  "video/mp4",
	".webm": "video/webm",
	".mkv":  "video/x-matroska",
	".mov":  "video/quicktime",
	".avi":  "video/x-msvideo",
	".flv":  "video/x-flv",
	".wmv":  "video/x-ms-wmv",
	".mpg":  "video/mpeg",
	".mpeg": "video/mpeg",
}

func videoContentType(rel string) string {
	if t, ok := videoTypes[strings.ToLower(path.Ext(rel))]; ok {
		return t
	}
	return "application/octet-stream"
}

// openInRoot opens a regular file below root; os.Root rejects "..", absolute paths and symlinks leaving root.
func openInRoot(root string, rel string) (*os.File, error) {
	if !filepath.IsLocal(filepath.FromSlash(rel)) {
		return nil, exerr.New(yotto.ErrFilesystem, "path is not local").Str("path", rel).Build()
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, exerr.Wrap(err, "failed to open library root").Str("root", root).Build()
	}
	defer func() { _ = r.Close() }()
	f, err := r.Open(filepath.FromSlash(rel))
	if err != nil {
		return nil, exerr.Wrap(err, "failed to open file").Str("path", rel).Build()
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, exerr.New(yotto.ErrFilesystem, "not a regular file").Str("path", rel).Build()
	}
	return f, nil
}

// playableVideo resolves a video the current account may watch; nil means 404.
func (h Handler) playableVideo(ctx *ginext.AppContext, id string) (*db.VideoFile, error) {
	vf, err := h.app.DB.GetVideoFile(ctx, models.VideoID(id))
	if err != nil || vf == nil {
		return nil, err
	}
	if vf.MissingSince != nil || !canBrowse(reqctx.Account(ctx), vf.PlaylistID, vf.PlaylistEnabled, vf.LibraryEnabled) {
		return nil, nil
	}
	return vf, nil
}

// MediaFile serves the video file itself with range support (http.ServeContent, int64 offsets).
func (h Handler) MediaFile(pctx ginext.PreContext) ginext.HTTPResponse {
	return h.serveVideo(pctx, false)
}

// MediaDownload serves the video file as attachment under its original file name.
func (h Handler) MediaDownload(pctx ginext.PreContext) ginext.HTTPResponse {
	return h.serveVideo(pctx, true)
}

func (h Handler) serveVideo(pctx ginext.PreContext, attachment bool) ginext.HTTPResponse {
	var u idURI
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
	f, err := openInRoot(vf.Root, vf.RelPath)
	if err != nil {
		return notFound
	}

	name := path.Base(vf.RelPath)
	resp := ginext.Seekable(name, videoContentType(vf.RelPath), stopStream(h.app.Stopping(), g, f)).
		WithHeader("Cache-Control", "private, no-transform").
		WithHeader("X-Content-Type-Options", "nosniff")
	if len(vf.ScanSig) >= 16 {
		// http.ServeContent answers If-Range / If-None-Match with it; scan_sig changes whenever the file does
		resp = resp.WithHeader("ETag", `"`+vf.ScanSig[:16]+`"`)
	}
	if attachment {
		resp = resp.WithHeader("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	}
	return resp
}
