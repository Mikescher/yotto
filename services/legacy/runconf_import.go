package legacy

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/playlists"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

// PathMapping rewrites a path of the old container (From) to where the folder is mounted for yotto (To).
type PathMapping struct {
	From string
	To   string
}

func ParsePathMapping(s string) (PathMapping, error) {
	from, to, ok := strings.Cut(s, "=")
	if !ok || !filepath.IsAbs(from) || !filepath.IsAbs(to) {
		return PathMapping{}, exerr.New(yotto.ErrValidation, "path mapping must be OLD=NEW with absolute paths").Str("value", s).Build()
	}
	return PathMapping{From: filepath.Clean(from), To: filepath.Clean(to)}, nil
}

// MapPath applies the mapping with the longest matching prefix (whole path segments only).
func MapPath(p string, maps []PathMapping) string {
	p = filepath.Clean(p)
	sorted := append([]PathMapping(nil), maps...)
	sort.SliceStable(sorted, func(i, j int) bool { return len(sorted[i].From) > len(sorted[j].From) })
	for _, m := range sorted {
		if p == m.From {
			return m.To
		}
		if strings.HasPrefix(p, m.From+"/") {
			return filepath.Join(m.To, p[len(m.From)+1:])
		}
	}
	return p
}

// SplitName turns the runconf name "Group/Name" into group and name; the last segment is the name.
func SplitName(full string) (group string, name string) {
	full = strings.Trim(strings.TrimSpace(full), "/")
	if i := strings.LastIndex(full, "/"); i >= 0 {
		return strings.TrimSpace(full[:i]), strings.TrimSpace(full[i+1:])
	}
	return "", full
}

func MapDisplay(v string) (models.LibraryView, bool) {
	switch v {
	case "0", "grid":
		return models.LibraryViewGrid, true
	case "1", "compact", "2", "tabular":
		return models.LibraryViewCompact, true
	case "3", "detailed":
		return models.LibraryViewDetailed, true
	case "4", "gridx2":
		return models.LibraryViewGridLarge, true
	case "5", "grid_half":
		return models.LibraryViewGridSmall, true
	case "6", "timeline":
		return models.LibraryViewTimeline, true
	}
	return models.LibraryViewGrid, false
}

func MapOrder(v string) (models.LibrarySort, bool) {
	switch v {
	case "0", "date-desc":
		return models.LibrarySortDateDesc, true
	case "1", "date-asc":
		return models.LibrarySortDateAsc, true
	case "2", "title":
		return models.LibrarySortTitle, true
	case "6", "uploader":
		return models.LibrarySortUploader, true
	case "7", "external-desc":
		return models.LibrarySortOrderDesc, true
	case "8", "external-asc":
		return models.LibrarySortOrderAsc, true
	case "9", "random":
		return models.LibrarySortRandom, true
	case "10", "filename-asc", "11", "filename-desc":
		return models.LibrarySortFilename, true
	}
	// category, views, rating have no counterpart
	return models.LibrarySortDateDesc, false
}

func MapWidth(v string) (models.LibraryWidth, bool) {
	switch v {
	case "0", "small":
		return models.LibraryWidthNarrow, true
	case "1", "medium":
		return models.LibraryWidthNormal, true
	case "2", "wide":
		return models.LibraryWidthWide, true
	case "3", "full":
		return models.LibraryWidthFull, true
	}
	return models.LibraryWidthNormal, false
}

func MapVideomode(v string) (models.PlayMode, bool) {
	switch v {
	case "1", "raw-seekable":
		return models.PlayModeFile, true
	case "2", "raw", "4", "download":
		return models.PlayModeDownload, true
	case "3", "transcoded":
		// "auto" plays the file when the browser can and transcodes otherwise
		return models.PlayModeAuto, true
	case "5", "vlc-stream", "6", "vlc-local":
		return models.PlayModeVLC, true
	case "7", "url":
		return models.PlayModeYouTube, true
	}
	return models.PlayModeAuto, false
}

func firstSet(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// LibrarySpec is one runconf path translated to yotto terms.
type LibrarySpec struct {
	Group    string
	Name     string
	Library  models.PlaylistLibrary
	Warnings []string
}

func TranslatePath(rc *Runconf, rp RunconfPath, maps []PathMapping) LibrarySpec {
	spec := LibrarySpec{}
	spec.Group, spec.Name = SplitName(rp.Name)

	lib := models.NewPlaylistLibrary("")
	lib.Path = MapPath(rp.Path, maps)
	lib.TitleFromFilename = rp.UseFilenameAsTitle
	lib.RecursionDepth = rp.Recursion
	lib.FileFilter = rp.Filter

	warn := func(kind string, v string) {
		spec.Warnings = append(spec.Warnings, kind+" '"+v+"' has no counterpart, using the default")
	}
	if v := firstSet(rp.Display, rc.Display); v != "" {
		var ok bool
		if lib.DefaultView, ok = MapDisplay(v); !ok {
			warn("display", v)
		}
	}
	if v := firstSet(rp.Order, rc.Order); v != "" {
		var ok bool
		if lib.DefaultSort, ok = MapOrder(v); !ok {
			warn("order", v)
		}
	}
	if v := firstSet(rp.Width, rc.Width); v != "" {
		var ok bool
		if lib.DefaultWidth, ok = MapWidth(v); !ok {
			warn("width", v)
		}
	}
	if v := firstSet(rp.Videomode, rc.Videomode); v != "" {
		var ok bool
		if lib.DefaultPlayMode, ok = MapVideomode(v); !ok {
			warn("videomode", v)
		}
		// the old cron-convert job pre-transcoded exactly the folders whose default mode was "transcoded"
		lib.PregenTranscodes = v == "transcoded" || v == "3"
	}
	spec.Library = lib
	return spec
}

type ImportAction string

const (
	ImportCreated   ImportAction = "created"
	ImportUpdated   ImportAction = "updated"
	ImportUnchanged ImportAction = "unchanged"
)

type ImportResult struct {
	Spec      LibrarySpec
	Action    ImportAction
	Playlist  models.PlaylistID
	Changed   []string
	PathFound bool
}

// ImportRunconf creates or updates one playlist with library module per runconf path. Playlists are matched by
// group and name, so a second run changes nothing. Fields the runconf does not know (YouTube playlist, manual
// order, switches) are kept on existing playlists.
func ImportRunconf(ctx context.Context, d *db.Database, svc *playlists.Service, rc *Runconf, maps []PathMapping) ([]ImportResult, error) {
	res := make([]ImportResult, 0, len(rc.Paths))
	for _, rp := range rc.Paths {
		spec := TranslatePath(rc, rp, maps)
		r := ImportResult{Spec: spec}
		if fi, err := os.Stat(spec.Library.Path); err == nil && fi.IsDir() {
			r.PathFound = true
		}

		existing, err := d.GetPlaylistByName(ctx, spec.Group, spec.Name)
		if err != nil {
			return nil, err
		}

		if existing == nil {
			p, err := svc.Create(ctx, playlists.Input{Name: spec.Name, Group: spec.Group, Enabled: true, Library: spec.Library}, nil)
			if err != nil {
				return nil, exerr.Wrap(err, "failed to create playlist").Str("name", rp.Name).Build()
			}
			r.Action, r.Playlist = ImportCreated, p.ID
			res = append(res, r)
			continue
		}

		in := playlists.Input{
			Name:    existing.Name,
			Group:   existing.Group,
			Enabled: existing.Enabled,
			Library: spec.Library,
		}
		if existing.YoutubePlaylistID != nil {
			in.YoutubePlaylistID = *existing.YoutubePlaylistID
		}
		if old, err := d.GetPlaylistLibrary(ctx, existing.ID); err != nil {
			return nil, err
		} else if old != nil {
			in.Library.Enabled = old.Enabled
			in.Library.PregenThumbs = old.PregenThumbs
			in.Library.PregenPreviews = old.PregenPreviews
			in.Library.PregenTranscodes = old.PregenTranscodes
		}

		_, changed, err := svc.Update(ctx, existing.ID, in, nil)
		if err != nil {
			return nil, exerr.Wrap(err, "failed to update playlist").Str("name", rp.Name).Build()
		}
		r.Playlist, r.Changed = existing.ID, changed
		r.Action = ImportUnchanged
		if len(changed) > 0 {
			r.Action = ImportUpdated
		}
		res = append(res, r)
	}
	return res, nil
}
