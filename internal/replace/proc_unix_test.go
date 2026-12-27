//go:build !windows

package replace

import (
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
