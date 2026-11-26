// Package library scans library folders into the videos table.
package library

import (
	"context"
	"strings"
	"sync"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/fsprobe"
	"yotto/services/jobs"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"github.com/rs/zerolog/log"
)

// Service owns all library scans. Scan is the synchronous unit of work; in the background it runs as job type
// `library.scan` (see jobs.go).
type Service struct {
	db     *db.Database
	events *events.Service

	// serialises scans of the same playlist between jobs and direct Scan calls
	locks sync.Map

	jobs       *jobs.Service
	scanJob    *jobs.Type[ScanParams]
	scanAllJob *jobs.Type[ScanAllParams]

	// AfterChanges runs after a scan job found new, changed or returned videos (queues media generation).
	AfterChanges func(ctx context.Context, r *jobs.Run, pid models.PlaylistID) error
	// AfterScan runs after every successful scan job (keeps the playlist order complete).
	AfterScan func(ctx context.Context, r *jobs.Run, pid models.PlaylistID) error

	dirs *fsprobe.Paths
}

func New(d *db.Database, ev *events.Service, j *jobs.Service) *Service {
	s := &Service{db: d, events: ev, jobs: j, dirs: fsprobe.NewPaths(dirProbeTTL, dirProbeWait)}
	s.registerJobs(j)
	return s
}

// Scan scans one playlist now and records the outcome on its library module.
func (s *Service) Scan(ctx context.Context, pid models.PlaylistID, progress ProgressFunc) (*ScanResult, error) {
	lk, _ := s.locks.LoadOrStore(pid, &sync.Mutex{})
	lock := lk.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()

	pl, err := s.db.GetPlaylist(ctx, pid)
	if err != nil {
		return nil, err
	}
	if pl == nil {
		return nil, exerr.New(yotto.ErrEntityNotFound, "playlist not found").Str("playlist", string(pid)).Build()
	}
	lib, err := s.db.GetPlaylistLibrary(ctx, pid)
	if err != nil {
		return nil, err
	}
	if lib == nil || !lib.Enabled {
		return nil, exerr.New(yotto.ErrConfig, "playlist has no active library module").Str("playlist", string(pid)).Build()
	}

	start := time.Now()
	res, scanErr := s.scanLibrary(ctx, *pl, *lib, progress)
	if exerr.IsType(scanErr, yotto.ErrEntityNotFound) {
		return nil, scanErr
	}

	var errText *string
	if scanErr != nil {
		errText = new(errorChainText(scanErr))
		if ctx.Err() == nil && (lib.LastScanError == nil || *lib.LastScanError != *errText) {
			if err := s.events.Write(ctx, events.Entry{
				Type:       models.EventLibraryScanFailed,
				Text:       "Library scan failed: " + *errText,
				PlaylistID: new(string(pid)),
				Details:    map[string]any{"path": lib.Path},
			}); err != nil {
				log.Error().Err(err).Msg("Failed to write scan event")
			}
		}
	}
	if ctx.Err() == nil {
		if err := s.db.SetLibraryScanResult(ctx, pid, start, time.Since(start), errText); err != nil {
			return nil, err
		}
	}
	return res, scanErr
}

// errorChainText joins the messages of all wrapped errors ("library folder not accessible: stat …: no such file").
func errorChainText(err error) string {
	var parts []string
	for curr := exerr.FromError(err); curr != nil; curr = curr.OriginalError {
		if curr.Message != "" && (len(parts) == 0 || parts[len(parts)-1] != curr.Message) {
			parts = append(parts, curr.Message)
		}
	}
	return strings.Join(parts, ": ")
}
