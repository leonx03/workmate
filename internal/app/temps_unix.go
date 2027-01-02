//go:build !windows

package app

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/unix"
)

// tempUser is who has to own the temporary folders.
func tempUser() (string, error) { return strconv.Itoa(os.Geteuid()), nil }

// ownerOf gives the user that something is of. A test says that it is another one.
var ownerOf = func(f *os.File) (string, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return "", tempErr("stat", f, ".", err)
	}
	return strconv.Itoa(int(st.Uid)), nil
}

// tempsName is the folder that holds those of all sessions. All users share one temporary folder
// here, so it has the number of this one in its name.
func tempsName() string { return "workmate-" + strconv.Itoa(os.Geteuid()) }

// makeOwn makes a folder for this user only.
func makeOwn(in *os.File, name string) error {
	return tempErr("mkdir", in, name, unix.Mkdirat(int(in.Fd()), name, 0o700))
}

func isGone(in *os.File, name string) bool {
	var st unix.Stat_t
	return errors.Is(unix.Fstatat(int(in.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW), unix.ENOENT)
}

func tempErr(what string, in *os.File, name string, err error) error {
	if err == nil {
		return nil
	}
	return &os.PathError{Op: what, Path: filepath.Join(in.Name(), name), Err: err}
}

func tempInUse(err error) bool {
	return errors.Is(err, unix.EBUSY) || errors.Is(err, unix.ENOTEMPTY) || errors.Is(err, unix.ETXTBSY)
}
