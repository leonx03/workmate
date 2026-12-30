package agent

import (
	"log"
	"os/exec"
	"runtime"
	"sync"
	"unsafe"

	"github.com/leonx03/workmate/internal/memory"
	"golang.org/x/sys/windows"
)

// group is a job object. Windows ends all that is in it when the app is gone,
// also after a crash, and refuses it more memory than the limit.
type group struct {
	direct
	most uint64 // what it may use, or 0 without a limit
	mu   sync.Mutex
	job  windows.Handle
}

func newGroup(c *exec.Cmd, _ string) *group {
	ownGroup(c)
	// It does not run before it is in its job, so it can start nothing outside that. The agent
	// from npm is a script, and on a busy computer the real program often ran before that.
	c.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	sign(c, "agent")
	return &group{direct: direct{cmd: c}, most: mostMemory()}
}

func (g *group) started() {
	g.mu.Lock()
	defer g.mu.Unlock()
	join(g.cmd) // first, because its own job comes inside that one
	if err := g.limit(); err != nil {
		log.Printf("an agent runs without a limit: %v", err)
	}
	if err := resume(g.cmd.Process.Pid); err != nil {
		log.Printf("an agent does not begin: %v", err)
		g.cmd.Process.Kill() // or its session waits for it for good
	}
}

var resumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

// resume lets a program run that was started without that.
func resume(pid int) error {
	p, err := windows.OpenProcess(windows.PROCESS_SUSPEND_RESUME, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(p)
	if st, _, _ := resumeProcess.Call(uintptr(p)); st != 0 {
		return windows.NTStatus(st)
	}
	return nil
}

func (g *group) limit() (err error) {
	if g.job, err = windows.CreateJobObject(nil, nil); err != nil {
		g.job = 0
		return err
	}
	var limit windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limit.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if g.most > 0 {
		limit.BasicLimitInformation.LimitFlags |= windows.JOB_OBJECT_LIMIT_JOB_MEMORY
		limit.JobMemoryLimit = uintptr(g.most)
	}
	var pin runtime.Pinner // as in used
	pin.Pin(&limit)
	defer pin.Unpin()
	if _, err := windows.SetInformationJobObject(g.job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limit)), uint32(unsafe.Sizeof(limit))); err != nil {
		return err
	}
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(g.cmd.Process.Pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(p)
	return windows.AssignProcessToJobObject(g.job, p)
}

// mostMemory is what an agent may use with all that it started, or 0 if nobody knows how
// much there is.
func mostMemory() uint64 {
	m, err := memory.Now()
	if err != nil {
		return 0
	}
	return max(m.Total/2, 4<<30)
}

func (g *group) kill() {
	g.cmd.Process.Kill() // in case it is not in the job
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.job != 0 {
		windows.TerminateJobObject(g.job, 1)
		windows.CloseHandle(g.job)
		g.job = 0
	}
}

// programs lists all that runs in it.
func (g *group) programs() (map[int]bool, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.job == 0 {
		return nil, false
	}
	var list struct { // JOBOBJECT_BASIC_PROCESS_ID_LIST
		all, here uint32
		ids       [4096]uintptr
	}
	var pin runtime.Pinner // as in used
	pin.Pin(&list)
	defer pin.Unpin()
	if windows.QueryInformationJobObject(g.job, windows.JobObjectBasicProcessIdList, uintptr(unsafe.Pointer(&list)), uint32(unsafe.Sizeof(list)), nil) != nil {
		return nil, false
	}
	out := map[int]bool{}
	for _, id := range list.ids[:min(int(list.here), len(list.ids))] {
		out[int(id)] = true
	}
	return out, true
}

func used(groups map[string]*group) map[string]uint64 {
	out := map[string]uint64{}
	// JobObjectMemoryUsageInformation
	var m struct{ now, peak uint64 }
	// Go does not see that Windows gets this address. On a stack that moves
	// during the call, Windows would write to the old place and m stay 0.
	var pin runtime.Pinner
	pin.Pin(&m)
	defer pin.Unpin()
	for id, g := range groups {
		g.mu.Lock()
		if g.job != 0 && windows.QueryInformationJobObject(g.job, 28, uintptr(unsafe.Pointer(&m)), uint32(unsafe.Sizeof(m)), nil) == nil {
			out[id] = m.now
		}
		g.mu.Unlock()
	}
	return out
}

func sweep(string) {} // Windows did it
