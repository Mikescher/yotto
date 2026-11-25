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
	ScanState string
	Selected  bool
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
		l := v.Description()
		if v == models.LibraryViewTimeline {
			l += " (ab M2)"
		}
		res = append(res, selectOption{string(v), l})
	}
	return res
}

func sortOptions() []selectOption {
	res := []selectOption{}
	for _, v := range models.LibrarySortValues() {
		l := v.Description()
		if v == models.LibrarySortOrderAsc || v == models.LibrarySortOrderDesc {
			l += " (ab M3)"
		}
		res = append(res, selectOption{string(v), l})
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
		l := v.Description()
		if v == models.PlayModeTranscode {
			l += " (ab M2)"
		}
		res = append(res, selectOption{string(v), l})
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
	{"Order", "Reihenfolge ins Order-Repo committen", "M3"},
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
