package library

import (
	"context"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

type ScanResult struct {
	PlaylistID    models.PlaylistID
	PlaylistName  string
	Total         int
	New           int
	Updated       int
	Unchanged     int
	Missing       int
	Returned      int
	SidecarErrors int
	Duration      time.Duration
}

// ProgressFunc receives the number of processed and total video files.
type ProgressFunc func(done int, total int)

var rexUploadDate = regexp.MustCompile(`^\d{8}$`)

type scanChange struct {
	video    models.Video
	isNew    bool
	returned bool
	oldTitle string
}

// scanLibrary reads the folder and syncs the videos table. It never writes into the folder.
func (s *Service) scanLibrary(ctx context.Context, pl models.Playlist, lib models.PlaylistLibrary, progress ProgressFunc) (*ScanResult, error) {
	start := time.Now()
	res := &ScanResult{PlaylistID: pl.ID, PlaylistName: pl.FullName()}

	root := lib.Path
	if root == "" || !filepath.IsAbs(root) {
		return nil, exerr.New(yotto.ErrConfig, "library folder must be an absolute path").Str("path", root).Build()
	}
	if fi, err := os.Stat(root); err != nil {
		return nil, exerr.Wrap(err, "library folder not accessible").WithType(yotto.ErrFilesystem).Str("path", root).Build()
	} else if !fi.IsDir() {
		return nil, exerr.New(yotto.ErrFilesystem, "library folder is not a directory").Str("path", root).Build()
	}

	filter, err := compileGlob(lib.FileFilter)
	if err != nil {
		return nil, err
	}

	dirs, err := listTree(root, max(lib.RecursionDepth, 0))
	if err != nil {
		return nil, err
	}
	cands := findCandidates(dirs, filter)
	res.Total = len(cands)

	existing, err := s.db.ListVideoScanStates(ctx, pl.ID)
	if err != nil {
		return nil, err
	}
	byPath := make(map[string]db.VideoScanState, len(existing))
	present := 0
	for _, e := range existing {
		byPath[e.RelPath] = e
		if e.MissingSince == nil {
			present++
		}
	}

	// an empty folder that used to have videos is most likely an unmounted volume
	if len(cands) == 0 && present > 0 {
		return nil, exerr.New(yotto.ErrFilesystem, "library folder contains no videos, keeping the known ones").Str("path", root).Int("known", present).Build()
	}

	now := time.Now()
	seen := make(map[string]bool, len(cands))
	var toParse []int
	var returnedOnly []db.VideoScanState
	sigs := make([]string, len(cands))
	for i, c := range cands {
		seen[c.RelPath] = true
		sigs[i] = c.signature(lib.TitleFromFilename)
		ex, ok := byPath[c.RelPath]
		switch {
		case !ok || ex.ScanSig != sigs[i]:
			toParse = append(toParse, i)
		case ex.MissingSince != nil:
			returnedOnly = append(returnedOnly, ex)
		default:
			res.Unchanged++
		}
	}

	changes := make([]scanChange, len(toParse))
	done := res.Unchanged + len(returnedOnly)
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, min(4, runtime.NumCPU()))
	for j, i := range toParse {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()

			v := buildVideo(root, cands[i], lib.TitleFromFilename)
			v.PlaylistID = pl.ID
			v.ScanSig = sigs[i]
			v.UpdatedAt = now
			ch := scanChange{video: v}
			if ex, ok := byPath[cands[i].RelPath]; ok {
				ch.video.ID = ex.ID
				ch.video.FirstSeenAt = ex.FirstSeenAt
				ch.returned = ex.MissingSince != nil
				ch.oldTitle = ex.Title
			} else {
				ch.isNew = true
				ch.video.ID = models.NewVideoID()
				ch.video.FirstSeenAt = now
			}
			changes[j] = ch

			if progress != nil {
				mu.Lock()
				done++
				progress(done, res.Total)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, exerr.Wrap(err, "scan cancelled").Str("playlist", string(pl.ID)).Build()
	}

	var missing []db.VideoScanState
	for _, e := range existing {
		if !seen[e.RelPath] && e.MissingSince == nil {
			missing = append(missing, e)
		}
	}

	err = s.db.Tx(ctx, func(q sq.Queryable) error {
		if ok, err := db.ClaimPlaylistLibrary(ctx, q, pl.ID); err != nil {
			return err
		} else if !ok {
			return exerr.New(yotto.ErrEntityNotFound, "playlist was deleted during the scan").Str("playlist", string(pl.ID)).Build()
		}
		for _, ch := range changes {
			if ch.isNew {
				if err := db.InsertVideo(ctx, q, ch.video); err != nil {
					return err
				}
			} else if err := db.UpdateVideo(ctx, q, ch.video); err != nil {
				return err
			}
		}
		for _, e := range returnedOnly {
			if err := db.SetVideoPresent(ctx, q, e.ID); err != nil {
				return err
			}
		}
		for _, e := range missing {
			if err := db.SetVideoMissing(ctx, q, e.ID, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	var evNew, evReturned, evMissing, evTitle []eventVideo
	for _, ch := range changes {
		ev := eventVideo{ID: ch.video.ID, Title: ch.video.Title, Path: ch.video.RelPath}
		if ch.video.SidecarError != nil {
			res.SidecarErrors++
		}
		switch {
		case ch.isNew:
			res.New++
			evNew = append(evNew, ev)
		default:
			res.Updated++
			if ch.returned {
				res.Returned++
				evReturned = append(evReturned, ev)
			}
			if ch.oldTitle != ch.video.Title {
				ev.OldTitle = ch.oldTitle
				evTitle = append(evTitle, ev)
			}
		}
	}
	for _, e := range returnedOnly {
		res.Returned++
		evReturned = append(evReturned, eventVideo{ID: e.ID, Title: e.Title, Path: e.RelPath})
	}
	for _, e := range missing {
		res.Missing++
		evMissing = append(evMissing, eventVideo{ID: e.ID, Title: e.Title, Path: e.RelPath})
	}

	if err := s.writeScanEvents(ctx, pl, evNew, evReturned, evMissing, evTitle); err != nil {
		return nil, err
	}

	res.Duration = time.Since(start)
	return res, nil
}

// buildVideo parses the sidecars of one candidate. Sidecar errors are recorded on the video, never returned.
func buildVideo(root string, c candidate, titleFromFilename bool) models.Video {
	v := models.Video{
		RelPath:      c.RelPath,
		Size:         c.Video.Size,
		MTime:        c.Video.MTime,
		InfoJSONPath: c.relOf(c.InfoJSON),
		InfoTOMLPath: c.relOf(c.InfoTOML),
		DescPath:     c.relOf(c.Desc),
		ThumbPath:    c.relOf(c.Thumb),
		ThumbSig:     new(c.thumbSig()),
	}
	abs := func(f *fileEntry) string {
		return filepath.Join(root, filepath.FromSlash(path.Join(c.Dir, f.Name)))
	}

	var errs []string

	var ij *infoJSON
	if c.InfoJSON != nil {
		r, hash, err := readInfoJSON(abs(c.InfoJSON))
		if hash != "" {
			v.InfoHash = &hash
		}
		if err != nil {
			errs = append(errs, sidecarErr("info.json", c.InfoJSON.Name, err))
		} else {
			ij = r
			v.Extractor = ij.ExtractorKey.V
			v.ExtractorID = ij.ID.V
			v.UploadDate = ij.UploadDate.V
			v.Duration = ij.Duration.V
			v.Uploader = firstNonNil(ij.Uploader.V, ij.Channel.V)
			v.UploaderURL = firstNonNil(ij.ChannelURL.V, ij.UploaderURL.V)
			v.WebpageURL = ij.WebpageURL.V
			v.ViewCount = ij.ViewCount.Int()
			v.LikeCount = ij.LikeCount.Int()
			v.DislikeCount = ij.DislikeCount.Int()
			v.Width = ij.Width.Int()
			v.Height = ij.Height.Int()
			v.FPS = ij.FPS.V
			v.VCodec = ij.VCodec.V
			v.ACodec = ij.ACodec.V
			v.Categories = jsonArr(ij.Categories.V)
			v.Tags = jsonArr(ij.Tags.V)
		}
	}

	var it *infoTOML
	if c.InfoTOML != nil {
		r, err := readInfoTOML(abs(c.InfoTOML))
		if err != nil {
			errs = append(errs, sidecarErr("info.toml", c.InfoTOML.Name, err))
		} else {
			it = r
			override(&v.ExtractorID, it.ID)
			override(&v.Extractor, it.ExtractorKey)
			override(&v.UploadDate, it.UploadDate)
			override(&v.Uploader, it.Uploader)
			override(&v.WebpageURL, it.WebpageURL)
			override(&v.Duration, it.Duration)
			override(&v.LikeCount, it.LikeCount)
			override(&v.DislikeCount, it.DislikeCount)
			override(&v.ViewCount, it.ViewCount)
			override(&v.Width, it.Width)
			override(&v.Height, it.Height)
		}
	}

	if c.Desc != nil {
		d, err := readDescription(abs(c.Desc))
		if err != nil {
			errs = append(errs, sidecarErr("description", c.Desc.Name, err))
		} else {
			v.Description = &d
		}
	}

	if len(c.Subs) > 0 {
		subs := make(map[string]string, len(c.Subs))
		for lang, f := range c.Subs {
			subs[lang] = path.Join(c.Dir, f.Name)
		}
		if bin, err := json.Marshal(subs); err == nil {
			v.Subtitles = new(string(bin))
		}
	}

	if v.UploadDate != nil {
		d := strings.ReplaceAll(*v.UploadDate, "-", "")
		if rexUploadDate.MatchString(d) {
			v.UploadDate = &d
		} else {
			v.UploadDate = nil
		}
	}
	if v.Extractor != nil && v.ExtractorID != nil && strings.EqualFold(*v.Extractor, "youtube") {
		v.YoutubeID = v.ExtractorID
	}

	// title rules of youtube-dl-viewer: info.toml > filename (if configured) > info.json fulltitle/title > filename with extension
	filename := path.Base(c.RelPath)
	switch {
	case it != nil && it.Title != nil:
		v.Title = *it.Title
	case titleFromFilename:
		v.Title = c.Base
	case ij != nil && firstNonNil(ij.FullTitle.V, ij.Title.V) != nil:
		v.Title = *firstNonNil(ij.FullTitle.V, ij.Title.V)
	default:
		v.Title = filename
	}

	if len(errs) > 0 {
		v.SidecarError = new(strings.Join(errs, "; "))
	}
	return v
}

func firstNonNil[T any](vals ...*T) *T {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

func override[T any](dst **T, v *T) {
	if v != nil {
		*dst = v
	}
}

func jsonArr(v []string) *string {
	if len(v) == 0 {
		return nil
	}
	bin, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return new(string(bin))
}
