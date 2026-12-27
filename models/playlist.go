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
	// Unlisted playlists are left out of the playlist menu, the search and the start page; their URL works.
	Unlisted  bool      `db:"unlisted"`
	CreatedAt time.Time `db:"created_at"`
	UpdatedAt time.Time `db:"updated_at"`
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
	Library  *PlaylistLibrary
	APISync  *PlaylistAPISync
	Download *PlaylistDownload
	// DownloadTasks counts the configured download tasks.
	DownloadTasks int
	VideoCount    int64
	MissingCount  int64
	TotalSize     int64
	// YTListed counts the entries of the YouTube playlist (unavailable ones included), YTGone those removed since.
	YTListed int64
	YTGone   int64
}

func (p PlaylistOverview) HasLibrary() bool {
	return p.Library != nil && p.Library.Enabled
}

func (p PlaylistOverview) HasAPISync() bool {
	return p.APISync != nil && p.APISync.Enabled
}

func (p PlaylistOverview) HasDownload() bool {
	return p.Download != nil && p.Download.Enabled
}

// HasSyncedAPI: the API sync is on and its stored state comes from a successful sync, not only from an imported or
// seeded TVC file.
func (p PlaylistOverview) HasSyncedAPI() bool {
	return p.HasAPISync() && p.APISync.LastSuccessAt != nil
}

// APIOnly: the playlist is browsed as its YouTube list, without local files.
func (p PlaylistOverview) APIOnly() bool {
	return !p.HasLibrary() && p.HasAPISync()
}

// Browsable: the library shows the playlist (local files or the YouTube list).
func (p PlaylistOverview) Browsable() bool {
	return p.Enabled && (p.HasLibrary() || p.HasAPISync())
}
