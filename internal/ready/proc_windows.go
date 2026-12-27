package ready

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// quiet is for a program that nobody has to see.
func quiet(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}
