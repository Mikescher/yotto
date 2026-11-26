package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"strconv"
	"strings"
	"time"

	"yotto"
	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

// MediaURLLifetime is how long a signed media URL stays valid. VLC re-requests ranges while seeking,
// so it has to outlast a long video; links are minted on click, never stored in rendered pages.
const MediaURLLifetime = 24 * time.Hour

// MediaSigner signs media paths for clients without the session cookie (VLC, download managers).
// A signature binds path, account, the account's current password and expiry: a new password revokes the
// account's links, and account and playlist visibility are re-checked on every request.
type MediaSigner struct {
	secret []byte
	now    func() time.Time
}

func NewMediaSigner(secret []byte) *MediaSigner {
	return &MediaSigner{secret: secret, now: time.Now}
}

// signedScope is what a signature of path covers: an HLS playlist and all segments of its video share
// "/media/hls/<id>/", so the playlist can hand its query on to the segment URIs; any other path stands for itself.
func signedScope(path string) string {
	if rest, ok := strings.CutPrefix(path, "/media/hls/"); ok {
		if id, _, ok := strings.Cut(rest, "/"); ok && id != "" {
			return "/media/hls/" + id + "/"
		}
	}
	return path
}

func (s *MediaSigner) mac(path string, acc models.Account, exp int64) string {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte("media\x00" + signedScope(path) + "\x00" + string(acc.ID) + "\x00" + strconv.FormatInt(exp, 10) + "\x00" + acc.Password))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// Sign returns path with the query parameters a (account), e (expiry, unix seconds) and s (signature).
func (s *MediaSigner) Sign(path string, acc models.Account) string {
	exp := s.now().Add(MediaURLLifetime).Unix()
	q := url.Values{}
	q.Set("a", string(acc.ID))
	q.Set("e", strconv.FormatInt(exp, 10))
	q.Set("s", s.mac(path, acc, exp))
	return path + "?" + q.Encode()
}

// HasSignature reports whether the query carries signature parameters at all.
func HasSignature(q url.Values) bool {
	return q.Get("s") != ""
}

// SignedAccount is the account a signed query claims; Verify checks the claim once the account is loaded.
func SignedAccount(q url.Values) models.AccountID {
	return models.AccountID(q.Get("a"))
}

// Verify checks the signature in q for path and the account loaded for SignedAccount(q).
func (s *MediaSigner) Verify(path string, q url.Values, acc models.Account) error {
	sig := q.Get("s")
	exp, err := strconv.ParseInt(q.Get("e"), 10, 64)
	if q.Get("a") == "" || sig == "" || err != nil {
		return exerr.New(yotto.ErrUnauthorized, "incomplete media signature").Build()
	}
	if models.AccountID(q.Get("a")) != acc.ID || !hmac.Equal([]byte(sig), []byte(s.mac(path, acc, exp))) {
		return exerr.New(yotto.ErrUnauthorized, "invalid media signature").Build()
	}
	if s.now().Unix() > exp {
		return exerr.New(yotto.ErrUnauthorized, "media signature expired").Build()
	}
	return nil
}
