package agent

import (
	"bytes"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// marker is in the environment of an agent, and so of all that it starts. A
// process group is not enough: Claude Code gives each command its own.
const marker = "WORKMATE_AGENT="

type group struct {
	cmd  *exec.Cmd
	mark string
}

func newGroup(c *exec.Cmd, mark string) *group {
	ownGroup(c)
	g := &group{c, marker + mark + "-" + rand.Text()}
	if c.Env == nil {
		c.Env = os.Environ()
	}
	c.Env = append(c.Env, g.mark)
	return g
}

func (g *group) started() {}

func (g *group) kill() { killMarked(g.mark) }

// programs lists all that runs in it.
func (g *group) programs() (map[int]bool, bool) {
	out := map[int]bool{}
	eachMarked(func(pid int, m string) {
		if m == g.mark {
			out[pid] = true
		}
	})
	return out, len(out) > 0
}

// killMarked looks again until nothing is left, because a program can start
// another one in between.
func killMarked(mark string) {
	for range 50 {
		left := false
		eachMarked(func(pid int, m string) {
			if strings.HasPrefix(m, mark) {
				left = true
				syscall.Kill(pid, syscall.SIGKILL)
			}
		})
		if !left {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func sweep(mark string) { killMarked(marker + mark + "-") }

// eachMarked goes over the programs that belong to an agent.
func eachMarked(f func(pid int, mark string)) {
	list, _ := os.ReadDir("/proc")
	for _, d := range list {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		env, err := os.ReadFile(filepath.Join("/proc", d.Name(), "environ"))
		if err != nil {
			continue // of another user, or gone
		}
		mark := ""
		for e := range bytes.SplitSeq(env, []byte{0}) {
			if bytes.HasPrefix(e, []byte(marker)) {
				mark = string(e)
			}
		}
		if mark != "" {
			f(pid, mark)
		}
	}
}

func used(groups map[string]*group) map[string]uint64 {
	if len(groups) == 0 {
		return nil
	}
	whose := map[string]string{}
	for id, g := range groups {
		whose[g.mark] = id
	}
	out := map[string]uint64{}
	eachMarked(func(pid int, mark string) {
		if id, ok := whose[mark]; ok {
			out[id] += memoryOf(pid)
		}
	})
	return out
}

// memoryOf counts what a program shares with others for its part only.
func memoryOf(pid int) uint64 {
	b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/smaps_rollup")
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) > 1 && f[0] == "Pss:" {
			kb, _ := strconv.ParseUint(f[1], 10, 64)
			return kb << 10
		}
	}
	return 0
}
