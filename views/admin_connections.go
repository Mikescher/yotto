package views

import (
	"time"

	"yotto/models"
	"yotto/services/connections"
)

type ConnectionRow struct {
	models.Connection
	Usages   []connections.Usage
	Selected bool
}

func (r ConnectionRow) href() string {
	return "/admin/connections/" + string(r.ID) + "#detail"
}

// ConnectionForm is the detail form; Values hold non-secret inputs only.
type ConnectionForm struct {
	ID     models.ConnectionID
	Spec   connections.TypeSpec
	Name   string
	Values map[string]string
	// SecretSet: the stored config has a value for this secret field
	SecretSet map[string]bool
	Usages    []connections.Usage
	Key       *connections.KeyInfo
	KeyError  string

	LastTestOK     *bool
	LastTestResult string
	LastTestAt     *time.Time

	// SignedIn and Login are the state of a YouTube account; Login is nil unless a login is waiting or has failed.
	SignedIn bool
	Login    *connections.YouTubeLogin

	Error string
}

func (f ConnectionForm) IsNew() bool {
	return f.ID == ""
}

func (f ConnectionForm) Title() string {
	if f.IsNew() {
		return "Neue Verbindung: " + f.Spec.Label()
	}
	return f.Name
}

func (f ConnectionForm) action() string {
	if f.IsNew() {
		return "/admin/connections"
	}
	return "/admin/connections/" + string(f.ID)
}

func (f ConnectionForm) path(sub string) string {
	return "/admin/connections/" + string(f.ID) + "/" + sub
}

func (f ConnectionForm) isGit() bool {
	return f.Spec.Type == models.ConnectionTypeGit
}

func (f ConnectionForm) isYouTubeAccount() bool {
	return f.Spec.Type == models.ConnectionTypeYouTubeAccount
}

// showTest: a YouTube account shows its test result in the live login box instead of the head.
func (f ConnectionForm) showTest() bool {
	return f.LastTestOK != nil && !f.isYouTubeAccount()
}

func (f ConnectionForm) loginProps() liveRegionProps {
	return liveRegionProps{URL: f.path("login"), Kinds: []string{connections.LiveYouTubeLogin}}
}

func connFieldID(fl connections.Field) string {
	return "cf-" + fl.Name
}

func connFieldName(fl connections.Field) string {
	return "f." + fl.Name
}

func secretPlaceholder(f ConnectionForm, fl connections.Field) string {
	if f.SecretSet[fl.Name] {
		return "gesetzt – leer lassen = unverändert"
	}
	return fl.Placeholder
}

func newConnectionHref(t models.ConnectionType) string {
	return "/admin/connections/new?type=" + string(t) + "#detail"
}

type AdminConnectionsData struct {
	Rows     []ConnectionRow
	Selected *ConnectionForm
	Flash    string
}

// testState is the dot class and text of the last connection test.
func testState(ok *bool, at *time.Time) (string, string) {
	switch {
	case ok == nil:
		return "off", "nicht getestet"
	case *ok:
		return "ok", "ok · " + RelTime(*at)
	default:
		return "bad", "Fehler · " + RelTime(*at)
	}
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func deleteTitle(f ConnectionForm) string {
	if len(f.Usages) > 0 {
		return "Wird noch verwendet und kann nicht gelöscht werden"
	}
	return "Verbindung löschen"
}
