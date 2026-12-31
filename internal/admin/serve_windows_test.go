package admin

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The tests have no rights of an administrator, so their own user takes that place.
func TestMain(m *testing.M) {
	me, err := mySID()
	if err != nil {
		panic(err)
	}
	full = me
	os.Exit(m.Run())
}

var names atomic.Int64 // the clock is too coarse for tests that begin together

// begin runs a helper in this process, without the rights of an administrator.
func begin(t *testing.T, change func(*server)) (caller, *server, chan error) {
	t.Helper()
	me, err := mySID()
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pub, key, _ := ed25519.GenerateKey(nil)
	s := &server{conf: conf{Version: Version, User: me, App: exe, Key: pub}, pipe: fmt.Sprintf(`\\.\pipe\workmate-admin-test-%d-%d`, os.Getpid(), names.Add(1)),
		log: filepath.Join(t.TempDir(), logged), wait: time.Minute} // PowerShell can need long to start, and some tests ask without a hold
	if change != nil {
		change(s)
	}
	over := make(chan error, 1)
	go func() { over <- s.serve() }()
	t.Cleanup(func() {
		s.mu.Lock()
		s.wait = 0
		s.mu.Unlock()
		<-over
	})
	// Or a caller could be refused only because there is no pipe yet.
	name, _ := windows.UTF16PtrFromString(s.pipe)
	until(t, "the pipe is there", func() bool {
		ok, _, _ := kernel32.NewProc("WaitNamedPipeW").Call(uintptr(unsafe.Pointer(name)), 100)
		return ok != 0
	})
	return caller{s.pipe, exe, key}, s, over
}

func held(t *testing.T, c caller) *Held {
	t.Helper()
	h, err := c.hold(t.Context(), func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestACommandRuns(t *testing.T) {
	t.Parallel()
	c, s, _ := begin(t, nil)
	h := held(t, c)
	defer h.Close()
	dir := t.TempDir()
	text, err := h.Run(t.Context(), Task{"s1", "(Get-Location).Path; 'é'", dir})
	if err != nil || !strings.Contains(text, filepath.Base(dir)) || !strings.Contains(text, "é") {
		t.Fatalf("%q, %v", text, err)
	}
	if _, err = h.Run(t.Context(), Task{"s1", "exit 3", dir}); err == nil {
		t.Error("a command that fails does not say so")
	}
	if _, err = h.Run(t.Context(), Task{"s1", "echo x", `C:\there is no such folder`}); err == nil {
		t.Error("it runs without its folder")
	}
	text, err = h.Run(t.Context(), Task{"s1", "'begin'; 'x' * 100000; 'the end'", dir})
	if err != nil || len(text) > Output+100 || !strings.Contains(text, "the end") || strings.Contains(text, "begin\r") {
		t.Errorf("%d bytes, %v", len(text), err)
	}
	list, err := readLog(s.log, 10)
	if err != nil || len(list) != 4 || list[0].Running || list[2].Problem == "" || list[3].Command != "(Get-Location).Path; 'é'" || list[3].Session != "s1" {
		t.Errorf("log: %+v, %v", list, err)
	}
}

// What a command started ends when the app stops it, and when the app is gone.
func TestStoppingEndsAllOfIt(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"cancel", "gone"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			c, _, _ := begin(t, nil)
			h := held(t, c)
			defer h.Close()
			dir := t.TempDir()
			mark := filepath.Join(dir, "child")
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			end, said := make(chan error, 1), ""
			go func() {
				text, err := h.Run(ctx, Task{"s1", "Start-Process -WindowStyle Hidden powershell.exe -ArgumentList '-NoProfile','-Command','while(1){[IO.File]::WriteAllText(''" + mark + "'',(Get-Date).Ticks);Start-Sleep -Milliseconds 100}'; Start-Sleep 600", dir})
				said = text
				end <- err
			}()
			until(t, "the child began", func() bool {
				select {
				case err := <-end:
					t.Fatalf("the command ended before its child began: %v, %q", err, said)
				default:
				}
				_, err := os.Stat(mark)
				return err == nil
			})
			if how == "cancel" {
				stop()
			} else {
				h.Close()
			}
			select {
			case err := <-end:
				if err == nil {
					t.Error("a command that was stopped went well")
				}
			case <-time.After(30 * time.Second):
				t.Fatal("it is not stopped")
			}
			// It writes ten times a second. What it wrote last can be cut off in the middle.
			until(t, "the child ended", func() bool {
				was, err := os.Stat(mark)
				time.Sleep(1500 * time.Millisecond)
				now, err2 := os.Stat(mark)
				return err == nil && err2 == nil && was.ModTime().Equal(now.ModTime())
			})
		})
	}
}

// A stop can come before the command took its first step.
func TestAStopAtTheStart(t *testing.T) {
	t.Parallel()
	for i := range 20 {
		ctx, stop := context.WithCancel(t.Context())
		go func() { time.Sleep(time.Duration(i) * time.Millisecond); stop() }()
		began := time.Now()
		if _, err := carry(ctx, Task{"s1", "Start-Sleep 60", t.TempDir()}); err == nil {
			t.Error("it went well")
		} else if took := time.Since(began); took > 2500*time.Millisecond {
			t.Errorf("stopped after %d ms, it ran for %v", i, took)
		}
	}
}

// until waits long: the first PowerShell of a computer alone can need more than 10 seconds to
// start, and here one starts another.
func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("not: " + what)
}

func TestOnlyWorkmateMayAsk(t *testing.T) {
	t.Parallel()
	try := func(t *testing.T, c caller) error {
		ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)
		defer stop()
		defer func() {
			if ctx.Err() != nil {
				t.Error("it took too long, which is no answer")
			}
		}()
		l, err := c.ask(ctx, body{Run: &Task{"s1", "echo in", t.TempDir()}})
		if err != nil {
			return err
		}
		defer windows.CloseHandle(l.h)
		var a answer
		if err := l.get(ctx, &a); err != nil {
			return err
		}
		if a.Problem != "" {
			return errors.New(a.Problem)
		}
		return nil
	}
	t.Run("the right one", func(t *testing.T) {
		t.Parallel()
		c, _, _ := begin(t, nil)
		if err := try(t, c); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("another key", func(t *testing.T) {
		t.Parallel()
		c, s, _ := begin(t, nil)
		_, c.key, _ = ed25519.GenerateKey(nil)
		if try(t, c) == nil {
			t.Error("it runs")
		}
		if list, _ := readLog(s.log, 9); len(list) > 0 {
			t.Error("something ran")
		}
	})
	t.Run("another program", func(t *testing.T) {
		t.Parallel()
		c, _, _ := begin(t, func(s *server) { s.App = `C:\Windows\System32\cmd.exe` })
		if try(t, c) == nil {
			t.Error("it runs")
		}
	})
	t.Run("an answer of another program", func(t *testing.T) {
		t.Parallel()
		c, _, _ := begin(t, nil)
		c.file = `C:\Program Files\Workmate Admin\workmate-admin.exe`
		if try(t, c) == nil {
			t.Error("it asks a program that is not the helper")
		}
	})
	t.Run("a sign for another time", func(t *testing.T) {
		t.Parallel()
		c, _, _ := begin(t, nil)
		name, _ := windows.UTF16PtrFromString(c.pipe)
		var old *ask
		for i := range 2 {
			var h windows.Handle
			until(t, "the pipe is there", func() (ok bool) {
				var err error
				h, err = windows.CreateFile(name, mayUse, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
				return err == nil
			})
			l := line{h}
			var hi hello
			if err := l.get(t.Context(), &hi); err != nil {
				t.Fatal(err)
			}
			if old == nil {
				b := []byte(`{"run":{"session":"s","command":"echo in","dir":"C:\\"}}`)
				old = &ask{b, ed25519.Sign(c.key, signed(hi.Nonce, b))}
			}
			l.put(old)
			ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)
			err := l.get(ctx, &answer{})
			stop()
			windows.CloseHandle(h)
			if (err == nil) != (i == 0) || errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("time %d: %v", i+1, err)
			}
		}
	})
	t.Run("a second pipe with its name", func(t *testing.T) {
		t.Parallel()
		c, _, _ := begin(t, nil)
		if err := try(t, c); err != nil {
			t.Fatal(err)
		}
		if err := (&server{conf: conf{User: "BU"}, pipe: c.pipe}).serve(); err == nil {
			t.Error("two helpers have one name")
		}
	})
}

func TestItEndsWhenNobodyHoldsIt(t *testing.T) {
	t.Parallel()
	c, _, over := begin(t, nil)
	h, two := held(t, c), held(t, c)
	h.Close()
	select {
	case <-over:
		t.Fatal("it ends while somebody holds it")
	case <-time.After(700 * time.Millisecond):
	}
	two.Close()
	select {
	case err := <-over:
		over <- err
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("it stays")
	}
}

func TestNothingRunsWithoutALog(t *testing.T) {
	t.Parallel()
	c, _, _ := begin(t, func(s *server) { s.log = filepath.Join(s.log, "no", "such") })
	h := held(t, c)
	defer h.Close()
	dir := t.TempDir()
	if _, err := h.Run(t.Context(), Task{"s1", "New-Item ran", dir}); err == nil {
		t.Error("it says that it ran")
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); err == nil {
		t.Error("it ran")
	}
}

// Whoever comes and goes at once does not end the helper.
func TestComingAndGoing(t *testing.T) {
	t.Parallel()
	c, _, _ := begin(t, nil)
	h := held(t, c)
	defer h.Close()
	name, _ := windows.UTF16PtrFromString(c.pipe)
	for range 300 {
		if p, err := windows.CreateFile(name, mayUse, 0, nil, windows.OPEN_EXISTING, 0, 0); err == nil {
			windows.CloseHandle(p)
		}
	}
	if _, err := h.Run(t.Context(), Task{"s1", "echo x", t.TempDir()}); err != nil {
		t.Error(err)
	}
}
