package views

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/library"

	"github.com/a-h/templ"
)

// LibraryState is what the view/sort/width/mode menus choose. Mode is a browser preference only.
type LibraryState struct {
	View  models.LibraryView  `json:"view"`
	Sort  models.LibrarySort  `json:"sort"`
	Seed  string              `json:"seed,omitempty"`
	Width models.LibraryWidth `json:"width"`
	Mode  models.PlayMode     `json:"mode"`
}

type PickerItem struct {
	ID      models.PlaylistID
	Name    string
	Group   string
	Count   int64
	Dot     string
	Current bool
	// YT: a playlist without library, Count are its YouTube entries
	YT bool
}

// PickerSection is a run of playlists under one group header; Group "" has no header.
type PickerSection struct {
	Group string
	Items []PickerItem
}

type LibraryPageData struct {
	Picker []PickerSection
	// Key namespaces the browser preferences: the playlist ID, or "search".
	Key      string
	Base     string
	Defaults LibraryState
	State    LibraryState
	Videos   []models.VideoListItem
	Now      time.Time
	// WithDesc renders description snippets; without them the detailed view fetches them on demand.
	WithDesc bool

	Playlist  *models.PlaylistOverview
	ScanState string
	// HasYT: the playlist has API-sync data; YTGone and YTPending count the gone and pending cards.
	HasYT     bool
	YTGone    int
	YTPending int

	// global search only
	Query         string
	Truncated     bool
	PlaylistNames map[models.PlaylistID]string
}

func (d LibraryPageData) IsSearch() bool { return d.Playlist == nil }

func (d LibraryPageData) PickerLabel() string {
	if d.Playlist == nil {
		return "Alle Playlists"
	}
	return d.Playlist.FullName()
}

func (d LibraryPageData) Title() string {
	if d.Playlist == nil {
		if d.Query == "" {
			return "Suche"
		}
		return "Suche: " + d.Query
	}
	return d.Playlist.FullName()
}

func (d LibraryPageData) APIOnly() bool { return d.Playlist != nil && d.Playlist.APIOnly() }

type statusFilter struct {
	Key   string
	Label string
}

// statusFilters are the status toggles of the filter popover; a status only exists where cards can have it.
func (d LibraryPageData) statusFilters() []statusFilter {
	res := []statusFilter{{"new", "Neu"}}
	if d.HasYT {
		res = append(res, statusFilter{"gone", "Gelöscht"})
	}
	if d.Playlist != nil && !d.APIOnly() && d.Playlist.HasSyncedAPI() {
		res = append(res, statusFilter{"pending", "Ausstehend"})
	}
	return res
}

type libraryProps struct {
	Key      string       `json:"key"`
	Defaults LibraryState `json:"defaults"`
	Total    int          `json:"total"`
	Global   bool         `json:"global"`
	Statuses []string     `json:"statuses"`
}

func (d LibraryPageData) props() templ.Attributes {
	var st []string
	for _, f := range d.statusFilters() {
		st = append(st, f.Key)
	}
	js, err := templ.JSONString(libraryProps{Key: d.Key, Defaults: d.Defaults, Total: len(d.Videos), Global: d.IsSearch(), Statuses: st})
	if err != nil {
		return templ.Attributes{}
	}
	return templ.Attributes{"data-props": js}
}

// LinkWith is the page URL for the current state with one menu value changed; values equal to the default are left out.
func (d LibraryPageData) LinkWith(key string, value string) string {
	s := d.State
	switch key {
	case "view":
		s.View = models.LibraryView(value)
	case "sort":
		s.Sort = models.LibrarySort(value)
		if s.Sort == models.LibrarySortRandom {
			s.Seed = strconv.FormatInt(d.Now.UnixNano()%1_000_000, 36)
		}
	case "width":
		s.Width = models.LibraryWidth(value)
	}
	q := url.Values{}
	if d.Query != "" {
		q.Set("q", d.Query)
	}
	if s.View != d.Defaults.View {
		q.Set("view", string(s.View))
	}
	if s.Sort != d.Defaults.Sort || s.Sort == models.LibrarySortRandom {
		q.Set("sort", string(s.Sort))
	}
	if s.Sort == models.LibrarySortRandom && s.Seed != "" {
		q.Set("seed", s.Seed)
	}
	if s.Width != d.Defaults.Width {
		q.Set("width", string(s.Width))
	}
	if len(q) == 0 {
		return d.Base
	}
	return d.Base + "?" + q.Encode()
}

var libraryViews = []models.LibraryView{models.LibraryViewGrid, models.LibraryViewGridSmall, models.LibraryViewGridLarge, models.LibraryViewDetailed, models.LibraryViewCompact, models.LibraryViewTimeline}

var librarySorts = []models.LibrarySort{models.LibrarySortDateDesc, models.LibrarySortDateAsc, models.LibrarySortTitle, models.LibrarySortDuration, models.LibrarySortUploader, models.LibrarySortFilename, models.LibrarySortRandom}

// sorts are the menu entries; the playlist order only exists within one playlist.
func (d LibraryPageData) sorts() []models.LibrarySort {
	if d.IsSearch() {
		return librarySorts
	}
	return append([]models.LibrarySort{models.LibrarySortOrderDesc, models.LibrarySortOrderAsc}, librarySorts...)
}

var libraryWidths = []models.LibraryWidth{models.LibraryWidthNarrow, models.LibraryWidthNormal, models.LibraryWidthWide, models.LibraryWidthFull}

type playModeInfo struct {
	Mode models.PlayMode
	Desc string
	// Soon names the milestone that makes the mode available.
	Soon string
}

var libraryPlayModes = []playModeInfo{
	{models.PlayModeAuto, "Datei, wenn der Browser sie abspielen kann", ""},
	{models.PlayModeTranscode, "ffmpeg-Transcode, aus dem Cache oder live", ""},
	{models.PlayModeFile, "Original, seekbar", ""},
	{models.PlayModeDownload, "Datei herunterladen", ""},
	{models.PlayModeVLC, "vlc://-Link öffnen", ""},
	{models.PlayModeYouTube, "Originalseite öffnen", ""},
}

// pickerDot maps scan state (API-sync state without a library) to the status dot; "" renders a spinner.
func pickerDot(p models.PlaylistOverview, state string) string {
	if p.APIOnly() {
		switch a := p.APISync; {
		case a.LastSyncAt == nil:
			return "off"
		case a.LastError != nil:
			return "bad"
		default:
			return "ok"
		}
	}
	lib := p.Library
	switch {
	case state != "":
		return ""
	case lib == nil || lib.LastScanAt == nil:
		return "off"
	case lib.LastScanError != nil:
		return "bad"
	default:
		return "ok"
	}
}

// BuildPicker groups playlists (already in display order); a group sits where its first playlist is.
func BuildPicker(pls []models.PlaylistOverview, states map[models.PlaylistID]string, current models.PlaylistID) []PickerSection {
	var res []PickerSection
	groupIdx := map[string]int{}
	for _, p := range pls {
		it := PickerItem{ID: p.ID, Name: p.Name, Group: p.Group, Count: p.VideoCount, Dot: pickerDot(p, states[p.ID]), Current: p.ID == current, YT: p.APIOnly()}
		if it.YT {
			it.Count = p.YTListed
		}
		if p.Group == "" {
			if len(res) == 0 || res[len(res)-1].Group != "" {
				res = append(res, PickerSection{})
			}
			res[len(res)-1].Items = append(res[len(res)-1].Items, it)
			continue
		}
		if i, ok := groupIdx[p.Group]; ok {
			res[i].Items = append(res[i].Items, it)
			continue
		}
		groupIdx[p.Group] = len(res)
		res = append(res, PickerSection{Group: p.Group, Items: []PickerItem{it}})
	}
	return res
}

func (it PickerItem) search() string {
	if it.Group == "" {
		return db.Fold(it.Name)
	}
	return db.Fold(it.Group + " " + it.Name)
}

func playlistURL(id models.PlaylistID) string {
	return "/p/" + string(id)
}

func watchURL(id models.VideoID) string {
	return "/watch/" + string(id)
}

// FormatDuration renders seconds as m:ss or h:mm:ss.
func FormatVideoDuration(sec float64) string {
	s := int(sec + 0.5)
	h, m, ss := s/3600, (s/60)%60, s%60
	pad := func(n int) string {
		if n < 10 {
			return "0" + strconv.Itoa(n)
		}
		return strconv.Itoa(n)
	}
	if h > 0 {
		return strconv.Itoa(h) + ":" + pad(m) + ":" + pad(ss)
	}
	return strconv.Itoa(m) + ":" + pad(ss)
}

// FormatUploadDate turns YYYYMMDD into YYYY-MM-DD; anything else is shown as is.
func FormatUploadDate(d string) string {
	if len(d) == 8 {
		return d[:4] + "-" + d[4:6] + "-" + d[6:]
	}
	return d
}

// cardFlag is the one status chip of a card: gone before pending before new.
type cardFlag struct {
	Label string
	Class string
	Title string
}

func videoFlag(v models.VideoListItem, now time.Time) *cardFlag {
	switch {
	case v.GoneOnYT():
		return &cardFlag{"gelöscht", "bad", goneText(v.YT)}
	case v.Pending:
		return &cardFlag{"ausstehend", "warn", "In der YouTube-Playlist, aber noch nicht heruntergeladen"}
	case library.IsNew(v, now):
		return &cardFlag{"neu", "ok", ""}
	}
	return nil
}

func goneText(it *models.YTItem) string {
	var s string
	switch {
	case it.RemovedAt != nil:
		s = "Am " + it.RemovedAt.Local().Format("02.01.2006") + " aus der YouTube-Playlist verschwunden"
	case it.UnavailableSince != nil:
		s = "Seit " + it.UnavailableSince.Local().Format("02.01.2006") + " auf YouTube „" + it.Title + "“"
	}
	return s
}

func cardClass(v models.VideoListItem) string {
	c := "vc"
	if v.Placeholder {
		c += " ph"
	}
	if v.GoneOnYT() {
		c += " gone"
	}
	return c
}

func videoCardAttrs(v models.VideoListItem, m *models.PreviewMeta, now time.Time, withOrder bool) templ.Attributes {
	var a templ.Attributes
	if v.Placeholder {
		a = templ.Attributes{"data-yt": v.YT.VideoID}
	} else {
		a = previewAttrs(v, m)
	}
	a["data-f"] = v.RelPath
	if withOrder {
		a["data-o"] = strconv.Itoa(v.OrderRank)
	}
	if v.UploadDate != nil && *v.UploadDate != "" {
		a["data-d"] = *v.UploadDate
	}
	if v.Duration != nil {
		a["data-du"] = strconv.Itoa(library.DurationSeconds(*v.Duration))
	}
	if f := videoFlag(v, now); f != nil && f.Label == "neu" {
		a["data-n"] = "1"
	}
	if v.GoneOnYT() {
		a["data-g"] = "1"
	}
	if v.Pending {
		a["data-p"] = "1"
	}
	return a
}

func viewsText(n int64) string {
	if n == 1 {
		return "1 Aufruf"
	}
	return FormatInt(n) + " Aufrufe"
}

func descHead(v models.VideoListItem) string {
	if v.DescHead == nil {
		return ""
	}
	return strings.Join(strings.Fields(*v.DescHead), " ")
}

func resolution(v models.VideoListItem) string {
	if v.Height == nil || *v.Height <= 0 {
		return ""
	}
	return strconv.FormatInt(*v.Height, 10) + "p"
}

func strOr(p *string, def string) string {
	if p == nil || *p == "" {
		return def
	}
	return *p
}

func (d LibraryPageData) syncText() (string, string, bool) {
	a := d.Playlist.APISync
	switch {
	case a.LastSyncAt == nil:
		return "noch nicht synchronisiert", "", false
	case a.LastError != nil:
		return "Sync fehlgeschlagen", "Letzter Sync: " + FormatTime(*a.LastSyncAt) + " – " + *a.LastError, true
	}
	return "Sync " + RelTime(*a.LastSyncAt), "Letzter Sync mit YouTube: " + FormatTime(*a.LastSyncAt), false
}

func (d LibraryPageData) countText() string {
	n := int64(len(d.Videos))
	if n == 1 {
		return "1 Video"
	}
	return FormatInt(n) + " Videos"
}

func (d LibraryPageData) totalSize() int64 {
	var s int64
	for _, v := range d.Videos {
		s += v.Size
	}
	return s
}

func (d LibraryPageData) playlistCount() int {
	seen := map[models.PlaylistID]bool{}
	for _, v := range d.Videos {
		seen[v.PlaylistID] = true
	}
	return len(seen)
}

func playlistCountText(n int) string {
	if n == 1 {
		return "1 Playlist"
	}
	return FormatInt(int64(n)) + " Playlists"
}
