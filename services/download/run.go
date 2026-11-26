package download

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"yotto"
	"yotto/models"
	"yotto/services/connections"
	"yotto/services/events"
	"yotto/services/jobs"
	"yotto/services/notify"
	"yotto/services/ytdlp"

	"git.blackforestbytes.com/BlackForestBytes/goext/cmdext"
	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"github.com/rs/zerolog/log"
)

// TaskRun is one download task inside a running download job.
type TaskRun struct {
	Playlist models.Playlist
	Task     models.DownloadTask
	// Archive is the task's archive as fetched. Entries added before yt-dlp starts are skipped by yt-dlp and written
	// back with the archive (not in a dry run).
	Archive *Archive
	DryRun  bool
	// Dir is the task's working directory below the job directory; yt-dlp writes into Dir/out. It is removed when the
	// job ends.
	Dir string

	afterWrite []func(ctx context.Context)
}

// AfterArchiveWrite registers fn to run once the archive holds the hook's changes: after a successful write-back, or
// when nothing had to be written. It does not run in a dry run, a cancelled run or when yt-dlp could not start.
func (tr *TaskRun) AfterArchiveWrite(fn func(ctx context.Context)) {
	tr.afterWrite = append(tr.afterWrite, fn)
}

// BeforeDownloadFunc runs per task after the archive was fetched and before yt-dlp starts. An error fails the task.
type BeforeDownloadFunc func(ctx context.Context, r *jobs.Run, tr *TaskRun) error

// SetBeforeDownload installs the hook that runs between fetching the archive and starting yt-dlp. Set it before
// the job queue starts.
func (s *Service) SetBeforeDownload(fn BeforeDownloadFunc) {
	s.beforeDownload = fn
}

// maxVideoNotifications per task run; more new videos are announced in one summary message.
const maxVideoNotifications = 25

// archiveWriteTimeout bounds writing the archive back after a cancelled run.
const archiveWriteTimeout = 60 * time.Second

type storedVideo struct {
	VideoID string
	Entry   string
	// Media is the file name of the video or audio file, Files all files of the video (media first).
	Media string
	Files []string
	// Existed: at least one file was already in the target and was left alone.
	Existed bool
}

type taskOutcome struct {
	stored      []storedVideo
	simulated   int
	unavailable int
	discarded   int
}

func (s *Service) jobDir(id models.JobID) string {
	return filepath.Join(s.conf.TmpDir, "download", string(id))
}

func (s *Service) runPlaylist(ctx context.Context, r *jobs.Run, p PlaylistParams) error {
	pl, err := s.db.GetPlaylist(ctx, p.PlaylistID)
	if err != nil {
		return err
	}
	if pl == nil {
		return exerr.New(yotto.ErrEntityNotFound, "playlist not found").Str("playlist", string(p.PlaylistID)).Build()
	}
	cfg, err := s.db.GetPlaylistDownload(ctx, pl.ID)
	if err != nil {
		return err
	}
	if cfg == nil || !cfg.Enabled {
		return jobs.Skip("Download ist für diese Playlist aus")
	}
	all, err := s.db.ListDownloadTasks(ctx, &pl.ID)
	if err != nil {
		return err
	}
	tasks := runOrder(all, p)
	if !p.all() && len(tasks) == 0 {
		return exerr.New(yotto.ErrEntityNotFound, "Der Download-Task gibt es nicht mehr.").Build()
	}
	if len(tasks) == 0 {
		return jobs.Skip("Kein aktiver Download-Task")
	}
	if pl.YoutubePlaylistID == nil || *pl.YoutubePlaylistID == "" {
		return exerr.New(yotto.ErrConfig, "Die Playlist hat keine YouTube-Playlist.").Build()
	}

	dry := r.DryRun(ctx) || cfg.DryRun
	if dry {
		r.Logf("Dry-Run: yt-dlp läuft mit --simulate; nichts wird abgelegt, das Archive bleibt unverändert, keine Benachrichtigung")
	}
	s.cleanTmp(ctx, r)
	jobDir := s.jobDir(r.ID())
	if err := os.MkdirAll(jobDir, 0o755); err != nil {
		return exerr.Wrap(err, "Temp-Verzeichnis nicht anlegbar").WithType(yotto.ErrFilesystem).Str("dir", jobDir).Build()
	}
	defer func() {
		if err := os.RemoveAll(jobDir); err != nil {
			r.Warnf("Temp-Verzeichnis nicht gelöscht: %s", err.Error())
		}
	}()

	var failures []string
	var summary []string
	var changed []models.DownloadTask
	for i, t := range tasks {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.Logf("Task %s (%d/%d)", t.Name, i+1, len(tasks))
		tr := &TaskRun{Playlist: *pl, Task: t, DryRun: dry, Dir: filepath.Join(jobDir, string(t.ID))}
		progress := func(frac *float64, text string) {
			label := t.Name
			if len(tasks) > 1 {
				label = fmt.Sprintf("Task %d/%d", i+1, len(tasks))
			}
			if text != "" {
				label += " · " + text
			}
			if frac == nil {
				r.SetProgress(nil, label)
				return
			}
			total := (float64(i) + *frac) / float64(len(tasks))
			r.SetProgress(&total, label)
		}
		out, kind, terr := s.runTask(ctx, r, tr, *cfg, progress)
		if len(out.stored) > 0 {
			changed = append(changed, t)
		}
		if ctx.Err() != nil {
			if len(changed) > 0 {
				s.rescan(ctx, r, *pl, changed)
			}
			return ctx.Err()
		}
		summary = append(summary, taskSummary(t, out, dry, terr))
		if !dry {
			var errText *string
			if terr != nil {
				errText = new(jobs.ErrorText(terr))
			}
			if err := s.db.SetDownloadTaskResult(context.WithoutCancel(ctx), t.ID, s.now(), errText); err != nil {
				return err
			}
		}
		if terr != nil {
			r.Errorf("Task %s: %s", t.Name, jobs.ErrorText(terr))
			failures = append(failures, t.Name+": "+jobs.ErrorText(terr))
			if kind.Global() && i+1 < len(tasks) {
				r.Warnf("Übrige Tasks übersprungen: derselbe Fehler träfe sie auch")
				break
			}
		}
	}
	r.SetResult(strings.Join(summary, "; "))
	if len(changed) > 0 {
		s.rescan(ctx, r, *pl, changed)
	}
	if len(failures) > 0 {
		return exerr.New(yotto.ErrExternal, strings.Join(failures, " · ")).Build()
	}
	return nil
}

// runOrder returns the tasks of a run: the named ones and, for a playlist run, the enabled ones; oldest last
// success first (never run first).
func runOrder(all []models.DownloadTask, p PlaylistParams) []models.DownloadTask {
	named := p.named()
	var res []models.DownloadTask
	for _, t := range all {
		if slices.Contains(named, t.ID) || (p.all() && t.Enabled) {
			res = append(res, t)
		}
	}
	slices.SortStableFunc(res, func(a, b models.DownloadTask) int {
		switch {
		case a.LastSuccessAt == nil && b.LastSuccessAt == nil:
			return 0
		case a.LastSuccessAt == nil:
			return -1
		case b.LastSuccessAt == nil:
			return 1
		}
		return a.LastSuccessAt.Compare(*b.LastSuccessAt)
	})
	return res
}

func taskSummary(t models.DownloadTask, out taskOutcome, dry bool, err error) string {
	var parts []string
	switch {
	case dry:
		parts = append(parts, fmt.Sprintf("%d neu (Dry-Run)", out.simulated))
	default:
		parts = append(parts, fmt.Sprintf("%d neu", len(out.stored)))
	}
	if out.unavailable > 0 {
		parts = append(parts, fmt.Sprintf("%d nicht verfügbar", out.unavailable))
	}
	if err != nil {
		parts = append(parts, "Fehler")
	}
	return t.Name + ": " + strings.Join(parts, ", ")
}

// CleanTmp removes the working directories of all download jobs; call it before the job queue starts (a killed
// server leaves them behind).
func (s *Service) CleanTmp() {
	root := filepath.Join(s.conf.TmpDir, "download")
	if err := os.RemoveAll(root); err != nil {
		log.Warn().Err(err).Str("dir", root).Msg("Failed to clean download temp directory")
	}
}

// cleanTmp removes the directories of download jobs that no longer run (crash, restart).
func (s *Service) cleanTmp(ctx context.Context, r *jobs.Run) {
	root := filepath.Join(s.conf.TmpDir, "download")
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.Name() == string(r.ID()) {
			continue
		}
		j, err := s.db.GetJob(ctx, models.JobID(e.Name()))
		if err != nil {
			continue
		}
		if j != nil && j.State == models.JobStateRunning {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil {
			r.Warnf("Verwaistes Temp-Verzeichnis %s nicht gelöscht: %s", e.Name(), err.Error())
			continue
		}
		r.Logf("Verwaistes Temp-Verzeichnis %s gelöscht", e.Name())
	}
}

func (s *Service) runTask(ctx context.Context, r *jobs.Run, tr *TaskRun, cfg models.PlaylistDownload, progress func(*float64, string)) (taskOutcome, ErrorKind, error) {
	var out taskOutcome
	outDir := filepath.Join(tr.Dir, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return out, "", exerr.Wrap(err, "Temp-Verzeichnis nicht anlegbar").WithType(yotto.ErrFilesystem).Str("dir", outDir).Build()
	}
	if err := s.checkLocalPaths(ctx, tr.Task); err != nil {
		return out, "", err
	}
	arch, err := s.fetchArchive(ctx, r, tr.Task)
	if err != nil {
		return out, "", err
	}
	tr.Archive = arch
	r.Logf("Archive %s: %d Einträge", locationLabel(tr.Task.ArchiveConnectionID, tr.Task.ArchivePath), arch.Len())
	s.recordArchive(ctx, r, tr.Task, arch)

	if s.beforeDownload != nil {
		if err := s.beforeDownload(ctx, r, tr); err != nil {
			return out, "", err
		}
	}
	base := tr.Archive.Clone()
	archiveFile := filepath.Join(tr.Dir, "archive.txt")
	if err := os.WriteFile(archiveFile, base.Bytes(), 0o644); err != nil {
		return out, "", exerr.Wrap(err, "Archive-Kopie nicht schreibbar").WithType(yotto.ErrFilesystem).Build()
	}
	movedFile := filepath.Join(tr.Dir, "moved.txt")
	prog, args, err := s.Command(ctx, tr.Task, CommandOptions{ArchiveFile: archiveFile, OutputDir: outDir, Simulate: tr.DryRun, MovedFile: movedFile})
	if err != nil {
		return out, "", err
	}

	problems, simulated, exitCode, err := s.execYtdlp(ctx, r, tr.Dir, prog, args, progress)
	if err != nil {
		return out, "", err
	}
	unavailable := map[string]bool{}
	for _, pr := range problems {
		if pr.Kind == KindUnavailable && pr.VideoID != "" {
			unavailable[pr.VideoID] = true
		}
	}
	out.unavailable = len(unavailable)
	if out.unavailable > 0 {
		r.Warnf("%d Videos nicht verfügbar (privat, entfernt oder gesperrt), übersprungen", out.unavailable)
	}
	kind, msg := failure(problems, exitCode)
	var ytErr error
	if kind != "" {
		msg = s.explainCookies(kind, msg)
		ytErr = exerr.New(yotto.ErrExternal, msg).Str("kind", string(kind)).Build()
	}

	if tr.DryRun {
		out.simulated = simulated
		r.Logf("Dry-Run: %d neue Videos würden geladen", simulated)
		return out, kind, ytErr
	}

	working, err := os.ReadFile(archiveFile)
	if err != nil {
		return out, kind, exerr.Wrap(err, "Archive-Kopie nicht lesbar").WithType(yotto.ErrFilesystem).Build()
	}
	entries := base.newEntries(working)
	stored, discarded, storeErr := s.store(ctx, r, tr, outDir, entries, readMoved(movedFile))
	out.stored, out.discarded = stored, discarded

	final := tr.Archive.Clone()
	for _, v := range stored {
		final.Add(v.Entry)
	}
	var archErr error
	if final.Changed() {
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), archiveWriteTimeout)
		var n int
		n, archErr = s.updateArchive(wctx, r, tr.Task, arch, final)
		cancel()
		if archErr == nil {
			r.Logf("Archive zurückgeschrieben: %d neue Einträge", n)
		}
	}
	if archErr == nil {
		if final.Changed() {
			s.recordArchive(context.WithoutCancel(ctx), r, tr.Task, final)
		}
		for _, fn := range tr.afterWrite {
			fn(context.WithoutCancel(ctx))
		}
	}
	s.announce(context.WithoutCancel(ctx), r, tr, cfg, stored)

	switch {
	case storeErr != nil:
		return out, "", storeErr
	case archErr != nil:
		return out, "", archErr
	}
	return out, kind, ytErr
}

// recordArchive stores the archive's video ids for the library, which hides pending entries that were downloaded once.
func (s *Service) recordArchive(ctx context.Context, r *jobs.Run, t models.DownloadTask, a *Archive) {
	if err := s.db.SetDownloadArchiveIDs(ctx, t.ID, a.YouTubeIDs()); err != nil {
		r.Warnf("Archive-Inhalt nicht in der DB vermerkt: %s", err.Error())
	}
}

// checkLocalPaths repeats the save-time check of local targets and archives against the current library folders:
// a library added later may cover a task's folder.
func (s *Service) checkLocalPaths(ctx context.Context, t models.DownloadTask) error {
	if !t.TargetIsLocal() && !t.ArchiveIsLocal() {
		return nil
	}
	libs, err := s.db.ListPlaylistLibraries(ctx)
	if err != nil {
		return err
	}
	paths := make([]string, 0, len(libs))
	for _, l := range libs {
		paths = append(paths, l.Path)
	}
	reserved := append([]string{s.conf.TmpDir}, s.conf.ReservedDirs...)
	for _, loc := range []struct {
		local bool
		label string
		path  string
	}{{t.TargetIsLocal(), "Ziel", t.TargetPath}, {t.ArchiveIsLocal(), "Archive", t.ArchivePath}} {
		if !loc.local {
			continue
		}
		if err := checkLocalWrite(loc.path, paths, reserved); err != nil {
			return exerr.New(yotto.ErrConfig, loc.label+" "+loc.path+" "+exerr.FromError(err).Message).Str("task", string(t.ID)).Build()
		}
	}
	return nil
}

func (s *Service) explainCookies(kind ErrorKind, msg string) string {
	if kind != KindCookies && kind != KindBotCheck {
		return msg
	}
	st := s.ytdlp.Cookies()
	switch {
	case st == nil:
		if kind == KindBotCheck {
			return msg + " Es ist keine Cookies-Datei hinterlegt."
		}
	case st.State == ytdlp.CookiesExpired && st.Info.ExpiresAt != nil:
		return KindMessage(KindCookies) + " Die Anmelde-Cookies sind seit " + st.Info.ExpiresAt.Local().Format("02.01.2006") + " abgelaufen."
	}
	return msg
}

// execYtdlp runs yt-dlp in dir and returns the classified problems, the number of videos a simulation would have
// loaded and the exit code; err only for a cancelled run or a process that could not start.
func (s *Service) execYtdlp(ctx context.Context, r *jobs.Run, dir string, prog string, args []string, progress func(*float64, string)) ([]Problem, int, int, error) {
	r.LogCommand(prog, ytdlp.Redact(args))
	p := newOutputParser(ytdlp.Secrets(args), r.LogOutput, func(item, items int, pct float64) {
		if items <= 0 {
			progress(nil, fmt.Sprintf("%.0f %%", pct))
			return
		}
		f := (float64(max(item-1, 0)) + pct/100) / float64(items)
		progress(&f, fmt.Sprintf("Video %d/%d", item, items))
	})
	defer s.ytdlp.UseBinary(prog)()
	start := s.now()
	res, err := cmdext.Runner(prog).
		Args(args).
		Context(ctx).
		KillProcessGroup().
		InheritEnv().
		Dir(dir).
		DisableOutputBuffering().
		ListenStdout(p.line).
		ListenStderr(p.line).
		Run()
	problems, simulated := p.result()
	switch {
	case ctx.Err() != nil || errors.Is(err, cmdext.ErrCanceled):
		r.Warnf("yt-dlp abgebrochen nach %s", s.now().Sub(start).Round(time.Second))
		if ctx.Err() != nil {
			return nil, 0, 0, ctx.Err()
		}
		return nil, 0, 0, exerr.Wrap(err, "yt-dlp abgebrochen").WithType(yotto.ErrProcess).Build()
	case err != nil:
		return nil, 0, 0, exerr.Wrap(err, "yt-dlp ließ sich nicht starten").WithType(yotto.ErrProcess).Str("program", prog).Build()
	}
	r.Logf("yt-dlp: Exit-Code %d nach %s", res.ExitCode, s.now().Sub(start).Round(time.Second))
	return problems, simulated, res.ExitCode, nil
}

// readMoved reads the after_move report: video id → final media path.
func readMoved(file string) map[string]string {
	res := map[string]string{}
	raw, err := os.ReadFile(file)
	if err != nil {
		return res
	}
	for l := range strings.SplitSeq(string(raw), "\n") {
		if id, p, ok := strings.Cut(strings.TrimRight(l, "\r"), " "); ok && id != "" && p != "" {
			res[id] = p
		}
	}
	return res
}

func locationLabel(conn *models.ConnectionID, p string) string {
	if conn == nil {
		return p
	}
	return "WebDAV:" + p
}

// announce writes a change event per stored video (summarised by the job's batch) and queues the SCN messages.
func (s *Service) announce(ctx context.Context, r *jobs.Run, tr *TaskRun, cfg models.PlaylistDownload, stored []storedVideo) {
	if len(stored) == 0 {
		return
	}
	pid := new(string(tr.Playlist.ID))
	target := locationLabel(tr.Task.TargetConnectionID, tr.Task.TargetPath)
	for _, v := range stored {
		r.Events().Add(events.Entry{
			Type:       models.EventVideoDownloaded,
			Text:       "Downloaded " + v.Media + " (" + tr.Task.Name + ")",
			PlaylistID: pid,
			Details:    map[string]any{"task": tr.Task.Name, "taskId": tr.Task.ID, "youtubeId": v.VideoID, "file": v.Media, "files": v.Files, "target": target, "existed": v.Existed},
		})
	}
	if !cfg.Notify {
		return
	}
	presetName := string(tr.Task.PresetID)
	if p, err := s.db.GetPreset(ctx, tr.Task.PresetID); err == nil && p != nil {
		presetName = p.Name
	}
	ytID := ""
	if tr.Playlist.YoutubePlaylistID != nil {
		ytID = *tr.Playlist.YoutubePlaylistID
	}
	content := "Playlist: " + ytID + "\nDestination: " + target + "\nConfig: " + presetName + "\nFormat: " + tr.Task.OutputTemplate +
		"\nArchive: " + locationLabel(tr.Task.ArchiveConnectionID, tr.Task.ArchivePath) + "\nTask: " + tr.Task.Name
	send := func(n notify.Notification) {
		if _, err := s.notify.Send(ctx, n, jobs.Options{Parent: r}); err != nil {
			r.Warnf("Benachrichtigung nicht eingereiht: %s", jobs.ErrorText(err))
		}
	}
	for i, v := range stored {
		if i == maxVideoNotifications {
			rest := stored[i:]
			names := make([]string, 0, len(rest))
			for _, x := range rest {
				names = append(names, x.Media)
			}
			send(notify.Notification{
				Channel:    notify.ChannelDownload,
				Title:      fmt.Sprintf("Downloaded %d more videos (%s)", len(rest), tr.Task.Name),
				Content:    content + "\n\n" + strings.Join(names, "\n"),
				Key:        "download|" + string(tr.Task.ID) + "|more|" + rest[0].VideoID + "|" + rest[len(rest)-1].VideoID,
				PlaylistID: &tr.Playlist.ID,
			})
			break
		}
		send(notify.Notification{
			Channel:    notify.ChannelDownload,
			Title:      "Downloaded " + trimTitle(v.Media, 100),
			Content:    content + "\nFile: " + v.Media,
			Key:        "download|" + string(tr.Task.ID) + "|" + v.VideoID,
			PlaylistID: &tr.Playlist.ID,
		})
	}
	r.Logf("%d Benachrichtigungen eingereiht", min(len(stored), maxVideoNotifications+1))
}

// trimTitle cuts s to n characters plus "..." like yt-backup's trim.
func trimTitle(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}

// rescan queues a library scan of the playlist and of every library folder the stored files landed in: a local
// target folder that is or contains a library folder, or a library folder ending in the WebDAV target path.
func (s *Service) rescan(ctx context.Context, r *jobs.Run, pl models.Playlist, tasks []models.DownloadTask) {
	ctx = context.WithoutCancel(ctx)
	libs, err := s.db.ListPlaylistLibraries(ctx)
	if err != nil {
		r.Warnf("Rescan: Bibliotheken nicht lesbar: %s", jobs.ErrorText(err))
		return
	}
	for _, l := range libs {
		if !l.Enabled || l.Path == "" {
			continue
		}
		hit := l.PlaylistID == pl.ID
		for _, t := range tasks {
			if TargetHits(t, l.Path) {
				hit = true
			}
		}
		if !hit {
			continue
		}
		if _, err := s.library.EnqueueScan(ctx, l.PlaylistID, jobs.Options{Parent: r}); err != nil {
			r.Warnf("Rescan nicht eingereiht: %s", jobs.ErrorText(err))
			continue
		}
		r.Logf("Scan der Bibliothek %s eingereiht", l.Path)
	}
}

// TargetHits reports whether task t stores its files in the library folder libPath (or a folder containing it): a
// local target folder, or a library folder ending in the WebDAV target path.
func TargetHits(t models.DownloadTask, libPath string) bool {
	lib := filepath.Clean(libPath)
	if t.TargetIsLocal() {
		target := filepath.Clean(t.TargetPath)
		return lib == target || strings.HasPrefix(lib, target+string(filepath.Separator))
	}
	tseg := strings.Split(cleanRel(t.TargetPath), "/")
	lseg := strings.Split(strings.Trim(filepath.ToSlash(lib), "/"), "/")
	if len(tseg) == 0 || tseg[0] == "" || len(lseg) < len(tseg) {
		return false
	}
	return slices.Equal(lseg[len(lseg)-len(tseg):], tseg)
}

func explainWebDAV(err error) error {
	if exerr.IsType(err, yotto.ErrValidation) || exerr.IsType(err, yotto.ErrConfig) || errors.Is(err, context.Canceled) {
		return err
	}
	return exerr.Wrap(err, connections.Explain(models.ConnectionTypeWebDAV, err)).WithType(yotto.ErrExternal).Build()
}
