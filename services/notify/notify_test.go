package notify

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/connections"
	"yotto/services/connections/scntest"
	"yotto/services/events"
	"yotto/services/httpx"
	"yotto/services/jobs"
	"yotto/services/live"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const testKey = "scn-test-key"

type harness struct {
	t      *testing.T
	db     *db.Database
	dbPath string
	logs   string
	jobs   *jobs.Service
	conns  *connections.Service
	svc    *Service
	broken atomic.Bool
	dryRun atomic.Bool
	typ    *jobs.Type[brokenParams]
}

var errBroken = exerr.New(yotto.ErrConfig, "Ordner kaputt").Build()

type brokenParams struct {
	Name string `json:"name"`
}

func newHarness(t *testing.T, dbPath string, f *scntest.Fake) *harness {
	t.Helper()
	if dbPath == "" {
		dbPath = filepath.Join(t.TempDir(), "test.db")
	}
	d, err := db.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, db: d, dbPath: dbPath, logs: t.TempDir()}
	ev := events.New(d, nil)
	h.jobs = jobs.New(d, ev, live.New(), jobs.Config{LogDir: h.logs, DryRun: func(context.Context) (bool, error) { return h.dryRun.Load(), nil }})
	h.conns = connections.New(d, ev, connections.Config{DataDir: t.TempDir(), SCNSender: f.Send})
	t.Cleanup(func() { _ = d.Close() })
	h.svc = New(d, ev, h.jobs, h.conns, Config{SendRetry: httpx.Backoff{Attempts: 3, Initial: time.Millisecond}})
	h.jobs.RegisterPool(jobs.Pool{Name: "test", Label: "Test"})
	h.typ = jobs.Register(h.jobs, jobs.Definition[brokenParams]{
		Type: "test.task", Label: "Testaufgabe", Pool: "test", ReportStatus: true,
		Describe: func(ctx context.Context, p brokenParams) (jobs.Meta, error) {
			return jobs.Meta{Key: "test.task:" + p.Name, Title: p.Name}, nil
		},
		Run: func(ctx context.Context, r *jobs.Run, p brokenParams) error {
			if p.Name == "skip" {
				return jobs.Skip("nichts zu tun")
			}
			if h.broken.Load() {
				return errBroken
			}
			return nil
		},
	})
	return h
}

func (h *harness) start() {
	h.t.Helper()
	if err := h.jobs.Start(context.Background()); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) stop() {
	h.jobs.Stop()
	_ = h.db.Close()
}

func (h *harness) useSCN() {
	h.t.Helper()
	ctx := context.Background()
	c, err := h.conns.Create(ctx, models.ConnectionTypeSCN, "SCN", map[string]string{"key": testKey}, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.db.SetSetting(ctx, models.SettingNotifyConnection, string(c.ID)); err != nil {
		h.t.Fatal(err)
	}
}

// idle waits until no job is queued or running.
func (h *harness) idle() {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		c, err := h.db.CountActiveJobs(context.Background())
		if err != nil {
			h.t.Fatal(err)
		}
		if c.Running == 0 && c.Queued == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatal("jobs did not finish")
}

func (h *harness) run(name string) {
	h.t.Helper()
	if _, _, err := h.typ.Enqueue(context.Background(), brokenParams{Name: name}, jobs.Options{}); err != nil {
		h.t.Fatal(err)
	}
	h.idle()
}

func assertTitles(t *testing.T, f *scntest.Fake, want ...string) {
	t.Helper()
	got := f.Titles("")
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("SCN messages %q, want %q", got, want)
	}
}

// Acceptance M4: a broken job sends exactly one failure notification, and after the repair exactly one recovery,
// also across a restart.
func TestFailureAndRecoveryNotifyOnce(t *testing.T) {
	f := scntest.New(testKey)
	dbPath := filepath.Join(t.TempDir(), "test.db")
	h := newHarness(t, dbPath, f)
	h.useSCN()
	h.start()

	h.run("A")
	assertTitles(t, f)

	h.broken.Store(true)
	h.run("A")
	h.run("A")
	assertTitles(t, f, "Fehler: Testaufgabe A")
	if m := f.Messages()[0]; !strings.Contains(m.Content, "kaputt") || m.Channel != ChannelYotto {
		t.Fatalf("failure message: %+v", m)
	}

	// the state survives a restart: still failing, no second message
	h.stop()
	h = newHarness(t, dbPath, f)
	h.broken.Store(true)
	h.start()
	defer h.stop()
	h.run("A")
	assertTitles(t, f, "Fehler: Testaufgabe A")

	// another key fails on its own
	h.run("B")
	assertTitles(t, f, "Fehler: Testaufgabe A", "Fehler: Testaufgabe B")

	h.broken.Store(false)
	h.run("A")
	h.run("A")
	assertTitles(t, f, "Fehler: Testaufgabe A", "Fehler: Testaufgabe B", "Wieder ok: Testaufgabe A")

	states, err := h.db.ListStatusStates(context.Background(), true)
	if err != nil || len(states) != 1 || states[0].Key != "job:test.task:B" {
		t.Fatalf("failing states: %+v %v", states, err)
	}
	evs, err := h.db.ListRecentEvents(context.Background(), 20)
	if err != nil {
		t.Fatal(err)
	}
	recovered := 0
	for _, e := range evs {
		if e.Type == models.EventStatusRecovered {
			recovered++
		}
	}
	if recovered != 1 {
		t.Fatalf("recovery events: %d", recovered)
	}
}

// notify.send retries a temporarily failing server; the deterministic message id keeps it a single message.
func TestSendRetriesAndDryRun(t *testing.T) {
	f := scntest.New(testKey)
	h := newHarness(t, "", f)
	h.useSCN()
	h.start()
	defer h.jobs.Stop()
	ctx := context.Background()

	f.FailNext(2)
	if _, err := h.svc.Send(ctx, Notification{Channel: ChannelDownload, Title: "Neues Video", Content: "x", Key: "dl:1"}, jobs.Options{}); err != nil {
		t.Fatal(err)
	}
	h.idle()
	assertTitles(t, f, "Neues Video")
	if m := f.Messages()[0]; f.Requests() != 3 || m.Channel != ChannelDownload || m.MessageID != MessageID("dl:1") || m.SenderName != "yotto" {
		t.Fatalf("requests %d, message %+v", f.Requests(), m)
	}

	// sending the same notification again is dropped by the server
	if _, err := h.svc.Send(ctx, Notification{Channel: ChannelDownload, Title: "Neues Video", Content: "x", Key: "dl:1"}, jobs.Options{}); err != nil {
		t.Fatal(err)
	}
	h.idle()
	assertTitles(t, f, "Neues Video")

	h.dryRun.Store(true)
	if _, err := h.svc.Send(ctx, Notification{Title: "Dry"}, jobs.Options{}); err != nil {
		t.Fatal(err)
	}
	h.idle()
	assertTitles(t, f, "Neues Video")
	jl, err := h.db.ListJobs(ctx, db.JobFilter{Types: []string{TypeSend}, Limit: 10})
	if err != nil || len(jl) != 3 || jl[0].Result == nil || *jl[0].Result != "Dry-Run, nicht gesendet" {
		t.Fatalf("jobs: %+v %v", jl, err)
	}
}

// A wrong key fails the job without retries and with an understandable error.
func TestSendWrongKey(t *testing.T) {
	f := scntest.New(testKey)
	h := newHarness(t, "", f)
	h.useSCN()
	ctx := context.Background()
	id, _ := h.svc.ConnectionID(ctx)
	if _, err := h.conns.Update(ctx, id, "SCN", map[string]string{"key": "wrong"}, nil); err != nil {
		t.Fatal(err)
	}
	h.start()
	defer h.jobs.Stop()
	if _, err := h.svc.Send(ctx, Notification{Title: "x"}, jobs.Options{}); err != nil {
		t.Fatal(err)
	}
	h.idle()
	jl, err := h.db.ListJobs(ctx, db.JobFilter{Types: []string{TypeSend}, Limit: 10})
	if err != nil || len(jl) != 1 || jl[0].State != models.JobStateFailed || !strings.Contains(*jl[0].Error, "SCN-Key ungültig") {
		t.Fatalf("job: %+v %v", jl, err)
	}
	if f.Requests() != 1 {
		t.Fatalf("requests: %d", f.Requests())
	}
}

// Without an SCN connection the send job is skipped, not failed.
func TestSendWithoutConnection(t *testing.T) {
	h := newHarness(t, "", scntest.New(testKey))
	h.start()
	defer h.jobs.Stop()
	ctx := context.Background()
	if _, err := h.svc.Send(ctx, Notification{Title: "x"}, jobs.Options{}); err != nil {
		t.Fatal(err)
	}
	h.idle()
	jl, err := h.db.ListJobs(ctx, db.JobFilter{Types: []string{TypeSend}, Limit: 10})
	if err != nil || len(jl) != 1 || jl[0].State != models.JobStateCancelled {
		t.Fatalf("job: %+v %v", jl, err)
	}
	if p, _ := h.svc.Problems(ctx); len(p) != 1 {
		t.Fatalf("problems: %+v", p)
	}
}

// A schedule without success for N intervals is overdue once; the next success (also a manual run) recovers it.
func TestOverdue(t *testing.T) {
	f := scntest.New(testKey)
	h := newHarness(t, "", f)
	h.useSCN()
	h.jobs.DeclareSchedule("test.sched", "test.task", brokenParams{Name: "S"}, "@every 1h", nil)
	h.start()
	defer h.jobs.Stop()
	ctx := context.Background()

	sc, err := h.db.GetSchedule(ctx, "test.sched")
	if err != nil || sc == nil {
		t.Fatal(err)
	}
	created := sc.CreatedAt
	h.svc.now = func() time.Time { return created.Add(2 * time.Hour) }
	if err := h.svc.CheckOverdue(ctx); err != nil {
		t.Fatal(err)
	}
	h.idle()
	assertTitles(t, f)

	h.svc.now = func() time.Time { return created.Add(3 * time.Hour) }
	for range 2 {
		if err := h.svc.CheckOverdue(ctx); err != nil {
			t.Fatal(err)
		}
		h.idle()
	}
	assertTitles(t, f, "Überfällig: Testaufgabe")
	if c := f.Messages()[0].Content; !strings.Contains(c, "Noch kein Erfolg") || !strings.Contains(c, "2 Läufe") {
		t.Fatalf("content: %q", c)
	}

	h.run("S")
	assertTitles(t, f, "Überfällig: Testaufgabe", "Wieder ok: Testaufgabe")
	if sc, _ := h.db.GetSchedule(ctx, "test.sched"); sc.LastSuccessAt == nil {
		t.Fatal("manual run must count as schedule success")
	}

	// disabling the schedule drops the state silently
	h.svc.now = func() time.Time { return created.Add(10 * time.Hour) }
	if err := h.svc.CheckOverdue(ctx); err != nil {
		t.Fatal(err)
	}
	h.idle()
	if err := h.jobs.UpdateSchedule(ctx, "test.sched", "@every 1h", false); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.CheckOverdue(ctx); err != nil {
		t.Fatal(err)
	}
	h.idle()
	assertTitles(t, f, "Überfällig: Testaufgabe", "Wieder ok: Testaufgabe", "Überfällig: Testaufgabe")
	if st, _ := h.db.GetStatusState(ctx, OverdueKey("test.sched")); st != nil {
		t.Fatalf("state kept: %+v", st)
	}
}

func TestOverdueDeadline(t *testing.T) {
	base := time.Date(2026, 11, 20, 4, 31, 0, 0, time.Local)
	sc := models.Schedule{Cron: "30 4 * * *", CreatedAt: base.Add(-48 * time.Hour), LastSuccessAt: &base}
	_, deadline, err := Overdue(sc, 2, base)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 11, 22, 4, 45, 0, 0, time.Local); !deadline.Equal(want) {
		t.Fatalf("deadline %v, want %v", deadline, want)
	}
}

// A skipped run (nothing to do) counts as success for the schedule and reports no status.
func TestSkipCountsForSchedule(t *testing.T) {
	f := scntest.New(testKey)
	h := newHarness(t, "", f)
	h.useSCN()
	h.jobs.DeclareSchedule("test.skip", "test.task", brokenParams{Name: "skip"}, "@every 1h", nil)
	h.start()
	defer h.jobs.Stop()
	ctx := context.Background()
	h.run("skip")
	sc, err := h.db.GetSchedule(ctx, "test.skip")
	if err != nil || sc.LastSuccessAt == nil {
		t.Fatalf("schedule: %+v %v", sc, err)
	}
	if st, _ := h.db.GetStatusState(ctx, "job:test.task:skip"); st != nil {
		t.Fatalf("status of a skipped run: %+v", st)
	}
	assertTitles(t, f)
}

// Re-enabling a long disabled schedule or changing its cron gives it the full n runs again.
func TestOverdueAfterReenable(t *testing.T) {
	old := time.Date(2026, 10, 1, 4, 0, 0, 0, time.Local)
	enabled := time.Date(2026, 11, 20, 12, 0, 0, 0, time.Local)
	sc := models.Schedule{Cron: "30 4 * * *", Enabled: true, CreatedAt: old.Add(-time.Hour), LastSuccessAt: &old, UpdatedAt: enabled}
	overdue, deadline, err := Overdue(sc, 2, enabled.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if overdue {
		t.Fatal("re-enabled schedule must not be overdue at once")
	}
	if want := time.Date(2026, 11, 22, 4, 45, 0, 0, time.Local); !deadline.Equal(want) {
		t.Fatalf("deadline %v, want %v", deadline, want)
	}
}

// A success stored after the schedule list was read must not produce an overdue notification.
func TestOverdueUsesFreshSchedule(t *testing.T) {
	f := scntest.New(testKey)
	h := newHarness(t, "", f)
	h.useSCN()
	h.jobs.DeclareSchedule("test.fresh", "test.task", brokenParams{Name: "F"}, "@every 1h", nil)
	h.start()
	defer h.jobs.Stop()
	ctx := context.Background()
	fresh, err := h.db.GetSchedule(ctx, "test.fresh")
	if err != nil || fresh == nil {
		t.Fatal(err)
	}
	stale := jobs.ScheduleInfo{Schedule: *fresh, TypeLabel: "Testaufgabe"}
	now := stale.CreatedAt.Add(5 * time.Hour)
	h.svc.now = func() time.Time { return now }
	if err := h.db.MarkScheduleSuccess(ctx, "test.fresh", now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.checkSchedule(ctx, stale, 2, now); err != nil {
		t.Fatal(err)
	}
	h.idle()
	assertTitles(t, f)
}
