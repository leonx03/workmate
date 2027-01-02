//go:build !windows

package app

func wslDisks() []string { return nil }
