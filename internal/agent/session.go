package agent

import (
	"os"
	"os/exec"
)

// What a session starts carries a sign of that, so that a program that only a person
// may start can tell. It is no wall: an agent directly on the computer has the rights
// of the person. The plan says what it does not see.
//
// marker is in the environment of an agent, and so of all that it starts. A process
// group is not enough: Claude Code gives each command its own.
const marker = markerName + "="

const markerName = "WORKMATE_AGENT"

func sign(c *exec.Cmd, value string) {
	if c.Env == nil {
		c.Env = os.Environ()
	}
	c.Env = append(c.Env, marker+value)
}

// Elsewhere marks a command that Workmate itself starts for a session, such as one of
// a session on another computer. What it gives has to be called right after the start,
// also if that failed. Such a command can outlive the app, so no sweep ends it.
func Elsewhere(c *exec.Cmd) (started func()) {
	sign(c, "elsewhere")
	return within(c)
}

// InSession reports whether a session started this program, as far as that can be seen.
func InSession() bool { return os.Getenv(markerName) != "" || fromOne() }
