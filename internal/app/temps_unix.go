//go:build !windows

package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
)

// tempUser is who has to own the temporary folders. A test is somebody else.
var tempUser = os.Geteuid

// tempsName is the folder that holds those of all sessions. All users share one temporary folder
// here, so it has the number of this one in its name.
func tempsName() string { return "workmate-" + strconv.Itoa(os.Geteuid()) }

// makeOwn makes a folder for this user only.
func makeOwn(in *os.Root, name string) error { return in.Mkdir(name, 0o700) }

func isOwn(in *os.Root) error {
	st, err := in.Stat(".")
	if err != nil {
		return err
	}
	if x, ok := st.Sys().(*syscall.Stat_t); !ok || int(x.Uid) != tempUser() {
		return errTempOwner
	}
	return nil
}

// shutOwn closes a folder of this user for others, if it was there already and is open.
func shutOwn(in *os.Root) error {
	f, err := in.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Mode().Perm() == 0o700 {
		return err
	}
	return f.Chmod(0o700)
}

// placeOf gives the path of the folder that is open, with no link in it.
func placeOf(in *os.Root) (string, error) {
	f, err := in.Open(".")
	if err != nil {
		return "", err
	}
	defer f.Close()
	if runtime.GOOS == "linux" {
		return os.Readlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd()))
	}
	return filepath.EvalSymlinks(in.Name())
}

// mountIn gives the place in a folder where another disk or folder is mounted, or the folder itself
// if it is one. Only Linux has a list of those; elsewhere empties finds another disk on its way.
func mountIn(dir string) (string, error) {
	list, err := mounts()
	if err != nil {
		return "", err
	}
	for _, at := range list {
		if within(dir, at) {
			return at, nil
		}
	}
	return "", nil
}

// dropOwn removes what is in the open folder, and then the folder by its name, which only goes if it
// is empty. Unlike dropTree it looks at each folder on the way whether it is still on the same disk:
// a program of the session can mount one at any time, and then files of another computer would go.
func dropOwn(all, in *os.Root, name string) error {
	disk, err := diskIn(in)
	if err != nil {
		return err
	}
	if err := empties(in, disk); err != nil {
		return err
	}
	return all.Remove(name)
}

// empties goes on after something that cannot go, and gives the first problem.
func empties(in *os.Root, disk uint64) error {
	first := shutOwn(in) // a folder that is read-only lets nothing go
	list, err := fs.ReadDir(in.FS(), ".")
	if first == nil {
		first = err
	}
	for _, x := range list {
		err := error(nil)
		if x.IsDir() {
			err = emptiesOne(in, x.Name(), disk)
		}
		if err == nil {
			err = in.Remove(x.Name())
		}
		if first == nil && !errors.Is(err, fs.ErrNotExist) {
			first = err
		}
	}
	return first
}

func emptiesOne(outer *os.Root, name string, disk uint64) error {
	st, err := outer.Lstat(name)
	if err != nil {
		return err
	} else if numberOf(st) != disk { // before its rights change
		return errTempMount
	}
	in, err := openShut(outer, name)
	if errors.Is(err, errAway) {
		return errTempInUse // a program put something else there just now
	} else if err != nil {
		return err
	}
	defer in.Close()
	if now, err := diskIn(in); err != nil {
		return err
	} else if now != disk {
		return errTempMount
	}
	return empties(in, disk)
}

func diskIn(in *os.Root) (uint64, error) {
	st, err := in.Stat(".")
	if err != nil {
		return 0, err
	}
	return numberOf(st), nil
}

func numberOf(st fs.FileInfo) uint64 {
	if x, ok := st.Sys().(*syscall.Stat_t); ok {
		return uint64(x.Dev)
	}
	return 0
}

func tempInUse(err error) bool {
	return errors.Is(err, syscall.EBUSY) || errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, syscall.ETXTBSY)
}
