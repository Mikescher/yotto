package views

import (
	"strconv"
	"time"
)

func FormatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return strconv.FormatInt(n, 10) + " B"
	}
	units := []string{"KB", "MB", "GB", "TB", "PB"}
	v := float64(n) / unit
	i := 0
	for v >= unit && i < len(units)-1 {
		v /= unit
		i++
	}
	prec := 1
	if v >= 100 {
		prec = 0
	}
	return strconv.FormatFloat(v, 'f', prec, 64) + " " + units[i]
}

// RelTime is a short German "time ago" ("vor 3 h"); older than a week shows the date.
func RelTime(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "gerade eben"
	case d < time.Hour:
		return "vor " + strconv.Itoa(int(d.Minutes())) + " min"
	case d < 24*time.Hour:
		return "vor " + strconv.Itoa(int(d.Hours())) + " h"
	case d < 7*24*time.Hour:
		return "vor " + strconv.Itoa(int(d.Hours()/24)) + " d"
	default:
		return t.Local().Format("02.01.2006")
	}
}

func FormatTime(t time.Time) string {
	return t.Local().Format("02.01.2006 15:04:05")
}

// FormatInt groups thousands with a narrow no-break space (unambiguous next to "2.8 GB").
func FormatInt(n int64) string {
	s := strconv.FormatInt(n, 10)
	if n < 0 || len(s) <= 3 {
		return s
	}
	var out []byte
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, "\u202f"...)
		}
		out = append(out, c)
	}
	return string(out)
}
