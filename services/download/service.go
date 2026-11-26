// Package download is the download module of a playlist: its configuration, the download tasks and their
// validation, the health column, the yt-dlp command line of a task and the download job.
package download

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/connections"
	"yotto/services/events"
	"yotto/services/httpx"
	"yotto/services/jobs"
	"yotto/services/library"
	"yotto/services/notify"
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
	// TaskID runs only this task, also when it is paused ("Jetzt ausführen" of one task).
	TaskID *models.DownloadTaskID `json:"task,omitempty"`
	// Tasks and All are set when runs were merged in the queue: the named tasks (also when paused), plus the enabled
	// ones if All.
	Tasks []models.DownloadTaskID `json:"tasks,omitempty"`
	All   bool                    `json:"all,omitempty"`
}

// named are the tasks a run names explicitly.
func (p PlaylistParams) named() []models.DownloadTaskID {
	res := slices.Clone(p.Tasks)
	if p.TaskID != nil && !slices.Contains(res, *p.TaskID) {
		res = append([]models.DownloadTaskID{*p.TaskID}, res...)
	}
	return res
}

// all reports whether the run includes every enabled task.
func (p PlaylistParams) all() bool {
	return p.All || len(p.named()) == 0
}

// mergeParams combines a queued run with a new one of the same playlist, so a playlist run arriving while a task run
// waits (or the other way round) loses no task.
func mergeParams(queued, incoming PlaylistParams) (PlaylistParams, bool) {
	names := queued.named()
	for _, id := range incoming.named() {
		if !slices.Contains(names, id) {
			names = append(names, id)
		}
	}
	all := queued.all() || incoming.all()
	changed := all != queued.all() || len(names) != len(queued.named())
	res := PlaylistParams{PlaylistID: queued.PlaylistID}
	switch {
	case len(names) == 0:
	case !all && len(names) == 1:
		res.TaskID = &names[0]
	default:
		res.Tasks, res.All = names, all
	}
	return res, changed
}

type Config struct {
	// TmpDir holds one directory per running download job (<TmpDir>/download/<job id>).
	TmpDir string
	// WebDAVRetry zero value = the WebDAV client's default.
	WebDAVRetry httpx.Backoff
	// ReservedDirs are yotto's own folders (data, cache); local targets and archives must stay outside.
	ReservedDirs []string
}

type Service struct {
	db      *db.Database
	events  *events.Service
	jobs    *jobs.Service
	conns   *connections.Service
	ytdlp   *ytdlp.Service
	notify  *notify.Service
	library *library.Service
	conf    Config
	now     func() time.Time

	beforeDownload BeforeDownloadFunc

	playlistJob *jobs.Type[PlaylistParams]
}

func New(d *db.Database, ev *events.Service, j *jobs.Service, conns *connections.Service, yt *ytdlp.Service, nt *notify.Service, lib *library.Service, conf Config) *Service {
	if abs, err := filepath.Abs(conf.TmpDir); err == nil {
		conf.TmpDir = abs
	}
	s := &Service{db: d, events: ev, jobs: j, conns: conns, ytdlp: yt, notify: nt, library: lib, conf: conf, now: time.Now}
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
			title := pl.FullName()
			if p.TaskID != nil && len(p.Tasks) == 0 {
				t, err := s.db.GetDownloadTask(ctx, *p.TaskID)
				if err != nil {
					return jobs.Meta{}, err
				}
				if t == nil || t.PlaylistID != p.PlaylistID {
					return jobs.Meta{}, exerr.New(yotto.ErrEntityNotFound, "download task not found").Str("task", string(*p.TaskID)).Build()
				}
				title += " · " + t.Name
			} else if names := p.named(); len(names) > 0 {
				tasks, err := s.db.ListDownloadTasks(ctx, &p.PlaylistID)
				if err != nil {
					return jobs.Meta{}, err
				}
				var labels []string
				if p.all() {
					labels = append(labels, "aktive Tasks")
				}
				for _, t := range tasks {
					if slices.Contains(names, t.ID) && (!p.all() || !t.Enabled) {
						labels = append(labels, t.Name)
					}
				}
				title += " · " + strings.Join(labels, ", ")
			}
			// one key for playlist and single-task runs: two runs of a task must never touch its archive at once
			return jobs.Meta{Key: TypePlaylist + ":" + string(p.PlaylistID), Title: title, PlaylistID: &p.PlaylistID}, nil
		},
		Run:          s.runPlaylist,
		ReportStatus: true,
		Merge:        mergeParams,
	})
}

// EnqueueRun queues a download of the playlist's enabled tasks, or of one task. While a run of the playlist is
// queued, the request is merged into it and that run is returned.
func (s *Service) EnqueueRun(ctx context.Context, pid models.PlaylistID, task *models.DownloadTaskID, o jobs.Options) (models.Job, error) {
	j, _, err := s.playlistJob.Enqueue(ctx, PlaylistParams{PlaylistID: pid, TaskID: task}, o)
	return j, err
}

// ScheduleFor is the schedule of a playlist's downloads.
func ScheduleFor(pid models.PlaylistID, cron string, enabled bool) models.Schedule {
	raw, _ := json.Marshal(PlaylistParams{PlaylistID: pid})
	return models.Schedule{Key: models.DownloadScheduleKey(pid), JobType: TypePlaylist, Params: string(raw), PlaylistID: &pid, Cron: cron, Enabled: enabled}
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
	// MovedFile receives the after_move report (see ytdlp.BuildInput).
	MovedFile string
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
		MovedFile:      o.MovedFile,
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
	mods, err := s.db.ListPlaylistDownloads(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range mods {
		if m.DedupConnectionID != nil {
			res = append(res, connections.Usage{ConnectionID: *m.DedupConnectionID, Label: "Auto-Dedup " + names[m.PlaylistID],
				Href: "/admin/playlists/" + string(m.PlaylistID) + "#download"})
		}
	}
	return res, nil
}

// TaskSummary is a short description of a task for change events: "name: preset → target [template] archive …".
// connNames resolves the connections of target and archive.
func TaskSummary(t models.DownloadTask, presetName string, connNames map[models.ConnectionID]string) string {
	loc := func(conn *models.ConnectionID, p string) string {
		if conn == nil {
			return p
		}
		return connNames[*conn] + ":" + p
	}
	s := t.Name + ": " + presetName + " → " + loc(t.TargetConnectionID, t.TargetPath) + " [" + t.OutputTemplate + "] archive " + loc(t.ArchiveConnectionID, t.ArchivePath)
	if !t.Enabled {
		s += " (off)"
	}
	return s
}

func cleanRel(p string) string {
	return strings.Trim(strings.TrimSpace(strings.ReplaceAll(p, "\\", "/")), "/")
}
