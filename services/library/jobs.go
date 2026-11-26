package library

import (
	"context"
	"fmt"
	"strings"

	"yotto"
	"yotto/models"
	"yotto/services/jobs"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const (
	PoolLibrary = "library"

	TypeScan    = "library.scan"
	TypeScanAll = "library.scan_all"

	scheduleScanAll    = "library.scan_all"
	defaultScanAllCron = "0 */6 * * *"
)

type ScanParams struct {
	PlaylistID models.PlaylistID `json:"playlist"`
}

type ScanAllParams struct{}

func scanKey(pid models.PlaylistID) string {
	return TypeScan + ":" + string(pid)
}

func (s *Service) registerJobs(j *jobs.Service) {
	j.RegisterPool(jobs.Pool{Name: PoolLibrary, Label: "Bibliothek-Scans", DefaultParallelism: 1})

	s.scanJob = jobs.Register(j, jobs.Definition[ScanParams]{
		Type:  TypeScan,
		Label: "Scan",
		Pool:  PoolLibrary,
		// Scan writes "library scan failed" itself, only when the error text changes
		OwnFailureEvents: true,
		Describe: func(ctx context.Context, p ScanParams) (jobs.Meta, error) {
			pl, err := s.db.GetPlaylist(ctx, p.PlaylistID)
			if err != nil {
				return jobs.Meta{}, err
			}
			if pl == nil {
				return jobs.Meta{}, exerr.New(yotto.ErrEntityNotFound, "playlist not found").Str("playlist", string(p.PlaylistID)).Build()
			}
			return jobs.Meta{Key: scanKey(p.PlaylistID), Title: pl.FullName(), PlaylistID: &p.PlaylistID}, nil
		},
		Run:          s.runScanJob,
		ReportStatus: true,
	})

	s.scanAllJob = jobs.Register(j, jobs.Definition[ScanAllParams]{
		Type:        TypeScanAll,
		Label:       "Alle Bibliotheken scannen",
		Pool:        jobs.PoolMaintenance,
		ManualStart: true,
		Describe: func(ctx context.Context, p ScanAllParams) (jobs.Meta, error) {
			return jobs.Meta{Key: TypeScanAll, Title: "Alle Bibliotheken"}, nil
		},
		Run: func(ctx context.Context, r *jobs.Run, _ ScanAllParams) error {
			n, err := s.EnqueueAllScans(ctx, jobs.Options{Parent: r})
			if err != nil {
				return err
			}
			r.Logf("%d Scans eingereiht", n)
			r.SetResult(fmt.Sprintf("%d Scans eingereiht", n))
			return nil
		},
	})

	j.DeclareSchedule(scheduleScanAll, TypeScanAll, ScanAllParams{}, defaultScanAllCron, nil)
}

func (s *Service) runScanJob(ctx context.Context, r *jobs.Run, p ScanParams) error {
	lib, err := s.db.GetPlaylistLibrary(ctx, p.PlaylistID)
	if err != nil {
		return err
	}
	if lib != nil {
		r.Logf("Ordner: %s", lib.Path)
	}
	res, err := s.Scan(ctx, p.PlaylistID, func(done int, total int) { r.Progress(int64(done), int64(total)) })
	if exerr.IsType(err, yotto.ErrEntityNotFound) {
		return jobs.Skip("Playlist existiert nicht mehr")
	}
	if err != nil {
		return err
	}
	r.Logf("%d Videos: %d neu, %d aktualisiert, %d unverändert, %d verschwunden, %d zurück, %d mit fehlerhaften Metadaten",
		res.Total, res.New, res.Updated, res.Unchanged, res.Missing, res.Returned, res.SidecarErrors)
	r.SetResult(scanSummary(res))
	if s.AfterScan != nil {
		if err := s.AfterScan(ctx, r, p.PlaylistID); err != nil {
			r.Warnf("Reihenfolge konnte nicht ergänzt werden: %s", jobs.ErrorText(err))
		}
	}
	if s.AfterChanges != nil && res.New+res.Updated+res.Returned > 0 {
		if err := s.AfterChanges(ctx, r, p.PlaylistID); err != nil {
			r.Warnf("Folgejob konnte nicht eingereiht werden: %s", jobs.ErrorText(err))
		}
	}
	return nil
}

func scanSummary(res *ScanResult) string {
	parts := []string{fmt.Sprintf("%d Videos", res.Total)}
	add := func(n int, label string) {
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, label))
		}
	}
	add(res.New, "neu")
	add(res.Updated, "aktualisiert")
	add(res.Missing, "verschwunden")
	add(res.Returned, "zurück")
	add(res.SidecarErrors, "Metadatenfehler")
	return strings.Join(parts, ", ")
}

// EnqueueScan queues a scan of one playlist (deduplicated while one is queued).
func (s *Service) EnqueueScan(ctx context.Context, pid models.PlaylistID, o jobs.Options) (models.Job, error) {
	j, _, err := s.scanJob.Enqueue(ctx, ScanParams{PlaylistID: pid}, o)
	return j, err
}

// EnqueueAllScans queues a scan of every playlist with an active library module and returns their number.
func (s *Service) EnqueueAllScans(ctx context.Context, o jobs.Options) (int, error) {
	libs, err := s.db.ListPlaylistLibraries(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, l := range libs {
		if !l.Enabled {
			continue
		}
		if _, err := s.EnqueueScan(ctx, l.PlaylistID, o); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// EnqueueStartupScan queues the scan of all libraries that runs once after every server start.
func (s *Service) EnqueueStartupScan(ctx context.Context) error {
	_, _, err := s.scanAllJob.Enqueue(ctx, ScanAllParams{}, jobs.Options{Trigger: models.JobTriggerStartup})
	return err
}

// ScanStates maps playlists with a queued or running scan to "queued" or "running".
func (s *Service) ScanStates(ctx context.Context) (map[models.PlaylistID]string, error) {
	keys, err := s.jobs.ActiveKeys(ctx, TypeScan)
	if err != nil {
		return nil, err
	}
	res := make(map[models.PlaylistID]string, len(keys))
	for k, st := range keys {
		if pid, ok := strings.CutPrefix(k, TypeScan+":"); ok {
			res[models.PlaylistID(pid)] = string(st)
		}
	}
	return res, nil
}
