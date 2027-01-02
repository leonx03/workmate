package filetest

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/store"
)

// A folder of these tests has both this name and, in it, a file with this name and text. Nothing
// else has them, so what has both can go. The run that uses the folder holds a lock on that file,
// and the system lets go of it when the run ends, in whatever way.
const (
	folderName = "wmtest-"
	markName   = ".wmtest"
	markText   = "A test run of Workmate made this folder. A later run takes it away.\n"
	stale      = 24 * time.Hour
)

// Folder makes a folder for temporary files of a test run, and first takes away what runs that
// were broken off left behind more than a day ago. Who calls done has nothing in use there any
// more; it says what could not go.
func Folder() (dir string, done func() error, err error) {
	sweep(os.TempDir(), time.Now())
	dir, release, err := fresh(os.TempDir())
	if err != nil {
		return "", nil, err
	}
	return dir, func() error { release(); return remove(dir) }, nil
}

// fresh makes one that is in use until release is called.
func fresh(in string) (dir string, release func(), err error) {
	// Not MkdirTemp, whose number makes the name up to 10 longer: git on Windows stops at a path
	// of 260, and some tests run their parts in a program with such a folder inside this one.
	for range 100 {
		dir = filepath.Join(in, folderName+strings.ToLower(rand.Text()[:4]))
		if err = os.Mkdir(dir, 0o700); !errors.Is(err, os.ErrExist) {
			break
		}
	}
	if err != nil {
		return "", nil, err
	}
	mark := filepath.Join(dir, markName)
	if err = os.WriteFile(mark, []byte(markText), 0o600); err == nil {
		if release, err = store.LockFile(mark); err == nil {
			return dir, release, nil
		}
	}
	return "", nil, errors.Join(err, os.RemoveAll(dir))
}

// sweep takes away the folders of runs that were broken off. It says nothing if that fails: the
// next run tries it again, and no test may fail because of an earlier one.
func sweep(in string, now time.Time) {
	list, _ := os.ReadDir(in)
	for _, x := range list {
		if strings.HasPrefix(x.Name(), folderName) {
			sweepOne(filepath.Join(in, x.Name()), now)
		}
	}
}

func sweepOne(dir string, now time.Time) {
	mark := filepath.Join(dir, markName)
	// Lstat, so that a link counts as what it is and nobody goes where it leads.
	if d, err := os.Lstat(dir); err != nil || !d.IsDir() {
		return
	}
	m, err := os.Lstat(mark)
	if err != nil || !m.Mode().IsRegular() || m.Size() != int64(len(markText)) || now.Sub(m.ModTime()) <= stale {
		return
	}
	if text, err := os.ReadFile(mark); err != nil || string(text) != markText {
		return // Windows lets nobody read it while a run holds it
	}
	release, err := store.LockFile(mark)
	if err != nil {
		return // a run uses it, or another one is taking it away
	}
	err = empty(dir)
	release() // Windows removes no file that is open
	if err == nil {
		os.RemoveAll(dir)
	}
}

// remove takes a folder away with the mark last, so that a run which is broken off here leaves
// one that the next run still knows.
func remove(dir string) error {
	if err := empty(dir); err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// empty removes all but the mark. Of a link only the link itself goes.
func empty(dir string) error {
	list, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	for _, x := range list {
		if x.Name() != markName {
			err = errors.Join(err, os.RemoveAll(filepath.Join(dir, x.Name())))
		}
	}
	return err
}
