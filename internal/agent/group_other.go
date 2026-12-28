//go:build !linux && !windows

package agent

import (
	"os/exec"
	"syscall"
)

type group struct{ direct }

func newGroup(c *exec.Cmd, _ string) *group {
	ownGroup(c)
	sign(c, "agent")
	return &group{direct{cmd: c}}
}

func (g *group) started() {}
func (g *group) kill()    { syscall.Kill(-g.cmd.Process.Pid, syscall.SIGKILL) }

func (g *group) programs() (map[int]bool, bool) { return nil, false }

func used(map[string]*group) map[string]uint64 { return nil }
func sweep(string)                             {}

func within(*exec.Cmd) (started func()) { return func() {} }
func fromOne() bool                     { return false }
