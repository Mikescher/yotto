package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"time"

	"yotto/api/handler"
	"yotto/api/middleware"
	"yotto/application"
	"yotto/views"
	"yotto/webassets"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
	"git.blackforestbytes.com/BlackForestBytes/goext/langext"
	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
)

type Router struct {
	engine  *ginext.GinWrapper
	app     *application.Application
	handler handler.Handler
	mw      *middleware.Middleware

	address    string
	port       string
	httpServer *http.Server
}

func NewRouter(app *application.Application) *Router {
	mw := middleware.New(app)

	r := &Router{
		engine: ginext.NewEngine(ginext.Options{
			AllowCors:             langext.PFalse,
			GinDebug:              new(app.Conf.GinDebug),
			SuppressGinLogs:       langext.PTrue,
			BufferBody:            langext.PFalse,
			Timeout:               new(120 * time.Second),
			ReadHeaderTimeout:     new(10 * time.Second),
			ListenerBeforeRequest: []func(g *gin.Context){mw.BeforeNoRoute},
			ListenerAfterRequest:  []func(g *gin.Context, resp ginext.HTTPResponse){mw.AfterNoRoute},
			DebugTrimHandlerPrefixes: []string{
				"api.(*Router).init.",
				"middleware.(*Middleware).",
				"handler.Handler.",
			},
		}),
		app:     app,
		handler: handler.New(app),
		mw:      mw,
		address: net.JoinHostPort(app.Conf.Host, strconv.Itoa(app.Conf.Port)),
	}

	r.init()

	return r
}

func (r *Router) init() {
	h := r.handler
	mw := r.mw

	root := r.engine.Routes().Use(mw.Recovery(), mw.Log(), mw.Timing())

	// ==== /static: hashed bundles and static files ====
	{
		static := root.Use(mw.Gzip())
		static.GET("/static/*sub").Handle(webassets.Handle)
		static.GET("/favicon.ico").Handle(webassets.Root("favicon.ico"))
		static.GET("/apple-touch-icon.png").Handle(webassets.Root("apple-touch-icon.png"))
	}

	withSession := root.Use(mw.Gzip(), mw.Session(), mw.CSRF())

	// ==== / : server-rendered HTML ====
	{
		html := withSession

		html.GET("/login").Handle(h.LoginPage)
		html.POST("/login").Handle(h.LoginSubmit)
		html.POST("/logout").Handle(h.Logout)

		user := html.Use(mw.RequireLogin())
		user.GET("/").Handle(h.LibraryIndex)
		user.GET("/p/:id").Handle(h.PlaylistPage)
		user.GET("/search").Handle(h.SearchPage)
		user.GET("/watch/:id").Handle(h.WatchPage)
		user.GET("/go/:id/:mode").Handle(h.Go)

		admin := html.Use(mw.RequireAdmin())
		admin.GET("/admin").Handle(h.AdminOverviewPage)
		admin.GET("/admin/playlists").Handle(h.AdminPlaylistsPage)
		admin.POST("/admin/playlists").Handle(h.AdminPlaylistCreate)
		admin.GET("/admin/playlists/new").Handle(h.AdminPlaylistNewPage)
		admin.POST("/admin/playlists/scan").Handle(h.AdminPlaylistsScanAll)
		admin.GET("/admin/playlists/:id").Handle(h.AdminPlaylistPage)
		admin.POST("/admin/playlists/:id").Handle(h.AdminPlaylistUpdate)
		admin.POST("/admin/playlists/:id/delete").Handle(h.AdminPlaylistDelete)
		admin.POST("/admin/playlists/:id/move").Handle(h.AdminPlaylistMove)
		admin.POST("/admin/playlists/:id/scan").Handle(h.AdminPlaylistScan)
		admin.POST("/admin/playlists/:id/media").Handle(h.AdminPlaylistMedia)
		admin.POST("/admin/playlists/:id/order/push").Handle(h.AdminPlaylistOrderPush)
		admin.POST("/admin/playlists/:id/apisync/sync").Handle(h.AdminPlaylistAPISync)
		admin.POST("/admin/playlists/:id/download/run").Handle(h.AdminPlaylistDownloadRun)
		admin.POST("/admin/playlists/:id/thumbexport/run").Handle(h.AdminPlaylistThumbExportRun)
		admin.GET("/admin/playlists/:id/dedup").Handle(h.AdminPlaylistDedupPage)
		admin.POST("/admin/playlists/:id/dedup/:decision/override").Handle(h.AdminPlaylistDedupOverride)
		admin.GET("/admin/playlists/:id/order.txt").Handle(h.AdminPlaylistOrderFile)
		admin.POST("/admin/videos/:id/media").Handle(h.AdminVideoMedia)
		admin.POST("/admin/videos/:id/transcode").Handle(h.AdminVideoTranscode)
		admin.GET("/admin/log").Handle(h.AdminLogPage)
		admin.GET("/admin/jobs").Handle(h.AdminJobsPage)
		admin.POST("/admin/jobs/start").Handle(h.AdminJobStart)
		admin.GET("/admin/jobs/:id").Handle(h.AdminJobPage)
		admin.GET("/admin/jobs/:id/log").Handle(h.AdminJobLog)
		admin.GET("/admin/jobs/:id/log.txt").Handle(h.AdminJobLogRaw)
		admin.POST("/admin/jobs/:id/cancel").Handle(h.AdminJobCancel)
		admin.POST("/admin/jobs/:id/retry").Handle(h.AdminJobRetry)
		admin.GET("/admin/cache").Handle(h.AdminCachePage)
		admin.POST("/admin/cache/generate").Handle(h.AdminCacheGenerate)
		admin.POST("/admin/cache/reconcile").Handle(h.AdminCacheReconcile)
		admin.POST("/admin/cache/orphans").Handle(h.AdminCacheOrphans)
		admin.GET("/admin/connections").Handle(h.AdminConnectionsPage)
		admin.POST("/admin/connections").Handle(h.AdminConnectionCreate)
		admin.GET("/admin/connections/new").Handle(h.AdminConnectionNewPage)
		admin.GET("/admin/connections/:id").Handle(h.AdminConnectionPage)
		admin.POST("/admin/connections/:id").Handle(h.AdminConnectionUpdate)
		admin.POST("/admin/connections/:id/delete").Handle(h.AdminConnectionDelete)
		admin.POST("/admin/connections/:id/key").Handle(h.AdminConnectionKey)
		admin.GET("/admin/connections/:id/login").Handle(h.AdminConnectionLoginState)
		admin.POST("/admin/connections/:id/login").Handle(h.AdminConnectionLogin)
		admin.GET("/admin/ytdlp").Handle(h.AdminYtdlpPage)
		admin.POST("/admin/ytdlp/update").Handle(h.AdminYtdlpUpdate)
		admin.POST("/admin/ytdlp/settings").Handle(h.AdminYtdlpSettings)
		admin.POST("/admin/ytdlp/cookies").Handle(h.AdminYtdlpCookiesUpload)
		admin.POST("/admin/ytdlp/cookies/delete").Handle(h.AdminYtdlpCookiesDelete)
		admin.POST("/admin/ytdlp/presets").Handle(h.AdminPresetCreate)
		admin.GET("/admin/ytdlp/presets/new").Handle(h.AdminPresetNewPage)
		admin.GET("/admin/ytdlp/presets/:id").Handle(h.AdminPresetPage)
		admin.POST("/admin/ytdlp/presets/:id").Handle(h.AdminPresetUpdate)
		admin.POST("/admin/ytdlp/presets/:id/delete").Handle(h.AdminPresetDelete)
		admin.GET("/admin/access").Handle(h.AdminAccessPage)
		admin.POST("/admin/access").Handle(h.AdminAccountCreate)
		admin.GET("/admin/access/new").Handle(h.AdminAccountNewPage)
		admin.POST("/admin/access/anonymous").Handle(h.AdminAccessAnonymous)
		admin.GET("/admin/access/:id").Handle(h.AdminAccountPage)
		admin.POST("/admin/access/:id").Handle(h.AdminAccountUpdate)
		admin.POST("/admin/access/:id/password").Handle(h.AdminAccountPassword)
		admin.POST("/admin/access/:id/delete").Handle(h.AdminAccountDelete)
		admin.GET("/admin/settings").Handle(h.AdminSettingsPage)
		admin.POST("/admin/settings").Handle(h.AdminSettingsSave)
		for _, it := range views.AdminNav {
			if it.Milestone != "" {
				admin.GET(it.Href).Handle(h.AdminPlaceholderPage(it))
			}
		}
	}

	// ==== /api : JSON ====
	{
		root.Use(mw.Gzip()).GET("/api/health").Handle(h.Health)

		// SSE: no gzip, a stream must reach the client message by message
		root.Use(mw.Session(), mw.RequireAdmin()).GET("/api/events").Handle(h.Events)

		api := withSession.Use(mw.RequireLogin()).Group("/api")
		r.initAPI(api)
	}

	// ==== /media : streams and images, never gzipped (range requests) ====
	{
		media := root.Use(mw.Session(), mw.MediaAuth()).Group("/media")
		r.initMedia(media)
	}

	r.engine.NoRoute(h.NotFound)
}

// initAPI registers the session-authenticated JSON endpoints.
func (r *Router) initAPI(api *ginext.GinRoutesWrapper) {
	api.GET("/playlists/:id/descriptions").Handle(r.handler.PlaylistDescriptions)
}

// initMedia registers the media routes (session or signed URL).
func (r *Router) initMedia(media *ginext.GinRoutesWrapper) {
	media.GET("/thumb/:id").Handle(r.handler.MediaThumb)
	media.GET("/thumb/:id/:variant").Handle(r.handler.MediaThumbVariant)
	media.GET("/preview/:id").Handle(r.handler.MediaPreview)
	media.GET("/file/:id").Handle(r.handler.MediaFile)
	media.HEAD("/file/:id").Handle(r.handler.MediaFile)
	media.GET("/download/:id").Handle(r.handler.MediaDownload)
	media.HEAD("/download/:id").Handle(r.handler.MediaDownload)
	media.GET("/transcode/:id").Handle(r.handler.MediaTranscode)
	media.HEAD("/transcode/:id").Handle(r.handler.MediaTranscode)
	media.GET("/live/:id").Handle(r.handler.MediaLive)
	media.GET("/hls/:id/:file").Handle(r.handler.MediaHLS)
}

// ListenAndServe binds the listener synchronously; later serve errors arrive through the channel.
func (r *Router) ListenAndServe() (chan error, error) {
	errChan, httpServer, err := r.engine.ListenAndServeHTTP(r.address, func(port string) { r.port = port })
	if err != nil {
		return nil, exerr.Wrap(err, "failed to start http server").Str("address", r.address).Build()
	}
	r.httpServer = httpServer
	return errChan, nil
}

// Port is the bound TCP port once ListenAndServe succeeded.
func (r *Router) Port() string {
	return r.port
}

// Stop waits for running requests until ctx ends and then closes the connections that are still open.
// Call app.BeginStop first, so media streams end right away instead of running into the deadline.
func (r *Router) Stop(ctx context.Context) error {
	if r.httpServer == nil {
		return nil
	}
	err := r.httpServer.Shutdown(ctx)
	if err == nil {
		return nil
	}
	if cerr := r.httpServer.Close(); cerr != nil {
		return exerr.Wrap(cerr, "failed to close http server").Build()
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		log.Warn().Msg("HTTP shutdown timed out, closed remaining connections")
		return nil
	}
	return exerr.Wrap(err, "failed to stop http server").Build()
}

func (r *Router) Engine() *ginext.GinWrapper {
	return r.engine
}
