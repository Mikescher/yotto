package models

import (
	"time"
)

type Playlist struct {
	ID                PlaylistID `db:"id"`
	Name              string     `db:"name"`
	Group             string     `db:"group_name"`
	Sort              int64      `db:"sort"`
	YoutubePlaylistID *string    `db:"youtube_playlist_id"`
	Enabled           bool       `db:"enabled"`
	CreatedAt         time.Time  `db:"created_at"`
	UpdatedAt         time.Time  `db:"updated_at"`
}

// FullName is "Group/Name", the form used by the legacy runconf and in logs.
func (p Playlist) FullName() string {
	if p.Group == "" {
		return p.Name
	}
	return p.Group + "/" + p.Name
}

type PlaylistLibrary struct {
	PlaylistID        PlaylistID   `db:"playlist_id"`
	Enabled           bool         `db:"enabled"`
	Path              string       `db:"path"`
	DefaultView       LibraryView  `db:"default_view"`
	DefaultSort       LibrarySort  `db:"default_sort"`
	DefaultWidth      LibraryWidth `db:"default_width"`
	DefaultPlayMode   PlayMode     `db:"default_play_mode"`
	TitleFromFilename bool         `db:"title_from_filename"`
	RecursionDepth    int          `db:"recursion_depth"`
	FileFilter        string       `db:"file_filter"`
	PregenThumbs      bool         `db:"pregen_thumbs"`
	PregenPreviews    bool         `db:"pregen_previews"`
	PregenTranscodes  bool         `db:"pregen_transcodes"`
	LastScanAt        *time.Time   `db:"last_scan_at"`
	LastScanMS        *int64       `db:"last_scan_ms"`
	LastScanError     *string      `db:"last_scan_error"`
	UpdatedAt         time.Time    `db:"updated_at"`
}

func NewPlaylistLibrary(id PlaylistID) PlaylistLibrary {
	return PlaylistLibrary{
		PlaylistID:      id,
		Enabled:         true,
		DefaultView:     LibraryViewGrid,
		DefaultSort:     LibrarySortDateDesc,
		DefaultWidth:    LibraryWidthNormal,
		DefaultPlayMode: PlayModeAuto,
		FileFilter:      "*",
		PregenThumbs:    true,
		PregenPreviews:  true,
		UpdatedAt:       time.Now(),
	}
}

// PlaylistOverview is one row of the admin playlist list.
type PlaylistOverview struct {
	Playlist
	Library      *PlaylistLibrary
	VideoCount   int64
	MissingCount int64
	TotalSize    int64
}
