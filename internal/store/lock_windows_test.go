package store

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

// twin gives another handle of the same open file, as a program has that is being started.
func twin(t *testing.T, f *os.File) {
	var h windows.Handle
	if err := windows.DuplicateHandle(windows.CurrentProcess(), windows.Handle(f.Fd()), windows.CurrentProcess(), &h, 0, false, windows.DUPLICATE_SAME_ACCESS); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.CloseHandle(h) })
}
