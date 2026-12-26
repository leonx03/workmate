package box

import (
	"context"
	"errors"
	"fmt"
	"os"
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
