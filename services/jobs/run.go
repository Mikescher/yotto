package jobs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"yotto"
	"yotto/models"
	"yotto/services/events"

	"git.blackforestbytes.com/BlackForestBytes/goext/cmdext"
	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"github.com/rs/zerolog/log"
)

// a job log stops growing at this size (ffmpeg progress output can be endless)
const defaultLogLimit = 20 << 20

const logOwnReserve = 64 << 10

const (
	progressDBInterval   = 2 * time.Second
	progressLiveInterval = 500 * time.Millisecond
)

// Log line markers, the second field of every log line.
const (
	LevelInfo    = 'I'
	LevelWarn    = 'W'
	LevelError   = 'E'
	LevelCommand = '$'
	LevelOutput  = '>'
)

// LogTimeFormat starts every log line.
const LogTimeFormat = "2006-01-02 15:04:05.000"

// Run is the handle a running job uses for its log, progress and result.
type Run struct {
	svc *Service
	job models.Job

	mu        sync.Mutex
	file      *os.File
	size      int64
	truncated bool
	logDirty  bool

	progress      *float64
	progressText  *string
	progressDirty bool
	progressDB    bool
	lastDBWrite   time.Time
	result        *string

	events *events.Batch
}

func newRun(s *Service, j models.Job) *Run {
	return &Run{svc: s, job: j}
}

func (r *Run) ID() models.JobID           { return r.job.ID }
func (r *Run) Job() models.Job            { return r.job }
func (r *Run) Trigger() models.JobTrigger { return r.job.Trigger }

// Events collects change-log events of this run; they are written, summarised per type and playlist,
// when the job ends (also when it fails or is cancelled).
func (r *Run) Events() *events.Batch {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.events == nil {
		r.events = r.svc.events.NewBatch()
	}
	return r.events
}

func (r *Run) flushEvents(ctx context.Context) {
	r.mu.Lock()
	b := r.events
	r.mu.Unlock()
	if b == nil {
		return
	}
	if err := b.Flush(ctx); err != nil {
		log.Error().Err(err).Str("job", string(r.job.ID)).Msg("Failed to write job events")
	}
}

// DryRun reports the global dry-run flag; jobs with external effects must only log what they would do.
func (r *Run) DryRun(ctx context.Context) bool {
	return r.svc.DryRun(ctx)
}

func (s *Service) LogPath(id models.JobID) string {
	return filepath.Join(s.conf.LogDir, string(id)+".log")
}

func (r *Run) open() {
	if err := os.MkdirAll(r.svc.conf.LogDir, 0o755); err != nil {
		log.Error().Err(err).Msg("Failed to create job log dir")
		return
	}
	f, err := os.OpenFile(r.svc.LogPath(r.job.ID), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		log.Error().Err(err).Str("job", string(r.job.ID)).Msg("Failed to open job log")
		return
	}
	if fi, err := f.Stat(); err == nil {
		r.size = fi.Size()
	}
	r.file = f
}

func (r *Run) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file != nil {
		_ = r.file.Close()
		r.file = nil
	}
	if r.logDirty {
		r.logDirty = false
		r.svc.live.Publish(LiveJobLog, map[string]any{"id": r.job.ID})
	}
}

func (r *Run) writeLine(level byte, msg string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	// past the limit only the job's own lines are kept (e.g. the final status), bounded by logOwnReserve
	if r.file == nil || (r.truncated && (level == LevelOutput || level == LevelCommand || r.size >= r.svc.logLimit+logOwnReserve)) {
		return
	}
	ts := time.Now().Format(LogTimeFormat)
	var b strings.Builder
	for _, line := range strings.Split(strings.TrimRight(msg, "\n"), "\n") {
		b.WriteString(ts)
		b.WriteByte(' ')
		b.WriteByte(level)
		b.WriteByte(' ')
		b.WriteString(strings.TrimRight(line, "\r"))
		b.WriteByte('\n')
	}
	out := b.String()
	if !r.truncated && r.size+int64(len(out)) > r.svc.logLimit {
		out = ts + " W Log gekürzt: maximale Größe erreicht\n"
		r.truncated = true
	}
	n, err := r.file.WriteString(out)
	r.size += int64(n)
	if err != nil {
		log.Error().Err(err).Str("job", string(r.job.ID)).Msg("Failed to write job log")
	}
	r.logDirty = true
}

func (r *Run) Logf(format string, args ...any)  { r.writeLine(LevelInfo, fmt.Sprintf(format, args...)) }
func (r *Run) Warnf(format string, args ...any) { r.writeLine(LevelWarn, fmt.Sprintf(format, args...)) }
func (r *Run) Errorf(format string, args ...any) {
	r.writeLine(LevelError, fmt.Sprintf(format, args...))
}

// LogCommand writes a command line, for processes run without Command (e.g. many short ones logged only on failure).
func (r *Run) LogCommand(program string, args []string) {
	r.writeLine(LevelCommand, QuoteCommand(program, args))
}

// LogOutput writes process output.
func (r *Run) LogOutput(text string) {
	if text = strings.TrimRight(text, "\n"); text != "" {
		r.writeLine(LevelOutput, text)
	}
}

// Progress reports done of total units; it is written to the DB at most every 2 s.
func (r *Run) Progress(done int64, total int64) {
	if total <= 0 {
		r.SetProgress(nil, strconv.FormatInt(done, 10))
		return
	}
	f := min(max(float64(done)/float64(total), 0), 1)
	r.SetProgress(&f, strconv.FormatInt(done, 10)+"/"+strconv.FormatInt(total, 10))
}

// SetProgress sets the fraction (0..1, nil = unknown) and a short text such as "12/30" or "00:03:10".
func (r *Run) SetProgress(frac *float64, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.progress = frac
	if text == "" {
		r.progressText = nil
	} else {
		r.progressText = &text
	}
	r.progressDirty = true
	r.progressDB = true
}

// SetResult is the short summary shown in the job list, e.g. "3 neu, 1 verschwunden".
func (r *Run) SetResult(text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.result = &text
}

// final returns the progress and result to store when the job ends.
func (r *Run) final(state models.JobState) (*float64, *string, *string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.progress
	if state == models.JobStateOK {
		p = new(1.0)
	}
	return p, r.progressText, r.result
}

// startTicker flushes progress (DB, live) and log notifications periodically until the returned func is called.
func (r *Run) startTicker() func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(progressLiveInterval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				r.flush()
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}

func (r *Run) flush() {
	r.mu.Lock()
	logDirty := r.logDirty
	r.logDirty = false
	progDirty := r.progressDirty
	r.progressDirty = false
	writeDB := r.progressDB && time.Since(r.lastDBWrite) >= progressDBInterval
	if writeDB {
		r.progressDB = false
		r.lastDBWrite = time.Now()
	}
	j := r.job
	j.Progress, j.ProgressText = r.progress, r.progressText
	r.mu.Unlock()

	if logDirty {
		r.svc.live.Publish(LiveJobLog, map[string]any{"id": j.ID})
	}
	if progDirty {
		r.svc.publishJob(j)
	}
	if writeDB {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := r.svc.db.SetJobProgress(ctx, j.ID, j.Progress, j.ProgressText); err != nil {
			log.Error().Err(err).Str("job", string(j.ID)).Msg("Failed to store job progress")
		}
	}
}

// Command prepares an external process for this job: killed together with its process group when ctx ends,
// environment inherited, working directory dir, stdout and stderr line by line into the job log.
// The command line is logged right away. Add options (Timeout, FailOnExitCode, …) and call Run.
func (r *Run) Command(ctx context.Context, dir string, program string, args ...string) *cmdext.CommandRunner {
	return r.CommandShown(ctx, dir, QuoteCommand(program, args), program, args...)
}

// CommandShown is Command with the logged command line given by the caller, for arguments carrying secrets.
func (r *Run) CommandShown(ctx context.Context, dir string, shown string, program string, args ...string) *cmdext.CommandRunner {
	r.writeLine(LevelCommand, shown)
	out := func(line string) { r.writeLine(LevelOutput, line) }
	return cmdext.Runner(program).
		Args(args).
		Context(ctx).
		KillProcessGroup().
		InheritEnv().
		Dir(dir).
		ListenStdout(out).
		ListenStderr(out)
}

// Exec runs Command and fails on a non-zero exit code. The result keeps stdout/stderr for parsing.
func (r *Run) Exec(ctx context.Context, dir string, program string, args ...string) (cmdext.CommandResult, error) {
	start := time.Now()
	res, err := r.Command(ctx, dir, program, args...).FailOnExitCode().Run()
	switch {
	case err == nil:
		r.Logf("Exit-Code 0 nach %s", fmtDur(time.Since(start)))
		return res, nil
	case ctx.Err() != nil || errors.Is(err, cmdext.ErrCanceled):
		r.Warnf("Prozess abgebrochen nach %s", fmtDur(time.Since(start)))
		return res, exerr.Wrap(err, "process cancelled").WithType(yotto.ErrProcess).Str("program", program).Build()
	case errors.Is(err, cmdext.ErrExitCode):
		r.Errorf("Exit-Code %d nach %s", res.ExitCode, fmtDur(time.Since(start)))
		return res, exerr.New(yotto.ErrProcess, program+" exited with code "+strconv.Itoa(res.ExitCode)).Str("program", program).Int("exitCode", res.ExitCode).Build()
	default:
		r.Errorf("Prozess fehlgeschlagen: %s", err.Error())
		return res, exerr.Wrap(err, "failed to run "+program).WithType(yotto.ErrProcess).Str("program", program).Build()
	}
}

// QuoteCommand renders a command line for the job log, shell-quoted where needed.
func QuoteCommand(program string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	for _, a := range append([]string{program}, args...) {
		parts = append(parts, QuoteArg(a))
	}
	return strings.Join(parts, " ")
}

// QuoteArg shell-quotes one argument where needed.
func QuoteArg(a string) string {
	if a != "" && !strings.ContainsAny(a, " \t\n\"'\\$`;&|<>()*?[]{}!#~") {
		return a
	}
	return "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
}
