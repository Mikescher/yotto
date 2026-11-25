package handler

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/jobs"
	"yotto/views"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/ginext"
)

// initial log tail rendered with the page; the viewer loads more on demand
const jobLogInitialBytes = 64 << 10

const jobLogChunkBytes = 256 << 10

var jobsFlash = map[string]string{
	"cancelled": "Job abgebrochen.",
	"finished":  "Der Job war bereits beendet.",
	"retried":   "Job erneut eingereiht.",
	"started":   "Job eingereiht.",
}

type jobsQuery struct {
	Type     string `form:"type"`
	Range    string `form:"range"`
	Fragment string `form:"fragment"`
	Msg      string `form:"msg"`
}

type jobURI struct {
	ID models.JobID `uri:"id" binding:"required"`
}

func (h Handler) AdminJobsPage(pctx ginext.PreContext) ginext.HTTPResponse {
	var q jobsQuery
	ctx, _, errResp := pctx.Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	return h.renderJobs(ctx, q, "")
}

func (h Handler) AdminJobPage(pctx ginext.PreContext) ginext.HTTPResponse {
	var u jobURI
	var q jobsQuery
	ctx, _, errResp := pctx.URI(&u).Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	return h.renderJobs(ctx, q, u.ID)
}

func (h Handler) renderJobs(ctx context.Context, q jobsQuery, sel models.JobID) ginext.HTTPResponse {
	now := time.Now()
	filter := views.JobsFilter{Type: q.Type, Range: q.Range}
	if filter.Range == "" {
		filter.Range = "24h"
	}

	d := views.AdminJobsData{Filter: filter, Now: now}

	if sel != "" {
		j, err := h.app.DB.GetJob(ctx, sel)
		if err != nil {
			return ginext.Error(err)
		}
		if j == nil {
			if q.Fragment != "" {
				return ginext.Status(http.StatusNotFound)
			}
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		det := &views.JobDetail{JobRow: views.JobRow{Job: *j, TypeLabel: h.app.Jobs.TypeLabel(j.Type), Selected: true}}
		if q.Fragment == "detail" {
			return views.Render(ctx, views.JobHead(*det, filter))
		}
		chunk, err := h.app.Jobs.ReadLog(j.ID, -1, jobLogInitialBytes)
		if err != nil {
			return ginext.Error(err)
		}
		det.Log, det.LogNext, det.LogSkipped = jobs.ParseLogLines(chunk.Text), chunk.Next, chunk.Skipped
		d.Selected = det
	}

	f := db.JobFilter{Since: filter.Since(now), Limit: views.JobListLimit + 1}
	if filter.Type != "" {
		f.Types = []string{filter.Type}
	}
	list, err := h.app.DB.ListJobs(ctx, f)
	if err != nil {
		return ginext.Error(err)
	}
	if len(list) > views.JobListLimit {
		list, d.More = list[:views.JobListLimit], true
	}
	for _, j := range list {
		d.Rows = append(d.Rows, views.JobRow{Job: j, TypeLabel: h.app.Jobs.TypeLabel(j.Type), Selected: j.ID == sel})
	}

	counts, err := h.app.DB.CountActiveJobs(ctx)
	if err != nil {
		return ginext.Error(err)
	}
	failed, err := h.app.DB.CountFailedJobsSince(ctx, now.Add(-24*time.Hour))
	if err != nil {
		return ginext.Error(err)
	}
	d.Counts = views.JobCounts{Running: counts.Running, Queued: counts.Queued, Failed24: failed}

	if q.Fragment == "table" {
		return views.Render(ctx, views.JobsList(d))
	}

	for _, t := range h.app.Jobs.Types() {
		d.Types = append(d.Types, views.JobTypeOption{Value: t.Name, Label: t.Label})
		if t.ManualStart {
			d.ManualTypes = append(d.ManualTypes, views.JobTypeOption{Value: t.Name, Label: t.Label})
		}
	}
	if txt, ok := jobsFlash[q.Msg]; ok {
		d.Flash = txt
	}
	return views.Render(ctx, views.AdminJobsPage(d))
}

type nextForm struct {
	Next string `form:"next"`
}

// jobsRedirect returns to next (only pages below /admin/jobs) with a flash message.
func jobsRedirect(next string, msg string) ginext.HTTPResponse {
	if next != "/admin/jobs" && !strings.HasPrefix(next, "/admin/jobs/") && !strings.HasPrefix(next, "/admin/jobs?") {
		next = "/admin/jobs"
	}
	path, frag, _ := strings.Cut(next, "#")
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	u := path + sep + "msg=" + msg
	if frag != "" {
		u += "#" + frag
	}
	return ginext.Redirect(http.StatusSeeOther, u)
}

func (h Handler) AdminJobCancel(pctx ginext.PreContext) ginext.HTTPResponse {
	var u jobURI
	var f nextForm
	ctx, _, errResp := pctx.URI(&u).Form(&f).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	ok, err := h.app.Jobs.Cancel(ctx, u.ID)
	if err != nil {
		return ginext.Error(err)
	}
	if !ok {
		return jobsRedirect(f.Next, "finished")
	}
	return jobsRedirect(f.Next, "cancelled")
}

func (h Handler) AdminJobRetry(pctx ginext.PreContext) ginext.HTTPResponse {
	var u jobURI
	var f nextForm
	ctx, _, errResp := pctx.URI(&u).Form(&f).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	j, err := h.app.Jobs.Retry(ctx, u.ID, actorID(ctx))
	if err != nil {
		if exerr.IsType(err, yotto.ErrEntityNotFound) {
			return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
		}
		return ginext.Error(err)
	}
	return jobsRedirect("/admin/jobs/"+string(j.ID)+queryOf(f.Next)+"#detail", "retried")
}

func (h Handler) AdminJobStart(pctx ginext.PreContext) ginext.HTTPResponse {
	type form struct {
		Type string `form:"type"`
		Next string `form:"next"`
	}
	var f form
	ctx, _, errResp := pctx.Form(&f).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	j, err := h.app.Jobs.StartManual(ctx, f.Type, actorID(ctx))
	if err != nil {
		return ginext.Error(err)
	}
	return jobsRedirect("/admin/jobs/"+string(j.ID)+queryOf(f.Next)+"#detail", "started")
}

// queryOf keeps the filter query of a jobs URL.
func queryOf(next string) string {
	path, _, _ := strings.Cut(next, "#")
	if i := strings.IndexByte(path, '?'); i >= 0 {
		return path[i:]
	}
	return ""
}

// AdminJobLog serves log text from an offset (offset < 0: the tail) for the live log viewer.
func (h Handler) AdminJobLog(pctx ginext.PreContext) ginext.HTTPResponse {
	type query struct {
		Offset string `form:"offset"`
	}
	var u jobURI
	var q query
	ctx, _, errResp := pctx.URI(&u).Query(&q).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	j, err := h.app.DB.GetJob(ctx, u.ID)
	if err != nil {
		return ginext.Error(err)
	}
	if j == nil {
		return ginext.JSON(http.StatusNotFound, map[string]any{"errorcode": "JOB_NOT_FOUND"})
	}
	off, err := strconv.ParseInt(q.Offset, 10, 64)
	if err != nil {
		off = -1
	}
	chunk, err := h.app.Jobs.ReadLog(u.ID, off, jobLogChunkBytes)
	if err != nil {
		return ginext.Error(err)
	}
	type response struct {
		jobs.LogChunk
		State models.JobState `json:"state"`
	}
	return ginext.JSON(http.StatusOK, response{LogChunk: chunk, State: j.State}).WithHeader("Cache-Control", "no-store")
}

// AdminJobLogRaw serves the whole log file as text.
func (h Handler) AdminJobLogRaw(pctx ginext.PreContext) ginext.HTTPResponse {
	var u jobURI
	ctx, _, errResp := pctx.URI(&u).Start()
	if errResp != nil {
		return *errResp
	}
	defer ctx.Cancel()

	j, err := h.app.DB.GetJob(ctx, u.ID)
	if err != nil {
		return ginext.Error(err)
	}
	if j == nil {
		return views.RenderStatus(ctx, http.StatusNotFound, views.NotFoundPage())
	}
	chunk, err := h.app.Jobs.ReadLog(u.ID, 0, 1<<62)
	if err != nil {
		return ginext.Error(err)
	}
	return ginext.Text(http.StatusOK, chunk.Text).WithHeader("Cache-Control", "no-store")
}
