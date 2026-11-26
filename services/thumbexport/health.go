package thumbexport

import (
	"context"
	"fmt"

	"yotto/models"
	"yotto/services/overview"
)

// HealthModule is the "Thumb-Export" column of the overview.
func (s *Service) HealthModule() overview.Module {
	return overview.Module{
		Key:      "thumbexport",
		Label:    "Thumb-Export",
		Cells:    s.healthCells,
		Problems: s.healthProblems,
		JobTypes: []string{TypePlaylist},
	}
}

func (s *Service) healthCells(ctx context.Context) (map[models.PlaylistID]overview.Cell, error) {
	mods, err := s.db.ListPlaylistThumbExports(ctx)
	if err != nil {
		return nil, err
	}
	libs, err := s.db.ListPlaylistLibraries(ctx)
	if err != nil {
		return nil, err
	}
	libOn := map[models.PlaylistID]bool{}
	for _, l := range libs {
		libOn[l.PlaylistID] = l.Enabled
	}
	pending, err := s.db.CountThumbExportPending(ctx)
	if err != nil {
		return nil, err
	}
	active, err := s.jobs.ActiveKeys(ctx, TypePlaylist)
	if err != nil {
		return nil, err
	}
	res := make(map[models.PlaylistID]overview.Cell, len(mods))
	for _, m := range mods {
		c := overview.Cell{Href: href(m.PlaylistID), Title: targetLabel(m) + " · " + m.Mode.Description()}
		st, running := active[playlistKey(m.PlaylistID)]
		n := pending[m.PlaylistID]
		switch {
		case !m.Enabled:
			c.State, c.Text, c.Title = overview.CellOff, "aus", ""
		case !libOn[m.PlaylistID]:
			c.State, c.Text = overview.CellWarn, "Bibliothek aus"
		case running && st == "running":
			c.State, c.Text = overview.CellRunning, "läuft"
		case running:
			c.State, c.Text = overview.CellRunning, "geplant"
		case m.LastError != nil:
			c.State, c.Text, c.Title, c.At = overview.CellBad, "Fehler", *m.LastError, m.LastRunAt
		case n > 0:
			c.State, c.Text = overview.CellWarn, fmt.Sprintf("%d ausstehend", n)
		case m.LastSuccessAt != nil:
			c.State, c.Text, c.At = overview.CellOK, "exportiert", m.LastSuccessAt
		default:
			c.State, c.Text = overview.CellOK, "nichts ausstehend"
		}
		res[m.PlaylistID] = c
	}
	return res, nil
}

func (s *Service) healthProblems(ctx context.Context) ([]overview.Problem, error) {
	mods, err := s.db.ListPlaylistThumbExports(ctx)
	if err != nil {
		return nil, err
	}
	var res []overview.Problem
	for _, m := range mods {
		if !m.Enabled || m.LastError == nil {
			continue
		}
		res = append(res, overview.Problem{
			State: overview.CellBad, Kind: "Thumb-Export", PlaylistID: new(m.PlaylistID),
			Title: "Thumbnail-Export fehlgeschlagen", Detail: *m.LastError, At: m.LastRunAt, Href: href(m.PlaylistID),
		})
	}
	return res, nil
}
