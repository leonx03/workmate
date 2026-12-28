package admin

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	pipeName = `\\.\pipe\workmate-admin`
	mostLine = 1 << 20 // bytes of one message
	// What the user may do with the pipe: read and write, but not make a second one
	// with its name (FILE_APPEND_DATA), so nobody can sit between.
	mayUse = windows.FILE_READ_DATA | windows.FILE_WRITE_DATA | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE | windows.READ_CONTROL
	look   = 20 * time.Millisecond
)

var (
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	peek     = kernel32.NewProc("PeekNamedPipe")

	errGone = errors.New("the other side of the pipe is gone")
	errLate = errors.New("the other side of the pipe says nothing")
)

// line is one side of a pipe. A read only begins when there is something, so that
// nothing waits in Windows where it cannot be stopped.
type line struct{ h windows.Handle }

// waiting says how many bytes there are to read, and fails if the other side is gone.
func (l line) waiting() (int, error) {
	var n uint32
	if ok, _, _ := peek.Call(uintptr(l.h), 0, 0, 0, uintptr(unsafe.Pointer(&n)), 0); ok == 0 {
		return 0, errGone
	}
	return int(n), nil
}

func (l line) Write(p []byte) (int, error) {
	done := 0
	for done < len(p) {
		var n uint32
		err := l.wait(&n, func(o *windows.Overlapped) error { return windows.WriteFile(l.h, p[done:], nil, o) })
		if err != nil {
			return done, err
		}
		done += int(n)
	}
	return done, nil
}

// wait does one step on the pipe and gives how many bytes it was. Who does not read
// what is written to them for ten seconds is taken for gone.
func (l line) wait(n *uint32, step func(*windows.Overlapped) error) error {
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(ev)
	o := &windows.Overlapped{HEvent: ev}
	if err := step(o); err != nil && !errors.Is(err, windows.ERROR_IO_PENDING) {
		return err
	}
	got, _ := windows.WaitForSingleObject(ev, 10_000)
	if got != windows.WAIT_OBJECT_0 {
		windows.CancelIoEx(l.h, o)
	}
	if err := windows.GetOverlappedResult(l.h, o, n, true); err != nil {
		if got != windows.WAIT_OBJECT_0 {
			return errLate
		}
		return err
	}
	return nil
}

// read fills p, or ends with ctx.
func (l line) read(ctx context.Context, p []byte) error {
	for len(p) > 0 {
		n, err := l.waiting()
		if err != nil {
			return err
		}
		if n == 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(look):
			}
			continue
		}
		var got uint32
		if err := l.wait(&got, func(o *windows.Overlapped) error { return windows.ReadFile(l.h, p[:min(n, len(p))], nil, o) }); err != nil {
			return errGone
		}
		p = p[got:]
	}
	return nil
}

// put and get carry one message: its length, and then JSON.
func (l line) put(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) > mostLine {
		return errors.New("that is too long for the helper")
	}
	var out bytes.Buffer
	binary.Write(&out, binary.LittleEndian, uint32(len(b)))
	out.Write(b)
	_, err = io.Copy(l, &out)
	return err
}

func (l line) get(ctx context.Context, v any) error {
	var size [4]byte
	if err := l.read(ctx, size[:]); err != nil {
		return err
	}
	n := binary.LittleEndian.Uint32(size[:])
	if n > mostLine {
		return errors.New("a message on the pipe is too long")
	}
	b := make([]byte, n)
	if err := l.read(ctx, b); err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// fileOf gives the program of a process.
func fileOf(pid uint32) (string, error) {
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(p)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(p, 0, &buf[0], &n); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:n]), nil
}
