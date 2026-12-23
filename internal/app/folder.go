package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

// linkable checks a folder and returns its real path. What holds sign-ins
// cannot be linked. A folder around that can, and then those places stay closed.
func (a *App) linkable(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if path, err = filepath.EvalSymlinks(path); err != nil {
		return "", err
	}
	if st, err := os.Stat(path); err != nil {
		return "", err
	} else if !st.IsDir() {
		return "", errors.New("this is not a folder")
	}
	if shut(a.closed(), path) {
		return "", errors.New("this folder holds sign-ins or keys, so it stays closed for agents")
	}
	return path, nil
}

// marker made a folder a test folder, up to 0.2.
const marker = ".workmate-test-folder"

// within reports whether path is dir or something in it.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

// realPath follows links, also for a file that is still to be made.
func realPath(path string) (string, error) {
	rest := ""
	for {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			return filepath.Join(real, rest), nil
		} else if _, err := os.Lstat(path); err == nil {
			return "", errors.New("this link leads nowhere")
		}
		up := filepath.Dir(path)
		if up == path {
			return "", os.ErrNotExist
		}
		rest, path = filepath.Join(filepath.Base(path), rest), up
	}
}

// around returns the deepest linked folder that a folder is in, if any.
func around(list []wire.Folder, path string) (found *wire.Folder) {
	for i, f := range list {
		if f.Path != path && within(f.Path, path) && (found == nil || within(found.Path, f.Path)) {
			found = &list[i]
		}
	}
	return found
}

// plainName makes a name for a folder in the sandbox.
func plainName(path string) string {
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, filepath.Base(path))
	if name = strings.Trim(name, "-"); name == "" {
		return "project"
	}
	return name
}
