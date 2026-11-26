package fsprobe

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestCachedDoesNotBlockOnSlowProbe(t *testing.T) {
	release := make(chan struct{})
	var runs atomic.Int32
	c := NewCached(func() int {
		runs.Add(1)
		<-release
		return 42
	}, time.Minute, 20*time.Millisecond)

	start := time.Now()
	r := c.Get()
	if !r.Pending || time.Since(start) > time.Second {
		t.Fatalf("first get: %+v after %s", r, time.Since(start))
	}
	time.Sleep(30 * time.Millisecond)
	r = c.Get()
	if !r.Pending || r.Busy < 30*time.Millisecond || runs.Load() != 1 {
		t.Fatalf("second get: %+v, %d runs", r, runs.Load())
	}

	close(release)
	r = c.Get()
	if r.Pending || r.Value != 42 || r.Busy != 0 {
		t.Fatalf("after release: %+v", r)
	}
	if c.Get(); runs.Load() != 1 {
		t.Fatalf("cached value re-probed: %d runs", runs.Load())
	}
}

func TestPaths(t *testing.T) {
	dir := t.TempDir()
	p := NewPaths(time.Minute, time.Second)
	res := p.StatAll([]string{dir, dir + "/missing"})
	if r := res[dir]; r.Pending || !r.Value.Exists || !r.Value.IsDir {
		t.Errorf("dir: %+v", r)
	}
	if r := res[dir+"/missing"]; r.Pending || r.Value.Exists {
		t.Errorf("missing: %+v", r)
	}
	if st, ok := StatTimeout(dir, time.Second); !ok || !st.IsDir {
		t.Errorf("StatTimeout: %+v %v", st, ok)
	}
}
