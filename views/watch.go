package views

import (
	"encoding/json"
	"math"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"yotto/models"
	"yotto/services/auth"
	"yotto/services/media"

	"github.com/a-h/templ"
)

type WatchTab struct {
	Key   string
	Label string
	// Soon names the milestone that fills the tab; such tabs are shown disabled.
	Soon string
}

var WatchTabs = []WatchTab{
	{"desc", "Beschreibung", ""},
	{"timeline", "Timeline", ""},
	{"info", "Datei & Metadaten", ""},
	{"history", "Verlauf", ""},
}

// ValidWatchTab returns tab if it can be shown, else the description tab.
func ValidWatchTab(tab string) string {
	for _, t := range WatchTabs {
		if t.Key == tab && t.Soon == "" {
			return tab
		}
	}
	return "desc"
}

type WatchPageData struct {
	Video    models.Video
	Playlist models.PlaylistOverview
	Picker   []PickerSection
	// DefaultMode is the playlist default; the browser preference may override it.
	DefaultMode models.PlayMode
	Tab         string
	// StartAt is the ?t= offset in seconds.
	StartAt int
	UpNext  UpNextData

	Probe        *models.VideoProbe
	CacheEntries []models.CacheEntry
	// MediaJob: a generation job for this video is queued or running.
	MediaJob bool
	IsAdmin  bool

	Transcode TranscodeInfo
	History   WatchHistory
}

// TranscodeInfo is what the player needs for the transcode modes.
type TranscodeInfo struct {
	// Cached is the usable cached transcode, nil = live only.
	Cached     *models.CacheEntry
	CachedType string
	// Profile is the current profile (variant) and LiveType its MIME type for canPlayType.
	Profile  string
	LiveType string
	// Job: a transcode of this video into the cache is queued or running.
	Job bool
	// HLS is the signed URL of the HLS playlist ("" without a known duration); signed because iOS may load
	// playlist and segments without the session cookie.
	HLS string
}

// TranscodeEntry is the stored transcode of the current profile (also a failure), for the metadata tab.
func (d WatchPageData) TranscodeEntry() *models.CacheEntry {
	if d.Transcode.Cached != nil {
		return d.Transcode.Cached
	}
	return d.cacheEntry(models.CacheKindTranscode, d.Transcode.Profile)
}

// Duration is the exact length for the transcode seek bar: ffprobe first, info.json otherwise.
func (d WatchPageData) Duration() float64 {
	if p := d.Probe; p != nil && p.Error == nil && p.Duration != nil && p.Fresh(d.Video.Size, d.Video.MTime) {
		return *p.Duration
	}
	if d.Video.Duration != nil {
		return *d.Video.Duration
	}
	return 0
}

func (d WatchPageData) cacheEntry(kind models.CacheKind, variant string) *models.CacheEntry {
	for i := range d.CacheEntries {
		if e := &d.CacheEntries[i]; e.Kind == kind && e.Variant == variant {
			return e
		}
	}
	return nil
}

// Preview is the sprite URL and layout, or "" / nil when there is none.
func (d WatchPageData) Preview() (string, *models.PreviewMeta) {
	e := d.cacheEntry(models.CacheKindPreview, "")
	if e == nil || e.Path == nil {
		return "", nil
	}
	m := models.ParsePreviewMeta(e.Meta)
	if m == nil {
		return "", nil
	}
	return previewURL(d.Video.ID, e.CreatedAt), m
}

// PreviewError is the stored failure of the preview, if the last attempt failed.
func (d WatchPageData) PreviewError() string {
	if e := d.cacheEntry(models.CacheKindPreview, ""); e != nil && e.Path == nil && e.Error != nil {
		return *e.Error
	}
	return ""
}

// Effective fills what info.json does not say (codecs, resolution, duration) from ffprobe.
func (d WatchPageData) Effective() models.Video {
	v := d.Video
	p := d.Probe
	if p == nil || p.Error != nil {
		return v
	}
	if v.VCodec == nil && v.ACodec == nil {
		v.VCodec, v.ACodec = p.VCodec, p.ACodec
	}
	if v.Width == nil || v.Height == nil {
		v.Width, v.Height = p.Width, p.Height
	}
	if v.FPS == nil {
		v.FPS = p.FPS
	}
	if v.Duration == nil {
		v.Duration = p.Duration
	}
	return v
}

// probeLabel summarises the ffprobe result for the metadata tab.
func probeLabel(p *models.VideoProbe) string {
	parts := []string{}
	if p.Container != nil {
		parts = append(parts, *p.Container)
	}
	for _, c := range []*string{p.VCodec, p.ACodec} {
		if n := codecName(c); n != "" {
			parts = append(parts, n)
		}
	}
	if p.Width != nil && p.Height != nil {
		parts = append(parts, strconv.FormatInt(*p.Width, 10)+"×"+strconv.FormatInt(*p.Height, 10))
	}
	if p.FPS != nil {
		parts = append(parts, strconv.FormatFloat(*p.FPS, 'f', -1, 64)+" fps")
	}
	if p.Duration != nil {
		parts = append(parts, FormatVideoDuration(*p.Duration))
	}
	if p.Bitrate != nil {
		parts = append(parts, strconv.FormatInt(*p.Bitrate/1000, 10)+" kbit/s")
	}
	return strings.Join(parts, " · ")
}

// UpNextData is the "Weiter in …" list: the videos after the current one in the playlist's sort order.
type UpNextData struct {
	VideoID  models.VideoID
	Playlist models.PlaylistOverview
	Sort     models.LibrarySort
	Seed     string
	// SortQuery is the sort part of the watch links ("" for the playlist default).
	SortQuery string
	Items     []models.VideoListItem
	Position  int
	Total     int
}

func (d WatchPageData) Missing() bool { return d.Video.MissingSince != nil }

func (d WatchPageData) FileURL() string {
	u := "/media/file/" + string(d.Video.ID)
	if d.StartAt > 0 {
		u += "#t=" + strconv.Itoa(d.StartAt)
	}
	return u
}

// PosterURL is the medium thumbnail, else the sidecar image.
func (d WatchPageData) PosterURL() string {
	if e := d.cacheEntry(models.CacheKindThumb, d.mediaSource().ThumbVariant(models.ThumbMedium)); e != nil && e.Path != nil {
		return cacheThumbURL(d.Video.ID, models.ThumbMedium, e.CreatedAt)
	}
	if d.Video.ThumbPath == nil {
		return ""
	}
	return sidecarThumbURL(d.Video.ID, d.Video.ScanSig)
}

func goURL(id models.VideoID, mode models.PlayMode) string {
	return "/go/" + string(id) + "/" + string(mode)
}

type playerProps struct {
	Key         string          `json:"key"`
	DefaultMode models.PlayMode `json:"defaultMode"`
	Types       []string        `json:"types"`
	AppleTypes  []string        `json:"appleTypes"`
	Format      string          `json:"format"`
	Back        string          `json:"back"`
	Sort        string          `json:"sort"`
	Seed        string          `json:"seed"`
	Missing     bool            `json:"missing"`
	Start       int             `json:"start"`
	Duration    float64         `json:"duration"`
	File        string          `json:"file"`
	Cached      string          `json:"cached"`
	CachedType  string          `json:"cachedType"`
	Live        string          `json:"live"`
	LiveType    string          `json:"liveType"`
	HLS         string          `json:"hls"`
}

func (d WatchPageData) props() templ.Attributes {
	p := playerProps{
		Key:         string(d.Playlist.ID),
		DefaultMode: d.DefaultMode,
		Types:       PlaybackTypes(d.Effective()),
		AppleTypes:  AppleMobileTypes(d.Effective()),
		Format:      formatLabel(d.Effective()),
		Back:        playlistURL(d.Playlist.ID),
		Sort:        string(d.UpNext.Sort),
		Seed:        d.UpNext.Seed,
		Missing:     d.Missing(),
		Start:       d.StartAt,
		Duration:    d.Duration(),
		File:        "/media/file/" + string(d.Video.ID),
		Live:        "/media/live/" + string(d.Video.ID),
		LiveType:    d.Transcode.LiveType,
		HLS:         d.Transcode.HLS,
	}
	if e := d.Transcode.Cached; e != nil {
		p.Cached = "/media/transcode/" + string(d.Video.ID) + "?v=" + e.Version()
		p.CachedType = d.Transcode.CachedType
	}
	js, err := templ.JSONString(p)
	if err != nil {
		return templ.Attributes{}
	}
	return templ.Attributes{"data-props": js}
}

// codecID turns the codec names yt-dlp writes into RFC 6381 strings for canPlayType; "" = no stream, "?" = unknown.
func codecID(raw string) string {
	raw = strings.TrimSpace(raw)
	// profile/level parts are case-sensitive (av01.0.08M.08), so only the comparison is lower case
	c := strings.ToLower(raw)
	switch {
	case c == "" || c == "none":
		return ""
	case c == "vp9" || c == "vp09":
		return "vp09.00.10.08"
	case c == "vp8" || strings.HasPrefix(c, "vp8."):
		return "vp8"
	case c == "h264" || c == "avc" || c == "avc1":
		return "avc1.42E01E"
	case c == "h265" || c == "hevc" || c == "hvc1" || c == "hev1":
		return "hvc1.1.6.L93.B0"
	case c == "av1" || c == "av01":
		return "av01.0.05M.08"
	case c == "aac" || c == "mp4a":
		return "mp4a.40.2"
	case c == "ac3":
		return "ac-3"
	case c == "eac3":
		return "ec-3"
	case strings.HasPrefix(c, "vp09."), strings.HasPrefix(c, "avc1."), strings.HasPrefix(c, "avc3."),
		strings.HasPrefix(c, "hvc1."), strings.HasPrefix(c, "hev1."), strings.HasPrefix(c, "av01."), strings.HasPrefix(c, "mp4a."):
		return raw
	case c == "opus" || c == "vorbis" || c == "flac" || c == "mp3" || c == "ac-3" || c == "ec-3":
		return c
	}
	return "?"
}

// PlaybackTypes are the MIME types (with codecs where known) the player tests with canPlayType in mode "auto";
// the file counts as playable when the browser accepts any of them.
func PlaybackTypes(v models.Video) []string {
	codecs := ""
	var ids []string
	unknown := false
	for _, c := range []*string{v.VCodec, v.ACodec} {
		if c == nil {
			continue
		}
		switch id := codecID(*c); id {
		case "":
		case "?":
			unknown = true
		default:
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 && !unknown {
		codecs = `; codecs="` + strings.Join(ids, ", ") + `"`
	}

	switch strings.ToLower(path.Ext(v.RelPath)) {
	case ".mp4", ".m4v":
		return []string{"video/mp4" + codecs}
	case ".mov":
		return []string{"video/quicktime" + codecs, "video/mp4" + codecs}
	case ".mkv", ".webm":
		// Chromium and Firefox demux Matroska and WebM with the same parser; yt-dlp also writes H.264 into .webm
		return []string{"video/x-matroska" + codecs, "video/webm" + codecs}
	}
	return []string{videoMime(v.RelPath)}
}

// AppleMobileTypes replace PlaybackTypes on iPhone and iPad: only MP4/QuickTime files count as playable there.
// Safari on iOS reports WebM support in some versions but plays such files unreliably and Matroska never, so they
// go through a transcode however canPlayType answers.
func AppleMobileTypes(v models.Video) []string {
	switch strings.ToLower(path.Ext(v.RelPath)) {
	case ".mp4", ".m4v", ".mov":
		return PlaybackTypes(v)
	}
	return []string{}
}

func videoMime(rel string) string {
	switch strings.ToLower(path.Ext(rel)) {
	case ".avi":
		return "video/x-msvideo"
	case ".flv":
		return "video/x-flv"
	case ".wmv":
		return "video/x-ms-wmv"
	case ".mpg", ".mpeg":
		return "video/mpeg"
	}
	return "application/octet-stream"
}

var containerNames = map[string]string{
	".mkv": "Matroska", ".webm": "WebM", ".mp4": "MP4", ".m4v": "MP4", ".mov": "QuickTime", ".avi": "AVI",
	".flv": "FLV", ".wmv": "WMV", ".mpg": "MPEG", ".mpeg": "MPEG",
}

func codecName(c *string) string {
	if c == nil || *c == "" || *c == "none" {
		return ""
	}
	id := strings.ToLower(*c)
	switch {
	case strings.HasPrefix(id, "avc") || id == "h264":
		return "H.264"
	case strings.HasPrefix(id, "hvc") || strings.HasPrefix(id, "hev") || id == "h265" || id == "hevc":
		return "H.265"
	case strings.HasPrefix(id, "vp09") || id == "vp9":
		return "VP9"
	case strings.HasPrefix(id, "vp8"):
		return "VP8"
	case strings.HasPrefix(id, "av01") || id == "av1":
		return "AV1"
	case strings.HasPrefix(id, "mp4a") || id == "aac":
		return "AAC"
	case id == "opus":
		return "Opus"
	case id == "vorbis":
		return "Vorbis"
	case id == "flac":
		return "FLAC"
	case id == "mp3":
		return "MP3"
	}
	return *c
}

// formatLabel is "Matroska · VP9 · Opus" for the hints and the metadata tab.
func formatLabel(v models.Video) string {
	parts := []string{}
	ext := strings.ToLower(path.Ext(v.RelPath))
	if n, ok := containerNames[ext]; ok {
		parts = append(parts, n)
	} else if ext != "" {
		parts = append(parts, strings.ToUpper(ext[1:]))
	}
	for _, c := range []*string{v.VCodec, v.ACodec} {
		if n := codecName(c); n != "" {
			parts = append(parts, n)
		}
	}
	return strings.Join(parts, " · ")
}

func videoResolution(v models.Video) string {
	if v.Width == nil || v.Height == nil || *v.Width <= 0 || *v.Height <= 0 {
		return ""
	}
	s := strconv.FormatInt(*v.Width, 10) + "×" + strconv.FormatInt(*v.Height, 10)
	if v.FPS != nil && *v.FPS > 0 {
		s += " @ " + strconv.FormatFloat(*v.FPS, 'f', -1, 64) + " fps"
	}
	return s
}

func jsonList(p *string) []string {
	if p == nil || *p == "" {
		return nil
	}
	var res []string
	if err := json.Unmarshal([]byte(*p), &res); err != nil {
		return nil
	}
	return res
}

func subtitleLangs(p *string) []string {
	if p == nil || *p == "" {
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(*p), &m); err != nil {
		return nil
	}
	res := make([]string, 0, len(m))
	for k := range m {
		res = append(res, k)
	}
	slices.Sort(res)
	return res
}

type sidecar struct {
	Label string
	Path  string
}

func sidecars(v models.Video) []sidecar {
	var res []sidecar
	add := func(label string, p *string) {
		if p != nil && *p != "" {
			res = append(res, sidecar{label, *p})
		}
	}
	add("info.json", v.InfoJSONPath)
	add("info.toml", v.InfoTOMLPath)
	add("Beschreibung", v.DescPath)
	add("Thumbnail", v.ThumbPath)
	return res
}

func (d UpNextData) watchLink(id models.VideoID) string {
	if d.SortQuery == "" {
		return watchURL(id)
	}
	return watchURL(id) + "?" + d.SortQuery
}

// UpNextSortQuery is the query that keeps a non-default sort on the watch links.
func UpNextSortQuery(sort models.LibrarySort, seed string, def models.LibrarySort) string {
	if sort == def && sort != models.LibrarySortRandom {
		return ""
	}
	q := url.Values{}
	q.Set("sort", string(sort))
	if sort == models.LibrarySortRandom && seed != "" {
		q.Set("seed", seed)
	}
	return q.Encode()
}

// descPart is a piece of a description: plain text, a link or a timestamp that seeks the player.
type descPart struct {
	Text   string
	Href   string
	Seek   int
	IsSeek bool
}

var rexDescToken = regexp.MustCompile(`https?://[^\s<>"]+|(?:^|[\s(\[])((?:\d{1,2}:)?\d{1,2}:\d{2})\b`)

// DescriptionParts splits a description into text, http(s) links and timestamps (m:ss / h:mm:ss).
func DescriptionParts(s string) []descPart {
	var res []descPart
	last := 0
	for _, m := range rexDescToken.FindAllStringSubmatchIndex(s, -1) {
		if m[2] >= 0 {
			ts := s[m[2]:m[3]]
			sec, ok := parseTimestamp(ts)
			if !ok {
				continue
			}
			res = append(res, descPart{Text: s[last:m[2]]}, descPart{Text: ts, Seek: sec, IsSeek: true})
			last = m[3]
			continue
		}
		u := strings.TrimRight(s[m[0]:m[1]], ".,;:!?)]'")
		res = append(res, descPart{Text: s[last:m[0]]}, descPart{Text: u, Href: u})
		last = m[0] + len(u)
	}
	res = append(res, descPart{Text: s[last:]})
	return res
}

func parseTimestamp(ts string) (int, bool) {
	parts := strings.Split(ts, ":")
	total := 0
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || (i > 0 && n >= 60) {
			return 0, false
		}
		total = total*60 + n
	}
	return total, true
}

func isHTTPURL(s string) bool {
	return strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")
}

func joinComma(s []string) string {
	return strings.Join(s, ", ")
}

func signedLinkHours() string {
	return strconv.Itoa(int(auth.MediaURLLifetime.Hours()))
}

func sourceLabel(v models.Video) string {
	if v.YoutubeID != nil {
		return "Auf YouTube öffnen"
	}
	return "Originalseite öffnen"
}

func fmtSec(sec float64) string {
	return strconv.Itoa(int(math.Ceil(sec)))
}

// transcodeLabel names the profile of a cached transcode.
func transcodeLabel(e models.CacheEntry) string {
	switch e.Variant {
	case models.TranscodeVariantLegacy:
		return "übernommen, VP9/WebM"
	case "h264":
		return "H.264/MP4"
	case "vp9":
		return "VP9/WebM"
	}
	return "eigenes Profil, " + strings.ToUpper(models.ParseTranscodeMeta(e.Meta).Format)
}

type CacheState string

const (
	CacheStateOK    CacheState = "ok"
	CacheStateStale CacheState = "stale"
	CacheStateError CacheState = "error"
	CacheStateNone  CacheState = "none"
)

// CacheStatus is one line of the cache state in the metadata tab.
type CacheStatus struct {
	State   CacheState
	Text    string
	Created time.Time
}

func (d WatchPageData) mediaSource() media.Source {
	v := d.Video
	src := media.Source{ID: v.ID, Size: v.Size, MTime: v.MTime, ThumbPath: v.ThumbPath, Hash: v.CacheHash()}
	if v.ThumbSig != nil {
		src.ThumbSig = *v.ThumbSig
	}
	return src
}

// noHashStatus is shown for every kind while the file hash is unknown: cache files are stored under it.
var noHashStatus = CacheStatus{State: CacheStateNone, Text: "wartet auf die Prüfsumme der Datei"}

func (d WatchPageData) ThumbStatus() CacheStatus {
	src := d.mediaSource()
	s, m := d.cacheEntry(models.CacheKindThumb, src.ThumbVariant(models.ThumbSmall)), d.cacheEntry(models.CacheKindThumb, src.ThumbVariant(models.ThumbMedium))
	switch {
	case src.Hash == "":
		return noHashStatus
	case src.ThumbSig == "":
		return CacheStatus{State: CacheStateNone, Text: "wartet auf den nächsten Scan des Sidecar-Bilds"}
	case s == nil:
		return CacheStatus{State: CacheStateNone, Text: "noch nicht erzeugt"}
	case media.ThumbFailed(src, d.CacheEntries) && s.Error != nil:
		return CacheStatus{State: CacheStateError, Text: *s.Error}
	case media.ThumbStale(src, d.CacheEntries):
		return CacheStatus{State: CacheStateStale, Text: "unvollständig, wird neu erzeugt"}
	}
	text := "s " + FormatBytes(s.Size)
	if m != nil && m.Path != nil {
		text += " · m " + FormatBytes(m.Size)
	}
	var meta models.ThumbMeta
	if s.Meta != nil && json.Unmarshal([]byte(*s.Meta), &meta) == nil {
		if meta.Source != "" {
			text += " · aus Sidecar"
		} else {
			text += " · Frame bei " + strconv.FormatFloat(meta.At, 'f', 1, 64) + " s"
		}
	}
	return CacheStatus{State: CacheStateOK, Text: text, Created: s.CreatedAt}
}

func (d WatchPageData) PreviewStatus() CacheStatus {
	e := d.cacheEntry(models.CacheKindPreview, "")
	switch {
	case d.Video.FileHash == nil:
		return noHashStatus
	case e == nil:
		return CacheStatus{State: CacheStateNone, Text: "noch nicht erzeugt"}
	case media.PreviewFailed(d.CacheEntries) && e.Error != nil:
		return CacheStatus{State: CacheStateError, Text: *e.Error}
	case e.Path == nil:
		return CacheStatus{State: CacheStateStale, Text: "fehlgeschlagen, wird neu versucht"}
	}
	text := FormatBytes(e.Size)
	if pm := models.ParsePreviewMeta(e.Meta); pm != nil {
		text = strconv.Itoa(pm.Frames) + " Frames · " + text
	}
	return CacheStatus{State: CacheStateOK, Text: text, Created: e.CreatedAt}
}
