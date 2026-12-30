//go:build !windows

package store

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

// twin gives another handle of the same open file, as a program has that is being started.
func twin(t *testing.T, f *os.File) {
	h, err := unix.Dup(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(h) })
}
