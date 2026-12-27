//go:build !windows

package replace

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
)

var errTaken = errors.New("somebody else has the lock")

// lock is let go by the system too, when the program ends in whatever way.
func lock(path string) (free func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errTaken
		}
		return nil, err
	}
	return func() { f.Close() }, nil
}

// hide is for a program that nobody has to see.
func hide(*exec.Cmd) {}

// startApart starts a program in a session of its own, so that nothing which ends
// this one ends that.
func startApart(make func() *exec.Cmd) (*exec.Cmd, error) {
	c := make()
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return c, c.Start()
}

// runsFrom lists the programs that were started from this file.
func runsFrom(path string) (out []int, err error) {
	want, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	list, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	for _, d := range list {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		// It leads to the file itself, also if another one has its name now.
		if is, err := os.Stat(filepath.Join("/proc", d.Name(), "exe")); err == nil && os.SameFile(is, want) {
			out = append(out, pid)
		}
	}
	return out, nil
}

func end(pid int) error { return syscall.Kill(pid, syscall.SIGKILL) }
