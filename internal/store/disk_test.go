package store

import (
	"errors"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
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

func TestHowLowADriveIs(t *testing.T) {
	const gb, big, small = 1 << 30, 1000 << 30, 60 << 30
	for what, x := range map[string]struct {
		total int64
		free  []int64 // one after the other, each with the level before
		want  []string
	}{
		"room":             {big, []int64{500 * gb, 30 * gb}, []string{"", ""}},
		"the first limit":  {big, []int64{30*gb - 1, 10 * gb}, []string{wire.GettingFull, wire.GettingFull}},
		"the second limit": {big, []int64{10*gb - 1, 0}, []string{wire.AlmostFull, wire.AlmostFull}},
		"around the first": {big, []int64{29 * gb, 31 * gb, 35*gb - 1, 35 * gb, 31 * gb, 29 * gb}, []string{wire.GettingFull, wire.GettingFull, wire.GettingFull, "", "", wire.GettingFull}},
		"around the second": {big, []int64{9 * gb, 11 * gb, 12 * gb, 11 * gb, 9 * gb, 36 * gb},
			[]string{wire.AlmostFull, wire.AlmostFull, wire.GettingFull, wire.GettingFull, wire.AlmostFull, ""}},
		"300 GB is not small": {300 * gb, []int64{30 * gb, 30*gb - 1, 10 * gb, 10*gb - 1}, []string{"", wire.GettingFull, wire.GettingFull, wire.AlmostFull}},
		"a small drive":       {small, []int64{6 * gb, 6*gb - 1, 2 * gb, 2*gb - 1, 2*gb + gb/3, 7 * gb}, []string{"", wire.GettingFull, wire.GettingFull, wire.AlmostFull, wire.GettingFull, ""}},
		"it has no size":      {0, []int64{0}, []string{""}},
	} {
		level := ""
		for i, free := range x.free {
			if level = Level(Disk{Free: free, Total: x.total}, level); level != x.want[i] {
				t.Errorf("%s: with %d free it is %q, want %q", what, free, level, x.want[i])
			}
		}
	}
}

// What this computer itself says is only read. A computer can keep its temporary folder in memory,
// and then that is on no drive.
func TestTheDriveOfAFolder(t *testing.T) {
	dir := t.TempDir()
	d, err := DriveOf(dir)
	if err != nil {
		t.Skip("the temporary folder is on no drive: ", err)
	}
	if room, err := d.Look(); err != nil || d.Name == "" || room.Total < room.Free || room.Total <= 0 {
		t.Errorf("%+v, %+v, %v", d, room, err)
	}
	if again, err := DriveOf(t.TempDir()); err != nil || again != d {
		t.Errorf("another folder there is on %+v, %v, and not on %+v", again, err, d)
	}
	if _, err := DriveOf(dir + "/gone"); err == nil {
		t.Error("what is not there has a drive")
	}
	d.ID = "another one"
	if _, err := d.Look(); err == nil {
		t.Error("another drive in the same place counts as this one")
	}
}
