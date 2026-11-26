package jobs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/live"
)

type testParams struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

type harness struct {
	t    *testing.T
	db   *db.Database
	svc  *Service
	typ  *Type[testParams]
	logs string

	mu      sync.Mutex
	order   []string
	cur     atomic.Int32
	maxCur  atomic.Int32
	release chan struct{}
	runFn   func(ctx context.Context, r *Run, p testParams) error
}

func newHarness(t *testing.T, dbPath string, parallelism int) *harness {
	t.Helper()
	if dbPath == "" {
		dbPath = filepath.Join(t.TempDir(), "test.db")
	}
	d, err := db.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })

	h := &harness{t: t, db: d, logs: t.TempDir(), release: make(chan struct{})}
	h.svc = New(d, events.New(d, nil), live.New(), Config{LogDir: h.logs})
	h.svc.RegisterPool(Pool{Name: "test", Label: "Test", DefaultParallelism: parallelism})
	h.typ = Register(h.svc, Definition[testParams]{
		Type:  "test.run",
		Label: "Test",
		Pool:  "test",
		Describe: func(ctx context.Context, p testParams) (Meta, error) {
			return Meta{Key: p.Key, Title: p.Name}, nil
		},
		Run: func(ctx context.Context, r *Run, p testParams) error {
			if h.runFn != nil {
				return h.runFn(ctx, r, p)
			}
			return h.block(ctx, p)
		},
	})
	return h
}

// block records the start order and concurrency, then waits for release or cancellation.
func (h *harness) block(ctx context.Context, p testParams) error {
	h.mu.Lock()
	h.order = append(h.order, p.Name)
	h.mu.Unlock()
	n := h.cur.Add(1)
	defer h.cur.Add(-1)
	for {
		m := h.maxCur.Load()
		if n <= m || h.maxCur.CompareAndSwap(m, n) {
			break
		}
	}
	select {
	case <-h.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *harness) start() {
	h.t.Helper()
	if err := h.svc.Start(context.Background()); err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(h.svc.Stop)
}

func (h *harness) enqueue(name string, key string, trigger models.JobTrigger) models.Job {
	h.t.Helper()
	j, _, err := h.typ.Enqueue(context.Background(), testParams{Name: name, Key: key}, Options{Trigger: trigger})
	if err != nil {
		h.t.Fatal(err)
	}
	return j
}

func (h *harness) job(id models.JobID) models.Job {
	h.t.Helper()
	j, err := h.db.GetJob(context.Background(), id)
	if err != nil || j == nil {
		h.t.Fatalf("job %s: %v", id, err)
	}
	return *j
}

func (h *harness) waitFor(what string, cond func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			h.t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (h *harness) waitState(id models.JobID, st models.JobState) models.Job {
	h.t.Helper()
	var j models.Job
	h.waitFor(string(id)+" "+string(st), func() bool {
		j = h.job(id)
		return j.State == st
	})
	return j
}

func (h *harness) started() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.order...)
}

func TestDedupeByKey(t *testing.T) {
	h := newHarness(t, "", 1)
	a := h.enqueue("a", "k", models.JobTriggerSchedule)
	b := h.enqueue("b", "k", models.JobTriggerManual)
	c := h.enqueue("c", "", models.JobTriggerManual)
	if a.ID != b.ID {
		t.Fatal("same key must return the queued job")
	}
	if got := h.job(a.ID); got.Priority != PriorityManual || got.Title != "a" {
		t.Fatalf("dedupe must raise priority and keep the first job: %+v", got)
	}
	if c.ID == a.ID {
		t.Fatal("jobs without key must not be deduplicated")
	}

	// a running job does not absorb new ones, but a second job with its key waits until it ends
	h.start()
	h.waitState(a.ID, models.JobStateRunning)
	d := h.enqueue("d", "k", models.JobTriggerManual)
	if d.ID == a.ID {
		t.Fatal("a running job must not absorb a new one")
	}
	time.Sleep(100 * time.Millisecond)
	if st := h.job(d.ID).State; st != models.JobStateQueued {
		t.Fatalf("job with a running key started: %s", st)
	}
	close(h.release)
	h.waitState(d.ID, models.JobStateOK)
	h.waitState(c.ID, models.JobStateOK)
}

func TestMergeQueued(t *testing.T) {
	h := newHarness(t, "", 1)
	var ran []string
	merged := Register(h.svc, Definition[testParams]{
		Type:  "test.merge",
		Label: "Merge",
		Pool:  "test",
		Describe: func(ctx context.Context, p testParams) (Meta, error) {
			return Meta{Key: p.Key, Title: p.Name}, nil
		},
		Merge: func(q, in testParams) (testParams, bool) {
			if strings.Contains(q.Name, in.Name) {
				return q, false
			}
			q.Name += "+" + in.Name
			return q, true
		},
		Run: func(ctx context.Context, r *Run, p testParams) error {
			h.mu.Lock()
			ran = append(ran, p.Name)
			h.mu.Unlock()
			return nil
		},
	})
	enq := func(name string) models.Job {
		j, _, err := merged.Enqueue(context.Background(), testParams{Name: name, Key: "m"}, Options{})
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	a, b, c := enq("a"), enq("b"), enq("a")
	if a.ID != b.ID || b.ID != c.ID {
		t.Fatal("merged runs must share the queued job")
	}
	if got := h.job(a.ID); got.Title != "a+b" || !strings.Contains(got.Params, `"a+b"`) {
		t.Fatalf("merged job %+v", got)
	}
	h.start()
	h.waitState(a.ID, models.JobStateOK)
	if len(ran) != 1 || ran[0] != "a+b" {
		t.Fatalf("ran %q", ran)
	}
}

func TestPriority(t *testing.T) {
	h := newHarness(t, "", 1)
	h.start()
	first := h.enqueue("first", "", models.JobTriggerManual)
	h.waitState(first.ID, models.JobStateRunning)

	h.enqueue("cron1", "", models.JobTriggerSchedule)
	h.enqueue("cron2", "", models.JobTriggerSchedule)
	last := h.enqueue("request", "", models.JobTriggerManual)

	close(h.release)
	h.waitState(last.ID, models.JobStateOK)
	h.waitFor("all", func() bool { return len(h.started()) == 4 })
	if got := strings.Join(h.started(), ","); got != "first,request,cron1,cron2" {
		t.Fatalf("start order: %s", got)
	}
}

func TestParallelism(t *testing.T) {
	h := newHarness(t, "", 2)
	h.start()
	var ids []models.JobID
	for i := range 5 {
		ids = append(ids, h.enqueue("j"+strconv.Itoa(i), "", models.JobTriggerManual).ID)
	}
	h.waitFor("two running", func() bool { return h.cur.Load() == 2 })
	time.Sleep(100 * time.Millisecond)
	if n := h.cur.Load(); n != 2 {
		t.Fatalf("running: %d", n)
	}

	if err := h.svc.SetParallelism(context.Background(), "test", 3); err != nil {
		t.Fatal(err)
	}
	h.waitFor("three running", func() bool { return h.cur.Load() == 3 })

	close(h.release)
	for _, id := range ids {
		h.waitState(id, models.JobStateOK)
	}
	if m := h.maxCur.Load(); m != 3 {
		t.Fatalf("max concurrency: %d", m)
	}
	if s := h.svc.Summary(); s.Running != 0 {
		h.waitFor("summary", func() bool { return h.svc.Summary() == Summary{} })
	}
}

func TestCancel(t *testing.T) {
	h := newHarness(t, "", 1)
	h.start()
	running := h.enqueue("running", "", models.JobTriggerManual)
	h.waitState(running.ID, models.JobStateRunning)
	// the state turns "running" before the run function records its start
	h.waitFor("running job started", func() bool { return len(h.started()) == 1 })
	queued := h.enqueue("queued", "", models.JobTriggerManual)

	ctx := context.Background()
	if ok, err := h.svc.Cancel(ctx, queued.ID); err != nil || !ok {
		t.Fatalf("cancel queued: %v %v", ok, err)
	}
	if ok, err := h.svc.Cancel(ctx, running.ID); err != nil || !ok {
		t.Fatalf("cancel running: %v %v", ok, err)
	}
	j := h.waitState(running.ID, models.JobStateCancelled)
	if j.Error == nil || *j.Error != reasonCancelled || j.FinishedAt == nil {
		t.Fatalf("cancelled job: %+v", j)
	}
	if q := h.job(queued.ID); q.State != models.JobStateCancelled || q.StartedAt != nil {
		t.Fatalf("queued job: %+v", q)
	}
	if got := h.started(); len(got) != 1 {
		t.Fatalf("cancelled queued job ran: %v", got)
	}
	if ok, _ := h.svc.Cancel(ctx, running.ID); ok {
		t.Fatal("cancelling a finished job must report false")
	}

	r, err := h.svc.Retry(ctx, running.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.RetryOf == nil || *r.RetryOf != running.ID || r.Title != "running" {
		t.Fatalf("retry: %+v", r)
	}
	close(h.release)
	h.waitState(r.ID, models.JobStateOK)
}

func TestFailureEventAndLog(t *testing.T) {
	h := newHarness(t, "", 1)
	h.runFn = func(ctx context.Context, r *Run, p testParams) error {
		r.Logf("hello %s", p.Name)
		r.Progress(1, 4)
		if p.Name == "skip" {
			return Skip("nothing to do")
		}
		return errors.New("boom")
	}
	h.start()
	ctx := context.Background()

	a := h.enqueue("a", "k", models.JobTriggerManual)
	ja := h.waitState(a.ID, models.JobStateFailed)
	if ja.Error == nil || *ja.Error != "boom" || ja.Progress == nil || *ja.Progress != 0.25 {
		t.Fatalf("failed job: %+v", ja)
	}
	b := h.enqueue("b", "k", models.JobTriggerManual)
	h.waitState(b.ID, models.JobStateFailed)
	s := h.enqueue("skip", "", models.JobTriggerManual)
	if js := h.waitState(s.ID, models.JobStateCancelled); *js.Error != "nothing to do" {
		t.Fatalf("skipped job: %+v", js)
	}

	evs, err := h.db.ListRecentEvents(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Type != models.EventJobFailed || evs[0].JobID == nil || *evs[0].JobID != string(a.ID) {
		t.Fatalf("expected one failure event for the first failure only: %+v", evs)
	}

	chunk, err := h.svc.ReadLog(a.ID, 0, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	lines := ParseLogLines(chunk.Text)
	if len(lines) < 3 || lines[1].Text != "hello a" || lines[1].Level != LevelInfo || lines[len(lines)-1].Level != LevelError {
		t.Fatalf("log: %q", chunk.Text)
	}
	tail, err := h.svc.ReadLog(a.ID, -1, 40)
	if err != nil {
		t.Fatal(err)
	}
	if !tail.Skipped || tail.Next != chunk.Next || !strings.HasSuffix(chunk.Text, tail.Text) {
		t.Fatalf("tail: %+v", tail)
	}
}

func TestRestartRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	ctx := context.Background()

	h1 := newHarness(t, path, 1)
	h1.start()
	running := h1.enqueue("running", "", models.JobTriggerManual)
	h1.waitState(running.ID, models.JobStateRunning)
	queued := h1.enqueue("queued", "", models.JobTriggerManual)
	// simulate a crash: the process is gone without finishing its jobs
	h1.svc.mu.Lock()
	h1.svc.stopped = true
	h1.svc.mu.Unlock()
	h1.svc.cancel()
	h1.svc.loops.Wait()
	h1.svc.jobs.Wait()
	if _, err := h1.db.SQ().Exec(ctx, "UPDATE jobs SET state = 'running', finished_at = NULL, error = NULL WHERE id = :id", map[string]any{"id": running.ID}); err != nil {
		t.Fatal(err)
	}

	h2 := newHarness(t, path, 1)
	close(h2.release)
	h2.start()
	if j := h2.waitState(running.ID, models.JobStateCancelled); j.Error == nil || *j.Error != reasonRestart {
		t.Fatalf("recovered job: %+v", j)
	}
	h2.waitState(queued.ID, models.JobStateOK)
}

func TestScheduler(t *testing.T) {
	h := newHarness(t, "", 1)
	close(h.release)
	h.svc.DeclareSchedule("test.hourly", "test.run", testParams{Name: "cron", Key: "cron"}, "0 * * * *", nil)
	ctx := context.Background()
	if err := h.svc.PersistSchedules(ctx); err != nil {
		t.Fatal(err)
	}

	base := time.Date(2026, 11, 25, 10, 15, 0, 0, time.Local)
	next := h.svc.runDue(ctx, base)
	if next == nil || !next.Equal(time.Date(2026, 11, 25, 11, 0, 0, 0, time.Local)) {
		t.Fatalf("first next run: %v", next)
	}
	if c, _ := h.db.CountActiveJobs(ctx); c.Queued != 0 {
		t.Fatal("a new schedule must not fire right away")
	}

	h.svc.runDue(ctx, base.Add(30*time.Minute))
	if c, _ := h.db.CountActiveJobs(ctx); c.Queued != 0 {
		t.Fatal("fired before its time")
	}

	// three missed runs (server down) are made up once
	late := base.Add(3*time.Hour + 5*time.Minute)
	next = h.svc.runDue(ctx, late)
	if next == nil || !next.Equal(time.Date(2026, 11, 25, 14, 0, 0, 0, time.Local)) {
		t.Fatalf("next run after catch-up: %v", next)
	}
	jobs, err := h.db.ListJobs(ctx, db.JobFilter{Types: []string{"test.run"}, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].Trigger != models.JobTriggerSchedule || jobs[0].ScheduleKey == nil || jobs[0].Priority != PrioritySchedule {
		t.Fatalf("scheduled jobs: %+v", jobs)
	}
	sc, err := h.db.GetSchedule(ctx, "test.hourly")
	if err != nil || sc.LastRunAt == nil || !sc.LastRunAt.Equal(late) || sc.LastJobID == nil {
		t.Fatalf("schedule: %+v %v", sc, err)
	}

	if err := h.svc.UpdateSchedule(ctx, "test.hourly", "not cron", true); err == nil {
		t.Fatal("invalid cron accepted")
	}
	if err := h.svc.UpdateSchedule(ctx, "test.hourly", "@every 10m", false); err != nil {
		t.Fatal(err)
	}
	h.svc.runDue(ctx, late.Add(24*time.Hour))
	if js, _ := h.db.ListJobs(ctx, db.JobFilter{Types: []string{"test.run"}, Limit: 10}); len(js) != 1 {
		t.Fatal("disabled schedule fired")
	}

	h.start()
	h.waitState(jobs[0].ID, models.JobStateOK)
	h.waitFor("last success", func() bool {
		sc, _ := h.db.GetSchedule(ctx, "test.hourly")
		return sc.LastSuccessAt != nil
	})
}

func TestProcessCancelKillsGroup(t *testing.T) {
	h := newHarness(t, "", 1)
	pidFile := filepath.Join(t.TempDir(), "pid")
	h.runFn = func(ctx context.Context, r *Run, p testParams) error {
		_, err := r.Exec(ctx, t.TempDir(), "sh", "-c", "sleep 30 & echo $! > "+pidFile+"; echo started; sleep 30")
		return err
	}
	h.start()
	j := h.enqueue("proc", "", models.JobTriggerManual)

	var grandchild int
	h.waitFor("grandchild pid", func() bool {
		b, err := os.ReadFile(pidFile)
		if err != nil {
			return false
		}
		grandchild, err = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil
	})
	h.waitFor("output in log", func() bool {
		c, _ := h.svc.ReadLog(j.ID, 0, 1<<20)
		return strings.Contains(c.Text, " > started")
	})

	start := time.Now()
	if ok, err := h.svc.Cancel(context.Background(), j.ID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	h.waitState(j.ID, models.JobStateCancelled)
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("cancel took %s", d)
	}
	h.waitFor("grandchild killed", func() bool { return !processAlive(grandchild) })

	c, _ := h.svc.ReadLog(j.ID, 0, 1<<20)
	if !strings.Contains(c.Text, " $ sh -c ") || !strings.Contains(c.Text, "Prozess abgebrochen") {
		t.Fatalf("log: %s", c.Text)
	}
}

// processAlive treats zombies (killed, not yet reaped by a non-reaping init) as dead.
func processAlive(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	return i < 0 || i+2 >= len(s) || s[i+2] != 'Z'
}

func TestCleanup(t *testing.T) {
	h := newHarness(t, "", 1)
	ctx := context.Background()
	close(h.release)
	h.start()
	old := h.enqueue("old", "", models.JobTriggerManual)
	h.waitState(old.ID, models.JobStateOK)
	if _, err := os.Stat(h.svc.LogPath(old.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.SQ().Exec(ctx, "UPDATE jobs SET finished_at = :t WHERE id = :id", map[string]any{"id": old.ID, "t": time.Now().Add(-40 * 24 * time.Hour).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	fresh := h.enqueue("fresh", "", models.JobTriggerManual)
	h.waitState(fresh.ID, models.JobStateOK)

	c, err := h.svc.StartManual(ctx, TypeJobsCleanup, nil)
	if err != nil {
		t.Fatal(err)
	}
	if j := h.waitState(c.ID, models.JobStateOK); j.Result == nil || *j.Result != "1 Jobs gelöscht" {
		t.Fatalf("cleanup: %+v", j)
	}
	if j, _ := h.db.GetJob(ctx, old.ID); j != nil {
		t.Fatal("old job not deleted")
	}
	if _, err := os.Stat(h.svc.LogPath(old.ID)); !os.IsNotExist(err) {
		t.Fatal("old log not deleted")
	}
	if j, _ := h.db.GetJob(ctx, fresh.ID); j == nil {
		t.Fatal("fresh job deleted")
	}
}

func TestRunEventsFlushedWhenJobEnds(t *testing.T) {
	h := newHarness(t, "", 1)
	h.runFn = func(ctx context.Context, r *Run, p testParams) error {
		for i := range 15 {
			r.Events().Add(events.Entry{Type: models.EventPreviewCreated, Text: "preview", PlaylistID: new("PL"), VideoID: new("V" + strconv.Itoa(i))})
		}
		if r.Events().Len() != 15 {
			return errors.New("events written before the end")
		}
		return errors.New("boom")
	}
	h.start()

	j := h.enqueue("e", "", models.JobTriggerManual)
	h.waitState(j.ID, models.JobStateFailed)
	evs, err := h.db.ListRecentEvents(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	var sum *models.Event
	for _, e := range evs {
		if e.Type == models.EventPreviewCreated {
			if sum != nil {
				t.Fatalf("more than one preview event: %+v", evs)
			}
			sum = &e
		}
		if e.JobID == nil || *e.JobID != string(j.ID) {
			t.Errorf("event without the job: %+v", e)
		}
	}
	if sum == nil || sum.Text != "15 previews created" {
		t.Fatalf("summary: %+v", evs)
	}
}

func TestReadLogAdvancesOverLongLine(t *testing.T) {
	h := newHarness(t, "", 1)
	id := models.NewJobID()
	long := strings.Repeat("x", 300)
	if err := os.WriteFile(h.svc.LogPath(id), []byte(long+"\nnext\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var text string
	off := int64(0)
	for i := 0; i < 10 && !strings.Contains(text, "next"); i++ {
		c, err := h.svc.ReadLog(id, off, 128)
		if err != nil {
			t.Fatal(err)
		}
		if c.Next == off {
			t.Fatalf("reader stuck at %d", off)
		}
		text += c.Text
		off = c.Next
	}
	if text != long+"\nnext\n" {
		t.Fatalf("log read as %q", text)
	}

	// a line still being written at the end of the file waits for its newline
	if err := os.WriteFile(h.svc.LogPath(id), []byte("done\npart"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := h.svc.ReadLog(id, 0, 128)
	if err != nil || c.Text != "done\n" || c.Next != 5 {
		t.Fatalf("chunk = %+v, %v", c, err)
	}
}

func TestLogLimitKeepsFinalStatus(t *testing.T) {
	h := newHarness(t, "", 1)
	h.svc.logLimit = 2000
	h.runFn = func(ctx context.Context, r *Run, p testParams) error {
		for i := 0; i < 200; i++ {
			r.LogOutput("ffmpeg output line " + strconv.Itoa(i))
		}
		return errors.New("boom")
	}
	h.start()
	j := h.enqueue("a", "", models.JobTriggerManual)
	h.waitState(j.ID, models.JobStateFailed)
	raw, err := os.ReadFile(h.svc.LogPath(j.ID))
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if !strings.Contains(s, "Log gekürzt") || strings.Contains(s, "line 199") || !strings.Contains(s, "Fehlgeschlagen nach") {
		t.Fatalf("log:\n%s", s)
	}
}

// Cancel must succeed in the window where the DB already says "running" but the job has not started yet.
func TestCancelRightAfterClaim(t *testing.T) {
	h := newHarness(t, "", 1)
	h.start()
	ctx := context.Background()
	for i := range 100 {
		j := h.enqueue("j"+strconv.Itoa(i), "", models.JobTriggerManual)
		deadline := time.Now().Add(5 * time.Second)
		for h.job(j.ID).State == models.JobStateQueued {
			if time.Now().After(deadline) {
				t.Fatal("job did not start")
			}
		}
		if ok, err := h.svc.Cancel(ctx, j.ID); err != nil || !ok {
			t.Fatalf("iteration %d: cancel after claim: %v %v", i, ok, err)
		}
		h.waitState(j.ID, models.JobStateCancelled)
	}
}

func TestLogRotation(t *testing.T) {
	h := newHarness(t, "", 1)
	ctx := context.Background()
	close(h.release)
	h.start()

	var done []models.JobID
	for i := range 3 {
		j := h.enqueue("rot"+strconv.Itoa(i), "", models.JobTriggerManual)
		h.waitState(j.ID, models.JobStateOK)
		if err := os.WriteFile(h.svc.LogPath(j.ID), make([]byte, 600<<10), 0o644); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(time.Duration(i-10) * time.Minute)
		if err := os.Chtimes(h.svc.LogPath(j.ID), at, at); err != nil {
			t.Fatal(err)
		}
		done = append(done, j.ID)
	}
	orphan := h.svc.LogPath("JOBorphanorphanorphanorp")
	fresh := h.svc.LogPath("JOBfreshfreshfreshfreshf")
	for _, p := range []string{orphan, fresh} {
		if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(orphan, old, old); err != nil {
		t.Fatal(err)
	}
	if err := h.db.SetSetting(ctx, models.SettingJobLogLimitMB, "1"); err != nil {
		t.Fatal(err)
	}

	c, err := h.svc.StartManual(ctx, TypeJobsCleanup, nil)
	if err != nil {
		t.Fatal(err)
	}
	if j := h.waitState(c.ID, models.JobStateOK); j.Result == nil || *j.Result != "0 Jobs gelöscht, 3 Logs rotiert" {
		t.Fatalf("cleanup: %v", j.Result)
	}
	exists := func(p string) bool {
		_, err := os.Stat(p)
		return err == nil
	}
	if exists(orphan) || !exists(fresh) {
		t.Errorf("orphan logs: old kept=%v, fresh kept=%v", exists(orphan), exists(fresh))
	}
	if exists(h.svc.LogPath(done[0])) || exists(h.svc.LogPath(done[1])) || !exists(h.svc.LogPath(done[2])) {
		t.Error("the oldest logs must go first, until the folder fits the limit")
	}
	if j, _ := h.db.GetJob(ctx, done[0]); j == nil {
		t.Error("rotation must keep the job row")
	}
	if !exists(h.svc.LogPath(c.ID)) {
		t.Error("the running cleanup's own log was deleted")
	}
}
