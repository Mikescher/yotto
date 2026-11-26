// import-tvc replays the historical TVC snapshots of one playlist (<folder>/YYYY_MM_DD_HH_MM.json) into its API state:
// yt_items (first sighting, removal, unavailability) and the title history yt_item_titles.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/apisync"
	"yotto/services/events"
	"yotto/services/tvc"
)

// TVC files were small; anything larger is not a snapshot.
const maxFileBytes = 64 << 20

func main() {
	conf := yotto.Conf
	yotto.Init(conf)

	fs := flag.NewFlagSet("import-tvc", flag.ExitOnError)
	dbPath := fs.String("db", conf.DBPath(), "yotto database (created and migrated if needed)")
	playlist := fs.String("playlist", "", "yotto playlist (ID or full name, e.g. 'Coldmirror / Harry Potter') (required)")
	tz := fs.String("tz", "", "time zone of the file names (IANA, e.g. Europe/Berlin); default: TZ of this process")
	dry := fs.Bool("dry-run", false, "only read and report, write nothing")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: import-tvc <tvc-folder> -playlist ID [-db PATH] [-tz ZONE] [-dry-run]\n\n")
		fmt.Fprintf(fs.Output(), "Replays every snapshot of the folder in chronological order (file name = local time of the legacy\n")
		fmt.Fprintf(fs.Output(), "script). Snapshots older than the stored state are put in front of it, newer ones are replayed onto it\n")
		fmt.Fprintf(fs.Output(), "only while the API sync has never run. A second run changes nothing. Unreadable files are skipped and listed.\n\n")
		fs.PrintDefaults()
	}

	var pos []string
	args := os.Args[1:]
	for {
		_ = fs.Parse(args)
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if len(pos) != 1 || *playlist == "" {
		fs.Usage()
		os.Exit(2)
	}

	loc := time.Local
	if *tz != "" {
		l, err := time.LoadLocation(*tz)
		if err != nil {
			fmt.Fprintf(os.Stderr, "invalid time zone %q: %v\n", *tz, err)
			os.Exit(2)
		}
		loc = l
	}

	ok, err := run(*dbPath, pos[0], *playlist, loc, *dry)
	if err != nil {
		fmt.Fprintf(os.Stderr, "import failed: %v\n", err)
		os.Exit(1)
	}
	if !ok {
		os.Exit(1)
	}
}

func run(dbPath string, dir string, plRef string, loc *time.Location, dry bool) (bool, error) {
	ctx := context.Background()
	start := time.Now()

	d, err := db.Open(ctx, dbPath)
	if err != nil {
		return false, err
	}
	defer func() { _ = d.Close() }()

	pl, err := findPlaylist(ctx, d, plRef)
	if err != nil {
		return false, err
	}

	snaps, broken, err := readFolder(dir, loc)
	if err != nil {
		return false, err
	}
	for _, b := range broken {
		fmt.Printf("%-9s %s\n", "broken", b)
	}

	res, err := apisync.ImportHistory(ctx, d, events.New(d, nil), pl.ID, snaps, dry)
	if err != nil {
		return false, err
	}

	for _, n := range res.Skipped {
		fmt.Printf("%-9s %s: no videos\n", "skipped", n)
	}
	if len(res.Covered) > 0 {
		fmt.Printf("%-9s %d snapshots already in the database (%s … %s)\n", "covered", len(res.Covered), res.Covered[0], res.Covered[len(res.Covered)-1])
	}
	if len(res.AfterSync) > 0 {
		fmt.Printf("%-9s %d snapshots newer than the stored state; the API sync keeps this playlist (%s … %s)\n", "skipped",
			len(res.AfterSync), res.AfterSync[0], res.AfterSync[len(res.AfterSync)-1])
	}

	fmt.Printf("\nplaylist   %s (%s)\n", pl.FullName(), pl.ID)
	fmt.Printf("files      %d snapshots, %d broken\n", len(snaps)+len(broken), len(broken))
	if res.Applied() > 0 {
		fmt.Printf("applied    %d snapshots (%d before, %d after the stored state), %s … %s\n", res.Applied(), res.Prepended, res.Appended,
			res.From.Format("2006-01-02 15:04"), res.To.Format("2006-01-02 15:04"))
		fmt.Printf("changes    +%d added, −%d removed, %d title changes\n", res.Added, res.Removed, res.TitleChanges)
	} else {
		fmt.Printf("applied    nothing, the database already holds this history\n")
	}
	fmt.Printf("state      %d videos: %d listed, %d unavailable, %d removed; %d title rows\n", res.Items, res.Present, res.Unavailable, res.Gone, res.TitleRows)
	switch {
	case dry && res.Changed:
		fmt.Printf("dry run    nothing written\n")
	case res.Changed:
		fmt.Printf("written    %s\n", dbPath)
	}
	fmt.Printf("time       %s\n", time.Since(start).Round(time.Millisecond))
	return len(broken) == 0, nil
}

func findPlaylist(ctx context.Context, d *db.Database, ref string) (models.Playlist, error) {
	pls, err := d.ListPlaylists(ctx)
	if err != nil {
		return models.Playlist{}, err
	}
	for _, p := range pls {
		if string(p.ID) == ref {
			return p, nil
		}
	}
	var hits []models.Playlist
	for _, p := range pls {
		if strings.EqualFold(p.FullName(), ref) || strings.EqualFold(p.Name, ref) {
			hits = append(hits, p)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return models.Playlist{}, fmt.Errorf("no playlist %q", ref)
	}
	ids := make([]string, len(hits))
	for i, p := range hits {
		ids[i] = string(p.ID) + " (" + p.FullName() + ")"
	}
	return models.Playlist{}, fmt.Errorf("playlist %q is ambiguous: %s", ref, strings.Join(ids, ", "))
}

// readFolder parses every snapshot file; unreadable ones are returned as "name: reason".
func readFolder(dir string, loc *time.Location) ([]apisync.HistorySnapshot, []string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && tvc.IsFileName(e.Name()) {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	if len(names) == 0 {
		return nil, nil, fmt.Errorf("no TVC snapshots (YYYY_MM_DD_HH_MM.json) in %s", dir)
	}

	var snaps []apisync.HistorySnapshot
	var broken []string
	for _, n := range names {
		at, ok := tvc.FileTime(n, loc)
		if !ok {
			broken = append(broken, n+": invalid time in the file name")
			continue
		}
		p := filepath.Join(dir, n)
		st, err := os.Stat(p)
		if err != nil {
			broken = append(broken, n+": "+err.Error())
			continue
		}
		if st.Size() > maxFileBytes {
			broken = append(broken, fmt.Sprintf("%s: %d bytes, too large for a snapshot", n, st.Size()))
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			broken = append(broken, n+": "+err.Error())
			continue
		}
		videos, err := tvc.Parse(raw)
		if err != nil {
			reason := err.Error()
			var syntax any
			if jerr := json.Unmarshal(raw, &syntax); jerr != nil {
				reason += ": " + jerr.Error()
			}
			broken = append(broken, n+": "+reason)
			continue
		}
		if bad := invalidEntry(videos); bad != "" {
			broken = append(broken, n+": "+bad)
			continue
		}
		snaps = append(snaps, apisync.HistorySnapshot{Name: n, At: at, Videos: videos})
	}
	return snaps, broken, nil
}

func invalidEntry(videos []tvc.Video) string {
	for i, v := range videos {
		if strings.TrimSpace(v.ID) == "" {
			return fmt.Sprintf("entry %d without id", i)
		}
	}
	return ""
}
