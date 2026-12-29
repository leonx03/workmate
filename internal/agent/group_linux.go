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

type group struct {
	direct
	mark string
}

func newGroup(c *exec.Cmd, mark string) *group {
	ownGroup(c)
	id := mark + "-" + rand.Text()
	sign(c, id)
	return &group{direct: direct{cmd: c}, mark: marker + id}
}

func (g *group) started() {}

// runs gives the number of the agent itself while it runs, or 0. For a moment after the start
// of a program Linux shows nothing of its environment, and so no mark: whoever only looks for
// marks does not see an agent then, and would let it go on for good.
func (g *group) runs() int {
	p := g.cmd.Process
	if p == nil || p.Signal(syscall.Signal(0)) != nil {
		return 0
	}
	b, _ := os.ReadFile("/proc/" + strconv.Itoa(p.Pid) + "/stat")
	if _, state, ok := strings.Cut(string(b[bytes.LastIndexByte(b, ')')+1:]), " "); !ok || state[0] == 'Z' {
		return 0 // it ended, and nobody asked how yet
	}
	return p.Pid
}

func (g *group) kill() {
	if pid := g.runs(); pid > 0 {
		syscall.Kill(-pid, syscall.SIGKILL) // with what it started and is as new
	}
	killMarked(g.mark)
}

// programs lists all that runs in it.
func (g *group) programs() (map[int]bool, bool) {
	out := map[int]bool{}
	eachMarked(func(pid int, m string) {
		if m == g.mark {
			out[pid] = true
		}
	})
	if pid := g.runs(); pid > 0 {
		out[pid] = true
	}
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
	whose, seen := map[string]string{}, map[int]bool{}
	for id, g := range groups {
		whose[g.mark] = id
	}
	out := map[string]uint64{}
	eachMarked(func(pid int, mark string) {
		if id, ok := whose[mark]; ok {
			out[id] += memoryOf(pid)
			seen[pid] = true
		}
	})
	for id, g := range groups {
		if pid := g.runs(); pid > 0 && !seen[pid] {
			out[id] += memoryOf(pid)
		}
	}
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
