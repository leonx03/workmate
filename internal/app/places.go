package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// freeIn gives the path of a new folder in another one. The folder may be worked
// in, the name is good, and nothing has it yet, also no empty folder or link.
func (a *App) freeIn(in, name string) (string, error) {
	if err := a.workable(in); err != nil {
		return "", err
	}
	if err := goodName(name); err != nil {
		return "", err
	}
	path := filepath.Join(in, name)
	if _, err := os.Lstat(path); err == nil {
		return "", errTaken
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return path, nil
}

var errTaken = errors.New("there is something with this name already")

// canHold is freeIn for a folder that is a project of its own, such as a clone.
// That does not go in a repository; an ordinary new folder does.
func (a *App) canHold(in, name string) (string, error) {
	path, err := a.freeIn(in, name)
	if err != nil {
		return "", err
	}
	if top := a.repoAround(in); top != "" {
		return "", errors.New("this folder is a repository, or in one: " + top + ". Choose a folder outside it")
	}
	return path, nil
}
