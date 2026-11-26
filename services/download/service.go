// Package download is the download module of a playlist: its configuration, the download tasks and their
// validation, the health column, and the yt-dlp command line of a task.
package download

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/connections"
	"yotto/services/events"
	"yotto/services/jobs"
	"yotto/services/ytdlp"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const (
	PoolDownload = "download"
	TypePlaylist = "download.playlist"
	// every third day at night, like yt-backup
	DefaultCron = "0 3 */3 * *"
)

type PlaylistParams struct {
	PlaylistID models.PlaylistID `json:"playlist"`
}

type Service struct {
	db     *db.Database
	events *events.Service
	jobs   *jobs.Service
	conns  *connections.Service
	ytdlp  *ytdlp.Service

	playlistJob *jobs.Type[PlaylistParams]
}

func New(d *db.Database, ev *events.Service, j *jobs.Service, conns *connections.Service, yt *ytdlp.Service) *Service {
	s := &Service{db: d, events: ev, jobs: j, conns: conns, ytdlp: yt}
	s.registerJobs(j)
	conns.RegisterUsage(s.usages)
	return s
}

func (s *Service) registerJobs(j *jobs.Service) {
	j.RegisterPool(jobs.Pool{Name: PoolDownload, Label: "Downloads", DefaultParallelism: 1})
	s.playlistJob = jobs.Register(j, jobs.Definition[PlaylistParams]{
		Type:  TypePlaylist,
		Label: "Download",
		Pool:  PoolDownload,
		Describe: func(ctx context.Context, p PlaylistParams) (jobs.Meta, error) {
			pl, err := s.db.GetPlaylist(ctx, p.PlaylistID)
			if err != nil {
				return jobs.Meta{}, err
			}
			if pl == nil {
				return jobs.Meta{}, exerr.New(yotto.ErrEntityNotFound, "playlist not found").Str("playlist", string(p.PlaylistID)).Build()
			}
			return jobs.Meta{Key: TypePlaylist + ":" + string(p.PlaylistID), Title: pl.FullName(), PlaylistID: &p.PlaylistID}, nil
		},
		Run:          s.runPlaylist,
		ReportStatus: true,
	})
}

// ScheduleFor is the schedule of a playlist's downloads.
func ScheduleFor(pid models.PlaylistID, cron string, enabled bool) models.Schedule {
	raw, _ := json.Marshal(PlaylistParams{PlaylistID: pid})
	return models.Schedule{Key: models.DownloadScheduleKey(pid), JobType: TypePlaylist, Params: string(raw), PlaylistID: &pid, Cron: cron, Enabled: enabled}
}

// runPlaylist lists the command lines of the playlist's tasks without running yt-dlp; the download itself
// (archive, temp dir, upload, notifications) is not implemented yet.
func (s *Service) runPlaylist(ctx context.Context, r *jobs.Run, p PlaylistParams) error {
	tasks, err := s.db.ListDownloadTasks(ctx, &p.PlaylistID)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if !t.Enabled {
			continue
		}
		dir := filepath.Join("tmp", string(r.ID()), string(t.ID))
		prog, args, err := s.Command(ctx, t, CommandOptions{ArchiveFile: filepath.Join(dir, "archive.txt"), OutputDir: dir, Simulate: true})
		if err != nil {
			r.Warnf("Task %s: %s", t.Name, jobs.ErrorText(err))
			continue
		}
		r.Logf("Task %s: %s", t.Name, Display(prog, args))
	}
	return jobs.Skip("Der Download-Lauf selbst ist noch nicht umgesetzt; yt-dlp wurde nicht gestartet.")
}

func validationErr(msg string) error {
	return exerr.New(yotto.ErrValidation, msg).Build()
}

// CommandOptions are the per-run parts of a yt-dlp call.
type CommandOptions struct {
	// ArchiveFile is the local copy of the task's archive, OutputDir the empty job directory.
	ArchiveFile string
	OutputDir   string
	Simulate    bool
}

// Command returns program and arguments of one run of task t: the resolved yt-dlp binary, the task's preset,
// the global options of the yt-dlp page and the playlist's YouTube playlist. The arguments may contain the proxy
// secret: log them with Display.
func (s *Service) Command(ctx context.Context, t models.DownloadTask, o CommandOptions) (string, []string, error) {
	pl, err := s.db.GetPlaylist(ctx, t.PlaylistID)
	if err != nil {
		return "", nil, err
	}
	if pl == nil || pl.YoutubePlaylistID == nil || *pl.YoutubePlaylistID == "" {
		return "", nil, exerr.New(yotto.ErrConfig, "Playlist hat keine YouTube-Playlist").Str("task", string(t.ID)).Build()
	}
	preset, err := s.db.GetPreset(ctx, t.PresetID)
	if err != nil {
		return "", nil, err
	}
	if preset == nil {
		return "", nil, exerr.New(yotto.ErrConfig, "Preset fehlt").Str("task", string(t.ID)).Build()
	}
	set, err := s.ytdlp.Settings(ctx)
	if err != nil {
		return "", nil, err
	}
	args, err := ytdlp.BuildArgs(ytdlp.BuildInput{
		PresetArgs:     preset.Args,
		Settings:       set,
		CookiesFile:    s.ytdlp.CookiesFile(),
		ArchiveFile:    o.ArchiveFile,
		OutputDir:      o.OutputDir,
		OutputTemplate: t.OutputTemplate,
		PlaylistID:     *pl.YoutubePlaylistID,
		Simulate:       o.Simulate,
	})
	if err != nil {
		return "", nil, err
	}
	bin, err := s.ytdlp.Binary()
	if err != nil {
		bin = "yt-dlp"
		if o.Simulate {
			return bin, args, nil
		}
		return "", nil, err
	}
	return bin, args, nil
}

// Display is the command line for logs and the UI, secrets replaced.
func Display(program string, args []string) string {
	return jobs.QuoteCommand(program, ytdlp.Redact(args))
}

// Input is the download module as the playlist form edits it: configuration, schedule and the full task list
// (tasks without id are new, stored tasks missing from the list are deleted).
type Input struct {
	Config models.PlaylistDownload
	Cron   string
	Tasks  []models.DownloadTask
}

func (s *Service) usages(ctx context.Context) ([]connections.Usage, error) {
	tasks, err := s.db.ListDownloadTasks(ctx, nil)
	if err != nil {
		return nil, err
	}
	pls, err := s.db.ListPlaylists(ctx)
	if err != nil {
		return nil, err
	}
	names := map[models.PlaylistID]string{}
	for _, p := range pls {
		names[p.ID] = p.FullName()
	}
	var res []connections.Usage
	for _, t := range tasks {
		href := "/admin/playlists/" + string(t.PlaylistID) + "#download"
		label := "Download " + names[t.PlaylistID] + " · " + t.Name
		if t.TargetConnectionID != nil {
			res = append(res, connections.Usage{ConnectionID: *t.TargetConnectionID, Label: label, Href: href})
		}
		if t.ArchiveConnectionID != nil && (t.TargetConnectionID == nil || *t.ArchiveConnectionID != *t.TargetConnectionID) {
			res = append(res, connections.Usage{ConnectionID: *t.ArchiveConnectionID, Label: label + " (Archive)", Href: href})
		}
	}
	return res, nil
}

// TaskSummary is a short description of a task for change events: "name: preset → target".
func TaskSummary(t models.DownloadTask, presetName string, connName string) string {
	target := t.TargetPath
	if t.TargetConnectionID != nil {
		target = connName + ":" + t.TargetPath
	}
	s := t.Name + ": " + presetName + " → " + target + " [" + t.OutputTemplate + "]"
	if !t.Enabled {
		s += " (off)"
	}
	return s
}

func cleanRel(p string) string {
	return strings.Trim(strings.TrimSpace(strings.ReplaceAll(p, "\\", "/")), "/")
}
