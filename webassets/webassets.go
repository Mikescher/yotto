// Package webassets serves the bundles and static files built by _gen/assets (make generate).
package webassets

import (
	"embed"
	"encoding/json"
	"mime"
	"net/http"
	"path"
	"strings"

	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
	"github.com/rs/zerolog/log"
)

//go:embed all:dist
var distFS embed.FS

// logical name -> hashed file name
var manifest = map[string]string{}

var hashedFiles = map[string]bool{}

func init() {
	data, err := distFS.ReadFile("dist/manifest.json")
	if err != nil {
		log.Warn().Msg("webassets: dist/manifest.json missing - run `make generate`")
		return
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		panic("webassets: invalid manifest.json: " + err.Error())
	}
	for _, v := range manifest {
		hashedFiles[v] = true
		hashedFiles[v+".map"] = true
	}
}

// URL returns the cache-busting URL of a logical asset name, e.g. URL("app.css") -> "/static/app.1A2B3C4D.css".
func URL(name string) string {
	if h, ok := manifest[name]; ok {
		return "/static/" + h
	}
	return "/static/" + name
}

func Handle(pctx ginext.PreContext) ginext.HTTPResponse {
	type uri struct {
		Sub string `uri:"sub"`
	}

	var u uri
	ctx, _, errResp := pctx.URI(&u).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	fn := strings.TrimLeft(path.Clean("/"+u.Sub), "/")
	if fn == "" || fn == "manifest.json" || strings.HasPrefix(path.Base(fn), ".") {
		return ginext.Text(http.StatusNotFound, "asset not found")
	}

	immutable := hashedFiles[fn]
	if !immutable {
		if h, ok := manifest[fn]; ok {
			fn = h
		}
	}

	data, err := distFS.ReadFile("dist/" + fn)
	if err != nil {
		return ginext.Text(http.StatusNotFound, "asset not found")
	}

	cc := "public, max-age=300"
	if immutable {
		cc = "public, max-age=31536000, immutable"
	}

	return ginext.Data(http.StatusOK, contentType(fn), data).WithHeader("Cache-Control", cc)
}

// Root serves a static file under a fixed root path such as /favicon.ico, where clients (KeePassXC, iOS) look
// for it without reading the HTML.
func Root(name string) func(pctx ginext.PreContext) ginext.HTTPResponse {
	return func(pctx ginext.PreContext) ginext.HTTPResponse {
		ctx, _, errResp := pctx.Start()
		if errResp != nil {
			return *errResp
		}
		defer ctx.Cancel()

		data, err := distFS.ReadFile("dist/" + manifest[name])
		if err != nil {
			return ginext.Text(http.StatusNotFound, "asset not found")
		}
		return ginext.Data(http.StatusOK, contentType(name), data).WithHeader("Cache-Control", "public, max-age=86400")
	}
}

func contentType(fn string) string {
	switch strings.ToLower(path.Ext(fn)) {
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".map":
		return "application/json"
	case ".svg":
		return "image/svg+xml"
	case ".ico":
		return "image/x-icon"
	}
	if ct := mime.TypeByExtension(path.Ext(fn)); ct != "" {
		return ct
	}
	return "application/octet-stream"
}
