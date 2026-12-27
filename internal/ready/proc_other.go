//go:build !windows

package ready

import "os/exec"

// quiet is for a program that nobody has to see.
func quiet(*exec.Cmd) {}
