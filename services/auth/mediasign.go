package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"strconv"
	"time"

	"yotto"
	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

// MediaURLLifetime is how long a signed media URL stays valid. VLC re-requests ranges while seeking,
// so it has to outlast a long video; links are minted on click, never stored in rendered pages.
const MediaURLLifetime = 24 * time.Hour

// MediaSigner signs media paths for clients without the session cookie (VLC, download managers).
// A signature binds path, account and expiry; the account is re-checked on every request.
type MediaSigner struct {
	secret []byte
	now    func() time.Time
}

func NewMediaSigner(secret []byte) *MediaSigner {
	return &MediaSigner{secret: secret, now: time.Now}
}

func (s *MediaSigner) mac(path string, acc models.AccountID, exp int64) string {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte("media\x00" + path + "\x00" + string(acc) + "\x00" + strconv.FormatInt(exp, 10)))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// Sign returns path with the query parameters a (account), e (expiry, unix seconds) and s (signature).
func (s *MediaSigner) Sign(path string, acc models.AccountID) string {
	exp := s.now().Add(MediaURLLifetime).Unix()
	q := url.Values{}
	q.Set("a", string(acc))
	q.Set("e", strconv.FormatInt(exp, 10))
	q.Set("s", s.mac(path, acc, exp))
	return path + "?" + q.Encode()
}

// HasSignature reports whether the query carries signature parameters at all.
func HasSignature(q url.Values) bool {
	return q.Get("s") != ""
}

// Verify checks the signature in q for path and returns the account it was issued for.
func (s *MediaSigner) Verify(path string, q url.Values) (models.AccountID, error) {
	acc := models.AccountID(q.Get("a"))
	sig := q.Get("s")
	exp, err := strconv.ParseInt(q.Get("e"), 10, 64)
	if acc == "" || sig == "" || err != nil {
		return "", exerr.New(yotto.ErrUnauthorized, "incomplete media signature").Build()
	}
	if !hmac.Equal([]byte(sig), []byte(s.mac(path, acc, exp))) {
		return "", exerr.New(yotto.ErrUnauthorized, "invalid media signature").Build()
	}
	if s.now().Unix() > exp {
		return "", exerr.New(yotto.ErrUnauthorized, "media signature expired").Build()
	}
	return acc, nil
}
