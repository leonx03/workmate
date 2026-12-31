package store

import "fmt"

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
