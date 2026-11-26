// import-ytbackup creates the download tasks of the legacy yt-backup script in the yotto database. Only the
// arr_* task blocks are read; proxy, credentials and cookie paths of the script are never touched.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/jobs"
	"yotto/services/legacy"
	"yotto/services/live"
	"yotto/services/playlists"
	"yotto/services/settings"
	"yotto/services/ytdlp"
)

type presetFlags map[string]string

func (m presetFlags) String() string {
	parts := make([]string, 0, len(m))
	for k, v := range m {
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, ",")
}

func (m presetFlags) Set(v string) error {
	k, p, ok := strings.Cut(v, "=")
	if !ok || k == "" || p == "" {
		return fmt.Errorf("expected VAR=PRESET, e.g. mkv=mkv-best")
	}
	m[strings.TrimPrefix(k, "$")] = p
	return nil
}

func main() {
	conf := yotto.Conf
	yotto.Init(conf)

	presets := presetFlags{}
	for k, v := range legacy.DefaultYtBackupPresets {
		presets[k] = v
	}
	fs := flag.NewFlagSet("import-ytbackup", flag.ExitOnError)
	dbPath := fs.String("db", conf.DBPath(), "yotto database (created and migrated if needed)")
	conn := fs.String("webdav-connection", "", "WebDAV connection (id or name) of the Nextcloud the script used as rclone remote \"nextcloud:\"")
	enable := fs.Bool("enable", false, "switch the download module of the touched playlists on (default: new modules stay off)")
	dryRun := fs.Bool("dry-run", false, "only show what would change")
	fs.Var(presets, "preset", "map a config variable of the script to a preset, VAR=PRESET (repeatable; default mkv=mkv-best, webm=webm-best, mp3=mp3)")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: import-ytbackup -webdav-connection ID|NAME [-db PATH] [-enable] [-dry-run] [-preset VAR=PRESET]... <yt-backup script>\n\n")
		fs.PrintDefaults()
	}
	_ = fs.Parse(os.Args[1:])
	if fs.NArg() != 1 || *conn == "" {
		fs.Usage()
		os.Exit(2)
	}

	if err := run(*dbPath, fs.Arg(0), *conn, legacy.YtBackupOptions{Presets: presets, Enable: *enable, DryRun: *dryRun}); err != nil {
		fmt.Fprintf(os.Stderr, "import failed: %v\n", err)
		os.Exit(1)
	}
}

func run(dbPath string, script string, connRef string, o legacy.YtBackupOptions) error {
	ctx := context.Background()

	text, err := os.ReadFile(script)
	if err != nil {
		return err
	}
	tasks, err := legacy.ParseYtBackup(string(text))
	if err != nil {
		return err
	}

	d, err := db.Open(ctx, dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()

	conns, err := d.ListConnections(ctx)
	if err != nil {
		return err
	}
	for _, c := range conns {
		if (string(c.ID) == connRef || c.Name == connRef) && c.Type == models.ConnectionTypeWebDAV {
			o.WebDAV = c.ID
		}
	}
	if o.WebDAV == "" {
		return fmt.Errorf("no WebDAV connection %q", connRef)
	}

	ev := events.New(d, nil)
	pls := playlists.New(d, ev)
	// only stores the download schedules; nothing runs here
	j := jobs.New(d, ev, live.New(), jobs.Config{})
	pls.Schedules = j
	if !o.DryRun {
		// the default presets, as the server creates them on its first start
		if err := ytdlp.New(d, ev, j, settings.New(d, ev), ytdlp.Config{DataDir: filepath.Dir(dbPath)}).Init(ctx); err != nil {
			return err
		}
	}
	res, err := legacy.ImportYtBackup(ctx, d, pls, tasks, o)
	if err != nil {
		return err
	}

	counts := map[legacy.YtBackupAction]int{}
	created := map[string]bool{}
	touched := map[string]bool{}
	for _, r := range res {
		counts[r.Action]++
		if r.Match == legacy.MatchCreated {
			created[r.Playlist] = true
		}
		if r.Action == legacy.TaskAdded || r.Action == legacy.TaskUpdated {
			touched[r.Playlist] = true
		}
		line := fmt.Sprintf("%-10s %-16s → %-32s (%-6s) %-9s %s → %s", r.Action, r.Task.Name, r.Playlist, r.Match, r.Preset, r.Task.Template, r.Task.Dir)
		if r.Note != "" {
			line = fmt.Sprintf("%-10s %-16s %s", r.Action, r.Task.Name, r.Note)
		}
		fmt.Println(line)
	}
	prefix := ""
	if o.DryRun {
		prefix = "dry run, nothing written: "
	}
	fmt.Printf("\n%s%d tasks: %d added, %d updated, %d unchanged, %d skipped; %d playlists touched, %d of them new (db: %s)\n",
		prefix, len(res), counts[legacy.TaskAdded], counts[legacy.TaskUpdated], counts[legacy.TaskUnchanged], counts[legacy.TaskSkipped],
		len(touched), len(created), dbPath)
	return nil
}
