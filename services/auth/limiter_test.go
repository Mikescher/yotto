package auth

import (
	"testing"
	"time"
)

func TestLoginLimiter(t *testing.T) {
	now := time.Now()
	l := NewLoginLimiter(time.Minute, 3, 5)

	for range 3 {
		if !l.Allowed("a", now) {
			t.Fatal("must be allowed before limit")
		}
		l.Fail("a", now)
	}
	if l.Allowed("a", now) {
		t.Fatal("per-ip limit not enforced")
	}
	if !l.Allowed("b", now) {
		t.Fatal("other ip must be allowed")
	}

	l.Fail("b", now)
	l.Fail("c", now)
	if l.Allowed("d", now) {
		t.Fatal("global limit not enforced")
	}

	later := now.Add(time.Minute + time.Second)
	if !l.Allowed("a", later) || !l.Allowed("d", later) {
		t.Fatal("window must expire")
	}

	l.Fail("e", later)
	l.Success("e")
	if !l.Allowed("e", later) {
		t.Fatal("success must reset the ip")
	}
}
