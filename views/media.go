package views

import (
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"yotto/models"

	"github.com/a-h/templ"
)

// thumbSizes lets browsers with sizes=auto pick the variant by the rendered width (lazy images only).
const thumbSizes = "auto, (max-width: 760px) 50vw, 240px"

func cacheThumbURL(id models.VideoID, variant string, created time.Time) string {
	return "/media/thumb/" + string(id) + "/" + variant + "?v=" + models.CacheVersion(created)
}

func previewURL(id models.VideoID, created time.Time) string {
	return "/media/preview/" + string(id) + "?v=" + models.CacheVersion(created)
}

func sidecarThumbURL(id models.VideoID, scanSig string) string {
	sig := scanSig
	if len(sig) > 8 {
		sig = sig[:8]
	}
	return "/media/thumb/" + string(id) + "?v=" + url.QueryEscape(sig)
}

// thumbURL prefers the generated small thumbnail, else the sidecar image; "" = placeholder.
func thumbURL(v models.VideoListItem) string {
	switch {
	case v.ThumbSAt != nil:
		return cacheThumbURL(v.ID, models.ThumbSmall, *v.ThumbSAt)
	case v.ThumbPath != nil:
		return sidecarThumbURL(v.ID, v.ScanSig)
	}
	return ""
}

func thumbSrcset(v models.VideoListItem) string {
	if v.ThumbSAt == nil || v.ThumbMAt == nil {
		return ""
	}
	return cacheThumbURL(v.ID, models.ThumbSmall, *v.ThumbSAt) + " 320w, " + cacheThumbURL(v.ID, models.ThumbMedium, *v.ThumbMAt) + " 640w"
}

// eagerThumbs is how many cards from the top load their thumbnail without loading="lazy": the first screen of a
// phone or a narrow window, where lazy loading only delays the largest paint.
const eagerThumbs = 6

func thumbAttrs(v models.VideoListItem) templ.Attributes {
	a := templ.Attributes{"src": thumbURL(v)}
	if ss := thumbSrcset(v); ss != "" {
		a["srcset"] = ss
		a["sizes"] = thumbSizes
	}
	return a
}

func hasThumb(v models.VideoListItem) bool {
	return v.ThumbSAt != nil || v.ThumbPath != nil
}

// previewAttrs are read by the hover preview and the timeline: sprite URL and "frames cols step".
func previewAttrs(v models.VideoListItem, m *models.PreviewMeta) templ.Attributes {
	if m == nil || v.PreviewAt == nil {
		return templ.Attributes{}
	}
	return templ.Attributes{
		"data-pv":  previewURL(v.ID, *v.PreviewAt),
		"data-pvm": strconv.Itoa(m.Frames) + " " + strconv.Itoa(m.Cols) + " " + strconv.FormatFloat(m.Step, 'f', -1, 64),
	}
}

// Frame is one cell of a preview sprite.
type Frame struct {
	// Sec is the whole second the frame shows; links seek there.
	Sec   int
	Style templ.SafeCSS
}

// SpriteStyle sets the sprite and its grid as CSS variables; .strip/.tl cells use them as background.
func SpriteStyle(url string, m *models.PreviewMeta) templ.SafeCSS {
	return templ.SafeCSS("--sprite:url(" + cssURL(url) + ");--cols:" + strconv.Itoa(m.Cols) + ";--rows:" + strconv.Itoa(m.Rows))
}

// cssURL makes u safe for an unquoted url(): templ would escape quotes a second time inside the style attribute.
func cssURL(u string) string {
	return strings.NewReplacer(`"`, "%22", "'", "%27", `\`, "%5C", " ", "%20", "\n", "", "(", "%28", ")", "%29").Replace(u)
}

// Frames lists the cells with their background position (web/ts/core/preview.ts computes the same).
func Frames(m *models.PreviewMeta) []Frame {
	res := make([]Frame, m.Frames)
	for i := range res {
		col, row := i%m.Cols, i/m.Cols
		res[i] = Frame{
			Sec:   int(math.Floor(m.Times[i])),
			Style: templ.SafeCSS("background-position:" + pct(col, m.Cols) + " " + pct(row, m.Rows)),
		}
	}
	return res
}

func pct(i int, n int) string {
	if n <= 1 {
		return "0%"
	}
	return strconv.FormatFloat(float64(i)*100/float64(n-1), 'f', 4, 64) + "%"
}

func frameLabel(sec int) string {
	return FormatVideoDuration(float64(sec))
}
