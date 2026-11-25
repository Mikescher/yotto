// import-runconf creates the playlists and library modules of a youtube-dl-viewer runconf in the yotto database.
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
	"yotto/services/playlists"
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
	fs := flag.NewFlagSet("import-runconf", flag.ExitOnError)
	dbPath := fs.String("db", conf.DBPath(), "yotto database (created and migrated if needed)")
	fs.Var(&maps, "map", "rewrite an old container path, OLD=NEW (repeatable), e.g. /data/Youtube=/home/me/Videos/Youtube")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: import-runconf [-db PATH] [-map OLD=NEW]... <runconf>\n\n")
		fs.PrintDefaults()
	}
	_ = fs.Parse(os.Args[1:])
	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}

	if err := run(*dbPath, fs.Arg(0), maps); err != nil {
		fmt.Fprintf(os.Stderr, "import failed: %v\n", err)
		os.Exit(1)
	}
}

func run(dbPath string, runconfPath string, maps []legacy.PathMapping) error {
	ctx := context.Background()

	text, err := os.ReadFile(runconfPath)
	if err != nil {
		return err
	}
	rc, err := legacy.ParseRunconf(string(text))
	if err != nil {
		return err
	}

	d, err := db.Open(ctx, dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()

	ev := events.New(d, nil)
	res, err := legacy.ImportRunconf(ctx, d, playlists.New(d, ev), rc, maps)
	if err != nil {
		return err
	}

	counts := map[legacy.ImportAction]int{}
	for _, r := range res {
		counts[r.Action]++
		name := r.Spec.Name
		if r.Spec.Group != "" {
			name = r.Spec.Group + "/" + name
		}
		line := fmt.Sprintf("%-10s %-45s %s", r.Action, name, r.Spec.Library.Path)
		if len(r.Changed) > 0 {
			line += "  [" + strings.Join(r.Changed, ", ") + "]"
		}
		if !r.PathFound {
			line += "  (folder not found)"
		}
		fmt.Println(line)
		for _, w := range r.Spec.Warnings {
			fmt.Println("           warning: " + w)
		}
	}
	fmt.Printf("\n%d playlists: %d created, %d updated, %d unchanged (db: %s)\n",
		len(res), counts[legacy.ImportCreated], counts[legacy.ImportUpdated], counts[legacy.ImportUnchanged], dbPath)
	return nil
}
