package views

import (
	"net/url"
	"strconv"
	"time"

	"yotto/api/reqctx"
	"yotto/models"
	"yotto/services/jobs"
)

type JobsFilter struct {
	Type  string
	Range string
}

var JobRanges = []selectOption{
	{"24h", "Letzte 24 h"},
	{"7d", "Letzte 7 Tage"},
	{"30d", "Letzte 30 Tage"},
	{"all", "Alle"},
}

// Since is the start of the selected range; nil = everything.
func (f JobsFilter) Since(now time.Time) *time.Time {
	var d time.Duration
	switch f.Range {
	case "7d":
		d = 7 * 24 * time.Hour
	case "30d":
		d = 30 * 24 * time.Hour
	case "all":
		return nil
	default:
		d = 24 * time.Hour
	}
	return new(now.Add(-d))
}

func (f JobsFilter) query() string {
	q := url.Values{}
	if f.Type != "" {
		q.Set("type", f.Type)
	}
	if f.Range != "" && f.Range != "24h" {
		q.Set("range", f.Range)
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

// ListURL is the jobs page with this filter, optionally with a selected job.
func (f JobsFilter) ListURL(id models.JobID) string {
	if id == "" {
		return "/admin/jobs" + f.query()
	}
	return "/admin/jobs/" + string(id) + f.query() + "#detail"
}

type JobTypeOption struct {
	Value string
	Label string
}

type JobRow struct {
	models.Job
	TypeLabel string
	Selected  bool
}

type JobDetail struct {
	JobRow
	Log        []jobs.LogLine
	LogNext    int64
	LogSkipped bool
}

type JobCounts struct {
	Running  int64
	Queued   int64
	Failed24 int64
}

type AdminJobsData struct {
	Filter      JobsFilter
	Types       []JobTypeOption
	ManualTypes []JobTypeOption
	Rows        []JobRow
	More        bool
	Counts      JobCounts
	Selected    *JobDetail
	Flash       string
	FlashBad    bool
	Now         time.Time
}

// JobListLimit caps the rows of the job table.
const JobListLimit = 300

type jobsPageProps struct {
	Fragment string `json:"fragment"`
	Selected string `json:"selected"`
}

func (d AdminJobsData) props() jobsPageProps {
	p := jobsPageProps{Fragment: d.Filter.ListURL("")}
	if d.Selected != nil {
		p.Selected = string(d.Selected.ID)
	}
	return p
}

type jobLogProps struct {
	ID     string `json:"id"`
	Next   int64  `json:"next"`
	Active bool   `json:"active"`
}

func (d JobDetail) logProps() jobLogProps {
	return (jobLogProps{ID: string(d.ID), Next: d.LogNext, Active: d.Active()})
}

func jobStateChip(s models.JobState) string {
	switch s {
	case models.JobStateRunning:
		return "chip acc"
	case models.JobStateOK:
		return "chip ok"
	case models.JobStateFailed:
		return "chip bad"
	case models.JobStateCancelled:
		return "chip warn"
	default:
		return "chip"
	}
}

func progressValue(p *float64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatFloat(*p, 'f', 3, 64)
}

func progressPercent(p *float64) string {
	if p == nil {
		return ""
	}
	return strconv.Itoa(int(*p*100)) + " %"
}

func jobDuration(j models.Job, now time.Time) string {
	if j.StartedAt == nil {
		return "–"
	}
	d := j.Duration(now)
	if d < time.Second {
		return "< 1 s"
	}
	d = d.Round(time.Second)
	if d < time.Minute {
		return strconv.Itoa(int(d.Seconds())) + " s"
	}
	m := int(d.Minutes()) % 60
	sec := int(d.Seconds()) % 60
	pad := func(n int) string {
		if n < 10 {
			return "0" + strconv.Itoa(n)
		}
		return strconv.Itoa(n)
	}
	if d < time.Hour {
		return strconv.Itoa(m) + ":" + pad(sec)
	}
	return strconv.Itoa(int(d.Hours())) + ":" + pad(m) + ":" + pad(sec)
}

func jobNum(n int64) string {
	return "#" + strconv.FormatInt(n, 10)
}

func logLevelClass(l byte) string {
	switch l {
	case jobs.LevelError:
		return "e"
	case jobs.LevelWarn:
		return "w"
	case jobs.LevelCommand:
		return "g"
	case jobs.LevelOutput:
		return "o"
	default:
		return ""
	}
}

// logTime shows only the clock time of a log line.
func logTime(ts string) string {
	if len(ts) >= 19 {
		return ts[11:19]
	}
	return ts
}

func pillState(c reqctx.JobCounts) string {
	switch {
	case c.Running > 0:
		return "run"
	case c.Queued > 0:
		return "wait"
	default:
		return "idle"
	}
}

// pillText must match jobsPillText in web/ts/controllers/jobs-pill.ts.
func pillText(c reqctx.JobCounts) string {
	switch {
	case c.Running > 0 && c.Queued > 0:
		return strconv.FormatInt(c.Running, 10) + " laufen · " + strconv.FormatInt(c.Queued, 10) + " wartend"
	case c.Running > 0:
		return strconv.FormatInt(c.Running, 10) + " laufen"
	case c.Queued > 0:
		return strconv.FormatInt(c.Queued, 10) + " wartend"
	default:
		return "Keine Jobs"
	}
}

func errorLabel(s models.JobState) string {
	if s == models.JobStateFailed {
		return "Fehler"
	}
	return "Grund"
}
