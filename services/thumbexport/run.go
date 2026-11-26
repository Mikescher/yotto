package thumbexport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"yotto"
	"yotto/models"
	"yotto/services/download"
	"yotto/services/events"
	"yotto/services/jobs"
	"yotto/services/library"
	"yotto/services/webdav"

	"git.blackforestbytes.com/BlackForestBytes/goext/cmdext"
	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const (
	// MaxWidth of an exported image, like YouTube's largest thumbnail; never upscaled.
	MaxWidth      = 1280
	renderTimeout = 2 * time.Minute
)

const (
	resultExported = "exported"
	resultExists   = "exists"
)

// placer puts a file at a path relative to the target; false (no error) if a file of that name exists.
type placer interface {
	exists(ctx context.Context, rel string) (bool, error)
	put(ctx context.Context, rel string, local string) (bool, error)
}

func (s *Service) runPlaylist(ctx context.Context, r *jobs.Run, p PlaylistParams) error {
	pl, err := s.db.GetPlaylist(ctx, p.PlaylistID)
	if err != nil {
		return err
	}
	if pl == nil {
		return jobs.Skip("Playlist existiert nicht mehr")
	}
	m, err := s.db.GetPlaylistThumbExport(ctx, p.PlaylistID)
	if err != nil {
		return err
	}
	if m == nil || !m.Enabled {
		return jobs.Skip("Thumbnail-Export nicht aktiv")
	}
	lib, err := s.db.GetPlaylistLibrary(ctx, p.PlaylistID)
	if err != nil {
		return err
	}
	if lib == nil || !lib.Enabled {
		return jobs.Skip("Bibliothek nicht aktiv")
	}

	cands, err := s.db.ListThumbExportCandidates(ctx, p.PlaylistID, m.TargetKey())
	if err != nil {
		return err
	}
	dry := r.DryRun(ctx)
	r.Logf("%s: %d Thumbnails ausstehend, Ziel %s, Format %s%s", pl.FullName(), len(cands), targetLabel(*m), m.Format, dryText(dry))
	if len(cands) == 0 {
		r.SetResult("nichts zu tun")
		return s.finish(ctx, r, *m, dry, nil)
	}
	if dry {
		for _, c := range cands {
			r.Logf("Dry-Run, nicht exportiert: %s", exportRel(c.RelPath, m.Format))
		}
		r.SetResult(fmt.Sprintf("Dry-Run: %d Thumbnails nicht exportiert", len(cands)))
		return nil
	}
	if _, err := exec.LookPath(s.conf.FFmpeg); err != nil {
		return s.finish(ctx, r, *m, dry, exerr.Wrap(err, s.conf.FFmpeg+" not found").WithType(yotto.ErrConfig).Build())
	}

	pc, closeTarget, err := s.openTarget(ctx, r, *m)
	if err != nil {
		return s.finish(ctx, r, *m, dry, err)
	}
	defer closeTarget()

	if err := os.MkdirAll(s.tmpBase(), 0o755); err != nil {
		return exerr.Wrap(err, "failed to create temp dir").WithType(yotto.ErrFilesystem).Build()
	}
	tmp, err := os.MkdirTemp(s.tmpBase(), string(r.ID())+"-*")
	if err != nil {
		return exerr.Wrap(err, "failed to create temp dir").WithType(yotto.ErrFilesystem).Build()
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	var exported, existed, failed int
	var firstErr, placeErr error
	b := r.Events()
	r.Progress(0, int64(len(cands)))
	for i, c := range cands {
		if ctx.Err() != nil {
			break
		}
		rel := exportRel(c.RelPath, m.Format)
		res, at, err := s.exportOne(ctx, r, pc, lib.Path, tmp, c, rel, m.Format)
		switch {
		case ctx.Err() != nil:
		case errors.Is(err, errPlace):
			placeErr = err
		case err != nil:
			failed++
			if firstErr == nil {
				firstErr = err
			}
			r.Errorf("%s: %s", rel, jobs.ErrorText(err))
		default:
			if err := s.db.RecordThumbExport(ctx, c, m.TargetKey(), at, res, s.now()); err != nil {
				return err
			}
			if res == resultExists {
				existed++
				r.Warnf("%s ist schon vorhanden: nicht überschrieben", at)
			} else {
				exported++
				r.Logf("Exportiert: %s", rel)
				b.Add(events.Entry{
					Type:       models.EventThumbExported,
					Text:       "Thumbnail exported: " + c.Title,
					PlaylistID: new(string(p.PlaylistID)),
					VideoID:    new(string(c.VideoID)),
					Details:    map[string]any{"id": c.VideoID, "title": c.Title, "path": rel, "target": targetLabel(*m)},
				})
			}
		}
		if placeErr != nil {
			break
		}
		r.Progress(int64(i+1), int64(len(cands)))
	}

	// the exported files become sidecars with the next scan; a target outside the library changes nothing there
	if exported > 0 {
		if _, err := s.library.EnqueueScan(context.WithoutCancel(ctx), p.PlaylistID, jobs.Options{Parent: r}); err != nil {
			r.Warnf("Scan nicht eingereiht: %s", jobs.ErrorText(err))
		} else {
			r.Logf("Scan der Bibliothek eingereiht")
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	r.SetResult(summary(exported, existed, failed, len(cands)))
	switch {
	case placeErr != nil:
		return s.finish(ctx, r, *m, dry, placeErr)
	case failed > 0 && exported+existed == 0:
		return s.finish(ctx, r, *m, dry, exerr.Wrap(firstErr, fmt.Sprintf("%d of %d failed", failed, failed)).WithType(yotto.ErrProcess).Build())
	}
	return s.finish(ctx, r, *m, dry, nil)
}

// finish stores the run state (not in a dry run) and passes err on.
func (s *Service) finish(ctx context.Context, r *jobs.Run, m models.PlaylistThumbExport, dry bool, err error) error {
	if dry {
		return err
	}
	var text *string
	if err != nil {
		text = new(jobs.ErrorText(err))
	}
	if serr := s.db.SetThumbExportResult(context.WithoutCancel(ctx), m.PlaylistID, s.now(), text); serr != nil {
		r.Warnf("Stand nicht gespeichert: %s", jobs.ErrorText(serr))
	}
	return err
}

func summary(exported, existed, failed, total int) string {
	parts := []string{fmt.Sprintf("%d von %d exportiert", exported, total)}
	if existed > 0 {
		parts = append(parts, fmt.Sprintf("%d schon vorhanden", existed))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d Fehler", failed))
	}
	return strings.Join(parts, ", ")
}

func dryText(dry bool) string {
	if dry {
		return " (Dry-Run)"
	}
	return ""
}

func targetLabel(m models.PlaylistThumbExport) string {
	if m.ConnectionID == nil {
		return m.TargetPath
	}
	return "WebDAV:" + m.TargetPath
}

// exportRel is the file name of a video's thumbnail: same folder, base name without the video extension.
func exportRel(videoRel string, f models.ThumbExportFormat) string {
	return strings.TrimSuffix(videoRel, path.Ext(videoRel)) + "." + string(f)
}

// errPlace marks a failure of the target itself (not of one video): the run stops.
var errPlace = errors.New("placing failed")

// exportOne renders the thumbnail of c and places it at rel, unless a thumbnail file of the video exists in any
// format (the scanner would see two sidecars); it returns the result and the path of the file.
func (s *Service) exportOne(ctx context.Context, r *jobs.Run, pc placer, root string, tmp string, c models.ThumbExportCandidate, rel string, f models.ThumbExportFormat) (string, string, error) {
	if !fs.ValidPath(rel) {
		return "", rel, exerr.New(yotto.ErrFilesystem, "path leaves the target folder").Str("path", rel).Build()
	}
	base := strings.TrimSuffix(rel, path.Ext(rel))
	for _, ext := range library.ThumbExts() {
		there, err := pc.exists(ctx, base+"."+ext)
		if err != nil {
			return "", rel, errors.Join(errPlace, err)
		}
		if there {
			return resultExists, base + "." + ext, nil
		}
	}
	local := filepath.Join(tmp, string(c.VideoID)+"."+string(f))
	defer func() { _ = os.Remove(local) }()
	if err := s.render(ctx, r, root, tmp, c, local, f); err != nil {
		return "", rel, err
	}
	placed, err := pc.put(ctx, rel, local)
	if err != nil {
		return "", rel, errors.Join(errPlace, err)
	}
	if !placed {
		return resultExists, rel, nil
	}
	return resultExported, rel, nil
}

// render writes the frame the cache thumbnail was made of in up to MaxWidth; if the video cannot be read, the cached
// thumbnail (variant m) is converted instead.
func (s *Service) render(ctx context.Context, r *jobs.Run, root string, tmp string, c models.ThumbExportCandidate, out string, f models.ThumbExportFormat) error {
	video, err := below(root, c.RelPath)
	if err != nil {
		return err
	}
	var meta models.ThumbMeta
	if c.ThumbMeta != nil {
		_ = json.Unmarshal([]byte(*c.ThumbMeta), &meta)
	}
	args := []string{"-v", "error", "-nostdin", "-y"}
	if meta.At > 0 {
		args = append(args, "-noaccurate_seek", "-ss", strconv.FormatFloat(meta.At, 'f', 3, 64))
	}
	args = append(args, "-i", video)
	err = s.ffmpeg(ctx, r, tmp, append(args, encodeArgs(f, out)...))
	if err == nil || ctx.Err() != nil {
		return err
	}
	cached, cerr := below(s.conf.CacheDir, c.ThumbPath)
	if cerr != nil {
		return err
	}
	r.Warnf("%s: Frame nicht lesbar, Cache-Thumbnail verwendet", c.RelPath)
	return s.ffmpeg(ctx, r, tmp, append([]string{"-v", "error", "-nostdin", "-y", "-i", cached}, encodeArgs(f, out)...))
}

func encodeArgs(f models.ThumbExportFormat, out string) []string {
	args := []string{"-frames:v", "1", "-vf", "scale=w='min(iw," + strconv.Itoa(MaxWidth) + ")':h=-2"}
	if f == models.ThumbExportJPG {
		args = append(args, "-c:v", "mjpeg", "-q:v", "2", "-pix_fmt", "yuvj420p")
	} else {
		args = append(args, "-c:v", "png", "-pix_fmt", "rgb24")
	}
	return append(args, "-update", "1", out)
}

func (s *Service) ffmpeg(ctx context.Context, r *jobs.Run, dir string, args []string) error {
	res, err := cmdext.Runner(s.conf.FFmpeg).
		Args(args).
		Context(ctx).
		KillProcessGroup().
		InheritEnv().
		Dir(dir).
		Timeout(renderTimeout).
		FailOnTimeout().
		FailOnExitCode().
		Run()
	if err != nil {
		if ctx.Err() == nil {
			r.LogCommand(s.conf.FFmpeg, args)
			r.LogOutput(res.StdErr)
		}
		return exerr.Wrap(err, "ffmpeg failed: "+lastLine(res.StdErr)).WithType(yotto.ErrProcess).Build()
	}
	if fi, err := os.Stat(args[len(args)-1]); err != nil || fi.Size() == 0 {
		return exerr.New(yotto.ErrProcess, "ffmpeg wrote no image").Build()
	}
	return nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// below joins a '/'-separated relative path to an absolute folder; the path must stay inside.
func below(root string, rel string) (string, error) {
	p := filepath.FromSlash(rel)
	if !filepath.IsAbs(root) || !filepath.IsLocal(p) {
		return "", exerr.New(yotto.ErrFilesystem, "path leaves its folder").Str("root", root).Str("path", rel).Build()
	}
	return filepath.Join(root, p), nil
}

// openTarget checks the target and returns a placer for it. A local target must exist (an unmounted volume must not
// get a fresh folder tree) and is opened as os.Root, so symlinks cannot lead out of it.
func (s *Service) openTarget(ctx context.Context, r *jobs.Run, m models.PlaylistThumbExport) (placer, func(), error) {
	if m.IsLocal() {
		if err := checkReserved(m.TargetPath, s.conf.ReservedDirs); err != nil {
			return nil, nil, err
		}
		root, err := os.OpenRoot(m.TargetPath)
		if err != nil {
			return nil, nil, exerr.Wrap(err, "Zielordner nicht lesbar: "+err.Error()).WithType(yotto.ErrFilesystem).Str("dir", m.TargetPath).Build()
		}
		return &localPlacer{root: root, logf: r.Logf, cleaned: map[string]bool{}}, func() { _ = root.Close() }, nil
	}
	c, err := s.conns.WebDAV(ctx, *m.ConnectionID, webdav.Options{Logf: r.Logf, Retry: s.conf.WebDAVRetry})
	if err != nil {
		return nil, nil, err
	}
	return &davPlacer{c: c, base: m.TargetPath, logf: r.Logf, warnf: r.Warnf, dirs: map[string]map[string]bool{}}, func() {}, nil
}

type localPlacer struct {
	root *os.Root
	logf func(string, ...any)
	// folders whose leftover part files were removed
	cleaned map[string]bool
}

func (p *localPlacer) exists(_ context.Context, rel string) (bool, error) {
	if dir := path.Dir(rel); !p.cleaned[dir] {
		p.cleaned[dir] = true
		p.removeParts(dir)
	}
	_, err := p.root.Lstat(rel)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	}
	return false, exerr.Wrap(err, err.Error()).WithType(yotto.ErrFilesystem).Build()
}

// removeParts deletes part files of image exports a killed run left in dir.
func (p *localPlacer) removeParts(dir string) {
	d, err := p.root.Open(dir)
	if err != nil {
		return
	}
	names, _ := d.Readdirnames(-1)
	_ = d.Close()
	for _, n := range names {
		img := strings.TrimSuffix(n, download.PartSuffix)
		if !strings.HasPrefix(n, ".") || img == n || !slices.Contains(library.ThumbExts(), strings.TrimPrefix(path.Ext(img), ".")) {
			continue
		}
		if err := p.root.Remove(path.Join(dir, n)); err == nil {
			p.logf("Rest eines abgebrochenen Exports gelöscht: %s", path.Join(dir, n))
		}
	}
}

// put writes a hidden part file next to rel and links it into place (atomic, fails on an existing name); without
// hard links it creates rel exclusively.
func (p *localPlacer) put(_ context.Context, rel string, local string) (bool, error) {
	fsErr := func(err error) (bool, error) {
		return false, exerr.Wrap(err, err.Error()).WithType(yotto.ErrFilesystem).Str("file", rel).Build()
	}
	data, err := os.ReadFile(local)
	if err != nil {
		return fsErr(err)
	}
	if dir := path.Dir(rel); dir != "." {
		if err := p.root.MkdirAll(dir, 0o755); err != nil {
			return fsErr(err)
		}
	}
	part := path.Join(path.Dir(rel), "."+path.Base(rel)+download.PartSuffix)
	if err := p.root.WriteFile(part, data, 0o644); err != nil {
		return fsErr(err)
	}
	defer func() { _ = p.root.Remove(part) }()
	err = p.root.Link(part, rel)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrExist):
		return false, nil
	}
	f, err := p.root.OpenFile(rel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return fsErr(err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = p.root.Remove(rel)
		return fsErr(err)
	}
	if err := f.Close(); err != nil {
		_ = p.root.Remove(rel)
		return fsErr(err)
	}
	return true, nil
}

type davPlacer struct {
	c     *webdav.Client
	base  string
	logf  func(string, ...any)
	warnf func(string, ...any)
	// listed folders (relative to base) and their files
	dirs map[string]map[string]bool
}

func (p *davPlacer) target(rel string) (download.Target, string) {
	return download.NewDAVTarget(p.c, path.Join(p.base, path.Dir(rel)), p.logf, p.warnf), path.Base(rel)
}

func (p *davPlacer) exists(ctx context.Context, rel string) (bool, error) {
	dir := path.Dir(rel)
	names, ok := p.dirs[dir]
	if !ok {
		t, _ := p.target(rel)
		var err error
		if names, err = t.Names(ctx); err != nil {
			return false, err
		}
		p.dirs[dir] = names
	}
	return names[path.Base(rel)], nil
}

func (p *davPlacer) put(ctx context.Context, rel string, local string) (bool, error) {
	t, name := p.target(rel)
	placed, err := t.Put(ctx, name, local)
	if err == nil {
		if names := p.dirs[path.Dir(rel)]; names != nil {
			names[name] = true
		}
	}
	return placed, err
}
