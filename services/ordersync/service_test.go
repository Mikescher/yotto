package ordersync

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/connections"
	"yotto/services/events"
)

func setup(t *testing.T) (*db.Database, *Service) {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ev := events.New(d, nil)
	return d, New(d, ev, nil, connections.New(d, ev, connections.Config{DataDir: t.TempDir()}), t.TempDir())
}

func createPlaylist(t *testing.T, d *db.Database, name string) models.PlaylistID {
	t.Helper()
	now := time.Now()
	p := models.Playlist{ID: models.NewPlaylistID(), Name: name, Sort: 10, Enabled: true, CreatedAt: now, UpdatedAt: now}
	if err := d.CreatePlaylist(context.Background(), p, nil); err != nil {
		t.Fatal(err)
	}
	return p.ID
}

func addVideo(t *testing.T, d *db.Database, pid models.PlaylistID, rel string, extractor string, id string, title string, firstSeen time.Time) models.VideoID {
	t.Helper()
	v := models.Video{ID: models.NewVideoID(), PlaylistID: pid, RelPath: rel, Title: title, FirstSeenAt: firstSeen, UpdatedAt: firstSeen, MTime: firstSeen}
	if extractor != "" {
		v.Extractor, v.ExtractorID = &extractor, &id
	}
	if err := db.InsertVideo(context.Background(), d.SQ(), v); err != nil {
		t.Fatal(err)
	}
	return v.ID
}

// Acceptance M3: import followed by an immediate export reproduces the four legacy files byte for byte.
func TestImportExportLegacyFiles(t *testing.T) {
	ctx := context.Background()
	d, svc := setup(t)
	for name, text := range legacyFiles(t) {
		pid := createPlaylist(t, d, strings.TrimSuffix(name, ".txt"))
		res, err := svc.Import(ctx, pid, name, text, nil)
		if err != nil {
			t.Fatal(err)
		}
		if res.Entries == 0 || res.Errors != 0 {
			t.Errorf("%s: %+v", name, res)
		}
		out, err := svc.Export(ctx, pid)
		if err != nil {
			t.Fatal(err)
		}
		if out != text {
			t.Errorf("%s: export differs from the imported file", name)
		}
		again, err := svc.Import(ctx, pid, name, text, nil)
		if err != nil || !again.Unchanged {
			t.Errorf("%s: second import must be a no-op: %+v %v", name, again, err)
		}
	}
}

func TestRankAndAppend(t *testing.T) {
	ctx := context.Background()
	d, svc := setup(t)
	pid := createPlaylist(t, d, "P")
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)

	file := "youtube  bbb\n" +
		"# comment\n" +
		"filename C.mkv\n" +
		"Youtube  aaa\n" +
		"youtube  BBB\n"
	if _, err := svc.Import(ctx, pid, "P.txt", file, nil); err != nil {
		t.Fatal(err)
	}

	a := addVideo(t, d, pid, "a.mkv", "Youtube", "aaa", "A", t0)
	b := addVideo(t, d, pid, "b.mkv", "Youtube", "bbb", "B", t0)
	c := addVideo(t, d, pid, "sub/c.mkv", "", "", "c.mkv", t0)
	n1 := addVideo(t, d, pid, "new1.mkv", "Youtube", "nnn", "New 1", t0.Add(2*time.Hour))
	n2 := addVideo(t, d, pid, "new2.webm", "", "", "Second new", t0.Add(time.Hour))

	vids, err := d.ListLibraryVideos(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RankVideos(ctx, pid, vids); err != nil {
		t.Fatal(err)
	}
	rank := map[models.VideoID]int{}
	for _, v := range vids {
		rank[v.ID] = v.OrderRank
	}
	// c (line 2) < a (line 3) < b (last match, line 4); unmatched by first seen: n2 before n1
	want := []models.VideoID{c, a, b, n2, n1}
	for i, id := range want {
		if rank[id] != i {
			t.Errorf("rank of #%d = %d, want %d (%v)", i, rank[id], i, rank)
		}
	}

	added, err := svc.AppendMissing(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 2 || added[0].ID != n1 || added[1].ID != n2 {
		t.Fatalf("appended: %+v", added)
	}
	if again, err := svc.AppendMissing(ctx, pid); err != nil || len(again) != 0 {
		t.Fatalf("second append: %+v %v", again, err)
	}

	out, err := svc.Export(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 7 {
		t.Fatalf("export:\n%s", out)
	}
	date := `\[\d{4}-\d\d-\d\d \d\d:\d\d\]`
	checks := []string{
		`^youtube  bbb      $`,
		`^# comment$`,
		`^filename C.mkv    $`,
		`^Youtube  aaa      $`,
		`^youtube  BBB      $`,
		`^Youtube  nnn       ` + date + `    // \(auto-add\) New 1 \(new1\.mkv\)$`,
		`^filename new2\.webm ` + date + `    // \(auto-add\) Second new$`,
	}
	for i, re := range checks {
		if !mustMatch(re, lines[i]) {
			t.Errorf("line %d: %q !~ %s", i+1, lines[i], re)
		}
	}

	o, err := d.GetPlaylistOrder(ctx, pid)
	if err != nil || o == nil || !o.Pending() {
		t.Fatalf("order must be pending after append: %+v %v", o, err)
	}
}

func TestAppendSkipsPlaylistsWithoutOrder(t *testing.T) {
	ctx := context.Background()
	d, svc := setup(t)
	pid := createPlaylist(t, d, "P")
	addVideo(t, d, pid, "a.mkv", "Youtube", "aaa", "A", time.Now())
	added, err := svc.AppendMissing(ctx, pid)
	if err != nil || len(added) != 0 {
		t.Fatalf("%+v %v", added, err)
	}
	if err := d.SavePlaylistOrderConfig(ctx, models.PlaylistOrder{PlaylistID: pid, Enabled: true, Filename: "P.txt", UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	added, err = svc.AppendMissing(ctx, pid)
	if err != nil || len(added) != 1 {
		t.Fatalf("enabled module starts an order: %+v %v", added, err)
	}
}

func TestValidate(t *testing.T) {
	for _, ok := range []string{"Favorites.txt", "Anime [Raw].txt"} {
		if ValidateFilename(ok) != nil {
			t.Errorf("%q must be valid", ok)
		}
	}
	for _, bad := range []string{"", "a/b.txt", "../x", ".git", "-x", " a.txt"} {
		if ValidateFilename(bad) == nil {
			t.Errorf("%q must be invalid", bad)
		}
	}
	for _, ok := range []string{"git@example.com:user/repo.git", "ssh://git@example.com:22/x.git", "https://example.com/x.git", "/srv/git/order.git"} {
		if connections.ValidateRemote(ok) != nil {
			t.Errorf("remote %q must be valid", ok)
		}
	}
	for _, bad := range []string{"-uhttps://x", "repo", "a b", "--upload-pack=x", "https://user:secret@example.com/x.git",
		"https://ghp_token@example.com/x.git", "ssh://git:pw@example.com/x.git"} {
		if connections.ValidateRemote(bad) == nil {
			t.Errorf("remote %q must be invalid", bad)
		}
	}
	for _, bad := range []string{"-f", "a..b", "x.lock", "/a", "a b"} {
		if connections.ValidateBranch(bad) == nil {
			t.Errorf("branch %q must be invalid", bad)
		}
	}
}

func TestLineDiff(t *testing.T) {
	cases := []struct {
		a, b       string
		add, remov int
	}{
		{"", "a\nb\n", 2, 0},
		{"a\nb\n", "a\nb\n", 0, 0},
		{"a\nb\nc\n", "a\nc\nd\n", 1, 1},
		{"a\nb\n", "", 0, 2},
		{"x\na\nb\n", "a\nb\ny\nz\n", 2, 1},
	}
	for _, c := range cases {
		add, rem := lineDiff(c.a, c.b)
		if add != c.add || rem != c.remov {
			t.Errorf("%q→%q: +%d/-%d, want +%d/-%d", c.a, c.b, add, rem, c.add, c.remov)
		}
	}
}

// The repository comes from the referenced Git connection; the M3 settings move into one on start.
func TestRepoConfigAndMigration(t *testing.T) {
	ctx := context.Background()
	d, svc := setup(t)
	if cfg, err := svc.RepoConfig(ctx); err != nil || cfg.Remote != "" || cfg.Branch != connections.DefaultBranch {
		t.Fatalf("no connection yet: %+v %v", cfg, err)
	}
	key, err := connections.NewSSHKey()
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[models.SettingKey]string{"order.git_remote": "git@example.com:u/order.git", "order.git_branch": "main", "order.git_ssh_key": key} {
		if err := d.SetSetting(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := svc.MigrateRepoSettings(ctx); err != nil {
			t.Fatal(err)
		}
	}
	list, err := d.ListConnections(ctx)
	if err != nil || len(list) != 1 || list[0].Type != models.ConnectionTypeGit || list[0].Name != "Order-Repo" {
		t.Fatalf("connections: %+v %v", list, err)
	}
	cfg, err := svc.RepoConfig(ctx)
	if err != nil || cfg.Remote != "git@example.com:u/order.git" || cfg.Branch != "main" || cfg.SSHKey != strings.TrimSpace(key) {
		t.Fatalf("repo config: %+v %v", cfg.Remote, err)
	}
	for _, k := range legacyRepoSettings {
		if _, ok, _ := d.GetSetting(ctx, k); ok {
			t.Fatalf("setting %s not removed", k)
		}
	}
	us, err := svc.Usages(ctx)
	if err != nil || len(us) != 1 || us[0].ConnectionID != list[0].ID {
		t.Fatalf("usages: %+v %v", us, err)
	}

	// the key file for ssh is private
	g, err := newGitRepo(nopCommander{}, t.TempDir(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(g.root, "order_ed25519"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", st, err)
	}
	if !strings.Contains(strings.Join(g.env, "\n"), "StrictHostKeyChecking=accept-new") {
		t.Fatal("GIT_SSH_COMMAND missing")
	}
}

// Settings without remote and key are dropped without creating a connection.
func TestMigrateEmptyRepoSettings(t *testing.T) {
	ctx := context.Background()
	d, svc := setup(t)
	if err := d.SetSetting(ctx, "order.git_branch", "master"); err != nil {
		t.Fatal(err)
	}
	if err := svc.MigrateRepoSettings(ctx); err != nil {
		t.Fatal(err)
	}
	if list, _ := d.ListConnections(ctx); len(list) != 0 {
		t.Fatalf("unexpected connection: %+v", list)
	}
	if _, ok, _ := d.GetSetting(ctx, "order.git_branch"); ok {
		t.Fatal("old setting kept")
	}
}

// A file with BOM, CRLF and no final newline is exported unchanged until something is appended.
func TestImportKeepsSourceFormat(t *testing.T) {
	ctx := context.Background()
	d, svc := setup(t)
	pid := createPlaylist(t, d, "P")
	text := "\ufeff# head\r\nyoutube  aaa\r\nyoutube  bbb"
	if _, err := svc.Import(ctx, pid, "P.txt", text, nil); err != nil {
		t.Fatal(err)
	}
	if out, _ := svc.Export(ctx, pid); out != text {
		t.Fatalf("export: %q", out)
	}
	if again, err := svc.Import(ctx, pid, "P.txt", text, nil); err != nil || !again.Unchanged {
		t.Fatalf("same file: %+v %v", again, err)
	}
	lf := "# head\nyoutube  aaa\nyoutube  bbb\n"
	if again, err := svc.Import(ctx, pid, "P.txt", lf, nil); err != nil || again.Unchanged {
		t.Fatalf("same lines, other format must be re-imported: %+v %v", again, err)
	}
	if out, _ := svc.Export(ctx, pid); out != lf {
		t.Fatalf("export: %q", out)
	}
}

// Missing videos are not appended; a returning video is appended once, one that kept its entry not at all.
func TestAppendMissingAndReturningVideos(t *testing.T) {
	ctx := context.Background()
	d, svc := setup(t)
	pid := createPlaylist(t, d, "P")
	if _, err := svc.Import(ctx, pid, "P.txt", "youtube aaa\n", nil); err != nil {
		t.Fatal(err)
	}
	a := addVideo(t, d, pid, "a.mkv", "youtube", "aaa", "A", time.Now())
	b := addVideo(t, d, pid, "b.mkv", "youtube", "bbb", "B", time.Now())
	for _, id := range []models.VideoID{a, b} {
		if err := db.SetVideoMissing(ctx, d.SQ(), id, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if added, err := svc.AppendMissing(ctx, pid); err != nil || len(added) != 0 {
		t.Fatalf("missing videos must not be appended: %+v %v", added, err)
	}
	for _, id := range []models.VideoID{a, b} {
		if err := db.SetVideoPresent(ctx, d.SQ(), id); err != nil {
			t.Fatal(err)
		}
	}
	if added, err := svc.AppendMissing(ctx, pid); err != nil || len(added) != 1 || added[0].ID != b {
		t.Fatalf("returning video without entry: %+v %v", added, err)
	}
	if added, err := svc.AppendMissing(ctx, pid); err != nil || len(added) != 0 {
		t.Fatalf("second scan: %+v %v", added, err)
	}
	out, _ := svc.Export(ctx, pid)
	if strings.Count(out, "aaa") != 1 || strings.Count(out, "bbb") != 1 {
		t.Fatalf("export:\n%s", out)
	}
}
