package ordersync

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"yotto"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/settings"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"golang.org/x/crypto/ssh"
)

const DefaultBranch = "master"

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

// RegisterSettings adds remote and branch of the order repository to the settings page.
func (s *Service) RegisterSettings(reg *settings.Service, section string) {
	reg.Register(settings.Field{
		Key: models.SettingOrderRemote, Section: section, Label: "Remote", Kind: settings.KindText,
		Hint: "Git-Remote des Order-Repos, z. B. git@host:user/youtube-dl-viewer_order.git; leer = kein Export.",
		Validate: func(v string) error {
			if v == "" {
				return nil
			}
			if remoteHasCredentials(v) {
				return errors.New("keine Zugangsdaten in der URL, für SSH den Key unten verwenden")
			}
			if err := ValidateRemote(v); err != nil {
				return errors.New("ssh://…, git@host:pfad, https://… oder absoluter Pfad erwartet")
			}
			return nil
		},
	})
	reg.Register(settings.Field{
		Key: models.SettingOrderBranch, Section: section, Label: "Branch", Kind: settings.KindText, Default: DefaultBranch,
		Validate: func(v string) error {
			if ValidateBranch(v) != nil {
				return errors.New("ungültiger Branch-Name")
			}
			return nil
		},
	})
}

// KeyInfo describes the stored SSH key without exposing it.
type KeyInfo struct {
	PublicKey   string
	Fingerprint string
}

// PublicKey returns the public half of the stored key, nil if there is none.
func (s *Service) PublicKey(ctx context.Context) (*KeyInfo, error) {
	v, _, err := s.db.GetSetting(ctx, models.SettingOrderSSHKey)
	if err != nil || strings.TrimSpace(v) == "" {
		return nil, err
	}
	signer, err := ssh.ParsePrivateKey([]byte(v))
	if err != nil {
		return nil, exerr.Wrap(err, "stored ssh key is invalid").WithType(yotto.ErrConfig).Build()
	}
	return &KeyInfo{
		PublicKey:   strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))) + " yotto",
		Fingerprint: ssh.FingerprintSHA256(signer.PublicKey()),
	}, nil
}

// GenerateKey creates a new ed25519 key pair and replaces the stored one; the old public key stops working.
func (s *Service) GenerateKey(ctx context.Context, actor *models.AccountID) (*KeyInfo, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, exerr.Wrap(err, "failed to generate ssh key").Build()
	}
	block, err := ssh.MarshalPrivateKey(priv, "yotto")
	if err != nil {
		return nil, exerr.Wrap(err, "failed to encode ssh key").Build()
	}
	old, err := s.PublicKey(ctx)
	if err != nil {
		old = nil
	}
	if err := s.db.SetSetting(ctx, models.SettingOrderSSHKey, string(pem.EncodeToMemory(block))); err != nil {
		return nil, err
	}
	info, err := s.PublicKey(ctx)
	if err != nil {
		return nil, err
	}
	details := map[string]any{"fingerprint": info.Fingerprint}
	if old != nil {
		details["replaced"] = old.Fingerprint
	}
	if err := s.events.Write(context.WithoutCancel(ctx), events.Entry{
		Type:      models.EventOrderKeyGenerated,
		Text:      "SSH key for the order repository generated: " + info.Fingerprint,
		AccountID: actor,
		Details:   details,
	}); err != nil {
		return nil, err
	}
	return info, nil
}
