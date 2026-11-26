package views

import (
	"math"
	"strconv"

	"yotto/models"
)

const defaultOutputTemplate = "%(upload_date)s - %(title)s.%(ext)s"

// newDownloadTask is the row the "+ Task" button adds: first WebDAV connection as target and archive.
func newDownloadTask(f PlaylistForm) models.DownloadTask {
	t := models.DownloadTask{Enabled: true, OutputTemplate: defaultOutputTemplate}
	for _, p := range f.Presets {
		if t.PresetID == "" || p.Name == "mkv-best" {
			t.PresetID = p.ID
		}
	}
	if len(f.WebDAVConns) > 0 {
		t.TargetConnectionID = &f.WebDAVConns[0].ID
		t.ArchiveConnectionID = &f.WebDAVConns[0].ID
	}
	return t
}

// downloadStatus returns dot class ("" = spinner), text and detail of the download module, like scanStatus.
func downloadStatus(f PlaylistForm) (dot string, text string, detail string) {
	m := f.DownloadState
	var lastOK, lastRun *models.DownloadTask
	failing := false
	enabled := 0
	for _, t := range f.StoredTasks {
		if !t.Enabled {
			continue
		}
		enabled++
		if t.LastError != nil {
			failing = true
		}
		if t.LastSuccessAt != nil && (lastOK == nil || t.LastSuccessAt.After(*lastOK.LastSuccessAt)) {
			lastOK = &t
		}
		if t.LastRunAt != nil && (lastRun == nil || t.LastRunAt.After(*lastRun.LastRunAt)) {
			lastRun = &t
		}
	}
	switch {
	case m == nil || !m.Enabled:
		return "off", "Download aus", ""
	case f.DownloadRunning:
		return "", "Download läuft", ""
	case enabled == 0:
		return "warn", "kein aktiver Task", ""
	case !f.YtdlpInstalled:
		return "warn", "yt-dlp fehlt", ""
	case failing && lastRun != nil:
		return "bad", "Fehler", RelTime(*lastRun.LastRunAt)
	case lastOK != nil:
		return "ok", "Download", RelTime(*lastOK.LastSuccessAt)
	default:
		return "off", "noch nie gelaufen", ""
	}
}

// canRunDownload: the stored module is on, yt-dlp is there and no run is queued or running.
func canRunDownload(f PlaylistForm) bool {
	return f.DownloadState != nil && f.DownloadState.Enabled && f.YtdlpInstalled && !f.DownloadRunning
}

// taskState is the stored run state of a task row (zero for new rows).
func (f PlaylistForm) taskState(t models.DownloadTask) (models.DownloadTask, bool) {
	st, ok := f.StoredTasks[t.ID]
	return st, ok && t.ID != ""
}

func presetSelected(id models.PresetID, p models.YtdlpPreset) bool {
	return id == p.ID
}

func dedupScopeOptions() []selectOption {
	return []selectOption{
		{string(models.DedupScopeLibrary), "Bibliothek dieser Playlist"},
		{string(models.DedupScopeTarget), "Bibliothek + Download-Ziel und Archive"},
		{string(models.DedupScopeAll), "Alle Bibliotheken + Archive"},
	}
}

// thresholdPercent is the threshold as the form shows it.
func thresholdPercent(t float64) string {
	if t < 0 {
		return ""
	}
	return strconv.Itoa(int(math.Round(t * 100)))
}

func dedupPath(id models.PlaylistID) string {
	return "/admin/playlists/" + string(id) + "/dedup"
}
