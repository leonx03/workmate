package app

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// procSelf is where the system says what is open here. A test has one that says nothing.
var procSelf = "/proc/self"

// self is the name that the system has for what is open here. It leads to that very thing, whatever
// has its old name by now.
func self(fd int) string { return fmt.Sprintf("%s/fd/%d", procSelf, fd) }

// openBase opens the temporary folder of a person, and nothing that is no folder. It gets the name of
// where it really is, and so do the folders that open in it: isStill compares with that.
func openBase(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	if real, err := placeAt(fd); err == nil {
		path = real
	}
	return os.NewFile(uintptr(fd), path), nil
}

// openFolder opens a folder in another one, and no link, file or pipe with its name. It never waits:
// a pipe would do that until somebody writes in it. It changes nothing, and what it gives cannot be
// read yet, as that can need other rights. One with another disk or folder mounted on it stays shut,
// and so does one that sure gives an error for.
func openFolder(outer *os.File, name string, sure func(*os.File) error) (*os.File, error) {
	fd, err := unix.Openat(int(outer.Fd()), name, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
		return nil, errTempAway
	} else if err != nil {
		return nil, tempErr("open", outer, name, err)
	}
	in := os.NewFile(uintptr(fd), filepath.Join(outer.Name(), name))
	if err = sameMount(outer, in); err == nil {
		err = sure(in)
	}
	if err != nil {
		in.Close()
		return nil, err
	}
	return in, nil
}

func sameMount(outer, in *os.File) error {
	around, err := mountOn(outer)
	if err != nil {
		return err
	}
	on, err := mountOn(in)
	if err != nil {
		return err
	} else if on != around {
		return fmt.Errorf("%w: %s", errTempMount, in.Name())
	}
	return nil
}

// readable opens an open folder once more, to read what is in it. Its rights stay as they are.
func readable(in *os.File) (*os.File, error) {
	fd, err := unix.Open(self(int(in.Fd())), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%s does not open: %v", in.Name(), err) // with %v it is not "gone": it is there
	}
	return os.NewFile(uintptr(fd), in.Name()), nil
}

func nothingIn(in *os.File) (bool, error) {
	f, err := readable(in)
	if err != nil {
		return false, err
	}
	defer f.Close()
	if _, err = f.Readdirnames(1); err == io.EOF {
		return true, nil
	}
	return false, err
}

// shutOwn closes the last one of these open folders for others, if it is still in its place.
func shutOwn(way ...*os.File) error {
	in := way[len(way)-1]
	st, err := in.Stat()
	if err != nil {
		return err
	} else if err := isStill(way...); err != nil || st.Mode().Perm() == 0o700 {
		return err
	}
	return tempErr("chmod", in, "", unix.Chmod(self(int(in.Fd())), 0o700))
}

// placeOf gives the path of the folder that is open, with no link in it.
func placeOf(in *os.File) (string, error) { return placeAt(int(in.Fd())) }

func placeAt(fd int) (string, error) {
	at, err := os.Readlink(self(fd))
	if errors.Is(err, unix.ENAMETOOLONG) {
		return "", fmt.Errorf("%w: %w", errTempDark, err)
	} else if err != nil {
		return "", fmt.Errorf("%w: %v", errTempDark, err) // with %v it is not "gone"
	}
	// This is what the system writes behind the name of one that is gone, but a folder can also have
	// such a name by itself.
	if strings.HasSuffix(at, " (deleted)") {
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil || st.Nlink == 0 {
			return "", errTempAway
		}
	}
	return at, nil
}

// isStill gives an error if the last one of these open folders is not at its own path any more, for
// whichever folder on the way to it that moved. Each of them is in the one before it. The system does not
// write a path that is over 4096 bytes. Only then it looks whether that one is still in the folder around
// it, and goes on with that.
func isStill(way ...*os.File) error {
	for i := len(way) - 1; i >= 0; i-- {
		in := way[i]
		moved := fmt.Errorf("%w: a program moved %s meanwhile", errTempInUse, in.Name())
		at, err := placeOf(in)
		if err == nil && at == in.Name() {
			return nil
		} else if err == nil || errors.Is(err, errTempAway) {
			return moved
		} else if !errors.Is(err, unix.ENAMETOOLONG) {
			return err
		}
		if i > 0 {
			var is, now unix.Stat_t
			if err := unix.Fstat(int(in.Fd()), &is); err != nil {
				return tempErr("stat", in, "", err)
			}
			err := unix.Fstatat(int(way[i-1].Fd()), filepath.Base(in.Name()), &now, unix.AT_SYMLINK_NOFOLLOW)
			if err != nil || now.Dev != is.Dev || now.Ino != is.Ino {
				return moved
			}
		}
	}
	return errTempDark
}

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
	b, err := os.ReadFile(fmt.Sprintf("%s/fdinfo/%d", procSelf, f.Fd()))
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
	step  tempStep
	way   []*os.File // from the folder with those of all sessions to where it is now
	stops bool       // one of those is not in its place any more, or nobody can say, so nothing else goes
}

// dropOwn removes what is in the open folder, and then that itself. It enters no other mount, also if
// that came just now: then the files of another disk or folder would go.
//
// Linux lets nobody hold a folder in its place. So a program that still runs can move one out while it is
// emptied: one in the folder of the session, that itself, or one around it. Before each removal, and
// before a folder gets other rights, isStill looks whether the open folder is at its own path, and if not
// all stops. Between that look and the one thing after it there is a moment that nothing closes. What is
// moved out right then still loses one file or one empty folder, or opens for its own user if it was
// closed for that one.
func dropOwn(all, in *os.File, _ string, step tempStep) error {
	w := &tempWalk{step: step, way: []*os.File{all, in}}
	if err := w.empties(); err != nil {
		return err
	}
	return w.drops()
}

// dropEmptied removes an open folder if nothing is in it.
func dropEmptied(outer, in *os.File, _ string, step tempStep) error {
	return (&tempWalk{step: step, way: []*os.File{outer, in}}).drops()
}

func (w *tempWalk) still() error {
	err := isStill(w.way...)
	w.stops = w.stops || err != nil
	return err
}

// empties empties the last folder on the way. It goes on after something that cannot go, and gives the
// first problem.
func (w *tempWalk) empties() error {
	in := w.way[len(w.way)-1]
	names, first := w.names(in)
	for _, name := range names {
		w.step.at("remove", in, name)
		err := w.still()
		if err == nil { // this removes no folder, and of a link only that itself
			err = tempErr("remove", in, name, unix.Unlinkat(int(in.Fd()), name, 0))
		}
		if errors.Is(err, unix.EISDIR) || errors.Is(err, unix.EPERM) { // not each kind of disk says the first
			was := err
			if err = w.into(in, name); errors.Is(err, errTempAway) {
				err = was // it is no folder
			}
		}
		if w.stops {
			return err
		} else if first == nil && !errors.Is(err, fs.ErrNotExist) {
			first = err
		}
	}
	return first
}

// names gives what is in the last folder on the way. If that is closed for its own user it opens first:
// the folder itself, and never what has its name.
func (w *tempWalk) names(in *os.File) ([]string, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(in.Fd()), &st); err != nil {
		return nil, tempErr("stat", in, "", err)
	}
	if st.Mode&0o700 != 0o700 {
		w.step.at("rights", in, "")
		if err := w.still(); err != nil {
			return nil, err
		} else if err := unix.Chmod(self(int(in.Fd())), 0o700); err != nil {
			return nil, tempErr("chmod", in, "", err)
		}
	}
	f, err := readable(in)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Readdirnames(-1)
}

func (w *tempWalk) into(outer *os.File, name string) error {
	w.step.at("open", outer, name)
	in, err := openFolder(outer, name, func(*os.File) error { return nil })
	if err != nil {
		return err
	}
	defer in.Close()
	w.way = append(w.way, in)
	defer func() { w.way = w.way[:len(w.way)-1] }()
	if err := w.empties(); err != nil {
		return err
	}
	return w.drops()
}

// drops removes the last folder on the way, which is empty now.
func (w *tempWalk) drops() error {
	outer, in := w.way[len(w.way)-2], w.way[len(w.way)-1]
	name := filepath.Base(in.Name())
	w.step.at("remove", outer, name)
	if err := w.still(); err != nil {
		return err
	}
	return tempErr("remove", outer, name, unix.Unlinkat(int(outer.Fd()), name, unix.AT_REMOVEDIR))
}
