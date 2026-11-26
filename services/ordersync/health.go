package ordersync

import (
	"context"

	"yotto/models"
	"yotto/services/overview"
)

// HealthModule is the "Order" column of the overview: export state per playlist.
func (s *Service) HealthModule() overview.Module {
	return overview.Module{
		Key:      "order",
		Label:    "Order",
		Cells:    s.healthCells,
		Problems: s.healthProblems,
		JobTypes: []string{TypePush},
	}
}

func orderHref(pid models.PlaylistID) string {
	return "/admin/playlists/" + string(pid) + "#order"
}

func (s *Service) healthCells(ctx context.Context) (map[models.PlaylistID]overview.Cell, error) {
	orders, err := s.db.ListPlaylistOrders(ctx)
	if err != nil {
		return nil, err
	}
	cfg, err := s.RepoConfig(ctx)
	if err != nil {
		return nil, err
	}
	active, err := s.jobs.ActiveKeys(ctx, TypePush)
	if err != nil {
		return nil, err
	}
	res := make(map[models.PlaylistID]overview.Cell, len(orders))
	for _, o := range orders {
		c := overview.Cell{Href: orderHref(o.PlaylistID), Title: o.Filename}
		_, running := active[TypePush+":"+string(o.PlaylistID)]
		if _, all := active[TypePush]; all {
			running = true
		}
		switch {
		case !o.Enabled:
			c.State, c.Text = overview.CellOff, "aus"
		case cfg.Remote == "":
			c.State, c.Text, c.Title = overview.CellWarn, "kein Repo", "Keine Git-Verbindung mit Remote gewählt (Einstellungen → Order-Repository)"
		case running:
			c.State, c.Text = overview.CellRunning, "Commit läuft"
		case o.LastError != nil:
			c.State, c.Text, c.Title = overview.CellBad, "Fehler", *o.LastError
		case o.Pending():
			c.State, c.Text, c.At = overview.CellWarn, "ausstehend", o.ChangedAt
		case o.LastCommitAt != nil:
			c.State, c.Text, c.At = overview.CellOK, "Commit", o.LastCommitAt
		default:
			c.State, c.Text, c.At = overview.CellOK, "aktuell", o.SyncedAt
		}
		res[o.PlaylistID] = c
	}
	return res, nil
}

func (s *Service) healthProblems(ctx context.Context) ([]overview.Problem, error) {
	orders, err := s.db.ListPlaylistOrders(ctx)
	if err != nil {
		return nil, err
	}
	cfg, err := s.RepoConfig(ctx)
	if err != nil {
		return nil, err
	}
	var res []overview.Problem
	missingRepo := false
	for _, o := range orders {
		if !o.Enabled {
			continue
		}
		switch {
		case cfg.Remote == "":
			missingRepo = true
		case o.LastError != nil:
			res = append(res, overview.Problem{
				State: overview.CellBad, Kind: "Order", PlaylistID: new(o.PlaylistID),
				Title: "Order-Export fehlgeschlagen", Detail: *o.LastError, At: o.SyncedAt, Href: orderHref(o.PlaylistID),
			})
		}
	}
	if missingRepo {
		res = append(res, overview.Problem{
			State: overview.CellWarn, Kind: "Order", Title: "Order-Repository nicht konfiguriert",
			Detail: "Playlists mit Order-Export warten auf eine Git-Verbindung (Einstellungen → Order-Repository)", Href: "/admin/settings#order-repo",
		})
	}
	return res, nil
}
