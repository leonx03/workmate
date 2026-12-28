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

// move gives a folder another name, and writes over nothing. os.Rename does: here it
// also puts a folder in the place of a file.
func move(from, to string) error {
	a, err := syscall.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	b, err := syscall.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return syscall.MoveFile(a, b)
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
