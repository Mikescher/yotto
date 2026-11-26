package download

import (
	"context"
	"fmt"
	"time"

	"yotto/models"
	"yotto/services/overview"
)

// HealthModule is the "Download" column of the overview.
func (s *Service) HealthModule() overview.Module {
	return overview.Module{
		Key:      "download",
		Label:    "Download",
		Cells:    s.healthCells,
		Problems: s.healthProblems,
		JobTypes: []string{TypePlaylist},
	}
}

func downloadHref(pid models.PlaylistID) string {
	return "/admin/playlists/" + string(pid) + "#download"
}

type moduleState struct {
	pl      models.Playlist
	cfg     models.PlaylistDownload
	tasks   []models.DownloadTask
	problem string
	// latest run / success / error over the enabled tasks
	lastRun     *time.Time
	lastSuccess *time.Time
	lastError   *string
	errTask     string
}

// ConfigProblem is a missing piece that keeps an enabled module from running, "" if none.
func ConfigProblem(pl models.Playlist, tasks []models.DownloadTask) string {
	enabled := 0
	for _, t := range tasks {
		if t.Enabled {
			enabled++
		}
	}
	switch {
	case pl.YoutubePlaylistID == nil || *pl.YoutubePlaylistID == "":
		return "keine YouTube-Playlist"
	case enabled == 0:
		return "kein aktiver Task"
	}
	return ""
}

func (s *Service) states(ctx context.Context) ([]moduleState, error) {
	mods, err := s.db.ListPlaylistDownloads(ctx)
	if err != nil {
		return nil, err
	}
	tasks, err := s.db.ListDownloadTasks(ctx, nil)
	if err != nil {
		return nil, err
	}
	byPl := map[models.PlaylistID][]models.DownloadTask{}
	for _, t := range tasks {
		byPl[t.PlaylistID] = append(byPl[t.PlaylistID], t)
	}
	var res []moduleState
	for _, m := range mods {
		pl, err := s.db.GetPlaylist(ctx, m.PlaylistID)
		if err != nil {
			return nil, err
		}
		if pl == nil {
			continue
		}
		st := moduleState{pl: *pl, cfg: m, tasks: byPl[m.PlaylistID], problem: ConfigProblem(*pl, byPl[m.PlaylistID])}
		for _, t := range st.tasks {
			if !t.Enabled {
				continue
			}
			if t.LastRunAt != nil && (st.lastRun == nil || t.LastRunAt.After(*st.lastRun)) {
				st.lastRun = t.LastRunAt
			}
			if t.LastSuccessAt != nil && (st.lastSuccess == nil || t.LastSuccessAt.After(*st.lastSuccess)) {
				st.lastSuccess = t.LastSuccessAt
			}
			if t.LastError != nil && st.lastError == nil {
				st.lastError, st.errTask = t.LastError, t.Name
			}
		}
		res = append(res, st)
	}
	return res, nil
}

func (s *Service) healthCells(ctx context.Context) (map[models.PlaylistID]overview.Cell, error) {
	states, err := s.states(ctx)
	if err != nil {
		return nil, err
	}
	active, err := s.jobs.ActiveKeys(ctx, TypePlaylist)
	if err != nil {
		return nil, err
	}
	installed := s.ytdlp.Installed()
	res := make(map[models.PlaylistID]overview.Cell, len(states))
	for _, st := range states {
		c := overview.Cell{Href: downloadHref(st.pl.ID), Title: fmt.Sprintf("%d Tasks", len(st.tasks))}
		_, running := active[TypePlaylist+":"+string(st.pl.ID)]
		switch {
		case !st.cfg.Enabled:
			c.State, c.Text = overview.CellOff, "aus"
		case st.problem != "":
			c.State, c.Text = overview.CellWarn, st.problem
		case !installed:
			c.State, c.Text = overview.CellWarn, "yt-dlp fehlt"
		case running:
			c.State, c.Text = overview.CellRunning, "Download läuft"
		case st.lastError != nil:
			c.State, c.Text, c.Title, c.At = overview.CellBad, "Fehler", st.errTask+": "+*st.lastError, st.lastRun
		case st.lastSuccess != nil:
			c.State, c.Text, c.At = overview.CellOK, "Download", st.lastSuccess
		default:
			c.State, c.Text = overview.CellOK, fmt.Sprintf("%d Tasks bereit", len(st.tasks))
			if len(st.tasks) == 1 {
				c.Text = "1 Task bereit"
			}
		}
		if c.State == overview.CellOK && st.cfg.DryRun {
			c.Text += " · Dry-Run"
		}
		res[st.pl.ID] = c
	}
	return res, nil
}

func (s *Service) healthProblems(ctx context.Context) ([]overview.Problem, error) {
	states, err := s.states(ctx)
	if err != nil {
		return nil, err
	}
	var res []overview.Problem
	for _, st := range states {
		if !st.cfg.Enabled {
			continue
		}
		if st.problem != "" {
			res = append(res, overview.Problem{
				State: overview.CellWarn, Kind: "Download", PlaylistID: new(st.pl.ID),
				Title: "Download unvollständig konfiguriert", Detail: st.problem, Href: downloadHref(st.pl.ID),
			})
			continue
		}
		if st.lastError != nil {
			res = append(res, overview.Problem{
				State: overview.CellBad, Kind: "Download", PlaylistID: new(st.pl.ID),
				Title: "Download fehlgeschlagen", Detail: st.errTask + ": " + *st.lastError, At: st.lastRun, Href: downloadHref(st.pl.ID),
			})
		}
	}
	return res, nil
}
