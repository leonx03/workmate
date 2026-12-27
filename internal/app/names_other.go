//go:build !windows

package app

import "path/filepath"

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
