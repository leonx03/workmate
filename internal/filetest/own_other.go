//go:build !windows

package filetest

import (
	"os"
	"syscall"
)

// own reports whether a folder is of who runs this, and nobody else may write in it. In /tmp
// anybody can make one with the right name and mark.
func own(d os.FileInfo) bool {
	st, ok := d.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid() && d.Mode().Perm()&0o022 == 0
}
