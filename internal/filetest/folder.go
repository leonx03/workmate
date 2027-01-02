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
	if x := take(dir, now); x != nil {
		x.clear()
	}
}

// leftover is a folder that a run left behind, open and held. What is at its path after that does
// not count any more: in a folder for all, somebody else could put a link there.
type leftover struct {
	dir     string
	root    *os.Root
	release func()
}

// take gives nil for all that has to stay.
func take(dir string, now time.Time) *leftover {
	// Lstat, so that a link counts as what it is and nobody goes where it leads.
	d, err := os.Lstat(dir)
	if err != nil || !d.IsDir() || !own(d) {
		return nil
	}
	root, err := openSame(dir, d)
	if err != nil {
		return nil
	}
	release := hold(root, now)
	if release == nil {
		root.Close()
		return nil
	}
	return &leftover{dir, root, release}
}

// openSame opens the folder that was looked at, and not what came in its place since.
func openSame(dir string, d os.FileInfo) (*os.Root, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	if is, err := root.Stat("."); err != nil || !os.SameFile(is, d) {
		root.Close()
		return nil, errors.Join(errors.New("another folder is there now"), err)
	}
	return root, nil
}

// hold takes the lock on the mark, if that is the right one and old enough.
func hold(root *os.Root, now time.Time) (release func()) {
	m, err := root.Lstat(markName)
	if err != nil || !m.Mode().IsRegular() || m.Size() != int64(len(markText)) || now.Sub(m.ModTime()) <= stale {
		return nil
	}
	if text, err := root.ReadFile(markName); err != nil || string(text) != markText {
		return nil // Windows lets nobody read it while a run holds it
	}
	f, err := root.OpenFile(markName, os.O_RDWR, 0)
	if err != nil {
		return nil
	}
	release, err = store.LockOpen(f)
	if err != nil {
		return nil // a run uses it, or another one is taking it away
	}
	return release
}

func (x *leftover) clear() {
	defer x.root.Close()
	err := empty(x.root)
	x.release() // Windows removes no file that is open
	if err == nil {
		end(x.root, x.dir)
	}
}

// remove takes a folder away with the mark last, so that a run which is broken off here leaves
// one that the next run still knows.
func remove(dir string) error {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	defer root.Close()
	if err := empty(root); err != nil {
		return err
	}
	return end(root, dir)
}

// empty removes all but the mark. Of a link only the link itself goes.
func empty(root *os.Root) error {
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	list, err := f.ReadDir(-1)
	f.Close()
	for _, x := range list {
		if x.Name() != markName {
			err = errors.Join(err, root.RemoveAll(x.Name()))
		}
	}
	return err
}

// end removes the mark and the empty folder, if that is still the one at its path.
func end(root *os.Root, dir string) error {
	was, err := root.Stat(".")
	if err != nil {
		return err
	}
	if err := root.Remove(markName); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	root.Close() // for Windows, as above
	if is, err := os.Lstat(dir); err != nil || !os.SameFile(is, was) {
		return err
	}
	// Another run may look at it right now, and Windows then refuses. It has no mark any more, so
	// no later run would take it.
	for range 100 {
		if err = os.Remove(dir); err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		time.Sleep(5 * time.Millisecond)
	}
	return err
}
