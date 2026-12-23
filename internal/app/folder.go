package app

import (
	"errors"
	"os"
	"path/filepath"
)

// marker makes a folder a test folder.
const marker = ".workmate-test-folder"

var errRealFolder = errors.New("this version only links a test folder: choose an empty folder")

// linkable checks a folder and returns its real path. Until the operating
// system walls folders off, only a folder that was empty when it was linked is
// accepted, so no real work can be in reach by accident.
func linkable(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if path, err = filepath.EvalSymlinks(path); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return "", err
	}
	if len(entries) == 0 {
		return path, nil
	}
	if st, err := os.Lstat(filepath.Join(path, marker)); err == nil && st.Mode().IsRegular() {
		return path, nil
	}
	return "", errRealFolder
}

func mark(path string) error {
	return os.WriteFile(filepath.Join(path, marker), []byte("Workmate may work in this folder. Do not keep real work here.\n"), 0o600)
}
