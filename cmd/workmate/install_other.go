//go:build !windows

package main

import "github.com/leonx03/workmate/internal/app"

// Only on Windows does a program put itself in its place.
func first([]string, string) (bool, error) { return false, nil }

// And only there Settings has a row for it.
func installs(string) *app.Installs { return nil }
