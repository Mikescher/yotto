// import-order reads the youtube-dl-viewer order files (ext_order in the runconf) into the order of the yotto playlists.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"yotto"
	"yotto/db"
	"yotto/services/events"
	"yotto/services/legacy"
	"yotto/services/ordersync"
)

type mapFlags []legacy.PathMapping

func (m *mapFlags) String() string {
	parts := make([]string, len(*m))
	for i, v := range *m {
		parts[i] = v.From + "=" + v.To
	}
	return strings.Join(parts, ",")
}

func (m *mapFlags) Set(v string) error {
	pm, err := legacy.ParsePathMapping(v)
	if err != nil {
		return err
	}
	*m = append(*m, pm)
	return nil
}

func main() {
	conf := yotto.Conf
	yotto.Init(conf)

	var maps mapFlags
	fs := flag.NewFlagSet("import-order", flag.ExitOnError)
	dbPath := fs.String("db", conf.DBPath(), "yotto database (created and migrated if needed)")
	runconf := fs.String("runconf", "", "youtube-dl-viewer runconf whose ext_order entries assign the files to playlists (required)")
	fs.Var(&maps, "map", "rewrite an old container path, OLD=NEW (repeatable), for ext_order and library folders")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: import-order <order-folder> -runconf FILE [-db PATH] [-map OLD=NEW]...\n\n")
		fmt.Fprintf(fs.Output(), "Imports every ext_order file of the runconf into the playlist of the same name (or library folder)\n")
		fmt.Fprintf(fs.Output(), "and enables its order export under the file name. Running it again replaces the order with the file.\n\n")
		fs.PrintDefaults()
	}

	// flags may come before and after the folder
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
	if len(pos) != 1 || *runconf == "" {
		fs.Usage()
		os.Exit(2)
	}

	ok, err := run(*dbPath, pos[0], *runconf, maps)
	if err != nil {
		fmt.Fprintf(os.Stderr, "import failed: %v\n", err)
		os.Exit(1)
	}
	if !ok {
		os.Exit(1)
	}
}

func run(dbPath string, dir string, runconfPath string, maps []legacy.PathMapping) (bool, error) {
	ctx := context.Background()

	text, err := os.ReadFile(runconfPath)
	if err != nil {
		return false, err
	}
	rc, err := legacy.ParseRunconf(string(text))
	if err != nil {
		return false, err
	}

	d, err := db.Open(ctx, dbPath)
	if err != nil {
		return false, err
	}
	defer func() { _ = d.Close() }()

	svc := ordersync.New(d, events.New(d, nil), nil, nil, "")
	res, unassigned, err := legacy.ImportOrders(ctx, d, svc, rc, dir, maps)
	if err != nil {
		return false, err
	}

	allOK := true
	for _, r := range res {
		switch {
		case r.Problem != "":
			allOK = false
			fmt.Printf("%-10s %-30s %s: %s\n", "skipped", r.Name, r.File, r.Problem)
		default:
			action := "imported"
			if r.Unchanged {
				action = "unchanged"
			}
			check := "export identical"
			if !r.Identical {
				check = "EXPORT DIFFERS"
				allOK = false
			}
			fmt.Printf("%-10s %-30s %-16s %5d entries, %d lines, %d unparsable  [%s]\n", action, r.Name, r.Filename, r.Entries, r.Lines, r.Errors, check)
		}
	}
	for _, f := range unassigned {
		fmt.Printf("%-10s %-30s %s\n", "unassigned", "", f)
	}
	fmt.Printf("\n%d order files (db: %s)\n", len(res), dbPath)
	return allOK, nil
}
