package store

import (
	"errors"
	"fmt"
	"os"
	"sync/atomic"

	"github.com/leonx03/workmate/internal/wire"
)

// Disk is what a disk still takes, and all that it holds.
type Disk struct{ Free, Total int64 }

// Short says that a disk has no room for what is to come on it.
type Short struct{ Need, Free int64 }

func (e *Short) Error() string {
	if e.Free <= 0 {
		return "is full; make room"
	}
	return fmt.Sprintf("has room for %s, and this needs %s; make room", InWords(e.Free), InWords(e.Need))
}

var standIn atomic.Pointer[func(path string) error]

// Refuse puts a disk in the place of the real one that gives an error for each file that why
// has one for, until undo is called. It is for tests: no system gives these errors when asked.
func Refuse(why func(path string) error) (undo func()) {
	standIn.Store(&why)
	return func() { standIn.Store(nil) }
}

func stands(path string) error {
	if why := standIn.Load(); why != nil {
		if err := (*why)(path); err != nil {
			return &os.PathError{Op: "open", Path: path, Err: err}
		}
	}
	return nil
}

// OpenToWrite is os.OpenFile for what the server keeps.
func OpenToWrite(path string, flag int) (*os.File, error) {
	if err := stands(path); err != nil {
		return nil, err
	}
	return os.OpenFile(path, flag, 0o600)
}

// InWords gives a size as the page does.
func InWords(n int64) string {
	switch {
	case n < 1e6:
		return fmt.Sprintf("%d KB", (n+999)/1e3)
	case n < 1e9:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	}
	return fmt.Sprintf("%.1f GB", float64(n)/1e9)
}

// Fits says with a Short whether a disk takes so much more and then still has room for
// what Workmate itself writes: a twentieth of it, and at most 1 GB. look is DiskOf, except in
// a test. A disk that does not tell takes it: then the write itself shows that it is full.
func Fits(look func(dir string) (Disk, error), dir string, need int64) error {
	d, err := look(dir)
	if err != nil {
		return nil
	}
	if free := d.Free - min(d.Total/20, 1<<30); free <= 0 || need > free {
		return &Short{Need: need, Free: free}
	}
	return nil
}

// Drive is a disk as the computer names it, such as C:, or what is mounted at /.
type Drive struct {
	Name string
	ID   string // of the disk itself: two names can lead to one, and a name to another one later
	at   string // where the system has it
}

// errNoDrive is for what is on the network, in memory or on a drive that can be taken out.
var errNoDrive = errors.New("this is on no drive that stays in this computer")

// Look gives the room on a drive. It fails if that is not there any more, also if another one
// has its place.
func (d Drive) Look() (Disk, error) {
	if !d.there() {
		return Disk{}, errNoDrive
	}
	return DiskOf(d.at)
}

// Level tells how low a drive is, as wire.GettingFull, wire.AlmostFull or nothing, by the level
// that it had. It ends a sixth above its limit, so that it does not come and go around it.
func Level(d Disk, was string) string {
	under := func(limit int64, already bool) bool {
		if already {
			limit += limit / 6
		}
		return d.Free < limit
	}
	switch {
	case under(min(10<<30, d.Total/30), was == wire.AlmostFull):
		return wire.AlmostFull
	case under(min(30<<30, d.Total/10), was != ""):
		return wire.GettingFull
	}
	return ""
}
