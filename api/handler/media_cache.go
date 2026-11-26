package handler

import (
	"net/http"
	"path"

	"yotto/api/reqctx"
	"yotto/db"
	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
)

type cacheVariantURI struct {
	ID      string `uri:"id" binding:"required"`
	Variant string `uri:"variant" binding:"required"`
}

// MediaThumbVariant serves a generated WebP thumbnail (size s or m, from the video's current source) from the cache
// dir.
func (h Handler) MediaThumbVariant(pctx ginext.PreContext) ginext.HTTPResponse {
	var u cacheVariantURI
	ctx, g, errResp := pctx.URI(&u).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()
	if u.Variant != models.ThumbSmall && u.Variant != models.ThumbMedium {
		return ginext.Text(http.StatusNotFound, "thumbnail not found")
	}
	return h.serveCacheEntry(ctx, g.Query("v"), u.ID, models.CacheKindThumb, func(vf db.VideoFile) (string, bool) {
		if vf.ThumbSig == nil {
			return "", false
		}
		return models.ThumbVariant(u.Variant, *vf.ThumbSig), true
	}, "image/webp")
}

// MediaPreview serves the preview sprite (JPEG grid, layout in cache_entries.meta).
func (h Handler) MediaPreview(pctx ginext.PreContext) ginext.HTTPResponse {
	var u idURI
	ctx, g, errResp := pctx.URI(&u).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()
	return h.serveCacheEntry(ctx, g.Query("v"), u.ID, models.CacheKindPreview, func(db.VideoFile) (string, bool) { return "", true }, "image/jpeg")
}

// serveCacheEntry applies the access rules of /media/thumb. Pages link cache files with ?v=<version>; a matching
// version is immutable, regeneration changes the version and with it the URL.
func (h Handler) serveCacheEntry(ctx *ginext.AppContext, version string, id string, kind models.CacheKind, variantOf func(db.VideoFile) (string, bool), ctype string) ginext.HTTPResponse {
	notFound := ginext.Text(http.StatusNotFound, string(kind)+" not found")

	vf, err := h.app.DB.GetVideoFile(ctx, models.VideoID(id))
	if err != nil {
		return ginext.Error(err)
	}
	if vf == nil || vf.MissingSince != nil || !canBrowse(reqctx.Account(ctx), vf.PlaylistID, vf.PlaylistEnabled, vf.LibraryEnabled) {
		return notFound
	}
	variant, ok := variantOf(*vf)
	if !ok {
		return notFound
	}
	e, err := h.app.DB.GetCacheEntry(ctx, strOrEmpty(vf.FileHash), kind, variant)
	if err != nil {
		return ginext.Error(err)
	}
	if e == nil || e.Path == nil {
		return notFound
	}
	f, err := openInRoot(h.app.Media.CacheDir(), *e.Path)
	if err != nil {
		return notFound
	}

	cc := "private, max-age=300"
	if version == e.Version() {
		cc = "private, max-age=31536000, immutable"
	}
	return ginext.Seekable(path.Base(*e.Path), ctype, f).
		WithHeader("Cache-Control", cc).
		WithHeader("ETag", cacheETag(*e)).
		WithHeader("X-Content-Type-Options", "nosniff")
}

// cacheETag names the file content and the generation of a cache file: the file hash of the video plus the version
// (regeneration, e.g. a forced one, keeps the hash).
func cacheETag(e models.CacheEntry) string {
	return `"` + e.Hash[:min(len(e.Hash), 16)] + "-" + e.Version() + `"`
}

func strOrEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
