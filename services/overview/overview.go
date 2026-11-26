// Package overview gathers the admin overview: key figures, problems, system info and the health matrix
// (playlists × modules), to which every playlist module contributes one column.
package overview

import (
	"context"
	"sync"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/fsprobe"
	"yotto/services/jobs"
)

type CellState string

const (
	CellOK      CellState = "ok"
	CellWarn    CellState = "warn"
	CellBad     CellState = "bad"
	CellOff     CellState = "off"
	CellRunning CellState = "run"
)

// Cell is the state of one module for one playlist.
type Cell struct {
	State CellState
	// Text is a short German status ("Scan", "Fehler", "Ordner fehlt"); At is appended as relative time.
	Text  string
	At    *time.Time
	Title string
	Href  string
}

type Problem struct {
	State CellState
	// Kind is the German chip label ("Scan", "Ordner fehlt", "Job").
	Kind       string
	PlaylistID *models.PlaylistID
	Title      string
	Detail     string
	At         *time.Time
	Href       string
}

// Module is one column of the health matrix. Cells and Problems are called once per overview for all playlists.
type Module struct {
	Key   string
	Label string
	// Cells returns the state per playlist; playlists without an entry show as "off".
	Cells func(ctx context.Context) (map[models.PlaylistID]Cell, error)
	// Problems lists current problems of the module (optional).
	Problems func(ctx context.Context) ([]Problem, error)
	// JobTypes whose failures the module reports through Problems; they are left out of the failed-jobs list.
	JobTypes []string
}

type Service struct {
	db      *db.Database
	jobs    *jobs.Service
	conf    yotto.Config
	started time.Time

	mu      sync.Mutex
	modules []Module
	sources []ProblemSource
	tools   *toolCache

	extraTools []extraTool

	disks     *fsprobe.Cached[[]Disk]
	cacheDisk *fsprobe.Cached[Disk]
	jobLogs   *fsprobe.Cached[LogFolder]
}

func New(d *db.Database, j *jobs.Service, conf yotto.Config) *Service {
	s := &Service{db: d, jobs: j, conf: conf, started: time.Now(), tools: newToolCache(conf.DataDir)}
	s.disks = fsprobe.NewCached(func() []Disk {
		return []Disk{
			diskInfo("Daten", conf.DataDir, false),
			diskInfo("Cache", conf.CacheDir, false),
			diskInfo("Temp", conf.TmpDir(), true),
		}
	}, diskProbeTTL, diskProbeWait)
	s.cacheDisk = fsprobe.NewCached(func() Disk { return diskInfo("Cache", conf.CacheDir, false) }, diskProbeTTL, diskProbeWait)
	s.jobLogs = fsprobe.NewCached(func() LogFolder { return logFolder(conf.JobLogDir()) }, diskProbeTTL, diskProbeWait)
	return s
}

// RegisterModule appends a column to the health matrix (in registration order).
func (s *Service) RegisterModule(m Module) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.modules = append(s.modules, m)
}

func (s *Service) Modules() []Module {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Module(nil), s.modules...)
}

func (s *Service) StartedAt() time.Time {
	return s.started
}

type MatrixRow struct {
	Playlist models.Playlist
	Cells    []Cell
}

type Matrix struct {
	Modules []Module
	Rows    []MatrixRow
}

// Health builds the matrix and collects the problems of all modules.
func (s *Service) Health(ctx context.Context) (Matrix, []Problem, error) {
	mods := s.Modules()
	pls, err := s.db.ListPlaylists(ctx)
	if err != nil {
		return Matrix{}, nil, err
	}

	cols := make([]map[models.PlaylistID]Cell, len(mods))
	var problems []Problem
	for i, m := range mods {
		if m.Cells != nil {
			if cols[i], err = m.Cells(ctx); err != nil {
				return Matrix{}, nil, err
			}
		}
		if m.Problems != nil {
			p, err := m.Problems(ctx)
			if err != nil {
				return Matrix{}, nil, err
			}
			problems = append(problems, p...)
		}
	}

	sp, err := s.applyStatus(ctx, mods, cols)
	if err != nil {
		return Matrix{}, nil, err
	}
	problems = append(problems, sp...)
	s.mu.Lock()
	sources := append([]ProblemSource(nil), s.sources...)
	s.mu.Unlock()
	for _, src := range sources {
		p, err := src(ctx)
		if err != nil {
			return Matrix{}, nil, err
		}
		problems = append(problems, p...)
	}

	mx := Matrix{Modules: mods}
	for _, p := range pls {
		row := MatrixRow{Playlist: p, Cells: make([]Cell, len(mods))}
		for i := range mods {
			c, ok := cols[i][p.ID]
			if !ok {
				c = Cell{State: CellOff}
			}
			row.Cells[i] = c
		}
		mx.Rows = append(mx.Rows, row)
	}
	return mx, problems, nil
}

// OwnedJobTypes are the job types whose failures modules or the status tracker report.
func (s *Service) OwnedJobTypes() []string {
	res := s.statusTypes()
	for _, m := range s.Modules() {
		res = append(res, m.JobTypes...)
	}
	return res
}
