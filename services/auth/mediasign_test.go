package auth

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func signed(t *testing.T, s *MediaSigner, path string) url.Values {
	t.Helper()
	u, err := url.Parse(s.Sign(path, "ACCabc"))
	if err != nil {
		t.Fatal(err)
	}
	if u.Path != path {
		t.Fatalf("signed path %q", u.Path)
	}
	return u.Query()
}

func TestMediaSigner(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := NewMediaSigner([]byte("0123456789abcdef0123456789abcdef"))
	s.now = func() time.Time { return now }

	q := signed(t, s, "/media/file/VIDx")
	acc, err := s.Verify("/media/file/VIDx", q)
	if err != nil || acc != "ACCabc" {
		t.Fatalf("valid signature rejected: %v %q", err, acc)
	}

	with := func(k, v string) url.Values {
		c := url.Values{}
		for kk, vv := range q {
			c[kk] = append([]string(nil), vv...)
		}
		c.Set(k, v)
		return c
	}
	cases := map[string]struct {
		path string
		q    url.Values
	}{
		"other path":     {"/media/download/VIDx", q},
		"other video":    {"/media/file/VIDy", q},
		"other account":  {"/media/file/VIDx", with("a", "ACCother")},
		"later expiry":   {"/media/file/VIDx", with("e", q.Get("e")+"0")},
		"flipped sig":    {"/media/file/VIDx", with("s", strings.ToUpper(q.Get("s")))},
		"truncated sig":  {"/media/file/VIDx", with("s", q.Get("s")[:20])},
		"missing sig":    {"/media/file/VIDx", with("s", "")},
		"missing expiry": {"/media/file/VIDx", with("e", "")},
		"missing acc":    {"/media/file/VIDx", with("a", "")},
	}
	for name, c := range cases {
		if _, err := s.Verify(c.path, c.q); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	other := NewMediaSigner([]byte("another-secret-another-secret-xx"))
	other.now = s.now
	if _, err := other.Verify("/media/file/VIDx", q); err == nil {
		t.Error("signature of another secret accepted")
	}

	now = now.Add(MediaURLLifetime - time.Second)
	if _, err := s.Verify("/media/file/VIDx", q); err != nil {
		t.Errorf("rejected before expiry: %v", err)
	}
	now = now.Add(2 * time.Second)
	if _, err := s.Verify("/media/file/VIDx", q); err == nil {
		t.Error("expired signature accepted")
	}
}
