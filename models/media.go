package models

import (
	"encoding/json"
	"strconv"
	"time"
)

// VideoProbe is what ffprobe reported for a video file.
type VideoProbe struct {
	VideoID     VideoID   `db:"video_id"`
	SourceSize  int64     `db:"source_size"`
	SourceMTime time.Time `db:"source_mtime"`
	Duration    *float64  `db:"duration"`
	Container   *string   `db:"container"`
	VCodec      *string   `db:"vcodec"`
	ACodec      *string   `db:"acodec"`
	Width       *int64    `db:"width"`
	Height      *int64    `db:"height"`
	FPS         *float64  `db:"fps"`
	Bitrate     *int64    `db:"bitrate"`
	Error       *string   `db:"error"`
	ProbedAt    time.Time `db:"probed_at"`
}

// Fresh reports whether the probe belongs to the current file.
func (p VideoProbe) Fresh(size int64, mtime time.Time) bool {
	return p.SourceSize == size && p.SourceMTime.Equal(mtime)
}

const (
	ThumbSmall  = "s"
	ThumbMedium = "m"
)

// CacheEntry indexes one generated file below the cache dir; the cache page reads only this table.
// Path is nil when generation failed.
type CacheEntry struct {
	VideoID      VideoID    `db:"video_id"`
	Kind         CacheKind  `db:"kind"`
	Variant      string     `db:"variant"`
	Path         *string    `db:"path"`
	Size         int64      `db:"size"`
	Meta         *string    `db:"meta"`
	SourceSize   int64      `db:"source_size"`
	SourceMTime  time.Time  `db:"source_mtime"`
	Error        *string    `db:"error"`
	CreatedAt    time.Time  `db:"created_at"`
	LastAccessAt *time.Time `db:"last_access_at"`
}

func (e CacheEntry) Fresh(size int64, mtime time.Time) bool {
	return e.SourceSize == size && e.SourceMTime.Equal(mtime)
}

// Version changes whenever the file is regenerated; media URLs carry it for immutable caching.
func (e CacheEntry) Version() string {
	return CacheVersion(e.CreatedAt)
}

func CacheVersion(created time.Time) string {
	return strconv.FormatInt(created.UnixMilli(), 36)
}

// ThumbMeta is the meta JSON of a thumbnail entry.
type ThumbMeta struct {
	// Source is the sidecar image (relative like rel_path) or "" for a frame of the video.
	Source string `json:"source"`
	// At is the position of the frame in seconds when Source is "".
	At     float64 `json:"at,omitempty"`
	Width  int     `json:"w"`
	Height int     `json:"h"`
}

// PreviewMeta is the meta JSON of a preview sprite: Frames cells of W×H in Cols columns, row by row.
type PreviewMeta struct {
	Frames int `json:"frames"`
	Cols   int `json:"cols"`
	Rows   int `json:"rows"`
	W      int `json:"w"`
	H      int `json:"h"`
	// Step is the distance between frames in seconds; Times[i] is the position of frame i.
	Step  float64   `json:"step"`
	Times []float64 `json:"times"`
}

func ParsePreviewMeta(raw *string) *PreviewMeta {
	if raw == nil || *raw == "" {
		return nil
	}
	var m PreviewMeta
	if err := json.Unmarshal([]byte(*raw), &m); err != nil || m.Frames <= 0 || m.Cols <= 0 || len(m.Times) != m.Frames {
		return nil
	}
	return &m
}

// TranscodeVariantLegacy marks a VP9/WebM transcode taken over from youtube-dl-viewer; it is used whatever the
// current profile is, as long as the video file is unchanged.
const TranscodeVariantLegacy = "legacy"

// TranscodeMeta is the meta JSON of a transcode entry.
type TranscodeMeta struct {
	// Format is the container (mp4, webm).
	Format string `json:"format"`
	// Sig identifies the encoding settings the file was made with.
	Sig string `json:"sig,omitempty"`
}

func ParseTranscodeMeta(raw *string) TranscodeMeta {
	var m TranscodeMeta
	if raw != nil {
		_ = json.Unmarshal([]byte(*raw), &m)
	}
	return m
}
