package store

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// mayBeOpen reports whether a file can be in the way only because a program has it open. Windows
// says the same of a folder and of a file that is read-only, and waiting does not help there.
func mayBeOpen(to string, err error) bool {
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false
	}
	st, err := os.Lstat(to)
	return err != nil || !st.IsDir() && st.Mode().Perm()&0o200 != 0
}
