// Package fsprobe runs file system checks for pages without letting a hung mount (NFS/SMB hard mount) block
// the request: a stat in uninterruptible sleep cannot be cancelled, so it runs detached, at most once at a time
// per key, and callers wait only briefly and otherwise get the last known result.
package fsprobe

import (
	"os"
	"sync"
	"time"
)

// Cached keeps the result of fn for TTL; Get waits at most Wait for a fresh run.
type Cached[T any] struct {
	fn   func() T
	ttl  time.Duration
	wait time.Duration

	mu      sync.Mutex
	val     T
	has     bool
	at      time.Time
	running chan struct{}
	started time.Time
}

func NewCached[T any](fn func() T, ttl time.Duration, wait time.Duration) *Cached[T] {
	return &Cached[T]{fn: fn, ttl: ttl, wait: wait}
}

// Result of Get: Pending = no result is known yet; Busy = the current run has been going on for that long (0 = idle).
type Result[T any] struct {
	Value   T
	Pending bool
	Busy    time.Duration
}

func (c *Cached[T]) Get() Result[T] {
	c.mu.Lock()
	if c.has && time.Since(c.at) < c.ttl {
		v := c.val
		c.mu.Unlock()
		return Result[T]{Value: v}
	}
	if c.running == nil {
		done := make(chan struct{})
		c.running, c.started = done, time.Now()
		go func() {
			v := c.fn()
			c.mu.Lock()
			c.val, c.has, c.at, c.running = v, true, time.Now(), nil
			c.mu.Unlock()
			close(done)
		}()
	}
	done, started := c.running, c.started
	c.mu.Unlock()

	t := time.NewTimer(c.wait)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	res := Result[T]{Value: c.val, Pending: !c.has}
	if c.running != nil {
		res.Busy = time.Since(started)
	}
	return res
}

// Stat is the outcome of os.Stat for a directory.
type Stat struct {
	Exists bool
	IsDir  bool
}

// Paths caches os.Stat per path.
type Paths struct {
	ttl  time.Duration
	wait time.Duration

	mu sync.Mutex
	m  map[string]*Cached[Stat]
}

func NewPaths(ttl time.Duration, wait time.Duration) *Paths {
	return &Paths{ttl: ttl, wait: wait, m: map[string]*Cached[Stat]{}}
}

// StatAll stats all paths in parallel and returns within about one wait period.
func (p *Paths) StatAll(paths []string) map[string]Result[Stat] {
	res := make(map[string]Result[Stat], len(paths))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, path := range paths {
		c := p.entry(path)
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := c.Get()
			mu.Lock()
			res[path] = r
			mu.Unlock()
		}()
	}
	wg.Wait()
	return res
}

func (p *Paths) entry(path string) *Cached[Stat] {
	p.mu.Lock()
	defer p.mu.Unlock()
	c, ok := p.m[path]
	if !ok {
		c = NewCached(func() Stat {
			fi, err := os.Stat(path)
			if err != nil {
				return Stat{}
			}
			return Stat{Exists: true, IsDir: fi.IsDir()}
		}, p.ttl, p.wait)
		p.m[path] = c
	}
	return c
}

// StatTimeout stats path once, uncached; ok = false if it did not return within d (the stat keeps running detached).
func StatTimeout(path string, d time.Duration) (Stat, bool) {
	ch := make(chan Stat, 1)
	go func() {
		fi, err := os.Stat(path)
		if err != nil {
			ch <- Stat{}
			return
		}
		ch <- Stat{Exists: true, IsDir: fi.IsDir()}
	}()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case st := <-ch:
		return st, true
	case <-t.C:
		return Stat{}, false
	}
}
