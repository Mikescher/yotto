package jobs

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strconv"
	"time"

	"yotto/models"
)

const (
	PoolMaintenance = "maintenance"

	TypeJobsCleanup = "maintenance.jobs_cleanup"

	DefaultJobRetentionDays = 30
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
	r.SetResult(strconv.Itoa(len(ids)) + " Jobs gelöscht")
	return nil
}
