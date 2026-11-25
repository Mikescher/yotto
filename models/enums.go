package models

//go:generate go run ../_gen/enum-generate.go -- enums_gen.go

type AccountRole string //@enum:type

const (
	AccountRoleAdmin  AccountRole = "admin"
	AccountRoleViewer AccountRole = "viewer"
)

type EventType string //@enum:type

const (
	EventAccountCreated       EventType = "account.created"
	EventAccountPasswordReset EventType = "account.password_reset"
	EventSettingChanged       EventType = "setting.changed"
	EventPlaylistCreated      EventType = "playlist.created"
	EventPlaylistUpdated      EventType = "playlist.updated"
	EventPlaylistDeleted      EventType = "playlist.deleted"
	EventVideoFound           EventType = "video.found"
	EventVideoMissing         EventType = "video.missing"
	EventVideoReturned        EventType = "video.returned"
	EventVideoTitleChanged    EventType = "video.title_changed"
	EventLibraryScanFailed    EventType = "library.scan_failed"
	EventJobFailed            EventType = "job.failed"
)

type JobState string //@enum:type

const (
	JobStateQueued    JobState = "queued"    // wartend
	JobStateRunning   JobState = "running"   // läuft
	JobStateOK        JobState = "ok"        // ok
	JobStateFailed    JobState = "failed"    // fehler
	JobStateCancelled JobState = "cancelled" // abgebrochen
)

type JobTrigger string //@enum:type

const (
	JobTriggerManual   JobTrigger = "manual"   // manuell
	JobTriggerSchedule JobTrigger = "schedule" // Zeitplan
	JobTriggerStartup  JobTrigger = "startup"  // Serverstart
	JobTriggerSystem   JobTrigger = "system"   // automatisch
)

type CacheKind string //@enum:type

const (
	CacheKindThumb     CacheKind = "thumb"     // Thumbnail
	CacheKindPreview   CacheKind = "preview"   // Preview
	CacheKindTranscode CacheKind = "transcode" // Transcode
)

type LibraryView string //@enum:type

const (
	LibraryViewGrid      LibraryView = "grid"       // Grid
	LibraryViewGridSmall LibraryView = "grid-small" // Grid klein
	LibraryViewGridLarge LibraryView = "grid-large" // Grid groß
	LibraryViewDetailed  LibraryView = "detailed"   // Detailliert
	LibraryViewCompact   LibraryView = "compact"    // Kompakt
	LibraryViewTimeline  LibraryView = "timeline"   // Timeline
)

type LibrarySort string //@enum:type

const (
	LibrarySortOrderDesc LibrarySort = "order-desc" // Playlist-Reihenfolge ↓
	LibrarySortOrderAsc  LibrarySort = "order-asc"  // Playlist-Reihenfolge ↑
	LibrarySortDateDesc  LibrarySort = "date-desc"  // Datum ↓
	LibrarySortDateAsc   LibrarySort = "date-asc"   // Datum ↑
	LibrarySortTitle     LibrarySort = "title"      // Titel
	LibrarySortDuration  LibrarySort = "duration"   // Dauer
	LibrarySortUploader  LibrarySort = "uploader"   // Uploader
	LibrarySortFilename  LibrarySort = "filename"   // Dateiname
	LibrarySortRandom    LibrarySort = "random"     // Zufällig
)

type LibraryWidth string //@enum:type

const (
	LibraryWidthNarrow LibraryWidth = "narrow" // Schmal
	LibraryWidthNormal LibraryWidth = "normal" // Normal
	LibraryWidthWide   LibraryWidth = "wide"   // Breit
	LibraryWidthFull   LibraryWidth = "full"   // Volle Breite
)

type PlayMode string //@enum:type

const (
	PlayModeAuto      PlayMode = "auto"      // Automatisch
	PlayModeTranscode PlayMode = "transcode" // Transcode
	PlayModeFile      PlayMode = "file"      // Datei
	PlayModeDownload  PlayMode = "download"  // Download
	PlayModeVLC       PlayMode = "vlc"       // VLC-Stream
	PlayModeYouTube   PlayMode = "youtube"   // YouTube
)
