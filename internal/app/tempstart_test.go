package app

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// tempStart is an app with agents that tell which temporary folder they have.
type tempStart struct {
	*memoryTest
	temp string // the ordinary one
}

func newTempStart(t *testing.T) *tempStart {
	temp := newTemp(t) // and never that of the computer
	setTemp(t, temp)
	t.Setenv("CLAUDE_CODE_TMPDIR", "")
	return &tempStart{newMemoryTest(t, 64<<30), temp}
}

func (x *tempStart) at(session string) string { return filepath.Join(x.temp, tempsName(), session) }

// has asks the agent of a session which temporary folder it has, and ends it. The agent looks itself.
func (x *tempStart) has(session string) (dir, claude string) {
	x.t.Helper()
	before, _ := x.count(session, wire.Done)
	x.say(x.t.Context(), session, "which temp")
	x.until("it answers", func() bool { n, _ := x.count(session, wire.Done); return n > before })
	_, last := x.count(session, wire.Text)
	dir, claude, _ = strings.Cut(strings.TrimPrefix(last, "temp "), "|")
	x.opt.Agent.Stop(session)
	x.until("it is gone", func() bool { return !x.opt.Agent.Has(session, "default") })
	return dir, claude
}

func (x *tempStart) logged() string {
	b, _ := os.ReadFile(x.journal.path)
	return string(b)
}

const startsOrdinary = "starts with the ordinary temporary folder"

// Each session has a folder of its own, at each start the same, also if something took it away meanwhile.
func TestAgentsStartWithTheirTemporaryFolder(t *testing.T) {
	x := newTempStart(t)
	a, b := store.NewID(), store.NewID()
	for _, session := range []string{a, b, a} {
		if dir, claude := x.has(session); dir != x.at(session) || claude != x.at(session) {
			t.Errorf("it has %q and %q, want %q", dir, claude, x.at(session))
		}
	}
	// As a tool of the system does while the agent rests.
	if err := os.RemoveAll(filepath.Join(x.temp, tempsName())); err != nil {
		t.Fatal(err)
	}
	if dir, _ := x.has(a); dir != x.at(a) || !there(x.at(a)) || there(x.at(b)) {
		t.Errorf("after that it has %q", dir)
	}
	if strings.Contains(x.logged(), startsOrdinary) {
		t.Errorf("the log says: %s", x.logged())
	}
}

// If it cannot be made, the agent starts all the same, and the log says so.
func TestAgentsStartWithoutTheirTemporaryFolder(t *testing.T) {
	x := newTempStart(t)
	write(t, "in its place", x.temp, tempsName())
	session := store.NewID()
	if dir, claude := x.has(session); dir != x.temp || claude != "" {
		t.Errorf("it has %q and %q", dir, claude)
	}
	if got := x.logged(); strings.Count(got, startsOrdinary) != 1 || !strings.Contains(got, session) {
		t.Errorf("the log says: %s", got)
	}
}

// A disk that does not answer holds an agent up for a moment, and the next ones not at all.
func TestASlowTemporaryFolder(t *testing.T) {
	x := newTempStart(t)
	was := longMake
	longMake = 200 * time.Millisecond
	t.Cleanup(func() { longMake = was })
	goes := make(chan struct{})
	x.temps.step = func(what, _ string) {
		if what == "make" {
			<-goes
		}
	}
	first, second := store.NewID(), store.NewID()
	if dir, _ := x.has(first); dir != x.temp {
		t.Errorf("the first has %q", dir)
	}
	longMake = time.Minute // so that the test would see it wait
	if dir, _ := x.has(second); dir != x.temp {
		t.Errorf("the second has %q", dir)
	}
	if got := strings.Count(x.logged(), startsOrdinary); got != 2 {
		t.Errorf("the log says it %d times", got)
	}
	close(goes)
	x.until("the disk answers", func() bool { return x.temps.late.Load() == 0 })
	if dir, _ := x.has(first); dir != x.at(first) {
		t.Errorf("once it does, the first has %q", dir)
	}
}

// An agent hears once whose folder it is: at the start of its conversation, or with a message if that
// is from before. It hears it of no folder that it does not have.
func TestAnAgentHearsOfItsTemporaryFolder(t *testing.T) {
	const line = "The folder for temporary files "
	for _, kind := range []string{wire.Claude, wire.OpenAI} {
		t.Run(kind, func(t *testing.T) {
			temp := newTemp(t)
			setTemp(t, temp)
			n := newNoted(t, kind)
			n.name = store.NewID()
			next := func() { // another agent goes on with the conversation
				n.a.opt.Agent.Stop(n.name)
				eventually(t, "it is gone", func() bool { return !n.a.opt.Agent.Has(n.name, "c") })
			}
			begins := func(want int) {
				t.Helper()
				if list := n.briefs(); strings.Count(list[len(list)-1], line) != want {
					t.Errorf("it begins with %q", list[len(list)-1])
				}
			}
			// with checks that a message brings the line, after this sign, and no other news.
			with := func(text, sign string) {
				t.Helper()
				if got := n.message(text); strings.Count(got, line) != 1 || !strings.Contains(got, "\n"+sign+" "+tempNote(filepath.Join(temp, tempsName(), n.name))) || strings.Contains(got, "be kind") {
					t.Errorf("%s came with %q", text, got)
				}
			}
			write(t, "in its place", temp, tempsName())
			n.says("a (ends)")
			begins(0)
			next()
			if err := os.Remove(filepath.Join(temp, tempsName())); err != nil {
				t.Fatal(err)
			}
			n.says("b (ends)")
			with("b", "+")
			n.says("c (ends)")
			n.got("c", noNews)
			n.summary() // took it away
			n.says("d (ends)")
			with("d", "+")
			next()
			n.says("e (ends)")
			n.got("e", noNews)

			next()
			n.name, n.talk = store.NewID(), "" // one that begins with it
			n.says("f (ends)")
			n.got("f", noNews)
			begins(1)
			n.summary()
			n.says("g (ends)")
			n.got("g", noNews)
			next()
			if err := os.RemoveAll(filepath.Join(temp, tempsName())); err != nil {
				t.Fatal(err)
			}
			write(t, "in its place", temp, tempsName())
			n.says("h (ends)")
			with("h", "-")
		})
	}
}

// Only a session directly on the computer gets one. The app itself keeps the ordinary one, and so
// do all that it starts without a session.
func TestTheAppKeepsTheOrdinaryTemporaryFolder(t *testing.T) {
	x := newTempStart(t)
	x.has(store.NewID())
	if os.TempDir() != x.temp && !strings.EqualFold(filepath.Clean(os.TempDir()), x.temp) {
		t.Errorf("the app has %q", os.TempDir())
	}
	command := `printf %s "$TMPDIR"`
	if runtime.GOOS == "windows" {
		command = "$env:TEMP"
	}
	// As a session has it run on another computer.
	if out, err := shell(t.Context(), command).Output(); err != nil || strings.TrimSpace(string(out)) != x.temp {
		t.Errorf("a command for another computer has %q, %v", out, err)
	}
}

// Until the rules know the folder of a session, nothing goes on by itself that asked before: its names
// say nothing, and the folders of other sessions are of those.
func TestTheRulesAndTheTemporaryFolderOfASession(t *testing.T) {
	x := newClearing(t)
	temp, all := slash(os.TempDir()), slash(os.TempDir(), tempsName())
	other := "0a1b2c3d-1111-4222-8333-0123456789ac"
	x.file(all, "s", "try", "x")
	x.file(all, "s", "claude-1000", "x-work", talk, "scratchpad", "x")
	x.file(all, "s", "claude-1000", "x-work", other, "scratchpad", "x")
	x.file(all, "another", "try", "x")
	x.file(temp, "try", "x")
	does := func(own, command string, power bool) string {
		return x.decide("s", agent.Action{What: wire.Run, Command: command, Now: x.copy, Power: power, Conversation: talk, Temp: own})
	}
	for _, own := range []string{"", filepath.FromSlash(all + "/s")} {
		for command, want := range map[string]string{
			"rm -rf " + all + "/s/try": wire.Yes, "rm -rf " + all + "/s/claude-1000/x-work/" + talk + "/scratchpad": wire.Yes,
			"rm -rf " + all + "/s/claude-1000/x-work/" + other: wire.Asks, "rm -rf " + all + "/s/claude-1000": wire.Asks,
			"rm -rf " + all + "/another": wire.Asks, "rm -rf " + all + "/another/try": wire.Asks, "rm -rf " + all + "/another/*": wire.Asks, "rm -rf " + all + "/not-there/x": wire.Asks,
			"rm -rf " + all: wire.Asks, "rm -rf " + all + "/*": wire.Asks, "rm -rf " + all + "/s": wire.Asks, "rm -rf " + temp + "/w*": wire.Asks,
			"mv " + all + "/another/try build; rm -rf build": wire.Asks,
			"rm -rf " + temp + "/try":                        wire.Yes, // this one is still that of everybody
		} {
			if got := does(own, command, false); got != want {
				t.Errorf("with %q, %s: %s, want %s", own, command, got, want)
			}
		}
	}
	// The same names, for an agent with the ordinary one and for one with its own.
	own := filepath.FromSlash(all + "/s")
	names := map[string]bool{`rm -rf "$TMPDIR/try"`: false, "rm -rf ${TMP}/try": false, "cd $TMPDIR && rm -rf try": false, "Remove-Item -Recurse $env:TEMP/try": true}
	if runtime.GOOS == "windows" { // where Git Bash has it there
		names["rm -rf /tmp/try"], names["cd /tmp && rm -rf try"] = false, false
	}
	for command, power := range names {
		if got := does("", command, power); got != wire.Yes {
			t.Errorf("with the ordinary one, %s: %s", command, got)
		}
		if got := does(own, command, power); got != wire.Asks {
			t.Errorf("with its own, %s: %s", command, got)
		}
	}
	if got := does(own, "rm -rf build", false); got != wire.Yes {
		t.Errorf("what has nothing to do with it: %s", got)
	}
	// A kind that a person approved does not reach further either.
	kindsOf := func(own, command string) []string {
		return x.kindsOf("s", agent.Action{What: wire.Run, Command: command, Now: x.copy, Temp: own})
	}
	if runtime.GOOS == "windows" {
		if got := kindsOf("", "cat /tmp/try/x"); !slices.Equal(got, []string{"run cat"}) {
			t.Errorf("with the ordinary one it has the kinds %q", got)
		}
		if got := kindsOf(own, "cat /tmp/try/x"); len(got) > 0 {
			t.Errorf("with its own it has the kinds %q", got)
		}
	}
}
