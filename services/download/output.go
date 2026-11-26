package download

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"yotto/services/ytdlp"
)

// ErrorKind classifies a problem reported by yt-dlp.
type ErrorKind string

const (
	// KindBotCheck: YouTube asks to sign in ("Sign in to confirm you're not a bot").
	KindBotCheck ErrorKind = "botcheck"
	// KindCookies: the cookie file is invalid, expired or rotated.
	KindCookies   ErrorKind = "cookies"
	KindRateLimit ErrorKind = "ratelimit"
	// KindNetwork: connection, DNS, TLS or proxy failure.
	KindNetwork ErrorKind = "network"
	// KindPlaylist: the playlist does not exist or is private.
	KindPlaylist ErrorKind = "playlist"
	// KindUnavailable: a single video is private, removed, region-locked, members-only, …; skipped, not a failure.
	KindUnavailable ErrorKind = "unavailable"
	KindOther       ErrorKind = "other"
)

// Global reports whether the problem hits every task of the run alike (no point in running the others).
func (k ErrorKind) Global() bool {
	return k == KindBotCheck || k == KindCookies || k == KindRateLimit || k == KindNetwork
}

// severity orders the kinds when several occur: the most telling one names the failure.
var severity = map[ErrorKind]int{KindCookies: 6, KindBotCheck: 5, KindRateLimit: 4, KindNetwork: 3, KindPlaylist: 2, KindOther: 1}

var classifiers = []struct {
	kind     ErrorKind
	patterns []string
}{
	{KindCookies, []string{"cookies are no longer valid", "does not look like a netscape format cookies file", "invalid cookies", "cookies file"}},
	// before the bot check: an age gate is per video
	{KindUnavailable, []string{"sign in to confirm your age", "video unavailable", "private video", "video is private", "this video has been removed",
		"this video is not available", "is not available in your country", "geo restrict", "members-only", "join this channel",
		"premieres in", "this live event will begin", "account associated with this video has been terminated",
		"copyright claim", "has been removed for violating", "video has been removed"}},
	{KindBotCheck, []string{"not a bot", "sign in to confirm"}},
	{KindRateLimit, []string{"http error 429", "too many requests", "rate-limited", "rate limited"}},
	{KindNetwork, []string{"urlopen error", "connection refused", "connection reset", "timed out", "name or service not known",
		"temporary failure in name resolution", "network is unreachable", "no route to host", "proxyerror", "unable to connect to proxy",
		"socks", "transporterror", "remote end closed connection", "ssl:", "certificate verify failed", "connection aborted"}},
	{KindPlaylist, []string{"the playlist does not exist", "playlist does not exist", "this playlist type is unviewable", "the channel does not exist"}},
}

// ClassifyLine returns the kind of an ERROR or WARNING line of yt-dlp; ok = false for lines that are neither.
func ClassifyLine(line string) (ErrorKind, bool) {
	isErr := strings.HasPrefix(line, "ERROR:")
	isWarn := strings.HasPrefix(line, "WARNING:")
	if !isErr && !isWarn {
		return "", false
	}
	low := strings.ToLower(line)
	for _, c := range classifiers {
		for _, p := range c.patterns {
			if strings.Contains(low, p) {
				return c.kind, true
			}
		}
	}
	if isWarn {
		return "", false
	}
	return KindOther, true
}

var rexErrVideo = regexp.MustCompile(`^ERROR: \[[^\]]+\] ([A-Za-z0-9_-]{11}): `)

// Problem is a classified ERROR line, or the cookie warning.
type Problem struct {
	Kind ErrorKind
	// VideoID if the line names a video.
	VideoID string
	Line    string
}

// KindMessage is the German explanation of a failure kind for job, task status and notification.
func KindMessage(k ErrorKind) string {
	switch k {
	case KindCookies:
		return "Die YouTube-Cookies sind ungültig oder abgelaufen: neue Cookies-Datei auf der yt-dlp-Seite hochladen."
	case KindBotCheck:
		return "YouTube verlangt eine Anmeldung („Sign in to confirm you're not a bot“): Cookies auf der yt-dlp-Seite erneuern oder Proxy prüfen."
	case KindRateLimit:
		return "YouTube drosselt die Anfragen (HTTP 429): später erneut versuchen, Rate-Limit/Sleep erhöhen oder Proxy wechseln."
	case KindNetwork:
		return "Netzwerk- oder Proxy-Fehler: YouTube nicht erreichbar."
	case KindPlaylist:
		return "YouTube-Playlist nicht gefunden oder nicht öffentlich."
	case KindUnavailable:
		return "Video nicht verfügbar (privat, entfernt oder gesperrt)."
	default:
		return "yt-dlp meldet einen Fehler."
	}
}

var (
	rexItem     = regexp.MustCompile(`^\[download\] Downloading (?:item|video) (\d+) of (\d+)`)
	rexPercent  = regexp.MustCompile(`^\[download\]\s+(\d+(?:\.\d+)?)% of`)
	rexSimulate = regexp.MustCompile(`^\[info\] ([A-Za-z0-9_-]+): Downloading \d+ format`)
)

// outputParser follows yt-dlp's --newline output: progress, problems and the videos yt-dlp starts.
type outputParser struct {
	mu         sync.Mutex
	item       int
	items      int
	percent    float64
	problems   []Problem
	formats    map[string]bool
	secrets    []string
	onLine     func(line string)
	onProgress func(item, items int, percent float64)
}

// newOutputParser: secrets (ytdlp.Secrets) are replaced in every line before it is logged or classified; yt-dlp
// repeats the proxy URL in some network errors.
func newOutputParser(secrets []string, onLine func(string), onProgress func(item, items int, percent float64)) *outputParser {
	return &outputParser{formats: map[string]bool{}, secrets: secrets, onLine: onLine, onProgress: onProgress}
}

// line handles one line of stdout or stderr (called from two goroutines).
func (p *outputParser) line(l string) {
	l = ytdlp.RedactText(strings.TrimRight(l, "\r"), p.secrets)
	p.mu.Lock()
	progress := false
	if m := rexItem.FindStringSubmatch(l); m != nil {
		p.item, _ = strconv.Atoi(m[1])
		p.items, _ = strconv.Atoi(m[2])
		p.percent = 0
		progress = true
	} else if m := rexPercent.FindStringSubmatch(l); m != nil {
		p.percent, _ = strconv.ParseFloat(m[1], 64)
		progress = true
	}
	if m := rexSimulate.FindStringSubmatch(l); m != nil {
		p.formats[m[1]] = true
	}
	if k, ok := ClassifyLine(l); ok {
		pr := Problem{Kind: k, Line: l}
		if m := rexErrVideo.FindStringSubmatch(l); m != nil {
			pr.VideoID = m[1]
		}
		p.problems = append(p.problems, pr)
	}
	item, items, pct := p.item, p.items, p.percent
	p.mu.Unlock()

	// percentage lines are only progress; the final "100% … in" line stays in the log
	if (!rexPercent.MatchString(l) || strings.Contains(l, " in ")) && p.onLine != nil {
		p.onLine(l)
	}
	if progress && p.onProgress != nil {
		p.onProgress(item, items, pct)
	}
}

func (p *outputParser) result() ([]Problem, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Problem(nil), p.problems...), len(p.formats)
}

// failure decides from the problems and the exit code whether the run failed: the most severe non-video problem
// names the error; unavailable videos alone are no failure. kind is "" for success.
func failure(problems []Problem, exitCode int) (ErrorKind, string) {
	var worst *Problem
	cookieWarning := false
	for i, pr := range problems {
		if pr.Kind == KindCookies && strings.HasPrefix(pr.Line, "WARNING:") {
			cookieWarning = true
			continue
		}
		if pr.Kind == KindUnavailable || !strings.HasPrefix(pr.Line, "ERROR:") {
			continue
		}
		if worst == nil || severity[pr.Kind] > severity[worst.Kind] {
			worst = &problems[i]
		}
	}
	if worst == nil {
		if exitCode != 0 && !onlyUnavailable(problems) {
			return KindOther, fmt.Sprintf("yt-dlp endete mit Exit-Code %d.", exitCode)
		}
		return "", ""
	}
	kind := worst.Kind
	// rotated cookies show up as a warning followed by the bot check
	if kind == KindBotCheck && cookieWarning {
		kind = KindCookies
	}
	if kind == KindOther || kind == KindNetwork {
		return kind, KindMessage(kind) + " " + shortLine(worst.Line)
	}
	return kind, KindMessage(kind)
}

func onlyUnavailable(problems []Problem) bool {
	n := 0
	for _, pr := range problems {
		if strings.HasPrefix(pr.Line, "ERROR:") {
			if pr.Kind != KindUnavailable {
				return false
			}
			n++
		}
	}
	return n > 0
}

func shortLine(l string) string {
	l = strings.TrimSpace(strings.TrimPrefix(l, "ERROR:"))
	if r := []rune(l); len(r) > 240 {
		l = string(r[:240]) + "…"
	}
	return l
}
