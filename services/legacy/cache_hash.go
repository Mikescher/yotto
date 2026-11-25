package legacy

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode/utf8"
)

// Prefixes and extensions of the files in the youtube-dl-viewer cache dir: <prefix><SHA><ext>.
const (
	LegacyPrefixPreview = "prev_"
	LegacyPrefixThumb   = "thumb_"
	LegacyPrefixStream  = "stream_"

	legacyExtPreview = ".dat"
	legacyExtThumb   = ".dat"
	legacyExtStream  = ".webm"
)

// LegacyVideoPath is the video path youtube-dl-viewer hashed: the configured --path value exactly as written,
// joined with the relative path like .NET's Path.Join (a separator only if the configured path lacks one).
func LegacyVideoPath(configured string, rel string) string {
	if configured == "" {
		return rel
	}
	if strings.HasSuffix(configured, "/") || strings.HasPrefix(rel, "/") {
		return configured + rel
	}
	return configured + "/" + rel
}

// LegacyHash is the cache name hash of youtube-dl-viewer: UPPER(hex(sha256(UTF-8 bytes of the .NET string))).
func LegacyHash(path string) string {
	h := sha256.Sum256(dotnetUTF8(path))
	return strings.ToUpper(hex.EncodeToString(h[:]))
}

// LegacyCacheNames are the file names of the three cache kinds for a hash.
func LegacyCacheNames(hash string) (preview string, thumb string, stream string) {
	return LegacyPrefixPreview + hash + legacyExtPreview, LegacyPrefixThumb + hash + legacyExtThumb, LegacyPrefixStream + hash + legacyExtStream
}

// dotnetUTF8 returns the bytes .NET produces for a Linux file name: the raw name is decoded as UTF-8, every maximal
// subpart of an ill-formed sequence becomes U+FFFD (Unicode best practice, .NET Core 3.0+), then it is encoded again.
// Well-formed input comes back unchanged.
func dotnetUTF8(s string) []byte {
	if utf8.ValidString(s) {
		return []byte(s)
	}
	const repl = "�"
	out := make([]byte, 0, len(s)+8)
	for i := 0; i < len(s); {
		n := wellFormedPrefix(s[i:])
		if n > 0 {
			out = append(out, s[i:i+n]...)
			i += n
			continue
		}
		out = append(out, repl...)
		i += maximalSubpart(s[i:])
	}
	return out
}

// utf8Seq returns the length of the sequence a lead byte starts and the allowed range of the second byte
// (Unicode Table 3-7); n == 0 for bytes that cannot start a sequence.
func utf8Seq(b byte) (n int, lo byte, hi byte) {
	switch {
	case b < 0x80:
		return 1, 0, 0
	case b >= 0xC2 && b <= 0xDF:
		return 2, 0x80, 0xBF
	case b == 0xE0:
		return 3, 0xA0, 0xBF
	case b >= 0xE1 && b <= 0xEC, b == 0xEE, b == 0xEF:
		return 3, 0x80, 0xBF
	case b == 0xED:
		return 3, 0x80, 0x9F
	case b == 0xF0:
		return 4, 0x90, 0xBF
	case b >= 0xF1 && b <= 0xF3:
		return 4, 0x80, 0xBF
	case b == 0xF4:
		return 4, 0x80, 0x8F
	}
	return 0, 0, 0
}

// validPrefix counts how many leading bytes of s belong to a (possibly incomplete) well-formed sequence and
// returns the full length of that sequence.
func validPrefix(s string) (valid int, want int) {
	n, lo, hi := utf8Seq(s[0])
	if n == 0 {
		return 0, 0
	}
	if n == 1 {
		return 1, 1
	}
	valid = 1
	for k := 1; k < n && k < len(s); k++ {
		c := s[k]
		if k == 1 && (c < lo || c > hi) {
			break
		}
		if k > 1 && (c < 0x80 || c > 0xBF) {
			break
		}
		valid++
	}
	return valid, n
}

func wellFormedPrefix(s string) int {
	valid, want := validPrefix(s)
	if want > 0 && valid == want {
		return want
	}
	return 0
}

// maximalSubpart is the length of the ill-formed sequence at the start of s that one U+FFFD replaces.
func maximalSubpart(s string) int {
	valid, _ := validPrefix(s)
	return max(valid, 1)
}
