package agent

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// triesIn makes this program play an agent, which tries there what a command can.
const triesIn = "WORKMATE_TEST_TRIES"

// silent is behind the name of a file beside this program, if it has to say nothing for a
// while when it is started as the holder.
const silent = ".silent"

// asAgent does what a process of these tests has to do; TestMain calls it.
func asAgent() {
	if how := os.Getenv(isLookedAt); how != "" {
		lookedAt(how)
		os.Exit(0)
	}
	if len(os.Args) > 2 && os.Args[1] == "look" {
		os.Exit(looks(os.Args[2], os.Args[3:]))
	}
	if dir := os.Getenv(triesIn); dir != "" {
		for name, how := range ways {
			c := exec.Command(thisProgram(), append([]string{"look", filepath.Join(dir, name)}, how...)...)
			if name != "as it is" {
				c.Env = bare()
			}
			c.Run()
		}
		time.Sleep(time.Minute) // the host ends it before
		os.Exit(0)
	}
	if len(os.Args) == 3 && strings.HasPrefix(os.Args[2], `Local\`) { // as the program that holds agents, which this is not
		if _, err := os.Stat(os.Args[0] + silent); err == nil {
			time.Sleep(15 * time.Second)
		}
		os.Exit(1)
	}
}

// ways are how a command can start a program: with the environment of the agent,
// without it, by another program without it, and by one that is gone when it looks.
var ways = map[string][]string{"as it is": nil, "cleared": nil, "deeper": {"through"}, "cut loose": {"leave"}}

func bare() []string {
	return slices.DeleteFunc(os.Environ(), func(e string) bool { return strings.HasPrefix(strings.ToUpper(e), "WORKMATE_") })
}

// looks writes down whether a session started this program.
func looks(file string, how []string) int {
	c := exec.Command(thisProgram(), "look", file)
	c.Env = bare()
	switch {
	case slices.Contains(how, "through"):
		if c.Run() != nil {
			return 1
		}
	case slices.Contains(how, "leave"):
		c.Args = append(c.Args, "late")
		if c.Start() != nil {
			return 1
		}
	default:
		if slices.Contains(how, "late") {
			time.Sleep(500 * time.Millisecond)
		}
		if os.WriteFile(file+".part", fmt.Append(nil, InSession()), 0o600) != nil || os.Rename(file+".part", file) != nil {
			return 1
		}
	}
	return 0
}

func found(t *testing.T, file string) string {
	t.Helper()
	for range 400 {
		if b, err := os.ReadFile(file); err == nil {
			return string(b)
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s: it never looked", filepath.Base(file))
	return ""
}

// Whatever kind of agent the app starts, a program can tell that a session started
// it, also without the environment of the agent.
func TestASessionCanBeTold(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{wire.Claude, wire.OpenAI, wire.Own} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			h := &Host{Claude: self, Codex: self, Mark: "test", Env: []string{triesIn + "=" + dir}, Emit: func(string, wire.Event) {}}
			t.Cleanup(h.Close)
			go h.Send(Job{Session: "s", Message: "m", Folder: dir, Model: "x", Account: Account{ID: "a", Kind: kind, Dir: dir, URL: "http://127.0.0.1:1"}}, "hello")
			for name := range ways {
				if name == "cut loose" && runtime.GOOS != "windows" {
					found(t, filepath.Join(dir, name)) // nothing leads to the agent any more; the plan says so
				} else if got := found(t, filepath.Join(dir, name)); got != "true" {
					t.Errorf("%s: %s", name, got)
				}
			}
		})
	}
}

// What the app starts for a person is not in a session, also beside agents.
func TestAPersonIsNoSession(t *testing.T) {
	if InSession() {
		t.Skip("a session runs this test")
	}
	file := filepath.Join(t.TempDir(), "x")
	if out, err := exec.Command(thisProgram(), "look", file).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if got := found(t, file); got != "false" {
		t.Error(got)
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
