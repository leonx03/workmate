//go:build !windows

package agent

import "os/exec"

// CanHold says that agents can start in the holder on this kind of computer.
const CanHold = false

type holding struct{}

func (h *Host) getHolder()                         {}
func (h *Host) closeHolder()                       {}
func (h *Host) closesHolder() (stop func() bool)   { return func() bool { return true } }
func (h *Host) inHolder(*exec.Cmd) (process, bool) { return nil, false }

// TryHolder and LeaveHolder do nothing where there is no holder.
func (h *Host) TryHolder()   {}
func (h *Host) LeaveHolder() {}
