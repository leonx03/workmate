//go:build !windows

package git

import (
	"os/exec"
	"syscall"
)

func quiet(*exec.Cmd) {}

// whole makes that a command that takes too long stops with all that it started.
func whole(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
}
