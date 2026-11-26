package media

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/jobs"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"github.com/rs/zerolog/log"
)

const (
	TypeCacheReconcile = "maintenance.cache_reconcile"
	TypeCacheOrphans   = "maintenance.cache_orphans"

	defaultReconcileCron = "15 4 * * 0"

	// reconcileGrace protects files that are written but not indexed yet (generation renames, then upserts).
	reconcileGrace = time.Hour
)

// CacheKinds are the subdirectories of the cache dir that yotto owns; anything else there (e.g. the files of the
// old viewer, which shared the volume) is never touched.
var CacheKinds = []models.CacheKind{models.CacheKindThumb, models.CacheKindPreview, models.CacheKindTranscode}

// CacheKindFigures sums db.CacheKindStats.
type CacheKindFigures struct {
	OK         int64
	Errors     int64
	Files      int64
	Size       int64
	Orphans    int64
	OrphanSize int64
}

func (f *CacheKindFigures) add(s db.CacheKindStats) {
	f.OK += s.OK
	f.Errors += s.Errors
	f.Files += s.Files
	f.Size += s.Size
	f.Orphans += s.Orphans
	f.OrphanSize += s.OrphanSize
}

// CachePlaylistFigures is one row of the cache page (or the total).
type CachePlaylistFigures struct {
	Videos    int64
	Missing   int64
	Thumb     CacheKindFigures
	Preview   CacheKindFigures
	Transcode CacheKindFigures
}

func (r CachePlaylistFigures) Size() int64 {
	return r.Thumb.Size + r.Preview.Size + r.Transcode.Size
}

func (r CachePlaylistFigures) Errors() int64 {
	return r.Thumb.Errors + r.Preview.Errors + r.Transcode.Errors
}

func (r CachePlaylistFigures) Orphans() int64 {
	return r.Thumb.Orphans + r.Preview.Orphans + r.Transcode.Orphans
}

func (r CachePlaylistFigures) OrphanSize() int64 {
	return r.Thumb.OrphanSize + r.Preview.OrphanSize + r.Transcode.OrphanSize
}

func (r *CachePlaylistFigures) kind(k models.CacheKind) *CacheKindFigures {
	switch k {
	case models.CacheKindThumb:
		return &r.Thumb
	case models.CacheKindPreview:
		return &r.Preview
	default:
		return &r.Transcode
	}
}

type CacheFigures struct {
	// At is when the figures were computed.
	At        time.Time
	Playlists map[models.PlaylistID]CachePlaylistFigures
	Total     CachePlaylistFigures
	// TranscodeLimit is the size limit of the transcode cache in bytes.
	TranscodeLimit int64
}

// CacheFigures reads the cache page numbers from the index only: two aggregate queries, no file system access.
func (s *Service) CacheFigures(ctx context.Context) (CacheFigures, error) {
	ts, err := s.TranscodeSettings(ctx)
	if err != nil {
		return CacheFigures{}, err
	}
	p := ts.Build()
	counts, err := s.db.CountVideosPerPlaylist(ctx)
	if err != nil {
		return CacheFigures{}, err
	}
	stats, err := s.db.CacheStats(ctx, p.Variant, p.Sig)
	if err != nil {
		return CacheFigures{}, err
	}
	totals, err := s.db.CacheTotals(ctx, p.Variant, p.Sig)
	if err != nil {
		return CacheFigures{}, err
	}
	res := CacheFigures{At: s.now(), Playlists: make(map[models.PlaylistID]CachePlaylistFigures, len(counts)), TranscodeLimit: int64(ts.CacheLimitGB) << 30}
	for _, c := range counts {
		res.Playlists[c.PlaylistID] = CachePlaylistFigures{Videos: c.Present, Missing: c.Missing}
		res.Total.Videos += c.Present
		res.Total.Missing += c.Missing
	}
	for _, st := range stats {
		row := res.Playlists[st.PlaylistID]
		row.kind(st.Kind).add(st)
		res.Playlists[st.PlaylistID] = row
		k := res.Total.kind(st.Kind)
		k.OK += st.OK
		k.Errors += st.Errors
	}
	// a file shared by playlists counts once in the total
	for _, t := range totals {
		k := res.Total.kind(t.Kind)
		k.Files, k.Size, k.Orphans, k.OrphanSize = t.Files, t.Size, t.Orphans, t.OrphanSize
	}
	return res, nil
}

// LiveCacheFigures is the live message sent when refreshed cache figures differ from the previous ones.
const LiveCacheFigures = "cache"

// figuresSnapshot keeps the last cache figures: the aggregation costs a few µs per index entry in the pure-Go
// SQLite, so the page serves the snapshot at once and refreshes it in the background.
type figuresSnapshot struct {
	mu      sync.Mutex
	fig     *CacheFigures
	running bool
	again   bool
}

// CacheFiguresSnapshot returns the last computed figures and starts a background refresh; when the refreshed figures
// differ, LiveCacheFigures is published so open cache pages reload. Only the first call computes synchronously.
func (s *Service) CacheFiguresSnapshot(ctx context.Context) (CacheFigures, error) {
	s.figures.mu.Lock()
	cur := s.figures.fig
	s.figures.mu.Unlock()
	if cur == nil {
		fig, err := s.CacheFigures(ctx)
		if err != nil {
			return fig, err
		}
		s.figures.mu.Lock()
		s.figures.fig = &fig
		s.figures.mu.Unlock()
		return fig, nil
	}
	s.RefreshCacheFigures()
	return *cur, nil
}

// RefreshCacheFigures recomputes the snapshot in the background (once more if asked again while running).
func (s *Service) RefreshCacheFigures() {
	s.figures.mu.Lock()
	defer s.figures.mu.Unlock()
	if s.figures.running {
		s.figures.again = true
		return
	}
	s.figures.running = true
	go s.refreshFigures()
}

func (s *Service) refreshFigures() {
	for {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		fig, err := s.CacheFigures(ctx)
		cancel()

		s.figures.mu.Lock()
		changed := false
		if err != nil {
			log.Warn().Err(err).Msg("Failed to refresh cache figures")
		} else {
			changed = s.figures.fig == nil || !sameFigures(*s.figures.fig, fig)
			s.figures.fig = &fig
		}
		again := s.figures.again
		s.figures.again = false
		if !again {
			s.figures.running = false
		}
		s.figures.mu.Unlock()

		if changed && s.conf.Live != nil {
			s.conf.Live.Publish(LiveCacheFigures, map[string]any{})
		}
		if !again {
			return
		}
	}
}

func sameFigures(a CacheFigures, b CacheFigures) bool {
	a.At, b.At = time.Time{}, time.Time{}
	return reflect.DeepEqual(a, b)
}

type cacheMaintParams struct{}

func (s *Service) registerCacheJobs(j *jobs.Service) {
	s.reconcileJob = jobs.Register(j, jobs.Definition[cacheMaintParams]{
		Type:        TypeCacheReconcile,
		Label:       "Cache-Index abgleichen",
		Pool:        jobs.PoolMaintenance,
		ManualStart: true,
		Describe: func(ctx context.Context, _ cacheMaintParams) (jobs.Meta, error) {
			return jobs.Meta{Key: TypeCacheReconcile, Title: "Cache-Index abgleichen"}, nil
		},
		Run: s.runCacheReconcile,
	})
	s.orphansJob = jobs.Register(j, jobs.Definition[cacheMaintParams]{
		Type:        TypeCacheOrphans,
		Label:       "Verwaiste Cache-Dateien löschen",
		Pool:        jobs.PoolMaintenance,
		ManualStart: true,
		Describe: func(ctx context.Context, _ cacheMaintParams) (jobs.Meta, error) {
			return jobs.Meta{Key: TypeCacheOrphans, Title: "Verwaiste Cache-Dateien löschen"}, nil
		},
		Run: s.runCacheOrphans,
	})
	j.DeclareSchedule(TypeCacheReconcile, TypeCacheReconcile, cacheMaintParams{}, defaultReconcileCron, nil)
}

func (s *Service) EnqueueCacheReconcile(ctx context.Context, o jobs.Options) (models.Job, error) {
	j, _, err := s.reconcileJob.Enqueue(ctx, cacheMaintParams{}, o)
	return j, err
}

func (s *Service) EnqueueCacheOrphans(ctx context.Context, o jobs.Options) (models.Job, error) {
	j, _, err := s.orphansJob.Enqueue(ctx, cacheMaintParams{}, o)
	return j, err
}

// EnqueueMissing queues generation of everything missing or failed for one playlist, or for every active library
// when pid is empty; the pregeneration switches are ignored like for "Medien erzeugen". Returns the number of jobs.
func (s *Service) EnqueueMissing(ctx context.Context, pid models.PlaylistID, o jobs.Options) (int, error) {
	if pid != "" {
		_, err := s.EnqueuePlaylist(ctx, pid, true, true, o)
		if err != nil {
			return 0, err
		}
		return 1, nil
	}
	libs, err := s.db.ListPlaylistLibraries(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, l := range libs {
		if !l.Enabled {
			continue
		}
		if _, err := s.EnqueuePlaylist(ctx, l.PlaylistID, true, true, o); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// orphanFile reports entries the cache page counts as orphaned and "Verwaiste löschen" removes: files no present
// video has (only missing videos or none at all; thumbnails of another source than the video's current one), and
// transcodes that neither the current profile nor the legacy rule uses.
func orphanFile(r db.CacheFileRow, p TranscodeProfile) bool {
	if r.Present == 0 {
		return true
	}
	if r.Kind != models.CacheKindTranscode {
		return false
	}
	switch r.Variant {
	case models.TranscodeVariantLegacy:
		return false
	case p.Variant:
		return models.ParseTranscodeMeta(r.Meta).Sig != p.Sig
	}
	return true
}

func (s *Service) removeCacheFile(rel string) (int64, error) {
	abs := s.absCache(rel)
	fi, err := os.Stat(abs)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, exerr.Wrap(err, "failed to stat cache file").WithType(yotto.ErrFilesystem).Str("path", rel).Build()
	}
	if err := os.Remove(abs); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, exerr.Wrap(err, "failed to delete cache file").WithType(yotto.ErrFilesystem).Str("path", rel).Build()
	}
	return fi.Size(), nil
}

// runCacheOrphans deletes files and entries no present video has, and unused transcodes.
func (s *Service) runCacheOrphans(ctx context.Context, r *jobs.Run, _ cacheMaintParams) error {
	ts, err := s.TranscodeSettings(ctx)
	if err != nil {
		return err
	}
	p := ts.Build()
	rows, err := s.db.ListCacheFiles(ctx)
	if err != nil {
		return err
	}
	var victims []db.CacheFileRow
	for _, row := range rows {
		if orphanFile(row, p) {
			victims = append(victims, row)
		}
	}
	r.Logf("%d Einträge im Index, %d verwaist", len(rows), len(victims))

	var files, entries int
	var freed int64
	for i, v := range victims {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n, deleted, err := s.deleteOrphan(ctx, v, p)
		if err != nil {
			return err
		}
		if deleted {
			entries++
			if v.Path != nil {
				files++
				freed += n
			}
		}
		r.Progress(int64(i+1), int64(len(victims)))
	}
	res := fmt.Sprintf("%d Dateien gelöscht (%s)", files, fmtBytes(freed))
	if entries > files {
		res += fmt.Sprintf(", %d Fehlereinträge entfernt", entries-files)
	}
	r.Logf("%s", res)
	r.SetResult(res)
	if entries > 0 {
		r.Events().Add(events.Entry{
			Type:    models.EventCacheCleaned,
			Text:    fmt.Sprintf("Cache cleaned: %d orphaned files deleted (%s)", files, fmtBytes(freed)),
			Details: map[string]any{"files": files, "entries": entries, "bytes": freed},
		})
	}
	return nil
}

// deleteOrphan removes the file (if any) and the entry under the content lock, but only while the entry is still the
// listed one and still orphaned: it may have been regenerated or its video may have come back since.
func (s *Service) deleteOrphan(ctx context.Context, v db.CacheFileRow, p TranscodeProfile) (int64, bool, error) {
	return s.deleteEntryIf(ctx, v, func(cur db.CacheFileRow) bool { return orphanFile(cur, p) })
}

// deleteEntryIf removes file and entry of v under the content lock if the entry is unchanged and still matches.
func (s *Service) deleteEntryIf(ctx context.Context, v db.CacheFileRow, match func(cur db.CacheFileRow) bool) (int64, bool, error) {
	unlock, err := s.lockCtx(ctx, v.Hash)
	if err != nil {
		return 0, false, err
	}
	defer unlock()
	cur, err := s.db.GetCacheFile(ctx, v.Hash, v.Kind, v.Variant)
	if err != nil {
		return 0, false, err
	}
	if cur == nil || !sameCacheFile(*cur, v) || !match(*cur) {
		return 0, false, nil
	}
	var n int64
	if v.Path != nil {
		if n, err = s.removeCacheFile(*v.Path); err != nil {
			return 0, false, err
		}
	}
	return n, true, s.db.DeleteCacheEntry(ctx, v.Hash, v.Kind, v.Variant)
}

func sameCacheFile(a db.CacheFileRow, b db.CacheFileRow) bool {
	return equalPtr(a.Path, b.Path) && equalPtr(a.Meta, b.Meta) && a.CreatedAt == b.CreatedAt
}

func equalPtr[T comparable](a *T, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// ReconcileResult counts what runCacheReconcile changed.
type ReconcileResult struct {
	Files       int
	Unindexed   int
	Freed       int64
	Young       int
	Missing     int
	SizeFixed   int
	IndexedSize int64
	// Unowned counts entries (with or without file) no video row has any more, UnownedFreed their bytes.
	Unowned      int
	UnownedFreed int64
}

func (rr ReconcileResult) Summary() string {
	return fmt.Sprintf("%d Dateien geprüft · %d ohne Eintrag gelöscht (%s) · %d Einträge ohne Video gelöscht (%s) · %d Einträge ohne Datei entfernt · %d Größen korrigiert",
		rr.Files, rr.Unindexed, fmtBytes(rr.Freed), rr.Unowned, fmtBytes(rr.UnownedFreed), rr.Missing, rr.SizeFixed)
}

// runCacheReconcile first deletes entries no video row has any more (the file or the thumbnail source changed, or the
// playlist is gone; a missing video keeps its row and with it its cache), then compares the index with the files below thumb/,
// preview/ and transcode/: files without entry are deleted (unless they are younger than reconcileGrace and named
// like the current layout), entries without file are removed so the next run generates them again, and wrong sizes
// are corrected.
func (s *Service) runCacheReconcile(ctx context.Context, r *jobs.Run, _ cacheMaintParams) error {
	res, err := s.ReconcileCache(ctx, r)
	if err != nil {
		return err
	}
	r.SetResult(res.Summary())
	if res.Unindexed+res.Missing+res.SizeFixed+res.Unowned > 0 {
		r.Events().Add(events.Entry{
			Type: models.EventCacheCleaned,
			Text: fmt.Sprintf("Cache index reconciled: %d unindexed files deleted (%s), %d entries without video deleted (%s), %d entries without file removed",
				res.Unindexed, fmtBytes(res.Freed), res.Unowned, fmtBytes(res.UnownedFreed), res.Missing),
			Details: map[string]any{"unindexed": res.Unindexed, "bytes": res.Freed, "unowned": res.Unowned, "unowned_bytes": res.UnownedFreed,
				"missing": res.Missing, "size_fixed": res.SizeFixed},
		})
	}
	return nil
}

func (s *Service) ReconcileCache(ctx context.Context, lg Log) (ReconcileResult, error) {
	var res ReconcileResult
	rows, err := s.db.ListCacheFiles(ctx)
	if err != nil {
		return res, err
	}
	index := make(map[string]db.CacheFileRow, len(rows))
	for _, row := range rows {
		if row.Videos == 0 {
			n, deleted, err := s.deleteEntryIf(ctx, row, func(cur db.CacheFileRow) bool { return cur.Videos == 0 })
			if err != nil {
				return res, err
			}
			if deleted {
				res.Unowned++
				res.UnownedFreed += n
				if row.Path != nil {
					lg.Logf("Ohne Video gelöscht: %s (%s)", *row.Path, fmtBytes(n))
				}
				continue
			}
		}
		if row.Path != nil {
			index[*row.Path] = row
		}
	}
	lg.Logf("%d Dateien im Index, prüfe %s", len(index), s.conf.CacheDir)

	seen := make(map[string]bool, len(index))
	now := s.now()
	for _, kind := range CacheKinds {
		root := filepath.Join(s.conf.CacheDir, string(kind))
		err := filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) && p == root {
					return filepath.SkipDir
				}
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if de.IsDir() || !de.Type().IsRegular() {
				return nil
			}
			fi, err := de.Info()
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			rel, err := filepath.Rel(s.conf.CacheDir, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			res.Files++
			if row, ok := index[rel]; ok {
				seen[rel] = true
				res.IndexedSize += fi.Size()
				if fi.Size() != row.Size {
					if err := s.db.SetCacheEntrySize(ctx, row.Hash, row.Kind, row.Variant, fi.Size()); err != nil {
						return err
					}
					res.SizeFixed++
				}
				return nil
			}
			if now.Sub(fi.ModTime()) < reconcileGrace && !oldLayoutName(de.Name()) {
				res.Young++
				return nil
			}
			// indexed since the list was read (generation, or migrate-cache moving in a file with an old mtime)
			if indexed, err := s.db.CachePathIndexed(ctx, rel); err != nil || indexed {
				return err
			}
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return exerr.Wrap(err, "failed to delete unindexed cache file").WithType(yotto.ErrFilesystem).Str("path", rel).Build()
			}
			lg.Logf("Ohne Eintrag gelöscht: %s (%s)", rel, fmtBytes(fi.Size()))
			res.Unindexed++
			res.Freed += fi.Size()
			return nil
		})
		if err != nil {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			return res, exerr.Wrap(err, "failed to walk the cache dir").WithType(yotto.ErrFilesystem).Str("dir", root).Build()
		}
	}

	for rel, row := range index {
		if seen[rel] {
			continue
		}
		if err := s.dropIfGone(ctx, lg, row, &res); err != nil {
			return res, err
		}
	}
	if res.Young > 0 {
		lg.Logf("%d neue Dateien ohne Eintrag übersprungen (jünger als %s)", res.Young, reconcileGrace)
	}
	lg.Logf("%s", res.Summary())
	return res, nil
}

// dropIfGone removes the entry when its file is still missing under the content lock (it may have been regenerated
// since the index was read).
func (s *Service) dropIfGone(ctx context.Context, lg Log, row db.CacheFileRow, res *ReconcileResult) error {
	unlock, err := s.lockCtx(ctx, row.Hash)
	if err != nil {
		return err
	}
	defer unlock()
	cur, err := s.db.GetCacheEntry(ctx, row.Hash, row.Kind, row.Variant)
	if err != nil {
		return err
	}
	if cur == nil || cur.Path == nil {
		return nil
	}
	if _, err := os.Stat(s.absCache(*cur.Path)); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err := s.db.DeleteCacheEntry(ctx, row.Hash, row.Kind, row.Variant); err != nil {
		return err
	}
	lg.Logf("Eintrag ohne Datei entfernt: %s", *cur.Path)
	res.Missing++
	return nil
}

// rexOldThumbName matches thumbnails without source in the variant (<hash>-s.webp, <hash>-m.webp).
var rexOldThumbName = regexp.MustCompile(`^[0-9a-f]{64}-[sm]\.webp$`)

// oldLayoutName matches cache files of earlier layouts (named after video IDs, thumbnails without source); such a
// file is never indexed again, so the reconcile deletes it without waiting for reconcileGrace.
func oldLayoutName(name string) bool {
	return strings.HasPrefix(name, "VID") || rexOldThumbName.MatchString(name)
}

// CleanupOldLayout queues one reconcile when a migration that dropped cache entries (hash-named files, thumbnail
// source in the variant) left the marker setting; it removes the files of the old layout.
func (s *Service) CleanupOldLayout(ctx context.Context) error {
	_, ok, err := s.db.GetSetting(ctx, models.SettingCacheOldLayoutCleanup)
	if err != nil || !ok {
		return err
	}
	if _, err := s.EnqueueCacheReconcile(ctx, jobs.Options{Trigger: models.JobTriggerSystem}); err != nil {
		return err
	}
	return s.db.DeleteSetting(ctx, models.SettingCacheOldLayoutCleanup)
}
