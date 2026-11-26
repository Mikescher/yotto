package media

import (
	"context"
	"fmt"

	"yotto/db"
	"yotto/models"
	"yotto/services/overview"
)

// HealthModule is the "Medien" column of the overview: thumbnail/preview coverage and failures per playlist.
func (s *Service) HealthModule() overview.Module {
	return overview.Module{Key: "media", Label: "Medien", Cells: s.healthCells}
}

func (s *Service) healthCells(ctx context.Context) (map[models.PlaylistID]overview.Cell, error) {
	libs, err := s.db.ListPlaylistLibraries(ctx)
	if err != nil {
		return nil, err
	}
	cov, err := s.db.ListMediaCoverage(ctx)
	if err != nil {
		return nil, err
	}
	active, err := s.ActivePlaylists(ctx)
	if err != nil {
		return nil, err
	}
	byPL := make(map[models.PlaylistID]int, len(cov))
	for i, c := range cov {
		byPL[c.PlaylistID] = i
	}

	res := make(map[models.PlaylistID]overview.Cell, len(libs))
	for _, l := range libs {
		c := overview.Cell{Href: "/admin/playlists/" + string(l.PlaylistID) + "#detail"}
		var cv db.MediaCoverage
		if i, ok := byPL[l.PlaylistID]; ok {
			cv = cov[i]
		}
		var missing, errs int64
		if l.PregenThumbs {
			missing += cv.Videos - cv.Thumbs - cv.ThumbErrors
			errs += cv.ThumbErrors
		}
		if l.PregenPreviews {
			missing += cv.Videos - cv.Previews - cv.PreviewError
			errs += cv.PreviewError
		}
		c.Title = fmt.Sprintf("%d Videos · %d mit Prüfsumme · %d Thumbnails · %d Previews · %d Fehler", cv.Videos, cv.Hashed, cv.Thumbs, cv.Previews, cv.ThumbErrors+cv.PreviewError)
		switch {
		case !l.Enabled || (!l.PregenThumbs && !l.PregenPreviews):
			c.State, c.Text = overview.CellOff, "aus"
		case active[l.PlaylistID] == "running":
			c.State, c.Text = overview.CellRunning, "läuft"
		case active[l.PlaylistID] == "queued":
			c.State, c.Text = overview.CellRunning, "geplant"
		case errs > 0:
			c.State, c.Text = overview.CellWarn, fmt.Sprintf("%d Fehler", errs)
		case missing > 0:
			c.State, c.Text = overview.CellWarn, fmt.Sprintf("%d fehlen", missing)
		default:
			c.State, c.Text = overview.CellOK, "vollständig"
		}
		res[l.PlaylistID] = c
	}
	return res, nil
}
