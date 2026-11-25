package handler

import (
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"yotto/api/reqctx"
	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
)

var thumbTypes = map[string]string{
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".webp": "image/webp",
	".png":  "image/png",
}

// MediaThumb serves the thumbnail sidecar of a video straight from the library folder (read-only).
// The file is opened through os.Root, so neither ".." nor a symlink can leave the playlist folder.
func (h Handler) MediaThumb(pctx ginext.PreContext) ginext.HTTPResponse {
	var u idURI
	ctx, g, errResp := pctx.URI(&u).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	notFound := ginext.Text(http.StatusNotFound, "thumbnail not found")

	vf, err := h.app.DB.GetVideoFile(ctx, models.VideoID(u.ID))
	if err != nil {
		return ginext.Error(err)
	}
	if vf == nil || vf.ThumbPath == nil || vf.MissingSince != nil || !canBrowse(reqctx.Account(ctx), vf.PlaylistEnabled, vf.LibraryEnabled) {
		return notFound
	}

	rel := *vf.ThumbPath
	ctype, ok := thumbTypes[strings.ToLower(path.Ext(rel))]
	if !ok || !filepath.IsLocal(filepath.FromSlash(rel)) {
		return notFound
	}

	root, err := os.OpenRoot(vf.Root)
	if err != nil {
		return notFound
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(filepath.FromSlash(rel))
	if err != nil {
		return notFound
	}
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		return notFound
	}

	// the page links thumbnails with ?v=<scan signature prefix>; a rescan that changes the sidecar changes the URL
	cc := "private, max-age=300"
	if v := g.Query("v"); v != "" && strings.HasPrefix(vf.ScanSig, v) {
		cc = "private, max-age=31536000, immutable"
	}
	return ginext.Seekable(path.Base(rel), ctype, f).WithHeader("Cache-Control", cc)
}
