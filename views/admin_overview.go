package views

import (
	"strconv"
	"strings"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/overview"

	"github.com/a-h/templ"
)

// RecentEventCount is the number of events in "Letzte Änderungen".
const RecentEventCount = 8

type AdminOverviewData struct {
	Version       string
	Commit        string
	CommitTime    string
	ConfNS        string
	SchemaVersion int
	DryRun        bool

	Figures  overview.Figures
	System   overview.SystemInfo
	Matrix   overview.Matrix
	Problems []ProblemRow
	Recent   []EventRow
	// Quota is today's YouTube API usage per connection (Pacific day)
	Quota []db.APIQuota
	Now   time.Time
}

type ProblemRow struct {
	overview.Problem
	Playlist string
}

func (d AdminOverviewData) liveProps() liveRegionProps {
	return liveRegionProps{URL: "/admin?fragment=main", Kinds: []string{"event", "jobs.summary"}, Delay: 1000}
}

// percent formats a fraction German style with one decimal ("98,8 %").
func percent(f float64) string {
	s := strconv.FormatFloat(f*100, 'f', 1, 64)
	s = strings.TrimSuffix(s, ".0")
	return strings.Replace(s, ".", ",", 1) + " %"
}

func previewSub(f overview.Figures) string {
	missing := f.PreviewTotal - f.PreviewDone
	if f.PreviewTotal == 0 {
		return "keine Videos"
	}
	if missing == 0 {
		return "alle vorhanden"
	}
	return FormatInt(missing) + " fehlen"
}

func videosSub(f overview.Figures) string {
	s := strconv.Itoa(f.Playlists) + " Playlists"
	if f.MissingFiles > 0 {
		s += " · " + FormatInt(f.MissingFiles) + " verschwunden"
	}
	return s
}

func jobsSub(f overview.Figures) string {
	if len(f.RunningLabels) == 0 {
		if f.JobsQueued > 0 {
			return "warten auf Worker"
		}
		return "nichts zu tun"
	}
	return strings.Join(f.RunningLabels, ", ")
}

func cellClass(s overview.CellState) string {
	return "dot " + string(s)
}

func cellText(c overview.Cell) string {
	if c.At == nil {
		return c.Text
	}
	if c.Text == "" {
		return RelTime(*c.At)
	}
	return c.Text + " · " + RelTime(*c.At)
}

func cellTitle(c overview.Cell) string {
	if c.At == nil {
		return c.Title
	}
	t := FormatTime(*c.At)
	if c.Title == "" {
		return t
	}
	return c.Title + " · " + t
}

func problemTime(p ProblemRow) string {
	if p.At == nil {
		return "–"
	}
	return RelTime(*p.At)
}

func problemChip(s overview.CellState) string {
	if s == overview.CellWarn {
		return "chip warn"
	}
	return "chip bad"
}

func diskBarWidth(d overview.Disk) templ.SafeCSS {
	return templ.SafeCSS("width:" + strconv.FormatFloat(d.UsedFraction()*100, 'f', 1, 64) + "%")
}

func diskBarClass(d overview.Disk) string {
	switch f := d.UsedFraction(); {
	case f >= 0.95:
		return "bad"
	case f >= 0.85:
		return "warn"
	default:
		return ""
	}
}

func diskText(d overview.Disk) string {
	s := percent(d.UsedFraction()) + " · " + FormatBytes(int64(min(d.Free, 1<<62))) + " frei" //nolint:gosec
	if d.Content >= 0 {
		c := FormatBytes(d.Content)
		if d.ContentCapped {
			c = "≥ " + c
		}
		s = c + " belegt · " + s
	}
	return s
}

// uptime is "12 d 4 h", "3 h 12 min" or "5 min".
func uptime(since time.Time, now time.Time) string {
	d := now.Sub(since)
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	mins := int(d.Minutes()) % 60
	switch {
	case days > 0:
		return strconv.Itoa(days) + " d " + strconv.Itoa(hours) + " h"
	case hours > 0:
		return strconv.Itoa(hours) + " h " + strconv.Itoa(mins) + " min"
	default:
		return strconv.Itoa(mins) + " min"
	}
}

func playlistAdminURL(id models.PlaylistID) string {
	return "/admin/playlists/" + string(id) + "#detail"
}
