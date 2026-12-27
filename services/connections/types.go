package connections

import (
	"errors"
	"net/url"
	"strings"

	"yotto/models"

	"golang.org/x/crypto/ssh"
)

// Field is one input of a connection type's form; the config JSON stores it under Name.
type Field struct {
	Name        string
	Label       string
	Hint        string
	Placeholder string
	// Secret values are never rendered; an empty input keeps the stored value.
	Secret    bool
	Required  bool
	Multiline bool
	Default   string
	// Validate checks a non-empty, trimmed value; the error text is shown in the form.
	Validate func(v string) error
}

type TypeSpec struct {
	Type models.ConnectionType
	// Desc is the one-line German description in the type picker.
	Desc   string
	Fields []Field
	// Internal are config keys yotto fills itself; they are secret and never part of the form.
	Internal []string
}

func (t TypeSpec) Label() string {
	return t.Type.Description()
}

func (t TypeSpec) Field(name string) (Field, bool) {
	for _, f := range t.Fields {
		if f.Name == name {
			return f, true
		}
	}
	return Field{}, false
}

type WebDAVConfig struct {
	URL      string `json:"url"`
	User     string `json:"user"`
	Password string `json:"password"`
}

type SCNConfig struct {
	Key        string `json:"key"`
	Channel    string `json:"channel"`
	SenderName string `json:"sender_name"`
}

type GitConfig struct {
	Remote string `json:"remote"`
	Branch string `json:"branch"`
	// SSHKey is the OpenSSH private key; empty = git's own credentials (local paths).
	SSHKey string `json:"ssh_key"`
}

type YouTubeConfig struct {
	APIKey  string `json:"api_key"`
	BaseURL string `json:"base_url"`
}

// YouTubeAccountConfig is filled by StartYouTubeLogin.
type YouTubeAccountConfig struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
}

type LLMConfig struct {
	APIKey  string `json:"api_key"`
	Model   string `json:"model"`
	BaseURL string `json:"base_url"`
}

const (
	DefaultBranch     = "master"
	DefaultSenderName = "yotto"
	// DefaultSCNChannel receives the connection test message when the connection has no default channel.
	DefaultSCNChannel = "YOTTO"
)

var Types = []TypeSpec{
	{
		Type: models.ConnectionTypeWebDAV,
		Desc: "Nextcloud o. Ä.: Downloads, TVC-Export, Thumbnails",
		Fields: []Field{
			{Name: "url", Label: "URL", Required: true, Placeholder: "https://cloud.example.com/remote.php/dav/files/<user>/",
				Hint: "Basisordner; Pfade in Modulen sind relativ dazu.", Validate: validateHTTPURL},
			{Name: "user", Label: "Benutzer", Required: true},
			{Name: "password", Label: "App-Passwort", Secret: true, Required: true},
		},
	},
	{
		Type: models.ConnectionTypeSCN,
		Desc: "SimpleCloudNotifier: Benachrichtigungen aufs Handy",
		Fields: []Field{
			{Name: "key", Label: "Key", Secret: true, Required: true, Hint: "Send-Key des SCN-Kontos."},
			{Name: "channel", Label: "Default-Kanal", Placeholder: DefaultSCNChannel,
				Hint: "Für Nachrichten ohne eigenen Kanal; yotto sendet nach YT-DL, YT-TVC und YOTTO."},
			{Name: "sender_name", Label: "Sendername", Default: DefaultSenderName},
		},
	},
	{
		Type: models.ConnectionTypeGit,
		Desc: "Git-Repository per SSH-Key: Order-Export",
		Fields: []Field{
			{Name: "remote", Label: "Remote", Required: true, Placeholder: "git@host:user/repo.git",
				Hint: "ssh://…, git@host:pfad, https://… oder absoluter Pfad; keine Zugangsdaten in der URL.", Validate: validateRemoteField},
			{Name: "branch", Label: "Branch", Default: DefaultBranch, Validate: validateBranchField},
			{Name: "ssh_key", Label: "SSH-Key (privat)", Secret: true, Multiline: true,
				Hint: "OpenSSH-Privatschlüssel einfügen oder unten erzeugen; ohne Schlüssel nutzt git die Zugangsdaten des Systems.", Validate: validateSSHKey},
		},
	},
	{
		Type: models.ConnectionTypeYouTube,
		Desc: "YouTube Data API v3: Playlist-Sync",
		Fields: []Field{
			{Name: "api_key", Label: "API-Key", Secret: true, Required: true, Hint: "Google-Cloud-API-Key mit freigeschalteter YouTube Data API v3."},
			{Name: "base_url", Label: "Basis-URL", Placeholder: "https://www.googleapis.com/youtube/v3", Hint: "Leer = Google.", Validate: validateHTTPURL},
		},
	},
	{
		Type:     models.ConnectionTypeYouTubeAccount,
		Desc:     "Anmeldung wie eine TV-App: liest Watch Later und private Playlists für den API-Sync",
		Internal: []string{"client_id", "client_secret", "refresh_token"},
	},
	{
		Type: models.ConnectionTypeLLM,
		Desc: "OpenAI-kompatibel: Duplikaterkennung",
		Fields: []Field{
			{Name: "api_key", Label: "API-Key", Secret: true, Required: true},
			{Name: "model", Label: "Modell", Required: true, Placeholder: "gpt-4.1-mini"},
			{Name: "base_url", Label: "Basis-URL", Placeholder: "https://api.openai.com/v1", Hint: "Leer = OpenAI; andere OpenAI-kompatible Server möglich.", Validate: validateHTTPURL},
		},
	},
}

func Spec(t models.ConnectionType) (TypeSpec, bool) {
	for _, s := range Types {
		if s.Type == t {
			return s, true
		}
	}
	return TypeSpec{}, false
}

func validateHTTPURL(v string) error {
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("http:// oder https://-URL erwartet")
	}
	if u.User != nil {
		return errors.New("keine Zugangsdaten in der URL")
	}
	return nil
}

func validateRemoteField(v string) error {
	if remoteHasCredentials(v) {
		return errors.New("keine Zugangsdaten in der URL, für SSH den Key verwenden")
	}
	if ValidateRemote(v) != nil {
		return errors.New("ssh://…, git@host:pfad, https://… oder absoluter Pfad erwartet")
	}
	return nil
}

func validateBranchField(v string) error {
	if ValidateBranch(v) != nil {
		return errors.New("ungültiger Branch-Name")
	}
	return nil
}

func validateSSHKey(v string) error {
	if _, err := ssh.ParsePrivateKey([]byte(strings.TrimSpace(v) + "\n")); err != nil {
		return errors.New("kein lesbarer OpenSSH-Privatschlüssel ohne Passphrase")
	}
	return nil
}
