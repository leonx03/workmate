//go:build !windows && !linux

package app

// renameNew gives something another name, and takes the place of nothing.
func renameNew(from, to string) error { return renameLooked(from, to) }
