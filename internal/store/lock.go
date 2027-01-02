package store

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
)

// ErrTaken says that another server has the folder open.
var ErrTaken = errors.New("another Workmate server uses this folder")

// lockFile takes a file for this open handle alone, or gives ErrTaken at once. The
// system lets go when the handle closes, so also after a crash. A test puts a disk
// without locks in its place.
var lockFile = systemLock

// Lock takes a data folder until unlock is called, for one server at a time: in this
// program, in another one, or in a container on the same system. It changes nothing
// that is there. On a disk that has no locks it only says so in the log.
func Lock(dir string) (unlock func(), err error) {
	unlock, _, err = lockDir(dir)
	return unlock, err
}

// lockDir is Lock, and says too whether the disk has locks, so that no other server has the folder.
func lockDir(dir string) (unlock func(), alone bool, err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false, err
	}
	f, err := OpenToWrite(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR)
	if err != nil {
		return nil, false, err
	}
	err = lockFile(f)
	if errors.Is(err, ErrTaken) {
		f.Close()
		return nil, false, err
	} else if err != nil {
		log.Printf("this disk has no locks, so nothing stops a second server on the same folder: %v", err)
	}
	return letsGo(f), err == nil, nil
}

func letsGo(f *os.File) func() {
	return sync.OnceFunc(func() {
		// Closing alone is not enough: while this program starts another one, that has the
		// handle too for a moment, and so the lock.
		unlockFile(f)
		f.Close()
	})
}

// LockFile takes one file that is there already, in the way of Lock. It gives ErrTaken if
// somebody else has it, and makes no file.
func LockFile(path string) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	return LockOpen(f)
}

// LockOpen does so with a file that is open to write. It closes that with unlock, or at once if
// it cannot have it.
func LockOpen(f *os.File) (unlock func(), err error) {
	if err := lockFile(f); err != nil {
		f.Close()
		return nil, err
	}
	return letsGo(f), nil
}

// Full reports whether an error says that the disk is full.
func Full(err error) bool {
	if runtime.GOOS == "windows" { // ERROR_HANDLE_DISK_FULL and ERROR_DISK_FULL
		if errors.Is(err, syscall.Errno(39)) || errors.Is(err, syscall.Errno(112)) {
			return true
		}
	}
	return errors.Is(err, syscall.ENOSPC)
}

// ReadOnly reports whether an error says that the disk can only be read. Linux makes it so by
// itself once it could not write, such as when the drive under a virtual machine is full, and it
// stays so until that system starts again.
func ReadOnly(err error) bool {
	return errors.Is(err, syscall.EROFS) || runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(19)) // ERROR_WRITE_PROTECT
}

// Fails reports whether an error says that the disk itself did not do what was asked.
func Fails(err error) bool {
	if runtime.GOOS == "windows" { // ERROR_CRC and ERROR_IO_DEVICE
		if errors.Is(err, syscall.Errno(23)) || errors.Is(err, syscall.Errno(1117)) {
			return true
		}
	}
	return errors.Is(err, syscall.EIO)
}
