package desk

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func soon(t *testing.T, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !is(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not in time: " + what)
		}
	}
}

func quits(id uint32) { postThread.Call(uintptr(id), onQuit, 0, 0) }

// TestAQuitThatStaysBehind: a thread can get a word to stop that it does not read any more. No
// later one may stop by that. Go gives a thread that is free to the next who asks.
func TestAQuitThatStaysBehind(t *testing.T) {
	none := func() error { return nil }
	for i := range 20 {
		x, err := serve(none, func(*message) {}, func() { quits(windows.GetCurrentThreadId()) })
		if err != nil {
			t.Fatal(err)
		}
		x.stop()
		var heard, over atomic.Bool
		y, err := serve(none, func(m *message) {
			if m.what == onWord {
				heard.Store(true)
			}
		}, func() { over.Store(true) })
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
		if over.Load() {
			t.Fatalf("number %d stopped by itself", i)
		}
		postThread.Call(uintptr(y.id), onWord, 0, 0)
		soon(t, "it hears a word", heard.Load)
		y.stop()
	}
}

// madeEars listens to nothing, and keeps on which thread it does.
type madeEars struct {
	fails atomic.Bool
	on    atomic.Uint32 // 0 if it does not
	times atomic.Int32
}

func (m *madeEars) begin() error {
	if m.fails.Load() {
		return errors.New("Windows does not want it")
	}
	m.on.Store(windows.GetCurrentThreadId())
	m.times.Add(1)
	return nil
}
func (m *madeEars) hears() bool { return m.on.Load() != 0 }
func (m *madeEars) end()        { m.on.Store(0) }

// TestAListenerThatEndsByItself: as long as nobody listens there is a person, and it begins again
// until that works or the task is over.
func TestAListenerThatEndsByItself(t *testing.T) {
	m := &madeEars{}
	silent := func(p *Person) bool {
		p.mu.Lock()
		is, at := p.silent, time.Now()
		p.mu.Unlock()
		if is && m.fails.Load() && p.Last().Before(at) {
			t.Error("nobody can tell, and that is no person")
		}
		return is
	}
	threads := func() (n int) { listening.Range(func(any, any) bool { n++; return true }); return n }
	p, err := listen(m)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if silent(p) || m.times.Load() != 1 {
		t.Fatalf("it listened %d times, and nobody can tell: %v", m.times.Load(), silent(p))
	}
	for i := range int32(3) {
		m.fails.Store(true)
		quits(m.on.Load())
		soon(t, "there is a person while nobody listens", func() bool { return silent(p) })
		time.Sleep(3 * looksEvery)
		if !silent(p) || threads() != 0 {
			t.Errorf("%d threads listen, and nobody can tell: %v", threads(), silent(p))
		}
		m.fails.Store(false)
		soon(t, "it listens again", func() bool { return !silent(p) })
		if n := m.times.Load(); n != i+2 || threads() != 1 {
			t.Errorf("it listened %d times, on %d threads", n, threads())
		}
	}
	m.fails.Store(true)
	quits(m.on.Load())
	soon(t, "nobody listens", func() bool { return silent(p) })
	m.fails.Store(false)
	p.Close()
	time.Sleep(3 * looksEvery)
	if m.on.Load() != 0 || threads() != 0 {
		t.Errorf("after the end it listens again, on %d threads", threads())
	}
}

// TestTheSignHasRoomForItsText measures only, and shows nothing.
func TestTheSignHasRoomForItsText(t *testing.T) {
	const long = "Workmate waits for your click on the card of DeskDive. Press Escape twice to stop."
	for _, dpi := range []uintptr{96, 120, 144, 192} {
		font := signLetters(dpi)
		defer deleteObject.Call(font)
		text := textWidth(long, font)
		if text <= signWide*dpi/96 {
			t.Errorf("at %d the text is %d wide, so this proves nothing", dpi, text)
		}
		if wide := signWidth(long, font, dpi, 5000); wide < text+2 {
			t.Errorf("at %d the text is %d wide, and the sign %d", dpi, text, wide)
		}
		if wide := signWidth("Short.", font, dpi, 5000); wide != signWide*dpi/96 {
			t.Errorf("at %d a short text has %d", dpi, wide)
		}
		if wide := signWidth(long, font, dpi, 500); wide != 500 {
			t.Errorf("at %d it is %d wide on a screen of 500", dpi, wide)
		}
	}
}
