package apisync

import (
	"context"
	"fmt"

	"yotto/models"
	"yotto/services/overview"
	"yotto/services/yttv"
)

// HealthModule is the "API-Sync" column of the overview.
func (s *Service) HealthModule() overview.Module {
	return overview.Module{
		Key:      "apisync",
		Label:    "API-Sync",
		Cells:    s.healthCells,
		Problems: s.healthProblems,
		JobTypes: []string{TypeSync},
	}
}

func apisyncHref(pid models.PlaylistID) string {
	return "/admin/playlists/" + string(pid) + "#apisync"
}

// configProblem is a missing piece that keeps an enabled sync from running, "" if none.
func configProblem(pl models.Playlist, a models.PlaylistAPISync) string {
	switch {
	case pl.YoutubePlaylistID == nil || *pl.YoutubePlaylistID == "":
		return "keine YouTube-Playlist"
	case a.ConnectionID == nil:
		return "keine YouTube-Verbindung"
	case a.AccountConnectionID == nil && *pl.YoutubePlaylistID == yttv.WatchLater:
		return "kein YouTube-Konto"
	case a.TVCEnabled && (a.TVCConnectionID == nil || a.TVCFolder == ""):
		return "TVC-Ziel fehlt"
	}
	return ""
}

func (s *Service) healthCells(ctx context.Context) (map[models.PlaylistID]overview.Cell, error) {
	list, err := s.db.ListPlaylistAPISyncs(ctx)
	if err != nil {
		return nil, err
	}
	counts, err := s.db.CountYTItems(ctx)
	if err != nil {
		return nil, err
	}
	active, err := s.jobs.ActiveKeys(ctx, TypeSync)
	if err != nil {
		return nil, err
	}
	res := make(map[models.PlaylistID]overview.Cell, len(list))
	for _, a := range list {
		pl, err := s.db.GetPlaylist(ctx, a.PlaylistID)
		if err != nil {
			return nil, err
		}
		if pl == nil {
			continue
		}
		c := overview.Cell{Href: apisyncHref(a.PlaylistID)}
		if n, ok := counts[a.PlaylistID]; ok {
			c.Title = fmt.Sprintf("%d Videos, %d nicht verfügbar, %d entfernt", n.Present, n.Unavailable, n.Removed)
		}
		_, running := active[TypeSync+":"+string(a.PlaylistID)]
		problem := configProblem(*pl, a)
		switch {
		case !a.Enabled:
			c.State, c.Text = overview.CellOff, "aus"
		case problem != "":
			c.State, c.Text = overview.CellWarn, problem
		case running:
			c.State, c.Text = overview.CellRunning, "Sync läuft"
		case a.LastError != nil:
			c.State, c.Text, c.Title, c.At = overview.CellBad, "Fehler", *a.LastError, a.LastSyncAt
		case a.LastSuccessAt == nil:
			c.State, c.Text = overview.CellWarn, "noch nie"
		default:
			c.State, c.Text, c.At = overview.CellOK, "Sync", a.LastSuccessAt
			if a.DryRun {
				c.Text = "Dry-Run"
			}
		}
		res[a.PlaylistID] = c
	}
	return res, nil
}

func (s *Service) healthProblems(ctx context.Context) ([]overview.Problem, error) {
	list, err := s.db.ListPlaylistAPISyncs(ctx)
	if err != nil {
		return nil, err
	}
	var res []overview.Problem
	for _, a := range list {
		if !a.Enabled {
			continue
		}
		pl, err := s.db.GetPlaylist(ctx, a.PlaylistID)
		if err != nil {
			return nil, err
		}
		if pl == nil {
			continue
		}
		if p := configProblem(*pl, a); p != "" {
			res = append(res, overview.Problem{
				State: overview.CellWarn, Kind: "API-Sync", PlaylistID: new(a.PlaylistID),
				Title: "API-Sync unvollständig konfiguriert", Detail: p, Href: apisyncHref(a.PlaylistID),
			})
			continue
		}
		if a.LastError != nil {
			res = append(res, overview.Problem{
				State: overview.CellBad, Kind: "API-Sync", PlaylistID: new(a.PlaylistID),
				Title: "API-Sync fehlgeschlagen", Detail: *a.LastError, At: a.LastSyncAt, Href: apisyncHref(a.PlaylistID),
			})
		}
	}
	return res, nil
}
