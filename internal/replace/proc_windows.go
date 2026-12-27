package replace

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var errTaken = errors.New("somebody else has the lock")

// lock is let go by the system too, when the program ends in whatever way.
func lock(path string) (free func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	var at windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &at); err != nil {
		f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
			return nil, errTaken
		}
		return nil, err
	}
	return func() { f.Close() }, nil
}

// hide is for a program that nobody has to see.
func hide(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

// startApart starts a program without the window of this one and outside its job
// object, so that nothing which ends this one ends that. A job can forbid to leave
// it. Then the program starts in there, because that is still better than nothing.
func startApart(make func() *exec.Cmd) (*exec.Cmd, error) {
	const apart = windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP
	c := make()
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: apart | windows.CREATE_BREAKAWAY_FROM_JOB}
	err := c.Start()
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		c = make()
		c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: apart}
		err = c.Start()
	}
	return c, err
}

// runsFrom lists the programs that were started from this file.
func runsFrom(path string) (out []int, err error) {
	want, err := os.Stat(path)
	if err != nil {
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
		if isFrom(x.ProcessID, want) {
			out = append(out, int(x.ProcessID))
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	return out, nil
}

func isFrom(pid uint32, want os.FileInfo) bool {
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return false // of the system, of another user, or gone
	}
	defer windows.CloseHandle(p)
	if s, err := windows.WaitForSingleObject(p, 0); err == nil && s == windows.WAIT_OBJECT_0 {
		return false // it ended, and somebody still holds it
	}
	b := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(b))
	if windows.QueryFullProcessImageName(p, 0, &b[0], &n) != nil {
		return false
	}
	is, err := os.Stat(windows.UTF16ToString(b[:n]))
	return err == nil && os.SameFile(is, want)
}

func end(pid int) error {
	p, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(p)
	return windows.TerminateProcess(p, 1)
}
