package views

import (
	"strconv"
	"time"

	"yotto/models"
	"yotto/services/media"
	"yotto/services/overview"

	"github.com/a-h/templ"
)

type AdminCacheData struct {
	Figures media.CacheFigures
	Rows    []CacheRow
	Disk    overview.Disk
	// LastReconcile is the newest finished index reconciliation, nil if there was none.
	LastReconcile *models.Job
	// Reconciling / CleaningOrphans: the maintenance job is queued or running.
	Reconciling     bool
	CleaningOrphans bool
}

type CacheRow struct {
	Playlist models.Playlist
	Library  models.PlaylistLibrary
	Fig      media.CachePlaylistFigures
	// Active is "queued" or "running" while a generation job of the playlist exists, else "".
	Active string
}

func (d AdminCacheData) liveProps() liveRegionProps {
	return liveRegionProps{URL: "/admin/cache?fragment=main", Kinds: []string{"event", "jobs.summary", media.LiveCacheFigures}, Delay: 1000}
}

// coverage is "ok / total" with the bar width; total = present videos.
type coverage struct {
	OK    int64
	Total int64
}

func (c coverage) Text() string {
	return FormatInt(c.OK) + " / " + FormatInt(c.Total)
}

func (c coverage) Width() templ.SafeCSS {
	f := 0.0
	if c.Total > 0 {
		f = float64(min(c.OK, c.Total)) / float64(c.Total)
	}
	return templ.SafeCSS("width:" + strconv.FormatFloat(f*100, 'f', 1, 64) + "%")
}

func (c coverage) Class() string {
	if c.Total > 0 && c.OK < c.Total {
		return "warn"
	}
	return "ok"
}

func thumbCoverage(f media.CachePlaylistFigures) coverage {
	return coverage{OK: f.Thumb.OK, Total: f.Videos}
}

func previewCoverage(f media.CachePlaylistFigures) coverage {
	return coverage{OK: f.Preview.OK, Total: f.Videos}
}

func missingSub(c coverage, k media.CacheKindFigures) string {
	s := ""
	switch missing := c.Total - c.OK - k.Errors; {
	case missing > 0:
		s = FormatInt(missing) + " fehlen"
	case k.Errors == 0:
		s = "vollständig"
	}
	if k.Errors > 0 {
		if s != "" {
			s += " · "
		}
		s += FormatInt(k.Errors) + " Fehler"
	}
	return s + " · " + FormatBytes(k.Size)
}

func transcodeSub(d AdminCacheData) string {
	t := d.Figures.Total.Transcode
	return FormatInt(t.Files) + " Dateien · Limit " + FormatBytes(d.Figures.TranscodeLimit)
}

func orphanSub(f media.CachePlaylistFigures) string {
	if f.Orphans() == 0 {
		return "nichts zu löschen"
	}
	return FormatInt(f.Orphans()) + " Dateien verschwundener Videos und alter Transcodes"
}

func transcodeCell(k media.CacheKindFigures) string {
	if k.Files == 0 {
		return "–"
	}
	return FormatInt(k.Files) + " · " + FormatBytes(k.Size)
}

func cacheDiskText(d overview.Disk) string {
	if d.Missing {
		return "fehlt"
	}
	if d.Unknown != "" {
		return d.Unknown
	}
	return FormatBytes(int64(min(d.Free, 1<<62))) + " frei" //nolint:gosec
}

func orphanButton(f media.CachePlaylistFigures) string {
	if f.Orphans() == 0 {
		return "Verwaiste löschen"
	}
	return "Verwaiste löschen (" + FormatBytes(f.OrphanSize()) + ")"
}

func jobTime(j models.Job) time.Time {
	if j.FinishedAt != nil {
		return *j.FinishedAt
	}
	return j.CreatedAt
}

func missingTitle(f media.CachePlaylistFigures) string {
	if f.Missing == 0 {
		return FormatInt(f.Videos) + " vorhandene Videos"
	}
	return FormatInt(f.Videos) + " vorhanden, " + FormatInt(f.Missing) + " verschwunden"
}

func activeLabel(state string) string {
	if state == string(models.JobStateRunning) {
		return "läuft"
	}
	return "geplant"
}
