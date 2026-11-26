package models

import "time"

// YtdlpPreset is a named set of yt-dlp options shared by download tasks.
type YtdlpPreset struct {
	ID PresetID `db:"id"`
	// Name is unique, e.g. "mkv-best".
	Name string `db:"name"`
	// Args in yt-dlp config-file syntax: shell quoting, '#' comments, any line breaks.
	Args        string    `db:"args"`
	Description string    `db:"description"`
	CreatedAt   time.Time `db:"created_at"`
	UpdatedAt   time.Time `db:"updated_at"`
}

// PlaylistDownload is the download module of a playlist; its tasks are in download_tasks, its schedule in
// schedules under DownloadScheduleKey.
type PlaylistDownload struct {
	PlaylistID PlaylistID `db:"playlist_id"`
	Enabled    bool       `db:"enabled"`
	Notify     bool       `db:"notify"`
	DryRun     bool       `db:"dry_run"`
	UpdatedAt  time.Time  `db:"updated_at"`
}

func NewPlaylistDownload(id PlaylistID) PlaylistDownload {
	return PlaylistDownload{PlaylistID: id, Notify: true, UpdatedAt: time.Now()}
}

func DownloadScheduleKey(id PlaylistID) string {
	return "download:" + string(id)
}

// DownloadTask downloads the playlist's YouTube playlist with one preset into one target. A nil connection means a
// path in the container, else a path below the WebDAV connection's base folder.
type DownloadTask struct {
	ID                  DownloadTaskID `db:"id"`
	PlaylistID          PlaylistID     `db:"playlist_id"`
	Name                string         `db:"name"`
	Enabled             bool           `db:"enabled"`
	Sort                int            `db:"sort"`
	PresetID            PresetID       `db:"preset_id"`
	OutputTemplate      string         `db:"output_template"`
	TargetConnectionID  *ConnectionID  `db:"target_connection_id"`
	TargetPath          string         `db:"target_path"`
	ArchiveConnectionID *ConnectionID  `db:"archive_connection_id"`
	ArchivePath         string         `db:"archive_path"`
	LastRunAt           *time.Time     `db:"last_run_at"`
	LastSuccessAt       *time.Time     `db:"last_success_at"`
	LastError           *string        `db:"last_error"`
	CreatedAt           time.Time      `db:"created_at"`
	UpdatedAt           time.Time      `db:"updated_at"`
}

func (t DownloadTask) TargetIsLocal() bool  { return t.TargetConnectionID == nil }
func (t DownloadTask) ArchiveIsLocal() bool { return t.ArchiveConnectionID == nil }
