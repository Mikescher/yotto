//go:build !unix

package overview

import (
	"yotto"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

func diskSpace(string) (uint64, uint64, error) {
	return 0, 0, exerr.New(yotto.ErrInternal, "disk space not supported on this platform").Build()
}
