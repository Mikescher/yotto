package jobs

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"yotto/models"
)

const (
	PoolMaintenance = "maintenance"

	TypeJobsCleanup = "maintenance.jobs_cleanup"

	DefaultJobRetentionDays = 30
	DefaultJobLogLimitMB    = 1024

	// a log without job row may belong to a job that is being created right now
	orphanLogGrace = time.Hour
)

type cleanupParams struct{}

func (s *Service) registerMaintenance() {
	s.RegisterPool(Pool{Name: PoolMaintenance, Label: "Wartung", DefaultParallelism: 1})
	Register(s, Definition[cleanupParams]{
		Type:        TypeJobsCleanup,
		Label:       "Alte Jobs löschen",
		Pool:        PoolMaintenance,
		ManualStart: true,
		Describe: func(ctx context.Context, p cleanupParams) (Meta, error) {
			return Meta{Key: TypeJobsCleanup, Title: "Alte Jobs löschen"}, nil
		},
		Run: s.runCleanup,
	})
	s.DeclareSchedule(TypeJobsCleanup, TypeJobsCleanup, cleanupParams{}, "30 3 * * *", nil)
}

// RetentionDays is the setting models.SettingJobRetentionDays (default 30).
func (s *Service) RetentionDays(ctx context.Context) int {
	v, ok, err := s.db.GetSetting(ctx, models.SettingJobRetentionDays)
	if err != nil || !ok {
		return DefaultJobRetentionDays
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return DefaultJobRetentionDays
	}
	return n
}

// runCleanup deletes finished jobs older than the retention and their log files; events stay.
func (s *Service) runCleanup(ctx context.Context, r *Run, _ cleanupParams) error {
	days := s.RetentionDays(ctx)
	before := s.now().Add(-time.Duration(days) * 24 * time.Hour)
	r.Logf("Lösche beendete Jobs vor %s (%d Tage)", before.Format("2006-01-02 15:04"), days)
	ids, err := s.db.DeleteFinishedJobsBefore(ctx, before)
	if err != nil {
		return err
	}
	removed := 0
	for _, id := range ids {
		err := os.Remove(s.LogPath(id))
		switch {
		case err == nil:
			removed++
		case errors.Is(err, fs.ErrNotExist):
		default:
			r.Warnf("Log von %s nicht gelöscht: %s", id, err)
		}
	}
	r.Logf("%d Jobs und %d Logdateien gelöscht", len(ids), removed)

	rot, err := s.rotateLogs(ctx, r)
	if err != nil {
		return err
	}
	res := strconv.Itoa(len(ids)) + " Jobs gelöscht"
	if rot > 0 {
		res += ", " + strconv.Itoa(rot) + " Logs rotiert"
	}
	r.SetResult(res)
	return nil
}

// LogLimitBytes is the setting models.SettingJobLogLimitMB (default 1 GB) in bytes.
func (s *Service) LogLimitBytes(ctx context.Context) int64 {
	n := int64(DefaultJobLogLimitMB)
	if v, ok, err := s.db.GetSetting(ctx, models.SettingJobLogLimitMB); err == nil && ok {
		if x, err := strconv.ParseInt(v, 10, 64); err == nil && x > 0 {
			n = x
		}
	}
	return n << 20
}

type logFile struct {
	id    models.JobID
	size  int64
	mtime time.Time
}

// rotateLogs deletes log files whose job no longer exists and then, while the log folder is above the limit, the
// oldest logs of finished jobs. The job rows stay; their log reads as empty.
func (s *Service) rotateLogs(ctx context.Context, r *Run) (int, error) {
	entries, err := os.ReadDir(s.conf.LogDir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var files []logFile
	var ids []models.JobID
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasSuffix(name, ".log") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		id := models.JobID(strings.TrimSuffix(name, ".log"))
		files = append(files, logFile{id: id, size: fi.Size(), mtime: fi.ModTime()})
		ids = append(ids, id)
	}
	states, err := s.db.JobStatesOf(ctx, ids)
	if err != nil {
		return 0, err
	}

	removed := 0
	remove := func(f logFile, why string) bool {
		if err := os.Remove(filepath.Join(s.conf.LogDir, string(f.id)+".log")); err != nil && !errors.Is(err, fs.ErrNotExist) {
			r.Warnf("Log %s nicht gelöscht: %s", f.id, err)
			return false
		}
		r.Logf("Log %s gelöscht (%s, %d KB)", f.id, why, f.size>>10)
		removed++
		return true
	}

	var total int64
	var finished []logFile
	cutoff := s.now().Add(-orphanLogGrace)
	for _, f := range files {
		st, ok := states[f.id]
		switch {
		case !ok && f.mtime.Before(cutoff):
			if !remove(f, "Job gelöscht") {
				total += f.size
			}
		case !ok, st == models.JobStateQueued, st == models.JobStateRunning:
			total += f.size
		default:
			total += f.size
			finished = append(finished, f)
		}
	}

	limit := s.LogLimitBytes(ctx)
	r.Logf("Job-Logs: %d MB, Grenze %d MB", total>>20, limit>>20)
	if total <= limit {
		return removed, nil
	}
	slices.SortFunc(finished, func(a, b logFile) int { return a.mtime.Compare(b.mtime) })
	for _, f := range finished {
		if total <= limit {
			break
		}
		if remove(f, "Größenlimit") {
			total -= f.size
		}
	}
	return removed, nil
}
