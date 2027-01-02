package box

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Under the name docker or wsl the test program is that one. It notes each call,
// and hangs at what the file "hangs" beside it says.
func TestMain(m *testing.M) {
	name, here := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe"), filepath.Dir(os.Args[0])
	if name != "docker" && name != "wsl" {
		os.Exit(m.Run())
	}
	call := name + " " + strings.Join(os.Args[1:], " ")
	if f, err := os.OpenFile(filepath.Join(here, "calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintln(f, call)
		f.Close()
	}
	if hangs, _ := os.ReadFile(filepath.Join(here, "hangs")); strings.HasPrefix(call, string(hangs)) {
		time.Sleep(15 * time.Second)
	}
	if !strings.HasPrefix(call, "docker version") {
		os.Exit(1)
	}
	if _, err := os.Stat(filepath.Join(here, "off")); err == nil {
		os.Exit(1)
	}
	fmt.Println("linux")
}

// A Docker or WSL that hangs counts as one that is not there, so nobody waits
// for it for ever.
func TestWhoHangsIsNotWaitedFor(t *testing.T) {
	was := answerTime
	answerTime = 2 * time.Second
	defer func() { answerTime = was }()
	for hangs, off := range map[string]bool{"docker image inspect": false, "docker version": false, "wsl --list": true} {
		t.Run(hangs, func(t *testing.T) {
			if runtime.GOOS != "windows" && strings.HasPrefix(hangs, "wsl") {
				t.Skip("only Windows has WSL")
			}
			here := t.TempDir()
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			program, err := os.ReadFile(self)
			if err != nil {
				t.Fatal(err)
			}
			files := map[string][]byte{"hangs": []byte(hangs)}
			if off {
				files["off"] = nil
			}
			for _, name := range []string{"docker", "wsl"} {
				if runtime.GOOS == "windows" {
					name += ".exe"
				}
				files[name] = program
			}
			for name, data := range files {
				if err := os.WriteFile(filepath.Join(here, name), data, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", here) // and nothing of this computer
			began := time.Now()
			err = (&Engine{}).Prepare(context.Background(), func() { t.Error("it begins to make the image") })
			if !errors.Is(err, ErrNone) {
				t.Errorf("it says: %v", err)
			}
			if took := time.Since(began); took > 12*time.Second {
				t.Errorf("it took %s", took)
			}
			if calls, _ := os.ReadFile(filepath.Join(here, "calls")); !strings.Contains(string(calls), hangs) {
				t.Errorf("it did not come to that:\n%s", calls)
			}
		})
	}
}

// The program that updates needs to know how a command ended, and whether it began at all.
func TestOneCommandOfDocker(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	here := t.TempDir()
	name := "docker"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(here, name), program, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", here)
	e := &Engine{}
	var out strings.Builder
	if code, err := e.Docker(t.Context(), nil, &out, "version"); code != 0 || err != nil || out.String() != "linux\n" {
		t.Errorf("%d %v %q", code, err, &out)
	}
	if code, err := e.Docker(t.Context(), nil, nil, "load"); code != 1 || err == nil {
		t.Errorf("%d %v", code, err)
	}
	t.Setenv("PATH", t.TempDir())
	if code, err := (&Engine{}).Docker(t.Context(), nil, nil, "version"); code != -1 || !errors.Is(err, ErrNone) {
		t.Errorf("%d %v", code, err)
	}
}

// However much a command says as its error, only the end is kept, because more never shows.
func TestOnlyTheEndOfAProblemIsKept(t *testing.T) {
	const floods = "WORKMATE_TEST_FLOODS"
	if os.Getenv(floods) != "" {
		for range 50 {
			os.Stderr.WriteString(strings.Repeat("0123456789abcde\n", 1<<16))
		}
		os.Stderr.WriteString("this is why\n\n")
		os.Exit(3)
	}
	c := exec.Command(thisProgram(), "-test.run=^TestOnlyTheEndOfAProblemIsKept$")
	c.Env = append(os.Environ(), floods+"=1")
	var from, to runtime.MemStats
	runtime.ReadMemStats(&from)
	_, err := run(c, nil)
	runtime.ReadMemStats(&to)
	if used := (to.TotalAlloc - from.TotalAlloc) >> 20; used > 5 {
		t.Errorf("50 MB of errors took %d MB", used)
	}
	bad := (*exec.ExitError)(nil)
	if !errors.As(err, &bad) || bad.ExitCode() != 3 || !strings.HasPrefix(err.Error(), "… ") || !strings.HasSuffix(err.Error(), "abcde\nthis is why (exit status 3)") || len(err.Error()) != len("… ")+1500+len(" (exit status 3)") {
		t.Errorf("it says %d characters: %.80q", len(err.Error()), err)
	}
}

// thisProgram is its full path. os.Args[0] is only what somebody typed.
func thisProgram() string {
	path, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return path
}
