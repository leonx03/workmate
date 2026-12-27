package replace

import (
	"io"
	"os/exec"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// endsWithStarter starts a program in a job object, as an app can be in one, and
// gives what ends all that is in there.
func endsWithStarter(t *testing.T, c *exec.Cmd) (end func()) {
	t.Helper()
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var limit windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limit.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limit)), uint32(unsafe.Sizeof(limit))); err != nil {
		t.Fatal(err)
	}
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	p, err := windows.OpenProcess(windows.PROCESS_ALL_ACCESS, false, uint32(c.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(p)
	if err := windows.AssignProcessToJobObject(job, p); err != nil {
		c.Process.Kill()
		t.Fatal(err)
	}
	if r, _, _ := windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess").Call(uintptr(p)); r != 0 {
		c.Process.Kill()
		t.Fatalf("it does not go on: %x", r)
	}
	return func() { windows.CloseHandle(job) }
}

// holds opens a file as a scanner can: nobody may replace it meanwhile.
func holds(t *testing.T, path string) (free func()) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { windows.CloseHandle(h) }
}

func TestAFileInUse(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	p.open()
	free := holds(t, p.app) // for ever: it gives up, and the old one starts again
	p.update(exitBack, p.appArgs()...)
	p.check("old", outcomeBack)

	time.AfterFunc(quick.InUse/2, free)
	p.update(exitDone, p.appArgs()...)
	p.check("new", outcomeNew)
}

func TestWaitsForAFileInUse(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	r := &runner{t: quick, dir: p.set, out: io.Discard, st: state{Place: p.app}}
	if err := r.lay(p.fresh); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(quick.InUse/2, holds(t, p.app))
	if err := r.swap(p.app+newExt, r.st.NewSum); err != nil || roleOf(p.app) != "new" {
		t.Errorf("%v %q", err, roleOf(p.app))
	}
}
