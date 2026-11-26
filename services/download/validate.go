package download

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/jobs"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const maxTasks = 20

// Validate normalises the module of a playlist with YouTube playlist ytID. libraryPaths are the library folders of
// all playlists (with the edited playlist's new folder): local targets and archives must stay outside of them,
// yotto never writes into a library.
func Validate(ctx context.Context, d *db.Database, in *Input, ytID string, libraryPaths []string) error {
	in.Cron = strings.TrimSpace(in.Cron)
	if in.Cron == "" {
		in.Cron = DefaultCron
	}
	if _, err := jobs.ParseCron(in.Cron); err != nil {
		return validationErr("Download: " + exerr.FromError(err).Message)
	}
	if len(in.Tasks) > maxTasks {
		return validationErr("Download: höchstens 20 Tasks.")
	}
	if in.Config.Enabled {
		if ytID == "" {
			return validationErr("Download braucht eine YouTube-Playlist (Feld oben).")
		}
		if len(in.Tasks) == 0 {
			return validationErr("Download: mindestens ein Task nötig.")
		}
	}
	presets, err := d.ListPresets(ctx)
	if err != nil {
		return err
	}
	presetByID := map[models.PresetID]models.YtdlpPreset{}
	for _, p := range presets {
		presetByID[p.ID] = p
	}
	names := map[string]bool{}
	for i := range in.Tasks {
		t := &in.Tasks[i]
		t.Sort = i
		if err := validateTask(ctx, d, t, presetByID, libraryPaths); err != nil {
			return err
		}
		key := strings.ToLower(t.Name)
		if names[key] {
			return validationErr("Download: zwei Tasks heißen „" + t.Name + "“.")
		}
		names[key] = true
	}
	return nil
}

func validateTask(ctx context.Context, d *db.Database, t *models.DownloadTask, presets map[models.PresetID]models.YtdlpPreset, libraryPaths []string) error {
	p, ok := presets[t.PresetID]
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" && ok {
		t.Name = p.Name
	}
	label := "Download-Task"
	if t.Name != "" {
		label += " „" + t.Name + "“"
	}
	fail := func(msg string) error { return validationErr(label + ": " + msg) }
	if t.Name == "" {
		return fail("Name fehlt.")
	}
	if len([]rune(t.Name)) > 60 || strings.ContainsAny(t.Name, "/\\\n") {
		return fail("Name höchstens 60 Zeichen, ohne „/“.")
	}
	if !ok {
		return fail("Preset fehlt.")
	}

	t.OutputTemplate = strings.TrimSpace(t.OutputTemplate)
	switch tpl := t.OutputTemplate; {
	case tpl == "":
		return fail("Dateiname fehlt, z. B. %(upload_date)s - %(title)s.%(ext)s.")
	case !strings.Contains(tpl, "%(ext)"):
		return fail("Dateiname muss %(ext)s enthalten, sonst fehlt die Dateiendung.")
	case strings.ContainsAny(tpl, "/\\\n"):
		return fail("Dateiname ohne Ordner („/“); die Dateien landen direkt im Zielordner.")
	}

	var err error
	if t.TargetConnectionID, t.TargetPath, err = checkLocation(ctx, d, t.TargetConnectionID, t.TargetPath, false, libraryPaths); err != nil {
		return fail("Ziel: " + exerr.FromError(err).Message)
	}
	if t.ArchiveConnectionID, t.ArchivePath, err = checkLocation(ctx, d, t.ArchiveConnectionID, t.ArchivePath, true, libraryPaths); err != nil {
		return fail("Archive: " + exerr.FromError(err).Message)
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = time.Now()
	}
	return nil
}

// checkLocation normalises a folder (file = false) or file path: local paths absolute and outside every library
// folder, WebDAV paths relative to the connection's base folder.
func checkLocation(ctx context.Context, d *db.Database, conn *models.ConnectionID, p string, file bool, libraryPaths []string) (*models.ConnectionID, string, error) {
	if conn != nil && *conn == "" {
		conn = nil
	}
	if conn == nil {
		p = strings.TrimSpace(p)
		if p == "" {
			return nil, "", validationErr("Pfad fehlt.")
		}
		if !filepath.IsAbs(p) {
			return nil, "", validationErr("lokaler Pfad muss absolut sein (im Container), z. B. /data/Downloads/Musik.")
		}
		p = filepath.Clean(p)
		if file && p == "/" {
			return nil, "", validationErr("Dateipfad erwartet.")
		}
		for _, lib := range libraryPaths {
			if lib == "" {
				continue
			}
			lib = filepath.Clean(lib)
			if p == lib || strings.HasPrefix(p, lib+string(filepath.Separator)) || lib == "/" {
				return nil, "", validationErr("liegt im Bibliotheksordner " + lib + "; yotto schreibt nie in Bibliotheken. Ein eigener Ordner (z. B. „…[Raw]“) oder WebDAV geht.")
			}
		}
		return nil, p, nil
	}
	c, err := d.GetConnection(ctx, *conn)
	if err != nil {
		return nil, "", err
	}
	if c == nil || c.Type != models.ConnectionTypeWebDAV {
		return nil, "", validationErr("Verbindung ist keine WebDAV-Verbindung.")
	}
	p = cleanRel(p)
	if p == "" {
		return nil, "", validationErr("Pfad fehlt (relativ zur WebDAV-Verbindung).")
	}
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return nil, "", validationErr("Pfad ohne „.“-, „..“- oder leere Abschnitte, z. B. Videos/Youtube/Favorites.")
		}
	}
	return conn, p, nil
}
