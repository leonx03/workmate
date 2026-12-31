package desk

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	getMessage  = user32.NewProc("GetMessageW")
	peekMessage = user32.NewProc("PeekMessageW")
	passMessage = user32.NewProc("DispatchMessageW")
	postThread  = user32.NewProc("PostThreadMessageW")
	setTimer    = user32.NewProc("SetTimer")
	setHook     = user32.NewProc("SetWindowsHookExW")
	endHook     = user32.NewProc("UnhookWindowsHookEx")
	nextHook    = user32.NewProc("CallNextHookEx")
	cursorAt    = user32.NewProc("GetCursorPos")
)

const (
	onTimer = 0x0113 // WM_TIMER
	onQuit  = 0x0012 // WM_QUIT
	onWord  = 0x8000 // WM_APP, for a word of another thread
)

// message is what a thread gets from Windows.
type message struct {
	window windows.HWND
	what   uint32
	_      uintptr
	_      uintptr
	_      uint32
	x, y   int32
	_      uint32
}

// thread is one that Windows can call. It takes its messages until stop.
type thread struct {
	id   uint32
	gone chan struct{} // closed once it takes no more, also if that came by itself
	stop func()        // waits until all of it is gone

	mu   sync.Mutex
	over bool // its number can be of another thread from now on
}

// says sends it a message without more.
func (x *thread) says(what uintptr) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if !x.over {
		postThread.Call(uintptr(x.id), what, 0, 0)
	}
}

// serve begins such a thread. begin and end run on it, and so does each for what comes. It ends
// with its goroutine, because Go would give it to another with the messages and the clocks that
// it still has, and a quit among those ends the next one at once.
func serve(begin func() error, each func(*message), end func()) (*thread, error) {
	began, gone := make(chan error, 1), make(chan struct{})
	x := &thread{gone: gone}
	go func() {
		runtime.LockOSThread() // and never the other way, so it ends
		defer close(gone)
		defer func() {
			x.mu.Lock()
			defer x.mu.Unlock()
			x.over = true
		}()
		if _, err := real(); err != nil {
			began <- err
			return
		}
		x.id = windows.GetCurrentThreadId()
		var m message
		peekMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, 0) // from here on it can get a word
		if err := begin(); err != nil {
			began <- err
			return
		}
		defer end()
		began <- nil
		for {
			if ok, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(ok) <= 0 {
				return
			}
			each(&m)
			passMessage.Call(uintptr(unsafe.Pointer(&m))) // to its window, if it is for one
		}
	}()
	if err := <-began; err != nil {
		<-gone
		return nil, err
	}
	x.stop = sync.OnceFunc(func() {
		for {
			x.says(onQuit)
			select {
			case <-gone:
				return
			case <-time.After(looksEvery): // Windows can refuse a message when there are too many
			}
		}
	})
	return x, nil
}

// mouseInput and keyInput are what Windows says of one input.
type mouseInput struct {
	x, y              int32
	data, flags, time uint32
	extra             uintptr
}
type keyInput struct {
	code, scan, flags, time uint32
	extra                   uintptr
}

// Which flags say that a program made it. Only a test, which is a program itself, changes these.
var madeMouse, madeKey uint32 = 0x01 | 0x02, 0x10 | 0x02

const (
	forKeys, forMouse = 13, 14 // WH_KEYBOARD_LL and WH_MOUSE_LL
	mouseMoves        = 0x0200
	keyUp             = 0x80
	escapeKey         = 0x1b
)

// listening has the Person of each thread that listens, because Windows says no more than on
// which one it calls.
var listening sync.Map

func heard(code uintptr, x func() touch) {
	if p, ok := listening.Load(windows.GetCurrentThreadId()); ok && int32(code) == 0 {
		p.(*Person).saw(x())
	}
}

// Go can make only so many callbacks, so there is one of each.
var onMouse = sync.OnceValue(func() uintptr {
	return syscall.NewCallback(func(code, what uintptr, in *mouseInput) uintptr {
		heard(code, func() touch {
			out := touch{at: time.Now(), made: in.flags&madeMouse != 0, marked: in.extra == mark, moves: what == mouseMoves}
			if out.moves { // the mouse is not there yet, so this is how far it goes
				var was struct{ x, y int32 }
				if ok, _, _ := cursorAt.Call(uintptr(unsafe.Pointer(&was))); ok == 0 {
					out.moves = false // nobody knows, so it counts
				}
				out.dx, out.dy = int(in.x-was.x), int(in.y-was.y)
			}
			return out
		})
		out, _, _ := nextHook.Call(0, code, what, uintptr(unsafe.Pointer(in)))
		return out
	})
})

var onKey = sync.OnceValue(func() uintptr {
	return syscall.NewCallback(func(code, what uintptr, in *keyInput) uintptr {
		heard(code, func() touch {
			return touch{at: time.Now(), made: in.flags&madeKey != 0, marked: in.extra == mark, escape: in.code == escapeKey, down: in.flags&keyUp == 0}
		})
		out, _, _ := nextHook.Call(0, code, what, uintptr(unsafe.Pointer(in)))
		return out
	})
})

// hooks are the two with which a thread listens.
type hooks struct{ list []uintptr }

func (h *hooks) begin() error {
	var own windows.Handle
	if err := windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, nil, &own); err != nil {
		return err
	}
	for kind, call := range map[uintptr]func() uintptr{forKeys: onKey, forMouse: onMouse} {
		x, _, err := setHook.Call(kind, call(), uintptr(own), 0)
		if x == 0 {
			h.end()
			return fmt.Errorf("Windows does not tell when the mouse or keyboard is used: %w", err)
		}
		h.list = append(h.list, x)
	}
	return nil
}

func (h *hooks) end() {
	for _, x := range h.list {
		endHook.Call(x)
	}
	h.list = nil
}

func (h *hooks) hears() bool { return len(h.list) > 0 }

// ears is with what a thread listens. Each of these runs on that thread.
type ears interface {
	begin() error
	hears() bool
	end()
}

// Listen begins to notice a person, on a thread of its own, until Close.
func Listen() (*Person, error) { return listen(&hooks{}) }

// listen begins again if its thread ends by itself. Until that listens, nobody can tell, so
// there is a person.
func listen(h ears) (*Person, error) {
	p := newPerson(Used())
	t, err := listener(p, h)
	if err != nil {
		return nil, err
	}
	closes, closed := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(closed)
		for {
			select {
			case <-closes:
				t.stop()
				return
			case <-t.gone:
			}
			select {
			case <-closes:
				return
			case <-time.After(looksEvery):
			}
			if next, err := listener(p, h); err == nil {
				t = next
			}
		}
	}()
	p.stop = sync.OnceFunc(func() { close(closes); <-closed })
	return p, nil
}

func listener(p *Person, h ears) (*thread, error) {
	return serve(func() error {
		if ok, _, err := setTimer.Call(0, 0, uintptr(looksEvery/time.Millisecond), 0); ok == 0 {
			return fmt.Errorf("Windows gives no clock: %w", err)
		}
		listening.Store(windows.GetCurrentThreadId(), p)
		if err := h.begin(); err != nil {
			listening.Delete(windows.GetCurrentThreadId())
			return err
		}
		p.deaf(false)
		return nil
	}, func(m *message) {
		if m.what == onTimer && (p.told(Used(), time.Now()) || !h.hears()) {
			h.end()
			p.deaf(h.begin() != nil)
		}
	}, func() {
		p.deaf(true)
		h.end()
		listening.Delete(windows.GetCurrentThreadId())
	})
}
