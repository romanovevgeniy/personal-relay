//go:build linux

package runtime

import (
	"os"
	"syscall"
)

func projectOwner(st os.FileInfo) (int, int) {
	v, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0
	}
	return int(v.Uid), int(v.Gid)
}
