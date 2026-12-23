package app

import (
	"os/exec"
	"strconv"
	"syscall"

	"golang.org/x/sys/windows"
)

func alone(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

func stopAll(c *exec.Cmd) { stopTree(c.Process.Pid) }

// stopTree stops a process that began alone, with all that it started.
func stopTree(pid int) {
	k := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	alone(k)
	k.Run()
}

// born tells when a process began, so that its number cannot be taken for that
// of a later one. It is 0 if the process is not there.
func born(pid int) int64 {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var code uint32
	const stillActive = 259
	if windows.GetExitCodeProcess(h, &code) != nil || code != stillActive {
		return 0
	}
	var from, to, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &from, &to, &kernel, &user) != nil {
		return 0
	}
	return from.Nanoseconds()
}
