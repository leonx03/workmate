//go:build !windows

package git

import (
	"os"
	"os/exec"
	"syscall"
)

func quiet(*exec.Cmd) {}

// whole makes that a command that takes too long stops with all that it started.
func whole(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
}

// onDisk reports whether a file is on a disk of this computer, by its name.
func onDisk(string) bool { return true }

// move gives a folder another name, and writes over nothing. Here a folder never
// takes the place of a file or a link.
func move(from, to string) error { return os.Rename(from, to) }
