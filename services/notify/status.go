package notify

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"yotto/models"
	"yotto/services/events"
	"yotto/services/jobs"
	"yotto/services/settings"

	"github.com/rs/zerolog/log"
)

// Subject is something whose result is monitored: a job key, an overdue schedule or a module's own task.
type Subject struct {
	// Key is stable across runs, e.g. "job:library.scan:PLY…" or "apisync:PLY…".
	Key   string
	Kind  models.StatusKind
	Label string
	// Channel of the notification; "" = YOTTO.
	Channel    string
	PlaylistID *models.PlaylistID
	JobType    string
	JobID      *models.JobID
}

// Report records the result of a subject (failure nil = ok). Only a change (ok→failing, failing→ok) queues a
// notification; a subject seen for the first time counts as previously ok. The state survives restarts.
func (s *Service) Report(ctx context.Context, subj Subject, failure error) error {
	text := ""
	if failure != nil {
		text = jobs.ErrorText(failure)
		if text == "" {
			text = "Fehler"
		}
	}
	return s.report(ctx, subj, text)
}

// report: errText "" = ok.
func (s *Service) report(ctx context.Context, subj Subject, errText string) error {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	return s.reportLocked(ctx, subj, errText)
}

func (s *Service) reportLocked(ctx context.Context, subj Subject, errText string) error {
	if subj.Kind == "" {
		subj.Kind = models.StatusKindCustom
	}
	ctx = context.WithoutCancel(ctx)
	now := s.now()
	cur, err := s.db.GetStatusState(ctx, subj.Key)
	if err != nil {
		return err
	}
	failing := errText != ""
	st := models.StatusState{
		Key: subj.Key, Kind: subj.Kind, Label: subj.Label, PlaylistID: subj.PlaylistID, JobType: subj.JobType,
		Failing: failing, Since: now, LastAt: now, LastJobID: subj.JobID,
	}
	if failing {
		st.Error = &errText
	}
	changed := (cur == nil && failing) || (cur != nil && cur.Failing != failing)
	if cur != nil && !changed {
		st.Since = cur.Since
	}
	if err := s.db.SaveStatusState(ctx, st); err != nil {
		return err
	}
	if !changed {
		return nil
	}
	if failing {
		return s.notifyFailure(ctx, subj, st)
	}
	return s.notifyRecovery(ctx, subj, *cur, now)
}

func (s *Service) notifyFailure(ctx context.Context, subj Subject, st models.StatusState) error {
	title := "Fehler: " + subj.Label
	if subj.Kind == models.StatusKindOverdue {
		title = "Überfällig: " + subj.Label
	}
	// jobs write their own "job failed" event
	if subj.Kind != models.StatusKindJob {
		if err := s.events.Write(ctx, events.Entry{
			Type:       models.EventStatusFailed,
			Text:       title + ": " + *st.Error,
			PlaylistID: playlistStr(subj.PlaylistID),
			Details:    map[string]any{"key": subj.Key, "kind": subj.Kind, "label": subj.Label, "error": *st.Error},
		}); err != nil {
			return err
		}
	}
	_, err := s.Send(ctx, Notification{
		Channel:    channelOf(subj),
		Title:      title,
		Content:    *st.Error,
		Key:        transitionKey(subj.Key, true, st.Since),
		PlaylistID: subj.PlaylistID,
	}, jobs.Options{Trigger: models.JobTriggerSystem})
	return err
}

func (s *Service) notifyRecovery(ctx context.Context, subj Subject, prev models.StatusState, now time.Time) error {
	title := "Wieder ok: " + subj.Label
	content := "Fehlerhaft seit " + prev.Since.Local().Format("02.01.2006 15:04") + " (" + duration(now.Sub(prev.Since)) + ")"
	if prev.Error != nil {
		content += ", zuletzt: " + *prev.Error
	}
	if err := s.events.Write(ctx, events.Entry{
		Type:       models.EventStatusRecovered,
		Text:       title,
		PlaylistID: playlistStr(subj.PlaylistID),
		Details:    map[string]any{"key": subj.Key, "kind": subj.Kind, "label": subj.Label, "failingSince": prev.Since, "error": prev.Error},
	}); err != nil {
		return err
	}
	_, err := s.Send(ctx, Notification{
		Channel:    channelOf(subj),
		Title:      title,
		Content:    content,
		Key:        transitionKey(subj.Key, false, now),
		PlaylistID: subj.PlaylistID,
	}, jobs.Options{Trigger: models.JobTriggerSystem})
	return err
}

func transitionKey(key string, failing bool, since time.Time) string {
	return "status|" + key + "|" + strconv.FormatBool(failing) + "|" + strconv.FormatInt(since.UnixMilli(), 10)
}

func channelOf(subj Subject) string {
	if subj.Channel != "" {
		return subj.Channel
	}
	return ChannelYotto
}

func playlistStr(p *models.PlaylistID) *string {
	if p == nil {
		return nil
	}
	return new(string(*p))
}

// duration is "3 d 4 h", "5 h 12 min" or "7 min".
func duration(d time.Duration) string {
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	mins := int(d.Minutes()) % 60
	switch {
	case days > 0:
		return fmt.Sprintf("%d d %d h", days, hours)
	case hours > 0:
		return fmt.Sprintf("%d h %d min", hours, mins)
	default:
		return fmt.Sprintf("%d min", mins)
	}
}

// jobFinished is the job queue's finish hook: results of types with ReportStatus are tracked per job key, and a
// success ends the overdue state of the schedules it counts for.
func (s *Service) jobFinished(ctx context.Context, f jobs.Finished) {
	j := f.Job
	if f.ReportStatus && j.Type != TypeSend {
		key := j.Type
		if j.Key != nil {
			key = *j.Key
		}
		label := f.Label
		if j.Title != "" && j.Title != f.Label {
			label += " " + j.Title
		}
		errText := ""
		if j.State == models.JobStateFailed {
			errText = "Fehler"
			if j.Error != nil && *j.Error != "" {
				errText = *j.Error
			}
		}
		subj := Subject{Key: "job:" + key, Kind: models.StatusKindJob, Label: label, PlaylistID: j.PlaylistID, JobType: j.Type, JobID: &j.ID}
		if err := s.report(ctx, subj, errText); err != nil {
			log.Error().Err(err).Str("job", string(j.ID)).Msg("Failed to record job status")
		}
	}
	for _, key := range f.Schedules {
		if err := s.resolveOverdue(ctx, key); err != nil {
			log.Error().Err(err).Str("schedule", key).Msg("Failed to clear overdue state")
		}
	}
}

// OverdueKey is the status key of a schedule's overdue state.
func OverdueKey(scheduleKey string) string {
	return "overdue:" + scheduleKey
}

func (s *Service) resolveOverdue(ctx context.Context, scheduleKey string) error {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	cur, err := s.db.GetStatusState(ctx, OverdueKey(scheduleKey))
	if err != nil || cur == nil || !cur.Failing {
		return err
	}
	return s.reportLocked(ctx, Subject{Key: cur.Key, Kind: cur.Kind, Label: cur.Label, PlaylistID: cur.PlaylistID, JobType: cur.JobType}, "")
}

// overdueGrace leaves the scheduler time to queue and start the due run.
const overdueGrace = 15 * time.Minute

// Overdue reports the deadline after which sc counts as overdue: n scheduled runs after the last success (or after
// the schedule was created) plus a grace period. A later change of cron or enabled flag restarts the count, so a
// re-enabled schedule gets its full n runs.
func Overdue(sc models.Schedule, n int, now time.Time) (bool, time.Time, error) {
	sch, err := jobs.ParseCron(sc.Cron)
	if err != nil {
		return false, time.Time{}, err
	}
	// the scheduler evaluates cron in local time
	t := overdueBase(sc).Local()
	for range max(n, 1) {
		t = sch.Next(t)
		if t.IsZero() {
			return false, t, nil
		}
	}
	deadline := t.Add(overdueGrace)
	return now.After(deadline), deadline, nil
}

func overdueBase(sc models.Schedule) time.Time {
	t := sc.CreatedAt
	if sc.LastSuccessAt != nil && sc.LastSuccessAt.After(t) {
		t = *sc.LastSuccessAt
	}
	if sc.UpdatedAt.After(t) {
		t = sc.UpdatedAt
	}
	return t
}

func (s *Service) overdueIntervals(ctx context.Context) int {
	v, _, err := s.db.GetSetting(ctx, models.SettingNotifyOverdueIntervals)
	if n, perr := strconv.Atoi(strings.TrimSpace(v)); err == nil && perr == nil && n > 0 {
		return n
	}
	return DefaultOverdueIntervals
}

// CheckOverdue compares every schedule with its deadline and reports the change into or out of the overdue state.
// A schedule whose job is queued or running is not overdue yet; disabled or removed schedules lose the state silently.
func (s *Service) CheckOverdue(ctx context.Context) error {
	n := s.overdueIntervals(ctx)
	now := s.now()
	scheds, err := s.jobs.Schedules(ctx)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, sc := range scheds {
		known[OverdueKey(sc.Key)] = true
		if err := s.checkSchedule(ctx, sc, n, now); err != nil {
			return err
		}
	}
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	states, err := s.db.ListStatusStates(ctx, false)
	if err != nil {
		return err
	}
	for _, st := range states {
		if st.Kind == models.StatusKindOverdue && !known[st.Key] {
			if err := s.db.DeleteStatusState(ctx, st.Key); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkSchedule re-reads the schedule under the status lock: a job finishing meanwhile has either set the last
// success already, or is still active and resolves the state after this check.
func (s *Service) checkSchedule(ctx context.Context, info jobs.ScheduleInfo, n int, now time.Time) error {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	key := OverdueKey(info.Key)
	fresh, err := s.db.GetSchedule(ctx, info.Key)
	if err != nil || fresh == nil {
		return err
	}
	sc := jobs.ScheduleInfo{Schedule: *fresh, TypeLabel: info.TypeLabel}
	cur, err := s.db.GetStatusState(ctx, key)
	if err != nil {
		return err
	}
	if !sc.Enabled {
		if cur != nil {
			return s.db.DeleteStatusState(ctx, key)
		}
		return nil
	}
	overdue, _, err := Overdue(sc.Schedule, n, now)
	if err != nil {
		return nil
	}
	if overdue {
		active, err := s.db.HasActiveJob(ctx, sc.JobType, sc.Params)
		if err != nil {
			return err
		}
		if active || (cur != nil && cur.Failing) {
			return nil
		}
	} else if cur == nil || !cur.Failing {
		return nil
	}
	label, err := s.scheduleLabel(ctx, sc)
	if err != nil {
		return err
	}
	subj := Subject{Key: key, Kind: models.StatusKindOverdue, Label: label, PlaylistID: sc.PlaylistID, JobType: sc.JobType}
	text := ""
	if overdue {
		text = overdueText(sc.Schedule, n)
	}
	return s.reportLocked(ctx, subj, text)
}

func (s *Service) scheduleLabel(ctx context.Context, sc jobs.ScheduleInfo) (string, error) {
	label := sc.TypeLabel
	if sc.PlaylistID != nil {
		pl, err := s.db.GetPlaylist(ctx, *sc.PlaylistID)
		if err != nil {
			return "", err
		}
		if pl != nil {
			label += " " + pl.FullName()
		}
	}
	return label, nil
}

func overdueText(sc models.Schedule, n int) string {
	runs := strconv.Itoa(n) + " Läufe"
	if n == 1 {
		runs = "1 Lauf"
	}
	base := overdueBase(sc)
	switch {
	case sc.LastSuccessAt != nil && base.Equal(*sc.LastSuccessAt):
		return "Kein Erfolg seit " + base.Local().Format("02.01.2006 15:04") + " (" + runs + " verpasst, Zeitplan " + sc.Cron + ")"
	case base.Equal(sc.CreatedAt):
		return "Noch kein Erfolg seit Anlage des Zeitplans am " + base.Local().Format("02.01.2006 15:04") + " (" + runs + ", Zeitplan " + sc.Cron + ")"
	}
	return "Kein Erfolg seit der Änderung des Zeitplans am " + base.Local().Format("02.01.2006 15:04") + " (" + runs + ", Zeitplan " + sc.Cron + ")"
}

// Start runs the overdue check periodically until ctx ends.
func (s *Service) Start(ctx context.Context) {
	go func() {
		wait := s.conf.StartDelay
		for {
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			if err := s.CheckOverdue(ctx); err != nil && ctx.Err() == nil {
				log.Error().Err(err).Msg("Overdue check failed")
			}
			wait = s.conf.CheckInterval
		}
	}()
}

// FailingStates lists the subjects that are currently failing, newest first.
func (s *Service) FailingStates(ctx context.Context) ([]models.StatusState, error) {
	return s.db.ListStatusStates(ctx, true)
}

// RegisterSettings adds the notification settings.
func (s *Service) RegisterSettings(reg *settings.Service, section string) {
	reg.Register(settings.Field{
		Key: models.SettingNotifyConnection, Section: section, Label: "SCN-Verbindung", Kind: settings.KindSelect,
		Hint: "Fehler, Wiederherstellung und Überfälligkeit gehen an den Kanal YOTTO; ohne Verbindung wird nichts gesendet.",
		LoadOptions: func(ctx context.Context) ([]settings.Option, error) {
			list, err := s.conns.ListByType(ctx, models.ConnectionTypeSCN)
			if err != nil {
				return nil, err
			}
			res := []settings.Option{{Value: "", Label: "(keine)"}}
			for _, c := range list {
				res = append(res, settings.Option{Value: string(c.ID), Label: c.Name})
			}
			return res, nil
		},
	})
	reg.Register(settings.Field{
		Key: models.SettingNotifyOverdueIntervals, Section: section, Label: "Überfällig nach", Kind: settings.KindInt,
		Default: strconv.Itoa(DefaultOverdueIntervals), Min: 1, Max: 100, Unit: "Intervallen ohne Erfolg",
		Hint: "Ein Zeitplan ohne Erfolg seit so vielen Läufen gilt als überfällig: Status rot und eine Benachrichtigung, beim nächsten Erfolg Entwarnung.",
	})
}
