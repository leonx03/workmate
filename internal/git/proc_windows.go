package git

import (
	"os/exec"
	"strconv"
	"syscall"
)

const createNoWindow = 0x08000000

// quiet keeps a black window from flashing up.
func quiet(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

// whole makes that a command that takes too long stops with all that it started. Git
// asks another program for a sign-in, and that would go on without it.
func whole(c *exec.Cmd) {
	quiet(c)
	c.Cancel = func() error {
		k := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(c.Process.Pid))
		quiet(k)
		if k.Run() == nil {
			return nil
		}
		return c.Process.Kill()
	}
}
