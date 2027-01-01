package store

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// holdsLock makes this test program one that has a folder until it is killed.
const holdsLock = "WORKMATE_TEST_HOLDS_LOCK"

func TestMain(m *testing.M) {
	if dir := os.Getenv(holdsLock); dir != "" {
		if _, err := Lock(dir); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		fmt.Println("has it")
		time.Sleep(time.Minute)
		return
	}
	os.Exit(m.Run())
}

func TestOneHasTheFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")
	unlock, err := Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(dir); !errors.Is(err, ErrTaken) {
		t.Errorf("a second one in this program: %v", err)
	}
	unlock()
	unlock() // twice does no harm
	again, err := Lock(dir)
	if err != nil {
		t.Fatalf("after the first let go: %v", err)
	}
	again()
}

func TestOneHasTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "some.lock")
	if _, err := LockFile(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a file that is not there: %v", err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		free, err := LockFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := LockFile(path); !errors.Is(err, ErrTaken) {
			t.Errorf("a second one: %v", err)
		}
		free()
	}
}

// A crash leaves nothing behind that a person has to clean up.
func TestAKilledProgramLetsGo(t *testing.T) {
	dir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(self)
	c.Env = append(os.Environ(), holdsLock+"="+dir)
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer c.Process.Kill()
	if line, _ := bufio.NewReader(out).ReadString('\n'); strings.TrimSpace(line) != "has it" {
		t.Fatalf("the other program says %q", line)
	}
	if _, err := Lock(dir); !errors.Is(err, ErrTaken) {
		t.Errorf("while another program has it: %v", err)
	}
	c.Process.Kill()
	c.Wait()
	unlock, err := Lock(dir)
	if err != nil {
		t.Fatalf("after a hard end of that program: %v", err)
	}
	unlock()
}

// On Unix a program that starts another one shares its handles with that for a moment. A
// server that closed just then has to let go all the same, or the next one cannot start.
func TestLettingGoWhileAProgramStarts(t *testing.T) {
	was := lockFile
	defer func() { lockFile = was }()
	lockFile = func(f *os.File) error {
		twin(t, f)
		return was(f)
	}
	dir := t.TempDir()
	unlock, err := Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(dir); !errors.Is(err, ErrTaken) {
		t.Errorf("before it lets go: %v", err)
	}
	unlock()
	again, err := Lock(dir)
	if err != nil {
		t.Fatalf("after it let go: %v", err)
	}
	again()

	path := filepath.Join(dir, "some.lock")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if unlock, err = LockFile(path); err != nil {
			t.Fatalf("one file: %v", err)
		}
		unlock()
	}
}

func TestADiskWithoutLocks(t *testing.T) {
	was := lockFile
	defer func() { lockFile = was }()
	lockFile = func(*os.File) error { return syscall.ENOTSUP }
	var said bytes.Buffer
	log.SetOutput(&said)
	defer log.SetOutput(os.Stderr)
	unlock, err := Lock(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if n := strings.Count(said.String(), "\n"); n != 1 || !strings.Contains(said.String(), "no locks") {
		t.Errorf("%d lines: %q", n, &said)
	}
}

func TestFull(t *testing.T) {
	at := func(err error) error { return fmt.Errorf("x: %w", &os.PathError{Op: "write", Path: "x", Err: err}) }
	windows := runtime.GOOS == "windows"
	for err, want := range map[error]bool{syscall.ENOSPC: true, syscall.Errno(112): windows, syscall.Errno(39): windows, syscall.EACCES: false} {
		if Full(at(err)) != want {
			t.Errorf("%v: want %v", err, want)
		}
	}
	if Full(nil) {
		t.Error("nothing went wrong")
	}
}

func TestADiskThatCanOnlyBeReadOrFails(t *testing.T) {
	at := func(err error) error { return fmt.Errorf("x: %w", &os.PathError{Op: "write", Path: "x", Err: err}) }
	windows := runtime.GOOS == "windows"
	for _, x := range []struct {
		err             error
		readOnly, fails bool
	}{
		{syscall.EROFS, true, false}, {syscall.Errno(19), windows, false}, // elsewhere 19 is ENODEV
		{syscall.EIO, false, true}, {syscall.Errno(23), false, windows}, {syscall.Errno(1117), false, windows}, // elsewhere 23 is ENFILE
		{syscall.ENOSPC, false, false}, {syscall.EACCES, false, false}, {syscall.EPERM, false, false}, {os.ErrNotExist, false, false},
	} {
		if err := at(x.err); ReadOnly(err) != x.readOnly || Fails(err) != x.fails {
			t.Errorf("%v: can only be read %v, fails %v", x.err, ReadOnly(err), Fails(err))
		}
	}
	if ReadOnly(nil) || Fails(nil) {
		t.Error("nothing went wrong")
	}
}
