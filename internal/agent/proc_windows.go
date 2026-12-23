package agent

import (
	"os/exec"
	"strconv"
	"syscall"
)

const createNoWindow = 0x08000000

func ownGroup(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

func killGroup(c *exec.Cmd) {
	k := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(c.Process.Pid))
	ownGroup(k)
	k.Run()
}
