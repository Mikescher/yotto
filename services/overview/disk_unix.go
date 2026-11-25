//go:build unix

package overview

import (
	"syscall"

	"yotto"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

func diskSpace(path string) (total uint64, free uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, exerr.Wrap(err, "statfs failed").WithType(yotto.ErrFilesystem).Str("path", path).Build()
	}
	bs := uint64(st.Bsize) //nolint:gosec,unconvert
	return st.Blocks * bs, st.Bavail * bs, nil
}
