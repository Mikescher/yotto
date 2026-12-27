package models

//go:generate go run ../_gen/enum-generate.go -- enums_gen.go

type AccountRole string //@enum:type

const (
	AccountRoleAdmin  AccountRole = "admin"
	AccountRoleViewer AccountRole = "viewer"
)

type EventType string //@enum:type

const (
	EventAccountCreated       EventType = "account.created"        // Konto angelegt
	EventAccountPasswordReset EventType = "account.password_reset" // Passwort zurückgesetzt
	EventAccountUpdated       EventType = "account.updated"        // Konto geändert
	EventAccountDeleted       EventType = "account.deleted"        // Konto gelöscht
	EventAnonymousAccess      EventType = "account.anonymous"      // Bibliothek ohne Login geändert
	EventSettingChanged       EventType = "setting.changed"        // Einstellung geändert
	EventPlaylistCreated      EventType = "playlist.created"       // Playlist angelegt
	EventPlaylistUpdated      EventType = "playlist.updated"       // Playlist geändert
	EventPlaylistDeleted      EventType = "playlist.deleted"       // Playlist gelöscht
	EventVideoFound           EventType = "video.found"            // Neues Video
	EventVideoMissing         EventType = "video.missing"          // Video verschwunden
	EventVideoReturned        EventType = "video.returned"         // Video wieder da
	EventVideoTitleChanged    EventType = "video.title_changed"    // Titel geändert
	EventThumbCreated         EventType = "media.thumb_created"    // Thumbnail erzeugt
	EventPreviewCreated       EventType = "media.preview_created"  // Preview erzeugt
	EventTranscodeCached      EventType = "media.transcode_cached" // Transcode gecacht
	EventCacheCleaned         EventType = "cache.cleaned"          // Cache aufgeräumt
	EventCacheMigrated        EventType = "cache.migrated"         // Cache übernommen
	EventLibraryScanFailed    EventType = "library.scan_failed"    // Scan fehlgeschlagen
	EventJobFailed            EventType = "job.failed"             // Job fehlgeschlagen
	EventOrderImported        EventType = "order.imported"         // Reihenfolge importiert
	EventOrderAppended        EventType = "order.appended"         // Reihenfolge ergänzt
	EventOrderCommitted       EventType = "order.committed"        // Order committed
	EventOrderKeyGenerated    EventType = "order.key_generated"    // SSH-Key erzeugt
	EventConnectionCreated    EventType = "connection.created"     // Verbindung angelegt
	EventConnectionUpdated    EventType = "connection.updated"     // Verbindung geändert
	EventConnectionDeleted    EventType = "connection.deleted"     // Verbindung gelöscht
	EventConnectionKey        EventType = "connection.key"         // SSH-Key erzeugt
	EventConnectionLogin      EventType = "connection.login"       // YouTube-Konto angemeldet
	EventStatusFailed         EventType = "status.failed"          // Status: Fehler
	EventStatusRecovered      EventType = "status.recovered"       // Wieder in Ordnung
	EventYTAdded              EventType = "yt.added"               // Neu in YouTube-Playlist
	EventYTRemoved            EventType = "yt.removed"             // Auf YouTube gelöscht
	EventYTTitleChanged       EventType = "yt.title_changed"       // YouTube-Titel geändert
	EventTVCWritten           EventType = "tvc.written"            // TVC aktualisiert
	EventOrderReordered       EventType = "order.reordered"        // Reihenfolge von YouTube übernommen
	EventYTImported           EventType = "yt.imported"            // TVC-Historie importiert
	EventYtdlpUpdated         EventType = "ytdlp.updated"          // yt-dlp aktualisiert
	EventYtdlpCookies         EventType = "ytdlp.cookies"          // Cookies geändert
	EventPresetCreated        EventType = "preset.created"         // Preset angelegt
	EventPresetUpdated        EventType = "preset.updated"         // Preset geändert
	EventPresetDeleted        EventType = "preset.deleted"         // Preset gelöscht
	EventVideoDownloaded      EventType = "download.video"         // Heruntergeladen
	EventDuplicateSkipped     EventType = "download.duplicate"     // Duplikat übersprungen
	EventDuplicateOverridden  EventType = "download.override"      // Duplikat freigegeben
	EventThumbExported        EventType = "media.thumb_exported"   // Thumbnail exportiert
)

type ThumbExportFormat string //@enum:type

const (
	ThumbExportPNG ThumbExportFormat = "png" // PNG
	ThumbExportJPG ThumbExportFormat = "jpg" // JPEG
)

type ThumbExportMode string //@enum:type

const (
	ThumbExportManual ThumbExportMode = "manual" // manuell
	ThumbExportAuto   ThumbExportMode = "auto"   // automatisch
)

type DedupScope string //@enum:type

const (
	DedupScopeLibrary DedupScope = "library" // diese Bibliothek
	DedupScopeTarget  DedupScope = "target"  // + Download-Ziel
	DedupScopeAll     DedupScope = "all"     // alle Bibliotheken
)

type DedupOutcome string //@enum:type

const (
	DedupDuplicate DedupOutcome = "duplicate" // Duplikat
	DedupKeep      DedupOutcome = "keep"      // kein Duplikat
	DedupError     DedupOutcome = "error"     // Fehler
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

type OrderLineKind string //@enum:type

const (
	OrderLineEntry   OrderLineKind = "entry"   // Eintrag
	OrderLineComment OrderLineKind = "comment" // Kommentar
	OrderLineError   OrderLineKind = "error"   // unlesbar
)

type ConnectionType string //@enum:type

const (
	ConnectionTypeWebDAV         ConnectionType = "webdav"          // WebDAV
	ConnectionTypeSCN            ConnectionType = "scn"             // SCN
	ConnectionTypeGit            ConnectionType = "git"             // Git
	ConnectionTypeYouTube        ConnectionType = "youtube"         // YouTube Data API
	ConnectionTypeYouTubeAccount ConnectionType = "youtube_account" // YouTube-Konto
	ConnectionTypeLLM            ConnectionType = "llm"             // LLM (OpenAI)
)

type StatusKind string //@enum:type

const (
	StatusKindJob     StatusKind = "job"     // Job
	StatusKindOverdue StatusKind = "overdue" // Überfällig
	StatusKindCustom  StatusKind = "custom"  // Modul
)
