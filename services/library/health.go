package library

import (
	"context"
	"time"

	"yotto/models"
	"yotto/services/overview"
)

// HealthModule is the "Bibliothek" column of the overview: scan state per playlist, scan errors and missing folders.
func (s *Service) HealthModule() overview.Module {
	return overview.Module{
		Key:      "library",
		Label:    "Bibliothek",
		Cells:    s.healthCells,
		Problems: s.healthProblems,
		JobTypes: []string{TypeScan},
	}
}

const (
	dirProbeTTL  = 30 * time.Second
	dirProbeWait = 100 * time.Millisecond
	// a folder whose stat has not returned after this long counts as unreachable (hung network mount)
	dirProbeHung = 5 * time.Second
)

type libHealth struct {
	lib     models.PlaylistLibrary
	missing bool
	hung    bool
	state   string
}

func (s *Service) libHealth(ctx context.Context) ([]libHealth, error) {
	libs, err := s.db.ListPlaylistLibraries(ctx)
	if err != nil {
		return nil, err
	}
	states, err := s.ScanStates(ctx)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, l := range libs {
		if l.Enabled {
			paths = append(paths, l.Path)
		}
	}
	stats := s.dirs.StatAll(paths)
	res := make([]libHealth, 0, len(libs))
	for _, l := range libs {
		h := libHealth{lib: l, state: states[l.PlaylistID]}
		if l.Enabled {
			st := stats[l.Path]
			h.hung = st.Busy >= dirProbeHung
			h.missing = h.hung || (!st.Pending && (!st.Value.Exists || !st.Value.IsDir))
		}
		res = append(res, h)
	}
	return res, nil
}

func (s *Service) healthCells(ctx context.Context) (map[models.PlaylistID]overview.Cell, error) {
	list, err := s.libHealth(ctx)
	if err != nil {
		return nil, err
	}
	res := make(map[models.PlaylistID]overview.Cell, len(list))
	for _, h := range list {
		l := h.lib
		c := overview.Cell{Href: "/admin/playlists/" + string(l.PlaylistID) + "#detail", Title: l.Path}
		switch {
		case !l.Enabled:
			c.State, c.Text = overview.CellOff, "aus"
		case h.hung:
			c.State, c.Text, c.Title = overview.CellBad, "Ordner hängt", "Ordner reagiert nicht: "+l.Path
		case h.missing:
			c.State, c.Text, c.Title = overview.CellBad, "Ordner fehlt", "Ordner fehlt: "+l.Path
		case h.state == "running":
			c.State, c.Text = overview.CellRunning, "Scan läuft"
		case h.state == "queued":
			c.State, c.Text = overview.CellRunning, "Scan geplant"
		case l.LastScanAt == nil:
			c.State, c.Text = overview.CellWarn, "nie gescannt"
		case l.LastScanError != nil:
			c.State, c.Text, c.At, c.Title = overview.CellBad, "Fehler", l.LastScanAt, *l.LastScanError
		default:
			c.State, c.Text, c.At = overview.CellOK, "Scan", l.LastScanAt
		}
		res[l.PlaylistID] = c
	}
	return res, nil
}

func (s *Service) healthProblems(ctx context.Context) ([]overview.Problem, error) {
	list, err := s.libHealth(ctx)
	if err != nil {
		return nil, err
	}
	var res []overview.Problem
	for _, h := range list {
		l := h.lib
		if !l.Enabled {
			continue
		}
		p := overview.Problem{
			State:      overview.CellBad,
			PlaylistID: new(l.PlaylistID),
			Href:       "/admin/playlists/" + string(l.PlaylistID) + "#detail",
		}
		switch {
		case h.hung:
			p.Kind, p.Title, p.Detail, p.At = "Ordner hängt", "Bibliotheksordner reagiert nicht", l.Path, l.LastScanAt
		case h.missing:
			p.Kind, p.Title, p.Detail, p.At = "Ordner fehlt", "Bibliotheksordner nicht erreichbar", l.Path, l.LastScanAt
		case l.LastScanError != nil:
			p.Kind, p.Title, p.Detail, p.At = "Scan", "Scan fehlgeschlagen", *l.LastScanError, l.LastScanAt
		default:
			continue
		}
		res = append(res, p)
	}
	return res, nil
}
