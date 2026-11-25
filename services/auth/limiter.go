package auth

import (
	"sync"
	"time"
)

// LoginLimiter counts failed logins per client IP and globally within a sliding window.
// The global limit also caps attackers that rotate (or spoof) their IP.
type LoginLimiter struct {
	mu        sync.Mutex
	window    time.Duration
	perIP     int
	global    int
	failsByIP map[string][]time.Time
	failsAll  []time.Time
}

func NewLoginLimiter(window time.Duration, perIP int, global int) *LoginLimiter {
	return &LoginLimiter{
		window:    window,
		perIP:     perIP,
		global:    global,
		failsByIP: make(map[string][]time.Time),
	}
}

func (l *LoginLimiter) Allowed(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.prune(now)

	return len(l.failsByIP[ip]) < l.perIP && len(l.failsAll) < l.global
}

func (l *LoginLimiter) Fail(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.failsByIP[ip] = append(l.failsByIP[ip], now)
	l.failsAll = append(l.failsAll, now)
}

func (l *LoginLimiter) Success(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	delete(l.failsByIP, ip)
}

func (l *LoginLimiter) prune(now time.Time) {
	cutoff := now.Add(-l.window)

	for ip, arr := range l.failsByIP {
		arr = dropBefore(arr, cutoff)
		if len(arr) == 0 {
			delete(l.failsByIP, ip)
		} else {
			l.failsByIP[ip] = arr
		}
	}
	l.failsAll = dropBefore(l.failsAll, cutoff)
}

func dropBefore(arr []time.Time, cutoff time.Time) []time.Time {
	i := 0
	for i < len(arr) && !arr[i].After(cutoff) {
		i++
	}
	return arr[i:]
}
