package views

import (
	"strconv"
	"time"

	"yotto/models"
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
	ScanState    string
	Selected     bool
	OrderEnabled bool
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

type moduleStub struct {
	Name      string
	Desc      string
	Milestone string
}

var laterModules = []moduleStub{
	{"Download", "Neue Videos per yt-dlp laden", "M6"},
	{"API-Sync", "Playlist per YouTube Data API abgleichen, Löschungen erkennen", "M5"},
	{"Thumbnail-Export", "Fehlende Thumbnails als Datei neben die Videos schreiben", "M7"},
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
