package replace

import (
	"io"
	"os/exec"
	"runtime"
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
	var pin runtime.Pinner // Go does not see that Windows gets this address
	pin.Pin(&limit)
	defer pin.Unpin()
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

// holds opens a file as a scanner can: nobody may replace it meanwhile, and with a
// share of 0 nobody may read it either.
func holds(t *testing.T, path string, share uint32) (free func()) {
	t.Helper()
	return opens(t, path, windows.GENERIC_READ, share)
}

// writes has a program open to write, so that it cannot start. All else goes on.
func writes(t *testing.T, path string) (free func()) {
	t.Helper()
	return opens(t, path, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
}

func opens(t *testing.T, path string, access, share uint32) (free func()) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { windows.CloseHandle(h) }
}

func TestAFileInUse(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	p.open()
	free := holds(t, p.app, windows.FILE_SHARE_READ) // for ever: it gives up, and the old one starts again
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
	time.AfterFunc(quick.InUse/2, holds(t, p.app, windows.FILE_SHARE_READ))
	if err := r.swap(p.app+newExt, r.st.NewSum); err != nil || roleOf(p.app) != "new" {
		t.Errorf("%v %q", err, roleOf(p.app))
	}
}

// The app reads how far it is while that is written, and Windows then does not let the
// file be replaced. A good update may not go back for that, nor its end stay unknown.
func TestWritesDownHowFarItIsWhileSomebodyReads(t *testing.T) {
	t.Parallel()
	r := &runner{t: quick, dir: t.TempDir(), out: io.Discard, st: state{Step: stepApp}}
	if err := r.save(); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(quick.InUse/2, holds(t, r.file(), windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE))
	r.over(exitDone, outcomeNew, "")
	was := r.st
	if r.st = (state{}); r.load() != nil || r.st.Step != stepOver || r.st.Outcome != was.Outcome {
		t.Errorf("it is not written down: %+v", r.st)
	}
}

// Something else can have a file for itself just when the old app has to come back:
// the new one that is in place, or the copy of the old one beside it.
func TestGoesBackPastAFileThatCannotBeRead(t *testing.T) {
	t.Parallel()
	for name, ext := range map[string]string{"the new app": "", "the old app": oldExt, "after a cut": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPlace(t, "ends")
			r := &runner{t: quick, dir: p.set, out: io.Discard, st: state{Place: p.app, Judged: true}}
			if err := r.lay(p.fresh); err != nil {
				t.Fatal(err)
			}
			if err := r.swap(p.app+newExt, r.st.NewSum); err != nil {
				t.Fatal(err)
			}
			time.AfterFunc(quick.InUse/2, holds(t, p.app+ext, 0))
			if name == "after a cut" {
				if !r.isNew() {
					t.Error("the new app is not known any more")
				}
				return
			}
			if err := r.oldApp(); err != nil || roleOf(p.app) != "old" {
				t.Errorf("%v %q", err, roleOf(p.app))
			}
		})
	}
}
