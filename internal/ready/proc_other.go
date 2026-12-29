//go:build !windows

package ready

import "os/exec"

// hold does nothing here: no system but Windows keeps a file from who may write in it.
func hold(string) (func(), error) { return func() {}, nil }

// quiet is for a program that nobody has to see.
func quiet(*exec.Cmd) {}
