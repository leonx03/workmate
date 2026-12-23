package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

// linkable checks a folder and returns its real path. A whole disk, a home
// folder and the folder of Workmate itself hold sign-ins, also that of
// Workmate, so an agent never gets one of those.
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
	if filepath.Dir(path) == path {
		return "", errors.New("a whole disk cannot be linked; choose a folder on it")
	}
	keep := []string{a.opt.Dir}
	if home, err := os.UserHomeDir(); err == nil {
		keep = append(keep, home)
	}
	for _, x := range a.Config().Accounts {
		if x.Dir != "" {
			keep = append(keep, x.Dir)
		}
	}
	for _, k := range keep {
		if real, err := filepath.EvalSymlinks(k); err == nil {
			k = real
		}
		if within(path, k) {
			return "", errors.New("this folder holds your sign-ins; choose a folder deeper")
		}
	}
	if own, err := filepath.EvalSymlinks(a.opt.Dir); err == nil && within(own, path) {
		return "", errors.New("this folder belongs to Workmate itself")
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

// hidden lists the linked folders inside another one where an account may not
// work.
func hidden(list []wire.Folder, folder, account string) []string {
	out := []string{}
	for _, f := range list {
		if _, in := f.Who[account]; !in && f.Path != folder && within(folder, f.Path) {
			out = append(out, f.Path)
		}
	}
	return out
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
