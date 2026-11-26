package legacy

import (
	"context"
	"path"
	"path/filepath"
	"strings"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/download"
	"yotto/services/playlists"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

type YtBackupOptions struct {
	// WebDAV is the connection of the Nextcloud the script reached as rclone remote "nextcloud:".
	WebDAV models.ConnectionID
	// Presets maps config variables to preset names (default DefaultYtBackupPresets).
	Presets map[string]string
	// Enable switches the download module of the touched playlists on; otherwise it keeps its state (new: off).
	Enable bool
	DryRun bool
}

// YtBackupMatch tells how a task found its playlist.
type YtBackupMatch string

const (
	MatchYoutubeID YtBackupMatch = "yt-id"
	MatchFolder    YtBackupMatch = "folder"
	MatchName      YtBackupMatch = "name"
	MatchCreated   YtBackupMatch = "new"
)

type YtBackupAction string

const (
	TaskAdded     YtBackupAction = "added"
	TaskUpdated   YtBackupAction = "updated"
	TaskUnchanged YtBackupAction = "unchanged"
	TaskSkipped   YtBackupAction = "skipped"
)

type YtBackupResult struct {
	Task     YtBackupTask
	Playlist string
	Match    YtBackupMatch
	Action   YtBackupAction
	Preset   string
	// Note explains a skip or a changed YouTube playlist id.
	Note string
}

// plan is the target state of one playlist.
type ytPlan struct {
	id      models.PlaylistID
	name    string
	ytID    string
	libPath string
	created bool
	in      playlists.Input
	touched bool
}

// folderMatch counts the trailing path segments the library folder shares with the Nextcloud folder; "[Raw]" folders
// match the curated library ("Videos/Youtube/Anime[Raw]" → ".../Youtube/Anime").
func folderMatch(libPath string, dir string) int {
	if libPath == "" {
		return 0
	}
	a := strings.Split(strings.Trim(filepath.ToSlash(filepath.Clean(libPath)), "/"), "/")
	b := strings.Split(strings.Trim(strings.TrimSuffix(path.Clean(dir), "[Raw]"), "/"), "/")
	n := 0
	for n < len(a) && n < len(b) && strings.EqualFold(a[len(a)-1-n], b[len(b)-1-n]) {
		n++
	}
	return n
}

// ImportYtBackup turns the tasks of yt-backup into download tasks: a task joins the playlist with its YouTube
// playlist id, else the one whose library folder matches its Nextcloud folder, else the one with its name, else a
// new download-only playlist. Tasks are identified by name within their playlist, so a second import changes nothing.
func ImportYtBackup(ctx context.Context, d *db.Database, pls *playlists.Service, tasks []YtBackupTask, o YtBackupOptions) ([]YtBackupResult, error) {
	conn, err := d.GetConnection(ctx, o.WebDAV)
	if err != nil {
		return nil, err
	}
	if conn == nil || conn.Type != models.ConnectionTypeWebDAV {
		return nil, exerr.New(yotto.ErrValidation, "not a WebDAV connection").Str("connection", string(o.WebDAV)).Build()
	}
	presetMap := o.Presets
	if presetMap == nil {
		presetMap = DefaultYtBackupPresets
	}

	overviews, err := d.ListPlaylistOverviews(ctx)
	if err != nil {
		return nil, err
	}
	var plans []*ytPlan
	for _, ov := range overviews {
		p := &ytPlan{id: ov.ID, name: ov.FullName(), ytID: derefString(ov.YoutubePlaylistID)}
		if ov.Library != nil {
			p.libPath = ov.Library.Path
		}
		plans = append(plans, p)
	}

	var results []YtBackupResult
	for _, t := range tasks {
		r := YtBackupResult{Task: t}
		if t.Func != "dl_yt" {
			r.Action, r.Note = TaskSkipped, "only YouTube playlists (dl_yt) are supported, not "+t.Func
			results = append(results, r)
			continue
		}
		presetName, ok := presetMap[t.Config]
		if !ok {
			return nil, exerr.New(yotto.ErrValidation, "no preset for config $"+t.Config+" (task "+t.Name+")").Build()
		}
		preset, err := d.GetPresetByName(ctx, presetName)
		if err != nil {
			return nil, err
		}
		if preset == nil {
			return nil, exerr.New(yotto.ErrValidation, "preset "+presetName+" does not exist (task "+t.Name+"); the server creates the default presets on start, an import without -dry-run too").Build()
		}
		r.Preset = preset.Name

		plan, match, err := findPlan(ctx, pls, &plans, t)
		if err != nil {
			return nil, err
		}
		r.Match, r.Playlist = match, plan.name
		if plan.ytID == "" {
			plan.ytID = t.PlaylistID
		}
		plan.in.YoutubePlaylistID = plan.ytID
		if o.Enable && !plan.in.Download.Config.Enabled {
			plan.in.Download.Config.Enabled = true
			plan.touched = true
		}

		task := models.DownloadTask{
			Name: t.Name, Enabled: true, PresetID: preset.ID, OutputTemplate: t.Template,
			TargetConnectionID: &o.WebDAV, TargetPath: t.Dir, ArchiveConnectionID: &o.WebDAV, ArchivePath: t.Archive,
		}
		r.Action = TaskAdded
		for i, existing := range plan.in.Download.Tasks {
			if !strings.EqualFold(existing.Name, t.Name) {
				continue
			}
			task.ID, task.Enabled, task.CreatedAt, task.Sort = existing.ID, existing.Enabled, existing.CreatedAt, existing.Sort
			if sameTask(existing, task) {
				r.Action = TaskUnchanged
			} else {
				r.Action = TaskUpdated
				plan.in.Download.Tasks[i] = task
			}
			break
		}
		if r.Action == TaskAdded {
			plan.in.Download.Tasks = append(plan.in.Download.Tasks, task)
		}
		if r.Action != TaskUnchanged {
			plan.touched = true
		}
		results = append(results, r)
	}

	for _, p := range plans {
		if !p.touched {
			continue
		}
		if o.DryRun {
			libs := []string{}
			for _, other := range plans {
				libs = append(libs, other.libPath)
			}
			if err := download.Validate(ctx, d, p.in.Download, p.in.YoutubePlaylistID, download.Scope{Playlist: scopeOf(p), LibraryPaths: libs}); err != nil {
				return results, exerr.Wrap(err, "invalid tasks for "+p.name).Build()
			}
			continue
		}
		if p.created {
			if _, err := pls.Create(ctx, p.in, nil); err != nil {
				return results, exerr.Wrap(err, "failed to create playlist "+p.name).Build()
			}
			continue
		}
		if _, _, err := pls.Update(ctx, p.id, p.in, nil); err != nil {
			return results, exerr.Wrap(err, "failed to update playlist "+p.name).Build()
		}
	}
	return results, nil
}

func findPlan(ctx context.Context, pls *playlists.Service, plans *[]*ytPlan, t YtBackupTask) (*ytPlan, YtBackupMatch, error) {
	load := func(p *ytPlan) error {
		if p.created || p.in.Download != nil {
			return nil
		}
		in, err := pls.LoadInput(ctx, p.id)
		if err != nil {
			return err
		}
		p.in = in
		return nil
	}
	pick := func(p *ytPlan, m YtBackupMatch) (*ytPlan, YtBackupMatch, error) {
		return p, m, load(p)
	}

	for _, p := range *plans {
		if p.ytID == t.PlaylistID {
			return pick(p, MatchYoutubeID)
		}
	}
	var best *ytPlan
	bestN, tie := 0, false
	for _, p := range *plans {
		if p.ytID != "" {
			continue
		}
		n := folderMatch(p.libPath, t.Dir)
		switch {
		case n > bestN:
			best, bestN, tie = p, n, false
		case n == bestN && n > 0:
			tie = true
		}
	}
	if best != nil && !tie {
		return pick(best, MatchFolder)
	}
	for _, p := range *plans {
		if p.ytID == "" && strings.EqualFold(p.name, t.Name) {
			return pick(p, MatchName)
		}
	}

	lib := models.NewPlaylistLibrary("")
	lib.Enabled = false
	p := &ytPlan{name: t.Name, ytID: t.PlaylistID, created: true, in: playlists.Input{
		Name: t.Name, YoutubePlaylistID: t.PlaylistID, Enabled: true, Library: lib,
		Download: &download.Input{Config: models.NewPlaylistDownload(""), Cron: download.DefaultCron},
	}}
	*plans = append(*plans, p)
	return p, MatchCreated, nil
}

func sameTask(a, b models.DownloadTask) bool {
	eq := func(x, y *models.ConnectionID) bool {
		return (x == nil && y == nil) || (x != nil && y != nil && *x == *y)
	}
	return a.Name == b.Name && a.PresetID == b.PresetID && a.OutputTemplate == b.OutputTemplate && eq(a.TargetConnectionID, b.TargetConnectionID) &&
		a.TargetPath == b.TargetPath && eq(a.ArchiveConnectionID, b.ArchiveConnectionID) && a.ArchivePath == b.ArchivePath
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func scopeOf(p *ytPlan) *models.PlaylistID {
	if p.created {
		return nil
	}
	return &p.id
}
