package views

import (
	"strconv"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/download"
)

type AdminPlaylistsData struct {
	Rows     []PlaylistRow
	Groups   []string
	Selected *PlaylistForm
	Flash    string
}

type PlaylistRow struct {
	models.PlaylistOverview
	// "", "queued" or "running"
	ScanState       string
	Selected        bool
	OrderEnabled    bool
	APISyncEnabled  bool
	DownloadEnabled bool
	ThumbExpEnabled bool
}

// PlaylistForm is the detail form; ID is empty for a new playlist.
type PlaylistForm struct {
	ID                models.PlaylistID
	Name              string
	Group             string
	YoutubePlaylistID string
	Enabled           bool
	Library           models.PlaylistLibrary
	Error             string

	// "ok", "missing" or "notdir"; empty when not checked
	PathState     string
	VideoCount    int64
	MissingCount  int64
	TotalSize     int64
	SidecarErrors int64
	ScanState     string

	Order models.PlaylistOrder
	// OrderState is the stored module including its sync state (nil = never configured)
	OrderState   *models.PlaylistOrder
	OrderEntries int64
	// OrderRepo is the configured remote ("" = none)
	OrderRepo    string
	OrderPushing bool

	APISync     models.PlaylistAPISync
	APISyncCron string
	// APISyncState is the stored module including its sync state (nil = never configured)
	APISyncState *models.PlaylistAPISync
	APISyncing   bool
	// APISyncMassRemoval: the last sync refused a mass removal and waits for confirmation
	APISyncMassRemoval bool
	YTCounts           *db.YTCounts
	YouTubeConns       []models.Connection
	WebDAVConns        []models.Connection
	Quota              []db.APIQuota

	Download download.Input
	// DownloadState is the stored module (nil = never configured), StoredTasks the stored tasks with their run state
	DownloadState   *models.PlaylistDownload
	StoredTasks     map[models.DownloadTaskID]models.DownloadTask
	DownloadRunning bool
	Presets         []models.YtdlpPreset
	YtdlpInstalled  bool
	LLMConns        []models.Connection
	// DedupCounts are the stored auto-dedup decisions (nil for a new playlist)
	DedupCounts *db.DedupCounts

	ThumbExport models.PlaylistThumbExport
	// ThumbExportState is the stored module (nil = never configured)
	ThumbExportState   *models.PlaylistThumbExport
	ThumbExportPending int64
	ThumbExportRunning bool
}

func (f PlaylistForm) IsNew() bool { return f.ID == "" }

func (f PlaylistForm) Title() string {
	if f.IsNew() {
		return "Neue Playlist"
	}
	if f.Group != "" {
		return f.Group + " / " + f.Name
	}
	return f.Name
}

func playlistHref(id models.PlaylistID) string {
	return "/admin/playlists/" + string(id) + "#detail"
}

// Action is the form target; the fragment keeps the detail box in view after the post.
func (f PlaylistForm) Action() string {
	if f.IsNew() {
		return "/admin/playlists#detail"
	}
	return playlistHref(f.ID)
}

func (f PlaylistForm) path(sub string) string {
	return "/admin/playlists/" + string(f.ID) + "/" + sub
}

type selectOption struct {
	Value string
	Label string
}

// options marks values that only work from a later milestone with a suffix.
func viewOptions() []selectOption {
	res := []selectOption{}
	for _, v := range models.LibraryViewValues() {
		res = append(res, selectOption{string(v), v.Description()})
	}
	return res
}

func sortOptions() []selectOption {
	res := []selectOption{}
	for _, v := range models.LibrarySortValues() {
		res = append(res, selectOption{string(v), v.Description()})
	}
	return res
}

func widthOptions() []selectOption {
	res := []selectOption{}
	for _, v := range models.LibraryWidthValues() {
		res = append(res, selectOption{string(v), v.Description()})
	}
	return res
}

func playModeOptions() []selectOption {
	res := []selectOption{}
	for _, v := range models.PlayModeValues() {
		res = append(res, selectOption{string(v), v.Description()})
	}
	return res
}

// scanStatus returns the dot class ("" = spinner), the status text and an optional detail hidden on phones.
func scanStatus(lib *models.PlaylistLibrary, state string) (dot string, text string, detail string) {
	switch {
	case lib == nil || !lib.Enabled:
		return "off", "Bibliothek aus", ""
	case state == "running":
		return "", "Scan läuft", ""
	case state == "queued":
		return "", "Scan geplant", ""
	case lib.LastScanAt == nil:
		return "off", "noch nicht gescannt", ""
	case lib.LastScanError != nil:
		return "bad", "Fehler", RelTime(*lib.LastScanAt)
	default:
		return "ok", RelTime(*lib.LastScanAt), scanDuration(lib)
	}
}

func scanDuration(lib *models.PlaylistLibrary) string {
	if lib.LastScanMS == nil {
		return ""
	}
	return shortDuration(time.Duration(*lib.LastScanMS) * time.Millisecond)
}

func shortDuration(d time.Duration) string {
	if d < time.Second {
		return strconv.FormatInt(d.Milliseconds(), 10) + " ms"
	}
	return strconv.FormatFloat(d.Seconds(), 'f', 1, 64) + " s"
}

func moveLabel(dir string) string {
	if dir == "up" {
		return "Nach oben"
	}
	return "Nach unten"
}

func scanTooltip(lib *models.PlaylistLibrary) string {
	if lib == nil {
		return ""
	}
	if lib.LastScanError != nil {
		return *lib.LastScanError
	}
	if lib.LastScanAt != nil {
		return "Letzter Scan: " + FormatTime(*lib.LastScanAt)
	}
	return ""
}

// orderStatus returns dot class ("" = spinner), text and detail of the order module, like scanStatus.
func orderStatus(f PlaylistForm) (dot string, text string, detail string) {
	o := f.OrderState
	switch {
	case o == nil || !o.Enabled:
		return "off", "Export aus", ""
	case f.OrderPushing:
		return "", "Commit läuft", ""
	case f.OrderRepo == "":
		return "warn", "kein Repo", ""
	case o.LastError != nil:
		return "bad", "Fehler", ""
	case o.Pending():
		return "warn", "ausstehend", RelTime(*o.ChangedAt)
	case o.LastCommitAt != nil:
		return "ok", "Commit", RelTime(*o.LastCommitAt)
	case o.SyncedAt != nil:
		return "ok", "aktuell", RelTime(*o.SyncedAt)
	default:
		return "off", "noch nicht exportiert", ""
	}
}

func orderTooltip(f PlaylistForm) string {
	o := f.OrderState
	switch {
	case o == nil:
		return ""
	case o.LastError != nil:
		return *o.LastError
	case o.LastCommit != nil && o.LastCommitAt != nil:
		return "Letzter Commit " + shortHash(*o.LastCommit) + ": " + FormatTime(*o.LastCommitAt)
	}
	return ""
}

func shortHash(h string) string {
	if len(h) > 10 {
		return h[:10]
	}
	return h
}

// apisyncStatus returns dot class ("" = spinner), text and detail of the API-sync module, like scanStatus.
func apisyncStatus(f PlaylistForm) (dot string, text string, detail string) {
	a := f.APISyncState
	switch {
	case a == nil || !a.Enabled:
		return "off", "Sync aus", ""
	case f.APISyncing:
		return "", "Sync läuft", ""
	case a.LastError != nil:
		return "bad", "Fehler", RelTime(*a.LastSyncAt)
	case a.LastSuccessAt != nil:
		return "ok", "Sync", RelTime(*a.LastSuccessAt)
	default:
		return "off", "noch nicht synchronisiert", ""
	}
}

func apisyncTooltip(f PlaylistForm) string {
	a := f.APISyncState
	switch {
	case a == nil:
		return ""
	case a.LastError != nil:
		return *a.LastError
	case a.LastSuccessAt != nil:
		return "Letzter Sync: " + FormatTime(*a.LastSuccessAt)
	}
	return ""
}

func connSelected(id *models.ConnectionID, c models.Connection) bool {
	return id != nil && *id == c.ID
}

// quotaOf is the quota spent today by the selected YouTube connection.
func quotaOf(f PlaylistForm) (int64, bool) {
	if f.APISync.ConnectionID == nil {
		return 0, false
	}
	for _, q := range f.Quota {
		if q.ConnectionID == *f.APISync.ConnectionID {
			return q.Units, true
		}
	}
	return 0, true
}
