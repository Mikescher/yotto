package media

import (
	"context"
	"fmt"
	"strings"
	"time"

	"yotto/models"
	"yotto/services/events"
)

// Want selects what a run generates.
type Want struct {
	Thumb   bool
	Preview bool
	// Retry also regenerates stored failures, Force everything.
	Retry bool
	Force bool
}

type videoState struct {
	src     Source
	probe   *models.VideoProbe
	entries []models.CacheEntry
	// loadEntries: entries were not read for src.Hash yet (hash computed in this run, or a single video)
	loadEntries bool
}

func (st *videoState) needProbe(w Want) bool {
	p := st.probe
	return w.Force || p == nil || !p.Fresh(st.src.Size, st.src.MTime) || (w.Retry && p.Error != nil)
}

// needThumb and needPreview are false without a file hash: cache files are stored under it. Thumbnails also wait
// for the scan to record the source signature.
func (st *videoState) needThumb(w Want) bool {
	return w.Thumb && st.src.Hash != "" && st.src.ThumbSig != "" &&
		(w.Force || ThumbStale(st.src, st.entries) || (w.Retry && ThumbFailed(st.src, st.entries)))
}

func (st *videoState) needPreview(w Want) bool {
	return w.Preview && st.src.Hash != "" && (w.Force || PreviewStale(st.entries) || (w.Retry && PreviewFailed(st.entries)))
}

// Stats counts the outcome of a run.
type Stats struct {
	Hashes   int
	Probes   int
	Thumbs   int
	Previews int
	Failed   int
	firstErr error
}

func (st *Stats) addHashes(hs HashStats) {
	st.Hashes += hs.Files
	st.Failed += hs.Failed
	if st.firstErr == nil {
		st.firstErr = hs.firstErr
	}
}

func (st *Stats) fail(err error) {
	st.Failed++
	if st.firstErr == nil {
		st.firstErr = err
	}
}

func (st Stats) Summary() string {
	var parts []string
	add := func(n int, one string, many string) {
		switch {
		case n == 1:
			parts = append(parts, "1 "+one)
		case n > 1:
			parts = append(parts, fmt.Sprintf("%d %s", n, many))
		}
	}
	add(st.Thumbs, "Thumbnail", "Thumbnails")
	add(st.Previews, "Preview", "Previews")
	add(st.Probes, "Probe", "Probes")
	add(st.Hashes, "Prüfsumme", "Prüfsummen")
	add(st.Failed, "Fehler", "Fehler")
	if len(parts) == 0 {
		return "nichts zu tun"
	}
	return strings.Join(parts, ", ")
}

// stepProbeThumb runs the probe (if needed) and the thumbnail (if wanted and needed) of one video.
func (s *Service) stepProbeThumb(ctx context.Context, lg Log, b *events.Batch, st *videoState, w Want, stats *Stats) {
	if st.needProbe(w) {
		p, err := s.probe(ctx, lg, st.src)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			lg.Errorf("ffprobe fehlgeschlagen: %s: %s", st.src.Title, ErrorText(err))
			stats.fail(err)
		} else {
			stats.Probes++
		}
		if p != nil {
			st.probe = p
		}
	}

	if !st.needThumb(w) {
		return
	}
	unlock, err := s.lockCtx(ctx, st.src.Hash)
	if err != nil {
		return
	}
	defer unlock()
	if !s.stillNeeded(ctx, st, func() bool { return st.needThumb(w) }) {
		return
	}
	start := time.Now()
	res, err := s.thumb(ctx, lg, st.src, effectiveDuration(st.src, st.probe))
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		lg.Errorf("Thumbnail fehlgeschlagen: %s: %s", st.src.Title, ErrorText(err))
		stats.fail(err)
		return
	}
	stats.Thumbs++
	from := "Sidecar"
	if res.Meta.Source == "" {
		from = fmt.Sprintf("Frame bei %.1f s", res.Meta.At)
	}
	lg.Logf("Thumbnail: %s (%s, %s, %s)", st.src.Title, from, fmtBytes(res.Size), fmtDur(time.Since(start)))
	b.Add(events.Entry{
		Type:       models.EventThumbCreated,
		Text:       "Thumbnail created: " + st.src.Title,
		PlaylistID: new(string(st.src.PlaylistID)),
		VideoID:    new(string(st.src.ID)),
		Details:    map[string]any{"id": st.src.ID, "title": st.src.Title, "source": res.Meta.Source, "size": res.Size},
	})
}

func (s *Service) stepPreview(ctx context.Context, lg Log, b *events.Batch, st *videoState, w Want, stats *Stats) {
	if !st.needPreview(w) {
		return
	}
	unlock, err := s.lockCtx(ctx, st.src.Hash)
	if err != nil {
		return
	}
	defer unlock()
	if !s.stillNeeded(ctx, st, func() bool { return st.needPreview(w) }) {
		return
	}

	start := time.Now()
	meta, size, err := s.preview(ctx, lg, st.src, effectiveDuration(st.src, st.probe))
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		lg.Errorf("Preview fehlgeschlagen: %s: %s", st.src.Title, ErrorText(err))
		stats.fail(err)
		return
	}
	stats.Previews++
	lg.Logf("Preview: %s (%d Frames, %s, %s)", st.src.Title, meta.Frames, fmtBytes(size), fmtDur(time.Since(start)))
	b.Add(events.Entry{
		Type:       models.EventPreviewCreated,
		Text:       "Preview created: " + st.src.Title,
		PlaylistID: new(string(st.src.PlaylistID)),
		VideoID:    new(string(st.src.ID)),
		Details:    map[string]any{"id": st.src.ID, "title": st.src.Title, "frames": meta.Frames, "size": size},
	})
}

// stillNeeded re-reads the entries under the content lock: another video with the same file may have generated them
// since the run loaded its state.
func (s *Service) stillNeeded(ctx context.Context, st *videoState, need func() bool) bool {
	entries, err := s.db.ListCacheEntries(ctx, st.src.Hash)
	if err != nil {
		return true
	}
	st.entries = entries
	return need()
}

func fmtDur(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%d ms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1f s", d.Seconds())
}

func fmtBytes(n int64) string {
	switch {
	case n >= 10<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d B", n)
}
