package ordersync

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"yotto/db"
	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/cmdext"
)

func mustMatch(re string, s string) bool {
	return regexp.MustCompile(re).MatchString(s)
}

type nopCommander struct{}

func (nopCommander) Command(ctx context.Context, dir string, program string, args ...string) *cmdext.CommandRunner {
	return cmdext.Runner(program).Args(args).Context(ctx).KillProcessGroup().InheritEnv().Dir(dir)
}
func (nopCommander) Logf(string, ...any)  {}
func (nopCommander) Warnf(string, ...any) {}

// testCommander runs git like a job would and lets a test act right before a git subcommand.
type testCommander struct {
	t      *testing.T
	mu     sync.Mutex
	warns  []string
	before map[string]func()
}

func (c *testCommander) Command(ctx context.Context, dir string, program string, args ...string) *cmdext.CommandRunner {
	if len(args) > 0 {
		c.mu.Lock()
		fn := c.before[args[0]]
		delete(c.before, args[0])
		c.mu.Unlock()
		if fn != nil {
			fn()
		}
	}
	c.t.Logf("$ %s %s", program, strings.Join(args, " "))
	return cmdext.Runner(program).Args(args).Context(ctx).KillProcessGroup().InheritEnv().Dir(dir)
}

func (c *testCommander) Logf(format string, args ...any) { c.t.Logf(format, args...) }

func (c *testCommander) Warnf(format string, args ...any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t.Logf("WARN "+format, args...)
	c.warns = append(c.warns, format)
}

// gitT runs git for the test fixture (bare remote, competing clones), independent of the user's git config.
func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=other", "GIT_AUTHOR_EMAIL=other@test", "GIT_COMMITTER_NAME=other", "GIT_COMMITTER_EMAIL=other@test")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newRemote creates a bare repository; files (name → content) become its first commit on master.
func newRemote(t *testing.T, files map[string]string) string {
	t.Helper()
	base := t.TempDir()
	remote := filepath.Join(base, "order.git")
	gitT(t, base, "init", "--bare", "--initial-branch=master", remote)
	if len(files) == 0 {
		return remote
	}
	seed := filepath.Join(base, "seed")
	gitT(t, base, "clone", remote, seed)
	gitT(t, seed, "checkout", "-B", "master")
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(seed, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitT(t, seed, "add", ".")
	gitT(t, seed, "commit", "-m", "initial")
	gitT(t, seed, "push", "origin", "master")
	return remote
}

// competitor clones the remote, changes one file and pushes, like a second writer of the order repository.
func competitor(t *testing.T, remote string, name string, change func(string) string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "other")
	gitT(t, filepath.Dir(dir), "clone", "--branch", "master", remote, dir)
	old, _ := os.ReadFile(filepath.Join(dir, name))
	if err := os.WriteFile(filepath.Join(dir, name), []byte(change(string(old))), 0o644); err != nil {
		t.Fatal(err)
	}
	gitT(t, dir, "commit", "-am", "manual edit of "+name)
	gitT(t, dir, "push", "origin", "master")
}

func remoteFile(t *testing.T, remote string, name string) string {
	t.Helper()
	cmd := exec.Command("git", "--git-dir", remote, "show", "master:"+name)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git show %s: %v", name, err)
	}
	return string(out)
}

func remoteLog(t *testing.T, remote string) []string {
	t.Helper()
	return strings.Split(gitT(t, remote, "log", "--format=%s", "master"), "\n")
}

type pushFixture struct {
	d      *db.Database
	svc    *Service
	remote string
	fav    models.PlaylistID
	shorts models.PlaylistID
	files  map[string]string
}

// newPushFixture puts copies of the legacy Favorites and Shorts files into a temporary bare repository and imports them.
func newPushFixture(t *testing.T) *pushFixture {
	t.Helper()
	ctx := context.Background()
	legacy := legacyFiles(t)
	f := &pushFixture{files: map[string]string{"Favorites.txt": legacy["Favorites.txt"], "Shorts.txt": legacy["Shorts.txt"]}}
	f.d, f.svc = setup(t)
	f.remote = newRemote(t, f.files)
	f.fav = createPlaylist(t, f.d, "Favorites")
	f.shorts = createPlaylist(t, f.d, "Shorts")
	for pid, name := range map[models.PlaylistID]string{f.fav: "Favorites.txt", f.shorts: "Shorts.txt"} {
		if _, err := f.svc.Import(ctx, pid, name, f.files[name], nil); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f *pushFixture) cfg() RepoConfig {
	return RepoConfig{Remote: f.remote, Branch: "master"}
}

func (f *pushFixture) targets(t *testing.T) []pushTarget {
	t.Helper()
	ts, err := f.svc.pushTargets(context.Background(), "")
	if err != nil || len(ts) != 2 {
		t.Fatalf("targets: %+v %v", ts, err)
	}
	return ts
}

func (f *pushFixture) addNew(t *testing.T, id string, title string) {
	t.Helper()
	addVideo(t, f.d, f.fav, "new/"+id+".mkv", "Youtube", id, title, time.Now())
	added, err := f.svc.AppendMissing(context.Background(), f.fav)
	if err != nil || len(added) == 0 {
		t.Fatalf("append: %+v %v", added, err)
	}
}

func changedFiles(res []pushResult) map[string]pushResult {
	m := map[string]pushResult{}
	for _, r := range res {
		if r.Changed {
			m[r.Filename] = r
		}
	}
	return m
}

func TestPushUnchangedImportCommitsNothing(t *testing.T) {
	f := newPushFixture(t)
	cmd := &testCommander{t: t}
	res, err := f.svc.push(context.Background(), cmd, f.cfg(), f.targets(t), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(changedFiles(res)) != 0 {
		t.Fatalf("first export after import must be an empty diff: %+v", res)
	}
	if log := remoteLog(t, f.remote); len(log) != 1 {
		t.Fatalf("no commit expected: %v", log)
	}
}

func TestPushCommitsAppendedVideos(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	f.addNew(t, "zzzNEWzzz01", "Brand new")

	cmd := &testCommander{t: t}
	res, err := f.svc.push(ctx, cmd, f.cfg(), f.targets(t), false)
	if err != nil {
		t.Fatal(err)
	}
	ch := changedFiles(res)
	r, ok := ch["Favorites.txt"]
	if len(ch) != 1 || !ok || r.Added != 1 || r.Removed != 0 || len(r.Commit) != 40 {
		t.Fatalf("results: %+v", res)
	}
	if log := remoteLog(t, f.remote); log[0] != "yotto: Favorites (+1/-0)" {
		t.Fatalf("remote log: %v", log)
	}
	want, _ := f.svc.Export(ctx, f.fav)
	if got := remoteFile(t, f.remote, "Favorites.txt"); got != want || !strings.Contains(got, "// (auto-add) Brand new (zzzNEWzzz01.mkv)") {
		t.Fatalf("remote file differs from export")
	}
	if remoteFile(t, f.remote, "Shorts.txt") != f.files["Shorts.txt"] {
		t.Fatal("Shorts.txt must stay untouched")
	}

	// nothing changed since: no further commit
	if res, err := f.svc.push(ctx, cmd, f.cfg(), f.targets(t), false); err != nil || len(changedFiles(res)) != 0 {
		t.Fatalf("second push: %+v %v", res, err)
	}
	if log := remoteLog(t, f.remote); len(log) != 2 {
		t.Fatalf("remote log: %v", log)
	}
}

func TestPushDryRun(t *testing.T) {
	f := newPushFixture(t)
	f.addNew(t, "zzzNEWzzz02", "Dry")
	cmd := &testCommander{t: t}
	res, err := f.svc.push(context.Background(), cmd, f.cfg(), f.targets(t), true)
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := changedFiles(res)["Favorites.txt"]; !ok || r.Commit != "" || r.Added != 1 {
		t.Fatalf("dry-run must report the change: %+v", res)
	}
	if log := remoteLog(t, f.remote); len(log) != 1 {
		t.Fatalf("dry-run must not push: %v", log)
	}
	local := gitT(t, filepath.Join(f.svc.gitDir, "order"), "log", "--format=%s")
	if strings.Contains(local, "yotto:") {
		t.Fatalf("dry-run must not commit locally: %s", local)
	}
	if st := gitT(t, filepath.Join(f.svc.gitDir, "order"), "status", "--porcelain"); st != "" {
		t.Fatalf("dry-run must not write: %s", st)
	}
}

// A concurrent commit to the same lines makes pull --rebase conflict: yotto aborts, starts again from the remote
// state and commits its own content on top (the database is the source of the file).
func TestPushRebaseConflict(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	f.addNew(t, "zzzNEWzzz03", "Mine")

	cmd := &testCommander{t: t, before: map[string]func(){
		"pull": func() {
			competitor(t, f.remote, "Favorites.txt", func(s string) string { return s + "youtube  OTHER123456\n" })
		},
	}}
	res, err := f.svc.push(ctx, cmd, f.cfg(), f.targets(t), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(cmd.warns) != 1 || !strings.Contains(cmd.warns[0], "Konflikt") {
		t.Fatalf("conflict warning expected: %v", cmd.warns)
	}
	r := changedFiles(res)["Favorites.txt"]
	// relative to the competitor's version: its line replaced by ours
	if r.Added != 1 || r.Removed != 1 {
		t.Fatalf("result: %+v", r)
	}
	log := remoteLog(t, f.remote)
	if len(log) != 3 || log[0] != "yotto: Favorites (+1/-1)" || log[1] != "manual edit of Favorites.txt" {
		t.Fatalf("remote log: %v", log)
	}
	want, _ := f.svc.Export(ctx, f.fav)
	if remoteFile(t, f.remote, "Favorites.txt") != want {
		t.Fatal("remote file must equal the export")
	}
	if st, _ := os.Stat(filepath.Join(f.svc.gitDir, "order", ".git", "rebase-merge")); st != nil {
		t.Fatal("rebase must be aborted")
	}
}

// A concurrent commit to another file is rebased over cleanly.
func TestPushRebaseOtherFile(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	f.addNew(t, "zzzNEWzzz04", "Mine")
	cmd := &testCommander{t: t, before: map[string]func(){
		"pull": func() {
			competitor(t, f.remote, "Shorts.txt", func(s string) string { return "# edited elsewhere\n" + s })
		},
	}}
	if _, err := f.svc.push(ctx, cmd, f.cfg(), f.targets(t), false); err != nil {
		t.Fatal(err)
	}
	if len(cmd.warns) != 0 {
		t.Fatalf("no retry expected: %v", cmd.warns)
	}
	if log := remoteLog(t, f.remote); len(log) != 3 || log[0] != "yotto: Favorites (+1/-0)" {
		t.Fatalf("remote log: %v", log)
	}
	if !strings.HasPrefix(remoteFile(t, f.remote, "Shorts.txt"), "# edited elsewhere\n") {
		t.Fatal("the other commit must survive")
	}
}

func TestPushEmptyRemote(t *testing.T) {
	ctx := context.Background()
	d, svc := setup(t)
	pid := createPlaylist(t, d, "Musik")
	text := legacyFiles(t)["Musik.txt"]
	if _, err := svc.Import(ctx, pid, "Musik.txt", text, nil); err != nil {
		t.Fatal(err)
	}
	remote := newRemote(t, nil)
	ts, err := svc.pushTargets(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.push(ctx, &testCommander{t: t}, RepoConfig{Remote: remote, Branch: "master"}, ts, false)
	if err != nil {
		t.Fatal(err)
	}
	if r := changedFiles(res)["Musik.txt"]; r.Added != len(SplitLines(text)) {
		t.Fatalf("%+v", res)
	}
	if remoteFile(t, remote, "Musik.txt") != text {
		t.Fatal("remote file differs")
	}
}

func TestPushWithoutRemote(t *testing.T) {
	f := newPushFixture(t)
	if _, err := f.svc.push(context.Background(), &testCommander{t: t}, RepoConfig{Branch: "master"}, f.targets(t), false); err == nil {
		t.Fatal("missing remote must fail")
	}
}

// Leftovers of a killed run (lock files, half rebase) must not block the next push.
func TestPushRecoversStaleState(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	cmd := &testCommander{t: t}
	if _, err := f.svc.push(ctx, cmd, f.cfg(), f.targets(t), false); err != nil {
		t.Fatal(err)
	}
	gd := filepath.Join(f.svc.gitDir, "order", ".git")
	for _, p := range []string{"index.lock", "HEAD.lock", "refs/heads/master.lock", "rebase-merge/head-name"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(gd, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(gd, p), []byte("junk\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f.addNew(t, "zzzNEWzzz05", "After crash")
	res, err := f.svc.push(ctx, cmd, f.cfg(), f.targets(t), false)
	if err != nil {
		t.Fatal(err)
	}
	if r := changedFiles(res)["Favorites.txt"]; r.Added != 1 || len(r.Commit) != 40 {
		t.Fatalf("result: %+v", res)
	}
	for _, p := range []string{"index.lock", "HEAD.lock", "refs/heads/master.lock", "rebase-merge"} {
		if _, err := os.Stat(filepath.Join(gd, p)); err == nil {
			t.Errorf("%s must be removed", p)
		}
	}
}

// The data directory may live inside another repository (dev): a broken working copy must never make git act on it.
func TestPushReclonesBrokenWorkingCopy(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	outer := filepath.Dir(f.svc.gitDir)
	gitT(t, outer, "init", "--initial-branch=main", ".")
	gitT(t, outer, "remote", "add", "origin", "/nonexistent/outer.git")
	cmd := &testCommander{t: t}
	if _, err := f.svc.push(ctx, cmd, f.cfg(), f.targets(t), false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.svc.gitDir, "order", ".git", "HEAD"), []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.addNew(t, "zzzNEWzzz06", "After corruption")
	if _, err := f.svc.push(ctx, cmd, f.cfg(), f.targets(t), false); err != nil {
		t.Fatal(err)
	}
	if len(cmd.warns) != 1 || !strings.Contains(cmd.warns[0], "neu geklont") {
		t.Fatalf("warnings: %v", cmd.warns)
	}
	if log := remoteLog(t, f.remote); log[0] != "yotto: Favorites (+1/-0)" {
		t.Fatalf("remote log: %v", log)
	}
	if u := gitT(t, outer, "remote", "get-url", "origin"); u != "/nonexistent/outer.git" {
		t.Fatalf("enclosing repository was modified: origin %q", u)
	}
}

// The key file is private even if it existed with other permissions, and GIT_SSH_COMMAND survives odd paths.
func TestSSHKeyFile(t *testing.T) {
	root := filepath.Join(t.TempDir(), "da'ta dir", "git")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(root, "order_ed25519")
	if err := os.WriteFile(keyFile, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	g, err := newGitRepo(nopCommander{}, root, RepoConfig{Remote: "git@example.com:x.git", Branch: "master", SSHKey: "  KEY  \n"})
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(keyFile)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode: %v %v", st.Mode(), err)
	}
	if bin, _ := os.ReadFile(keyFile); string(bin) != "KEY\n" {
		t.Fatalf("key file: %q", bin)
	}
	sshCmd := ""
	for _, e := range g.env {
		if v, ok := strings.CutPrefix(e, "GIT_SSH_COMMAND="); ok {
			sshCmd = v
		}
	}
	args, ok := strings.CutPrefix(sshCmd, "ssh ")
	if !ok || strings.Contains(sshCmd, "KEY") {
		t.Fatalf("GIT_SSH_COMMAND: %q", sshCmd)
	}
	out, err := exec.Command("sh", "-c", `printf '%s\n' `+args).Output()
	if err != nil {
		t.Fatal(err)
	}
	words := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(words) < 2 || words[0] != "-i" || words[1] != keyFile {
		t.Fatalf("shell words: %q", words)
	}
}

// The M3 settings, migrated into a Git connection, still push to the same repository.
func TestPushThroughMigratedConnection(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	for k, v := range map[models.SettingKey]string{"order.git_remote": f.remote, "order.git_branch": "master"} {
		if err := f.d.SetSetting(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.svc.MigrateRepoSettings(ctx); err != nil {
		t.Fatal(err)
	}
	cfg, err := f.svc.RepoConfig(ctx)
	if err != nil || cfg.Remote != f.remote {
		t.Fatalf("repo config: %+v %v", cfg, err)
	}
	f.addNew(t, "zzzNEWzzz02", "Via connection")
	res, err := f.svc.push(ctx, &testCommander{t: t}, cfg, f.targets(t), false)
	if err != nil || len(changedFiles(res)) != 1 {
		t.Fatalf("push: %+v %v", res, err)
	}
	if !strings.Contains(remoteFile(t, f.remote, "Favorites.txt"), "zzzNEWzzz02") {
		t.Fatal("remote file not updated")
	}
	evs, err := f.d.ListEvents(ctx, db.EventFilter{Types: []models.EventType{models.EventConnectionCreated}}, 10, 0)
	if err != nil || len(evs) != 1 {
		t.Fatalf("events: %+v %v", evs, err)
	}
}
