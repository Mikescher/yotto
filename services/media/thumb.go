package media

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"yotto"
	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const (
	thumbTimeout = 2 * time.Minute
	// ThumbWidthS and ThumbWidthM are the maximum widths of the thumbnail variants (never upscaled).
	ThumbWidthS = 320
	ThumbWidthM = 640
	// thumbFramePos is the position of the fallback frame as a fraction of the duration.
	thumbFramePos = 0.1
)

var thumbVariants = []struct {
	name  string
	width int
	q     int
}{
	{models.ThumbSmall, ThumbWidthS, 78},
	{models.ThumbMedium, ThumbWidthM, 80},
}

// ThumbSource is what a thumbnail of the video is made from now: its sidecar image, else a frame ("").
func ThumbSource(src Source) string {
	if src.ThumbPath != nil {
		return *src.ThumbPath
	}
	return ""
}

// ThumbStale reports whether the s/m entries are missing, or were made from a frame while the video has a sidecar
// image now. A thumbnail from any sidecar serves every video with the same file, so copies and renamed files with
// differently named (or no) sidecars do not regenerate each other's thumbnails.
func ThumbStale(src Source, entries []models.CacheEntry) bool {
	for _, want := range thumbVariants {
		e := findEntry(entries, models.CacheKindThumb, want.name)
		if e == nil {
			return true
		}
		if ThumbSource(src) != "" && thumbMetaSource(e.Meta) == "" {
			return true
		}
	}
	return false
}

// ThumbFailed reports a stored failure (when ThumbStale is false); skipped unless retrying.
func ThumbFailed(entries []models.CacheEntry) bool {
	e := findEntry(entries, models.CacheKindThumb, models.ThumbSmall)
	return e != nil && e.Path == nil
}

func thumbMetaSource(raw *string) string {
	if raw == nil {
		return ""
	}
	var m models.ThumbMeta
	if json.Unmarshal([]byte(*raw), &m) != nil {
		return ""
	}
	return m.Source
}

func findEntry(entries []models.CacheEntry, kind models.CacheKind, variant string) *models.CacheEntry {
	for i := range entries {
		if entries[i].Kind == kind && entries[i].Variant == variant {
			return &entries[i]
		}
	}
	return nil
}

type thumbResult struct {
	Meta models.ThumbMeta
	Size int64
}

// thumb renders the s and m WebP thumbnails from the sidecar image, falling back to a frame at ~10 % of the video.
// A failure is stored as error entry for both variants.
func (s *Service) thumb(ctx context.Context, lg Log, src Source, duration float64) (*thumbResult, error) {
	var tries []models.ThumbMeta
	if sc := ThumbSource(src); sc != "" {
		tries = append(tries, models.ThumbMeta{Source: sc})
	}
	tries = append(tries, models.ThumbMeta{At: thumbFrameAt(duration)})

	var lastErr error
	for i, t := range tries {
		res, err := s.renderThumb(ctx, lg, src, t)
		if err == nil {
			if i > 0 {
				lg.Warnf("Thumbnail-Sidecar unbrauchbar, Frame verwendet: %s", src.Title)
			}
			return res, nil
		}
		if ctx.Err() != nil {
			return nil, err
		}
		lastErr = err
	}

	entries, err := s.db.ListCacheEntries(ctx, src.Hash)
	if err != nil {
		return nil, err
	}
	// a failed forced re-render keeps valid thumbnails
	if !ThumbStale(src, entries) && !ThumbFailed(entries) && findEntry(entries, models.CacheKindThumb, models.ThumbMedium).Path != nil {
		return nil, lastErr
	}

	now := s.now()
	// the source is kept, so a sidecar that appears later is tried again
	failMeta, err := json.Marshal(models.ThumbMeta{Source: ThumbSource(src)})
	if err != nil {
		return nil, exerr.Wrap(err, "failed to encode thumb meta").Build()
	}
	for _, v := range thumbVariants {
		if err := s.db.UpsertCacheEntry(ctx, models.CacheEntry{
			Hash: src.Hash, Kind: models.CacheKindThumb, Variant: v.name,
			Meta: new(string(failMeta)), Error: new(ErrorText(lastErr)), CreatedAt: now,
		}); err != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

func thumbFrameAt(duration float64) float64 {
	if duration <= 0 {
		return 0
	}
	return float64(int(duration*thumbFramePos*1000)) / 1000
}

func (s *Service) renderThumb(ctx context.Context, lg Log, src Source, meta models.ThumbMeta) (*thumbResult, error) {
	var input string
	var err error
	if meta.Source != "" {
		input, err = src.abs(meta.Source)
	} else {
		input, err = src.abs(src.RelPath)
	}
	if err != nil {
		return nil, err
	}

	rels := make([]string, len(thumbVariants))
	tmps := make([]string, len(thumbVariants))
	defer func() {
		for _, t := range tmps {
			if t != "" {
				_ = os.Remove(t)
			}
		}
	}()

	args := []string{"-v", "error", "-nostdin", "-y"}
	if meta.Source == "" && meta.At > 0 {
		args = append(args, "-noaccurate_seek", "-ss", strconv.FormatFloat(meta.At, 'f', 3, 64))
	}
	args = append(args, "-i", input, "-filter_complex",
		"[0:v]split=2[a][b];"+
			"[a]scale=w='min(iw,"+strconv.Itoa(ThumbWidthS)+")':h=-2[s];"+
			"[b]scale=w='min(iw,"+strconv.Itoa(ThumbWidthM)+")':h=-2[m]")
	for i, v := range thumbVariants {
		rels[i] = CachePath(models.CacheKindThumb, src.Hash, v.name, ".webp")
		dir, err := s.shardDir(rels[i])
		if err != nil {
			return nil, err
		}
		tmps[i] = filepath.Join(dir, src.Hash+"-"+v.name+"."+strconv.FormatInt(time.Now().UnixNano(), 36)+".tmp.webp")
		args = append(args, "-map", "["+v.name+"]", "-frames:v", "1", "-fps_mode", "passthrough", "-c:v", "libwebp", "-quality", strconv.Itoa(v.q), tmps[i])
	}

	if _, err := s.run(ctx, lg, s.conf.CacheDir, thumbTimeout, s.conf.FFmpeg, args...); err != nil {
		return nil, err
	}

	rawMeta, err := json.Marshal(meta)
	if err != nil {
		return nil, exerr.Wrap(err, "failed to encode thumb meta").Build()
	}
	now := s.now()
	var total int64
	for i, v := range thumbVariants {
		fi, err := os.Stat(tmps[i])
		if err != nil || fi.Size() == 0 {
			return nil, exerr.New(yotto.ErrProcess, "ffmpeg wrote no thumbnail").Str("variant", v.name).Build()
		}
		if err := os.Rename(tmps[i], s.absCache(rels[i])); err != nil {
			return nil, exerr.Wrap(err, "failed to move thumbnail into the cache").WithType(yotto.ErrFilesystem).Build()
		}
		tmps[i] = ""
		total += fi.Size()
		if err := s.db.UpsertCacheEntry(ctx, models.CacheEntry{
			Hash: src.Hash, Kind: models.CacheKindThumb, Variant: v.name, Path: new(rels[i]), Size: fi.Size(),
			Meta: new(string(rawMeta)), CreatedAt: now,
		}); err != nil {
			return nil, err
		}
	}
	return &thumbResult{Meta: meta, Size: total}, nil
}
