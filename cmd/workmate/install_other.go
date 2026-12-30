//go:build !windows

package main

// Only on Windows does a program put itself in its place.
func first([]string, string) (bool, error) { return false, nil }
