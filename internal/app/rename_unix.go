//go:build !windows

package app

import (
	"io/fs"
	"os"
)

// renameLooked is renameNew where the system cannot do that in one step.
func renameLooked(from, to string) error {
	if _, err := os.Lstat(to); err == nil && !sameThing(from, to) {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: fs.ErrExist}
	}
	return os.Rename(from, to)
}

func sameThing(a, b string) bool {
	x, err := os.Lstat(a)
	y, err2 := os.Lstat(b)
	return err == nil && err2 == nil && os.SameFile(x, y)
}

// isLink is about what only Windows shows as something special.
func isLink(string) (is, sure bool) { return true, true }
