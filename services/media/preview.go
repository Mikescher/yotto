package media

import (
	"context"
	"encoding/json"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"yotto"
	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const (
	// legacy youtube-dl-viewer defaults: --previewcount-max 32, --previewcount-min 8, at least 5 s apart
	PreviewMaxFrames = 32
	PreviewMinFrames = 8
	previewMinStep   = 5.0

	// FrameW × FrameH is one sprite cell; frames keep their aspect ratio and are padded black.
	FrameW = 320
	FrameH = 180
	// SpriteCols is the maximum number of cells per sprite row.
	SpriteCols = 8

	spriteQuality   = 78
	frameTimeout    = time.Minute
	frameExtractors = 4
)

// PreviewTimes is the frame formula of the old viewer: step = dur/32, at least 5 s, at most dur/8;
// frames at 0, step, 2·step, … < dur. The result has 8–32 frames.
func PreviewTimes(dur float64) (step float64, times []float64) {
	if dur <= 0 || math.IsNaN(dur) || math.IsInf(dur, 0) {
		return 0, nil
	}
	step = dur / PreviewMaxFrames
	n := PreviewMaxFrames
	if step < previewMinStep {
		step = previewMinStep
		// k·step < dur; the epsilon keeps an exact multiple from counting one frame too many
		n = int(math.Ceil(dur/step - 1e-9))
	}
	if step > dur/PreviewMinFrames {
		step = dur / PreviewMinFrames
		n = PreviewMinFrames
	}
	times = make([]float64, n)
	for i := range times {
		times[i] = math.Round(float64(i)*step*1000) / 1000
	}
	return step, times
}

// SpriteGrid places n frames row by row in at most SpriteCols columns.
func SpriteGrid(n int) (cols int, rows int) {
	if n <= 0 {
		return 0, 0
	}
	cols = min(n, SpriteCols)
	return cols, (n + cols - 1) / cols
}

// PreviewStale reports whether the preview entry is missing or belongs to an older file.
func PreviewStale(src Source, entries []models.CacheEntry) bool {
	e := findEntry(entries, models.CacheKindPreview, "")
	return e == nil || !e.Fresh(src.Size, src.MTime)
}

// PreviewFailed reports a stored failure for the current file; skipped unless retrying.
func PreviewFailed(src Source, entries []models.CacheEntry) bool {
	e := findEntry(entries, models.CacheKindPreview, "")
	return e != nil && e.Path == nil && e.Fresh(src.Size, src.MTime)
}

// preview extracts the frames with ffmpeg and composes them into one JPEG sprite.
func (s *Service) preview(ctx context.Context, lg Log, src Source, duration float64) (*models.PreviewMeta, int64, error) {
	meta, size, err := s.renderPreview(ctx, lg, src, duration)
	if err == nil || ctx.Err() != nil {
		return meta, size, err
	}
	cur, dbErr := s.db.GetCacheEntry(ctx, src.ID, models.CacheKindPreview, "")
	if dbErr != nil {
		return nil, 0, dbErr
	}
	// a failed forced re-render keeps a valid sprite
	if cur != nil && cur.Path != nil && cur.Fresh(src.Size, src.MTime) {
		return nil, 0, err
	}
	if dbErr := s.db.UpsertCacheEntry(ctx, models.CacheEntry{
		VideoID: src.ID, Kind: models.CacheKindPreview, SourceSize: src.Size, SourceMTime: src.MTime,
		Error: new(ErrorText(err)), CreatedAt: s.now(),
	}); dbErr != nil {
		return nil, 0, dbErr
	}
	return nil, 0, err
}

func (s *Service) renderPreview(ctx context.Context, lg Log, src Source, duration float64) (*models.PreviewMeta, int64, error) {
	step, times := PreviewTimes(duration)
	if len(times) == 0 {
		return nil, 0, exerr.New(yotto.ErrProcess, "video duration unknown").Build()
	}
	input, err := src.abs(src.RelPath)
	if err != nil {
		return nil, 0, err
	}
	dir, cleanup, err := s.tmpDir(string(src.ID))
	if err != nil {
		return nil, 0, err
	}
	defer cleanup()

	frames := make([]image.Image, len(times))
	errs := make([]error, len(times))
	var wg sync.WaitGroup
	sem := make(chan struct{}, frameExtractors)
	for i, t := range times {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			frames[i], errs[i] = s.extractFrame(ctx, lg, dir, input, i, t)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, 0, exerr.Wrap(ctx.Err(), "preview cancelled").WithType(yotto.ErrProcess).Build()
	}

	got := 0
	var firstErr error
	for i, f := range frames {
		if f != nil {
			got++
		} else if firstErr == nil {
			firstErr = errs[i]
		}
	}
	if got == 0 {
		if firstErr == nil {
			firstErr = exerr.New(yotto.ErrProcess, "ffmpeg extracted no frame").Build()
		}
		return nil, 0, firstErr
	}
	if got < len(frames) {
		// mostly the last frames of files whose duration is a little off; a neighbour keeps the grid in time order
		lg.Warnf("%d von %d Frames fehlen, ersetzt durch Nachbar-Frames: %s", len(frames)-got, len(frames), src.Title)
		fillMissing(frames)
	}

	cols, rows := SpriteGrid(len(frames))
	sprite := ComposeSprite(frames, cols, rows)

	rel := CachePath(models.CacheKindPreview, src.ID, "", ".jpg")
	sdir, err := s.shardDir(rel)
	if err != nil {
		return nil, 0, err
	}
	size, err := WriteJPEG(sdir, filepath.Base(rel), sprite)
	if err != nil {
		return nil, 0, err
	}

	meta := &models.PreviewMeta{Frames: len(frames), Cols: cols, Rows: rows, W: FrameW, H: FrameH, Step: math.Round(step*1000) / 1000, Times: times}
	raw, err := json.Marshal(meta)
	if err != nil {
		return nil, 0, exerr.Wrap(err, "failed to encode preview meta").Build()
	}
	if err := s.db.UpsertCacheEntry(ctx, models.CacheEntry{
		VideoID: src.ID, Kind: models.CacheKindPreview, Path: new(rel), Size: size, Meta: new(string(raw)),
		SourceSize: src.Size, SourceMTime: src.MTime, CreatedAt: s.now(),
	}); err != nil {
		return nil, 0, err
	}
	return meta, size, nil
}

// extractFrame writes one cell-sized PNG and decodes it. The frame is the keyframe at or before t: decoding up to the
// exact position costs seconds per frame for 4K VP9, and passthrough keeps image2 from waiting for further frames.
func (s *Service) extractFrame(ctx context.Context, lg Log, dir string, input string, i int, t float64) (image.Image, error) {
	out := filepath.Join(dir, strconv.Itoa(i)+".png")
	w, h := strconv.Itoa(FrameW), strconv.Itoa(FrameH)
	_, err := s.run(ctx, lg, dir, frameTimeout, s.conf.FFmpeg,
		"-v", "error", "-nostdin", "-y",
		"-noaccurate_seek", "-ss", strconv.FormatFloat(t, 'f', 3, 64), "-i", input,
		"-map", "0:v:0", "-frames:v", "1", "-fps_mode", "passthrough",
		"-vf", "scale="+w+":"+h+":force_original_aspect_ratio=decrease,pad="+w+":"+h+":(ow-iw)/2:(oh-ih)/2:color=black,setsar=1",
		"-c:v", "png", "-f", "image2", out)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(out)
	if err != nil {
		return nil, exerr.New(yotto.ErrProcess, "ffmpeg wrote no frame at "+strconv.FormatFloat(t, 'f', 1, 64)+" s").Build()
	}
	defer func() { _ = f.Close() }()
	img, err := png.Decode(f)
	if err != nil {
		return nil, exerr.Wrap(err, "invalid frame").WithType(yotto.ErrProcess).Build()
	}
	return img, nil
}

func fillMissing(frames []image.Image) {
	var last image.Image
	for i, f := range frames {
		if f != nil {
			last = f
		} else if last != nil {
			frames[i] = last
		}
	}
	// leading gaps take the first existing frame
	for i := len(frames) - 1; i >= 0; i-- {
		if frames[i] != nil {
			last = frames[i]
		} else {
			frames[i] = last
		}
	}
}

// ComposeSprite draws the frames into a cols×rows grid of FrameW×FrameH cells; unused cells stay black.
func ComposeSprite(frames []image.Image, cols int, rows int) *image.RGBA {
	sprite := image.NewRGBA(image.Rect(0, 0, cols*FrameW, rows*FrameH))
	draw.Draw(sprite, sprite.Bounds(), image.Black, image.Point{}, draw.Src)
	for i, f := range frames {
		if f == nil {
			continue
		}
		x, y := (i%cols)*FrameW, (i/cols)*FrameH
		draw.Draw(sprite, image.Rect(x, y, x+FrameW, y+FrameH), f, f.Bounds().Min, draw.Src)
	}
	return sprite
}

// WriteJPEG writes atomically (temp file + rename in the same directory) and returns the size.
func WriteJPEG(dir string, name string, img image.Image) (int64, error) {
	tmp, err := os.CreateTemp(dir, name+".*.tmp")
	if err != nil {
		return 0, exerr.Wrap(err, "failed to create sprite file").WithType(yotto.ErrFilesystem).Str("dir", dir).Build()
	}
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if err := jpeg.Encode(tmp, img, &jpeg.Options{Quality: spriteQuality}); err != nil {
		return 0, exerr.Wrap(err, "failed to encode sprite").WithType(yotto.ErrFilesystem).Build()
	}
	fi, err := tmp.Stat()
	if err != nil {
		return 0, exerr.Wrap(err, "failed to stat sprite").WithType(yotto.ErrFilesystem).Build()
	}
	if err := tmp.Close(); err != nil {
		return 0, exerr.Wrap(err, "failed to write sprite").WithType(yotto.ErrFilesystem).Build()
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return 0, exerr.Wrap(err, "failed to chmod sprite").WithType(yotto.ErrFilesystem).Build()
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, name)); err != nil {
		return 0, exerr.Wrap(err, "failed to move sprite into the cache").WithType(yotto.ErrFilesystem).Build()
	}
	ok = true
	return fi.Size(), nil
}
