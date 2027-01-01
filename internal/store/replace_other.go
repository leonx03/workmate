//go:build !windows

package store

// mayBeOpen is false here: these systems replace a file that is open too.
func mayBeOpen(string, error) bool { return false }
