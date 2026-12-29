//go:build !windows

package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// names are those of a place that stays closed. EvalSymlinks follows every link
// here, so the real one is enough: a path is compared by that too.
func names(place string) []string {
	real, err := filepath.EvalSymlinks(place)
	if err != nil {
		return nil
	}
	return []string{real}
}

// allNames gives the names of a real path to compare with what is closed. Here it has
// one: see names.
func allNames(path string) []string { return []string{path} }

func ownNames(path string) []string { return []string{path} }

// unsure is about shares of this computer itself, which only Windows opens by a path.
func unsure(path string, below bool) bool { return false }

// elsewhere is about paths on the network that only Windows opens by themselves.
func elsewhere(path string) (to string, yes bool) { return path, false }

func saidName(path string) string { return "" }

func samePlace(a, b string) bool { return a == b }

// diskAt gives the disk that a path is on, also if that has its place in a folder.
func diskAt(path string) (string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	x, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return "", errors.New("this system does not say on which disk a folder is")
	}
	return fmt.Sprint(x.Dev), nil
}

// otherName gives what a path is really called, if that is something else. sure says that this
// is known.
func otherName(path string) (name string, sure bool) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real == path {
		return "", err == nil
	}
	return real, true
}
