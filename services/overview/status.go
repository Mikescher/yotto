package overview

import (
	"context"

	"yotto/models"
)

// ProblemSource contributes problems that belong to no matrix column (e.g. a missing notification connection).
type ProblemSource func(ctx context.Context) ([]Problem, error)

func (s *Service) RegisterProblemSource(fn ProblemSource) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sources = append(s.sources, fn)
}

// statusTypes are the job types whose results the status tracker keeps; their failures are listed from there.
func (s *Service) statusTypes() []string {
	var res []string
	for _, t := range s.jobs.Types() {
		if t.ReportStatus {
			res = append(res, t.Name)
		}
	}
	return res
}

func ownerOf(mods []Module, jobType string) int {
	for i, m := range mods {
		for _, t := range m.JobTypes {
			if t == jobType {
				return i
			}
		}
	}
	return -1
}

// applyStatus marks overdue module schedules in the matrix and turns failing states into problems. Failing job
// results of a type a module owns are left to that module.
func (s *Service) applyStatus(ctx context.Context, mods []Module, cols []map[models.PlaylistID]Cell) ([]Problem, error) {
	states, err := s.db.ListStatusStates(ctx, true)
	if err != nil {
		return nil, err
	}
	var res []Problem
	for _, st := range states {
		owner := ownerOf(mods, st.JobType)
		p := Problem{State: CellBad, PlaylistID: st.PlaylistID, Title: st.Label, At: &st.Since}
		if st.Error != nil {
			p.Detail = *st.Error
		}
		switch st.Kind {
		case models.StatusKindOverdue:
			p.Kind, p.Href = "Überfällig", "/admin/settings#schedules"
			if owner >= 0 && st.PlaylistID != nil && cols[owner] != nil {
				if c, ok := cols[owner][*st.PlaylistID]; ok && c.State != CellRunning {
					c.State, c.Text, c.Title, c.At = CellBad, "überfällig", p.Detail, &st.Since
					cols[owner][*st.PlaylistID] = c
				}
			}
		case models.StatusKindJob:
			if owner >= 0 {
				continue
			}
			p.Kind = s.jobs.TypeLabel(st.JobType)
			if st.LastJobID != nil {
				p.Href = "/admin/jobs/" + string(*st.LastJobID) + "#detail"
			}
		default:
			p.Kind = "Status"
		}
		res = append(res, p)
	}
	return res, nil
}
