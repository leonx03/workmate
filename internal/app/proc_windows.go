package app

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"unsafe"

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

// end ends exactly this process, and never one that got its number later: the time is read
// from the same handle.
func (p proc) end() {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE, false, uint32(p.PID))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	var from, to, kernel, user windows.Filetime
	if p.Born != 0 && windows.GetProcessTimes(h, &from, &to, &kernel, &user) == nil && from.Nanoseconds() == p.Born {
		windows.TerminateProcess(h, 1)
	}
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

// programsIn gives the programs that run now from a file in this folder. One of another user
// cannot be seen, and is none of this app.
func programsIn(dir string) (out []proc, err error) {
	want, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	all, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(all)
	x := windows.ProcessEntry32{}
	x.Size = uint32(unsafe.Sizeof(x))
	for err = windows.Process32First(all, &x); err == nil; err = windows.Process32Next(all, &x) {
		p := proc{PID: int(x.ProcessID), Born: born(int(x.ProcessID))}
		file := programOf(x.ProcessID)
		if p.Born == 0 || file == "" {
			continue
		}
		if is, err := os.Stat(filepath.Dir(file)); err == nil && os.SameFile(is, want) && p.alive() {
			out = append(out, p)
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	return out, nil
}

// programOf is the file that a process was started from, or nothing.
func programOf(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	b := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(b))
	if windows.QueryFullProcessImageName(h, 0, &b[0], &n) != nil {
		return ""
	}
	return windows.UTF16ToString(b[:n])
}
