package ordersync

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/connections"
	"yotto/services/events"
	"yotto/services/jobs"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

type Service struct {
	db     *db.Database
	events *events.Service
	jobs   *jobs.Service
	conns  *connections.Service

	// <data>/git: working copy "order", key file and known_hosts
	gitDir string

	// serialises everything that touches the working copy
	gitMu sync.Mutex
	// serialises entry changes per playlist (scan append vs. import)
	locks sync.Map

	pushJob *jobs.Type[PushParams]
}

func New(d *db.Database, ev *events.Service, j *jobs.Service, conns *connections.Service, dataDir string) *Service {
	s := &Service{db: d, events: ev, jobs: j, conns: conns, gitDir: filepath.Join(dataDir, "git")}
	if j != nil {
		s.registerJobs(j)
	}
	return s
}

func (s *Service) lock(pid models.PlaylistID) func() {
	lk, _ := s.locks.LoadOrStore(pid, &sync.Mutex{})
	m := lk.(*sync.Mutex)
	m.Lock()
	return m.Unlock
}

func toLines(entries []models.OrderEntry) []Line {
	res := make([]Line, len(entries))
	for i, e := range entries {
		res[i] = Line{Kind: e.Kind, Extractor: e.Extractor, ID: e.EntryID, Date: e.Date, Comment: e.Comment, Raw: e.Raw}
	}
	return res
}

func toEntries(pid models.PlaylistID, first int, lines []Line, addedAt *time.Time) []models.OrderEntry {
	res := make([]models.OrderEntry, len(lines))
	for i, l := range lines {
		res[i] = models.OrderEntry{
			PlaylistID: pid, Line: first + i, Kind: l.Kind,
			Extractor: l.Extractor, EntryID: l.ID, Date: l.Date, Comment: l.Comment, Raw: l.Raw, AddedAt: addedAt,
		}
	}
	return res
}

var eolNames = map[string]string{"": "lf", "\n": "lf", "\r\n": "crlf", "\r": "cr"}

func formatOf(o *models.PlaylistOrder) Format {
	if o == nil {
		return Format{}
	}
	f := Format{BOM: o.SrcBOM, NoFinalEOL: !o.SrcFinalEOL}
	switch o.SrcEOL {
	case "crlf":
		f.EOL = "\r\n"
	case "cr":
		f.EOL = "\r"
	}
	return f
}

// Export renders the order file of a playlist from the database.
func (s *Service) Export(ctx context.Context, pid models.PlaylistID) (string, error) {
	cfg, err := s.db.GetPlaylistOrder(ctx, pid)
	if err != nil {
		return "", err
	}
	entries, err := s.db.ListOrderEntries(ctx, pid)
	if err != nil {
		return "", err
	}
	return Render(toLines(entries), formatOf(cfg)), nil
}

// RankVideos fills OrderRank of the videos of one playlist: by the order lines if there are any (the API sync keeps
// them in YouTube order), else by the YouTube position of an enabled API sync, else by first appearance.
func (s *Service) RankVideos(ctx context.Context, pid models.PlaylistID, vids []models.VideoListItem) error {
	entries, err := s.db.ListOrderEntries(ctx, pid)
	if err != nil {
		return err
	}
	if !hasEntryLines(entries) {
		cfg, err := s.db.GetPlaylistAPISync(ctx, pid)
		if err != nil {
			return err
		}
		if cfg != nil && cfg.Enabled {
			keys, err := s.db.YTSortKeys(ctx, pid, cfg.ReverseOrder)
			if err != nil {
				return err
			}
			RankByAPI(keys, vids)
			return nil
		}
	}
	Rank(entries, vids)
	return nil
}

func hasEntryLines(entries []models.OrderEntry) bool {
	for _, e := range entries {
		if e.Kind == models.OrderLineEntry {
			return true
		}
	}
	return false
}

type ImportResult struct {
	Lines   int
	Entries int
	Errors  int
	// Unchanged: the database already held exactly this file under this name
	Unchanged bool
}

// Import replaces the order of a playlist with the file content and enables the export under filename.
func (s *Service) Import(ctx context.Context, pid models.PlaylistID, filename string, text string, actor *models.AccountID) (ImportResult, error) {
	if err := ValidateFilename(filename); err != nil {
		return ImportResult{}, err
	}
	defer s.lock(pid)()

	lines := Parse(text)
	format := DetectFormat(text)
	res := ImportResult{Lines: len(lines)}
	for _, l := range lines {
		switch l.Kind {
		case models.OrderLineEntry:
			res.Entries++
		case models.OrderLineError:
			res.Errors++
		}
	}

	cur, err := s.db.GetPlaylistOrder(ctx, pid)
	if err != nil {
		return res, err
	}
	old, err := s.db.ListOrderEntries(ctx, pid)
	if err != nil {
		return res, err
	}
	if cur != nil && cur.Enabled && cur.Filename == filename && formatOf(cur) == format && sameEntries(old, toEntries(pid, 0, lines, nil)) {
		res.Unchanged = true
		return res, nil
	}

	now := time.Now()
	cfg := models.PlaylistOrder{PlaylistID: pid, Enabled: true, Filename: filename, UpdatedAt: now,
		SrcBOM: format.BOM, SrcEOL: eolNames[format.EOL], SrcFinalEOL: !format.NoFinalEOL}
	if err := s.db.ReplaceOrderEntries(ctx, cfg, toEntries(pid, 0, lines, nil), now); err != nil {
		return res, err
	}
	err = s.events.Write(ctx, events.Entry{
		Type:       models.EventOrderImported,
		Text:       fmt.Sprintf("Order imported from %s: %d entries", filename, res.Entries),
		PlaylistID: new(string(pid)),
		AccountID:  actor,
		Details:    map[string]any{"file": filename, "lines": res.Lines, "entries": res.Entries, "errors": res.Errors, "replaced": len(old)},
	})
	return res, err
}

func sameEntries(a []models.OrderEntry, b []models.OrderEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.Line != y.Line || x.Kind != y.Kind || x.Extractor != y.Extractor || x.EntryID != y.EntryID || x.Date != y.Date ||
			x.Comment != y.Comment || deref(x.Raw) != deref(y.Raw) || (x.Raw == nil) != (y.Raw == nil) {
			return false
		}
	}
	return true
}

type AppendedVideo struct {
	ID    models.VideoID `json:"id"`
	Title string         `json:"title"`
	Key   string         `json:"key"`
}

// AppendMissing appends a line for every present video without an entry, like the old viewer after each scan.
// Playlists without entries and without an enabled order module are left alone. With an enabled API sync the new
// lines of videos YouTube lists are placed at their YouTube position instead of the end.
func (s *Service) AppendMissing(ctx context.Context, pid models.PlaylistID) ([]AppendedVideo, error) {
	defer s.lock(pid)()

	cfg, err := s.db.GetPlaylistOrder(ctx, pid)
	if err != nil {
		return nil, err
	}
	entries, err := s.db.ListOrderEntries(ctx, pid)
	if err != nil {
		return nil, err
	}
	if !hasEntryLines(entries) && (cfg == nil || !cfg.Enabled) {
		return nil, nil
	}

	vids, err := s.db.ListVideos(ctx, pid)
	if err != nil {
		return nil, err
	}
	// the old viewer walked the files sorted by lower-cased path
	sort.SliceStable(vids, func(i, j int) bool { return strings.ToLower(vids[i].RelPath) < strings.ToLower(vids[j].RelPath) })

	m := NewMatcher(entries)
	now := time.Now()
	var lines []Line
	var added []AppendedVideo
	next := len(entries)
	if len(entries) > 0 {
		next = entries[len(entries)-1].Line + 1
	}
	for _, v := range vids {
		if v.MissingSince != nil {
			continue
		}
		if _, ok := m.Match(v.Extractor, v.ExtractorID, v.RelPath); ok {
			continue
		}
		l := autoAddLine(v.Extractor, v.ExtractorID, v.RelPath, v.Title, now)
		m.add(l.Extractor, l.ID, next+len(lines))
		lines = append(lines, l)
		added = append(added, AppendedVideo{ID: v.ID, Title: v.Title, Key: l.Extractor + " " + l.ID})
	}
	if len(lines) == 0 {
		return nil, nil
	}
	seq, err := s.apiOrder(ctx, pid)
	if err != nil {
		return nil, err
	}
	move := map[string]bool{}
	for _, l := range lines {
		if strings.EqualFold(l.Extractor, extractorYoutube) {
			move[l.ID] = true
		}
	}
	if len(seq) > 0 && len(move) > 0 {
		all := append(entries, toEntries(pid, next, lines, &now)...)
		placed, _, _ := placeByAPI(all, seq, move)
		renumber(placed)
		if err := s.db.RewriteOrderEntries(ctx, pid, placed, now); err != nil {
			return nil, err
		}
		return added, nil
	}
	if _, err := s.db.AppendOrderEntries(ctx, pid, func(first int) []models.OrderEntry {
		return toEntries(pid, first, lines, &now)
	}, now); err != nil {
		return nil, err
	}
	return added, nil
}

// AfterScan is the library hook: append unknown videos, log them and queue the export if the module is enabled.
func (s *Service) AfterScan(ctx context.Context, r *jobs.Run, pid models.PlaylistID) error {
	added, err := s.AppendMissing(ctx, pid)
	if err != nil || len(added) == 0 {
		return err
	}
	r.Logf("Reihenfolge: %d Videos angehängt", len(added))
	ids := make([]models.VideoID, len(added))
	for i, a := range added {
		ids[i] = a.ID
	}
	if err := s.events.Write(ctx, events.Entry{
		Type:       models.EventOrderAppended,
		Text:       fmt.Sprintf("Order: %d videos appended", len(added)),
		PlaylistID: new(string(pid)),
		Details:    map[string]any{"count": len(added), "items": added},
		Videos:     ids,
	}); err != nil {
		return err
	}
	return s.PushIfEnabled(ctx, pid, jobs.Options{Parent: r})
}

var rexFilename = regexp.MustCompile(`^[^/\\\x00-\x1f]+$`)

// ValidateFilename accepts a plain file name in the repository root.
func ValidateFilename(name string) error {
	if name == "" || !rexFilename.MatchString(name) || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "-") || strings.TrimSpace(name) != name {
		return exerr.New(yotto.ErrValidation, "Order: Dateiname ohne Ordner, z. B. „Favorites.txt“.").Str("filename", name).Build()
	}
	return nil
}
