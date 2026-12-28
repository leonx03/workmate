package git

import (
	"errors"
	"os"
	"path/filepath"
)

// Aside is where something for a new folder is made, before it gets its place: in the
// folder around it, so on the same disk, and where no session looks.
func Aside(folder, name string) string { return filepath.Join(folder, Dir, name) }

// Move gives a folder that was made aside its place, in one step. It writes over nothing,
// also not over an empty folder.
func Move(from, to string) error {
	if _, err := os.Lstat(to); err == nil {
		return ErrTaken
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	err := move(from, to)
	if err == nil {
		return nil
	}
	if _, look := os.Lstat(to); look == nil {
		return ErrTaken
	}
	return whyNot(err)
}

// Away removes a folder that was made aside, with all that is in it.
func Away(path string) error { return away(path) }
