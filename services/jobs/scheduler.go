package jobs

import (
	"context"
	"encoding/json"
	"time"

	"yotto"
	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"github.com/robfig/cron/v3"
	"github.com/rs/zerolog/log"
)

// the scheduler re-reads the schedules at least this often
const scheduleMaxSleep = time.Hour

// ParseCron accepts the standard 5-field syntax and descriptors such as @daily or @every 6h.
func ParseCron(expr string) (cron.Schedule, error) {
	sch, err := cron.ParseStandard(expr)
	if err != nil {
		return nil, exerr.Wrap(err, "Ungültiger Cron-Ausdruck: "+err.Error()).WithType(yotto.ErrValidation).Str("cron", expr).Build()
	}
	return sch, nil
}

// DeclareSchedule registers a schedule that Start creates unless it exists; an existing one keeps its cron and state.
func (s *Service) DeclareSchedule(key string, jobType string, params any, defaultCron string, playlistID *models.PlaylistID) {
	if _, err := ParseCron(defaultCron); err != nil {
		panic("jobs: invalid default cron for " + key + ": " + err.Error())
	}
	raw, err := json.Marshal(params)
	if err != nil {
		panic("jobs: invalid params for schedule " + key)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.schedules = append(s.schedules, models.Schedule{Key: key, JobType: jobType, Params: string(raw), Cron: defaultCron, Enabled: true, PlaylistID: playlistID})
}

// PersistSchedules creates the declared schedules that do not exist yet; Start calls it too.
func (s *Service) PersistSchedules(ctx context.Context) error {
	s.mu.Lock()
	list := append([]models.Schedule(nil), s.schedules...)
	s.mu.Unlock()
	for _, sc := range list {
		if err := s.db.EnsureSchedule(ctx, sc); err != nil {
			return exerr.Wrap(err, "failed to create schedule").Str("key", sc.Key).Build()
		}
	}
	return nil
}

type ScheduleInfo struct {
	models.Schedule
	TypeLabel string
}

func (s *Service) Schedules(ctx context.Context) ([]ScheduleInfo, error) {
	list, err := s.db.ListSchedules(ctx)
	if err != nil {
		return nil, err
	}
	res := make([]ScheduleInfo, 0, len(list))
	for _, sc := range list {
		res = append(res, ScheduleInfo{Schedule: sc, TypeLabel: s.TypeLabel(sc.JobType)})
	}
	return res, nil
}

// UpdateSchedule validates and stores cron and enabled flag; the next run is computed from now.
func (s *Service) UpdateSchedule(ctx context.Context, key string, expr string, enabled bool) error {
	sch, err := ParseCron(expr)
	if err != nil {
		return err
	}
	var next *time.Time
	if enabled {
		next = new(sch.Next(s.now()))
	}
	if err := s.db.UpdateScheduleConfig(ctx, key, expr, enabled, next); err != nil {
		return err
	}
	s.wakeScheduler()
	return nil
}

// Schedule returns the schedule with key, nil if there is none.
func (s *Service) Schedule(ctx context.Context, key string) (*models.Schedule, error) {
	return s.db.GetSchedule(ctx, key)
}

// SetSchedule creates or changes a schedule a module owns (e.g. one per playlist). Its run state is kept; a changed
// cron or enabled flag recomputes the next run like UpdateSchedule.
func (s *Service) SetSchedule(ctx context.Context, sc models.Schedule) error {
	sch, err := ParseCron(sc.Cron)
	if err != nil {
		return err
	}
	cur, err := s.db.GetSchedule(ctx, sc.Key)
	if err != nil {
		return err
	}
	if cur != nil && cur.JobType == sc.JobType && cur.Params == sc.Params && cur.Cron == sc.Cron && cur.Enabled == sc.Enabled &&
		equalPlaylist(cur.PlaylistID, sc.PlaylistID) {
		return nil
	}
	var next *time.Time
	if sc.Enabled {
		next = new(sch.Next(s.now()))
	}
	if err := s.db.UpsertSchedule(ctx, sc, next); err != nil {
		return err
	}
	s.wakeScheduler()
	return nil
}

func equalPlaylist(a, b *models.PlaylistID) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func (s *Service) wakeScheduler() {
	select {
	case s.schedWk <- struct{}{}:
	default:
	}
}

func (s *Service) scheduleLoop(ctx context.Context) {
	for {
		next := s.runDue(ctx, s.now())
		wait := scheduleMaxSleep
		if next != nil {
			wait = min(max(next.Sub(s.now()), time.Second), scheduleMaxSleep)
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-s.schedWk:
			t.Stop()
		case <-t.C:
		}
	}
}

// runDue enqueues every enabled schedule whose next run is not after now (a run missed while the server was down
// is made up once) and returns the earliest upcoming run.
func (s *Service) runDue(ctx context.Context, now time.Time) *time.Time {
	list, err := s.db.ListSchedules(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Error().Err(err).Msg("Failed to load schedules")
		}
		return nil
	}

	var earliest *time.Time
	for _, sc := range list {
		if !sc.Enabled {
			continue
		}
		sch, err := ParseCron(sc.Cron)
		if err != nil {
			log.Error().Err(err).Str("schedule", sc.Key).Msg("Invalid cron expression")
			continue
		}

		next := sc.NextRunAt
		switch {
		case next == nil:
			next = new(sch.Next(now))
			if err := s.db.SetScheduleNextRun(ctx, sc.Key, next); err != nil {
				log.Error().Err(err).Str("schedule", sc.Key).Msg("Failed to store next run")
			}
		case !next.After(now):
			next = new(sch.Next(now))
			j, _, err := s.EnqueueByName(ctx, sc.JobType, sc.Params, Options{Trigger: models.JobTriggerSchedule, ScheduleKey: new(sc.Key)})
			if err != nil {
				log.Error().Err(err).Str("schedule", sc.Key).Msg("Failed to enqueue scheduled job")
				if err := s.db.SetScheduleNextRun(ctx, sc.Key, next); err != nil {
					log.Error().Err(err).Str("schedule", sc.Key).Msg("Failed to store next run")
				}
			} else if err := s.db.MarkScheduleRun(ctx, sc.Key, now, next, j.ID); err != nil {
				log.Error().Err(err).Str("schedule", sc.Key).Msg("Failed to mark schedule run")
			}
		}
		if earliest == nil || next.Before(*earliest) {
			earliest = next
		}
	}
	return earliest
}
