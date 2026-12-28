package app

import (
	"crypto/sha256"
	"errors"
	"io"
	"os"

	"golang.org/x/sys/windows"
)

// pinned opens a program so that nobody can write, replace or remove it until letGo is
// called, and looks whether it is the one with this hash. It can be started meanwhile.
func pinned(path string, want [sha256.Size]byte) (letGo func(), err error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(h), path)
	sum := sha256.New()
	if _, err = io.Copy(sum, f); err == nil && [sha256.Size]byte(sum.Sum(nil)) != want {
		err = errors.New("the file of the program that holds agents was changed, so it is not started")
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}
