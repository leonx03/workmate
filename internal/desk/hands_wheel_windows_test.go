package desk

import (
	"fmt"
	"os"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Only for the trial of this branch; it goes away before the pull request.
func TestTrialWheel(t *testing.T) {
	onlyThere(t)
	back, err := real()
	if err != nil {
		t.Fatal(err)
	}
	defer back()
	var d display
	d.find(t)
	d.size(t, 1920, 1080)
	d.scale(t, 0)
	var mu sync.Mutex
	var got []string
	total := 0
	var w windows.HWND
	knows := os.Getenv("KNOWS") == "1"
	on, err := serve(func() error {
		if !knows {
			setDPI.Call(^uintptr(0))
			defer setDPI.Call(^uintptr(3))
		}
		class, _ := windows.UTF16PtrFromString("LISTBOX")
		h, _, err := createWindow.Call(0, uintptr(unsafe.Pointer(class)), 0, 0x80000000|0x10000000|0x00200000|0x40, 120, 90, 500, 300, 0, 0, 0, 0)
		if h == 0 {
			return err
		}
		w = windows.HWND(h)
		return nil
	}, func(m *message) {
		if m.what == 0x20a || m.what == 0x20e || m.what == 0x24e {
			mu.Lock()
			total += int(int16(m.with >> 16))
			got = append(got, fmt.Sprintf("%x:%x/%x", m.window, m.what, uint32(m.with)))
			mu.Unlock()
		}
		translate.Call(uintptr(unsafe.Pointer(m)))
	}, func() { destroyWindow.Call(uintptr(w)) })
	if err != nil {
		t.Fatal(err)
	}
	defer on.stop()
	who, err := Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer who.Close()
	who.Marked(true)
	h, err := StartHands(t.Context(), who, func(Window) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	asks := func(what, a, b uintptr) uintptr { n, _, _ := sendMessage.Call(uintptr(w), what, a, b); return n }
	text := func(s string) { p, _ := windows.UTF16PtrFromString(s); asks(0x0c, 0, uintptr(unsafe.Pointer(p))) }
	own := look(w).Program
	text("x")
	for end := time.Now().Add(5 * time.Second); windows.GetForegroundWindow() != w; time.Sleep(5 * time.Millisecond) {
		Raise(own)
		if time.Now().After(end) {
			t.Fatal("not in front")
		}
	}
	for range 400 {
		p, _ := windows.UTF16PtrFromString("line")
		asks(0x180, 0, uintptr(unsafe.Pointer(p))) // LB_ADDSTRING
	}
	b := look(w).Bounds
	x, y := b.X+b.Width/2, b.Y+b.Height/2
	line := func() int { return int(asks(0x18e, 0, 0)) } // LB_GETTOPINDEX
	h.Look(t.Context(), b)
	if err := h.Do(t.Context(), Step{Do: Move, X: x, Y: y}); err != nil {
		t.Fatal(err)
	}
	ways := map[string]func(int) []input{
		"apart": func(n int) (l []input) {
			for range max(n, -n) {
				l = append(l, input{kind: wheels, turns: n / max(n, -n)})
			}
			return l
		},
		"at once": func(n int) []input { return []input{{kind: wheels, turns: n}} },
	}
	for name, way := range ways {
		bad, still, began := 0, 0, time.Now()
		runs := 0
		for i := 0; time.Since(began) < 25*time.Second; i++ {
			runs++
			by := []int{-3, 2, -5, 6}[i%4]
			asks(0x197, 100, 0) // LB_SETTOPINDEX
			mu.Lock()
			got, total = nil, 0
			mu.Unlock()
			if n, err := h.on.Send(way(by)); err != nil || n == 0 {
				t.Fatal(err)
			}
			at, ok := time.Now(), false
			for !ok && time.Since(at) < time.Second {
				mu.Lock()
				ok = total == by*notch
				mu.Unlock()
				time.Sleep(2 * time.Millisecond)
			}
			time.Sleep(20 * time.Millisecond)
			mu.Lock()
			s := fmt.Sprint(total, got)
			mu.Unlock()
			if line() != 100-3*by {
				still++
			}
			if !ok {
				bad++
			}
			if i < 4 || !ok && bad < 6 {
				t.Logf("%s %d: ok %v, wants %d, got %s, line 100 to %d", name, i, ok, by*notch, s, line())
			}
		}
		t.Logf("%s: %d of %d lost some, %d of %d are not where they should be", name, bad, runs, still, runs)
	}
}
