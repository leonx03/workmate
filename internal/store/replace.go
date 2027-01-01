package store

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Replace puts a file in the place of another one, in one step. Windows refuses that for as long
// as another program has one of them open, such as a virus scanner or a backup. That is mostly
// over in a moment, so it tries again, nine times in all and for a bit more than a second.
func Replace(from, to string) error {
	err := os.Rename(from, to)
	for wait := 5 * time.Millisecond; wait < time.Second && err != nil && mayBeOpen(to, err); wait *= 2 {
		pause(wait)
		err = os.Rename(from, to)
	}
	if err != nil && mayBeOpen(to, err) {
		return fmt.Errorf("%s could not be replaced, probably because another program has it open: %w", filepath.Base(to), err)
	}
	return err
}

var pause = time.Sleep // a test sees each try by it
