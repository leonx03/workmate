package agent

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

func ownGroup(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}
