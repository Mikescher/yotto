package ordersync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"yotto"

	"git.blackforestbytes.com/BlackForestBytes/goext/cmdext"
	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

// RepoConfig is the central order repository. Until the Git connection of M4 exists it lives in the settings.
type RepoConfig struct {
	Remote string
	Branch string
	// SSHKey is the OpenSSH private key; empty = git's own credentials (local paths, agent).
	SSHKey string
}

// commander runs processes and logs; *jobs.Run implements it.
type commander interface {
	Command(ctx context.Context, dir string, program string, args ...string) *cmdext.CommandRunner
	Logf(format string, args ...any)
	Warnf(format string, args ...any)
}

// errRebaseConflict: pull --rebase stopped on a conflict and was aborted.
var errRebaseConflict = errors.New("pull --rebase conflict")

type gitRepo struct {
	cmd  commander
	root string
	dir  string
	cfg  RepoConfig
	env  []string
}

func newGitRepo(cmd commander, root string, cfg RepoConfig) (*gitRepo, error) {
	g := &gitRepo{cmd: cmd, root: root, dir: filepath.Join(root, "order"), cfg: cfg}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, exerr.Wrap(err, "failed to create git directory").WithType(yotto.ErrFilesystem).Str("dir", root).Build()
	}
	// the user's and the system's git config (signing, hooks, aliases) must not change what yotto commits
	g.env = []string{
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		// with a broken .git, git would otherwise walk up and act on an enclosing repository (dev data dirs live in one)
		"GIT_CEILING_DIRECTORIES=" + root,
		"GIT_AUTHOR_NAME=yotto", "GIT_AUTHOR_EMAIL=yotto@localhost",
		"GIT_COMMITTER_NAME=yotto", "GIT_COMMITTER_EMAIL=yotto@localhost",
	}
	if cfg.SSHKey != "" {
		keyFile := filepath.Join(root, "order_ed25519")
		key := strings.TrimSpace(cfg.SSHKey) + "\n"
		if err := os.WriteFile(keyFile, []byte(key), 0o600); err != nil {
			return nil, exerr.Wrap(err, "failed to write ssh key").WithType(yotto.ErrFilesystem).Build()
		}
		// WriteFile keeps the mode of an existing file; ssh refuses keys readable by others
		if err := os.Chmod(keyFile, 0o600); err != nil {
			return nil, exerr.Wrap(err, "failed to chmod ssh key").WithType(yotto.ErrFilesystem).Build()
		}
		// accept-new pins the host key on first contact in yotto's own known_hosts (no interactive prompt possible)
		g.env = append(g.env, "GIT_SSH_COMMAND=ssh -i "+shellQuote(keyFile)+" -o IdentitiesOnly=yes -o BatchMode=yes"+
			" -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="+shellQuote(filepath.Join(root, "known_hosts")))
	}
	return g, nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// run executes git in dir; a non-zero exit code is an error carrying git's stderr.
func (g *gitRepo) run(ctx context.Context, dir string, args ...string) (cmdext.CommandResult, error) {
	res, err := g.cmd.Command(ctx, dir, "git", args...).Envs(g.env).FailOnExitCode().Run()
	if err == nil {
		return res, nil
	}
	sub := ""
	if len(args) > 0 {
		sub = args[0]
	}
	if ctx.Err() != nil || errors.Is(err, cmdext.ErrCanceled) {
		return res, exerr.Wrap(err, "git "+sub+" cancelled").WithType(yotto.ErrProcess).Build()
	}
	msg := strings.TrimSpace(res.StdErr)
	if msg == "" {
		msg = strings.TrimSpace(res.StdOut)
	}
	if i := strings.LastIndex(msg, "\n"); i >= 0 && len(msg) > 400 {
		msg = msg[i+1:]
	}
	return res, exerr.Wrap(err, "git "+sub+" failed: "+msg).WithType(yotto.ErrProcess).Int("exitCode", res.ExitCode).Build()
}

func (g *gitRepo) git(ctx context.Context, args ...string) (string, error) {
	res, err := g.run(ctx, g.dir, args...)
	return strings.TrimSpace(res.StdOut), err
}

// prepare brings the working copy to the state of the remote branch: clone if missing, fetch, hard reset.
// Local leftovers of a failed run are dropped; the files are regenerated from the database anyway. A working copy
// that cannot be brought back (killed clone, corrupt .git) is deleted and cloned again.
// It reports whether the remote branch exists (an empty repository has none yet).
func (g *gitRepo) prepare(ctx context.Context) (bool, error) {
	_, statErr := os.Stat(filepath.Join(g.dir, ".git"))
	hasRemote, err := g.sync(ctx)
	if err == nil || statErr != nil || ctx.Err() != nil {
		return hasRemote, err
	}
	g.cmd.Warnf("Arbeitskopie unbrauchbar (%s), sie wird neu geklont", err.Error())
	if err := os.RemoveAll(g.dir); err != nil {
		return false, exerr.Wrap(err, "failed to remove working copy").WithType(yotto.ErrFilesystem).Build()
	}
	return g.sync(ctx)
}

// dropStaleState removes what a killed git process leaves behind. Only yotto uses this working copy and Service.gitMu
// serialises it, so no lock can belong to a live process.
func (g *gitRepo) dropStaleState(ctx context.Context) error {
	gd := filepath.Join(g.dir, ".git")
	err := filepath.WalkDir(gd, func(p string, e os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() && p != gd && (e.Name() == "objects" || e.Name() == "logs") {
			return filepath.SkipDir
		}
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".lock") {
			g.cmd.Warnf("Verwaiste Sperrdatei entfernt: %s", strings.TrimPrefix(p, g.dir+string(filepath.Separator)))
			return os.Remove(p)
		}
		return nil
	})
	if err != nil {
		return exerr.Wrap(err, "failed to remove stale git locks").WithType(yotto.ErrFilesystem).Build()
	}
	for _, d := range []string{"rebase-merge", "rebase-apply"} {
		if st, _ := os.Stat(filepath.Join(gd, d)); st != nil {
			if _, err := g.git(ctx, "rebase", "--abort"); err != nil {
				if err := os.RemoveAll(filepath.Join(gd, d)); err != nil {
					return exerr.Wrap(err, "failed to remove rebase state").WithType(yotto.ErrFilesystem).Build()
				}
			}
		}
	}
	return nil
}

func (g *gitRepo) sync(ctx context.Context) (bool, error) {
	if _, err := os.Stat(filepath.Join(g.dir, ".git")); err != nil {
		if err := os.RemoveAll(g.dir); err != nil {
			return false, exerr.Wrap(err, "failed to clean working copy").WithType(yotto.ErrFilesystem).Build()
		}
		g.cmd.Logf("Arbeitskopie fehlt, klone %s", g.cfg.Remote)
		if _, err := g.run(ctx, g.root, "clone", "--no-checkout", "--", g.cfg.Remote, filepath.Base(g.dir)); err != nil {
			return false, err
		}
	}
	if err := g.dropStaleState(ctx); err != nil {
		return false, err
	}
	if _, err := g.git(ctx, "remote", "set-url", "origin", g.cfg.Remote); err != nil {
		return false, err
	}
	if _, err := g.git(ctx, "fetch", "--prune", "origin"); err != nil {
		return false, err
	}

	remoteRef := "refs/remotes/origin/" + g.cfg.Branch
	_, err := g.run(ctx, g.dir, "rev-parse", "--verify", "--quiet", remoteRef)
	hasRemote := err == nil
	if hasRemote {
		if _, err := g.git(ctx, "checkout", "-f", "-B", g.cfg.Branch, remoteRef); err != nil {
			return false, err
		}
	} else {
		g.cmd.Logf("Branch %s existiert im Remote noch nicht, er wird beim Push angelegt", g.cfg.Branch)
		if _, err := g.git(ctx, "symbolic-ref", "HEAD", "refs/heads/"+g.cfg.Branch); err != nil {
			return false, err
		}
		if _, err := g.run(ctx, g.dir, "rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
			if _, err := g.git(ctx, "reset", "--hard"); err != nil {
				return false, err
			}
		}
	}
	if _, err := g.git(ctx, "clean", "-fdx"); err != nil {
		return false, err
	}
	return hasRemote, nil
}

// readFile returns the file in the working copy, ok=false if it does not exist.
func (g *gitRepo) readFile(name string) (string, bool, error) {
	bin, err := os.ReadFile(filepath.Join(g.dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, exerr.Wrap(err, "failed to read order file").WithType(yotto.ErrFilesystem).Str("file", name).Build()
	}
	return string(bin), true, nil
}

// commitFile writes and commits one file and returns the new commit hash.
func (g *gitRepo) commitFile(ctx context.Context, name string, content string, msg string) (string, error) {
	if err := os.WriteFile(filepath.Join(g.dir, name), []byte(content), 0o644); err != nil {
		return "", exerr.Wrap(err, "failed to write order file").WithType(yotto.ErrFilesystem).Str("file", name).Build()
	}
	if _, err := g.git(ctx, "add", "--", name); err != nil {
		return "", err
	}
	if _, err := g.git(ctx, "commit", "--quiet", "--no-verify", "-m", msg, "--", name); err != nil {
		return "", err
	}
	return g.git(ctx, "rev-parse", "HEAD")
}

// push integrates concurrent remote commits with pull --rebase and pushes. A rebase conflict is aborted and
// reported as errRebaseConflict, leaving the working copy for the next prepare.
func (g *gitRepo) push(ctx context.Context, hasRemote bool) error {
	if hasRemote {
		if _, err := g.git(ctx, "pull", "--rebase", "--no-autostash", "origin", g.cfg.Branch); err != nil {
			if st, _ := os.Stat(filepath.Join(g.dir, ".git", "rebase-merge")); st != nil {
				_, _ = g.git(ctx, "rebase", "--abort")
				return exerr.Wrap(errRebaseConflict, "pull --rebase hit a conflict").WithType(yotto.ErrProcess).Build()
			}
			return err
		}
	}
	_, err := g.git(ctx, "push", "origin", "HEAD:refs/heads/"+g.cfg.Branch)
	return err
}

// headCommits returns the last n commit hashes, oldest first.
func (g *gitRepo) headCommits(ctx context.Context, n int) ([]string, error) {
	out, err := g.git(ctx, "log", "--format=%H", "-n", strconv.Itoa(n))
	if err != nil {
		return nil, err
	}
	lines := strings.Fields(out)
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return lines, nil
}

// lineDiff counts added and removed lines between two file contents (LCS over the differing middle part).
func lineDiff(a string, b string) (added int, removed int) {
	la, lb := splitContent(a), splitContent(b)
	for len(la) > 0 && len(lb) > 0 && la[0] == lb[0] {
		la, lb = la[1:], lb[1:]
	}
	for len(la) > 0 && len(lb) > 0 && la[len(la)-1] == lb[len(lb)-1] {
		la, lb = la[:len(la)-1], lb[:len(lb)-1]
	}
	if len(la) == 0 || len(lb) == 0 {
		return len(lb), len(la)
	}
	if len(la)*len(lb) > 16_000_000 {
		return len(lb), len(la)
	}
	prev := make([]int32, len(lb)+1)
	cur := make([]int32, len(lb)+1)
	for i := 1; i <= len(la); i++ {
		for j := 1; j <= len(lb); j++ {
			switch {
			case la[i-1] == lb[j-1]:
				cur[j] = prev[j-1] + 1
			case prev[j] >= cur[j-1]:
				cur[j] = prev[j]
			default:
				cur[j] = cur[j-1]
			}
		}
		prev, cur = cur, prev
	}
	common := int(prev[len(lb)])
	return len(lb) - common, len(la) - common
}

func splitContent(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}
