package download

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"yotto"
	"yotto/models"
	"yotto/services/httpx"
	"yotto/services/jobs"
	"yotto/services/webdav"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

// maxArchiveBytes guards against reading something that is not an archive.
const maxArchiveBytes = 64 << 20

// PartSuffix marks uploads in progress in the target folder; leftovers of an aborted run are removed on the next one.
const PartSuffix = ".yotto-part"

var rexPartial = regexp.MustCompile(`(?i)(\.(f\d+(-[a-z0-9]+)?|temp|part)\.[a-z0-9]+|\.part|\.ytdl|\.temp|\.part-frag\d+|` + regexp.QuoteMeta(PartSuffix) + `)$`)

// IsPartial reports whether a file name is an unfinished download of yt-dlp (x.part, x.ytdl, x.temp.mkv, format
// streams x.f616.mp4 / x.f251-drc.webm before merging; the same rule as the library scanner) or an unfinished upload
// of yotto.
func IsPartial(name string) bool {
	return rexPartial.MatchString(name)
}

func (s *Service) webdavClient(ctx context.Context, r *jobs.Run, id models.ConnectionID) (*webdav.Client, error) {
	return s.conns.WebDAV(ctx, id, webdav.Options{Logf: r.Logf, Retry: s.conf.WebDAVRetry})
}

// fetchArchive reads the task's archive. Only a missing file (404, ENOENT) starts an empty archive; every other
// error fails the task, an archive that cannot be read must not lead to downloading everything again.
func (s *Service) fetchArchive(ctx context.Context, r *jobs.Run, t models.DownloadTask) (*Archive, error) {
	raw, missing, err := s.readArchive(ctx, r, t)
	if err != nil {
		return nil, err
	}
	if missing {
		r.Warnf("Archive %s fehlt: Start mit leerem Archive", locationLabel(t.ArchiveConnectionID, t.ArchivePath))
	}
	return ParseArchive(raw), nil
}

// readArchive returns the archive's content; missing = the file does not exist.
func (s *Service) readArchive(ctx context.Context, r *jobs.Run, t models.DownloadTask) ([]byte, bool, error) {
	if t.ArchiveIsLocal() {
		raw, err := readLimited(t.ArchivePath)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, true, nil
		}
		if err != nil {
			return nil, false, exerr.Wrap(err, "Archive nicht lesbar: "+err.Error()).WithType(yotto.ErrFilesystem).Str("file", t.ArchivePath).Build()
		}
		return raw, false, nil
	}
	c, err := s.webdavClient(ctx, r, *t.ArchiveConnectionID)
	if err != nil {
		return nil, false, err
	}
	body, err := c.Get(ctx, t.ArchivePath)
	if webdav.IsNotFound(err) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, exerr.Wrap(explainWebDAV(err), "Archive nicht lesbar").Build()
	}
	defer func() { _ = body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(body, maxArchiveBytes+1))
	if err != nil {
		return nil, false, exerr.Wrap(explainWebDAV(err), "Archive nicht lesbar").Build()
	}
	if len(raw) > maxArchiveBytes {
		return nil, false, exerr.New(yotto.ErrExternal, "Archive ist größer als 64 MB; ist der Pfad richtig?").Build()
	}
	return raw, false, nil
}

// updateArchive applies the additions and removals of final to the archive as it is now: lines written meanwhile by
// someone else (another run, a legacy script) are kept. fetched is the archive as read at the start of the run.
// It returns the number of added entries.
func (s *Service) updateArchive(ctx context.Context, r *jobs.Run, t models.DownloadTask, fetched *Archive, final *Archive) (int, error) {
	raw, missing, err := s.readArchive(ctx, r, t)
	if err != nil {
		return 0, exerr.Wrap(err, "Archive vor dem Zurückschreiben nicht lesbar, nicht geschrieben").Build()
	}
	next := final
	if !missing && !bytes.Equal(raw, fetched.raw) {
		r.Warnf("Archive wurde während des Laufs geändert; die Änderungen werden auf den aktuellen Stand angewandt")
		next = ParseArchive(raw)
		for _, e := range final.Removed() {
			next.Remove(e)
		}
		for _, e := range final.Added() {
			next.Add(e)
		}
	}
	if !next.Changed() {
		return 0, nil
	}
	if n := len(next.Removed()); n > 0 {
		r.Logf("Archive: %d Einträge entfernt", n)
	}
	return len(next.Added()), s.writeArchive(ctx, r, t, next.Bytes())
}

func readLimited(p string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxArchiveBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxArchiveBytes {
		return nil, errors.New("larger than 64 MB")
	}
	return raw, nil
}

func (s *Service) writeArchive(ctx context.Context, r *jobs.Run, t models.DownloadTask, content []byte) error {
	if t.ArchiveIsLocal() {
		dir := filepath.Dir(t.ArchivePath)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return exerr.Wrap(err, "Archive nicht schreibbar: "+err.Error()).WithType(yotto.ErrFilesystem).Str("file", t.ArchivePath).Build()
		}
		tmp := filepath.Join(dir, "."+filepath.Base(t.ArchivePath)+PartSuffix)
		if err := os.WriteFile(tmp, content, 0o644); err != nil {
			_ = os.Remove(tmp)
			return exerr.Wrap(err, "Archive nicht schreibbar: "+err.Error()).WithType(yotto.ErrFilesystem).Str("file", t.ArchivePath).Build()
		}
		if err := os.Rename(tmp, t.ArchivePath); err != nil {
			_ = os.Remove(tmp)
			return exerr.Wrap(err, "Archive nicht schreibbar: "+err.Error()).WithType(yotto.ErrFilesystem).Str("file", t.ArchivePath).Build()
		}
		return nil
	}
	c, err := s.webdavClient(ctx, r, *t.ArchiveConnectionID)
	if err != nil {
		return err
	}
	if err := c.Put(ctx, t.ArchivePath, bytes.NewReader(content), int64(len(content))); err != nil {
		return exerr.Wrap(explainWebDAV(err), "Archive nicht zurückgeschrieben").Build()
	}
	return nil
}

// Target is a folder files are placed in; files there are never overwritten.
type Target interface {
	// Names lists the files in the folder (empty if it does not exist yet) and removes leftovers of aborted uploads.
	Names(ctx context.Context) (map[string]bool, error)
	// Put places the local file under name; false (no error) if a file of that name exists.
	Put(ctx context.Context, name string, local string) (bool, error)
}

func (s *Service) openTarget(ctx context.Context, r *jobs.Run, t models.DownloadTask) (Target, error) {
	if t.TargetIsLocal() {
		return &localTarget{dir: t.TargetPath}, nil
	}
	c, err := s.webdavClient(ctx, r, *t.TargetConnectionID)
	if err != nil {
		return nil, err
	}
	return NewDAVTarget(c, t.TargetPath, r.Logf, r.Warnf), nil
}

// NewDAVTarget places files in dir below the WebDAV connection's base folder: upload under a hidden part name, then
// MOVE without overwrite.
func NewDAVTarget(c *webdav.Client, dir string, logf, warnf func(string, ...any)) Target {
	return &davTarget{c: c, dir: dir, logf: logf, warnf: warnf}
}

type candidate struct {
	entry string
	id    string
	media string
	base  string
	files []string
}

// store places the files of every video yt-dlp finished and recorded (in the archive copy and the after_move
// report) into the target. Everything else in outDir (partial downloads, files of failed videos) is discarded.
// A file that exists in the target is left alone; its video still counts as stored. The first failing upload stops.
func (s *Service) store(ctx context.Context, r *jobs.Run, tr *TaskRun, outDir string, entries []string, moved map[string]string) ([]storedVideo, int, error) {
	dirEntries, err := os.ReadDir(outDir)
	if err != nil {
		return nil, 0, exerr.Wrap(err, "Temp-Verzeichnis nicht lesbar").WithType(yotto.ErrFilesystem).Build()
	}
	var files []string
	for _, e := range dirEntries {
		if e.Type().IsRegular() {
			files = append(files, e.Name())
		}
	}

	var cands []*candidate
	present := map[string]bool{}
	for _, f := range files {
		present[f] = true
	}
	for _, entry := range entries {
		id := entryVideoID(entry)
		p, ok := moved[id]
		if !ok {
			r.Warnf("%s steht im Archive, aber yt-dlp meldet keine fertige Datei: nicht übernommen", id)
			continue
		}
		name := filepath.Base(p)
		if filepath.Clean(filepath.Dir(p)) != filepath.Clean(outDir) || !present[name] {
			r.Warnf("%s: fertige Datei %s fehlt im Temp-Verzeichnis: nicht übernommen", id, p)
			continue
		}
		cands = append(cands, &candidate{entry: entry, id: id, media: name, base: strings.TrimSuffix(name, filepath.Ext(name)), files: []string{name}})
	}

	var discarded []string
	for _, f := range files {
		if IsPartial(f) {
			discarded = append(discarded, f)
			continue
		}
		var owner *candidate
		for _, c := range cands {
			if f == c.media {
				owner = c
				break
			}
			if strings.HasPrefix(f, c.base+".") && (owner == nil || len(c.base) > len(owner.base)) {
				owner = c
			}
		}
		switch {
		case owner == nil:
			discarded = append(discarded, f)
		case f != owner.media:
			owner.files = append(owner.files, f)
		}
	}
	if len(discarded) > 0 {
		shown := discarded
		if len(shown) > 10 {
			shown = shown[:10]
		}
		r.Warnf("%d Dateien verworfen (unvollständig oder ohne fertiges Video): %s", len(discarded), strings.Join(shown, ", "))
	}
	if len(cands) == 0 {
		r.Logf("Keine neuen Videos")
		return nil, len(discarded), nil
	}

	tgt, err := s.openTarget(ctx, r, tr.Task)
	if err != nil {
		return nil, len(discarded), err
	}
	existing, err := tgt.Names(ctx)
	if err != nil {
		return nil, len(discarded), err
	}
	var stored []storedVideo
	for _, c := range cands {
		if ctx.Err() != nil {
			return stored, len(discarded), ctx.Err()
		}
		sort.Strings(c.files[1:])
		v := storedVideo{VideoID: c.id, Entry: c.entry, Media: c.media, Files: c.files}
		for _, f := range c.files {
			if existing[f] {
				r.Warnf("%s existiert schon im Ziel: nicht überschrieben", f)
				v.Existed = true
				continue
			}
			placed, err := tgt.Put(ctx, f, filepath.Join(outDir, f))
			if err != nil {
				return stored, len(discarded), exerr.Wrap(err, "Ablage von "+f+" fehlgeschlagen").Build()
			}
			if !placed {
				r.Warnf("%s ist inzwischen im Ziel: nicht überschrieben", f)
				v.Existed = true
			}
			existing[f] = true
		}
		r.Logf("Abgelegt: %s (%d Dateien)", c.media, len(c.files))
		stored = append(stored, v)
	}
	return stored, len(discarded), nil
}

type localTarget struct {
	dir string
}

func (t *localTarget) Names(ctx context.Context) (map[string]bool, error) {
	res := map[string]bool{}
	entries, err := os.ReadDir(t.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return res, nil
	}
	if err != nil {
		return nil, exerr.Wrap(err, "Zielordner nicht lesbar: "+err.Error()).WithType(yotto.ErrFilesystem).Str("dir", t.dir).Build()
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), PartSuffix) {
			if err := os.Remove(filepath.Join(t.dir, e.Name())); err == nil {
				continue
			}
		}
		res[e.Name()] = true
	}
	return res, nil
}

// Put links the file into place (atomic, fails on an existing name); across file systems it copies to a hidden
// part file in the target folder first and links that.
func (t *localTarget) Put(ctx context.Context, name string, local string) (bool, error) {
	fsErr := func(err error) error {
		return exerr.Wrap(err, err.Error()).WithType(yotto.ErrFilesystem).Str("dir", t.dir).Str("file", name).Build()
	}
	if err := os.MkdirAll(t.dir, 0o755); err != nil {
		return false, fsErr(err)
	}
	dst := filepath.Join(t.dir, name)
	err := os.Link(local, dst)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrExist):
		return false, nil
	}
	tmp := filepath.Join(t.dir, "."+name+PartSuffix)
	defer func() { _ = os.Remove(tmp) }()
	if err := copyFile(ctx, local, tmp); err != nil {
		return false, fsErr(err)
	}
	err = os.Link(tmp, dst)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrExist):
		return false, nil
	}
	// no hard links on this file system: create exclusively and copy again
	if err := copyExclusive(ctx, tmp, dst); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return false, nil
		}
		return false, fsErr(err)
	}
	return true, nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func copyFile(ctx context.Context, src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, ctxReader{ctx, in}); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func copyExclusive(ctx context.Context, src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, ctxReader{ctx, in}); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}
	return nil
}

type davTarget struct {
	c     *webdav.Client
	dir   string
	logf  func(string, ...any)
	warnf func(string, ...any)
}

func (t *davTarget) Names(ctx context.Context) (map[string]bool, error) {
	res := map[string]bool{}
	entries, err := t.c.List(ctx, t.dir)
	if webdav.IsNotFound(err) {
		return res, nil
	}
	if err != nil {
		return nil, exerr.Wrap(explainWebDAV(err), "Zielordner nicht lesbar").Build()
	}
	for _, e := range entries {
		if e.IsDir {
			continue
		}
		if strings.HasSuffix(e.Name, PartSuffix) {
			if err := t.c.Delete(ctx, e.Path); err == nil {
				t.logf("Rest eines abgebrochenen Uploads gelöscht: %s", e.Name)
				continue
			}
		}
		res[e.Name] = true
	}
	return res, nil
}

// Put uploads under a hidden part name and renames without overwrite, so the target never shows half a file.
func (t *davTarget) Put(ctx context.Context, name string, local string) (bool, error) {
	tmp := path.Join(t.dir, "."+name+PartSuffix)
	dst := path.Join(t.dir, name)
	cleanup := func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := t.c.Delete(cctx, tmp); err != nil {
			t.warnf("Upload-Rest %s nicht gelöscht: %s", tmp, jobs.ErrorText(err))
		}
	}
	if err := t.c.PutFile(ctx, tmp, local); err != nil {
		cleanup()
		return false, explainWebDAV(err)
	}
	err := t.c.Move(ctx, tmp, dst, false)
	if se, ok := httpx.AsStatus(err); ok && se.Status == http.StatusPreconditionFailed {
		cleanup()
		return false, nil
	}
	if err != nil {
		cleanup()
		return false, explainWebDAV(err)
	}
	return true, nil
}
