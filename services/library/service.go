// Package library scans library folders into the videos table.
package library

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/events"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"github.com/rs/zerolog/log"
)

const defaultScanIntervalMinutes = 360

type ScanState string

const (
	ScanStateIdle    ScanState = ""
	ScanStateQueued  ScanState = "queued"
	ScanStateRunning ScanState = "running"
)

// Service owns all library scans. Scan is the synchronous unit of work (the later job type `library.scan`);
// Trigger/Start run it in a single background worker until the job system takes over.
type Service struct {
	db     *db.Database
	events *events.Service

	// serialises scans of the same playlist between the worker and direct Scan calls
	locks sync.Map

	mu     sync.Mutex
	state  map[models.PlaylistID]ScanState
	queue  chan models.PlaylistID
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func New(d *db.Database, ev *events.Service) *Service {
	return &Service{
		db:     d,
		events: ev,
		state:  map[models.PlaylistID]ScanState{},
		queue:  make(chan models.PlaylistID, 1024),
	}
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

// ScanAll scans every playlist with an active library module, one after another.
func (s *Service) ScanAll(ctx context.Context) {
	libs, err := s.db.ListPlaylistLibraries(ctx)
	if err != nil {
		log.Error().Err(err).Msg("Failed to list libraries")
		return
	}
	for _, l := range libs {
		if l.Enabled {
			s.Trigger(l.PlaylistID)
		}
	}
}

// Trigger queues a background scan; a playlist that is already queued is not queued twice.
func (s *Service) Trigger(pid models.PlaylistID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state[pid] == ScanStateQueued {
		return
	}
	select {
	case s.queue <- pid:
		s.state[pid] = ScanStateQueued
	default:
		log.Warn().Str("playlist", string(pid)).Msg("Scan queue full, dropping trigger")
	}
}

func (s *Service) State(pid models.PlaylistID) ScanState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state[pid]
}

func (s *Service) setState(pid models.PlaylistID, st ScanState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st == ScanStateIdle {
		delete(s.state, pid)
	} else {
		s.state[pid] = st
	}
}

// finishRunning clears the running state, unless the playlist was queued again while it was scanned.
func (s *Service) finishRunning(pid models.PlaylistID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state[pid] == ScanStateRunning {
		delete(s.state, pid)
	}
}

// Start runs the background worker: a full scan right away, then every scan interval (setting).
func (s *Service) Start(ctx context.Context) {
	ctx, s.cancel = context.WithCancel(ctx)

	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		s.worker(ctx)
	}()
	go func() {
		defer s.wg.Done()
		s.scheduler(ctx)
	}()
}

func (s *Service) Stop() {
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
}

func (s *Service) worker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case pid := <-s.queue:
			s.setState(pid, ScanStateRunning)
			res, err := s.Scan(ctx, pid, nil)
			s.finishRunning(pid)
			if err != nil {
				if ctx.Err() == nil {
					log.Warn().Err(err).Str("playlist", string(pid)).Msg("Library scan failed")
				}
				continue
			}
			log.Info().
				Str("playlist", res.PlaylistName).
				Int("total", res.Total).
				Int("new", res.New).
				Int("updated", res.Updated).
				Int("missing", res.Missing).
				Int("returned", res.Returned).
				Int("sidecarErrors", res.SidecarErrors).
				Dur("duration", res.Duration).
				Msg("Library scan finished")
		}
	}
}

func (s *Service) scheduler(ctx context.Context) {
	s.ScanAll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.scanInterval(ctx)):
			s.ScanAll(ctx)
		}
	}
}

func (s *Service) scanInterval(ctx context.Context) time.Duration {
	v, ok, err := s.db.GetSetting(ctx, models.SettingLibraryScanInterval)
	if err != nil || !ok {
		return defaultScanIntervalMinutes * time.Minute
	}
	m, err := strconv.Atoi(v)
	if err != nil || m <= 0 {
		return defaultScanIntervalMinutes * time.Minute
	}
	return time.Duration(m) * time.Minute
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
