package connections

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
	"syscall"
	"time"

	"yotto"
	"yotto/models"
	"yotto/services/httpx"
	"yotto/services/webdav"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const testTimeout = 45 * time.Second

type TestResult struct {
	OK      bool
	Message string
	At      time.Time
}

// Test checks the stored configuration with one cheap real call (PROPFIND, test message, git ls-remote, one API
// call, tiny prompt) and stores the result. Test failures are a result, not an error.
func (s *Service) Test(ctx context.Context, id models.ConnectionID) (TestResult, error) {
	c, err := s.Get(ctx, id)
	if err != nil {
		return TestResult{}, err
	}
	tctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	msg, terr := s.runTest(tctx, c)
	res := TestResult{OK: terr == nil, Message: msg, At: time.Now()}
	if terr != nil {
		res.Message = Explain(c.Type, terr)
	}
	if err := s.db.SetConnectionTest(context.WithoutCancel(ctx), id, res.OK, res.Message, res.At); err != nil {
		return res, err
	}
	return res, nil
}

func (s *Service) runTest(ctx context.Context, c models.Connection) (string, error) {
	switch c.Type {
	case models.ConnectionTypeWebDAV:
		cfg, err := Decode[WebDAVConfig](c, c.Type)
		if err != nil {
			return "", err
		}
		cl, err := s.webdavClient(cfg, webdav.Options{Retry: httpx.Backoff{Attempts: 1}})
		if err != nil {
			return "", err
		}
		n, err := cl.Ping(ctx)
		if err != nil {
			return "", err
		}
		return "Verbunden: " + strconv.Itoa(n) + " Einträge im Basisordner.", nil

	case models.ConnectionTypeSCN:
		cfg, err := Decode[SCNConfig](c, c.Type)
		if err != nil {
			return "", err
		}
		ch := cfg.Channel
		if ch == "" {
			ch = DefaultSCNChannel
		}
		sender := cfg.SenderName
		if sender == "" {
			sender = DefaultSenderName
		}
		if _, err := s.SendSCN(ctx, cfg, SCNMessage{
			Title: "yotto: Testnachricht", Content: "Verbindung „" + c.Name + "“ funktioniert.", Channel: ch, SenderName: sender,
		}); err != nil {
			return "", err
		}
		return "Testnachricht gesendet (Kanal " + ch + ").", nil

	case models.ConnectionTypeGit:
		cfg, err := Decode[GitConfig](c, c.Type)
		if err != nil {
			return "", err
		}
		if cfg.Branch == "" {
			cfg.Branch = DefaultBranch
		}
		if err := ValidateRemote(cfg.Remote); err != nil {
			return "", err
		}
		if err := ValidateBranch(cfg.Branch); err != nil {
			return "", err
		}
		out, err := s.lsRemote(ctx, cfg, "test_"+string(c.ID))
		if err != nil {
			return "", err
		}
		if out == "" {
			return "Verbunden: Branch " + cfg.Branch + " gibt es noch nicht, er entsteht beim ersten Push.", nil
		}
		hash := strings.Fields(out)[0]
		return "Verbunden: Branch " + cfg.Branch + " auf " + hash[:min(7, len(hash))] + ".", nil

	case models.ConnectionTypeYouTube:
		cfg, err := Decode[YouTubeConfig](c, c.Type)
		if err != nil {
			return "", err
		}
		cl, err := s.youtubeClient(cfg)
		if err != nil {
			return "", err
		}
		if err := cl.Ping(ctx); err != nil {
			return "", err
		}
		return "API-Key gültig (1 Quota-Einheit verbraucht).", nil

	case models.ConnectionTypeYouTubeAccount:
		cfg, err := Decode[YouTubeAccountConfig](c, c.Type)
		if err != nil {
			return "", err
		}
		acc, err := s.youtubeAccount(cfg, c)
		if err != nil {
			return "", err
		}
		if err := acc.Check(ctx); err != nil {
			return "", err
		}
		return "Angemeldet, Watch Later ist lesbar.", nil

	case models.ConnectionTypeLLM:
		cfg, err := Decode[LLMConfig](c, c.Type)
		if err != nil {
			return "", err
		}
		cl, err := s.llmClient(cfg)
		if err != nil {
			return "", err
		}
		if err := cl.Ping(ctx); err != nil {
			return "", err
		}
		return "Modell " + cfg.Model + " antwortet.", nil
	}
	return "", exerr.New(yotto.ErrValidation, "Unbekannter Verbindungstyp.").Build()
}

// Explain turns an error of a client of type t into a German sentence for the UI.
func Explain(t models.ConnectionType, err error) string {
	if t == models.ConnectionTypeSCN {
		if m := explainSCN(err); m != "" {
			return m
		}
	}
	if se, ok := httpx.AsStatus(err); ok {
		return explainStatus(t, se)
	}
	if t == models.ConnectionTypeGit {
		if m := explainGit(err); m != "" {
			return m
		}
	}
	var dnsErr *net.DNSError
	var certErr *tls.CertificateVerificationError
	var uaErr x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var jsonErr *json.SyntaxError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "Zeitüberschreitung: der Server antwortet nicht."
	case errors.Is(err, context.Canceled):
		return "Abgebrochen."
	case errors.As(err, &dnsErr):
		return "Server nicht gefunden: " + dnsErr.Name + "."
	case errors.Is(err, syscall.ECONNREFUSED):
		return "Verbindung abgelehnt: läuft der Server, stimmt der Port?"
	case errors.As(err, &certErr), errors.As(err, &uaErr), errors.As(err, &hostErr):
		return "TLS-Zertifikat des Servers ist nicht vertrauenswürdig."
	case errors.As(err, &jsonErr):
		return "Unerwartete Antwort: kein gültiges JSON (URL prüfen)."
	case exerr.IsType(err, yotto.ErrValidation), exerr.IsType(err, yotto.ErrConfig):
		return exerr.FromError(err).Message
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "Zeitüberschreitung: der Server antwortet nicht."
	}
	return "Fehler: " + httpx.Shorten(errorText(err), 300)
}

func errorText(err error) string {
	var parts []string
	for curr := exerr.FromError(err); curr != nil; curr = curr.OriginalError {
		if curr.Message != "" && (len(parts) == 0 || parts[len(parts)-1] != curr.Message) {
			parts = append(parts, curr.Message)
		}
	}
	if len(parts) == 0 {
		return err.Error()
	}
	return strings.Join(parts, ": ")
}

func explainStatus(t models.ConnectionType, se *httpx.StatusError) string {
	code := "HTTP " + strconv.Itoa(se.Status)
	detail := ""
	if se.Message != "" {
		detail = " (" + se.Message + ")"
	}
	switch t {
	case models.ConnectionTypeWebDAV:
		switch se.Status {
		case 401:
			return "Benutzername oder Passwort falsch."
		case 403:
			return "Zugriff verweigert: der Benutzer darf diesen Ordner nicht lesen."
		case 404:
			return "Ordner nicht gefunden: URL prüfen (Nextcloud: …/remote.php/dav/files/<benutzer>/)."
		case 405, 501:
			return "Unter dieser URL antwortet kein WebDAV-Server."
		case 301, 302, 303, 307, 308:
			return "Der Server leitet weiter (" + code + "): URL prüfen (https statt http? Nextcloud: …/remote.php/dav/files/<benutzer>/)."
		case 507:
			return "Speicher auf dem WebDAV-Server voll."
		}
	case models.ConnectionTypeYouTube:
		switch se.Reason {
		case "keyInvalid", "API_KEY_INVALID":
			return "API-Key ungültig."
		case "quotaExceeded", "dailyLimitExceeded", "RESOURCE_EXHAUSTED":
			return "Kontingent der YouTube Data API erschöpft (Reset um Mitternacht pazifischer Zeit)."
		case "rateLimitExceeded", "userRateLimitExceeded":
			return "Rate-Limit der YouTube Data API erreicht, später erneut versuchen."
		case "accessNotConfigured", "SERVICE_DISABLED":
			return "YouTube Data API v3 ist im Google-Cloud-Projekt des Keys nicht aktiviert."
		case "ipRefererBlocked", "forbidden", "PERMISSION_DENIED":
			return "Der Key darf die YouTube Data API nicht nutzen (Einschränkungen des Keys prüfen)."
		case "playlistNotFound":
			return "Playlist nicht gefunden oder privat."
		}
		if se.Status == 400 && strings.Contains(strings.ToLower(se.Message), "api key") {
			return "API-Key ungültig."
		}
	case models.ConnectionTypeYouTubeAccount:
		switch {
		case se.Reason == "invalid_grant", se.Status == 401:
			return "Anmeldung abgelaufen oder widerrufen: in der Verbindung neu anmelden."
		case se.Reason == "access_denied":
			return "Die Anmeldung wurde abgelehnt."
		case se.Reason == "expired_token":
			return "Der Code ist abgelaufen."
		case se.Reason == "invalid_client":
			return "YouTube akzeptiert die Kennung der TV-App nicht mehr: in der Verbindung neu anmelden."
		case se.Status == 404:
			return "Playlist nicht gefunden oder für dieses Konto nicht zugänglich."
		}
	case models.ConnectionTypeLLM:
		switch {
		case se.Reason == "invalid_api_key" || se.Status == 401:
			return "API-Key ungültig."
		case se.Reason == "model_not_found" || se.Status == 404:
			return "Modell nicht gefunden: Name prüfen und ob das Konto Zugriff hat."
		case se.Reason == "insufficient_quota":
			return "Kein Guthaben bzw. Kontingent mehr beim Anbieter."
		case se.Status == 429:
			return "Rate-Limit erreicht, später erneut versuchen."
		case se.Status == 403:
			return "Zugriff verweigert" + detail + "."
		}
	}
	switch {
	case se.Status == 401:
		return "Zugangsdaten falsch (" + code + ")."
	case se.Status == 403:
		return "Zugriff verweigert (" + code + ")" + detail + "."
	case se.Status == 404:
		return "Nicht gefunden (" + code + "): URL prüfen."
	case se.Status >= 500:
		return "Serverfehler (" + code + ")" + detail + "."
	}
	return code + detail + "."
}

func explainGit(err error) string {
	msg := errorText(err)
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "permission denied (publickey"):
		return "SSH-Key wird nicht akzeptiert: Public Key als Deploy-Key mit Schreibrecht im Repo eintragen."
	case strings.Contains(low, "host key verification failed"), strings.Contains(low, "remote host identification has changed"):
		return "Host-Key des Servers passt nicht zum gespeicherten (known_hosts unter <data>/git prüfen)."
	case strings.Contains(low, "could not resolve hostname"):
		return "Host nicht gefunden."
	case strings.Contains(low, "connection refused"):
		return "Verbindung abgelehnt: läuft der Server, stimmt der Port?"
	case strings.Contains(low, "timed out"):
		return "Zeitüberschreitung: der Server antwortet nicht."
	case strings.Contains(low, "authentication failed"), strings.Contains(low, "could not read username"):
		return "Benutzername oder Passwort falsch bzw. fehlen (für HTTPS-Remotes ohne Zugangsdaten ein SSH-Remote verwenden)."
	case strings.Contains(low, "repository not found"), strings.Contains(low, "does not appear to be a git repository"),
		strings.Contains(low, "not found"), strings.Contains(low, "no such file"):
		return "Repository nicht gefunden: Pfad prüfen und ob der Key Zugriff hat."
	case strings.Contains(low, "ls-remote failed"):
		line := msg
		if i := strings.LastIndex(strings.TrimSpace(msg), "\n"); i >= 0 {
			line = msg[i+1:]
		}
		return "git: " + httpx.Shorten(line, 300)
	}
	return ""
}
