package legacy

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"sort"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/ordersync"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

type OrderImportResult struct {
	// Name is the runconf name ("Group/Name")
	Name     string
	File     string
	Filename string
	Playlist models.PlaylistID
	ordersync.ImportResult
	// Identical: exporting right after the import reproduces the file byte for byte
	Identical bool
	// Problem is set when the path was skipped (no playlist, no file)
	Problem string
}

// ImportOrders assigns the order files of a runconf (ext_order) to the yotto playlists and imports them. Playlists are
// found by name like ImportRunconf, otherwise by library path. A file is looked up at the mapped ext_order path
// first, then by its name in dir. The repository file name is the base name of ext_order.
// Unassigned are the .txt files in dir no runconf path refers to.
func ImportOrders(ctx context.Context, d *db.Database, svc *ordersync.Service, rc *Runconf, dir string, maps []PathMapping) (res []OrderImportResult, unassigned []string, err error) {
	used := map[string]bool{}
	for _, rp := range rc.Paths {
		if rp.ExtOrder == "" {
			continue
		}
		r := OrderImportResult{Name: rp.Name, Filename: path.Base(filepath.ToSlash(rp.ExtOrder))}

		r.File = MapPath(rp.ExtOrder, maps)
		if _, err := os.Stat(r.File); err != nil {
			r.File = filepath.Join(dir, r.Filename)
		}
		used[filepath.Clean(r.File)] = true

		pid, err := findPlaylist(ctx, d, rp, maps)
		if err != nil {
			return nil, nil, err
		}
		if pid == "" {
			r.Problem = "no playlist with this name or library folder (run import-runconf first)"
			res = append(res, r)
			continue
		}
		r.Playlist = pid

		text, err := os.ReadFile(r.File)
		if errors.Is(err, os.ErrNotExist) {
			r.Problem = "order file not found"
			res = append(res, r)
			continue
		} else if err != nil {
			return nil, nil, exerr.Wrap(err, "failed to read order file").WithType(yotto.ErrFilesystem).Str("file", r.File).Build()
		}

		r.ImportResult, err = svc.Import(ctx, pid, r.Filename, string(text), nil)
		if err != nil {
			return nil, nil, exerr.Wrap(err, "failed to import order file").Str("file", r.File).Build()
		}
		out, err := svc.Export(ctx, pid)
		if err != nil {
			return nil, nil, err
		}
		r.Identical = out == string(text)
		res = append(res, r)
	}

	files, err := filepath.Glob(filepath.Join(dir, "*.txt"))
	if err != nil {
		return nil, nil, exerr.Wrap(err, "failed to list order folder").Build()
	}
	for _, f := range files {
		if !used[filepath.Clean(f)] {
			unassigned = append(unassigned, filepath.Base(f))
		}
	}
	sort.Strings(unassigned)
	return res, unassigned, nil
}

func findPlaylist(ctx context.Context, d *db.Database, rp RunconfPath, maps []PathMapping) (models.PlaylistID, error) {
	group, name := SplitName(rp.Name)
	p, err := d.GetPlaylistByName(ctx, group, name)
	if err != nil {
		return "", err
	}
	if p != nil {
		return p.ID, nil
	}
	libs, err := d.ListPlaylistLibraries(ctx)
	if err != nil {
		return "", err
	}
	want := MapPath(rp.Path, maps)
	for _, l := range libs {
		if filepath.Clean(l.Path) == want {
			return l.PlaylistID, nil
		}
	}
	return "", nil
}
