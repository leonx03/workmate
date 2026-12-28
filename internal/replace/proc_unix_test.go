//go:build !windows

package replace

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
)

// endsWithStarter starts a program, and gives what ends all that belongs to it.
func endsWithStarter(t *testing.T, c *exec.Cmd) (end func()) {
	t.Helper()
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	return func() { syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
}

// writes has a program open to write, so that it cannot start. All else goes on.
func writes(t *testing.T, path string) (free func()) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { f.Close() }
}
