package legacy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/media"

	"git.blackforestbytes.com/BlackForestBytes/goext/cmdext"
	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
	xdraw "golang.org/x/image/draw"
)

// LegacyKind is one of the three file kinds of the youtube-dl-viewer cache.
type LegacyKind int

const (
	LegacyPreview LegacyKind = iota
	LegacyThumb
	LegacyStream
	legacyKindCount
)

func (k LegacyKind) String() string {
	switch k {
	case LegacyPreview:
		return "prev_*.dat"
	case LegacyThumb:
		return "thumb_*.dat"
	case LegacyStream:
		return "stream_*.webm"
	}
	return "?"
}

// LegacyKinds lists the kinds in report order.
var LegacyKinds = []LegacyKind{LegacyPreview, LegacyThumb, LegacyStream}

// Reasons for skipped files.
const (
	SkipNoDuration = "Dauer unbekannt"
	SkipNoSidecar  = "Video hat kein Sidecar-Bild mehr"
	// SkipThumbSigUnknown: the sidecar was not scanned since the thumbnail source became part of the cache variant.
	SkipThumbSigUnknown = "Sidecar-Bild noch nicht gescannt"
	SkipTaken           = "Datei schon einem anderen Video zugeordnet"
	// SkipFileChanged: size/mtime on disk differ from the last scan, so the file hash cannot be stored yet.
	SkipFileChanged = "Datei seit dem letzten Scan geändert"
)

const hashLogInterval = 3 * time.Second

const maxLegacyFrameSide = 4096

const (
	thumbConvertTimeout = time.Minute
	// mirror services/media: s ≤ 320 px (quality 78), m ≤ 640 px (quality 80), never upscaled
	thumbWidthS, thumbQualityS = 320, 78
	thumbWidthM, thumbQualityM = 640, 80
)

type CacheMigrateOptions struct {
	Runconf *Runconf
	Maps    []PathMapping
	// LegacyDir is the flat youtube-dl-viewer cache dir, CacheDir the yotto cache dir.
	LegacyDir string
	CacheDir  string
	// DryRun only reads: no DB writes, no files written or moved.
	DryRun bool
	FFmpeg string
	Logf   func(format string, args ...any)
}

type CacheKindReport struct {
	// Files and Bytes count all legacy files of the kind.
	Files    int
	Bytes    int64
	Migrated int
	Present  int
	Skipped  map[string]int
	Failed   int
}

func (k CacheKindReport) SkippedTotal() int {
	n := 0
	for _, v := range k.Skipped {
		n += v
	}
	return n
}

// Matched counts the files whose hash belongs to a yotto video, whatever happened to them.
func (k CacheKindReport) Matched() int {
	return k.Migrated + k.Present + k.SkippedTotal() + k.Failed
}

func (k CacheKindReport) Orphans() int {
	return k.Files - k.Matched()
}

type CacheMigrateFailure struct {
	File    string
	VideoID models.VideoID
	Title   string
	Err     string
}

// CacheHashReport covers the file hashes of the videos with at least one legacy file.
type CacheHashReport struct {
	// Reused hashes came from the database; Files, Bytes and Duration count those computed in this run.
	Reused   int
	Files    int
	Bytes    int64
	Duration time.Duration
	// Changed videos differ on disk from the last scan, Failed ones could not be read; their legacy files are
	// skipped or failed.
	Changed int
	Failed  int
}

// Throughput is in bytes per second.
func (h CacheHashReport) Throughput() float64 {
	if h.Duration <= 0 {
		return 0
	}
	return float64(h.Bytes) / h.Duration.Seconds()
}

type CacheMigrateReport struct {
	DryRun bool
	// Videos is the number of present yotto videos that got legacy candidate names.
	Videos   int
	Hash     CacheHashReport
	Kinds    [legacyKindCount]CacheKindReport
	Failures []CacheMigrateFailure
	// Orphans are legacy files of a known kind without a video, Unknown the other entries of the legacy dir.
	Orphans []string
	Unknown []string
	// Copied counts streams copied instead of moved (other file system); the originals stay.
	Copied int
}

func (r CacheMigrateReport) Totals() (files int, matched int) {
	for _, k := range r.Kinds {
		files += k.Files
		matched += k.Matched()
	}
	return files, matched
}

func (r CacheMigrateReport) MigratedTotal() int {
	n := 0
	for _, k := range r.Kinds {
		n += k.Migrated
	}
	return n
}

type legacyFile struct {
	name string
	kind LegacyKind
	size int64
}

type cacheLibRow struct {
	PlaylistID models.PlaylistID `db:"playlist_id"`
	Path       string            `db:"path"`
}

type videoFiles struct {
	v     *models.Video
	files []*legacyFile
}

type hashResult struct {
	hash    string
	changed bool
	err     error
}

type cacheMigrator struct {
	opt CacheMigrateOptions
	q   sq.Queryable
	d   *db.Database
	tmp string
	now time.Time
	rep *CacheMigrateReport

	roots  map[models.PlaylistID]string
	probes map[models.VideoID]*models.VideoProbe
	// entries are keyed by file hash; taken-over kinds are added (also on a dry run), so a second video with the
	// same file finds them present
	entries map[string][]models.CacheEntry
	streams map[string]bool
}

// MigrateCache takes the youtube-dl-viewer cache over into the yotto cache: previews become sprites, thumbnails
// WebP s/m, transcodes are moved as variant "legacy", each named after the SHA-256 of the video file and indexed in
// cache_entries. Videos with legacy files get their file hash computed (unless the database has it) and stored.
// q is read from; d is written to and may be nil on a dry run, which computes the hashes but writes nothing. Files
// already taken over are left alone, so a second run changes nothing.
func MigrateCache(ctx context.Context, q sq.Queryable, d *db.Database, opt CacheMigrateOptions) (*CacheMigrateReport, error) {
	if !opt.DryRun && d == nil {
		return nil, exerr.New(yotto.ErrConfig, "database handle required unless dry run").Build()
	}
	if opt.Runconf == nil {
		return nil, exerr.New(yotto.ErrConfig, "runconf required").Build()
	}
	if opt.FFmpeg == "" {
		opt.FFmpeg = "ffmpeg"
	}
	if opt.Logf == nil {
		opt.Logf = func(string, ...any) {}
	}
	for _, p := range []*string{&opt.LegacyDir, &opt.CacheDir} {
		if abs, err := filepath.Abs(*p); err == nil {
			*p = abs
		}
	}

	m := &cacheMigrator{opt: opt, q: q, d: d, now: time.Now(), rep: &CacheMigrateReport{DryRun: opt.DryRun}, streams: map[string]bool{}}

	files, err := m.readLegacyDir()
	if err != nil {
		return nil, err
	}
	videos, cands, err := m.candidates(ctx)
	if err != nil {
		return nil, err
	}
	if err := m.loadState(ctx); err != nil {
		return nil, err
	}

	if !opt.DryRun {
		dir, err := os.MkdirTemp("", "yotto-migrate-cache-*")
		if err != nil {
			return nil, exerr.Wrap(err, "failed to create temp dir").WithType(yotto.ErrFilesystem).Build()
		}
		m.tmp = dir
		defer func() { _ = os.RemoveAll(dir) }()
	}

	matched := map[string]bool{}
	var work []videoFiles
	for _, v := range videos {
		var fs []*legacyFile
		for _, kind := range LegacyKinds {
			if f := firstFile(files, cands[v.ID], kind); f != nil {
				matched[f.name] = true
				fs = append(fs, f)
			}
		}
		if len(fs) > 0 {
			work = append(work, videoFiles{v: v, files: fs})
		}
	}
	m.rep.Videos = len(videos)
	for _, f := range files {
		if !matched[f.name] {
			m.rep.Orphans = append(m.rep.Orphans, f.name)
		}
	}
	sort.Strings(m.rep.Orphans)

	hashes, err := m.hashVideos(ctx, work)
	if err != nil {
		return m.rep, err
	}

	for i, w := range work {
		if ctx.Err() != nil {
			return m.rep, exerr.Wrap(ctx.Err(), "migration cancelled").Build()
		}
		if i > 0 && i%200 == 0 {
			opt.Logf("%d / %d Videos", i, len(work))
		}
		hr := hashes[w.v.ID]
		for _, f := range w.files {
			switch {
			case hr.err != nil:
				m.count(w.v, f, outFailed, "", hr.err)
			case hr.changed:
				m.count(w.v, f, outSkipped, SkipFileChanged, nil)
			default:
				m.process(ctx, w.v, hr.hash, f)
			}
		}
	}

	if !opt.DryRun && m.rep.MigratedTotal() > 0 {
		if err := m.writeEvent(ctx); err != nil {
			return m.rep, err
		}
	}
	return m.rep, nil
}

func (m *cacheMigrator) readLegacyDir() (map[string]*legacyFile, error) {
	ents, err := os.ReadDir(m.opt.LegacyDir)
	if err != nil {
		return nil, exerr.Wrap(err, "failed to read legacy cache dir").WithType(yotto.ErrFilesystem).Str("dir", m.opt.LegacyDir).Build()
	}
	files := make(map[string]*legacyFile, len(ents))
	for _, e := range ents {
		// the yotto cache may live in the same dir (production: one volume for both)
		if e.IsDir() && slices.Contains(media.CacheKinds, models.CacheKind(e.Name())) {
			continue
		}
		kind, ok := parseLegacyName(e.Name())
		if !ok || !e.Type().IsRegular() {
			m.rep.Unknown = append(m.rep.Unknown, e.Name())
			continue
		}
		fi, err := e.Info()
		if err != nil {
			return nil, exerr.Wrap(err, "failed to stat legacy cache file").WithType(yotto.ErrFilesystem).Str("file", e.Name()).Build()
		}
		files[e.Name()] = &legacyFile{name: e.Name(), kind: kind, size: fi.Size()}
		m.rep.Kinds[kind].Files++
		m.rep.Kinds[kind].Bytes += fi.Size()
	}
	return files, nil
}

func parseLegacyName(name string) (LegacyKind, bool) {
	for _, k := range []struct {
		kind   LegacyKind
		prefix string
		ext    string
	}{
		{LegacyPreview, LegacyPrefixPreview, legacyExtPreview},
		{LegacyThumb, LegacyPrefixThumb, legacyExtThumb},
		{LegacyStream, LegacyPrefixStream, legacyExtStream},
	} {
		h, ok := strings.CutPrefix(name, k.prefix)
		if !ok {
			continue
		}
		h, ok = strings.CutSuffix(h, k.ext)
		if !ok || len(h) != 64 {
			return 0, false
		}
		for _, c := range h {
			if (c < '0' || c > '9') && (c < 'A' || c > 'F') {
				return 0, false
			}
		}
		return k.kind, true
	}
	return 0, false
}

func legacyName(kind LegacyKind, hash string) string {
	p, t, s := LegacyCacheNames(hash)
	return [...]string{p, t, s}[kind]
}

func firstFile(files map[string]*legacyFile, hashes []string, kind LegacyKind) *legacyFile {
	for _, h := range hashes {
		if f, ok := files[legacyName(kind, h)]; ok {
			return f
		}
	}
	return nil
}

// candidates computes the legacy hashes of every present video in a library that a runconf path maps to.
func (m *cacheMigrator) candidates(ctx context.Context) ([]*models.Video, map[models.VideoID][]string, error) {
	libs, err := sq.QueryAll[cacheLibRow](ctx, m.q, "SELECT playlist_id, path FROM playlist_library", sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, nil, exerr.Wrap(err, "failed to query libraries").WithType(yotto.ErrDatabase).Build()
	}
	all, err := sq.QueryAll[models.Video](ctx, m.q, "SELECT * FROM videos WHERE missing_since IS NULL ORDER BY playlist_id, rel_path", sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return nil, nil, exerr.Wrap(err, "failed to query videos").WithType(yotto.ErrDatabase).Build()
	}
	m.roots = make(map[models.PlaylistID]string, len(libs))
	for _, l := range libs {
		m.roots[l.PlaylistID] = l.Path
	}
	byPL := map[models.PlaylistID][]*models.Video{}
	for i := range all {
		byPL[all[i].PlaylistID] = append(byPL[all[i].PlaylistID], &all[i])
	}

	cands := map[models.VideoID][]string{}
	for _, rp := range m.opt.Runconf.Paths {
		target := MapPath(rp.Path, m.opt.Maps)
		for _, l := range libs {
			if l.Path == "" || filepath.Clean(l.Path) != target {
				continue
			}
			for _, v := range byPL[l.PlaylistID] {
				h := LegacyHash(LegacyVideoPath(rp.Path, v.RelPath))
				if !slices.Contains(cands[v.ID], h) {
					cands[v.ID] = append(cands[v.ID], h)
				}
			}
		}
	}

	var videos []*models.Video
	for i := range all {
		if _, ok := cands[all[i].ID]; ok {
			videos = append(videos, &all[i])
		}
	}
	return videos, cands, nil
}

func (m *cacheMigrator) loadState(ctx context.Context) error {
	probes, err := sq.QueryAll[models.VideoProbe](ctx, m.q, "SELECT * FROM video_probes", sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return exerr.Wrap(err, "failed to query video probes").WithType(yotto.ErrDatabase).Build()
	}
	m.probes = make(map[models.VideoID]*models.VideoProbe, len(probes))
	for i := range probes {
		m.probes[probes[i].VideoID] = &probes[i]
	}
	entries, err := sq.QueryAll[models.CacheEntry](ctx, m.q, "SELECT * FROM cache_entries", sq.PP{}, sq.SModeExtended, sq.Safe)
	if err != nil {
		return exerr.Wrap(err, "failed to query cache entries").WithType(yotto.ErrDatabase).Build()
	}
	m.entries = map[string][]models.CacheEntry{}
	for _, e := range entries {
		m.entries[e.Hash] = append(m.entries[e.Hash], e)
	}
	return nil
}

// reusableHash is the stored file hash if it was computed for the row's current size/mtime, else "".
func reusableHash(v *models.Video) string {
	if v.FileHash == nil || *v.FileHash == "" || v.FileHashSize == nil || v.FileHashMTime == nil {
		return ""
	}
	if *v.FileHashSize != v.Size || v.FileHashMTime.UnixMilli() != v.MTime.UnixMilli() {
		return ""
	}
	return *v.FileHash
}

// hashVideos gets the file hash of every video in work: from the database or computed (and stored unless dry run).
// The only error is cancellation; per-video problems are in the results.
func (m *cacheMigrator) hashVideos(ctx context.Context, work []videoFiles) (map[models.VideoID]hashResult, error) {
	hr := &m.rep.Hash
	res := make(map[models.VideoID]hashResult, len(work))
	var todo []*models.Video
	var total int64
	for _, w := range work {
		if h := reusableHash(w.v); h != "" {
			res[w.v.ID] = hashResult{hash: h}
			hr.Reused++
			continue
		}
		todo = append(todo, w.v)
		total += w.v.Size
	}
	if len(todo) == 0 {
		return res, nil
	}
	m.opt.Logf("Prüfsummen für %d Videos (%s), %d aus der Datenbank", len(todo), FormatBytes(total), hr.Reused)

	start := time.Now()
	last := start
	var done int64
	for i, v := range todo {
		if ctx.Err() != nil {
			hr.Duration = time.Since(start)
			return res, exerr.Wrap(ctx.Err(), "migration cancelled").Build()
		}
		onRead := func(read int64) {
			now := time.Now()
			if now.Sub(last) < hashLogInterval {
				return
			}
			last = now
			m.opt.Logf("Prüfsummen %d/%d · %s / %s · %s/s", i+1, len(todo), FormatBytes(done+read), FormatBytes(total),
				FormatBytes(int64(float64(done+read)/now.Sub(start).Seconds())))
		}
		h, changed, err := m.hashVideo(ctx, v, onRead)
		done += v.Size
		if ctx.Err() != nil {
			hr.Duration = time.Since(start)
			return res, exerr.Wrap(ctx.Err(), "migration cancelled").Build()
		}
		switch {
		case err != nil:
			hr.Failed++
			m.opt.Logf("Prüfsumme fehlgeschlagen: %s: %s", v.Title, media.ErrorText(err))
		case changed:
			hr.Changed++
			m.opt.Logf("Prüfsumme übersprungen, Datei seit dem letzten Scan geändert: %s", v.Title)
		default:
			hr.Files++
			hr.Bytes += v.Size
		}
		res[v.ID] = hashResult{hash: h, changed: changed, err: err}
	}
	hr.Duration = time.Since(start)
	m.opt.Logf("%d Prüfsummen über %s in %s (%s/s), %d geändert, %d fehlerhaft", hr.Files, FormatBytes(hr.Bytes),
		hr.Duration.Round(time.Millisecond), FormatBytes(int64(hr.Throughput())), hr.Changed, hr.Failed)
	return res, nil
}

// hashVideo computes the SHA-256 of the video file if size/mtime on disk equal the row before and after reading
// (else changed) and stores it unless dry run.
func (m *cacheMigrator) hashVideo(ctx context.Context, v *models.Video, onRead func(read int64)) (string, bool, error) {
	p, err := videoPath(m.roots[v.PlaylistID], v.RelPath)
	if err != nil {
		return "", false, err
	}
	if changed, err := fileChanged(p, v); err != nil || changed {
		return "", changed, err
	}
	h, err := media.HashFile(ctx, p, onRead)
	if err != nil {
		return "", false, err
	}
	if changed, err := fileChanged(p, v); err != nil || changed {
		return "", changed, err
	}
	if !m.opt.DryRun {
		stored, err := m.d.SetVideoHash(ctx, v.ID, h, v.Size, v.MTime)
		if err != nil {
			return "", false, err
		}
		if !stored {
			return "", true, nil
		}
	}
	return h, false, nil
}

// videoPath resolves rel below the library root; a relative root would resolve against the working directory.
func videoPath(root string, rel string) (string, error) {
	if !filepath.IsAbs(root) {
		return "", exerr.New(yotto.ErrFilesystem, "library folder is not an absolute path").Str("root", root).Build()
	}
	p := filepath.FromSlash(rel)
	if !filepath.IsLocal(p) {
		return "", exerr.New(yotto.ErrFilesystem, "path leaves the library folder").Str("path", rel).Build()
	}
	return filepath.Join(root, p), nil
}

// fileChanged compares the file with the scanned size/mtime (the database keeps milliseconds).
func fileChanged(p string, v *models.Video) (bool, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return false, exerr.Wrap(err, "video file not accessible").WithType(yotto.ErrFilesystem).Str("path", p).Build()
	}
	return fi.Size() != v.Size || fi.ModTime().UnixMilli() != v.MTime.UnixMilli(), nil
}

func (m *cacheMigrator) entry(hash string, kind models.CacheKind, variant string) *models.CacheEntry {
	for i, e := range m.entries[hash] {
		if e.Kind == kind && e.Variant == variant {
			return &m.entries[hash][i]
		}
	}
	return nil
}

func usable(e *models.CacheEntry) bool {
	return e != nil && e.Path != nil
}

// remember records a taken-over entry, so later videos with the same file hash find it.
func (m *cacheMigrator) remember(e models.CacheEntry) {
	if cur := m.entry(e.Hash, e.Kind, e.Variant); cur != nil {
		*cur = e
		return
	}
	m.entries[e.Hash] = append(m.entries[e.Hash], e)
}

type outcome int

const (
	outMigrated outcome = iota
	outPresent
	outSkipped
	outFailed
)

func (m *cacheMigrator) process(ctx context.Context, v *models.Video, hash string, f *legacyFile) {
	var out outcome
	var reason string
	var err error
	switch f.kind {
	case LegacyPreview:
		out, reason, err = m.preview(ctx, v, hash, f)
	case LegacyThumb:
		out, reason, err = m.thumb(ctx, v, hash, f)
	case LegacyStream:
		out, reason, err = m.stream(ctx, hash, f)
	}
	m.count(v, f, out, reason, err)
}

func (m *cacheMigrator) count(v *models.Video, f *legacyFile, out outcome, reason string, err error) {
	if err != nil {
		out = outFailed
	}
	k := &m.rep.Kinds[f.kind]
	switch out {
	case outMigrated:
		k.Migrated++
	case outPresent:
		k.Present++
	case outSkipped:
		if k.Skipped == nil {
			k.Skipped = map[string]int{}
		}
		k.Skipped[reason]++
	case outFailed:
		k.Failed++
		msg := media.ErrorText(err)
		m.rep.Failures = append(m.rep.Failures, CacheMigrateFailure{File: f.name, VideoID: v.ID, Title: v.Title, Err: msg})
		m.opt.Logf("fehlerhaft: %s (%s): %s", f.name, v.Title, msg)
	}
}

func (m *cacheMigrator) readLegacy(f *legacyFile) ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(m.opt.LegacyDir, f.name))
	if err != nil {
		return nil, exerr.Wrap(err, "failed to read legacy file").WithType(yotto.ErrFilesystem).Str("file", f.name).Build()
	}
	return data, nil
}

func videoDuration(v *models.Video, p *models.VideoProbe) float64 {
	if p != nil && p.Error == nil && p.Duration != nil && *p.Duration > 0 && p.Fresh(v.Size, v.MTime) {
		return *p.Duration
	}
	if v.Duration != nil && *v.Duration > 0 {
		return *v.Duration
	}
	return 0
}

func (m *cacheMigrator) preview(ctx context.Context, v *models.Video, hash string, f *legacyFile) (outcome, string, error) {
	if usable(m.entry(hash, models.CacheKindPreview, "")) {
		return outPresent, "", nil
	}
	dur := videoDuration(v, m.probes[v.ID])
	if dur <= 0 {
		return outSkipped, SkipNoDuration, nil
	}
	data, err := m.readLegacy(f)
	if err != nil {
		return outFailed, "", err
	}
	sprite, meta, err := ConvertLegacyPreview(data, dur)
	if err != nil {
		return outFailed, "", err
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return outFailed, "", exerr.Wrap(err, "failed to encode preview meta").Build()
	}
	rel := media.CachePath(models.CacheKindPreview, hash, "", ".jpg")
	e := models.CacheEntry{Hash: hash, Kind: models.CacheKindPreview, Path: new(rel), Meta: new(string(raw)), CreatedAt: m.now}
	if m.opt.DryRun {
		m.remember(e)
		return outMigrated, "", nil
	}

	dir, err := m.shardDir(rel)
	if err != nil {
		return outFailed, "", err
	}
	if e.Size, err = media.WriteJPEG(dir, filepath.Base(rel), sprite); err != nil {
		return outFailed, "", err
	}
	if err := m.d.UpsertCacheEntry(ctx, e); err != nil {
		return outFailed, "", err
	}
	m.remember(e)
	return outMigrated, "", nil
}

// ConvertLegacyPreview turns the frames of a prev_*.dat into a yotto sprite: every frame is fitted into a
// FrameW×FrameH cell. Frame i was taken at i·step with the same formula yotto uses (media.PreviewTimes).
func ConvertLegacyPreview(data []byte, duration float64) (*image.RGBA, models.PreviewMeta, error) {
	blobs, err := ParsePreviewDat(data)
	if err != nil {
		return nil, models.PreviewMeta{}, err
	}
	cells := make([]image.Image, len(blobs))
	got := 0
	for i, b := range blobs {
		// a corrupt header could claim a huge image; legacy frames are at most a few hundred pixels wide
		if cfg, err := jpeg.DecodeConfig(bytes.NewReader(b)); err != nil || cfg.Width > maxLegacyFrameSide || cfg.Height > maxLegacyFrameSide {
			continue
		}
		img, err := jpeg.Decode(bytes.NewReader(b))
		if err != nil {
			continue
		}
		cells[i] = fitCell(img)
		got++
	}
	if got == 0 {
		return nil, models.PreviewMeta{}, exerr.New(yotto.ErrValidation, "no decodable frame in preview file").Int("frames", len(blobs)).Build()
	}
	fillGaps(cells)

	step, _ := media.PreviewTimes(duration)
	times := make([]float64, len(blobs))
	for i := range times {
		t := math.Round(float64(i)*step*1000) / 1000
		if last := math.Floor((duration-0.001)*1000) / 1000; t > last {
			t = last
		}
		times[i] = t
	}
	cols, rows := media.SpriteGrid(len(cells))
	meta := models.PreviewMeta{
		Frames: len(cells), Cols: cols, Rows: rows, W: media.FrameW, H: media.FrameH,
		Step: math.Round(step*1000) / 1000, Times: times,
	}
	return media.ComposeSprite(cells, cols, rows), meta, nil
}

// fitCell scales an image into a black FrameW×FrameH cell, keeping its aspect ratio.
func fitCell(src image.Image) image.Image {
	cell := image.NewRGBA(image.Rect(0, 0, media.FrameW, media.FrameH))
	draw.Draw(cell, cell.Bounds(), image.Black, image.Point{}, draw.Src)
	sb := src.Bounds()
	if sb.Dx() <= 0 || sb.Dy() <= 0 {
		return cell
	}
	w, h := media.FrameW, int(math.Round(float64(media.FrameW)*float64(sb.Dy())/float64(sb.Dx())))
	if h > media.FrameH {
		w, h = int(math.Round(float64(media.FrameH)*float64(sb.Dx())/float64(sb.Dy()))), media.FrameH
	}
	w, h = max(w, 1), max(h, 1)
	x, y := (media.FrameW-w)/2, (media.FrameH-h)/2
	xdraw.CatmullRom.Scale(cell, image.Rect(x, y, x+w, y+h), src, sb, draw.Src, nil)
	return cell
}

// fillGaps replaces undecodable frames by the previous one (leading gaps by the first decodable).
func fillGaps(frames []image.Image) {
	var last image.Image
	for i, f := range frames {
		if f != nil {
			last = f
		} else if last != nil {
			frames[i] = last
		}
	}
	for i := len(frames) - 1; i >= 0; i-- {
		if frames[i] != nil {
			last = frames[i]
		} else {
			frames[i] = last
		}
	}
}

func (m *cacheMigrator) thumb(ctx context.Context, v *models.Video, hash string, f *legacyFile) (outcome, string, error) {
	if m.thumbsPresent(v, hash) {
		return outPresent, "", nil
	}
	if v.ThumbPath == nil {
		return outSkipped, SkipNoSidecar, nil
	}
	if v.ThumbSig == nil {
		return outSkipped, SkipThumbSigUnknown, nil
	}
	data, err := m.readLegacy(f)
	if err != nil {
		return outFailed, "", err
	}
	td, err := ParseThumbDat(data)
	if err != nil {
		return outFailed, "", err
	}
	mBlob, orig := td.Blobs[ThumbBlobM], td.Blobs[ThumbBlobOriginal]
	src := orig
	if SniffImage(orig) == "" {
		src = mBlob
	}
	if SniffImage(src) == "" {
		return outFailed, "", exerr.New(yotto.ErrValidation, "no usable image in thumbnail file").Build()
	}
	meta, err := json.Marshal(models.ThumbMeta{Source: *v.ThumbPath})
	if err != nil {
		return outFailed, "", exerr.Wrap(err, "failed to encode thumb meta").Build()
	}
	if m.opt.DryRun {
		for _, name := range []string{models.ThumbSmall, models.ThumbMedium} {
			variant := models.ThumbVariant(name, *v.ThumbSig)
			rel := media.CachePath(models.CacheKindThumb, hash, variant, ".webp")
			m.remember(models.CacheEntry{Hash: hash, Kind: models.CacheKindThumb, Variant: variant, Path: new(rel), Meta: new(string(meta)), CreatedAt: m.now})
		}
		return outMigrated, "", nil
	}

	type variant struct {
		name    string
		width   int
		quality int
		copy    []byte
	}
	variants := []variant{
		{name: models.ThumbSmall, width: thumbWidthS, quality: thumbQualityS},
		{name: models.ThumbMedium, width: thumbWidthM, quality: thumbQualityM},
	}
	if SniffImage(mBlob) == "webp" {
		variants[0].copy = mBlob
	}

	rels := make([]string, len(variants))
	tmps := make([]string, len(variants))
	defer func() {
		for _, t := range tmps {
			if t != "" {
				_ = os.Remove(t)
			}
		}
	}()
	for i, vr := range variants {
		rels[i] = media.CachePath(models.CacheKindThumb, hash, models.ThumbVariant(vr.name, *v.ThumbSig), ".webp")
		dir, err := m.shardDir(rels[i])
		if err != nil {
			return outFailed, "", err
		}
		tmps[i] = filepath.Join(dir, hash+"-"+vr.name+"."+strconv.FormatInt(time.Now().UnixNano(), 36)+".tmp.webp")
		if vr.copy != nil {
			if err := os.WriteFile(tmps[i], vr.copy, 0o644); err != nil {
				return outFailed, "", exerr.Wrap(err, "failed to write thumbnail").WithType(yotto.ErrFilesystem).Build()
			}
		} else if err := m.ffmpegWebP(ctx, src, vr.width, vr.quality, tmps[i]); err != nil {
			return outFailed, "", err
		}
	}
	for i, vr := range variants {
		fi, err := os.Stat(tmps[i])
		if err != nil || fi.Size() == 0 {
			return outFailed, "", exerr.New(yotto.ErrProcess, "ffmpeg wrote no thumbnail").Str("variant", vr.name).Build()
		}
		if err := os.Rename(tmps[i], filepath.Join(m.opt.CacheDir, filepath.FromSlash(rels[i]))); err != nil {
			return outFailed, "", exerr.Wrap(err, "failed to move thumbnail into the cache").WithType(yotto.ErrFilesystem).Build()
		}
		tmps[i] = ""
		e := models.CacheEntry{
			Hash: hash, Kind: models.CacheKindThumb, Variant: models.ThumbVariant(vr.name, *v.ThumbSig), Path: new(rels[i]), Size: fi.Size(),
			Meta: new(string(meta)), CreatedAt: m.now,
		}
		if err := m.d.UpsertCacheEntry(ctx, e); err != nil {
			return outFailed, "", err
		}
		m.remember(e)
	}
	return outMigrated, "", nil
}

// thumbsPresent mirrors the server rule: s and m exist for the video's current thumbnail source.
func (m *cacheMigrator) thumbsPresent(v *models.Video, hash string) bool {
	if v.ThumbSig == nil {
		return false
	}
	for _, name := range []string{models.ThumbSmall, models.ThumbMedium} {
		if !usable(m.entry(hash, models.CacheKindThumb, models.ThumbVariant(name, *v.ThumbSig))) {
			return false
		}
	}
	return true
}

// ffmpegWebP scales an image to at most width pixels wide (never up) and writes it as WebP to out.
func (m *cacheMigrator) ffmpegWebP(ctx context.Context, img []byte, width int, quality int, out string) error {
	in := filepath.Join(m.tmp, "thumb-in")
	if err := os.WriteFile(in, img, 0o600); err != nil {
		return exerr.Wrap(err, "failed to write temp image").WithType(yotto.ErrFilesystem).Build()
	}
	defer func() { _ = os.Remove(in) }()
	res, err := cmdext.Runner(m.opt.FFmpeg).
		Args([]string{
			"-v", "error", "-nostdin", "-y", "-i", in,
			"-vf", "scale=w='min(iw," + strconv.Itoa(width) + ")':h=-2",
			"-frames:v", "1", "-c:v", "libwebp", "-quality", strconv.Itoa(quality), out,
		}).
		Context(ctx).
		KillProcessGroup().
		InheritEnv().
		Dir(m.tmp).
		Timeout(thumbConvertTimeout).
		FailOnTimeout().
		FailOnExitCode().
		Run()
	if err != nil {
		msg := "ffmpeg failed"
		if t := strings.TrimSpace(res.StdErr); t != "" {
			lines := strings.Split(t, "\n")
			msg += ": " + strings.TrimSpace(lines[len(lines)-1])
		}
		return exerr.Wrap(err, msg).WithType(yotto.ErrProcess).Build()
	}
	return nil
}

func (m *cacheMigrator) stream(ctx context.Context, hash string, f *legacyFile) (outcome, string, error) {
	// only the legacy variant counts: an entry of a profile may carry an outdated signature and be dropped by the server
	if usable(m.entry(hash, models.CacheKindTranscode, models.TranscodeVariantLegacy)) {
		return outPresent, "", nil
	}
	if m.streams[f.name] {
		return outSkipped, SkipTaken, nil
	}
	m.streams[f.name] = true

	src := filepath.Join(m.opt.LegacyDir, f.name)
	if err := checkWebM(src); err != nil {
		return outFailed, "", err
	}
	meta, err := json.Marshal(models.TranscodeMeta{Format: "webm"})
	if err != nil {
		return outFailed, "", exerr.Wrap(err, "failed to encode transcode meta").Build()
	}
	rel := media.CachePath(models.CacheKindTranscode, hash, models.TranscodeVariantLegacy, ".webm")
	e := models.CacheEntry{Hash: hash, Kind: models.CacheKindTranscode, Variant: models.TranscodeVariantLegacy, Path: new(rel), Meta: new(string(meta)), CreatedAt: m.now}
	if m.opt.DryRun {
		m.remember(e)
		return outMigrated, "", nil
	}

	if _, err := m.shardDir(rel); err != nil {
		return outFailed, "", err
	}
	dst := filepath.Join(m.opt.CacheDir, filepath.FromSlash(rel))
	// a run interrupted between moving and indexing left the file in place: index it instead of overwriting
	if checkWebM(dst) == nil {
		// nothing to move
	} else if err := os.Rename(src, dst); err != nil {
		if !errors.Is(err, syscall.EXDEV) {
			return outFailed, "", exerr.Wrap(err, "failed to move transcode").WithType(yotto.ErrFilesystem).Build()
		}
		if err := copyFile(src, dst); err != nil {
			return outFailed, "", err
		}
		m.rep.Copied++
	}
	fi, err := os.Stat(dst)
	if err != nil {
		return outFailed, "", exerr.Wrap(err, "failed to stat transcode").WithType(yotto.ErrFilesystem).Build()
	}
	e.Size = fi.Size()
	if err := m.d.UpsertCacheEntry(ctx, e); err != nil {
		return outFailed, "", err
	}
	m.remember(e)
	return outMigrated, "", nil
}

func checkWebM(p string) error {
	fh, err := os.Open(p)
	if err != nil {
		return exerr.Wrap(err, "failed to open legacy transcode").WithType(yotto.ErrFilesystem).Build()
	}
	defer func() { _ = fh.Close() }()
	head := make([]byte, 4)
	if _, err := io.ReadFull(fh, head); err != nil || !isWebM(head) {
		return exerr.New(yotto.ErrValidation, "not a WebM file").Build()
	}
	return nil
}

// copyFile copies src to dst atomically (temp file + rename next to dst).
func copyFile(src string, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return exerr.Wrap(err, "failed to open legacy transcode").WithType(yotto.ErrFilesystem).Build()
	}
	defer func() { _ = in.Close() }()
	tmp, err := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+".*.tmp")
	if err != nil {
		return exerr.Wrap(err, "failed to create transcode file").WithType(yotto.ErrFilesystem).Build()
	}
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err := io.Copy(tmp, in); err != nil {
		return exerr.Wrap(err, "failed to copy transcode").WithType(yotto.ErrFilesystem).Build()
	}
	if err := tmp.Sync(); err != nil {
		return exerr.Wrap(err, "failed to sync transcode").WithType(yotto.ErrFilesystem).Build()
	}
	if err := tmp.Close(); err != nil {
		return exerr.Wrap(err, "failed to write transcode").WithType(yotto.ErrFilesystem).Build()
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return exerr.Wrap(err, "failed to chmod transcode").WithType(yotto.ErrFilesystem).Build()
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return exerr.Wrap(err, "failed to move transcode into the cache").WithType(yotto.ErrFilesystem).Build()
	}
	ok = true
	return nil
}

func (m *cacheMigrator) shardDir(rel string) (string, error) {
	dir := filepath.Dir(filepath.Join(m.opt.CacheDir, filepath.FromSlash(rel)))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", exerr.Wrap(err, "failed to create cache dir").WithType(yotto.ErrFilesystem).Str("dir", dir).Build()
	}
	return dir, nil
}

func (m *cacheMigrator) writeEvent(ctx context.Context) error {
	r := m.rep
	details := map[string]any{
		"legacy_dir": m.opt.LegacyDir, "copied": r.Copied, "failed": len(r.Failures), "orphans": len(r.Orphans),
		"hashed": r.Hash.Files, "hashes_reused": r.Hash.Reused,
	}
	for _, k := range LegacyKinds {
		kr := r.Kinds[k]
		details[k.String()] = map[string]any{"files": kr.Files, "migrated": kr.Migrated, "present": kr.Present, "skipped": kr.SkippedTotal(), "failed": kr.Failed}
	}
	text := fmt.Sprintf("Legacy cache migrated: %d previews, %d thumbnails, %d transcodes",
		r.Kinds[LegacyPreview].Migrated, r.Kinds[LegacyThumb].Migrated, r.Kinds[LegacyStream].Migrated)
	return events.New(m.d, nil).Write(ctx, events.Entry{Type: models.EventCacheMigrated, Text: text, Details: details})
}

// FormatBytes renders a byte count for log and report lines.
func FormatBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d B", n)
}
