package admin

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// server is the helper while it runs.
type server struct {
	conf
	pipe string
	log  string
	wait time.Duration // how long it stays with nobody who holds it

	mu    sync.Mutex
	holds int
	free  time.Time // since when nobody holds it
	busy  chan struct{}
	next  *windows.Overlapped // of the wait for the next connection
}

// full is who may do everything with the pipe: the administrators, and so the helper.
// A test without those rights puts its own user there.
var full = "BA"

func serveHere() error {
	c, err := approved()
	if err != nil {
		return err
	}
	if me, err := mySID(); err != nil || me != c.User {
		return errors.Join(ErrNoAdmin, err)
	}
	dir, err := place()
	if err != nil {
		return err
	}
	s := &server{conf: c, pipe: pipeName, log: filepath.Join(dir, logged), wait: 20 * time.Second}
	return s.serve()
}

// serve takes connections until nobody holds the helper any more. What still runs then
// ends with it.
func (s *server) serve() error {
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(A;;GA;;;%s)(A;;GA;;;SY)(A;;0x%x;;;%s)", full, mayUse, s.User))
	if err != nil {
		return err
	}
	s.free, s.busy = time.Now(), make(chan struct{}, 8)
	ctx, end := context.WithCancel(context.Background())
	var all sync.WaitGroup
	defer all.Wait()
	defer end()
	name, err := windows.UTF16PtrFromString(s.pipe)
	if err != nil {
		return err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	first := uint32(windows.FILE_FLAG_FIRST_PIPE_INSTANCE)
	for {
		h, err := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED|first,
			windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
			windows.PIPE_UNLIMITED_INSTANCES, 64<<10, 64<<10, 0, sa)
		if err != nil {
			return fmt.Errorf("the pipe of the helper: %w", err)
		}
		first = 0
		ok, err := s.accept(h)
		if !ok {
			windows.CloseHandle(h)
			return err
		}
		all.Go(func() {
			defer windows.CloseHandle(h)
			s.talk(ctx, h)
		})
	}
}

// accept waits for somebody at the pipe. It says no once nobody holds the helper.
func (s *server) accept(h windows.Handle) (bool, error) {
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(ev)
	// Windows writes in it until the wait is over, so it may not stand on the stack,
	// which Go can move.
	s.next = &windows.Overlapped{HEvent: ev}
	o := s.next
	switch err := windows.ConnectNamedPipe(h, o); {
	case err == nil || errors.Is(err, windows.ERROR_PIPE_CONNECTED) || errors.Is(err, windows.ERROR_NO_DATA): // that last one is gone again
		return true, nil
	case !errors.Is(err, windows.ERROR_IO_PENDING):
		return false, err
	}
	for {
		if got, _ := windows.WaitForSingleObject(ev, 200); got == windows.WAIT_OBJECT_0 {
			return true, nil
		}
		s.mu.Lock()
		over := s.holds == 0 && time.Since(s.free) > s.wait
		s.mu.Unlock()
		if over {
			windows.CancelIoEx(h, o)
			var n uint32
			windows.GetOverlappedResult(h, o, &n, true) // o is of Windows until then
			return false, nil
		}
	}
}

// talk hears one connection. Who is not the Workmate of the setup hears nothing back.
func (s *server) talk(ctx context.Context, h windows.Handle) {
	l := line{h}
	var pid uint32
	if err := windows.GetNamedPipeClientProcessId(h, &pid); err != nil {
		return
	}
	if file, err := fileOf(pid); err != nil || !strings.EqualFold(file, s.App) {
		return
	}
	nonce := make([]byte, 32)
	rand.Read(nonce)
	if l.put(hello{Version, nonce}) != nil {
		return
	}
	short, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	var a ask
	if l.get(short, &a) != nil || !ed25519.Verify(s.Key, signed(nonce, a.Body), a.Sign) {
		return
	}
	var b body
	if json.Unmarshal(a.Body, &b) != nil {
		return
	}
	switch {
	case b.Hold:
		s.hold(ctx, l)
	case b.Run != nil:
		select {
		case s.busy <- struct{}{}:
			defer func() { <-s.busy }()
		default:
			l.put(answer{Problem: "too many commands run as administrator at once"})
			return
		}
		text, err := s.run(ctx, l, *b.Run)
		out := answer{Text: text}
		if err != nil {
			out.Problem = err.Error()
		}
		if l.put(out) == nil {
			l.get(short, &struct{}{}) // it closes when it has read it
		}
	}
}

// signed is what counts as a sign from Workmate. The words before it keep a sign that
// was made for something else out.
func signed(nonce, body []byte) []byte {
	return append(append([]byte("workmate-admin 1\n"), nonce...), body...)
}

// hold keeps the helper for as long as the connection stands.
func (s *server) hold(ctx context.Context, l line) {
	s.mu.Lock()
	s.holds++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.holds--
		s.free = time.Now()
		if s.holds == 0 {
			s.wait = 0
		}
		s.mu.Unlock()
	}()
	if l.put(answer{}) != nil {
		return
	}
	for ctx.Err() == nil {
		if _, err := l.waiting(); err != nil {
			return
		}
		time.Sleep(look)
	}
}

// run carries out one command. It ends when the other side goes away.
func (s *server) run(ctx context.Context, l line, t Task) (string, error) {
	at := time.Now()
	if err := s.write(Line{Task: t, At: at, Running: true}); err != nil {
		return "", fmt.Errorf("nothing ran, because it cannot be written in the log: %w", err)
	}
	ctx, stop := context.WithTimeout(ctx, RunTime)
	defer stop()
	gone := false
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		for ctx.Err() == nil {
			if _, err := l.waiting(); err != nil {
				gone = true
				stop()
				return
			}
			time.Sleep(look)
		}
	}()
	text, err := carry(ctx, t)
	late := errors.Is(ctx.Err(), context.DeadlineExceeded)
	stop()
	<-watched
	switch {
	case gone:
		err = errors.New("stopped by Workmate")
	case late:
		err = errors.New("stopped after 10 minutes")
	}
	done := Line{Task: t, At: at, Took: time.Since(at).Round(time.Millisecond)}
	if err != nil {
		done.Problem = err.Error()
	}
	s.write(done)
	return text, err
}

func (s *server) write(x Line) error {
	b, err := json.Marshal(x)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, err := os.Stat(s.log); err == nil && st.Size() > 5<<20 {
		os.Rename(s.log, s.log+".old")
	}
	f, err := os.OpenFile(s.log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return errors.Join(err, f.Close())
}

// carry runs a command in a job object that holds it before its first step, so that
// all that it starts ends with it.
func carry(ctx context.Context, t Task) (string, error) {
	if st, err := os.Stat(t.Dir); !filepath.IsAbs(t.Dir) || err != nil || !st.IsDir() {
		return "", errors.New("there is no folder " + t.Dir)
	}
	shell, err := system(`WindowsPowerShell\v1.0\powershell.exe`)
	if err != nil {
		return "", err
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return "", err
	}
	closeJob := sync.OnceFunc(func() { windows.CloseHandle(job) })
	defer closeJob()
	var limit windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limit.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limit)), uint32(unsafe.Sizeof(limit))); err != nil {
		return "", err
	}
	c := exec.CommandContext(ctx, shell, "-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", "[Console]::OutputEncoding=[Text.Encoding]::UTF8; "+t.Command)
	c.Dir = t.Dir
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED}
	c.Cancel = func() error { return windows.TerminateJobObject(job, 1) }
	c.WaitDelay = 3 * time.Second
	out := &lastOf{}
	c.Stdout, c.Stderr = out, out
	if err := c.Start(); err != nil {
		return "", err
	}
	if err := release(job, uint32(c.Process.Pid)); err != nil {
		c.Process.Kill()
		c.Wait()
		return "", err
	}
	if ctx.Err() != nil { // the stop can have come before the job held anything
		windows.TerminateJobObject(job, 1)
	}
	err = c.Wait()
	if errors.Is(err, exec.ErrWaitDelay) && ctx.Err() == nil {
		err = nil // it is finished; something that it started held its output
	}
	text := out.String()
	if err != nil {
		return text, fmt.Errorf("the command failed: %w", err)
	}
	return text, nil
}

var resume = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

// release puts a process that did not begin yet in the job, and lets it go.
func release(job windows.Handle, pid uint32) error {
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(p)
	if err := windows.AssignProcessToJobObject(job, p); err != nil {
		return err
	}
	if st, _, _ := resume.Call(uintptr(p)); st != 0 {
		return windows.NTStatus(st)
	}
	return nil
}

// lastOf keeps the end of what is written to it.
type lastOf struct {
	mu  sync.Mutex
	buf []byte
	cut bool
}

func (l *lastOf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, p...)
	if n := len(l.buf) - Output; n > 0 {
		l.buf, l.cut = append([]byte(nil), l.buf[n:]...), true
	}
	return len(p), nil
}

func (l *lastOf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := strings.ToValidUTF8(string(l.buf), "")
	if l.cut {
		s = "… (the beginning is left out)\n" + s
	}
	return s
}
