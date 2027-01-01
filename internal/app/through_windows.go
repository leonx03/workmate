package app

import (
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/windows"

	"github.com/leonx03/workmate/internal/admin"
)

// pinned opens a program so that nobody can write, replace or remove it until letGo is
// called, and looks whether it is the one with this hash. It can be started meanwhile, as the
// path that this gives: that is where Windows says that the file is that was looked at. A path
// that Windows would read in another way is refused.
func pinned(path string, want [sha256.Size]byte) (is string, letGo func(), err error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return "", nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(h), path)
	sum := sha256.New()
	if _, err = io.Copy(sum, f); err == nil && [sha256.Size]byte(sum.Sum(nil)) != want {
		err = errors.New("the file of the program that holds agents was changed, so it is not started")
	}
	if err == nil {
		is, err = pathOf(h)
	}
	if err == nil && admin.Leads(is, f) != nil {
		err = errors.New("the folder of the settings has a name that Windows reads in another way, so the program in it is not started: " + is)
	}
	if err != nil {
		f.Close()
		return "", nil, err
	}
	return is, func() { f.Close() }, nil
}

// pathOf is the full path of an open file.
func pathOf(h windows.Handle) (string, error) {
	b := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &b[0], uint32(len(b)), 0)
	if err != nil {
		return "", err
	}
	if int(n) >= len(b) {
		return "", windows.ERROR_FILENAME_EXCED_RANGE
	}
	path := windows.UTF16ToString(b[:n])
	if rest, ok := strings.CutPrefix(path, `\\?\UNC\`); ok {
		return `\\` + rest, nil
	}
	return strings.TrimPrefix(path, `\\?\`), nil
}
