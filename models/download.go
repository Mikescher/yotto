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

	DedupEnabled bool       `db:"dedup_enabled"`
	DedupScope   DedupScope `db:"dedup_scope"`
	// DedupThreshold is the minimum LLM confidence (0..1) to skip a video.
	DedupThreshold    float64       `db:"dedup_threshold"`
	DedupConnectionID *ConnectionID `db:"dedup_connection_id"`
	DedupDryRun       bool          `db:"dedup_dry_run"`
}

const DefaultDedupThreshold = 0.8

func NewPlaylistDownload(id PlaylistID) PlaylistDownload {
	return PlaylistDownload{PlaylistID: id, Notify: true, UpdatedAt: time.Now(), DedupScope: DedupScopeTarget, DedupThreshold: DefaultDedupThreshold}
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

const (
	DedupSourceAPI   = "api"
	DedupSourceYtdlp = "ytdlp"
)

// DedupDecision is the evaluation of one new entry of a download task that had duplicate candidates.
type DedupDecision struct {
	ID         DedupDecisionID `db:"id"`
	PlaylistID PlaylistID      `db:"playlist_id"`
	TaskID     DownloadTaskID  `db:"task_id"`
	// VideoID is the YouTube id of the new entry.
	VideoID  string `db:"video_id"`
	Title    string `db:"title"`
	Uploader string `db:"uploader"`
	// Duration in seconds
	Duration   *float64 `db:"duration"`
	UploadDate *string  `db:"upload_date"`
	Source     string   `db:"source"`

	// MatchVideoID is set when the match is a library video.
	MatchVideoID   *VideoID `db:"match_video_id"`
	MatchYoutubeID *string  `db:"match_youtube_id"`
	MatchTitle     string   `db:"match_title"`
	MatchUploader  string   `db:"match_uploader"`
	MatchDuration  *float64 `db:"match_duration"`
	MatchDate      *string  `db:"match_date"`
	MatchOrigin    string   `db:"match_origin"`

	Score float64 `db:"score"`
	// Candidates is a JSON array of DedupCandidateInfo.
	Candidates string `db:"candidates"`

	LLMDuplicate  *bool    `db:"llm_duplicate"`
	LLMConfidence *float64 `db:"llm_confidence"`
	LLMReason     *string  `db:"llm_reason"`
	LLMModel      *string  `db:"llm_model"`
	LLMError      *string  `db:"llm_error"`

	Decision  DedupOutcome `db:"decision"`
	Threshold float64      `db:"threshold"`
	DryRun    bool         `db:"dry_run"`

	ArchivedAt   *time.Time `db:"archived_at"`
	Overridden   bool       `db:"overridden"`
	OverriddenAt *time.Time `db:"overridden_at"`
	OverriddenBy *AccountID `db:"overridden_by"`
	RestoredAt   *time.Time `db:"restored_at"`
	JobID        *JobID     `db:"job_id"`
	CreatedAt    time.Time  `db:"created_at"`
	UpdatedAt    time.Time  `db:"updated_at"`
}

// DedupCandidateInfo is one prefilter candidate as stored in DedupDecision.Candidates.
type DedupCandidateInfo struct {
	Title     string  `json:"title"`
	Uploader  string  `json:"uploader,omitempty"`
	Duration  float64 `json:"duration,omitempty"`
	YoutubeID string  `json:"youtubeId,omitempty"`
	VideoID   string  `json:"videoId,omitempty"`
	Origin    string  `json:"origin"`
	Score     float64 `json:"score"`
}
