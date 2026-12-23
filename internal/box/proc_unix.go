//go:build !windows

package box

import (
	"os/exec"
	"syscall"
)

// A signal for the app, such as Ctrl+C, must not end the sandbox by surprise.
func quiet(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
