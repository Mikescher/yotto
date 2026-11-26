package download

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/jobs"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const maxTasks = 20

// Scope is what a task is checked against besides its own fields.
type Scope struct {
	// Playlist is the edited playlist, nil for a new one. Its stored tasks are replaced by the input.
	Playlist *models.PlaylistID
	// LibraryPaths are the library folders of all playlists (with the edited playlist's new folder).
	LibraryPaths []string
	// ReservedDirs are yotto's own folders (data, cache).
	ReservedDirs []string
}

// Validate normalises the module of a playlist with YouTube playlist ytID. Local targets and archives must stay
// outside of library folders (yotto never writes into a library) and of yotto's own folders; no two tasks may share
// an archive (the second would skip everything the first loaded).
func Validate(ctx context.Context, d *db.Database, in *Input, ytID string, sc Scope) error {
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
	if err := validateDedup(ctx, d, &in.Config); err != nil {
		return err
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
	others, err := d.ListDownloadTasks(ctx, nil)
	if err != nil {
		return err
	}
	archives := map[string]string{}
	for _, o := range others {
		replaced := slices.ContainsFunc(in.Tasks, func(t models.DownloadTask) bool { return t.ID != "" && t.ID == o.ID })
		if !replaced && (sc.Playlist == nil || o.PlaylistID != *sc.Playlist) {
			archives[archiveKey(o)] = "„" + o.Name + "“ einer anderen Playlist"
		}
	}
	names := map[string]bool{}
	for i := range in.Tasks {
		t := &in.Tasks[i]
		t.Sort = i
		if err := validateTask(ctx, d, t, presetByID, sc); err != nil {
			return err
		}
		key := strings.ToLower(t.Name)
		if names[key] {
			return validationErr("Download: zwei Tasks heißen „" + t.Name + "“.")
		}
		names[key] = true
		ak := archiveKey(*t)
		if owner, dup := archives[ak]; dup {
			return validationErr("Download-Task „" + t.Name + "“: dasselbe Archive nutzt schon " + owner + "; jeder Task braucht ein eigenes.")
		}
		archives[ak] = "„" + t.Name + "“"
	}
	return nil
}

// archiveKey identifies an archive location.
func archiveKey(t models.DownloadTask) string {
	if t.ArchiveIsLocal() {
		return "|" + filepath.Clean(t.ArchivePath)
	}
	return string(*t.ArchiveConnectionID) + "|" + cleanRel(t.ArchivePath)
}

func validateTask(ctx context.Context, d *db.Database, t *models.DownloadTask, presets map[models.PresetID]models.YtdlpPreset, sc Scope) error {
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
	if t.TargetConnectionID, t.TargetPath, err = checkLocation(ctx, d, t.TargetConnectionID, t.TargetPath, false, sc); err != nil {
		return fail("Ziel: " + exerr.FromError(err).Message)
	}
	if t.ArchiveConnectionID, t.ArchivePath, err = checkLocation(ctx, d, t.ArchiveConnectionID, t.ArchivePath, true, sc); err != nil {
		return fail("Archive: " + exerr.FromError(err).Message)
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = time.Now()
	}
	return nil
}

// checkLocation normalises a folder (file = false) or file path: local paths absolute and outside every library
// folder and reserved folder, WebDAV paths relative to the connection's base folder.
func checkLocation(ctx context.Context, d *db.Database, conn *models.ConnectionID, p string, file bool, sc Scope) (*models.ConnectionID, string, error) {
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
		if err := checkLocalWrite(p, sc.LibraryPaths, sc.ReservedDirs); err != nil {
			return nil, "", err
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

// checkLocalWrite rejects a local path yotto must not write to: inside a library folder or a reserved folder,
// compared as written and with symlinks resolved.
func checkLocalWrite(p string, libraryPaths []string, reserved []string) error {
	for _, lib := range libraryPaths {
		if lib != "" && PathWithin(p, lib) {
			return validationErr("liegt im Bibliotheksordner " + filepath.Clean(lib) + "; yotto schreibt nie in Bibliotheken. Ein eigener Ordner (z. B. „…[Raw]“) oder WebDAV geht.")
		}
	}
	for _, dir := range reserved {
		if dir != "" && PathWithin(p, dir) {
			return validationErr("liegt in yottos eigenem Ordner " + filepath.Clean(dir) + ".")
		}
	}
	return nil
}

// PathWithin reports whether p is dir or below it, lexically or after resolving symlinks.
func PathWithin(p string, dir string) bool {
	below := func(p, dir string) bool {
		return p == dir || dir == "/" || strings.HasPrefix(p, dir+string(filepath.Separator))
	}
	p, dir = filepath.Clean(p), filepath.Clean(dir)
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	return below(p, dir) || below(resolvePath(p), resolvePath(dir))
}

// resolvePath resolves the symlinks of the longest existing prefix of p.
func resolvePath(p string) string {
	rest := ""
	for cur := p; ; {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// validateDedup checks the auto-dedup settings; an enabled dedup needs an LLM connection.
func validateDedup(ctx context.Context, d *db.Database, c *models.PlaylistDownload) error {
	if c.DedupScope == "" {
		c.DedupScope = models.DedupScopeTarget
	}
	if !c.DedupScope.Valid() {
		return validationErr("Auto-Dedup: unbekannte Vergleichsmenge.")
	}
	if !(c.DedupThreshold >= 0.5 && c.DedupThreshold <= 1) {
		return validationErr("Auto-Dedup: Schwelle zwischen 50 und 100 %.")
	}
	if c.DedupConnectionID == nil {
		if c.DedupEnabled {
			return validationErr("Auto-Dedup braucht eine LLM-Verbindung.")
		}
		return nil
	}
	conn, err := d.GetConnection(ctx, *c.DedupConnectionID)
	if err != nil {
		return err
	}
	if conn == nil || conn.Type != models.ConnectionTypeLLM {
		return validationErr("Auto-Dedup: die gewählte Verbindung ist keine LLM-Verbindung.")
	}
	return nil
}
