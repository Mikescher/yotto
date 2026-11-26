package auth

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"yotto/models"
)

var signAcc = models.Account{ID: "ACCabc", Password: "pw-one"}

func signed(t *testing.T, s *MediaSigner, path string) url.Values {
	t.Helper()
	u, err := url.Parse(s.Sign(path, signAcc))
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
	if SignedAccount(q) != signAcc.ID {
		t.Fatalf("signed account %q", SignedAccount(q))
	}
	if err := s.Verify("/media/file/VIDx", q, signAcc); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if err := s.Verify("/media/file/VIDx", q, models.Account{ID: "ACCabc", Password: "pw-two"}); err == nil {
		t.Error("signature survived a password change")
	}
	if err := s.Verify("/media/file/VIDx", q, models.Account{ID: "ACCother", Password: "pw-one"}); err == nil {
		t.Error("signature accepted for another account")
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
		if err := s.Verify(c.path, c.q, signAcc); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	other := NewMediaSigner([]byte("another-secret-another-secret-xx"))
	other.now = s.now
	if err := other.Verify("/media/file/VIDx", q, signAcc); err == nil {
		t.Error("signature of another secret accepted")
	}

	now = now.Add(MediaURLLifetime - time.Second)
	if err := s.Verify("/media/file/VIDx", q, signAcc); err != nil {
		t.Errorf("rejected before expiry: %v", err)
	}
	now = now.Add(2 * time.Second)
	if err := s.Verify("/media/file/VIDx", q, signAcc); err == nil {
		t.Error("expired signature accepted")
	}
}

func TestMediaSignerHLSScope(t *testing.T) {
	s := NewMediaSigner([]byte("0123456789abcdef0123456789abcdef"))
	q := signed(t, s, "/media/hls/VIDx/index.m3u8")
	for _, p := range []string{"/media/hls/VIDx/index.m3u8", "/media/hls/VIDx/abcdefgh12-0.ts", "/media/hls/VIDx/abcdefgh12-417.ts"} {
		if err := s.Verify(p, q, signAcc); err != nil {
			t.Errorf("%s: rejected: %v", p, err)
		}
	}
	for _, p := range []string{"/media/hls/VIDy/index.m3u8", "/media/hls/VIDy/abcdefgh12-0.ts", "/media/file/VIDx", "/media/hls/VIDx", "/media/live/VIDx"} {
		if err := s.Verify(p, q, signAcc); err == nil {
			t.Errorf("%s: accepted with the signature of another scope", p)
		}
	}
	if err := s.Verify("/media/hls/VIDx/index.m3u8", signed(t, s, "/media/file/VIDx"), signAcc); err == nil {
		t.Error("file signature accepted for the HLS playlist")
	}
}
