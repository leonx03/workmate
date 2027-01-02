package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// openBase opens the temporary folder of a person, and nothing that is no folder.
func openBase(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}

// self is the name that the system has for what is open here. It leads to that very thing, whatever
// has its old name by now.
func self(f *os.File) string { return fmt.Sprintf("/proc/self/fd/%d", f.Fd()) }

// openFolder opens a folder in another one, and no link, file or pipe with its name. It never waits:
// a pipe would do that until somebody writes in it. sure hears of it before anything else happens, and
// with an error from that it stays shut. With rights a folder that was closed for its own user opens
// again. Those rights are changed of what is open, and never by a name.
func openFolder(outer *os.File, name string, rights bool, sure func(*os.File) error) (*os.File, error) {
	fd, err := unix.Openat(int(outer.Fd()), name, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
		return nil, errTempAway
	} else if err != nil {
		return nil, tempErr("open", outer, name, err)
	}
	path := filepath.Join(outer.Name(), name)
	it := os.NewFile(uintptr(fd), path)
	defer it.Close()
	if err := sure(it); err != nil {
		return nil, err
	}
	var st unix.Stat_t
	err = unix.Fstat(fd, &st)
	if err == nil && rights && st.Mode&0o700 != 0o700 {
		err = unix.Chmod(self(it), 0o700)
	}
	if err == nil {
		if fd, err = unix.Open(self(it), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0); err == nil {
			return os.NewFile(uintptr(fd), path), nil
		}
	}
	return nil, fmt.Errorf("%s does not open: %v", path, err) // with %v it is not "gone": it is there
}

// placeOf gives the path of the folder that is open, with no link in it.
func placeOf(in *os.File) (string, error) { return os.Readlink(self(in)) }

// mountIn gives the place in a folder where another disk or folder is mounted, or the folder itself
// if it is one. It is for the whole folder to stay then, before anything of it goes.
func mountIn(dir string) (string, error) {
	list, err := mounts()
	if err != nil {
		return "", fmt.Errorf("%w: %v", errTempDark, err)
	}
	for _, at := range list {
		if within(dir, at) {
			return at, nil
		}
	}
	return "", nil
}

// mountOn gives the number of the mount through which something was opened. Also a folder of the same
// disk that is mounted elsewhere has one of its own, and no other gets that as long as this is open. A
// test has others.
var mountOn = func(f *os.File) (string, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/self/fdinfo/%d", f.Fd()))
	if err != nil {
		return "", fmt.Errorf("%w: %v", errTempDark, err)
	}
	for line := range strings.Lines(string(b)) {
		if id, is := strings.CutPrefix(line, "mnt_id:"); is && strings.TrimSpace(id) != "" {
			return strings.TrimSpace(id), nil
		}
	}
	return "", errTempDark
}

// tempWalk empties the folder of a session.
type tempWalk struct {
	mount string
	step  tempStep
	way   []tempWay // from the folder of the session to where it is now
	moved bool      // one of those is not in its place any more, so nothing else goes
}

type tempWay struct {
	outer *os.File
	name  string
	is    unix.Stat_t // what was opened with that name
}

// dropOwn removes what is in the open folder, and then that itself. It enters no other mount, also if
// that came just now: then the files of another disk or folder would go.
//
// Linux lets nobody hold a folder in its place. So a program of the session that still runs can move one
// out while it is emptied. Before each removal this looks whether all folders on the way are still in
// each other, and stops if not. Between that look and the one removal after it there is a moment that
// nothing closes: a folder that is moved out right then still loses the one thing with that name, a file
// or an empty folder. In the same way a folder that was closed for its own user can still open for that
// user alone, right after it moved out.
func dropOwn(all, in *os.File, name string, step tempStep) (err error) {
	w := &tempWalk{step: step}
	if w.mount, err = mountOn(all); err != nil {
		return err
	}
	if err := w.enters(all, name, in); err != nil {
		return err
	}
	if err := w.empties(in); err != nil {
		return err
	}
	return w.removes(all, name, unix.AT_REMOVEDIR)
}

// enters notes that the walk goes on in a folder that was opened, if it may.
func (w *tempWalk) enters(outer *os.File, name string, in *os.File) error {
	x := tempWay{outer: outer, name: name}
	if err := unix.Fstat(int(in.Fd()), &x.is); err != nil {
		return tempErr("stat", outer, name, err)
	}
	if on, err := mountOn(in); err != nil {
		return err
	} else if on != w.mount {
		return fmt.Errorf("%w: %s", errTempMount, in.Name())
	}
	w.way = append(w.way, x)
	return w.still()
}

// still gives an error if a folder on the way is not in the one around it any more.
func (w *tempWalk) still() error {
	for _, x := range w.way {
		var st unix.Stat_t
		if err := unix.Fstatat(int(x.outer.Fd()), x.name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil || st.Dev != x.is.Dev || st.Ino != x.is.Ino {
			w.moved = true
			return fmt.Errorf("%w: a program moved %s meanwhile", errTempInUse, filepath.Join(x.outer.Name(), x.name))
		}
	}
	return nil
}

func (w *tempWalk) removes(in *os.File, name string, flags int) error {
	w.step.at("remove", in, name)
	if err := w.still(); err != nil {
		return err
	}
	return tempErr("remove", in, name, unix.Unlinkat(int(in.Fd()), name, flags))
}

// empties goes on after something that cannot go, and gives the first problem.
func (w *tempWalk) empties(in *os.File) error {
	names, first := in.Readdirnames(-1)
	for _, name := range names {
		err := w.removes(in, name, 0)                                  // this removes no folder, and of a link only that itself
		if errors.Is(err, unix.EISDIR) || errors.Is(err, unix.EPERM) { // not each kind of disk says the first
			was := err
			if err = w.into(in, name); err == nil {
				err = w.removes(in, name, unix.AT_REMOVEDIR)
			} else if errors.Is(err, errTempAway) {
				err = was // it is no folder
			}
		}
		if w.moved {
			return err
		} else if first == nil && !errors.Is(err, fs.ErrNotExist) {
			first = err
		}
	}
	return first
}

func (w *tempWalk) into(outer *os.File, name string) error {
	defer func(n int) { w.way = w.way[:n] }(len(w.way))
	w.step.at("open", outer, name)
	in, err := openFolder(outer, name, true, func(it *os.File) error {
		w.step.at("enter", outer, name)
		err := w.enters(outer, name, it)
		w.step.at("rights", outer, name)
		return err
	})
	if err != nil {
		return err
	}
	defer in.Close()
	return w.empties(in)
}
