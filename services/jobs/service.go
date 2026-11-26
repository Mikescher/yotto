// Package jobs is the persistent job queue: registered job types run in worker pools with per-pool parallelism,
// deduplicated by key, ordered by priority; a cron scheduler enqueues jobs, every run has a log file and live updates.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"runtime/debug"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/live"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"github.com/rs/zerolog/log"
)

// Default priorities by trigger: requests from the UI overtake scheduled work.
const (
	PriorityManual   = 20
	PrioritySystem   = 10
	PriorityStartup  = 0
	PrioritySchedule = 0
)

// Live message kinds published on the broker.
const (
	LiveJob     = "job"
	LiveJobLog  = "job.log"
	LiveSummary = "jobs.summary"
)

const (
	reasonCancelled = "Abgebrochen"
	reasonShutdown  = "Server beendet"
	reasonRestart   = "Server neu gestartet"
	reasonUnknown   = "Unbekannter Job-Typ"
)

// stopTimeout bounds how long Stop waits for running jobs after cancelling them.
const stopTimeout = 4 * time.Second

type Config struct {
	// LogDir holds one <job id>.log per job.
	LogDir string
	// DryRun reports the effective global dry-run flag (setting or forced by the config).
	DryRun func(ctx context.Context) (bool, error)
}

// Pool is a group of job types sharing one parallelism limit (setting models.SettingJobParallelism(Name)).
type Pool struct {
	Name               string
	Label              string
	DefaultParallelism int
}

// Meta describes a job derived from its params.
type Meta struct {
	// Key deduplicates: while a job with this key is queued, enqueueing another returns the queued one;
	// jobs with the same key never run at the same time. Empty = no dedupe.
	Key        string
	Title      string
	PlaylistID *models.PlaylistID
	VideoID    *models.VideoID
}

// Definition registers a job type with JSON-serialisable params P.
type Definition[P any] struct {
	// Type is the stable name stored in the DB, e.g. "library.scan".
	Type string
	// Label is the German name shown in the UI.
	Label string
	Pool  string
	// Describe derives key, title and references; it runs on every enqueue.
	Describe func(ctx context.Context, p P) (Meta, error)
	Run      func(ctx context.Context, r *Run, p P) error
	// OwnFailureEvents: Run writes its own failure events, the queue writes no "job failed" event.
	OwnFailureEvents bool
	// ManualStart offers the type in the "start job" menu of the jobs page (with zero params).
	ManualStart bool
	// ReportStatus passes ok/failed results to the finish hook, which notifies on a change per job key.
	ReportStatus bool
	// Merge combines the params of a queued job with those of a new enqueue with the same key (instead of dropping
	// the new ones); changed = false leaves the queued job as it is.
	Merge func(queued, incoming P) (merged P, changed bool)
}

// Finished is passed to the finish hook after a job ended as ok, failed or skipped (not after cancellation).
type Finished struct {
	Job   models.Job
	Label string
	// ReportStatus: the type reports its results and this run has one (ok or failed, not skipped)
	ReportStatus bool
	// Schedules whose last success this run set (ok or skipped).
	Schedules []string
}

type typeEntry struct {
	name             string
	label            string
	pool             string
	ownFailureEvents bool
	manualStart      bool
	reportStatus     bool
	decode           func(raw string) (any, error)
	describe         func(ctx context.Context, p any) (Meta, error)
	merge            func(queued string, p any) (any, bool, error)
	run              func(ctx context.Context, r *Run, p any) error
	zero             func() any
}

type pool struct {
	Pool
	limit   int
	running int
	types   []string
}

type runningJob struct {
	job    models.Job
	cancel context.CancelFunc
	reason string
	run    *Run
}

type Summary struct {
	Running int64 `json:"running"`
	Queued  int64 `json:"queued"`
}

type Service struct {
	db     *db.Database
	events *events.Service
	live   *live.Broker
	conf   Config
	now    func() time.Time

	mu          sync.Mutex
	types       map[string]*typeEntry
	pools       map[string]*pool
	schedules   []models.Schedule
	running     map[models.JobID]*runningJob
	runningKeys map[string]int
	started     bool
	stopped     bool

	root     context.Context
	cancel   context.CancelFunc
	loops    sync.WaitGroup
	jobs     sync.WaitGroup
	wake     chan struct{}
	schedWk  chan struct{}
	sumWake  chan struct{}
	summary  atomic.Pointer[Summary]
	logLimit int64

	onFinish func(ctx context.Context, f Finished)
}

func New(d *db.Database, ev *events.Service, lb *live.Broker, conf Config) *Service {
	s := &Service{
		db:          d,
		events:      ev,
		live:        lb,
		conf:        conf,
		now:         time.Now,
		types:       map[string]*typeEntry{},
		pools:       map[string]*pool{},
		running:     map[models.JobID]*runningJob{},
		runningKeys: map[string]int{},
		wake:        make(chan struct{}, 1),
		schedWk:     make(chan struct{}, 1),
		sumWake:     make(chan struct{}, 1),
		logLimit:    defaultLogLimit,
	}
	s.summary.Store(&Summary{})
	s.registerMaintenance()
	return s
}

func (s *Service) RegisterPool(p Pool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.DefaultParallelism < 1 {
		p.DefaultParallelism = 1
	}
	if ex, ok := s.pools[p.Name]; ok {
		ex.Pool = p
		return
	}
	s.pools[p.Name] = &pool{Pool: p, limit: p.DefaultParallelism}
}

// SetFinishHook installs fn, called synchronously at the end of every ok or failed job. Set it before Start.
func (s *Service) SetFinishHook(fn func(ctx context.Context, f Finished)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onFinish = fn
}

// Type is the typed handle of a registered job type.
type Type[P any] struct {
	svc  *Service
	name string
}

// Register adds a job type; its pool must be registered first. Register before Start.
func Register[P any](s *Service, d Definition[P]) *Type[P] {
	te := &typeEntry{
		name:             d.Type,
		label:            d.Label,
		pool:             d.Pool,
		ownFailureEvents: d.OwnFailureEvents,
		manualStart:      d.ManualStart,
		reportStatus:     d.ReportStatus,
		decode: func(raw string) (any, error) {
			var p P
			if raw != "" {
				if err := json.Unmarshal([]byte(raw), &p); err != nil {
					return nil, exerr.Wrap(err, "invalid job params").WithType(yotto.ErrInternal).Str("type", d.Type).Build()
				}
			}
			return p, nil
		},
		describe: func(ctx context.Context, p any) (Meta, error) { return d.Describe(ctx, p.(P)) },
		run:      func(ctx context.Context, r *Run, p any) error { return d.Run(ctx, r, p.(P)) },
		zero:     func() any { var p P; return p },
	}
	if d.Merge != nil {
		te.merge = func(queued string, p any) (any, bool, error) {
			q, err := te.decode(queued)
			if err != nil {
				return nil, false, err
			}
			m, changed := d.Merge(q.(P), p.(P))
			return m, changed, nil
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	pl, ok := s.pools[d.Pool]
	if !ok {
		panic("jobs: pool " + d.Pool + " of type " + d.Type + " is not registered")
	}
	if _, dup := s.types[d.Type]; dup {
		panic("jobs: type " + d.Type + " registered twice")
	}
	s.types[d.Type] = te
	pl.types = append(pl.types, d.Type)
	return &Type[P]{svc: s, name: d.Type}
}

type Options struct {
	// Trigger defaults to manual, or to the parent's trigger.
	Trigger models.JobTrigger
	// Priority overrides the default of the trigger.
	Priority  *int
	AccountID *models.AccountID
	// Parent makes the job a child of a running job.
	Parent      *Run
	RetryOf     *models.JobID
	ScheduleKey *string
}

// Enqueue queues a job, or returns the queued job with the same key (created = false).
func (t *Type[P]) Enqueue(ctx context.Context, p P, o Options) (models.Job, bool, error) {
	te, err := t.svc.typeEntry(t.name)
	if err != nil {
		return models.Job{}, false, err
	}
	return t.svc.enqueue(ctx, te, p, o)
}

func (s *Service) typeEntry(name string) (*typeEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	te, ok := s.types[name]
	if !ok {
		return nil, exerr.New(yotto.ErrInternal, "unknown job type").Str("type", name).Build()
	}
	return te, nil
}

func defaultPriority(t models.JobTrigger) int {
	switch t {
	case models.JobTriggerManual:
		return PriorityManual
	case models.JobTriggerSystem:
		return PrioritySystem
	case models.JobTriggerStartup:
		return PriorityStartup
	default:
		return PrioritySchedule
	}
}

func (s *Service) enqueue(ctx context.Context, te *typeEntry, p any, o Options) (models.Job, bool, error) {
	meta, err := te.describe(ctx, p)
	if err != nil {
		return models.Job{}, false, exerr.Wrap(err, "failed to describe job").Str("type", te.name).Build()
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return models.Job{}, false, exerr.Wrap(err, "failed to marshal job params").WithType(yotto.ErrInternal).Str("type", te.name).Build()
	}

	trigger := o.Trigger
	if o.Parent != nil {
		if trigger == "" {
			trigger = o.Parent.job.Trigger
		}
		if o.AccountID == nil {
			o.AccountID = o.Parent.job.AccountID
		}
	}
	if trigger == "" {
		trigger = models.JobTriggerManual
	}
	prio := defaultPriority(trigger)
	if o.Priority != nil {
		prio = *o.Priority
	}

	j := models.Job{
		ID:          models.NewJobID(),
		Type:        te.name,
		Priority:    prio,
		Trigger:     trigger,
		Title:       meta.Title,
		Params:      string(raw),
		PlaylistID:  meta.PlaylistID,
		VideoID:     meta.VideoID,
		AccountID:   o.AccountID,
		RetryOf:     o.RetryOf,
		ScheduleKey: o.ScheduleKey,
		CreatedAt:   s.now(),
	}
	if meta.Key != "" {
		j.Key = new(meta.Key)
	}
	if j.Title == "" {
		j.Title = te.label
	}
	if o.Parent != nil {
		j.ParentID = new(o.Parent.job.ID)
	}

	merged := false
	if te.merge != nil && meta.Key != "" {
		if merged, err = s.mergeQueued(ctx, te, meta.Key, p); err != nil {
			return models.Job{}, false, err
		}
	}

	res, created, err := s.db.EnqueueJob(ctx, j)
	if err != nil {
		return models.Job{}, false, exerr.Wrap(err, "failed to enqueue job").Str("type", te.name).Build()
	}
	if created || merged {
		s.publishJob(res)
		s.touchSummary()
	}
	s.wakeDispatcher()
	return res, created, nil
}

// mergeQueued folds p into the queued job with this key; false if there is none, nothing changed or it started
// meanwhile (then the caller enqueues p as a new job).
func (s *Service) mergeQueued(ctx context.Context, te *typeEntry, key string, p any) (bool, error) {
	ex, err := s.db.QueuedJobByKey(ctx, key)
	if err != nil || ex == nil {
		return false, err
	}
	m, changed, err := te.merge(ex.Params, p)
	if err != nil || !changed {
		return false, err
	}
	meta, err := te.describe(ctx, m)
	if err != nil {
		return false, exerr.Wrap(err, "failed to describe job").Str("type", te.name).Build()
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return false, exerr.Wrap(err, "failed to marshal job params").WithType(yotto.ErrInternal).Str("type", te.name).Build()
	}
	title := meta.Title
	if title == "" {
		title = te.label
	}
	ok, err := s.db.UpdateQueuedJob(ctx, ex.ID, string(raw), title)
	if err != nil {
		return false, exerr.Wrap(err, "failed to merge queued job").Str("type", te.name).Build()
	}
	return ok, nil
}

// EnqueueByName queues a job of a type known only by name, e.g. from a schedule; rawParams is JSON ("" = zero params).
func (s *Service) EnqueueByName(ctx context.Context, typ string, rawParams string, o Options) (models.Job, bool, error) {
	te, err := s.typeEntry(typ)
	if err != nil {
		return models.Job{}, false, err
	}
	p, err := te.decode(rawParams)
	if err != nil {
		return models.Job{}, false, err
	}
	return s.enqueue(ctx, te, p, o)
}

// Start recovers jobs of a previous process, persists the declared schedules and starts dispatcher and scheduler.
func (s *Service) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return nil
	}
	s.started = true
	s.root, s.cancel = context.WithCancel(context.WithoutCancel(ctx))
	s.mu.Unlock()

	if err := s.recover(ctx); err != nil {
		return err
	}
	if err := s.loadParallelism(ctx); err != nil {
		return err
	}
	if err := s.PersistSchedules(ctx); err != nil {
		return err
	}
	s.refreshSummary(ctx)

	s.loops.Add(3)
	go func() {
		defer s.loops.Done()
		s.dispatchLoop(s.root)
	}()
	go func() {
		defer s.loops.Done()
		s.scheduleLoop(s.root)
	}()
	go func() {
		defer s.loops.Done()
		s.summaryLoop(s.root)
	}()
	return nil
}

func (s *Service) recover(ctx context.Context) error {
	n, err := s.db.CancelRunningJobs(ctx, reasonRestart, s.now())
	if err != nil {
		return exerr.Wrap(err, "failed to recover running jobs").Build()
	}
	if n > 0 {
		log.Warn().Int64("count", n).Msg("Marked jobs of the previous run as cancelled")
	}

	s.mu.Lock()
	known := make([]string, 0, len(s.types))
	for name := range s.types {
		known = append(known, name)
	}
	s.mu.Unlock()
	queued, err := s.db.ListJobs(ctx, db.JobFilter{States: []models.JobState{models.JobStateQueued}, Limit: 100000})
	if err != nil {
		return err
	}
	for _, j := range queued {
		if !contains(known, j.Type) {
			if _, err := s.db.CancelQueuedJob(ctx, j.ID, reasonUnknown, s.now()); err != nil {
				return err
			}
		}
	}
	return nil
}

// Stop cancels running jobs (they end as cancelled) and waits a bounded time for them; queued jobs stay queued.
func (s *Service) Stop() {
	s.mu.Lock()
	if !s.started || s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	for _, rj := range s.running {
		rj.reason = reasonShutdown
	}
	s.mu.Unlock()

	s.cancel()
	s.loops.Wait()

	done := make(chan struct{})
	go func() {
		s.jobs.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(stopTimeout):
		log.Warn().Msg("Jobs did not stop in time")
	}
}

func (s *Service) wakeDispatcher() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) dispatchLoop(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		s.dispatch(ctx)
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-t.C:
		}
	}
}

// dispatch starts queued jobs while their pools have free slots.
func (s *Service) dispatch(ctx context.Context) {
	s.mu.Lock()
	names := make([]string, 0, len(s.pools))
	for n := range s.pools {
		names = append(names, n)
	}
	s.mu.Unlock()
	sort.Strings(names)

	for _, n := range names {
		if ctx.Err() != nil {
			return
		}
		s.dispatchPool(ctx, n)
	}
}

func (s *Service) dispatchPool(ctx context.Context, name string) {
	s.mu.Lock()
	p := s.pools[name]
	free := p.limit - p.running
	types := append([]string(nil), p.types...)
	blocked := len(s.runningKeys)
	s.mu.Unlock()
	if free <= 0 || len(types) == 0 {
		return
	}

	cands, err := s.db.NextQueuedJobs(ctx, types, free+blocked)
	if err != nil {
		if ctx.Err() == nil {
			log.Error().Err(err).Str("pool", name).Msg("Failed to query queued jobs")
		}
		return
	}
	for _, j := range cands {
		if ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		if s.stopped || p.running >= p.limit {
			s.mu.Unlock()
			return
		}
		if j.Key != nil && s.runningKeys[*j.Key] > 0 {
			s.mu.Unlock()
			continue
		}
		te := s.types[j.Type]
		// Reserve the slot before the DB round trip, so a concurrent dispatch cannot overfill the pool. The job is
		// registered as running before the claim: once the DB says "running", Cancel must find it here.
		p.running++
		if j.Key != nil {
			s.runningKeys[*j.Key]++
		}
		jctx, cancel := context.WithCancel(s.root)
		rj := &runningJob{job: j, cancel: cancel}
		if s.stopped {
			rj.reason = reasonShutdown
		}
		s.running[j.ID] = rj
		s.mu.Unlock()

		now := s.now()
		ok, err := s.db.ClaimJob(ctx, j.ID, now)
		if err != nil || !ok {
			if err != nil && ctx.Err() == nil {
				log.Error().Err(err).Str("job", string(j.ID)).Msg("Failed to claim job")
			}
			s.mu.Lock()
			delete(s.running, j.ID)
			s.mu.Unlock()
			cancel()
			s.release(p, j)
			continue
		}
		if te.merge != nil {
			// params may have been merged after NextQueuedJobs read them; after the claim they are final
			if fresh, err := s.db.GetJob(ctx, j.ID); err == nil && fresh != nil {
				rj.job.Params, rj.job.Title = fresh.Params, fresh.Title
			}
		}
		rj.job.State = models.JobStateRunning
		rj.job.StartedAt = &now
		rj.job.Progress, rj.job.ProgressText = nil, nil
		s.startJob(jctx, rj, te, p)
	}
}

func (s *Service) release(p *pool, j models.Job) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p.running--
	if j.Key != nil {
		s.runningKeys[*j.Key]--
		if s.runningKeys[*j.Key] <= 0 {
			delete(s.runningKeys, *j.Key)
		}
	}
}

func (s *Service) startJob(jctx context.Context, rj *runningJob, te *typeEntry, p *pool) {
	j := rj.job
	s.jobs.Add(1)
	go func() {
		defer s.jobs.Done()
		defer rj.cancel()
		s.execute(jctx, rj, te)

		s.mu.Lock()
		delete(s.running, j.ID)
		s.mu.Unlock()
		s.release(p, j)
		s.wakeDispatcher()
	}()
}

// skipError ends a job as cancelled with a reason instead of as failed.
type skipError struct{ reason string }

func (e *skipError) Error() string { return e.reason }

// Skip returned from Run ends the job as cancelled ("abgebrochen") with reason, without a failure event.
func Skip(reason string) error {
	return &skipError{reason: reason}
}

// IsSkip reports whether err was made by Skip.
func IsSkip(err error) bool {
	var skip *skipError
	return errors.As(err, &skip)
}

func (s *Service) execute(ctx context.Context, rj *runningJob, te *typeEntry) {
	j := rj.job
	r := newRun(s, j)
	rj.run = r
	r.open()
	r.Logf("Job #%d %s gestartet (%s)", j.Num, te.label, j.Trigger.Description())
	s.publishJob(j)
	s.touchSummary()

	stopTicker := r.startTicker()

	ctx = events.WithJob(ctx, string(j.ID), j.AccountID)

	var runErr error
	p, err := te.decode(j.Params)
	switch {
	case err != nil:
		runErr = err
	case ctx.Err() != nil:
		// cancelled between registration and claim
		runErr = ctx.Err()
	default:
		runErr = safeRun(func() error { return te.run(ctx, r, p) })
	}
	stopTicker()

	ectx, ecancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	r.flushEvents(ectx)
	ecancel()

	var skip *skipError
	state := models.JobStateOK
	var errText *string
	switch {
	case runErr == nil:
	case errors.As(runErr, &skip):
		state, errText = models.JobStateCancelled, new(skip.reason)
	case ctx.Err() != nil:
		s.mu.Lock()
		reason := rj.reason
		s.mu.Unlock()
		if reason == "" {
			reason = reasonCancelled
		}
		state, errText = models.JobStateCancelled, new(reason)
	default:
		state, errText = models.JobStateFailed, new(ErrorText(runErr))
	}

	progress, progressText, result := r.final(state)
	now := s.now()
	switch state {
	case models.JobStateOK:
		r.Logf("Fertig nach %s", fmtDur(now.Sub(*j.StartedAt)))
	case models.JobStateCancelled:
		r.Warnf("%s nach %s", *errText, fmtDur(now.Sub(*j.StartedAt)))
	default:
		r.Errorf("Fehlgeschlagen nach %s: %s", fmtDur(now.Sub(*j.StartedAt)), *errText)
	}
	r.close()

	// the job context may be cancelled; the final state must still be written
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	j.State, j.FinishedAt, j.Error, j.Result, j.Progress, j.ProgressText = state, &now, errText, result, progress, progressText

	// before the job leaves "running" in the DB, so whatever the hook queues is visible without a gap
	// a skipped run had nothing to do, which counts as success for the schedule
	skipped := skip != nil
	var scheds []string
	if state == models.JobStateOK || skipped {
		scheds = s.markScheduleSuccess(fctx, j, now)
	}
	s.mu.Lock()
	hook := s.onFinish
	s.mu.Unlock()
	if hook != nil && (state == models.JobStateOK || state == models.JobStateFailed || skipped) {
		hook(fctx, Finished{Job: j, Label: te.label, ReportStatus: te.reportStatus && !skipped, Schedules: scheds})
	}

	if err := s.db.FinishJob(fctx, j.ID, state, progress, progressText, result, errText, now); err != nil {
		log.Error().Err(err).Str("job", string(j.ID)).Msg("Failed to finish job")
	}
	s.publishJob(j)
	s.touchSummary()

	lg := log.Info() //nolint:zerologlint
	if state == models.JobStateFailed {
		lg = log.Warn().Str("error", *errText) //nolint:zerologlint
	}
	lg.Str("job", string(j.ID)).Str("type", j.Type).Str("title", j.Title).Str("state", string(state)).Dur("duration", now.Sub(*j.StartedAt)).Msg("Job finished")

	if state == models.JobStateFailed && !te.ownFailureEvents {
		s.writeFailureEvent(fctx, j, te)
	}
}

// markScheduleSuccess records the success for the schedule that queued j and for every schedule with the same
// type and params, so a manual run counts as well (overdue detection).
func (s *Service) markScheduleSuccess(ctx context.Context, j models.Job, now time.Time) []string {
	keys, err := s.db.MarkScheduleSuccessFor(ctx, j.Type, j.Params, now.UnixMilli())
	if err != nil {
		log.Error().Err(err).Str("job", string(j.ID)).Msg("Failed to mark schedule success")
	}
	if j.ScheduleKey != nil && !contains(keys, *j.ScheduleKey) {
		if err := s.db.MarkScheduleSuccess(ctx, *j.ScheduleKey, now); err != nil {
			log.Error().Err(err).Str("schedule", *j.ScheduleKey).Msg("Failed to mark schedule success")
		} else {
			keys = append(keys, *j.ScheduleKey)
		}
	}
	return keys
}

func safeRun(fn func() error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = exerr.New(yotto.ErrPanic, "job panicked").Any("panic", p).Str("trace", string(debug.Stack())).Build()
		}
	}()
	return fn()
}

// writeFailureEvent writes "job failed" unless the previous finished job with the same key failed with the same error.
func (s *Service) writeFailureEvent(ctx context.Context, j models.Job, te *typeEntry) {
	if j.Key != nil {
		prev, err := s.db.PreviousFinishedJob(ctx, *j.Key, j)
		if err != nil {
			log.Error().Err(err).Msg("Failed to query previous job")
		} else if prev != nil && prev.State == models.JobStateFailed && prev.Error != nil && j.Error != nil && *prev.Error == *j.Error {
			return
		}
	}
	var pid, vid *string
	if j.PlaylistID != nil {
		pid = new(string(*j.PlaylistID))
	}
	if j.VideoID != nil {
		vid = new(string(*j.VideoID))
	}
	errText := ""
	if j.Error != nil {
		errText = *j.Error
	}
	if err := s.events.Write(ctx, events.Entry{
		Type:       models.EventJobFailed,
		Text:       "Job failed: " + j.Title + ": " + errText,
		PlaylistID: pid,
		VideoID:    vid,
		JobID:      new(string(j.ID)),
		AccountID:  j.AccountID,
		Details:    map[string]any{"type": j.Type, "label": te.label, "num": j.Num, "error": errText},
	}); err != nil {
		log.Error().Err(err).Msg("Failed to write job failure event")
	}
}

// Cancel cancels a queued or running job; false if it already finished.
func (s *Service) Cancel(ctx context.Context, id models.JobID) (bool, error) {
	if s.cancelRunning(id) {
		return true, nil
	}
	ok, err := s.db.CancelQueuedJob(ctx, id, reasonCancelled, s.now())
	if err != nil {
		return false, err
	}
	if !ok {
		// the dispatcher may have claimed it in the meantime
		return s.cancelRunning(id), nil
	}
	if j, err := s.db.GetJob(ctx, id); err == nil && j != nil {
		s.publishJob(*j)
	}
	s.touchSummary()
	return true, nil
}

func (s *Service) cancelRunning(id models.JobID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	rj, ok := s.running[id]
	if !ok {
		return false
	}
	if rj.reason == "" {
		rj.reason = reasonCancelled
	}
	rj.cancel()
	return true
}

// Retry queues a new job with the type and params of a finished one.
func (s *Service) Retry(ctx context.Context, id models.JobID, acc *models.AccountID) (models.Job, error) {
	j, err := s.db.GetJob(ctx, id)
	if err != nil {
		return models.Job{}, err
	}
	if j == nil {
		return models.Job{}, exerr.New(yotto.ErrEntityNotFound, "job not found").Str("job", string(id)).Build()
	}
	if j.Active() {
		return models.Job{}, exerr.New(yotto.ErrValidation, "Der Job läuft noch.").Build()
	}
	res, _, err := s.EnqueueByName(ctx, j.Type, j.Params, Options{Trigger: models.JobTriggerManual, AccountID: acc, RetryOf: &j.ID})
	return res, err
}

// StartManual queues a type that allows a manual start, with zero params.
func (s *Service) StartManual(ctx context.Context, typ string, acc *models.AccountID) (models.Job, error) {
	te, err := s.typeEntry(typ)
	if err != nil {
		return models.Job{}, err
	}
	if !te.manualStart {
		return models.Job{}, exerr.New(yotto.ErrValidation, "Dieser Job kann nicht manuell gestartet werden.").Build()
	}
	res, _, err := s.enqueue(ctx, te, te.zero(), Options{Trigger: models.JobTriggerManual, AccountID: acc})
	return res, err
}

type TypeInfo struct {
	Name         string
	Label        string
	Pool         string
	ManualStart  bool
	ReportStatus bool
}

// Types lists the registered job types sorted by label.
func (s *Service) Types() []TypeInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	res := make([]TypeInfo, 0, len(s.types))
	for _, t := range s.types {
		res = append(res, TypeInfo{Name: t.name, Label: t.label, Pool: t.pool, ManualStart: t.manualStart, ReportStatus: t.reportStatus})
	}
	sort.Slice(res, func(i, j int) bool { return res[i].Label < res[j].Label })
	return res
}

func (s *Service) TypeLabel(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.types[name]; ok {
		return t.label
	}
	return name
}

type PoolInfo struct {
	Pool
	Limit   int
	Running int
}

func (s *Service) Pools() []PoolInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	res := make([]PoolInfo, 0, len(s.pools))
	for _, p := range s.pools {
		res = append(res, PoolInfo{Pool: p.Pool, Limit: p.limit, Running: p.running})
	}
	sort.Slice(res, func(i, j int) bool { return res[i].Label < res[j].Label })
	return res
}

func (s *Service) loadParallelism(ctx context.Context) error {
	s.mu.Lock()
	names := make([]string, 0, len(s.pools))
	for n := range s.pools {
		names = append(names, n)
	}
	s.mu.Unlock()
	for _, n := range names {
		v, ok, err := s.db.GetSetting(ctx, models.SettingJobParallelism(n))
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if lim, err := strconv.Atoi(v); err == nil && lim > 0 {
			s.mu.Lock()
			s.pools[n].limit = lim
			s.mu.Unlock()
		}
	}
	return nil
}

// SetParallelism stores the limit of a pool and applies it right away (running jobs above the limit keep running).
func (s *Service) SetParallelism(ctx context.Context, poolName string, limit int) error {
	if limit < 1 {
		return exerr.New(yotto.ErrValidation, "Parallelität muss mindestens 1 sein.").Build()
	}
	s.mu.Lock()
	p, ok := s.pools[poolName]
	s.mu.Unlock()
	if !ok {
		return exerr.New(yotto.ErrValidation, "Unbekannter Worker-Pool.").Str("pool", poolName).Build()
	}
	if err := s.db.SetSetting(ctx, models.SettingJobParallelism(poolName), strconv.Itoa(limit)); err != nil {
		return err
	}
	s.mu.Lock()
	p.limit = limit
	s.mu.Unlock()
	s.wakeDispatcher()
	return nil
}

// DryRun is the effective global dry-run flag.
func (s *Service) DryRun(ctx context.Context) bool {
	if s.conf.DryRun == nil {
		return false
	}
	v, err := s.conf.DryRun(ctx)
	if err != nil {
		log.Error().Err(err).Msg("Failed to read dry-run setting, assuming dry-run")
		return true
	}
	return v
}

// ActiveKeys maps the keys of queued/running jobs of a type to their state.
func (s *Service) ActiveKeys(ctx context.Context, typ string) (map[string]models.JobState, error) {
	return s.db.ActiveJobKeys(ctx, typ)
}

// Summary is the cached count of active jobs (for the top-bar pill).
func (s *Service) Summary() Summary {
	return *s.summary.Load()
}

func (s *Service) touchSummary() {
	select {
	case s.sumWake <- struct{}{}:
	default:
	}
}

func (s *Service) summaryLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.sumWake:
		}
		// coalesce bursts (e.g. 900 enqueued thumbnails) into one query and one message
		select {
		case <-ctx.Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
		s.refreshSummary(ctx)
	}
}

func (s *Service) refreshSummary(ctx context.Context) {
	c, err := s.db.CountActiveJobs(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Error().Err(err).Msg("Failed to count jobs")
		}
		return
	}
	sum := &Summary{Running: c.Running, Queued: c.Queued}
	old := s.summary.Swap(sum)
	if *old != *sum {
		s.live.Publish(LiveSummary, sum)
	}
}

// LiveJobData is the payload of a "job" live message.
type LiveJobData struct {
	ID           models.JobID    `json:"id"`
	Num          int64           `json:"num"`
	Type         string          `json:"type"`
	State        models.JobState `json:"state"`
	Title        string          `json:"title"`
	Progress     *float64        `json:"progress"`
	ProgressText *string         `json:"progressText"`
}

func (s *Service) publishJob(j models.Job) {
	s.live.Publish(LiveJob, LiveJobData{ID: j.ID, Num: j.Num, Type: j.Type, State: j.State, Title: j.Title, Progress: j.Progress, ProgressText: j.ProgressText})
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// ErrorText joins the messages of all wrapped errors ("library folder not accessible: stat …: no such file").
func ErrorText(err error) string {
	if err == nil {
		return ""
	}
	var parts []string
	for curr := exerr.FromError(err); curr != nil; curr = curr.OriginalError {
		if curr.Message != "" && (len(parts) == 0 || parts[len(parts)-1] != curr.Message) {
			parts = append(parts, curr.Message)
		}
	}
	if len(parts) == 0 {
		return err.Error()
	}
	res := parts[0]
	for _, p := range parts[1:] {
		res += ": " + p
	}
	return res
}

func fmtDur(d time.Duration) string {
	switch {
	case d < time.Second:
		return strconv.FormatInt(d.Milliseconds(), 10) + " ms"
	case d < time.Minute:
		return strconv.FormatFloat(d.Seconds(), 'f', 1, 64) + " s"
	default:
		return d.Round(time.Second).String()
	}
}
