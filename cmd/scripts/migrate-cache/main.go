// migrate-cache takes the youtube-dl-viewer cache (prev_*.dat, thumb_*.dat, stream_*.webm) over into the yotto
// cache and indexes it in cache_entries. yotto names cache files after the SHA-256 of the video file, so every video
// with legacy files is read completely once (unless its hash is in the database); the hashes are stored, a dry run
// computes them too. Run it while the yotto server is stopped.
package main

import (
	"context"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"yotto"
	"yotto/db"
	"yotto/services/legacy"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/langext"
	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
	"github.com/jmoiron/sqlx"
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

type options struct {
	runconf   string
	legacyDir string
	dbPath    string
	cacheDir  string
	ffmpeg    string
	dryRun    bool
	maps      mapFlags
}

func main() {
	conf := yotto.Conf
	yotto.Init(conf)

	var o options
	fs := flag.NewFlagSet("migrate-cache", flag.ExitOnError)
	fs.StringVar(&o.runconf, "legacy-runconf", "", "youtube-dl-viewer runconf (its --path values are the hashed container paths)")
	fs.StringVar(&o.legacyDir, "legacy-cache", "", "youtube-dl-viewer cache dir")
	fs.StringVar(&o.dbPath, "db", conf.DBPath(), "yotto database")
	fs.StringVar(&o.cacheDir, "cache", conf.CacheDir, "yotto cache dir")
	fs.StringVar(&o.ffmpeg, "ffmpeg", "ffmpeg", "ffmpeg binary")
	fs.BoolVar(&o.dryRun, "dry-run", false, "only print the statistics; change nothing")
	fs.Var(&o.maps, "path-map", "old container path → yotto library path, OLD=NEW (repeatable), e.g. /data/Youtube=/home/me/Videos/Youtube")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: migrate-cache --legacy-runconf FILE --legacy-cache DIR [--db PATH] [--cache DIR] [--path-map OLD=NEW]... [--dry-run]\n\n")
		fs.PrintDefaults()
	}
	_ = fs.Parse(os.Args[1:])
	if o.runconf == "" || o.legacyDir == "" || fs.NArg() != 0 {
		fs.Usage()
		os.Exit(2)
	}

	if err := run(o); err != nil {
		fmt.Fprintf(os.Stderr, "migration failed: %v\n", err)
		os.Exit(1)
	}
}

func run(o options) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	text, err := os.ReadFile(o.runconf)
	if err != nil {
		return err
	}
	rc, err := legacy.ParseRunconf(string(text))
	if err != nil {
		return err
	}
	opt := legacy.CacheMigrateOptions{
		Runconf: rc, Maps: o.maps, LegacyDir: o.legacyDir, CacheDir: o.cacheDir, DryRun: o.dryRun, FFmpeg: o.ffmpeg,
		Logf: func(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) },
	}

	var rep *legacy.CacheMigrateReport
	if o.dryRun {
		q, closeDB, err := openQueryOnly(ctx, o.dbPath)
		if err != nil {
			return err
		}
		defer closeDB()
		rep, err = legacy.MigrateCache(ctx, q, nil, opt)
		if err != nil {
			return err
		}
	} else {
		d, err := db.Open(ctx, o.dbPath)
		if err != nil {
			return err
		}
		defer func() { _ = d.Close() }()
		rep, err = legacy.MigrateCache(ctx, d.SQ(), d, opt)
		if rep != nil {
			printReport(rep, o)
		}
		return err
	}
	printReport(rep, o)
	return nil
}

// openQueryOnly opens the database without migrations and with SQLite's query_only pragma, so a dry run
// cannot write; it fails if the schema predates the hash-keyed cache.
func openQueryOnly(ctx context.Context, path string) (sq.DB, func(), error) {
	if _, err := os.Stat(path); err != nil {
		return nil, nil, exerr.Wrap(err, "database not found").WithType(yotto.ErrConfig).Str("path", path).Build()
	}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(15000)")
	q.Add("_pragma", "query_only(1)")
	xdb, err := sqlx.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, nil, exerr.Wrap(err, "failed to open sqlite").WithType(yotto.ErrDatabase).Str("path", path).Build()
	}
	closeDB := func() { _ = xdb.Close() }
	var n int
	if err := xdb.GetContext(ctx, &n, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('cache_entries', 'video_probes')"); err != nil {
		closeDB()
		return nil, nil, exerr.Wrap(err, "failed to read schema").WithType(yotto.ErrDatabase).Build()
	}
	var hashCol int
	if err := xdb.GetContext(ctx, &hashCol, "SELECT COUNT(*) FROM pragma_table_info('videos') WHERE name = 'file_hash'"); err != nil {
		closeDB()
		return nil, nil, exerr.Wrap(err, "failed to read schema").WithType(yotto.ErrDatabase).Build()
	}
	if n != 2 || hashCol != 1 {
		closeDB()
		return nil, nil, exerr.New(yotto.ErrConfig, "database schema is too old for a dry run; start yotto once or run without --dry-run").Build()
	}
	return sq.NewDB(xdb, sq.DBOptions{RegisterDefaultConverter: langext.PTrue}), closeDB, nil
}

func printReport(r *legacy.CacheMigrateReport, o options) {
	newLabel := "übernommen"
	if r.DryRun {
		newLabel = "würde übern."
		fmt.Println("DRY RUN – nichts wurde verändert")
	}
	fmt.Printf("Legacy-Cache %s → %s\n", o.legacyDir, o.cacheDir)
	fmt.Printf("%d yotto-Videos mit Legacy-Pfad\n", r.Videos)
	h := r.Hash
	stored := ""
	if r.DryRun && h.Files > 0 {
		stored = ", nicht gespeichert"
	}
	fmt.Printf("Prüfsummen: %d berechnet (%s in %s, %s/s%s), %d aus der Datenbank, %d Dateien geändert, %d nicht lesbar\n\n",
		h.Files, legacy.FormatBytes(h.Bytes), h.Duration.Round(time.Millisecond), legacy.FormatBytes(int64(h.Throughput())), stored, h.Reused, h.Changed, h.Failed)

	fmt.Printf("%-14s %8s %10s %12s %10s %12s %11s %10s\n", "Art", "Dateien", "Größe", newLabel, "vorhanden", "übersprungen", "fehlerhaft", "ohne Video")
	for _, k := range legacy.LegacyKinds {
		kr := r.Kinds[k]
		fmt.Printf("%-14s %8d %10s %12d %10d %12d %11d %10d\n", k, kr.Files, legacy.FormatBytes(kr.Bytes), kr.Migrated, kr.Present, kr.SkippedTotal(), kr.Failed, kr.Orphans())
	}
	files, matched := r.Totals()
	quote := 100.0
	if files > 0 {
		quote = float64(matched) * 100 / float64(files)
	}
	fmt.Printf("\nzugeordnet: %d von %d Dateien (%.1f %%), ohne Video: %d, unbekannte Einträge: %d\n", matched, files, quote, len(r.Orphans), len(r.Unknown))
	if r.Copied > 0 {
		fmt.Printf("%d Transcodes kopiert statt verschoben (anderes Dateisystem; Originale bleiben liegen)\n", r.Copied)
	}

	for _, k := range legacy.LegacyKinds {
		reasons := r.Kinds[k].Skipped
		keys := make([]string, 0, len(reasons))
		for key := range reasons {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			fmt.Printf("übersprungen %s: %d × %s\n", k, reasons[key], key)
		}
	}
	if len(r.Failures) > 0 {
		fmt.Println("\nfehlerhaft:")
		for _, f := range r.Failures {
			fmt.Printf("  %s  %s (%s): %s\n", f.File, f.VideoID, f.Title, f.Err)
		}
	}
	printSome("ohne Video", r.Orphans)
	printSome("unbekannt", r.Unknown)
}

func printSome(label string, names []string) {
	if len(names) == 0 {
		return
	}
	const limit = 20
	fmt.Printf("\n%s (%d):\n", label, len(names))
	for i, n := range names {
		if i == limit {
			fmt.Printf("  … %d weitere\n", len(names)-limit)
			break
		}
		fmt.Println("  " + n)
	}
}
