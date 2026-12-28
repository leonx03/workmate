package holder

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32       = windows.NewLazySystemDLL("kernel32.dll")
	isProcessInJob = kernel32.NewProc("IsProcessInJob")
	openJobObject  = kernel32.NewProc("OpenJobObjectW")
	unbiasedTime   = kernel32.NewProc("QueryUnbiasedInterruptTime")
	processPrng    = windows.NewLazySystemDLL("bcryptprimitives.dll").NewProc("ProcessPrng")
)

// names is how the name of each pipe begins. The rest nobody can guess.
const names = `\\.\pipe\workmate-holder-`

// newName asks Windows itself for the random part, because crypto takes 32 MB of memory.
func newName() (string, error) {
	var b [16]byte
	if ok, _, err := processPrng.Call(uintptr(unsafe.Pointer(&b[0])), uintptr(len(b))); ok == 0 {
		return "", err
	}
	return names + hex.EncodeToString(b[:]), nil
}

// pipe is the way in to a holder. There is one end for as long as the holder runs, and
// Windows makes no second one with the same name. So one app at a time can be linked, and
// nobody else can take the name in between.
type pipe struct {
	h      windows.Handle
	f      *ends
	joined windows.Handle      // an event: somebody opened it
	wait   *windows.Overlapped // Windows writes in this, so it stays in one place
}

// ends reads and writes one pipe, which can happen at the same time. Each has a handle of
// its own, because a file of Go counts how far it is, and that is not made for both at once.
type ends struct {
	r, w  *os.File
	other windows.Handle // of an app: the program of the holder, to end that
	still time.Duration  // of an app: how long a write waits while nothing of it goes through. The holder waits for ever
}

// newEnds has the handle from then on, also if it fails.
func newEnds(h windows.Handle, name string) (*ends, error) {
	var w windows.Handle
	own := windows.CurrentProcess()
	if err := windows.DuplicateHandle(own, h, own, &w, 0, false, windows.DUPLICATE_SAME_ACCESS); err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	return &ends{r: os.NewFile(uintptr(h), name), w: os.NewFile(uintptr(w), name)}, nil
}

func (e *ends) Read(b []byte) (int, error) { return e.r.Read(b) }

// Write goes on for as long as the other end takes something now and then, however long all of
// it takes. Else it closes the pipe, because Go knows no deadline for this end of it.
func (e *ends) Write(b []byte) (n int, err error) {
	if e.still == 0 {
		return e.w.Write(b)
	}
	late := time.AfterFunc(e.still, func() { e.Close() })
	defer late.Stop()
	for n < len(b) && err == nil {
		var some int
		some, err = e.w.Write(b[n:min(n+piece, len(b))])
		n += some
		late.Reset(e.still)
	}
	return n, err
}

// waits is until when a read may wait. What is written before anybody is linked always
// fits in the pipe, so it does not wait.
func (e *ends) waits(until time.Time) { e.r.SetReadDeadline(until) }

func (e *ends) Close() error {
	e.w.Close()
	return e.r.Close()
}

// rights are those to read and write, without the one to make another end of the pipe.
const rights = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE&^windows.FILE_APPEND_DATA

// listen makes the pipe. Windows lets in only this user, on this computer, and no program
// that has less rights than the holder. It fails if the name is there already.
func listen(name string) (*pipe, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	level, err := integrity()
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(D;;GA;;;NU)(A;;0x%x;;;%s)S:(ML;;NWNR;;;%s)", rights, user.User.Sid, level))
	if err != nil {
		return nil, err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateNamedPipe(path, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
		windows.PIPE_TYPE_BYTE|windows.PIPE_REJECT_REMOTE_CLIENTS, 1, piece, piece, 0, sa)
	if err != nil {
		return nil, fmt.Errorf("somebody else has the name of the pipe: %w", err)
	}
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	f, err := newEnds(h, name)
	if err != nil {
		return nil, err
	}
	return &pipe{h: h, f: f, joined: event, wait: new(windows.Overlapped)}, nil
}

// integrity is the level of rights of this program, as Windows writes it.
func integrity() (string, error) {
	var b [64]uint64 // so that it lies as a TOKEN_MANDATORY_LABEL has to
	var n uint32
	if err := windows.GetTokenInformation(windows.GetCurrentProcessToken(), windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&b[0])), uint32(unsafe.Sizeof(b)), &n); err != nil {
		return "", err
	}
	return (*windows.Tokenmandatorylabel)(unsafe.Pointer(&b[0])).Label.Sid.String(), nil
}

// accept waits until somebody opened the pipe.
func (p *pipe) accept() error {
	for {
		windows.ResetEvent(p.joined)
		// The one at the end keeps this from the runtime of Go, which hears all else of this pipe.
		*p.wait = windows.Overlapped{HEvent: p.joined | 1}
		err := windows.ConnectNamedPipe(p.h, p.wait)
		if errors.Is(err, windows.ERROR_IO_PENDING) {
			if _, err := windows.WaitForSingleObject(p.joined, windows.INFINITE); err != nil {
				return err
			}
			var n uint32
			err = windows.GetOverlappedResult(p.h, p.wait, &n, false)
		}
		switch {
		case err == nil, errors.Is(err, windows.ERROR_PIPE_CONNECTED):
			return nil
		case errors.Is(err, windows.ERROR_NO_DATA), errors.Is(err, windows.ERROR_BROKEN_PIPE): // and is gone again
			p.drop()
		default:
			return err
		}
	}
}

// drop ends the link with who opened it, and all reading and writing that is under way.
func (p *pipe) drop() { windows.DisconnectNamedPipe(p.h) }

// client looks at who opened the pipe.
func (p *pipe) client(sessions windows.Handle) (file string, inside bool, err error) {
	var pid uint32
	if err := windows.GetNamedPipeClientProcessId(p.h, &pid); err != nil {
		return "", false, err
	}
	return who(pid, sessions)
}

// who tells from which file a program runs, and if a session started it.
func who(pid uint32, sessions windows.Handle) (file string, inside bool, err error) {
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", false, err
	}
	defer windows.CloseHandle(p)
	name := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(name))
	if err := windows.QueryFullProcessImageName(p, 0, &name[0], &n); err != nil {
		return "", false, err
	}
	if sessions != 0 {
		if inside, err = isIn(p, sessions); err != nil {
			return "", false, err
		}
	}
	return windows.UTF16ToString(name[:n]), inside, nil
}

// same says whether two paths lead to one file, because a link to a folder gives a file
// another path. If that cannot be seen, they do not.
func same(a, b string) bool {
	x, err1 := os.Stat(a)
	y, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(x, y)
}

func isIn(process, job windows.Handle) (bool, error) {
	var is int32
	if ok, _, err := isProcessInJob.Call(uintptr(process), uintptr(job), uintptr(unsafe.Pointer(&is))); ok == 0 {
		return false, err
	}
	return is != 0, nil
}

// openJob opens a job object that is there already. It gives 0 if there is none.
func openJob(name string) (windows.Handle, error) {
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	const query = 0x4 // JOB_OBJECT_QUERY
	job, _, err := openJobObject.Call(query, 0, uintptr(unsafe.Pointer(path)))
	if job == 0 && !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return 0, err
	}
	return windows.Handle(job), nil
}

// open opens the pipe of a holder, and looks if it really is that of a holder: one that
// runs from this file, and that no session started. A pipe that is taken is tried for
// that long, because the holder may just be turning somebody away.
func open(name, file, sessions string, wait time.Duration) (*ends, error) {
	if !strings.HasPrefix(name, names) {
		return nil, errors.New("this is not the name of a holder")
	}
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	var h windows.Handle
	for end := time.Now().Add(wait); ; time.Sleep(20 * time.Millisecond) {
		// What is on the other side cannot act as this user.
		h, err = windows.CreateFile(path, rights, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_ANONYMOUS, 0)
		if err == nil {
			break
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, fmt.Errorf("the holder cannot be reached: %w", err)
		}
		if time.Now().After(end) {
			return nil, ErrTaken
		}
	}
	pid, err := genuine(h, file, sessions)
	if err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	// It has the pipe, so it is there, and nobody else has its number.
	other, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	e, err := newEnds(h, name)
	if err != nil {
		windows.CloseHandle(other)
		return nil, err
	}
	e.other = other
	return e, nil
}

func genuine(h windows.Handle, file, sessions string) (pid uint32, err error) {
	job, err := openJob(sessions)
	if err != nil {
		return 0, err
	}
	if job != 0 {
		defer windows.CloseHandle(job)
	}
	if err := windows.GetNamedPipeServerProcessId(h, &pid); err != nil {
		return 0, err
	}
	is, inside, err := who(pid, job)
	if err != nil {
		return 0, fmt.Errorf("nobody can see who has the pipe of the holder: %w", err)
	}
	if inside || !same(is, file) {
		return 0, errors.New("another program has the pipe of the holder")
	}
	return pid, nil
}

// awake is how long this computer has been on, without the time that it slept.
func awake() time.Duration {
	var t uint64
	unbiasedTime.Call(uintptr(unsafe.Pointer(&t)))
	return time.Duration(t) * 100
}
