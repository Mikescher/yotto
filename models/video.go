package models

import (
	"net/url"
	"strings"
	"time"
)

type Video struct {
	ID         VideoID    `db:"id"`
	PlaylistID PlaylistID `db:"playlist_id"`
	RelPath    string     `db:"rel_path"`
	Size       int64      `db:"size"`
	MTime      time.Time  `db:"mtime"`
	ScanSig    string     `db:"scan_sig"`

	Extractor   *string `db:"extractor"`
	ExtractorID *string `db:"extractor_id"`
	YoutubeID   *string `db:"youtube_id"`

	Title        string   `db:"title"`
	Description  *string  `db:"description"`
	UploadDate   *string  `db:"upload_date"`
	Duration     *float64 `db:"duration"`
	Uploader     *string  `db:"uploader"`
	UploaderURL  *string  `db:"uploader_url"`
	WebpageURL   *string  `db:"webpage_url"`
	ViewCount    *int64   `db:"view_count"`
	LikeCount    *int64   `db:"like_count"`
	DislikeCount *int64   `db:"dislike_count"`
	Width        *int64   `db:"width"`
	Height       *int64   `db:"height"`
	FPS          *float64 `db:"fps"`
	VCodec       *string  `db:"vcodec"`
	ACodec       *string  `db:"acodec"`
	Categories   *string  `db:"categories"`
	Tags         *string  `db:"tags"`

	InfoJSONPath *string `db:"info_json_path"`
	InfoTOMLPath *string `db:"info_toml_path"`
	DescPath     *string `db:"desc_path"`
	ThumbPath    *string `db:"thumb_path"`
	// ThumbSig is the source of the generated thumbnail (ThumbSig of the sidecar, or ThumbSigFrame); nil until a
	// scan recorded it.
	ThumbSig     *string `db:"thumb_sig"`
	Subtitles    *string `db:"subtitles"`
	InfoHash     *string `db:"info_hash"`
	SidecarError *string `db:"sidecar_error"`

	FirstSeenAt  time.Time  `db:"first_seen_at"`
	UpdatedAt    time.Time  `db:"updated_at"`
	MissingSince *time.Time `db:"missing_since"`

	// FileHash is the SHA-256 (hex) of the file, nil until the media job computed it for the current size/mtime;
	// cache files are stored under it.
	FileHash      *string    `db:"file_hash"`
	FileHashSize  *int64     `db:"file_hash_size"`
	FileHashMTime *time.Time `db:"file_hash_mtime"`
}

// CacheHash is FileHash or "" when it is not known yet.
func (v Video) CacheHash() string {
	if v.FileHash == nil {
		return ""
	}
	return *v.FileHash
}

// VideoListItem is the slice of a video the library list renders; DescHead is the start of the description.
type VideoListItem struct {
	ID          VideoID    `db:"id"`
	PlaylistID  PlaylistID `db:"playlist_id"`
	RelPath     string     `db:"rel_path"`
	Size        int64      `db:"size"`
	MTime       time.Time  `db:"mtime"`
	ScanSig     string     `db:"scan_sig"`
	Extractor   *string    `db:"extractor"`
	ExtractorID *string    `db:"extractor_id"`
	Title       string     `db:"title"`
	DescHead    *string    `db:"desc_head"`
	UploadDate  *string    `db:"upload_date"`
	Duration    *float64   `db:"duration"`
	Uploader    *string    `db:"uploader"`
	ViewCount   *int64     `db:"view_count"`
	Width       *int64     `db:"width"`
	Height      *int64     `db:"height"`
	ThumbPath   *string    `db:"thumb_path"`
	FirstSeenAt time.Time  `db:"first_seen_at"`
	// creation times of the cached thumbnails and the preview sprite (nil = not generated)
	ThumbSAt    *time.Time `db:"thumb_s_at"`
	ThumbMAt    *time.Time `db:"thumb_m_at"`
	PreviewAt   *time.Time `db:"preview_at"`
	PreviewMeta *string    `db:"preview_meta"`
	// OrderRank is the position in the playlist order (0 = first), filled by ordersync.Rank.
	OrderRank int `db:"-"`
	// YT is the entry of the YouTube playlist (API sync) this video belongs to, if any.
	YT *YTItem `db:"-"`
	// Placeholder: no local file, the card stands for the YouTube entry YT (ID is "yt:<youtube id>").
	Placeholder bool `db:"-"`
	// Pending: a placeholder for an entry still listed on YouTube that the library does not have yet.
	Pending bool `db:"-"`
}

// GoneOnYT: the YouTube entry was removed from the playlist or is "Deleted video"/"Private video".
func (v VideoListItem) GoneOnYT() bool {
	return v.YT != nil && (v.YT.RemovedAt != nil || v.YT.UnavailableSince != nil)
}

// YouTubeURL is the watch page of the video on YouTube, "" for videos from other sites.
func (v VideoListItem) YouTubeURL() string {
	if v.YT != nil {
		return "https://www.youtube.com/watch?v=" + url.QueryEscape(v.YT.VideoID)
	}
	if v.Extractor != nil && v.ExtractorID != nil && strings.EqualFold(*v.Extractor, "youtube") {
		return "https://www.youtube.com/watch?v=" + url.QueryEscape(*v.ExtractorID)
	}
	return ""
}

// SourceURL is the page of the video at its origin (only http/https), or "".
func (v Video) SourceURL() string {
	if v.WebpageURL != nil {
		if u := *v.WebpageURL; strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") {
			return u
		}
	}
	if v.YoutubeID != nil && *v.YoutubeID != "" {
		return "https://www.youtube.com/watch?v=" + url.QueryEscape(*v.YoutubeID)
	}
	return ""
}
