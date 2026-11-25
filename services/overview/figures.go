package overview

import (
	"context"
	"sort"
	"time"

	"yotto/db"
	"yotto/models"
)

// problemJobLimit caps the failed jobs listed as problems.
const problemJobLimit = 10

type Figures struct {
	Playlists    int
	Videos       int64
	MissingFiles int64
	VideoSize    int64
	CacheSize    int64

	JobsRunning   int64
	JobsQueued    int64
	RunningLabels []string
	Failed24h     int64

	PreviewDone  int64
	PreviewTotal int64
}

func (f Figures) PreviewFraction() float64 {
	if f.PreviewTotal == 0 {
		return 0
	}
	return float64(f.PreviewDone) / float64(f.PreviewTotal)
}

func (s *Service) Figures(ctx context.Context, now time.Time) (Figures, error) {
	var f Figures
	pls, err := s.db.ListPlaylistOverviews(ctx)
	if err != nil {
		return f, err
	}
	f.Playlists = len(pls)
	for _, p := range pls {
		f.Videos += p.VideoCount
		f.MissingFiles += p.MissingCount
		f.VideoSize += p.TotalSize
	}
	if f.CacheSize, err = s.db.CacheSize(ctx); err != nil {
		return f, err
	}

	counts, err := s.db.CountActiveJobs(ctx)
	if err != nil {
		return f, err
	}
	f.JobsRunning, f.JobsQueued = counts.Running, counts.Queued
	if counts.Running > 0 {
		running, err := s.db.ListJobs(ctx, db.JobFilter{States: []models.JobState{models.JobStateRunning}, Limit: 20})
		if err != nil {
			return f, err
		}
		seen := map[string]bool{}
		for _, j := range running {
			if l := s.jobs.TypeLabel(j.Type); !seen[l] {
				seen[l] = true
				f.RunningLabels = append(f.RunningLabels, l)
			}
		}
		sort.Strings(f.RunningLabels)
	}
	if f.Failed24h, err = s.db.CountFailedJobsSince(ctx, now.Add(-24*time.Hour)); err != nil {
		return f, err
	}

	if f.PreviewDone, f.PreviewTotal, err = s.db.PreviewCoverage(ctx); err != nil {
		return f, err
	}
	return f, nil
}

// JobProblems lists failed jobs of the last 24 h not resolved by a later run of the same key,
// except the job types a module reports itself.
func (s *Service) JobProblems(ctx context.Context, now time.Time) ([]Problem, error) {
	list, err := s.db.ListOpenJobFailures(ctx, now.Add(-24*time.Hour), s.OwnedJobTypes(), problemJobLimit)
	if err != nil {
		return nil, err
	}
	res := make([]Problem, 0, len(list))
	for _, j := range list {
		p := Problem{
			State:      CellBad,
			Kind:       s.jobs.TypeLabel(j.Type),
			PlaylistID: j.PlaylistID,
			Title:      j.Title,
			At:         j.FinishedAt,
			Href:       "/admin/jobs/" + string(j.ID) + "#detail",
		}
		if j.Error != nil {
			p.Detail = *j.Error
		}
		res = append(res, p)
	}
	return res, nil
}
