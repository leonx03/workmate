//go:build check

package check

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// TestAgentsTemporaryFolder lets the real Claude Code and the real Codex write temporary files in
// two sessions. Each file is in the folder of its own session.
func TestAgentsTemporaryFolder(t *testing.T) {
	temporary(t, func(*testing.T, *agent.Host) {})
}

// temporary does that with hosts that are made ready first.
func temporary(t *testing.T, ready func(*testing.T, *agent.Host)) {
	folder, ordinary := t.TempDir(), t.TempDir()
	if out, err := exec.Command("git", "init", "-q", folder).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	// A program that writes one, as any other does.
	source := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(source, []byte("package main\n\nimport \"os\"\n\nfunc main() {\n\tif os.WriteFile(os.TempDir()+\"/\"+os.Args[1], nil, 0o600) != nil {\n\t\tos.Exit(1)\n\t}\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", filepath.Join(folder, "writes.exe"), source).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	url := fakeModel(t, folder)
	for _, name := range map[bool][]string{true: {"TEMP", "TMP"}, false: {"TMPDIR"}}[runtime.GOOS == "windows"] {
		t.Setenv(name, ordinary)
	}
	for _, c := range []struct {
		account agent.Account
		model   string
	}{{ownModels(t, url), "own-model"}, {openAI(t, url), "gpt-6-sol"}} {
		t.Run(c.account.Kind, func(t *testing.T) {
			var mu sync.Mutex
			evs := map[string][]wire.Event{}
			h := &agent.Host{Emit: func(s string, ev wire.Event) { mu.Lock(); evs[s] = append(evs[s], ev); mu.Unlock() },
				Decide: func(string, agent.Action) string { return wire.Yes }}
			t.Cleanup(func() {
				h.Close()
				if runtime.GOOS == "windows" {
					time.Sleep(time.Second) // for the files to be let go
				}
			})
			ready(t, h)
			talks := map[string]string{}
			// turn gives a message to a session, and waits for its end.
			turn := func(session, own, text string) {
				t.Helper()
				mu.Lock()
				evs[session] = nil
				mu.Unlock()
				job := agent.Job{Session: session, Folder: folder, Account: c.account, Model: c.model, Conversation: talks[session]}
				if own != "" {
					job.Temp = func() string { return own }
				}
				if err := h.Send(job, text); err != nil {
					t.Fatal(err)
				}
				for end := time.Now().Add(60 * time.Second); ; time.Sleep(20 * time.Millisecond) {
					mu.Lock()
					seen := slices.Clone(evs[session])
					mu.Unlock()
					for _, ev := range seen {
						switch ev.Kind {
						case wire.Agent:
							talks[session] = ev.ID
						case wire.Result:
							if !ev.OK {
								t.Errorf("%q gave %s", text, ev.Text)
							}
						case wire.Stopped:
							t.Fatalf("%s stopped: %s", session, ev.Text)
						case wire.Done:
							if ev.Text != "" {
								t.Fatalf("%q ended with %s", text, ev.Text)
							}
							return
						}
					}
					if time.Now().After(end) {
						t.Fatalf("waited in vain for the end of %q: %+v", text, seen)
					}
				}
			}
			ends := func(session string) {
				t.Helper()
				h.Stop(session)
				for end := time.Now().Add(20 * time.Second); h.Has(session, c.account.ID); time.Sleep(20 * time.Millisecond) {
					if time.Now().After(end) {
						t.Fatal("the agent does not end")
					}
				}
			}
			dirs := map[string]string{"one": filepath.Join(t.TempDir(), "of-one"), "two": filepath.Join(t.TempDir(), "of-two")}
			for session, own := range dirs {
				if err := os.Mkdir(own, 0o700); err != nil {
					t.Fatal(err)
				}
				turn(session, own, "run: ./writes.exe "+session+".txt")
			}
			for session, own := range dirs {
				if _, err := os.Stat(filepath.Join(own, session+".txt")); err != nil {
					t.Errorf("a temporary file of session %s is not in its folder: %v", session, err)
				}
				if c.account.Kind == wire.Own { // what it keeps there itself
					if got, _ := filepath.Glob(filepath.Join(own, "claude*")); len(got) != 1 {
						t.Errorf("Claude Code itself has %q there", got)
					}
				}
			}
			if left, _ := filepath.Glob(filepath.Join(ordinary, "*.txt")); len(left) > 0 {
				t.Errorf("in the ordinary folder is %q", left)
			}
			if left, _ := filepath.Glob(filepath.Join(ordinary, "claude*")); c.account.Kind == wire.Own && len(left) > 0 {
				t.Errorf("Claude Code keeps %q in the ordinary folder", left)
			}

			// A conversation from before this was there, that goes on with a folder of its own.
			old := filepath.Join(t.TempDir(), "of-old")
			if err := os.Mkdir(old, 0o700); err != nil {
				t.Fatal(err)
			}
			turn("old", "", "say something")
			ends("old")
			turn("old", old, "run: ./writes.exe old.txt")
			if _, err := os.Stat(filepath.Join(old, "old.txt")); err != nil {
				t.Error(err)
			}
			if b, _ := os.ReadDir(ordinary); c.account.Kind == wire.OpenAI && slices.ContainsFunc(b, func(x os.DirEntry) bool { return strings.HasSuffix(x.Name(), ".txt") }) {
				t.Errorf("in the ordinary folder is %v", b)
			}
		})
	}
}
