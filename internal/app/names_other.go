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

// final is a path itself: see names.
func final(path string) string { return path }
