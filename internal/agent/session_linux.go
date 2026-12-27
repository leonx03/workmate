package agent

import (
	"bytes"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// heldFile is the name of an empty file in memory that a command from elsewhere holds
// open, with all that it starts. Its shell can be replaced by the last program of the
// command, without the environment, and nothing but Workmate is above that. An agent
// does not need it: that stays above what it starts.
const heldFile = "workmate-session"

func within(c *exec.Cmd) (started func()) {
	fd, err := unix.MemfdCreate(heldFile, unix.MFD_CLOEXEC)
	if err != nil {
		log.Printf("a command from another computer only has its environment as a sign: %v", err)
		return func() {}
	}
	f := os.NewFile(uintptr(fd), heldFile)
	c.ExtraFiles = append(c.ExtraFiles, f)
	return func() { f.Close() }
}

// fromOne looks at this program and at all that it came from.
func fromOne() bool {
	for pid, n := os.Getpid(), 0; pid > 1 && n < 1000; pid, n = parentOf(pid), n+1 {
		dir := filepath.Join("/proc", strconv.Itoa(pid))
		env, _ := os.ReadFile(filepath.Join(dir, "environ")) // as it began, whatever it changed since
		if bytes.HasPrefix(env, []byte(marker)) || bytes.Contains(env, []byte("\x00"+marker)) {
			return true
		}
		list, _ := os.ReadDir(filepath.Join(dir, "fd"))
		for _, d := range list {
			if to, _ := os.Readlink(filepath.Join(dir, "fd", d.Name())); strings.HasPrefix(to, "/memfd:"+heldFile) {
				return true
			}
		}
	}
	return false
}

// parentOf gives what started a program, or 0.
func parentOf(pid int) int {
	b, _ := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	f := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:])) // its name can have anything in it
	if len(f) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(f[1])
	return n
}
