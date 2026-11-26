package youtube

import (
	"strconv"
	"strings"
	"time"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"

	"yotto"
)

const maxDuration = time.Duration(1 << 62)

// ParseDuration parses an ISO 8601 duration as YouTube sends it (PT1H2M3S, P1DT2H, P0D, P1W).
// Years and months are rejected: their length is not fixed. Only seconds may have a fraction.
func ParseDuration(s string) (time.Duration, error) {
	fail := func() (time.Duration, error) {
		return 0, exerr.New(yotto.ErrExternal, "invalid ISO 8601 duration").Str("value", s).Build()
	}
	rest, ok := strings.CutPrefix(s, "P")
	if !ok || rest == "" {
		return fail()
	}
	var total time.Duration
	inTime := false
	units := 0
	lastRank := -1
	for rest != "" {
		if rest[0] == 'T' {
			if inTime {
				return fail()
			}
			inTime = true
			rest = rest[1:]
			if rest == "" {
				return fail()
			}
			continue
		}
		i := 0
		for i < len(rest) && (rest[i] >= '0' && rest[i] <= '9' || rest[i] == '.' || rest[i] == ',') {
			i++
		}
		if i == 0 || i == len(rest) {
			return fail()
		}
		num, unit := strings.ReplaceAll(rest[:i], ",", "."), rest[i]
		rest = rest[i+1:]

		var rank int
		var d time.Duration
		switch {
		case !inTime && unit == 'W':
			rank, d = 0, 7*24*time.Hour
		case !inTime && unit == 'D':
			rank, d = 1, 24*time.Hour
		case inTime && unit == 'H':
			rank, d = 2, time.Hour
		case inTime && unit == 'M':
			rank, d = 3, time.Minute
		case inTime && unit == 'S':
			rank, d = 4, time.Second
		default:
			return fail()
		}
		if rank <= lastRank {
			return fail()
		}
		lastRank = rank

		if strings.Contains(num, ".") {
			if unit != 'S' || rest != "" {
				return fail()
			}
			f, err := strconv.ParseFloat(num, 64)
			if err != nil || f*float64(time.Second) >= float64(maxDuration) {
				return fail()
			}
			add := time.Duration(f * float64(time.Second))
			if add > maxDuration-total {
				return fail()
			}
			total += add
		} else {
			n, err := strconv.ParseInt(num, 10, 64)
			if err != nil || n > int64(maxDuration)/int64(d) {
				return fail()
			}
			add := time.Duration(n) * d
			if add > maxDuration-total {
				return fail()
			}
			total += add
		}
		units++
	}
	if units == 0 {
		return fail()
	}
	return total, nil
}
