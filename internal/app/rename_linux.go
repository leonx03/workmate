package app

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// renameNew gives something another name, and takes the place of nothing: os.Rename puts a
// folder in the place of an empty one.
func renameNew(from, to string) error {
	err := unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, unix.EINVAL), errors.Is(err, unix.ENOSYS), errors.Is(err, unix.ENOTSUP): // not each kind of disk has this
		return renameLooked(from, to)
	case errors.Is(err, unix.EEXIST) && sameThing(from, to): // only other capitals, on a disk where that is no other name
		return os.Rename(from, to)
	}
	return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
}
