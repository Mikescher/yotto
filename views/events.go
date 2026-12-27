package views

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strconv"
	"time"

	"yotto/models"
)

// EventRow is one change-log entry prepared for display.
type EventRow struct {
	models.Event
	Playlist     string
	PlaylistGone bool
	Account      string
	// Details is the indented details JSON; empty when Items replace it.
	Details string
	// Items are the videos of a summary event (with ID and title), Count the number of entries it covers.
	Items []EventItem
	Count int
}

type EventItem struct {
	VideoID string
	Title   string
	// Href is set for items without a local video (YouTube entries of the API sync)
	Href string
}

func (it EventItem) Link() string {
	if it.Href != "" {
		return it.Href
	}
	return watchURL(videoIDOf(it.VideoID))
}

// EventNames resolves the references of events.
type EventNames struct {
	Playlists map[string]string
	Accounts  map[models.AccountID]string
}

func BuildEventRows(evs []models.Event, n EventNames) []EventRow {
	rows := make([]EventRow, 0, len(evs))
	for _, e := range evs {
		r := EventRow{Event: e}
		if e.PlaylistID != nil {
			name, ok := n.Playlists[*e.PlaylistID]
			r.Playlist, r.PlaylistGone = name, !ok
		}
		if e.AccountID != nil {
			r.Account = n.Accounts[*e.AccountID]
		}
		if e.Details != nil {
			r.Items, r.Count = summaryItems(*e.Details)
			if len(r.Items) == 0 {
				r.Details = indentJSON(*e.Details)
			}
		}
		rows = append(rows, r)
	}
	return rows
}

// summaryItems extracts the videos of a summary event (services/events.Summary).
func summaryItems(raw string) ([]EventItem, int) {
	var s struct {
		Count int `json:"count"`
		Items []struct {
			ID    string `json:"id"`
			YT    string `json:"yt"`
			Title string `json:"title"`
		} `json:"items"`
	}
	if json.Unmarshal([]byte(raw), &s) != nil || s.Count == 0 {
		return nil, 0
	}
	res := make([]EventItem, 0, len(s.Items))
	for _, it := range s.Items {
		switch {
		case it.ID != "":
			res = append(res, EventItem{VideoID: it.ID, Title: it.Title})
		case it.YT != "":
			res = append(res, EventItem{Title: it.Title, Href: "https://www.youtube.com/watch?v=" + url.QueryEscape(it.YT)})
		default:
			return nil, 0
		}
	}
	return res, s.Count
}

func indentJSON(raw string) string {
	var b bytes.Buffer
	if json.Indent(&b, []byte(raw), "", "  ") != nil {
		return raw
	}
	return b.String()
}

func (r EventRow) HasDetails() bool {
	return r.Details != "" || len(r.Items) > 0
}

func (r EventRow) MoreItems() int {
	return r.Count - len(r.Items)
}

var eventChips = map[models.EventType][2]string{
	models.EventVideoFound:           {"Neu", "ok"},
	models.EventVideoReturned:        {"Wieder da", "ok"},
	models.EventVideoMissing:         {"Verschwunden", "bad"},
	models.EventVideoTitleChanged:    {"Titel", "warn"},
	models.EventThumbCreated:         {"Thumbnail", ""},
	models.EventPreviewCreated:       {"Preview", ""},
	models.EventTranscodeCached:      {"Transcode", ""},
	models.EventCacheCleaned:         {"Cache", ""},
	models.EventCacheMigrated:        {"Cache", "acc"},
	models.EventSettingChanged:       {"Einstellung", ""},
	models.EventPlaylistCreated:      {"Playlist", "acc"},
	models.EventPlaylistUpdated:      {"Playlist", "acc"},
	models.EventPlaylistDeleted:      {"Playlist", "warn"},
	models.EventAccountCreated:       {"Konto", ""},
	models.EventAccountPasswordReset: {"Konto", ""},
	models.EventAccountUpdated:       {"Konto", ""},
	models.EventAccountDeleted:       {"Konto", "warn"},
	models.EventAnonymousAccess:      {"Zugang", "warn"},
	models.EventLibraryScanFailed:    {"Scan-Fehler", "bad"},
	models.EventJobFailed:            {"Job-Fehler", "bad"},
	models.EventOrderImported:        {"Order", "acc"},
	models.EventOrderAppended:        {"Order", ""},
	models.EventOrderCommitted:       {"Order", "ok"},
	models.EventOrderKeyGenerated:    {"Order", ""},
	models.EventConnectionCreated:    {"Verbindung", "acc"},
	models.EventConnectionUpdated:    {"Verbindung", ""},
	models.EventConnectionDeleted:    {"Verbindung", "warn"},
	models.EventConnectionKey:        {"Verbindung", ""},
	models.EventConnectionLogin:      {"Verbindung", ""},
	models.EventStatusFailed:         {"Status", "bad"},
	models.EventStatusRecovered:      {"Wieder ok", "ok"},
	models.EventYTAdded:              {"YouTube", "ok"},
	models.EventYTRemoved:            {"Gelöscht", "bad"},
	models.EventYTTitleChanged:       {"YT-Titel", "warn"},
	models.EventTVCWritten:           {"TVC", "ok"},
	models.EventOrderReordered:       {"Order", ""},
	models.EventYTImported:           {"TVC-Import", "acc"},
	models.EventYtdlpUpdated:         {"yt-dlp", "ok"},
	models.EventYtdlpCookies:         {"yt-dlp", ""},
	models.EventPresetCreated:        {"Preset", "acc"},
	models.EventPresetUpdated:        {"Preset", ""},
	models.EventPresetDeleted:        {"Preset", "warn"},
	models.EventDuplicateSkipped:     {"Duplikat", "warn"},
	models.EventDuplicateOverridden:  {"Duplikat", "acc"},
	models.EventThumbExported:        {"Thumb-Export", "acc"},
}

func eventChipLabel(t models.EventType) string {
	if c, ok := eventChips[t]; ok {
		return c[0]
	}
	if d := t.Description(); d != "" {
		return d
	}
	return string(t)
}

func eventChipClass(t models.EventType) string {
	if c, ok := eventChips[t]; ok && c[1] != "" {
		return "chip " + c[1]
	}
	return "chip"
}

func eventTypeLabel(t models.EventType) string {
	if d := t.Description(); d != "" {
		return d
	}
	return string(t)
}

// eventTime is "25.11. 03:14", with the year for other years.
func eventTime(t time.Time) string {
	t = t.Local()
	if t.Year() == time.Now().Year() {
		return t.Format("02.01. 15:04")
	}
	return t.Format("02.01.2006 15:04")
}

type LogFilter struct {
	Type     string
	Playlist string
	Range    string
	Page     int
}

// DefaultLogRange is the range of the change log without a filter.
const DefaultLogRange = "7d"

// LogPageSize is the number of events per change-log page.
const LogPageSize = 50

var LogRanges = []selectOption{
	{"24h", "Letzte 24 h"},
	{"7d", "Letzte 7 Tage"},
	{"30d", "Letzte 30 Tage"},
	{"365d", "Letztes Jahr"},
	{"all", "Alles"},
}

func ValidLogRange(r string) bool {
	for _, o := range LogRanges {
		if o.Value == r {
			return true
		}
	}
	return false
}

// Since is the start of the selected range; nil = everything.
func (f LogFilter) Since(now time.Time) *time.Time {
	var d time.Duration
	switch f.Range {
	case "24h":
		d = 24 * time.Hour
	case "30d":
		d = 30 * 24 * time.Hour
	case "365d":
		d = 365 * 24 * time.Hour
	case "all":
		return nil
	default:
		d = 7 * 24 * time.Hour
	}
	return new(now.Add(-d))
}

// URL is the change log with this filter on the given page (1-based).
func (f LogFilter) URL(page int) string {
	q := url.Values{}
	if f.Type != "" {
		q.Set("type", f.Type)
	}
	if f.Playlist != "" {
		q.Set("playlist", f.Playlist)
	}
	if f.Range != "" && f.Range != DefaultLogRange {
		q.Set("range", f.Range)
	}
	if page > 1 {
		q.Set("page", strconv.Itoa(page))
	}
	if len(q) == 0 {
		return "/admin/log"
	}
	return "/admin/log?" + q.Encode()
}

// FragmentURL is URL(page) with ?fragment=list.
func (f LogFilter) FragmentURL() string {
	u := f.URL(f.Page)
	if u == "/admin/log" {
		return u + "?fragment=list"
	}
	return u + "&fragment=list"
}

func playlistLogURL(id string) string {
	return LogFilter{Playlist: id}.URL(1)
}

// Option is an entry of a select field.
type Option struct {
	Value string
	Label string
}

type AdminLogData struct {
	Filter    LogFilter
	Types     []Option
	Playlists []Option
	Rows      []EventRow
	Total     int64
	Pages     int
}

// liveProps makes the list reload on new events; only the first page shows them.
func (d AdminLogData) liveProps() liveRegionProps {
	if d.Filter.Page > 1 {
		return liveRegionProps{}
	}
	return liveRegionProps{URL: d.Filter.FragmentURL(), Kinds: []string{"event"}}
}

// liveRegionProps configure the live-region controller: on any message of Kinds it swaps [data-live] with URL.
type liveRegionProps struct {
	URL   string   `json:"url"`
	Kinds []string `json:"kinds"`
	// Delay debounces bursts of messages, in ms; 0 = controller default.
	Delay int `json:"delay,omitempty"`
}

func (d AdminLogData) rangeText() string {
	for _, r := range LogRanges {
		if r.Value == d.Filter.Range {
			return r.Label
		}
	}
	return ""
}

func videoIDOf(s string) models.VideoID {
	return models.VideoID(s)
}

func strOrDash(s string) string {
	if s == "" {
		return "–"
	}
	return s
}
