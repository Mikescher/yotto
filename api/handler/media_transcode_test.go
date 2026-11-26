package handler

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestWatchIdle(t *testing.T) {
	var calls atomic.Int32
	start := time.Now()
	stop := watchIdle(50*time.Millisecond, func() time.Time { return start }, func() { calls.Add(1) })
	time.Sleep(200 * time.Millisecond)
	if !stop() || calls.Load() != 1 {
		t.Fatalf("an idle stream must be stopped once: %d", calls.Load())
	}

	stop = watchIdle(50*time.Millisecond, time.Now, func() { calls.Add(1) })
	time.Sleep(200 * time.Millisecond)
	if stop() || calls.Load() != 1 {
		t.Fatal("a stream that keeps writing must not be stopped")
	}
}
