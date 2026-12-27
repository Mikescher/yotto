package models

import "time"

// PlaylistAPISync is the API-sync module of a playlist: YouTube Data API sync, deletion notifications and the
// TVC export. Its schedule lives in schedules under APISyncScheduleKey.
type PlaylistAPISync struct {
	PlaylistID   PlaylistID    `db:"playlist_id"`
	Enabled      bool          `db:"enabled"`
	ConnectionID *ConnectionID `db:"connection_id"`
	// AccountConnectionID: the playlist is read through this YouTube account instead of the Data API, which has no
	// Watch Later; ConnectionID is still needed for videos.list.
	AccountConnectionID *ConnectionID `db:"account_connection_id"`
	ReverseOrder        bool          `db:"reverse_order"`
	Notify              bool          `db:"notify"`
	// NotifyVerified: a video that left the playlist is only reported when it is gone on YouTube as well.
	NotifyVerified  bool          `db:"notify_verified"`
	DryRun          bool          `db:"dry_run"`
	TVCEnabled      bool          `db:"tvc_enabled"`
	TVCConnectionID *ConnectionID `db:"tvc_connection_id"`
	TVCFolder       string        `db:"tvc_folder"`
	LastSyncAt      *time.Time    `db:"last_sync_at"`
	LastSuccessAt   *time.Time    `db:"last_success_at"`
	LastError       *string       `db:"last_error"`
	LastChangeAt    *time.Time    `db:"last_change_at"`
	TVCLastFile     *string       `db:"tvc_last_file"`
	TVCLastAt       *time.Time    `db:"tvc_last_at"`
	UpdatedAt       time.Time     `db:"updated_at"`
}

func NewPlaylistAPISync(id PlaylistID) PlaylistAPISync {
	return PlaylistAPISync{PlaylistID: id, Notify: true, UpdatedAt: time.Now()}
}

// VerifiesRemovals: the sync checks videos that left the playlist. An account's list leaves deleted videos out, so
// there the check is the only way to tell them from videos taken off by hand.
func (a PlaylistAPISync) VerifiesRemovals() bool {
	return a.NotifyVerified || a.AccountConnectionID != nil
}

func APISyncScheduleKey(id PlaylistID) string {
	return "apisync:" + string(id)
}

const (
	YTSourceAPI    = "api"
	YTSourceImport = "import"
)

// YTItem is one video of a playlist as the YouTube Data API lists it.
type YTItem struct {
	PlaylistID  PlaylistID `db:"playlist_id"`
	VideoID     string     `db:"video_id"`
	Position    int        `db:"position"`
	PositionRev int        `db:"position_rev"`
	// ExtraPositions is a JSON array of further positions of a video listed more than once.
	ExtraPositions *string    `db:"extra_positions"`
	Title          string     `db:"title"`
	ChannelID      string     `db:"channel_id"`
	ChannelTitle   string     `db:"channel_title"`
	PrivacyStatus  string     `db:"privacy_status"`
	DurationMS     *int64     `db:"duration_ms"`
	PublishedAt    *time.Time `db:"published_at"`
	AddedAt        *time.Time `db:"added_at"`
	DetailsAt      *time.Time `db:"details_at"`
	Source         string     `db:"source"`
	FirstSeen      time.Time  `db:"first_seen"`
	LastSeen       time.Time  `db:"last_seen"`
	RemovedAt      *time.Time `db:"removed_at"`
	// RemovedAvailable: the video was still available on YouTube when it left the playlist.
	RemovedAvailable bool       `db:"removed_available"`
	UnavailableSince *time.Time `db:"unavailable_since"`
}

// Gone: the entry is "Deleted video"/"Private video" or left the playlist, unless the video is known to have been
// available then (someone took it off the list).
func (it YTItem) Gone() bool {
	return it.UnavailableSince != nil || (it.RemovedAt != nil && !it.RemovedAvailable)
}

// YTItemTitle is one title a playlist entry had from SeenFrom to SeenTo (its last sighting).
type YTItemTitle struct {
	PlaylistID PlaylistID `db:"playlist_id"`
	VideoID    string     `db:"video_id"`
	Title      string     `db:"title"`
	SeenFrom   time.Time  `db:"seen_from"`
	SeenTo     time.Time  `db:"seen_to"`
	Source     string     `db:"source"`
}
