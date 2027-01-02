//go:build !windows && !linux

package app

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func openBase(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}

// openFolder opens a folder in another one, and no link, file or pipe with its name, without waiting.
func openFolder(outer *os.File, name string, sure func(*os.File) error) (*os.File, error) {
	fd, err := unix.Openat(int(outer.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
		return nil, errTempAway
	} else if err != nil {
		return nil, tempErr("open", outer, name, err)
	}
	in := os.NewFile(uintptr(fd), filepath.Join(outer.Name(), name))
	if err := sure(in); err != nil {
		in.Close()
		return nil, err
	}
	return in, nil
}

func nothingIn(in *os.File) (bool, error) {
	_, err := in.Readdirnames(1)
	if err == io.EOF {
		return true, nil
	}
	return false, err
}

// shutOwn closes the last one of these open folders for others.
func shutOwn(way ...*os.File) error {
	in := way[len(way)-1]
	st, err := in.Stat()
	if err != nil || st.Mode().Perm() == 0o700 {
		return err
	}
	return in.Chmod(0o700)
}

// isStill knows nothing here.
func isStill(...*os.File) error { return nil }

func placeOf(in *os.File) (string, error) { return filepath.EvalSymlinks(in.Name()) }

// mountIn knows nothing of mounts on these systems, so nothing is cleared there. Workmate has no app for
// them. The likely way to do it is fstatfs on each folder that opens, and to compare its Fsid and
// Mntonname with those of the folder around it. Nobody tried that.
func mountIn(string) (string, error) { return "", errTempDark }

func dropOwn(all, in *os.File, name string, step tempStep) error { return errTempDark }

// dropEmptied removes a folder that was just made, if nothing is in it.
func dropEmptied(outer, _ *os.File, name string, _ tempStep) error {
	return tempErr("rmdir", outer, name, unix.Unlinkat(int(outer.Fd()), name, unix.AT_REMOVEDIR))
}
