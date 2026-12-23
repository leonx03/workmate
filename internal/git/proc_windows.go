package git

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

// quiet keeps a black window from flashing up.
func quiet(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}
