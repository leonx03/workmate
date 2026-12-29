// Package filetest reads for tests what is in a folder that a program still writes in.
package filetest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// patience is how long a file may be in use, and how long files may keep going away.
const patience = 10 * time.Second

// Read gives the text of each file under a folder by its path, but not of those with the
// name lock: nobody can read that of a server that runs, and it is empty.
//
// Windows does not let anybody read a file while it is written or gets its own name, so
// Read tries again for a while. A file that went away can have a name now that the walk has
// passed or never saw, so then it walks once more. The last walk is the one in which
// nothing went away. Those before it are there for who looks for what may never be on disk.
func Read(dir string) ([]map[string]string, error) {
	return read(dir, patience, os.ReadFile)
}

func read(dir string, patience time.Duration, open func(string) ([]byte, error)) ([]map[string]string, error) {
	var walks []map[string]string
	for end := time.Now().Add(patience); ; time.Sleep(10 * time.Millisecond) {
		files, gone := map[string]string{}, error(nil)
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err == nil && (d.IsDir() || d.Name() == "lock") {
				return nil
			}
			if err == nil {
				var b []byte
				b, err = open(path)
				for end := time.Now().Add(patience); err != nil && !errors.Is(err, fs.ErrNotExist) && time.Now().Before(end); b, err = open(path) {
					time.Sleep(10 * time.Millisecond)
				}
				if err == nil {
					files[path] = string(b)
				}
			}
			if errors.Is(err, fs.ErrNotExist) {
				gone = err
				return nil
			}
			return err
		})
		walks = append(walks, files)
		if err != nil {
			return walks, err
		}
		if gone == nil {
			return walks, nil
		}
		if time.Now().After(end) {
			return walks, gone
		}
	}
}
