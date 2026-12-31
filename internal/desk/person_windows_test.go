package desk

import (
	"os"
	"testing"
	"time"
	"unsafe"
)

var sendInput = user32.NewProc("SendInput")

// onlyThere skips a test that uses the mouse, the keyboard or the screen, but not in the step
// "The desktop" on the build machine of GitHub: nobody works there, and no other test runs then,
// which could make the machine so slow that Windows calls too late.
func onlyThere(t *testing.T) {
	t.Helper()
	if os.Getenv("GITHUB_ACTIONS") == "" || os.Getenv("WORKMATE_TEST_DESKTOP") != "1" {
		t.Skip("this uses the real mouse and keyboard, so it runs on the build machine only, in a step of its own")
	}
}

// presses is what a program can send. Windows takes a mouse and a key in the same place.
type presses struct {
	kind uint32
	in   [4]uint64 // begins at 8, as in Windows
}

func sends(t *testing.T, list ...presses) {
	t.Helper()
	if n, _, err := sendInput.Call(uintptr(len(list)), uintptr(unsafe.Pointer(&list[0])), unsafe.Sizeof(list[0])); int(n) != len(list) {
		t.Fatalf("Windows took %d of %d: %v", n, len(list), err)
	}
}

// mouseTo brings the mouse to a pixel of the first screen. How many pixels a move makes that
// says only how much is up to Windows.
func mouseTo(x, y int) presses {
	wide, _, _ := sizeOf.Call(0)
	high, _, _ := sizeOf.Call(1)
	return mouse(int32(x*65536/int(wide)+1), int32(y*65536/int(high)+1), 0x8001)
}

func mouse(dx, dy int32, how uint32) (out presses) {
	*(*struct {
		dx, dy      int32
		data, flags uint32
	})(unsafe.Pointer(&out.in)) = struct {
		dx, dy      int32
		data, flags uint32
	}{dx, dy, 0, how}
	return out
}

func keyPress(code uint16, up bool) (out presses) {
	out.kind = 1
	flags := uint32(0)
	if up {
		flags = 2
	}
	*(*struct {
		code, scan uint16
		flags      uint32
	})(unsafe.Pointer(&out.in)) = struct {
		code, scan uint16
		flags      uint32
	}{code, 0, flags}
	return out
}

// TestWindowsPerson has Windows call for real input. A test cannot be a person, so in one part
// what a program made counts as one.
func TestWindowsPerson(t *testing.T) {
	if size := unsafe.Sizeof(presses{}); size != 40 && unsafe.Sizeof(uintptr(0)) == 8 {
		t.Fatalf("an input has %d bytes", size)
	}
	onlyThere(t)
	in := func(what string, is func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !is(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Errorf("not in time: %s; Windows knows of input at %v", what, Used())
				return
			}
		}
	}
	came := func(p *Person, since time.Time) bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return !p.any.Before(since) // the clock goes in steps, so it can be the same time
	}
	const f24 = 0x87
	listens := func(h *hooks) *Person {
		t.Helper()
		p, err := listen(h)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return p
	}

	h := &hooks{}
	p := listens(h)
	was, at := p.Last(), time.Now()
	sends(t, mouseTo(300, 300), mouseTo(400, 400), keyPress(f24, false), keyPress(f24, true), keyPress(escapeKey, false), keyPress(escapeKey, true), keyPress(escapeKey, false), keyPress(escapeKey, true))
	in("Windows calls", func() bool { return came(p, at) })
	time.Sleep(5 * looksEvery) // so it also compared
	if !p.Last().Equal(was) {
		t.Errorf("a program counts as a person: %v, and not %v", p.Last(), was)
	}
	select {
	case <-p.Twice():
		t.Error("Escape twice of a program counts")
	default:
	}

	time.Sleep(2 * lateBy)
	for _, x := range append([]uintptr{}, h.list...) { // as Windows does, without a word
		if ok, _, err := endHook.Call(x); ok == 0 {
			t.Fatal(err)
		}
	}
	at = time.Now()
	sends(t, keyPress(f24, false), keyPress(f24, true))
	in("what did not come by counts as a person", func() bool { return p.Last().After(at.Add(-lateBy)) })
	anew := func() bool {
		at := time.Now()
		sends(t, keyPress(f24, false), keyPress(f24, true))
		time.Sleep(2 * lateBy)
		return came(p, at)
	}
	in("it listens anew", anew)
	silent := func() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.silent }
	listening.Range(func(id, _ any) bool { quits(id.(uint32)); return true })
	in("nobody can tell once its thread is gone", silent)
	in("another thread listens", func() bool { return !silent() && anew() })
	time.Sleep(5 * looksEvery)
	was = p.Last()
	sends(t, keyPress(f24, false), keyPress(f24, true))
	time.Sleep(5 * looksEvery)
	if !p.Last().Equal(was) {
		t.Error("after that a program counts as a person")
	}
	at = time.Now()
	p.Close()
	sends(t, keyPress(f24, false), keyPress(f24, true))
	time.Sleep(2 * looksEvery)
	if came(p, at) {
		t.Error("Windows still calls after the end")
	}
	listening.Range(func(any, any) bool { t.Error("a thread still listens"); return false })

	wasMouse, wasKey := madeMouse, madeKey
	madeMouse, madeKey = 0, 0
	p = listens(&hooks{})
	t.Cleanup(func() { p.Close(); madeMouse, madeKey = wasMouse, wasKey })
	for name, x := range map[string]presses{"two pixels": mouseTo(402, 400), "the least there is": mouse(1, 0, 1)} {
		time.Sleep(moment)
		was, at = p.Last(), time.Now()
		sends(t, x)
		in("Windows calls for "+name, func() bool { return came(p, at) })
		if time.Sleep(5 * looksEvery); !p.Last().Equal(was) {
			t.Errorf("a mouse that moves %s counts as a person", name)
		}
	}
	for name, x := range map[string][]presses{"a move": {mouseTo(300, 400)}, "a key": {keyPress(f24, false), keyPress(f24, true)}} {
		time.Sleep(moment)
		at = time.Now()
		sends(t, x...)
		in(name+" is of a person", func() bool { return !p.Last().Before(at) })
	}
	sends(t, keyPress(escapeKey, false), keyPress(escapeKey, true))
	time.Sleep(moment / 5)
	select {
	case <-p.Twice():
		t.Error("one Escape counts as two")
	default:
	}
	sends(t, keyPress(escapeKey, false), keyPress(escapeKey, true))
	in("Escape twice", func() bool {
		select {
		case <-p.Twice():
			return true
		default:
			return false
		}
	})
	t.Log("Windows called for a mouse, a key and Escape twice, and stopped calling at the end")
}
