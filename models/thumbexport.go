package models

import "time"

// PlaylistThumbExport is the thumbnail-export module of a playlist: thumbnails yotto generated from a frame are written
// as <basename>.<format> into the target folder, at the video's path relative to the library folder. A nil connection
// means an absolute folder in the container, else a folder below the WebDAV connection's base folder.
type PlaylistThumbExport struct {
	PlaylistID    PlaylistID        `db:"playlist_id"`
	Enabled       bool              `db:"enabled"`
	ConnectionID  *ConnectionID     `db:"connection_id"`
	TargetPath    string            `db:"target_path"`
	Format        ThumbExportFormat `db:"format"`
	Mode          ThumbExportMode   `db:"mode"`
	LastRunAt     *time.Time        `db:"last_run_at"`
	LastSuccessAt *time.Time        `db:"last_success_at"`
	LastError     *string           `db:"last_error"`
	UpdatedAt     time.Time         `db:"updated_at"`
}

func NewPlaylistThumbExport(id PlaylistID) PlaylistThumbExport {
	return PlaylistThumbExport{PlaylistID: id, Format: ThumbExportPNG, Mode: ThumbExportManual, UpdatedAt: time.Now()}
}

func (e PlaylistThumbExport) IsLocal() bool { return e.ConnectionID == nil }

// TargetKey identifies the target; an export record of another target does not count (same expression in SQL).
func (e PlaylistThumbExport) TargetKey() string {
	c := ""
	if e.ConnectionID != nil {
		c = string(*e.ConnectionID)
	}
	return c + "|" + e.TargetPath
}

// ThumbExportCandidate is a present video without thumbnail sidecar whose current cache thumbnail is a frame.
type ThumbExportCandidate struct {
	VideoID VideoID   `db:"id"`
	RelPath string    `db:"rel_path"`
	Title   string    `db:"title"`
	Size    int64     `db:"size"`
	MTime   time.Time `db:"mtime"`
	// ThumbPath is the cache file of variant m, ThumbMeta its meta JSON (frame position).
	ThumbPath string  `db:"thumb_path"`
	ThumbMeta *string `db:"thumb_meta"`
}
