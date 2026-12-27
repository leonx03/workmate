package agent

import (
	"log"
	"os/exec"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// All that sessions start is in one job object with this name, whichever app started
// it. Nothing in there can leave it, also not without its environment or when what
// started it is gone. It has no limits: those are in the job of each agent, inside it.
const sessionsJob = `Local\Workmate sessions`

var (
	kernel32       = windows.NewLazySystemDLL("kernel32.dll")
	openJobObject  = kernel32.NewProc("OpenJobObjectW")
	isProcessInJob = kernel32.NewProc("IsProcessInJob")
)

// It stays open as long as the app runs.
var sessions = sync.OnceValues(func() (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(sessionsJob)
	if err != nil {
		return 0, err
	}
	return windows.CreateJobObject(nil, name)
})

func within(c *exec.Cmd) (started func()) { return func() { join(c) } }

func join(c *exec.Cmd) {
	if c.Process == nil {
		return
	}
	job, err := sessions()
	if err == nil {
		err = putIn(job, c.Process.Pid)
	}
	if err != nil {
		log.Printf("what a session started only has its environment as a sign: %v", err)
	}
}

func putIn(job windows.Handle, pid int) error {
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(p)
	if isIn(p, job) { // this app is in a session itself
		return nil
	}
	return windows.AssignProcessToJobObject(job, p)
}

func isIn(process, job windows.Handle) bool {
	var is int32
	ok, _, _ := isProcessInJob.Call(uintptr(process), uintptr(job), uintptr(unsafe.Pointer(&is)))
	return ok != 0 && is != 0
}

// fromOne looks for this program in that job.
func fromOne() bool {
	name, err := windows.UTF16PtrFromString(sessionsJob)
	if err != nil {
		return false
	}
	const query = 0x4 // JOB_OBJECT_QUERY
	job, _, _ := openJobObject.Call(query, 0, uintptr(unsafe.Pointer(name)))
	if job == 0 {
		return false // no session runs
	}
	defer windows.CloseHandle(windows.Handle(job))
	return isIn(windows.CurrentProcess(), windows.Handle(job))
}
