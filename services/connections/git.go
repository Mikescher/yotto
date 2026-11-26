package connections

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"yotto"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"golang.org/x/crypto/ssh"
)

var (
	rexBranch    = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
	rexSCPRemote = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:.+`)
)

func ValidateBranch(b string) error {
	if !rexBranch.MatchString(b) || strings.HasPrefix(b, "-") || strings.HasPrefix(b, "/") || strings.HasSuffix(b, "/") ||
		strings.Contains(b, "..") || strings.Contains(b, "//") || strings.HasSuffix(b, ".lock") {
		return exerr.New(yotto.ErrValidation, "ungültiger Branch-Name").Str("branch", b).Build()
	}
	return nil
}

// ValidateRemote accepts ssh://, https://, file:// URLs, scp-like user@host:path and absolute local paths.
// Credentials in the URL are rejected: the remote shows up in job logs and events.
func ValidateRemote(r string) error {
	ok := r != "" && !strings.HasPrefix(r, "-") && !strings.ContainsAny(r, " \t\r\n") &&
		(strings.HasPrefix(r, "ssh://") || strings.HasPrefix(r, "https://") || strings.HasPrefix(r, "http://") ||
			strings.HasPrefix(r, "file://") || strings.HasPrefix(r, "/") || rexSCPRemote.MatchString(r))
	if !ok {
		return exerr.New(yotto.ErrValidation, "Remote: ssh://…, git@host:pfad, https://… oder absoluter Pfad").Str("remote", r).Build()
	}
	if remoteHasCredentials(r) {
		return exerr.New(yotto.ErrValidation, "Remote: keine Zugangsdaten in der URL (SSH-Key verwenden)").Build()
	}
	return nil
}

// remoteHasCredentials: a password, or for http(s) any user info (tokens are passed as user name).
func remoteHasCredentials(r string) bool {
	if !strings.Contains(r, "://") {
		return false
	}
	u, err := url.Parse(r)
	if err != nil || u.User == nil {
		return err != nil
	}
	_, hasPw := u.User.Password()
	return hasPw || u.Scheme == "http" || u.Scheme == "https"
}

// GitEnv is the environment for git runs with cfg: the user's and the system's git config (signing, hooks, aliases)
// are ignored, no prompts, git never walks above root, and with an SSH key ssh uses only that key (written to
// root/keyName, 0600) and pins host keys in root/known_hosts on first contact.
func GitEnv(root string, keyName string, cfg GitConfig) ([]string, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, exerr.Wrap(err, "failed to create git directory").WithType(yotto.ErrFilesystem).Str("dir", root).Build()
	}
	env := []string{
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		// with a broken .git, git would otherwise walk up and act on an enclosing repository (dev data dirs live in one)
		"GIT_CEILING_DIRECTORIES=" + root,
	}
	if strings.TrimSpace(cfg.SSHKey) == "" {
		return env, nil
	}
	keyFile := filepath.Join(root, keyName)
	key := strings.TrimSpace(cfg.SSHKey) + "\n"
	if err := os.WriteFile(keyFile, []byte(key), 0o600); err != nil {
		return nil, exerr.Wrap(err, "failed to write ssh key").WithType(yotto.ErrFilesystem).Build()
	}
	// WriteFile keeps the mode of an existing file; ssh refuses keys readable by others
	if err := os.Chmod(keyFile, 0o600); err != nil {
		return nil, exerr.Wrap(err, "failed to chmod ssh key").WithType(yotto.ErrFilesystem).Build()
	}
	env = append(env, "GIT_SSH_COMMAND=ssh -i "+shellQuote(keyFile)+" -o IdentitiesOnly=yes -o BatchMode=yes"+
		" -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="+shellQuote(filepath.Join(root, "known_hosts")))
	return env, nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// KeyInfo describes a stored SSH key without exposing it.
type KeyInfo struct {
	PublicKey   string
	Fingerprint string
}

// PublicKeyOf returns the public half of an OpenSSH private key, nil for "".
func PublicKeyOf(privateKey string) (*KeyInfo, error) {
	if strings.TrimSpace(privateKey) == "" {
		return nil, nil
	}
	signer, err := ssh.ParsePrivateKey([]byte(strings.TrimSpace(privateKey) + "\n"))
	if err != nil {
		return nil, exerr.Wrap(err, "stored ssh key is invalid").WithType(yotto.ErrConfig).Build()
	}
	return &KeyInfo{
		PublicKey:   strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))) + " yotto",
		Fingerprint: ssh.FingerprintSHA256(signer.PublicKey()),
	}, nil
}

// NewSSHKey generates an ed25519 key pair as OpenSSH PEM.
func NewSSHKey() (string, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", exerr.Wrap(err, "failed to generate ssh key").Build()
	}
	block, err := ssh.MarshalPrivateKey(priv, "yotto")
	if err != nil {
		return "", exerr.Wrap(err, "failed to encode ssh key").Build()
	}
	return string(pem.EncodeToMemory(block)), nil
}

// lsRemote runs `git ls-remote` for the branch and returns git's output; the key file is removed afterwards.
func (s *Service) lsRemote(ctx context.Context, cfg GitConfig, keyName string) (string, error) {
	root := filepath.Join(s.conf.DataDir, "git")
	env, err := GitEnv(root, keyName, cfg)
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(filepath.Join(root, keyName)) }()
	res, err := s.command(ctx, root, "git", "ls-remote", "--heads", "--", cfg.Remote, "refs/heads/"+cfg.Branch).Envs(env).FailOnExitCode().Run()
	if err != nil {
		msg := strings.TrimSpace(res.StdErr)
		if msg == "" {
			msg = err.Error()
		}
		return "", exerr.Wrap(err, "git ls-remote failed: "+msg).WithType(yotto.ErrProcess).Build()
	}
	return strings.TrimSpace(res.StdOut), nil
}
