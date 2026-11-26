package views

import (
	"strconv"

	"yotto/models"
	"yotto/services/thumbexport"
)

// thumbexportStatus returns dot class ("" = spinner), text and detail of the thumbnail-export module, like scanStatus.
func thumbexportStatus(f PlaylistForm) (dot string, text string, detail string) {
	m := f.ThumbExportState
	switch {
	case m == nil || !m.Enabled:
		return "off", "Export aus", ""
	case f.ThumbExportRunning:
		return "", "Export läuft", ""
	case !f.Library.Enabled:
		return "warn", "Bibliothek aus", ""
	case m.LastError != nil:
		return "bad", "Fehler", RelTime(*m.LastRunAt)
	case f.ThumbExportPending > 0:
		return "warn", FormatInt(f.ThumbExportPending) + " ausstehend", ""
	case m.LastSuccessAt != nil:
		return "ok", "Export", RelTime(*m.LastSuccessAt)
	default:
		return "ok", "nichts ausstehend", ""
	}
}

func thumbexportTooltip(f PlaylistForm) string {
	m := f.ThumbExportState
	if m != nil && m.LastError != nil {
		return *m.LastError
	}
	return ""
}

// canRunThumbExport: the stored module is on, something is pending and no run is queued or running.
func canRunThumbExport(f PlaylistForm) bool {
	return f.ThumbExportState != nil && f.ThumbExportState.Enabled && f.Library.Enabled && f.ThumbExportPending > 0 && !f.ThumbExportRunning
}

func thumbexportFormatOptions() []selectOption {
	return []selectOption{
		{string(models.ThumbExportPNG), "PNG (.png, wie youtube-dl-viewer)"},
		{string(models.ThumbExportJPG), "JPEG (.jpg)"},
	}
}

func thumbexportModeOptions() []selectOption {
	return []selectOption{
		{string(models.ThumbExportManual), "manuell (Button „Jetzt exportieren“)"},
		{string(models.ThumbExportAuto), "automatisch nach dem Erzeugen von Thumbnails"},
	}
}

func maxWidthText() string {
	return strconv.Itoa(thumbexport.MaxWidth)
}
