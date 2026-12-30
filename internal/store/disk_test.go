package store

import (
	"errors"
	"testing"
)

func TestADiskKeepsRoom(t *testing.T) {
	disk := func(free, total int64) func(string) (Disk, error) {
		return func(string) (Disk, error) { return Disk{Free: free, Total: total}, nil }
	}
	for what, x := range map[string]struct {
		look func(string) (Disk, error)
		need int64
		want string
	}{
		"enough":             {disk(3<<30, 100<<30), 1 << 30, ""},
		"what stays free":    {disk(3<<30, 100<<30), 2<<30 + 1, "has room for 2.1 GB, and this needs 2.1 GB; make room"},
		"nothing left":       {disk(1<<30, 100<<30), 1, "is full; make room"},
		"a small disk":       {disk(200<<20, 2<<30), 50 << 20, ""},
		"it does not tell":   {func(string) (Disk, error) { return Disk{}, errors.New("no") }, 1 << 50, ""},
		"more than there is": {disk(2<<30, 10<<30), 5e9, "has room for 1.6 GB, and this needs 5.0 GB; make room"},
	} {
		said := ""
		if err := Fits(x.look, "", x.need); err != nil {
			said = err.Error()
		}
		if said != x.want {
			t.Errorf("%s: %q, want %q", what, said, x.want)
		}
	}
	if d, err := DiskOf(t.TempDir()); err != nil || d.Free <= 0 || d.Total < d.Free {
		t.Errorf("this disk: %+v, %v", d, err)
	}
}
