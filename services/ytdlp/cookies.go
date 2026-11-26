package ytdlp

import (
	"bufio"
	"bytes"
	"sort"
	"strconv"
	"strings"
	"time"
)

// authCookies are the YouTube login cookies; once one of them expires, yt-dlp is logged out.
var authCookies = map[string]bool{
	"LOGIN_INFO": true, "SID": true, "HSID": true, "SSID": true, "APISID": true, "SAPISID": true,
	"__Secure-1PSID": true, "__Secure-3PSID": true, "__Secure-1PAPISID": true, "__Secure-3PAPISID": true,
}

// CookieWarnBefore: an upcoming expiry is reported this long in advance.
const CookieWarnBefore = 14 * 24 * time.Hour

type AuthCookie struct {
	Name   string
	Domain string
	// Expires is nil for a session cookie.
	Expires *time.Time
}

// CookieInfo describes a Netscape cookie file without its values.
type CookieInfo struct {
	HasHeader bool
	Total     int
	// Invalid counts lines that are neither comments nor cookies.
	Invalid int
	// YouTube counts the cookies of youtube.com.
	YouTube int
	Auth    []AuthCookie
	// ExpiresAt is the earliest expiry of the login cookies; nil if none has one.
	ExpiresAt *time.Time
}

func isYouTubeDomain(d string) bool {
	d = strings.TrimPrefix(strings.ToLower(d), ".")
	return d == "youtube.com" || strings.HasSuffix(d, ".youtube.com")
}

// ParseCookies reads a Netscape/Mozilla cookies.txt (the format of yt-dlp --cookies).
func ParseCookies(data []byte) (CookieInfo, error) {
	var info CookieInfo
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	first := true
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if first {
			line = strings.TrimPrefix(line, "\uFEFF")
			if strings.HasPrefix(line, "# Netscape HTTP Cookie File") || strings.HasPrefix(line, "# HTTP Cookie File") {
				info.HasHeader = true
			}
			first = false
		}
		if strings.HasPrefix(line, "#HttpOnly_") {
			line = strings.TrimPrefix(line, "#HttpOnly_")
		} else if strings.HasPrefix(line, "#") || strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 7 {
			info.Invalid++
			continue
		}
		exp, err := strconv.ParseInt(strings.TrimSpace(f[4]), 10, 64)
		if err != nil {
			fl, ferr := strconv.ParseFloat(strings.TrimSpace(f[4]), 64)
			if ferr != nil {
				info.Invalid++
				continue
			}
			exp = int64(fl)
		}
		info.Total++
		if !isYouTubeDomain(f[0]) {
			continue
		}
		info.YouTube++
		if !authCookies[f[5]] {
			continue
		}
		c := AuthCookie{Name: f[5], Domain: f[0]}
		if exp > 0 {
			c.Expires = new(time.Unix(exp, 0))
			if info.ExpiresAt == nil || c.Expires.Before(*info.ExpiresAt) {
				info.ExpiresAt = c.Expires
			}
		}
		info.Auth = append(info.Auth, c)
	}
	if err := sc.Err(); err != nil {
		return info, validationErr("Cookie-Datei unlesbar: " + err.Error())
	}
	if info.Total == 0 {
		return info, validationErr("Keine Cookies gefunden; erwartet wird eine cookies.txt im Netscape-Format (z. B. aus einer Browser-Erweiterung oder yt-dlp --cookies-from-browser).")
	}
	sort.Slice(info.Auth, func(i, j int) bool { return info.Auth[i].Name < info.Auth[j].Name })
	return info, nil
}

type CookieState string

const (
	CookiesNone     CookieState = "none"
	CookiesOK       CookieState = "ok"
	CookiesExpiring CookieState = "expiring"
	CookiesExpired  CookieState = "expired"
	// CookiesNoLogin: the file holds no YouTube login cookies, or only session ones.
	CookiesNoLogin CookieState = "nologin"
)

// State classifies the file at now.
func (c CookieInfo) State(now time.Time) CookieState {
	switch {
	case len(c.Auth) == 0 || c.ExpiresAt == nil:
		return CookiesNoLogin
	case !c.ExpiresAt.After(now):
		return CookiesExpired
	case c.ExpiresAt.Sub(now) < CookieWarnBefore:
		return CookiesExpiring
	default:
		return CookiesOK
	}
}
