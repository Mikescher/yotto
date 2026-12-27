package handler

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"yotto"
	"yotto/api/reqctx"
	"yotto/models"
	"yotto/services/apisync"
	"yotto/services/download"
	"yotto/services/fsprobe"
	"yotto/services/jobs"
	"yotto/services/ordersync"
	"yotto/services/playlists"
	"yotto/views"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
)

var playlistFlash = map[string]string{
	"created":   "Playlist angelegt, der Ordner wird im Hintergrund gescannt.",
	"saved":     "Gespeichert.",
	"unchanged": "Keine Änderungen.",
	"deleted":   "Playlist gelöscht.",
	"scan":      "Scan gestartet.",
	"media":     "Erzeugen von Thumbnails und Previews gestartet.",
	"scanall":   "Scan aller Bibliotheken gestartet.",
	"orderpush": "Order-Export gestartet.",
	"apisync":   "API-Sync gestartet.",
}

const brokenTasksMsg = "Download-Tasks unvollständig übertragen; bitte die Seite neu laden."

type playlistURI struct {
	ID models.PlaylistID `uri:"id" binding:"required"`
}

type playlistForm struct {
	Name            string `form:"name"`
	Group           string `form:"group"`
	YoutubePlaylist string `form:"youtube_playlist"`
	Enabled         bool   `form:"enabled"`
	Unlisted        bool   `form:"unlisted"`

	LibEnabled           bool   `form:"lib_enabled"`
	LibPath              string `form:"lib_path"`
	LibView              string `form:"lib_view"`
	LibSort              string `form:"lib_sort"`
	LibWidth             string `form:"lib_width"`
	LibMode              string `form:"lib_mode"`
	LibTitleFromFilename bool   `form:"lib_title_from_filename"`
	LibRecursion         int    `form:"lib_recursion"`
	LibFilter            string `form:"lib_filter"`
	LibPregenThumbs      bool   `form:"lib_pregen_thumbs"`
	LibPregenPreviews    bool   `form:"lib_pregen_previews"`
	LibPregenTranscodes  bool   `form:"lib_pregen_transcodes"`

	OrderEnabled  bool   `form:"order_enabled"`
	OrderFilename string `form:"order_filename"`

	APIEnabled        bool   `form:"api_enabled"`
	APIConnection     string `form:"api_connection"`
	APIAccount        string `form:"api_account"`
	APICron           string `form:"api_cron"`
	APIReverse        bool   `form:"api_reverse"`
	APINotify         bool   `form:"api_notify"`
	APINotifyVerified bool   `form:"api_notify_verified"`
	APIDryRun         bool   `form:"api_dry_run"`
	APITVCEnabled     bool   `form:"api_tvc_enabled"`
	APITVCConnection  string `form:"api_tvc_connection"`
	APITVCFolder      string `form:"api_tvc_folder"`

	DLEnabled bool   `form:"dl_enabled"`
	DLCron    string `form:"dl_cron"`
	DLNotify  bool   `form:"dl_notify"`
	DLDryRun  bool   `form:"dl_dry_run"`

	DLDedup          bool   `form:"dl_dedup"`
	DLDedupScope     string `form:"dl_dedup_scope"`
	DLDedupThreshold string `form:"dl_dedup_threshold"`
	DLDedupConn      string `form:"dl_dedup_conn"`
	DLDedupDryRun    bool   `form:"dl_dedup_dry_run"`
	// one entry per task row, in form order
	DLTaskID          []string `form:"dl_task_id"`
	DLTaskName        []string `form:"dl_task_name"`
	DLTaskEnabled     []string `form:"dl_task_enabled"`
	DLTaskPreset      []string `form:"dl_task_preset"`
	DLTaskTemplate    []string `form:"dl_task_template"`
	DLTaskTargetConn  []string `form:"dl_task_target_conn"`
	DLTaskTargetPath  []string `form:"dl_task_target_path"`
	DLTaskArchiveConn []string `form:"dl_task_archive_conn"`
	DLTaskArchivePath []string `form:"dl_task_archive_path"`

	TEEnabled bool   `form:"te_enabled"`
	TEConn    string `form:"te_conn"`
	TEPath    string `form:"te_path"`
	TEFormat  string `form:"te_format"`
	TEMode    string `form:"te_mode"`
}

// downloadInput collects the task rows; rows of different lengths mean a broken form.
func (f playlistForm) downloadInput() (*download.Input, bool) {
	n := len(f.DLTaskID)
	for _, l := range [][]string{f.DLTaskName, f.DLTaskEnabled, f.DLTaskPreset, f.DLTaskTemplate, f.DLTaskTargetConn, f.DLTaskTargetPath,
		f.DLTaskArchiveConn, f.DLTaskArchivePath} {
		if len(l) != n {
			return nil, false
		}
	}
	cfg := models.NewPlaylistDownload("")
	cfg.Enabled, cfg.Notify, cfg.DryRun = f.DLEnabled, f.DLNotify, f.DLDryRun
	cfg.DedupEnabled, cfg.DedupConnectionID, cfg.DedupDryRun = f.DLDedup, optConn(f.DLDedupConn), f.DLDedupDryRun
	if f.DLDedupScope != "" {
		cfg.DedupScope = models.DedupScope(f.DLDedupScope)
	}
	// percent in the form; empty keeps the default, an unreadable value fails validation
	if v := strings.TrimSpace(f.DLDedupThreshold); v != "" {
		cfg.DedupThreshold = -1
		if pc, err := strconv.ParseFloat(v, 64); err == nil {
			cfg.DedupThreshold = pc / 100
		}
	}
	in := &download.Input{Config: cfg, Cron: f.DLCron}
	for i := range n {
		in.Tasks = append(in.Tasks, models.DownloadTask{
			ID:                  models.DownloadTaskID(strings.TrimSpace(f.DLTaskID[i])),
			Name:                f.DLTaskName[i],
			Enabled:             f.DLTaskEnabled[i] == "1",
			PresetID:            models.PresetID(f.DLTaskPreset[i]),
			OutputTemplate:      f.DLTaskTemplate[i],
			TargetConnectionID:  optConn(f.DLTaskTargetConn[i]),
			TargetPath:          f.DLTaskTargetPath[i],
			ArchiveConnectionID: optConn(f.DLTaskArchiveConn[i]),
			ArchivePath:         f.DLTaskArchivePath[i],
		})
	}
	return in, true
}

func optConn(v string) *models.ConnectionID {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	return new(models.ConnectionID(v))
}

func (f playlistForm) input() playlists.Input {
	lib := models.NewPlaylistLibrary("")
	lib.Enabled = f.LibEnabled
	lib.Path = f.LibPath
	lib.DefaultView = models.LibraryView(f.LibView)
	lib.DefaultSort = models.LibrarySort(f.LibSort)
	lib.DefaultWidth = models.LibraryWidth(f.LibWidth)
	lib.DefaultPlayMode = models.PlayMode(f.LibMode)
	lib.TitleFromFilename = f.LibTitleFromFilename
	lib.RecursionDepth = f.LibRecursion
	lib.FileFilter = f.LibFilter
	lib.PregenThumbs = f.LibPregenThumbs
	lib.PregenPreviews = f.LibPregenPreviews
	lib.PregenTranscodes = f.LibPregenTranscodes
	order := &models.PlaylistOrder{Enabled: f.OrderEnabled, Filename: f.OrderFilename}
	api := &models.PlaylistAPISync{
		Enabled: f.APIEnabled, ConnectionID: optConn(f.APIConnection), AccountConnectionID: optConn(f.APIAccount), ReverseOrder: f.APIReverse, Notify: f.APINotify, NotifyVerified: f.APINotifyVerified, DryRun: f.APIDryRun,
		TVCEnabled: f.APITVCEnabled, TVCConnectionID: optConn(f.APITVCConnection), TVCFolder: f.APITVCFolder,
	}
	te := &models.PlaylistThumbExport{Enabled: f.TEEnabled, ConnectionID: optConn(f.TEConn), TargetPath: f.TEPath,
		Format: models.ThumbExportFormat(f.TEFormat), Mode: models.ThumbExportMode(f.TEMode)}
	in := playlists.Input{Name: f.Name, Group: f.Group, YoutubePlaylistID: f.YoutubePlaylist, Enabled: f.Enabled, Unlisted: f.Unlisted, Library: lib, Order: order,
		APISync: api, APISyncCron: f.APICron, ThumbExport: te}
	if dl, ok := f.downloadInput(); ok {
		in.Download = dl
	}
	return in
}

func actorID(ctx context.Context) *models.AccountID {
	if acc := reqctx.Account(ctx); acc != nil {
		return &acc.ID
	}
	return nil
}

func playlistsURL(id models.PlaylistID, msg string) string {
	u := "/admin/playlists"
	if id != "" {
		u += "/" + string(id)
	}
	if msg != "" {
		u += "?msg=" + url.QueryEscape(msg)
	}
	if id != "" {
		u += "#detail"
	}
	return u
}

// renderPlaylists renders the list with an optional detail form below it.
func (h Handler) renderPlaylists(ctx context.Context, status int, sel *views.PlaylistForm, msg string) ginext.HTTPResponse {
	overviews, err := h.app.DB.ListPlaylistOverviews(ctx)
	if err != nil {
		return ginext.Error(err)
	}

	states, err := h.app.Library.ScanStates(ctx)
	if err != nil {
		return ginext.Error(err)
	}

	d := views.AdminPlaylistsData{Selected: sel}
	if txt, ok := playlistFlash[msg]; ok {
		d.Flash = txt
	}
	groups := map[string]bool{}
	for _, o := range overviews {
		row := views.PlaylistRow{PlaylistOverview: o, ScanState: states[o.ID]}
		if sel != nil && sel.ID == o.ID {
			row.Selected = true
			sel.Browsable = o.Browsable()
			sel.VideoCount, sel.MissingCount, sel.TotalSize = o.VideoCount, o.MissingCount, o.TotalSize
		}
		d.Rows = append(d.Rows, row)
		if o.Group != "" {
			groups[o.Group] = true
		}
	}
	for g := range groups {
		d.Groups = append(d.Groups, g)
	}
	sort.Strings(d.Groups)

	orders, err := h.app.DB.ListPlaylistOrders(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	apis, err := h.app.DB.ListPlaylistAPISyncs(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	tes, err := h.app.DB.ListPlaylistThumbExports(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	for i := range d.Rows {
		d.Rows[i].DownloadEnabled = d.Rows[i].HasDownload()
		for _, te := range tes {
			if te.PlaylistID == d.Rows[i].ID && te.Enabled {
				d.Rows[i].ThumbExpEnabled = true
			}
		}
		for _, o := range orders {
			if o.PlaylistID == d.Rows[i].ID && o.Enabled {
				d.Rows[i].OrderEnabled = true
			}
		}
		for _, a := range apis {
			if a.PlaylistID == d.Rows[i].ID && a.Enabled {
				d.Rows[i].APISyncEnabled = true
			}
		}
	}

	if sel != nil {
		sel.PathState = pathState(sel.Library.Path)
		sel.ScanState = states[sel.ID]
		cfg, err := h.app.Order.RepoConfig(ctx)
		if err != nil {
			return ginext.Error(err)
		}
		sel.OrderRepo = cfg.Remote
		if !sel.IsNew() {
			n, err := h.app.DB.CountVideoSidecarErrors(ctx, sel.ID)
			if err != nil {
				return ginext.Error(err)
			}
			sel.SidecarErrors = n
			counts, err := h.app.DB.CountOrderEntries(ctx)
			if err != nil {
				return ginext.Error(err)
			}
			sel.OrderEntries = counts[sel.ID]
			for _, o := range orders {
				if o.PlaylistID == sel.ID {
					sel.OrderState = &o
				}
			}
			active, err := h.app.Jobs.ActiveKeys(ctx, ordersync.TypePush)
			if err != nil {
				return ginext.Error(err)
			}
			_, one := active[ordersync.TypePush+":"+string(sel.ID)]
			_, all := active[ordersync.TypePush]
			sel.OrderPushing = one || all

			for _, a := range apis {
				if a.PlaylistID == sel.ID {
					sel.APISyncState = &a
				}
			}
			ytCounts, err := h.app.DB.CountYTItems(ctx)
			if err != nil {
				return ginext.Error(err)
			}
			if c, ok := ytCounts[sel.ID]; ok {
				sel.YTCounts = &c
			}
			syncing, err := h.app.Jobs.ActiveKeys(ctx, apisync.TypeSync)
			if err != nil {
				return ginext.Error(err)
			}
			_, sel.APISyncing = syncing[apisync.TypeSync+":"+string(sel.ID)]

			if sel.DownloadState, err = h.app.DB.GetPlaylistDownload(ctx, sel.ID); err != nil {
				return ginext.Error(err)
			}
			stored, err := h.app.DB.ListDownloadTasks(ctx, &sel.ID)
			if err != nil {
				return ginext.Error(err)
			}
			sel.StoredTasks = map[models.DownloadTaskID]models.DownloadTask{}
			for _, t := range stored {
				sel.StoredTasks[t.ID] = t
			}
			dlActive, err := h.app.Jobs.ActiveKeys(ctx, download.TypePlaylist)
			if err != nil {
				return ginext.Error(err)
			}
			_, sel.DownloadRunning = dlActive[download.TypePlaylist+":"+string(sel.ID)]
			dd, err := h.app.DB.CountDedupDecisions(ctx, sel.ID)
			if err != nil {
				return ginext.Error(err)
			}
			sel.DedupCounts = &dd

			for _, te := range tes {
				if te.PlaylistID == sel.ID {
					sel.ThumbExportState = &te
				}
			}
			pending, err := h.app.DB.CountThumbExportPending(ctx)
			if err != nil {
				return ginext.Error(err)
			}
			sel.ThumbExportPending = pending[sel.ID]
			if sel.ThumbExportRunning, err = h.app.ThumbExp.Running(ctx, sel.ID); err != nil {
				return ginext.Error(err)
			}
		}
		if sel.LLMConns, err = h.app.Conns.ListByType(ctx, models.ConnectionTypeLLM); err != nil {
			return ginext.Error(err)
		}
		if sel.Presets, err = h.app.DB.ListPresets(ctx); err != nil {
			return ginext.Error(err)
		}
		sel.YtdlpInstalled = h.app.Ytdlp.Installed()
		if sel.YouTubeConns, err = h.app.Conns.ListByType(ctx, models.ConnectionTypeYouTube); err != nil {
			return ginext.Error(err)
		}
		if sel.AccountConns, err = h.app.Conns.ListByType(ctx, models.ConnectionTypeYouTubeAccount); err != nil {
			return ginext.Error(err)
		}
		if sel.WebDAVConns, err = h.app.Conns.ListByType(ctx, models.ConnectionTypeWebDAV); err != nil {
			return ginext.Error(err)
		}
		if sel.Quota, err = h.app.APISync.QuotaToday(ctx); err != nil {
			return ginext.Error(err)
		}
	}

	return views.RenderStatus(ctx, status, views.AdminPlaylistsPage(d))
}

func pathState(p string) string {
	if p == "" {
		return ""
	}
	st, ok := fsprobe.StatTimeout(p, 500*time.Millisecond)
	switch {
	case !ok:
		return "hung"
	case !st.Exists:
		return "missing"
	case !st.IsDir:
		return "notdir"
	default:
		return "ok"
	}
}

func formFromInput(id models.PlaylistID, in playlists.Input) *views.PlaylistForm {
	f := &views.PlaylistForm{
		ID:                id,
		Name:              in.Name,
		Group:             in.Group,
		YoutubePlaylistID: in.YoutubePlaylistID,
		Enabled:           in.Enabled,
		Unlisted:          in.Unlisted,
		Library:           in.Library,
	}
	if in.Order != nil {
		f.Order = *in.Order
	}
	if in.APISync != nil {
		f.APISync = *in.APISync
	}
	f.APISyncCron = in.APISyncCron
	if in.Download != nil {
		f.Download = *in.Download
	} else {
		f.Download = download.Input{Config: models.NewPlaylistDownload(id), Cron: download.DefaultCron}
	}
	f.ThumbExport = models.NewPlaylistThumbExport(id)
	if in.ThumbExport != nil {
		f.ThumbExport = *in.ThumbExport
	}
	return f
}

func (h Handler) loadPlaylistForm(ctx context.Context, id models.PlaylistID) (*views.PlaylistForm, error) {
	p, err := h.app.DB.GetPlaylist(ctx, id)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, exerr.New(yotto.ErrEntityNotFound, "playlist not found").Str("id", string(id)).Build()
	}
	lib, err := h.app.DB.GetPlaylistLibrary(ctx, id)
	if err != nil {
		return nil, err
	}
	f := &views.PlaylistForm{ID: p.ID, Name: p.Name, Group: p.Group, Enabled: p.Enabled, Unlisted: p.Unlisted}
	if p.YoutubePlaylistID != nil {
		f.YoutubePlaylistID = *p.YoutubePlaylistID
	}
	if lib != nil {
		f.Library = *lib
	} else {
		f.Library = models.NewPlaylistLibrary(id)
		f.Library.Enabled = false
	}
	ord, err := h.app.DB.GetPlaylistOrder(ctx, id)
	if err != nil {
		return nil, err
	}
	if ord != nil {
		f.Order = *ord
	}
	api, err := h.app.DB.GetPlaylistAPISync(ctx, id)
	if err != nil {
		return nil, err
	}
	f.APISync = models.NewPlaylistAPISync(id)
	if api != nil {
		f.APISync = *api
	}
	f.APISyncCron = apisync.DefaultCron
	sc, err := h.app.Jobs.Schedule(ctx, models.APISyncScheduleKey(id))
	if err != nil {
		return nil, err
	}
	if sc != nil {
		f.APISyncCron = sc.Cron
	}
	in, err := h.app.Playlists.LoadInput(ctx, id)
	if err != nil {
		return nil, err
	}
	f.Download = *in.Download
	f.ThumbExport = *in.ThumbExport
	return f, nil
}

type flashQuery struct {
	Msg string `form:"msg"`
}

func (h Handler) AdminPlaylistsPage(pctx ginext.PreContext) ginext.HTTPResponse {
	var q flashQuery
	ctx, _, errResp := pctx.Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	return h.renderPlaylists(ctx, http.StatusOK, nil, q.Msg)
}

func (h Handler) AdminPlaylistNewPage(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, _, errResp := pctx.Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	return h.renderPlaylists(ctx, http.StatusOK, &views.PlaylistForm{Enabled: true, Library: models.NewPlaylistLibrary(""),
		APISync: models.NewPlaylistAPISync(""), APISyncCron: apisync.DefaultCron,
		Download:    download.Input{Config: models.NewPlaylistDownload(""), Cron: download.DefaultCron},
		ThumbExport: models.NewPlaylistThumbExport("")}, "")
}

func (h Handler) AdminPlaylistPage(pctx ginext.PreContext) ginext.HTTPResponse {
	var u playlistURI
	var q flashQuery
	ctx, _, errResp := pctx.URI(&u).Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	f, err := h.loadPlaylistForm(ctx, u.ID)
	if err != nil {
		if exerr.IsType(err, yotto.ErrEntityNotFound) {
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	return h.renderPlaylists(ctx, http.StatusOK, f, q.Msg)
}

func (h Handler) AdminPlaylistCreate(pctx ginext.PreContext) ginext.HTTPResponse {
	var f playlistForm
	ctx, _, errResp := pctx.Form(&f).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	in := f.input()
	if in.Download == nil {
		form := formFromInput("", in)
		form.Error = brokenTasksMsg
		return h.renderPlaylists(ctx, http.StatusBadRequest, form, "")
	}
	p, err := h.app.Playlists.Create(ctx, in, actorID(ctx))
	if err != nil {
		if exerr.IsType(err, yotto.ErrValidation) {
			form := formFromInput("", in)
			form.Error = exerr.FromError(err).Message
			return h.renderPlaylists(ctx, http.StatusOK, form, "")
		}
		return ginext.Error(err)
	}
	if in.Library.Enabled {
		if _, err := h.app.Library.EnqueueScan(ctx, p.ID, jobs.Options{AccountID: actorID(ctx)}); err != nil {
			return ginext.Error(err)
		}
	}
	return ginext.Redirect(http.StatusSeeOther, playlistsURL(p.ID, "created"))
}

func (h Handler) AdminPlaylistUpdate(pctx ginext.PreContext) ginext.HTTPResponse {
	var u playlistURI
	var f playlistForm
	ctx, _, errResp := pctx.URI(&u).Form(&f).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	in := f.input()
	if in.Download == nil {
		form := formFromInput(u.ID, in)
		form.Error = brokenTasksMsg
		return h.renderPlaylists(ctx, http.StatusBadRequest, form, "")
	}
	_, changed, err := h.app.Playlists.Update(ctx, u.ID, in, actorID(ctx))
	if err != nil {
		if exerr.IsType(err, yotto.ErrValidation) {
			form := formFromInput(u.ID, in)
			form.Error = exerr.FromError(err).Message
			return h.renderPlaylists(ctx, http.StatusOK, form, "")
		}
		return ginext.Error(err)
	}
	if len(changed) == 0 {
		return ginext.Redirect(http.StatusSeeOther, playlistsURL(u.ID, "unchanged"))
	}
	if in.Library.Enabled && slices.ContainsFunc(changed, func(c string) bool {
		return !strings.HasPrefix(c, "order.") && !strings.HasPrefix(c, "download.") && !strings.HasPrefix(c, "thumbexport.")
	}) {
		if _, err := h.app.Library.EnqueueScan(ctx, u.ID, jobs.Options{AccountID: actorID(ctx)}); err != nil {
			return ginext.Error(err)
		}
	}
	if in.Order.Enabled && slices.ContainsFunc(changed, func(c string) bool { return strings.HasPrefix(c, "order.") }) {
		if _, err := h.app.Order.EnqueuePush(ctx, u.ID, jobs.Options{AccountID: actorID(ctx)}); err != nil {
			return ginext.Error(err)
		}
	}
	if in.ThumbExport.Enabled && in.ThumbExport.Mode == models.ThumbExportAuto && slices.ContainsFunc(changed, func(c string) bool {
		return strings.HasPrefix(c, "thumbexport.")
	}) {
		if _, err := h.app.ThumbExp.EnqueueRun(ctx, u.ID, jobs.Options{AccountID: actorID(ctx)}); err != nil {
			return ginext.Error(err)
		}
	}
	return ginext.Redirect(http.StatusSeeOther, playlistsURL(u.ID, "saved"))
}

// AdminPlaylistThumbExportRun queues the export of the playlist's pending thumbnails and opens the job.
func (h Handler) AdminPlaylistThumbExportRun(pctx ginext.PreContext) ginext.HTTPResponse {
	var u playlistURI
	ctx, _, errResp := pctx.URI(&u).IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	j, err := h.app.ThumbExp.EnqueueRun(ctx, u.ID, jobs.Options{AccountID: actorID(ctx)})
	if err != nil {
		if exerr.IsType(err, yotto.ErrEntityNotFound) {
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, "/admin/jobs/"+string(j.ID)+"#detail")
}

// AdminPlaylistAPISync queues a sync of the playlist with the YouTube API.
func (h Handler) AdminPlaylistAPISync(pctx ginext.PreContext) ginext.HTTPResponse {
	var u playlistURI
	ctx, _, errResp := pctx.URI(&u).IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if _, err := h.app.APISync.EnqueueSync(ctx, u.ID, jobs.Options{AccountID: actorID(ctx)}); err != nil {
		if exerr.IsType(err, yotto.ErrEntityNotFound) {
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, playlistsURL(u.ID, "apisync"))
}

type downloadRunForm struct {
	Task string `form:"task"`
}

// AdminPlaylistDownloadRun queues a download of the playlist (task = one task only) and opens the job.
func (h Handler) AdminPlaylistDownloadRun(pctx ginext.PreContext) ginext.HTTPResponse {
	var u playlistURI
	var f downloadRunForm
	ctx, _, errResp := pctx.URI(&u).Form(&f).IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	var task *models.DownloadTaskID
	if f.Task != "" {
		task = new(models.DownloadTaskID(f.Task))
	}
	j, err := h.app.Download.EnqueueRun(ctx, u.ID, task, jobs.Options{AccountID: actorID(ctx)})
	if err != nil {
		if exerr.IsType(err, yotto.ErrEntityNotFound) {
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, "/admin/jobs/"+string(j.ID)+"#detail")
}

// AdminPlaylistOrderPush queues the export of the playlist order into the order repository.
func (h Handler) AdminPlaylistOrderPush(pctx ginext.PreContext) ginext.HTTPResponse {
	var u playlistURI
	ctx, _, errResp := pctx.URI(&u).IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if _, err := h.app.Order.EnqueuePush(ctx, u.ID, jobs.Options{AccountID: actorID(ctx)}); err != nil {
		if exerr.IsType(err, yotto.ErrEntityNotFound) {
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, playlistsURL(u.ID, "orderpush"))
}

// AdminPlaylistOrderFile shows the order file as the export would write it.
func (h Handler) AdminPlaylistOrderFile(pctx ginext.PreContext) ginext.HTTPResponse {
	var u playlistURI
	ctx, _, errResp := pctx.URI(&u).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	p, err := h.app.DB.GetPlaylist(ctx, u.ID)
	if err != nil {
		return ginext.Error(err)
	}
	if p == nil {
		return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
	}
	text, err := h.app.Order.Export(ctx, u.ID)
	if err != nil {
		return ginext.Error(err)
	}
	return ginext.Text(http.StatusOK, text).WithHeader("Cache-Control", "no-store")
}

func (h Handler) AdminPlaylistDelete(pctx ginext.PreContext) ginext.HTTPResponse {
	var u playlistURI
	ctx, _, errResp := pctx.URI(&u).IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if err := h.app.Playlists.Delete(ctx, u.ID, actorID(ctx)); err != nil {
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, playlistsURL("", "deleted"))
}

func (h Handler) AdminPlaylistMove(pctx ginext.PreContext) ginext.HTTPResponse {
	type form struct {
		Dir string `form:"dir"`
	}
	var u playlistURI
	var f form
	ctx, _, errResp := pctx.URI(&u).Form(&f).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	dir := 1
	if f.Dir == "up" {
		dir = -1
	}
	if err := h.app.Playlists.Move(ctx, u.ID, dir, actorID(ctx)); err != nil {
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, playlistsURL("", ""))
}

func (h Handler) AdminPlaylistScan(pctx ginext.PreContext) ginext.HTTPResponse {
	var u playlistURI
	ctx, _, errResp := pctx.URI(&u).IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if _, err := h.app.Library.EnqueueScan(ctx, u.ID, jobs.Options{AccountID: actorID(ctx)}); err != nil {
		if exerr.IsType(err, yotto.ErrEntityNotFound) {
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, playlistsURL(u.ID, "scan"))
}

func (h Handler) AdminPlaylistsScanAll(pctx ginext.PreContext) ginext.HTTPResponse {
	ctx, _, errResp := pctx.IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if _, err := h.app.Library.EnqueueAllScans(ctx, jobs.Options{AccountID: actorID(ctx)}); err != nil {
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, playlistsURL("", "scanall"))
}

// AdminPlaylistMedia queues thumbnails and previews for all videos of the playlist, regardless of the pregeneration
// switches, and retries stored failures.
func (h Handler) AdminPlaylistMedia(pctx ginext.PreContext) ginext.HTTPResponse {
	var u playlistURI
	ctx, _, errResp := pctx.URI(&u).IgnoreWrongContentType().Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	if _, err := h.app.Media.EnqueuePlaylist(ctx, u.ID, true, true, jobs.Options{AccountID: actorID(ctx)}); err != nil {
		if exerr.IsType(err, yotto.ErrEntityNotFound) {
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	return ginext.Redirect(http.StatusSeeOther, playlistsURL(u.ID, "media"))
}
