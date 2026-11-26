package ytdlp

import (
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"yotto"
	"yotto/services/jobs"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

// SplitArgs splits options written in yt-dlp config-file syntax the way yt-dlp reads them (Python
// shlex.split(comments=True)): whitespace separates, single quotes are literal, double quotes allow \" and \\,
// a backslash outside quotes escapes the next character, an unquoted '#' comments out the rest of the line.
func SplitArgs(s string) ([]string, error) {
	var res []string
	var cur strings.Builder
	inTok := false
	flush := func() {
		if inTok {
			res = append(res, cur.String())
		}
		cur.Reset()
		inTok = false
	}
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch c {
		case '\'':
			inTok = true
			j := i + 1
			for j < len(rs) && rs[j] != '\'' {
				j++
			}
			if j >= len(rs) {
				return nil, validationErr("Schließendes ' fehlt.")
			}
			cur.WriteString(string(rs[i+1 : j]))
			i = j
		case '"':
			inTok = true
			i++
			for ; ; i++ {
				if i >= len(rs) {
					return nil, validationErr("Schließendes \" fehlt.")
				}
				if rs[i] == '"' {
					break
				}
				if rs[i] == '\\' && i+1 < len(rs) && (rs[i+1] == '"' || rs[i+1] == '\\') {
					i++
				}
				cur.WriteRune(rs[i])
			}
		case '\\':
			if i+1 >= len(rs) {
				return nil, validationErr("„\\“ am Ende ohne folgendes Zeichen.")
			}
			inTok = true
			i++
			cur.WriteRune(rs[i])
		case '#':
			flush()
			for i+1 < len(rs) && rs[i+1] != '\n' {
				i++
			}
		case ' ', '\t', '\r', '\n':
			flush()
		default:
			inTok = true
			cur.WriteRune(c)
		}
	}
	flush()
	return res, nil
}

func validationErr(msg string) error {
	return exerr.New(yotto.ErrValidation, msg).Build()
}

// managed are the options yotto sets itself; presets and global arguments must not contain them.
var managed = []struct {
	long  []string
	short byte
	where string
}{
	{[]string{"--output"}, 'o', "Output-Template des Tasks"},
	{[]string{"--paths"}, 'P', "Output-Template des Tasks"},
	{[]string{"--download-archive", "--no-download-archive"}, 0, "Archive-Pfad des Tasks"},
	{[]string{"--cookies", "--no-cookies", "--cookies-from-browser", "--no-cookies-from-browser"}, 0, "Cookies-Datei auf der yt-dlp-Seite"},
	{[]string{"--proxy"}, 0, "Proxy auf der yt-dlp-Seite"},
	{[]string{"--limit-rate"}, 'r', "Rate-Limit auf der yt-dlp-Seite"},
	{[]string{"--sleep-requests", "--sleep-interval", "--min-sleep-interval", "--max-sleep-interval"}, 0, "Sleep-Intervalle auf der yt-dlp-Seite"},
	{[]string{"--config-location", "--config-locations", "--ignore-config", "--no-config", "--no-config-locations"}, 0, "yotto übergibt alle Optionen direkt"},
	{[]string{"--update", "--no-update", "--update-to"}, 'U', "Update-Job von yotto"},
	{[]string{"--batch-file", "--no-batch-file", "--load-info-json"}, 'a', "Quelle ist immer die YouTube-Playlist"},
	{[]string{"--exec", "--no-exec", "--exec-before-download"}, 0, "nicht erlaubt"},
	{[]string{"--newline", "--no-progress", "--progress"}, 0, "Fortschrittsausgabe von yotto"},
	{[]string{"--simulate", "--no-simulate"}, 's', "Dry-Run des Download-Moduls"},
}

// ValidateUserArgs parses preset or global arguments and rejects options yotto manages itself.
func ValidateUserArgs(text string) ([]string, error) {
	args, err := SplitArgs(text)
	if err != nil {
		return nil, err
	}
	for _, a := range args {
		if !strings.HasPrefix(a, "-") || a == "-" || a == "--" {
			continue
		}
		name, _, _ := strings.Cut(a, "=")
		for _, m := range managed {
			hit := false
			for _, l := range m.long {
				if name == l {
					hit = true
				}
			}
			if !strings.HasPrefix(a, "--") && m.short != 0 && a[1] == m.short {
				hit = true
			}
			if hit {
				return nil, validationErr("„" + a + "“ setzt yotto selbst (" + m.where + ").")
			}
		}
	}
	return args, nil
}

// Settings are the global yt-dlp options of the yt-dlp page; empty values are left out.
type Settings struct {
	GlobalArgs string
	// RateLimit in yt-dlp syntax, e.g. "500K"
	RateLimit string
	// seconds
	SleepRequests    string
	SleepInterval    string
	MaxSleepInterval string
	// Proxy is a secret (it may carry credentials): never log or render it.
	Proxy string
}

// BuildInput is everything one yt-dlp call of a download task needs.
type BuildInput struct {
	PresetArgs string
	Settings   Settings
	// CookiesFile is the absolute path of the cookie file, "" for none.
	CookiesFile string
	// ArchiveFile is the local copy of the task's download archive.
	ArchiveFile string
	// OutputDir is the job's temp directory; OutputTemplate the task's file name template.
	OutputDir      string
	OutputTemplate string
	PlaylistID     string
	Simulate       bool
	// MovedFile receives one line "<video id> <final media path>" per finished video (yt-dlp --print-to-file
	// after_move); "" = no report.
	MovedFile string
}

// MovedTemplate is the after_move line MovedFile receives.
const MovedTemplate = "%(id)s %(filepath)s"

// PlaylistURL is the source URL of a YouTube playlist.
func PlaylistURL(id string) string {
	return "https://www.youtube.com/playlist?list=" + id
}

// FixedArgs are always passed, like yt-backup did.
var FixedArgs = []string{"--no-write-playlist-metafiles", "--no-overwrites", "--restrict-filenames", "--ignore-errors"}

// BuildArgs returns the yt-dlp arguments (without the program). Order: --ignore-config, preset, global arguments,
// the fixed flags, --newline, archive, output, rate limit, proxy, sleep, cookies, moved-file report, --simulate, URL; options yotto
// manages come after the user's ones, so they always win.
func BuildArgs(in BuildInput) ([]string, error) {
	preset, err := ValidateUserArgs(in.PresetArgs)
	if err != nil {
		return nil, exerr.Wrap(err, "Preset: "+exerr.FromError(err).Message).WithType(yotto.ErrValidation).Build()
	}
	global, err := ValidateUserArgs(in.Settings.GlobalArgs)
	if err != nil {
		return nil, exerr.Wrap(err, "Globale Argumente: "+exerr.FromError(err).Message).WithType(yotto.ErrValidation).Build()
	}
	if in.ArchiveFile == "" || in.OutputDir == "" || in.OutputTemplate == "" || in.PlaylistID == "" {
		return nil, exerr.New(yotto.ErrInternal, "incomplete yt-dlp build input").Build()
	}

	args := []string{"--ignore-config"}
	args = append(args, preset...)
	args = append(args, global...)
	args = append(args, FixedArgs...)
	args = append(args, "--newline")
	args = append(args, "--download-archive", in.ArchiveFile)
	args = append(args, "--output", filepath.Join(in.OutputDir, in.OutputTemplate))
	opt := func(name string, v string) {
		if v = strings.TrimSpace(v); v != "" {
			args = append(args, name, v)
		}
	}
	opt("--limit-rate", in.Settings.RateLimit)
	opt("--proxy", in.Settings.Proxy)
	opt("--sleep-requests", in.Settings.SleepRequests)
	opt("--sleep-interval", in.Settings.SleepInterval)
	if strings.TrimSpace(in.Settings.SleepInterval) != "" {
		opt("--max-sleep-interval", in.Settings.MaxSleepInterval)
	}
	opt("--cookies", in.CookiesFile)
	if in.MovedFile != "" {
		args = append(args, "--print-to-file", "after_move:"+MovedTemplate, in.MovedFile)
	}
	if in.Simulate {
		args = append(args, "--simulate")
	}
	args = append(args, PlaylistURL(in.PlaylistID))
	return args, nil
}

// FlatInput is a listing of a playlist without downloading (--flat-playlist -J).
type FlatInput struct {
	Settings    Settings
	CookiesFile string
	PlaylistID  string
}

// BuildFlatArgs returns the arguments of a playlist listing: --ignore-config, global arguments, --flat-playlist,
// --dump-single-json, proxy, sleep, cookies, URL. Rate limit and preset do not apply to a listing.
func BuildFlatArgs(in FlatInput) ([]string, error) {
	global, err := ValidateUserArgs(in.Settings.GlobalArgs)
	if err != nil {
		return nil, exerr.Wrap(err, "Globale Argumente: "+exerr.FromError(err).Message).WithType(yotto.ErrValidation).Build()
	}
	if in.PlaylistID == "" {
		return nil, exerr.New(yotto.ErrInternal, "incomplete yt-dlp flat input").Build()
	}
	args := []string{"--ignore-config"}
	args = append(args, global...)
	args = append(args, "--flat-playlist", "--dump-single-json")
	opt := func(name string, v string) {
		if v = strings.TrimSpace(v); v != "" {
			args = append(args, name, v)
		}
	}
	opt("--proxy", in.Settings.Proxy)
	opt("--sleep-requests", in.Settings.SleepRequests)
	opt("--cookies", in.CookiesFile)
	args = append(args, PlaylistURL(in.PlaylistID))
	return args, nil
}

// QuoteArgs renders arguments for display, shell-quoted where needed (the same syntax SplitArgs reads).
func QuoteArgs(args []string) string {
	parts := make([]string, len(args))
	for i, a := range args {
		parts[i] = jobs.QuoteArg(a)
	}
	return strings.Join(parts, " ")
}

// redacted are the options whose values Redact and Secrets hide, with their placeholder.
var redacted = map[string]string{"--proxy": "<proxy>", "--cookies": "<cookies>"}

// Redact replaces secret option values (proxy, cookie file) for logs and the UI.
func Redact(args []string) []string {
	res := append([]string(nil), args...)
	for i := 0; i+1 < len(res); i++ {
		if ph, ok := redacted[res[i]]; ok {
			res[i+1] = ph
			i++
		}
	}
	return res
}

// Secrets are the strings of args that must not appear in logs or error texts: the proxy URL with its credentials
// (also percent-decoded, yt-dlp may print either) and the cookie file path. Longest first.
func Secrets(args []string) []string {
	var res []string
	add := func(v string) {
		if len(v) >= 4 && !slices.Contains(res, v) {
			res = append(res, v)
		}
	}
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--cookies":
			add(args[i+1])
		case "--proxy":
			add(args[i+1])
			u, err := url.Parse(args[i+1])
			if err != nil || u.User == nil {
				continue
			}
			add(u.User.String())
			name := u.User.Username()
			if pw, ok := u.User.Password(); ok {
				add(pw)
				add(url.PathEscape(pw))
				add(url.QueryEscape(pw))
				add(name + ":" + pw)
			} else {
				add(name)
			}
		}
	}
	slices.SortStableFunc(res, func(a, b string) int { return len(b) - len(a) })
	return res
}

// RedactText replaces every secret in s by "<redacted>".
func RedactText(s string, secrets []string) string {
	for _, sec := range secrets {
		s = strings.ReplaceAll(s, sec, "<redacted>")
	}
	return s
}
