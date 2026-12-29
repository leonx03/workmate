//go:build !windows

package app

import (
	"os/exec"
	"syscall"
)

func alone(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func stopAll(c *exec.Cmd) { stopTree(c.Process.Pid) }

// stopTree stops a process that began alone, with all that it started.
func stopTree(pid int) { syscall.Kill(-pid, syscall.SIGKILL) }

// end ends exactly this process.
func (p proc) end() {
	if p.alive() {
		syscall.Kill(p.PID, syscall.SIGKILL)
	}
}

// programsIn is for the keeper, and that one runs only where a sign-in can be locked: see
// internal/seal. So nothing of it is here.
func programsIn(string) ([]proc, error) { return nil, nil }
