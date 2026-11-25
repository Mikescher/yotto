package db

import (
	"database/sql/driver"
	"strings"
	"unicode"

	"github.com/glebarez/go-sqlite"
	"golang.org/x/text/unicode/norm"
)

// Fold lowercases s and strips combining marks ("Über" → "uber"). web/ts/core/fold.ts must fold identically,
// the library filters client-side and the global search server-side with the same semantics.
func Fold(s string) string {
	s = norm.NFD.String(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.Is(unicode.M, r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

func init() {
	sqlite.MustRegisterDeterministicScalarFunction("yotto_fold", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		switch v := args[0].(type) {
		case string:
			return Fold(v), nil
		case []byte:
			return Fold(string(v)), nil
		default:
			return v, nil
		}
	})
}
