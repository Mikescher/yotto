package views

import (
	"strconv"
	"strings"
	"time"

	"yotto/models"
	"yotto/services/ytdlp"
)

type AdminYtdlpData struct {
	Status   ytdlp.Status
	Presets  []ytdlp.PresetRow
	Selected *PresetForm
	Settings YtdlpSettingsForm
	Cookies  *ytdlp.CookieStatus
	// Example is the command line of a download with the selected (or first) preset, secrets replaced.
	Example     string
	ExampleName string
	Flash       string
	// Error belongs to the form named by ErrorAt: "settings", "cookies" or "preset" (shown in the preset box).
	Error   string
	ErrorAt string
	Now     time.Time
}

type PresetForm struct {
	ID          models.PresetID
	Name        string
	Args        string
	Description string
	Usages      []ytdlp.PresetUsage
	Error       string
}

func (f PresetForm) IsNew() bool { return f.ID == "" }

func (f PresetForm) action() string {
	if f.IsNew() {
		return "/admin/ytdlp/presets#preset"
	}
	return "/admin/ytdlp/presets/" + string(f.ID) + "#preset"
}

func (f PresetForm) title() string {
	if f.IsNew() {
		return "Neues Preset"
	}
	return f.Name
}

type YtdlpSettingsForm struct {
	GlobalArgs       string
	RateLimit        string
	SleepRequests    string
	SleepInterval    string
	MaxSleepInterval string
	ProxySet         bool
}

func presetHref(id models.PresetID) string {
	return "/admin/ytdlp/presets/" + string(id) + "#preset"
}

func presetRowSelected(d AdminYtdlpData, id models.PresetID) bool {
	return d.Selected != nil && d.Selected.ID == id
}

// argsOneLine shows preset arguments in a table cell: line breaks and comments folded into spaces.
func argsOneLine(args string) string {
	if parts, err := ytdlp.SplitArgs(args); err == nil {
		return ytdlp.QuoteArgs(parts)
	}
	return strings.Join(strings.Fields(args), " ")
}

// versionChip is class and text of the installed version's chip.
func versionChip(st ytdlp.Status) (string, string) {
	switch {
	case !st.Installed:
		return "bad", "nicht installiert"
	case st.Tool.Error != "":
		return "bad", st.Tool.Error
	case st.State.Latest != "" && st.State.Latest != st.Tool.Version:
		return "warn", "Update verfügbar: " + st.State.Latest
	case st.State.Latest != "":
		return "ok", "aktuell"
	default:
		return "", "noch nicht geprüft"
	}
}

func cookieChip(c *ytdlp.CookieStatus, now time.Time) (string, string) {
	if c == nil {
		return "", "keine Datei"
	}
	if c.Error != "" {
		return "bad", "unlesbar"
	}
	switch c.State {
	case ytdlp.CookiesExpired:
		return "bad", "abgelaufen seit " + RelTime(*c.Info.ExpiresAt)
	case ytdlp.CookiesExpiring:
		return "warn", "läuft in " + daysUntil(*c.Info.ExpiresAt, now) + " ab"
	case ytdlp.CookiesNoLogin:
		return "warn", "ohne YouTube-Anmeldung"
	default:
		return "ok", "gültig bis " + c.Info.ExpiresAt.Format("02.01.2006")
	}
}

func daysUntil(t time.Time, now time.Time) string {
	d := int(t.Sub(now).Hours() / 24)
	switch {
	case d < 1:
		return "weniger als einem Tag"
	case d == 1:
		return "1 Tag"
	default:
		return strconv.Itoa(d) + " Tagen"
	}
}

func usageText(u []ytdlp.PresetUsage) string {
	parts := make([]string, len(u))
	for i, x := range u {
		parts[i] = x.Playlist + " · " + x.Task
	}
	return strings.Join(parts, ", ")
}

func tasksLabel(n int) string {
	if n == 1 {
		return "1 Task"
	}
	return strconv.Itoa(n) + " Tasks"
}

func presetDeleteTitle(f PresetForm) string {
	if len(f.Usages) > 0 {
		return "Wird verwendet von " + usageText(f.Usages)
	}
	return ""
}

func proxyPlaceholder(set bool) string {
	if set {
		return "gesetzt – leer lassen = unverändert"
	}
	return "kein Proxy"
}

func authNames(info ytdlp.CookieInfo) string {
	seen := map[string]bool{}
	var names []string
	for _, a := range info.Auth {
		if !seen[a.Name] {
			seen[a.Name] = true
			names = append(names, a.Name)
		}
	}
	return strings.Join(names, ", ")
}
