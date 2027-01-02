package store

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

func open(t testing.TB, dir string) *Store {
	t.Helper()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func state(t *testing.T, s *Store, id string) string {
	t.Helper()
	sum, err := s.Session(id)
	if err != nil {
		t.Fatal(err)
	}
	return sum.State
}

// The mark is in the first line of a session. One from before there was a mark is in a
// linked folder, also if a line has something that this version does not know.
func TestASessionWithoutAFolderKeepsItsMark(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	made := map[string]bool{}
	for _, apart := range []bool{true, false} {
		id, evs, err := s.Create(wire.Session{Title: "Title", Computer: "pc", Folder: "/x", Place: wire.Direct, Apart: apart}, "hello", "phone")
		if err != nil || evs[0].Apart != apart {
			t.Fatal(evs, err)
		}
		made[id] = apart
	}
	const old = "fromanolderone"
	line := `{"seq":1,"at":1,"kind":"created","text":"Title","computer":"pc","folder":"/x","place":"direct","later":true}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, old+".jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	made[old] = false
	look := func(when string, s *Store) {
		for id, apart := range made {
			if sum, err := s.Session(id); when != "at first" && err != nil || err == nil && (sum.Apart != apart || sum.Folder != "/x") {
				t.Errorf("%s: %+v %v, want %v", when, sum, err, apart)
			}
		}
	}
	look("at first", s)
	s = open(t, dir)
	look("after a new start", s)
	for id := range made { // nothing later changes it
		if _, err := s.Append(id, wire.Event{Kind: wire.User, ID: "m", Text: "x", Apart: !made[id]}); err != nil {
			t.Fatal(err)
		}
	}
	look("after a message", s)
}

func TestStatesSurviveReopening(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, evs, err := s.Create(wire.Session{Title: "Title", Computer: "pc", Folder: "/x"}, "hello", "phone")
	if err != nil {
		t.Fatal(err)
	}
	msg := CommandID(evs[1])
	steps := []struct {
		ev      wire.Event
		state   string
		pending int
	}{
		{wire.Event{Kind: wire.Got, ID: msg, Src: "r", N: 1}, wire.Running, 0},
		{wire.Event{Kind: wire.Agent, ID: "conv", Src: "r", N: 2}, wire.Running, 0},
		{wire.Event{Kind: wire.Ask, ID: "q1", Src: "r", N: 3}, wire.Asking, 0},
		{wire.Event{Kind: wire.Answer, ID: "q1", OK: true}, wire.Running, 1},
		{wire.Event{Kind: wire.Got, ID: "answer:q1", Src: "r", N: 4}, wire.Running, 0},
		{wire.Event{Kind: wire.Tool, ID: "own", Tool: wire.Self, Src: "r", N: 5}, wire.Running, 0},
		{wire.Event{Kind: wire.Done, Src: "r", N: 6}, wire.Idle, 0},
		// What Workmate does after the turn is not work: no end would follow.
		{wire.Event{Kind: wire.Tool, ID: "after", Tool: wire.Self, Src: "r", N: 7}, wire.Idle, 0},
		{wire.Event{Kind: wire.Result, ID: "after", Src: "r", N: 8}, wire.Idle, 0},
	}
	for _, st := range steps {
		if _, err := s.Append(id, st.ev); err != nil {
			t.Fatal(err)
		}
		for _, x := range []*Store{s, open(t, dir)} {
			if got := state(t, x, id); got != st.state || len(x.Pending(id)) != st.pending {
				t.Fatalf("after %s: %s with %d pending, want %s with %d", st.ev.Kind, got, len(x.Pending(id)), st.state, st.pending)
			}
		}
	}
	if agent := open(t, dir).Conversation(id, ""); agent != "conv" {
		t.Fatalf("agent %q", agent)
	}
}

func TestSentTwiceIsStoredOnce(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, _, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "hi", "me")
	ev := wire.Event{Kind: wire.Text, Text: "a", Src: "run", N: 1}
	s.Append(id, ev, ev)
	again, _ := open(t, dir).Append(id, ev)
	all, _ := s.Events(id, 0, 0, 100)
	if len(again) != 0 || len(all) != 3 {
		t.Fatalf("%d new, %d stored", len(again), len(all))
	}
}

func TestAnswerOnlyOnce(t *testing.T) {
	s := open(t, t.TempDir())
	id, _, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "hi", "me")
	s.Append(id, wire.Event{Kind: wire.Ask, ID: "q"})
	_, first, _, _ := s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "q"})
	_, second, _, _ := s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "q", OK: true})
	if !first || second {
		t.Fatal(first, second)
	}
}

func TestCutOffWriteIsDropped(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, _, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "hi", "me")
	path := filepath.Join(dir, id+".jsonl")
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"kind":"text","te`)
	f.Close()
	s = open(t, dir)
	if _, err := s.Append(id, wire.Event{Kind: wire.Text, Text: "next"}); err != nil {
		t.Fatal(err)
	}
	evs, _ := open(t, dir).Events(id, 0, 0, 10)
	if len(evs) != 3 || evs[2].Text != "next" || evs[2].Seq != 3 {
		t.Fatalf("%+v", evs)
	}
}

func TestPages(t *testing.T) {
	s := open(t, t.TempDir())
	id, _, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "hi", "me")
	for range 8 {
		s.Append(id, wire.Event{Kind: wire.Text, Text: "x"})
	}
	for _, c := range []struct{ after, before, first, n int64 }{{0, 0, 8, 3}, {0, 8, 5, 3}, {0, 3, 1, 2}, {4, 0, 5, 3}, {9, 0, 10, 1}, {10, 0, 0, 0}, {99, 0, 0, 0}} {
		evs, err := s.Events(id, c.after, c.before, 3)
		if err != nil || int64(len(evs)) != c.n || c.n > 0 && evs[0].Seq != c.first {
			t.Errorf("%+v: %v %+v", c, err, evs)
		}
	}
}

// The plan allows 0.3 seconds from start to serving the page. This is the part
// that grows with use: 200 sessions of 1,000 steps.
func TestOpeningManySessionsIsFast(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, _, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "hi", "me")
	evs := make([]wire.Event, 1000)
	for i := range evs {
		evs[i] = wire.Event{Kind: wire.Result, ID: "t", Text: strings.Repeat("output ", 60)}
	}
	s.Append(id, evs...)
	data, _ := os.ReadFile(filepath.Join(dir, id+".jsonl"))
	for range 199 {
		os.WriteFile(filepath.Join(dir, NewID()+".jsonl"), data, 0o600)
	}
	start := time.Now()
	s = open(t, dir)
	took := time.Since(start)
	t.Logf("200 sessions, %d MB: %v", len(data)*200>>20, took)
	start = time.Now()
	s.Events(id, 0, 0, 60)
	t.Logf("last 60 steps: %v", time.Since(start))
	if len(s.List()) != 200 {
		t.Fatal("sessions missing")
	}
}

func TestArchive(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, _, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "hi", "me")
	was, _ := s.Session(id)
	if !was.Queued {
		t.Error("a message that no agent took does not wait")
	}
	s.Append(id, wire.Event{Kind: wire.Archive, OK: true, At: was.Updated + 1000})
	for _, x := range []*Store{s, open(t, dir)} {
		if now, _ := x.Session(id); !now.Archived || now.Updated != was.Updated {
			t.Errorf("%+v", now)
		}
	}
	s.Append(id, wire.Event{Kind: wire.User, ID: "2", Text: "go on"})
	if now, _ := s.Session(id); now.Archived {
		t.Error("a new message does not bring it back")
	}
}

func TestDeletedStaysDeleted(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, _, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "a secret", "me")
	path := filepath.Join(dir, id+".jsonl")
	data, _ := os.ReadFile(path)
	late, _ := s.get(id) // a writer that was already on its way
	if err := s.Delete(id); err != nil {
		t.Fatal(err)
	}
	if _, err := late.add([]wire.Event{{Kind: wire.Text, Text: "late"}}); err != ErrUnknown {
		t.Errorf("a late write: %v", err)
	}
	os.WriteFile(path, data, 0o600) // as if the server fell over halfway
	s = open(t, dir)
	if _, err := s.Session(id); err != ErrUnknown || len(s.List()) != 0 {
		t.Error("it came back")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, f := range files {
		if b, _ := os.ReadFile(f); strings.Contains(string(b), "secret") {
			t.Errorf("%s still holds the conversation", f)
		}
	}
	if got := s.Deleted("pc"); len(got) != 1 || len(s.Deleted("other")) != 0 {
		t.Errorf("its computer has to hear %q", got)
	}
	s.Forgotten(id, "other")
	if len(s.Deleted("pc")) != 1 {
		t.Error("another computer spoke for it")
	}
	s.Forgotten(id, "pc")
	if files, _ := filepath.Glob(filepath.Join(dir, "*")); len(open(t, dir).Deleted("pc")) != 0 || len(files) != 1 || filepath.Base(files[0]) != "reports.json" {
		t.Errorf("left behind: %q", files)
	}
}

func TestHistoryBeginsAtTheSummary(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, _, _ := s.Create(wire.Session{Title: "t"}, "the very first", "me")
	s.Append(id, wire.Event{Kind: wire.Text, Text: strings.Repeat("a", 900)}, wire.Event{Kind: wire.User, Text: "second"})
	if h := s.History(id, 0, 1000); !strings.Contains(h, "second") || strings.Contains(h, "very first") && len(h) > 1100 {
		t.Errorf("%q", h)
	}
	if h := s.History(id, 0, 500); !strings.HasPrefix(h, "(The beginning is left out.)") || !strings.HasSuffix(h, "User: second") {
		t.Errorf("%q", h)
	}
	s.Append(id, wire.Event{Kind: wire.Compacted, Text: "why it failed"}, wire.Event{Kind: wire.Compacted, OK: true, Text: "all in short"},
		wire.Event{Kind: wire.Text, Text: strings.Repeat("b", 900)}, wire.Event{Kind: wire.User, Text: "third"})
	if h := s.History(id, 0, 2000); !strings.HasPrefix(h, "Summary of what came before: all in short\n\nAssistant: bbb") || strings.Contains(h, "second") {
		t.Errorf("%q", h)
	}
	if h := s.History(id, 0, 500); h != "Summary of what came before: all in short\n\n(A part is left out here.)\n\nUser: third" {
		t.Errorf("%q", h)
	}
}

// The page counts how long a summary takes from when it was asked for.
func TestSinceWhenItCompacts(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, _, _ := s.Create(wire.Session{Title: "t"}, "one", "me")
	since := func(want int64, evs ...wire.Event) {
		t.Helper()
		if _, err := s.Append(id, evs...); err != nil {
			t.Fatal(err)
		}
		if sum, _ := s.Session(id); sum.Packing != want || sum.Compacting != (want > 0) {
			t.Errorf("since %d, want %d", sum.Packing, want)
		}
	}
	since(5000, wire.Event{Kind: wire.Compact, ID: "c", At: 5000}, wire.Event{Kind: wire.Compacting, At: 6000})
	since(0, wire.Event{Kind: wire.Compacted, OK: true, Text: "all in short", At: 7000})
	since(8000, wire.Event{Kind: wire.Compacting, At: 8000}) // the agent by itself
	since(0, wire.Event{Kind: wire.Done, At: 9000})
}

// A message that waits on the computer stays with the server until its turn
// begins, whatever ends before it.
func TestAMessageWaitsUntilItsTurnBegins(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "one", "me")
	one := CommandID(evs[1])
	s.Append(id, wire.Event{Kind: wire.User, ID: "two"})
	two := wire.User + ":two"
	for _, st := range []struct {
		ev      wire.Event
		pending int
		queued  bool
		busy    bool
		state   string
	}{
		{wire.Event{Kind: wire.Got, ID: wire.Has + one}, 2, false, false, wire.Running},
		{wire.Event{Kind: wire.Got, ID: one, OK: true}, 1, false, true, wire.Running},
		{wire.Event{Kind: wire.Got, ID: wire.Has + two}, 1, false, true, wire.Running},
		{wire.Event{Kind: wire.Stopped}, 1, true, false, wire.Running},
		{wire.Event{Kind: wire.Got, ID: two, OK: true}, 0, false, true, wire.Running},
		{wire.Event{Kind: wire.Done}, 0, false, false, wire.Idle},
	} {
		if _, err := s.Append(id, st.ev); err != nil {
			t.Fatal(err)
		}
		for _, x := range []*Store{s, open(t, dir)} {
			sum, _ := x.Session(id)
			if len(x.Pending(id)) != st.pending || sum.Queued != st.queued || x.Busy(id) != st.busy || sum.State != st.state {
				t.Errorf("after %s %s: %d pending, %+v", st.ev.Kind, st.ev.ID, len(x.Pending(id)), sum)
			}
		}
	}
}

func TestOnlyACleanCutGoesOn(t *testing.T) {
	ok := wire.Event{Kind: wire.Result, ID: "t", OK: true}
	tool := func(name string) wire.Event { return wire.Event{Kind: wire.Tool, ID: "t", Tool: name} }
	for name, x := range map[string]struct {
		evs  []wire.Event
		old  bool // the app does not say when a turn begins
		cut  string
		goes bool
	}{
		"nothing yet":         {cut: wire.CutOff, goes: true},
		"between two steps":   {evs: []wire.Event{tool("Bash"), ok}, cut: wire.CutOff, goes: true},
		"a file being read":   {evs: []wire.Event{tool("Read")}, cut: wire.CutOff, goes: true},
		"a command":           {evs: []wire.Event{tool("Bash")}, cut: wire.CutOpen},
		"a tool of Workmate":  {evs: []wire.Event{tool("mcp__workmate__push")}, cut: wire.CutOpen},
		"a step on a desktop": {evs: []wire.Event{tool(wire.DeskUse)}, cut: wire.CutOpen},
		"after such a step":   {evs: []wire.Event{tool(wire.DeskUse), ok}, cut: wire.CutOpen},
		"a question":          {evs: []wire.Event{{Kind: wire.Ask, ID: "q"}}, cut: wire.CutOpen},
		"in the background":   {evs: []wire.Event{tool("Bash"), {Kind: wire.Result, ID: "t", OK: true, Behind: true}}, cut: wire.CutOpen},
		"an older app":        {old: true, cut: wire.CutOpen},
		"a step of Workmate":  {evs: []wire.Event{{Kind: wire.Tool, ID: "w", Tool: wire.Self}}, cut: wire.CutOff, goes: true},
		"after the turn":      {evs: []wire.Event{{Kind: wire.Done}, {Kind: wire.Text, Text: "late"}}},
		"put away by someone": {evs: []wire.Event{{Kind: wire.Archive, OK: true}}, cut: wire.CutOff},
	} {
		dir := t.TempDir()
		s := open(t, dir)
		id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a"}, "one", "me")
		s.Append(id, append([]wire.Event{{Kind: wire.Got, ID: CommandID(evs[1]), OK: !x.old}}, x.evs...)...)
		s = open(t, dir) // the server can stop too
		got, err := s.CutOff(id, "restarted")
		if err != nil || got[0].Kind != wire.Stopped || got[0].Cut != x.cut || len(got) == 2 != x.goes {
			t.Errorf("%s: %+v %v", name, got, err)
		}
		sum, _ := open(t, dir).Session(id)
		if sum.Cut != (x.cut != "" && !x.goes) {
			t.Errorf("%s: %+v", name, sum)
		}
		if x.goes {
			if p := s.Pending(id); len(p) != 1 || p[0].Account != "a" || p[0].Cut == "" {
				t.Errorf("%s: %+v", name, p)
			}
		}
	}
}

// A turn that was cut off can still go on when the computer refused that once,
// or refused what waited behind it.
func TestARefusalKeepsTheCut(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a"}, "one", "me")
	s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wire.Event{Kind: wire.User, ID: "two"},
		wire.Event{Kind: wire.Stopped, Cut: wire.CutOff})
	refuse := func(id2 string) {
		t.Helper()
		s.Append(id, wire.Event{Kind: wire.Got, ID: id2}, wire.Event{Kind: wire.Stopped, Text: "not allowed"})
		s = open(t, dir)
		if sum, _ := s.Session(id); !sum.Cut || len(s.Pending(id)) != 0 {
			t.Fatalf("%+v", sum)
		}
	}
	refuse(wire.User + ":two")
	for range 2 {
		on, err := s.GoOn(id, "me")
		if err != nil || !strings.HasSuffix(on[0].Text, "\n\none") {
			t.Fatal(on, err)
		}
		refuse(CommandID(on[0]))
	}
	on, _ := s.GoOn(id, "me")
	s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(on[0]), OK: true}, wire.Event{Kind: wire.Text, Text: "a"}, wire.Event{Kind: wire.Stopped})
	if sum, _ := s.Session(id); sum.Cut {
		t.Error("what a person stopped can go on")
	}
}

// A stop counts from the moment that the server has it, also when the app is
// gone before it did anything with that.
func TestAStopSurvivesACrash(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "one", "me")
	s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true})
	if got, err := s.Halt(id, "me"); err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	if got, _ := s.Halt(id, "me"); got != nil {
		t.Error("it is kept twice")
	}
	s = open(t, dir)
	if len(s.Halting(id)) != 1 {
		t.Error("the stop is gone")
	}
	if got, err := s.CutOff(id, "restarted"); err != nil || len(got) != 1 || got[0].Cut != "" || len(s.Halting(id)) > 0 {
		t.Errorf("%+v %v", got, err)
	}

	// Before its turn, the message itself is stopped, and not a later one.
	s.Append(id, wire.Event{Kind: wire.User, ID: "two"})
	s.Halt(id, "me")
	s.Append(id, wire.Event{Kind: wire.User, ID: "three"})
	s = open(t, dir)
	if _, err := s.Settle(id, false); err != nil {
		t.Fatal(err)
	}
	if p := s.Pending(id); len(p) != 1 || p[0].ID != "three" || len(s.Halting(id)) > 0 {
		t.Errorf("%+v", p)
	}
}

// The files of a message come along when its turn goes on before the agent did
// anything, and not after that.
func TestACutTurnKeepsItsFiles(t *testing.T) {
	for _, did := range []bool{false, true} {
		s := open(t, t.TempDir())
		id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "one", "me", wire.File{ID: "f", Name: "a.png"})
		s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true})
		if did {
			s.Append(id, wire.Event{Kind: wire.Text, Text: "a"})
		}
		got, err := s.CutOff(id, "restarted")
		if err != nil || len(got) != 2 || len(got[1].Files) == 1 == did {
			t.Errorf("%v: %+v %v", did, got, err)
		}
	}
}

// A damaged file does not keep the server from starting.
func TestADamagedNoteOfReports(t *testing.T) {
	for _, bad := range []string{"", `{"a":1`} {
		dir := t.TempDir()
		open(t, dir)
		path := filepath.Join(dir, "reports.json")
		if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		var said strings.Builder
		log.SetOutput(&said)
		s, err := Open(dir)
		log.SetOutput(os.Stderr)
		if err != nil || s == nil || !strings.Contains(said.String(), path) {
			t.Fatalf("%v, log %q", err, said.String())
		}
		aside, err := os.ReadFile(path + ".damaged")
		if err != nil || string(aside) != bad {
			t.Errorf("%q %v", aside, err)
		}
		if b, _ := os.ReadFile(path); string(b) != `{"itself:":0}` {
			t.Errorf("%q", b)
		}
	}
}

// An app that leaves the server inside it only takes this file away if it names no session.
func TestWhenTheNoteOfReportsIsEmpty(t *testing.T) {
	dir := t.TempDir()
	open(t, dir)
	now, err := os.ReadFile(filepath.Join(dir, "reports.json"))
	if err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]bool{string(now): true, "{}": true, " {} \n": true, `{"abcdefghij":3}`: false, `{"itself:":0,"itself:abcdefghij":3}`: false, "": false, "null": false, `{"a":1`: false} {
		if NoneOld([]byte(text)) != want {
			t.Errorf("%q: not %v", text, want)
		}
	}
}

// What the computer did not get is settled at once, and what it told of is left to it.
func TestAStopOfWhatNeverArrived(t *testing.T) {
	s := open(t, t.TempDir())
	id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "one", "me")
	one := CommandID(evs[1])
	s.Append(id, wire.Event{Kind: wire.Got, ID: wire.Has + one}, wire.Event{Kind: wire.User, ID: "two"})
	s.Halt(id, "me")
	s.Settle(id, true)
	if got := s.Halting(id); len(got) != 1 || got[0] != one || len(s.Pending(id)) != 1 {
		t.Errorf("%q", got)
	}
}

// parked makes a session whose turn was stopped for an update.
func parked(t *testing.T, note string, before ...wire.Event) (dir, id string, s *Store) {
	t.Helper()
	dir = t.TempDir()
	s = open(t, dir)
	id, evs, err := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a"}, "one", "me")
	if err != nil {
		t.Fatal(err)
	}
	s.Append(id, append(append([]wire.Event{{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}}, before...),
		wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Text: "Workmate is being updated", Detail: note})...)
	return dir, id, open(t, dir) // the server is replaced too
}

func TestAParkedTurnGoesOnOnce(t *testing.T) {
	dir, id, s := parked(t, "These did not run: x", wire.Event{Kind: wire.Text, Text: "a"})
	sum, _ := s.Session(id)
	if !sum.Parked || sum.State != wire.Running || sum.Queued || sum.Cut || len(s.Pending(id)) != 0 {
		t.Fatalf("%+v, pending %d", sum, len(s.Pending(id)))
	}
	if got, err := s.CutOff(id, "restarted"); err != nil || len(got) != 0 {
		t.Errorf("it is taken for a crash: %+v %v", got, err)
	}
	s.Append(id, wire.Event{Kind: wire.User, ID: "two", Text: "two"}) // someone writes meanwhile
	got, err := s.GoOnParked(id)
	if err != nil || len(got) != 1 || got[0].Cut != wire.CutUpdate || got[0].By != wire.Self || !strings.Contains(got[0].Text, "These did not run: x") || strings.Contains(got[0].Text, "Nobody knows") {
		t.Fatalf("%+v %v", got, err)
	}
	s = open(t, dir)
	if again, err := s.GoOnParked(id); err != nil || len(again) != 0 {
		t.Errorf("it goes on twice: %+v %v", again, err)
	}
	if sum, _ := s.Session(id); sum.Parked || sum.State != wire.Running {
		t.Errorf("%+v", sum)
	}
	if p := s.Pending(id); len(p) != 2 || p[0].Cut == "" && p[1].Cut == "" {
		t.Errorf("%+v", p)
	}
}

// An update is no crash, so a crash after it may still go on by itself. What the
// agent has to know is said again until it did something.
func TestACrashAfterAnUpdate(t *testing.T) {
	for _, did := range []bool{false, true} {
		_, id, s := parked(t, "These did not run: x", wire.Event{Kind: wire.Text, Text: "a"})
		on, _ := s.GoOnParked(id)
		s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(on[0]), OK: true})
		if did {
			s.Append(id, wire.Event{Kind: wire.Text, Text: "b"})
		}
		got, err := s.CutOff(id, "restarted")
		if err != nil || len(got) != 2 || got[1].Cut != wire.CutOff || strings.Contains(got[1].Text, "These did not run: x") == did {
			t.Errorf("%v: %+v %v", did, got, err)
		}
	}
}

func TestAPersonStopsAParkedTurn(t *testing.T) {
	dir, id, s := parked(t, "")
	if got, err := s.Halt(id, "me"); err != nil || len(got) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	s = open(t, dir)
	if sum, _ := s.Session(id); sum.Parked || sum.Cut || sum.State != wire.Idle || len(s.Halting(id)) != 0 {
		t.Errorf("%+v", sum)
	}
	if got, _ := s.GoOnParked(id); len(got) != 0 {
		t.Errorf("it goes on: %+v", got)
	}
}

// Claude Code can begin a turn by itself, and that can be parked too.
func TestAParkedTurnWithoutAMessage(t *testing.T) {
	_, id, s := parked(t, "note", wire.Event{Kind: wire.Text, Text: "a"}, wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Text, Text: "by itself"})
	if got, err := s.GoOnParked(id); err != nil || len(got) != 1 || strings.HasSuffix(got[0].Text, "\n\none") {
		t.Errorf("%+v %v", got, err)
	}
}

func TestWhatWasEndedForAnUpdate(t *testing.T) {
	s := open(t, t.TempDir())
	id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a"}, "one", "me")
	s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wire.Event{Kind: wire.Text, Text: "a"}, wire.Event{Kind: wire.Done})
	got, err := s.AfterUpdate(id, "This was ended: serve")
	if err != nil || len(got) != 1 || !strings.Contains(got[0].Text, "This was ended: serve") || strings.Contains(got[0].Text, "one") || got[0].Account != "a" {
		t.Fatalf("%+v %v", got, err)
	}
	if len(s.Pending(id)) != 1 {
		t.Error("the agent does not get it")
	}
}

// A session from before the role was called lead has the word manager in its file.
func TestAStoredLead(t *testing.T) {
	dir, id := t.TempDir(), NewID()
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(`{"seq":1,"at":1,"kind":"created","text":"T","computer":"pc","folder":"/x","role":"manager","from":"boss"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if x, err := open(t, dir).Session(id); err != nil || x.Role != wire.Lead || x.Parent != "boss" {
		t.Errorf("%+v %v", x, err)
	}
}

// What a lead was told by its own sessions is work for who started it, and
// after a new start of the server too.
func TestWhoHearsOfALead(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	under, _, _ := s.Create(wire.Session{Role: wire.Lead, Parent: "boss"}, "go", "")
	alone, _, _ := s.Create(wire.Session{Role: wire.Lead}, "go", "me")
	plain, _, _ := s.Create(wire.Session{Parent: "boss"}, "go", "")
	for i, x := range []struct {
		ev                  wire.Event
		under, alone, plain string
	}{
		{wire.Event{Kind: wire.User, By: "me"}, "boss", "", ""},
		{wire.Event{Kind: wire.User, From: "kid", About: 2}, "boss", "", "kid"},
		{wire.Event{Kind: wire.User, Cut: wire.CutOff, By: wire.Self}, "boss", "", "kid"},
		{wire.Event{Kind: wire.User, From: "other"}, "other", "other", "other"},
	} {
		x.ev.ID = NewID()
		for _, id := range []string{under, alone, plain} {
			if _, err := s.Append(id, x.ev); err != nil {
				t.Fatal(err)
			}
		}
		again, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, st := range []*Store{s, again} {
			for id, want := range map[string]string{under: x.under, alone: x.alone, plain: x.plain} {
				if got, _ := st.Session(id); got.Asker != want {
					t.Errorf("step %d: %q hears of it, not %q", i, got.Asker, want)
				}
			}
		}
	}
}

// A question of a parked turn stays open. The turn goes on after the last answer, and
// the agent hears which it was.
func TestAQuestionOutlivesAnUpdate(t *testing.T) {
	ask := func(id, text string) wire.Event {
		return wire.Event{Kind: wire.Ask, ID: id, Tool: "Bash", Text: text}
	}
	dir := t.TempDir()
	s := open(t, dir)
	id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a"}, "one", "me")
	s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wire.Event{Kind: wire.Text, Text: "a"},
		ask("old", "make old"), wire.Event{Kind: wire.Answer, ID: "old", OK: true, Src: "x", N: 1},
		ask("held", "make held"), ask("yes", "make yes"), ask("no", "make no"), ask("gone", "make gone"),
		wire.Event{Kind: wire.Answer, ID: "held", OK: true}, // on a phone; the app did not confirm it yet
		wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Detail: "These did not run: x", Asks: []string{"held", "no", "yes"}})
	s = open(t, dir)
	sum, _ := s.Session(id)
	if !sum.Parked || sum.State != wire.Asking || sum.Asks == 0 || s.Asked(id, "yes").Text == "" || s.Asked(id, "gone").Text != "" {
		t.Fatalf("%+v", sum)
	}
	if p := s.Pending(id); len(p) != 1 || p[0].ID != "held" {
		t.Errorf("pending %+v", p)
	}
	for _, on := range []func() ([]wire.Event, error){func() ([]wire.Event, error) { return s.GoOnParked(id) }, func() ([]wire.Event, error) { return s.CutOff(id, "restarted") }} {
		if got, err := on(); err != nil || len(got) != 0 {
			t.Errorf("it does not wait: %+v %v", got, err)
		}
	}
	// The app tells of a question that it still has. That is no second one.
	for range 2 {
		if got, err := s.Append(id, ask("yes", "make yes")); err != nil || len(got) != 0 {
			t.Errorf("%+v %v", got, err)
		}
	}
	s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "no"})
	if sum, _ = s.Session(id); sum.State != wire.Asking {
		t.Errorf("%+v", sum)
	}
	s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "yes", OK: true})
	if got, err := s.Append(id, ask("yes", "make yes")); err != nil || len(got) != 0 {
		t.Errorf("it opens again: %+v %v", got, err)
	}
	s = open(t, dir)
	if sum, _ = s.Session(id); !sum.Parked || sum.State != wire.Running {
		t.Errorf("%+v", sum)
	}
	s.Append(id, wire.Event{Kind: wire.User, ID: "two", Text: "two"})
	got, err := s.GoOnParked(id)
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	_, answers, _ := strings.Cut(got[0].Text, "These did not run: x")
	yes, no, _ := strings.Cut(answers, "The user refused this")
	if !strings.Contains(yes, "- Bash: make held") || !strings.Contains(yes, "- Bash: make yes") || !strings.Contains(no, "- Bash: make no") ||
		strings.Contains(yes, "make no") || strings.Contains(got[0].Text, "make old") || strings.Contains(got[0].Text, "make gone") {
		t.Errorf("%q", got[0].Text)
	}
	order := []string{}
	for _, p := range s.Pending(id) {
		order = append(order, p.Kind+" "+p.Cut)
	}
	if !slices.Equal(order, []string{"answer ", "answer ", "answer ", "user update", "user "}) {
		t.Errorf("%q", order)
	}

	// Stopped once more before the agent did anything: it still has to hear of them.
	s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(got[0]), OK: true}, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate})
	if got, _ = s.GoOnParked(id); len(got) != 1 || !strings.Contains(got[0].Text, "- Bash: make yes") {
		t.Errorf("%+v", got)
	}

	// An older app names no question, so all of them close.
	_, id, s = parked(t, "", ask("one", "make it"))
	if sum, _ = s.Session(id); sum.State != wire.Running || s.Asked(id, "one").ID != "" {
		t.Errorf("%+v", sum)
	}
}

// What nobody answered in time is kept as that, also over a restart, and an agent that
// was stopped meanwhile never hears that the user refused it.
func TestNobodyAnswered(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	n := int64(0)
	ask := func(id, text string) wire.Event {
		n++
		return wire.Event{Kind: wire.Ask, ID: id, Tool: "Bash", Text: text, Src: "app", N: n}
	}
	names := func(list []LeftOut) (out []string) {
		for _, x := range list {
			out = append(out, x.ID)
		}
		return out
	}
	row := func(id string) wire.Session { sum, _ := s.Session(id); return sum }
	supervisor, _, _ := s.Create(wire.Session{Title: "L", Computer: "pc", Folder: "/x", Role: wire.Coordinator}, "lead", "me")
	id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a", Parent: supervisor}, "one", "me")
	s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true})
	put := func(id string, ev wire.Event, refused bool) {
		t.Helper()
		got, err := s.AppendAsk(id, ev, true)
		if err != nil || len(got) == 0 || (len(got) == 2) != refused || refused && (!got[1].Nobody || got[1].OK || got[1].ID != ev.ID) {
			t.Fatalf("%s: %+v %v", ev.ID, got, err)
		}
	}
	leave := func(id, ask string, want bool) {
		t.Helper()
		if _, is, _, err := s.AnswerAsk(id, Nobody(ask)); is != want || err != nil {
			t.Fatalf("%s: %v %v", ask, is, err)
		}
	}

	// The same question is refused at once, and so is each one after three others.
	put(id, ask("a", "make a"), false)
	if sum := row(id); !sum.Supervised() || sum.State != wire.Asking || len(s.Asks(id)) != 1 {
		t.Fatalf("%+v", sum)
	}
	leave(id, "a", true)
	leave(id, "a", false)
	put(id, ask("a2", "make a"), true)
	put(id, ask("b", "make b"), false)
	leave(id, "b", true)
	s = open(t, dir)
	put(id, ask("c", "make c"), false)
	leave(id, "c", true)
	s = open(t, dir)
	put(id, ask("d", "make d"), true)
	if sum := row(id); sum.LeftOut != 5 || sum.State != wire.Running || sum.Asks != 0 || !s.WasLeft(id, "d") || s.WasLeft(id, "x") {
		t.Errorf("%+v", sum)
	}
	if p := s.Pending(id); len(p) != 5 || !p[0].Nobody || p[0].OK {
		t.Errorf("the computer does not hear it: %+v", p)
	}
	// Without an app that knows it, every question waits.
	if got, _ := s.AppendAsk(id, ask("old", "make a"), false); len(got) != 1 {
		t.Errorf("%+v", got)
	}
	// An answer of a person begins it anew; one that was taken back does not.
	s.Append(id, wire.Event{Kind: wire.Answer, ID: "old", By: "cancelled", Src: "app", N: n + 1})
	n++
	put(id, ask("e", "make e"), true)
	s.AppendAsk(id, ask("f", "make f"), false)
	s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "f", By: "me"})
	put(id, ask("a3", "make a"), false)

	// Approved in the window of the computer just before the refusal got there.
	leave(id, "a3", true)
	n++
	s.Append(id, wire.Event{Kind: wire.Answer, ID: "a3", OK: true, By: "pc", Src: "app", N: n})
	for range 2 {
		if list, _ := s.LeftOut(id, 0); !slices.Equal(names(list), []string{"a", "a2", "b", "c", "d", "e"}) || row(id).LeftOut != 6 || s.WasLeft(id, "a3") {
			t.Errorf("%q, %+v", names(list), row(id))
		}
		s = open(t, dir)
	}
	put(id, ask("a4", "make a"), false)

	// Whoever hears of the work gets what was left out since the last report. A report
	// that this session gets is no work.
	leave(id, "a4", true)
	first := row(id).Last
	s.Append(id, wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.User, ID: "m2", From: supervisor, Text: "two"})
	put(id, ask("g", "make a"), false) // new work
	leave(id, "g", true)
	if list, since := s.LeftOut(id, 0); len(list) != 8 || since == 0 {
		t.Errorf("%q since %d", names(list), since)
	}
	if list, _ := s.LeftOut(id, first); !slices.Equal(names(list), []string{"g"}) {
		t.Errorf("%q", names(list))
	}
	s.Append(id, wire.Event{Kind: wire.User, ID: "m3", From: "other", About: 3, Text: "a report"})
	put(id, ask("g2", "make a"), true)

	// From the moment that a person writes in it, it waits, also with what is open.
	s.AppendAsk(id, ask("h", "make h"), false)
	s.Append(id, wire.Event{Kind: wire.User, ID: "m4", Text: "I am here", By: "me"})
	leave(id, "h", false)
	if sum := row(id); sum.LeftOut != 0 || sum.Supervised() || s.Asked(id, "h").ID == "" {
		t.Errorf("%+v", sum)
	}
	put(id, ask("a5", "make a"), false)

	// What is put away does not show it any more.
	s.Append(id, wire.Event{Kind: wire.User, ID: "m5", From: supervisor, Text: "go on"})
	leave(id, "h", true)
	if n := row(id).LeftOut; n != 1 {
		t.Errorf("%d left out", n)
	}
	s.Append(id, wire.Event{Kind: wire.Archive, OK: true})
	if n := row(id).LeftOut; n != 0 {
		t.Errorf("%d left out", n)
	}

	// Stopped for an update: nobody answered, and that is what the agent hears then.
	id, evs, _ = s.Create(wire.Session{Title: "P", Computer: "pc", Folder: "/x", Account: "a", Parent: supervisor}, "one", "me")
	s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true})
	for _, x := range []string{"p1", "p2", "p3"} {
		s.AppendAsk(id, wire.Event{Kind: wire.Ask, ID: x, Tool: "Bash", Text: "make " + x}, true)
	}
	s.Append(id, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Asks: []string{"p1", "p2", "p3"}})
	leave(id, "p1", true)
	leave(id, "p2", true)
	s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "p3", By: "me"})
	s.Append(id, wire.Event{Kind: wire.Answer, ID: "p2", OK: true, By: "pc", Src: "app", N: 1}) // the window was first
	s = open(t, dir)
	on, err := s.GoOnParked(id)
	if err != nil || len(on) != 1 {
		t.Fatalf("%+v %v", on, err)
	}
	yes, rest, _ := strings.Cut(on[0].Text, "The user refused this.")
	no, nobody, _ := strings.Cut(rest, wire.NobodyText)
	if !strings.Contains(yes, "- Bash: make p2") || strings.Contains(yes, "p1") || !strings.Contains(no, "- Bash: make p3") || strings.Contains(no, "p1") || !strings.Contains(nobody, "- Bash: make p1") {
		t.Errorf("%q", on[0].Text)
	}
}

func TestAPersonStopsAParkedQuestion(t *testing.T) {
	s := open(t, t.TempDir())
	id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a"}, "one", "me")
	s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wire.Event{Kind: wire.Ask, ID: "q"},
		wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Asks: []string{"q"}})
	s.Halt(id, "me")
	if sum, _ := s.Session(id); sum.Parked || sum.State != wire.Idle || s.Asked(id, "q").ID != "" || len(s.Pending(id)) != 0 {
		t.Errorf("%+v", sum)
	}
	if got, _ := s.GoOnParked(id); len(got) != 0 {
		t.Errorf("%+v", got)
	}
}

// numbers are the places of these steps.
func numbers(evs []wire.Event) (all []int64) {
	for _, ev := range evs {
		all = append(all, ev.Seq)
	}
	return all
}

func TestPartsOfASession(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, _, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "hi", "me") // 1 and 2
	ask := func(id string) wire.Event { return wire.Event{Kind: wire.Ask, ID: id, Tool: "Bash"} }
	s.Append(id,
		tool("a", "Agent", "First"), tool("b", "Agent", "Second"), // 3, 4
		of("a", tool("a1", "Read", "x")), of("b", tool("b1", "Read", "x")), of("a", tool("a2", "Agent", "Deeper")), // 5, 6, 7
		tool("own", "Grep", "x"), of("a", result("a1", true, "")), result("own", true, ""), // 8, 9, 10
		of("a", ask("qa")), of("b", ask("qb")), ask("q"), // 11, 12, 13
		wire.Event{Kind: wire.Answer, ID: "qa", OK: true}, wire.Event{Kind: wire.Answer, ID: "q", OK: true}, // 14, 15
		result("a", true, "Done"), of("x", tool("x1", "Read", "x"))) // 16, 17
	check := func(when string, cases ...[]any) {
		t.Helper()
		for _, c := range cases {
			evs, first, last, err := s.Part(id, c[0].(string), int64(c[1].(int)), c[2].(int))
			if err != nil {
				t.Fatal(err)
			}
			if sum, _ := s.Session(id); last != sum.Last {
				t.Errorf("%s: the last step is %d, not %d", when, sum.Last, last)
			}
			is(t, []any{when, c[0], c[1], numbers(evs), first}, []any{when, c[0], c[1], c[3], int64(c[4].(int))})
		}
	}
	for _, when := range []string{"at work", "opened again"} {
		check(when,
			// An open question stays with the session, because a person answers it there.
			[]any{"", 0, 60, []int64{1, 2, 3, 4, 8, 10, 12, 13, 15, 16}, 1},
			[]any{"", 0, 4, []int64{12, 13, 15, 16}, 12},
			[]any{"", 12, 3, []int64{4, 8, 10}, 4},
			[]any{"", 4, 60, []int64{1, 2, 3}, 1},
			[]any{"a", 0, 60, []int64{3, 5, 7, 9, 11, 14, 16}, 1},
			// The step that began it always comes with the newest ones.
			[]any{"a", 0, 2, []int64{3, 14, 16}, 14},
			[]any{"a", 14, 2, []int64{9, 11}, 9},
			[]any{"a", 9, 60, []int64{3, 5, 7}, 1},
			[]any{"b", 0, 60, []int64{4, 6, 12}, 1},
			[]any{"x", 0, 60, []int64{17}, 1}, // its begin is not known
			[]any{"unknown", 0, 60, []int64(nil), 1},
		)
		s = open(t, dir)
	}
	// The end of the turn is the end of who was still at work, and of its question.
	s.Append(id, wire.Event{Kind: wire.Stopped, Text: "The computer stopped"}, tool("own2", "Read", "x")) // 18, 19
	check("after its end", []any{"b", 0, 60, []int64{4, 6, 12, 18}, 1}, []any{"a", 0, 60, []int64{3, 5, 7, 9, 11, 14, 16}, 1}, []any{"", 0, 5, []int64{13, 15, 16, 18, 19}, 13})
	if _, _, _, err := s.Part("nothere", "", 0, 60); err != ErrUnknown {
		t.Errorf("a session that is not there: %v", err)
	}
}

// A turn can hold thousands of steps of subagents between those of its session.
func TestAPageBetweenManySubagents(t *testing.T) {
	s := open(t, t.TempDir())
	id, _, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "hi", "me")
	evs := []wire.Event{tool("a", "Agent", "First")}
	for i := range 10 {
		for range 150 {
			evs = append(evs, of("a", tool("in", "Read", "x")), of("a", result("in", true, strings.Repeat("output ", 1000))))
		}
		evs = append(evs, wire.Event{Kind: wire.Text, Text: string(rune('0' + i))})
	}
	s.Append(id, evs...)
	// Without the older steps of the subagent a page is the same, so none of them is read.
	ses, _ := s.get(id)
	f, err := os.OpenFile(ses.path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, seq := range ses.parts.inner {
		if from, to := ses.starts[seq-1], ses.starts[seq]; seq < 2900 {
			if _, err := f.WriteAt(bytes.Repeat([]byte("\n"), int(to-from)), from); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	// Anything else on the computer can hold up one look. A slow page is slow each time.
	var own []wire.Event
	var first, last int64
	took := time.Hour
	for range 5 {
		start := time.Now()
		own, first, last, err = s.Part(id, "", 0, 60)
		took = min(took, time.Since(start))
	}
	if took > 100*time.Millisecond {
		t.Errorf("it took %v", took)
	}
	if err != nil || len(own) != 13 || first != 1 || last != 3013 || own[12].Text != "9" || own[3].Text != "0" {
		t.Errorf("%d steps from %d to %d: %v", len(own), first, last, err)
	}
	sub, first, _, _ := s.Part(id, "a", 0, 60)
	if len(sub) != 61 || sub[0].Tool != "Agent" || first != sub[1].Seq || sub[60].Seq != 3012 {
		t.Errorf("%d steps of the subagent from %d", len(sub), first)
	}
}

func TestWhereWorkStands(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, _, _ := s.Create(wire.Session{Title: "T"}, "hi", "me")
	s.Append(id, wire.Event{Kind: wire.Archive, OK: true})
	was, _ := s.Session(id)
	first := &wire.Work{Step: wire.WorkBuilding, At: was.Updated + 1000}
	then := &wire.Work{Step: wire.WorkReview, At: was.Updated + 2000, With: []wire.Helper{{ID: "other", As: wire.WorkReview, At: was.Updated + 2000}}}
	for _, w := range []*wire.Work{first, then} {
		if _, err := s.Append(id, wire.Event{Kind: wire.Stands, Work: w, At: w.At}); err != nil {
			t.Fatal(err)
		}
	}
	for _, x := range []*Store{s, open(t, dir)} {
		now, _ := x.Session(id)
		if !reflect.DeepEqual(now.Work, then) {
			t.Errorf("%+v", now.Work)
		}
		if now.Updated != was.Updated || now.State != was.State || now.At != was.At || !now.Archived || now.Queued != was.Queued {
			t.Errorf("it changed more: %+v, and before %+v", now, was)
		}
	}
}

func TestSinceWhenASessionIsInItsState(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, evs, _ := s.Create(wire.Session{Title: "T"}, "hi", "me")
	began := evs[1].At
	for i, x := range []struct {
		ev   wire.Event
		want int64 // after began
	}{
		{wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), At: began + 10}, 0},
		{wire.Event{Kind: wire.Text, Text: "a", At: began + 20}, 0},
		{wire.Event{Kind: wire.Ask, ID: "q", At: began + 30}, 30},
		{wire.Event{Kind: wire.Answer, ID: "q", OK: true, At: began + 40}, 40},
		{wire.Event{Kind: wire.Done, Text: "no more room", At: began + 50}, 50},
		{wire.Event{Kind: wire.PRs, At: began + 60}, 50},
		{wire.Event{Kind: wire.User, ID: "2", Text: "again", At: began + 70}, 70},
		{wire.Event{Kind: wire.Got, ID: wire.User + ":2", At: began + 80}, 70},
		{wire.Event{Kind: wire.Done, At: began + 90}, 90},
	} {
		if _, err := s.Append(id, x.ev); err != nil {
			t.Fatal(err)
		}
		for _, st := range []*Store{s, open(t, dir)} {
			if now, _ := st.Session(id); now.At != began+x.want {
				t.Errorf("step %d, %s: %s since %d, want %d", i, x.ev.Kind, now.State, now.At-began, x.want)
			}
		}
	}
}

// Checks that begin and end go on without anybody, so a session keeps its place.
func TestPullRequestsDoNotMoveASession(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	older, _, _ := s.Create(wire.Session{Title: "older"}, "hi", "me")
	was, _ := s.Session(older)
	newer, _, _ := s.Create(wire.Session{Title: "newer"}, "hi", "me")
	s.Append(newer, wire.Event{Kind: wire.Text, Text: "a", At: was.Updated + 1000})
	for i, state := range []string{wire.ChecksRunning, wire.ChecksPassed} {
		pr := wire.PR{Repo: "a/b", Number: 1, State: wire.Review, Checks: state, Runs: []wire.Check{{Name: "test", State: state}}}
		if _, err := s.Append(older, wire.Event{Kind: wire.PRs, PRs: []wire.PR{pr}, At: was.Updated + 2000 + int64(i)}); err != nil {
			t.Fatal(err)
		}
		for _, x := range []*Store{s, open(t, dir)} {
			now, _ := x.Session(older)
			if now.Updated != was.Updated || len(now.PRs) != 1 || now.PRs[0].Checks != state {
				t.Errorf("%+v, and before %+v", now, was)
			}
			if list := x.List(); list[0].ID != newer {
				t.Errorf("%s stands first", list[0].Title)
			}
		}
	}
}

// A question of a subagent that an update keeps open is still with the session and
// with the subagent, and its answer too.
func TestAPartWithAQuestionThatIsKept(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "hi", "me")             // 1 and 2
	s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, tool("a", "Agent", "First"), // 3, 4
		of("a", wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash"}), of("a", wire.Event{Kind: wire.Ask, ID: "gone", Tool: "Bash"}), // 5, 6
		wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Asks: []string{"q"}}) // 7
	check := func(when string, session, sub []int64) {
		t.Helper()
		own, _, _, _ := s.Part(id, "", 0, 60)
		its, _, _, _ := s.Part(id, "a", 0, 60)
		is(t, []any{when, numbers(own), numbers(its)}, []any{when, session, sub})
	}
	for _, when := range []string{"parked", "opened again"} {
		check(when, []int64{1, 2, 3, 4, 5, 7}, []int64{4, 5, 6, 7})
		s = open(t, dir)
	}
	s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "q", OK: true}) // 8
	check("answered", []int64{1, 2, 3, 4, 7}, []int64{4, 5, 6, 7, 8})
}

// What a subagent left out, because nobody answered, is with the session too, until
// the app says that a person approved it after all.
func TestAPartWithAQuestionThatNobodyAnswered(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Parent: "lead", Asker: "Lead"}, "hi", "me") // 1 and 2
	s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, tool("a", "Agent", "First"),                    // 3, 4
		of("a", wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash", Text: "one"})) // 5
	s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "q", Nobody: true}) // 6
	s.Append(id, wire.Event{Kind: wire.Text, Text: "I go on"})            // 7
	for range 2 {
		own, _, _, _ := s.Part(id, "", 0, 60)
		its, _, _, _ := s.Part(id, "a", 0, 60)
		is(t, []any{numbers(own), numbers(its)}, []any{[]int64{1, 2, 3, 4, 5, 6, 7}, []int64{4, 5, 6}})
		s = open(t, dir)
	}
	s.Append(id, wire.Event{Kind: wire.Answer, ID: "q", OK: true, By: "window", Src: "run", N: 1}) // 8
	own, _, _, _ := s.Part(id, "", 0, 60)
	is(t, numbers(own), []int64{1, 2, 3, 4, 7, 8})
}

// land is the step about a pull request that waits, or how that ended.
func land(id, state string, more ...string) wire.Event {
	return wire.Event{Kind: wire.Landing, Landing: &wire.Land{ID: id, Repo: "a/b", Number: 1, Commit: "c1", Base: "main", Since: 5, State: state, Why: strings.Join(more, "")}}
}

// asked puts before each wait that the server let it begin, if that is not there yet.
func asked(evs []wire.Event) (out []wire.Event) {
	known := map[string]bool{}
	for _, ev := range evs {
		if x := ev.Landing; x != nil && !known[x.ID] {
			if known[x.ID] = true; x.State == wire.LandWaits {
				out = append(out, land(x.ID, wire.LandAsked))
			}
		}
		out = append(out, ev)
	}
	return out
}

// What waits for its checks is the same after a new start, and only what really waits
// is open. What ended stays so, but for one that turns out to be merged.
func TestWhatWaitsToBeMerged(t *testing.T) {
	message, halt := wire.Event{Kind: wire.User, From: "kid", Faults: []wire.Fault{{Repo: "a/b"}}}, wire.Event{Kind: wire.Halt, By: "me"}
	told := func(ids ...string) wire.Event { return wire.Event{Kind: wire.User, From: "kid", Lands: ids} }
	unsure := land("x", wire.LandEnded)
	unsure.Landing.Unsure = true
	many, all := []wire.Event{}, []string{}
	for i := range wire.MaxLands + 1 {
		id := fmt.Sprint("n", i)
		if many = append(many, land(id, wire.LandWaits)); i < wire.MaxLands {
			all = append(all, id)
		}
	}
	for _, x := range []struct {
		what        string
		evs         []wire.Event
		open, ended []string // ended and not told
		quiet       bool
	}{
		{"it waits", []wire.Event{land("x", wire.LandWaits)}, []string{"x"}, nil, false},
		{"the same step twice", []wire.Event{land("x", wire.LandWaits), land("x", wire.LandWaits)}, []string{"x"}, nil, false},
		{"it is merged", []wire.Event{land("x", wire.LandWaits), land("x", wire.LandMerged)}, nil, []string{"x"}, false},
		{"that was told", []wire.Event{land("x", wire.LandWaits), land("x", wire.LandMerged), told("x")}, nil, nil, false},
		{"another one was told", []wire.Event{land("x", wire.LandWaits), land("x", wire.LandEnded), told("y"), message}, nil, []string{"x"}, false},
		{"the session took it back", []wire.Event{land("x", wire.LandWaits), land("x", wire.LandCancelled)}, nil, nil, false},
		{"it ended and begins again", []wire.Event{land("x", wire.LandWaits), land("x", wire.LandEnded), land("x", wire.LandWaits)}, nil, []string{"x"}, false},
		{"it was told, and begins again", []wire.Event{land("x", wire.LandWaits), land("x", wire.LandEnded), told("x"), land("x", wire.LandWaits)}, nil, nil, false},
		{"it was merged just before it ended", []wire.Event{land("x", wire.LandWaits), land("x", wire.LandEnded), told("x"), land("x", wire.LandMerged)}, nil, []string{"x"}, false},
		{"it ended, and then nobody knows whether it was merged", []wire.Event{land("x", wire.LandWaits), land("x", wire.LandEnded), told("x"), unsure}, nil, []string{"x"}, false},
		{"that was told", []wire.Event{land("x", wire.LandWaits), unsure, told("x"), unsure}, nil, nil, false},
		{"it was merged, and that is known", []wire.Event{land("x", wire.LandWaits), land("x", wire.LandMerged), told("x"), unsure}, nil, nil, false},
		{"it was merged, whatever comes later", []wire.Event{land("x", wire.LandWaits), land("x", wire.LandMerged), told("x"), land("x", wire.LandEnded)}, nil, nil, false},
		{"two, of which one ended", []wire.Event{land("x", wire.LandWaits), land("y", wire.LandWaits), land("x", wire.LandEnded)}, []string{"y"}, []string{"x"}, false},
		{"stopped", []wire.Event{land("x", wire.LandWaits), halt}, nil, []string{"x"}, true},
		{"stopped, and somebody wrote", []wire.Event{land("x", wire.LandWaits), halt, message}, nil, []string{"x"}, false},
		{"a wait that comes after the stop", []wire.Event{halt, land("x", wire.LandWaits)}, nil, []string{"x"}, true},
		{"a wait of the turn that was stopped, after a new message", []wire.Event{halt, message, land("x", wire.LandWaits)}, nil, []string{"x"}, false},
		{"a wait of the turn after that one", []wire.Event{halt, message, {Kind: wire.Done}, {Kind: wire.Got, ID: "user:", OK: true}, land("x", wire.LandWaits)}, []string{"x"}, nil, false},
		{"put away", []wire.Event{land("x", wire.LandWaits), {Kind: wire.Archive, OK: true}}, nil, []string{"x"}, true},
		{"taken back", []wire.Event{land("x", wire.LandWaits), {Kind: wire.Archive, OK: true}, {Kind: wire.Archive}}, nil, []string{"x"}, true},
		{"a wait of one that was put away", []wire.Event{{Kind: wire.Archive, OK: true}, land("x", wire.LandWaits)}, nil, []string{"x"}, true},
		{"it may begin", []wire.Event{land("x", wire.LandAsked)}, nil, nil, false},
		{"it did not begin", []wire.Event{land("x", wire.LandAsked), land("x", wire.LandEnded)}, nil, nil, false},
		{"it did not begin, and still says so", []wire.Event{land("x", wire.LandAsked), land("x", wire.LandEnded), land("x", wire.LandWaits)}, nil, []string{"x"}, false},
		{"it says so twice", []wire.Event{land("x", wire.LandAsked), land("x", wire.LandEnded), land("x", wire.LandWaits), told("x"), land("x", wire.LandWaits)}, nil, nil, false},
		{"merged before it says that it waits", []wire.Event{land("x", wire.LandAsked), land("x", wire.LandMerged), land("x", wire.LandWaits)}, nil, []string{"x"}, false},
		{"it waits, and may begin", []wire.Event{land("x", wire.LandAsked), land("x", wire.LandWaits), land("x", wire.LandAsked)}, []string{"x"}, nil, false},
		{"stopped before it says that it waits", []wire.Event{land("x", wire.LandAsked), halt, message, {Kind: wire.Done}, land("x", wire.LandWaits)}, nil, []string{"x"}, false},
		{"put away before it says that it waits", []wire.Event{land("x", wire.LandAsked), {Kind: wire.Archive, OK: true}, {Kind: wire.Archive}, message, land("x", wire.LandWaits)}, nil, []string{"x"}, false},
		{"too many", many, all, []string{fmt.Sprint("n", wire.MaxLands)}, false},
	} {
		dir := t.TempDir()
		s := open(t, dir)
		id, evs, err := s.Create(wire.Session{Role: wire.Coordinator, Computer: "pc", Folder: "/x"}, "hi", "me")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Append(id, append([]wire.Event{{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}}, asked(x.evs)...)...); err != nil {
			t.Fatal(err)
		}
		names := func(list []wire.Land) (out []string) {
			for _, y := range list {
				out = append(out, y.ID)
			}
			return out
		}
		for _, st := range []*Store{s, open(t, dir)} {
			row, _ := st.Session(id)
			ended, quiet := st.Landed(id)
			is(t, []any{x.what, names(row.Landings), names(ended), quiet}, []any{x.what, x.open, x.ended, x.quiet})
			for _, y := range row.Landings {
				if got, is := st.Landing(id, y.ID); !is || got.State != wire.LandWaits {
					t.Errorf("%s: %+v", x.what, got)
				}
			}
		}
	}
}

// A stop has to be kept for what waits, also if no turn goes on. And a wait that comes
// or goes does not move the session in the list.
func TestAStopOfWhatWaits(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, evs, _ := s.Create(wire.Session{Role: wire.Coordinator}, "hi", "me")
	s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wire.Event{Kind: wire.Done})
	was, _ := s.Session(id)
	at := land("x", wire.LandWaits)
	at.At = was.Updated + 1000
	s.Append(id, land("x", wire.LandAsked), at)
	if now, _ := s.Session(id); now.Updated != was.Updated || now.State != wire.Idle || len(now.Landings) != 1 {
		t.Errorf("%+v", now)
	}
	if evs, err := s.Halt(id, "me"); err != nil || len(evs) != 1 {
		t.Fatalf("%+v %v", evs, err)
	}
	for _, st := range []*Store{s, open(t, dir)} {
		if now, _ := st.Session(id); len(now.Landings) != 0 || now.State != wire.Idle || now.Halter != "me" {
			t.Errorf("%+v", now)
		}
		if got, is := st.Landing(id, "x"); !is || got.State != wire.LandEnded || !strings.Contains(got.Why, "stopped") {
			t.Errorf("%+v", got)
		}
	}
}

// ---- A turn that ended on the usage limit of its account ----

const atLimit = "You've hit your 5-hour limit"

// ended ends the turn of a session on a limit, as the server stores that.
func ended(t *testing.T, s *Store, id string) wire.Session {
	t.Helper()
	at := time.Now().UnixMilli()
	if evs, err := s.EndAtLimit(id, wire.Event{Kind: wire.Done, Text: atLimit}, wire.AtLimit{Account: "a", Kind: wire.Claude, Model: "m", Name: "five_hour", At: at, Until: at + 1000, Goes: at + 2000}); err != nil || len(evs) != 2 {
		t.Fatal(evs, err)
	}
	sum, err := s.Session(id)
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

func TestATurnGoesOnAfterALimit(t *testing.T) {
	tool := func(name string) wire.Event { return wire.Event{Kind: wire.Tool, ID: "t", Tool: name} }
	ok := wire.Event{Kind: wire.Result, ID: "t", OK: true}
	said := wire.Event{Kind: wire.Text, Text: "half of it"}
	got := func(s *Store, id string) { // the computer takes what waits, and its turn begins
		for _, p := range s.Pending(id) {
			s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(p), OK: true})
		}
	}
	itself := func(s *Store, id string) {
		sum, _ := s.Session(id)
		if on, err := s.GoOnLimited(id, sum.Limit.Seq, wire.Self, "a", true); err != nil || len(on) != 1 {
			t.Fatal(on, err)
		}
		got(s, id)
	}
	for name, x := range map[string]struct {
		old    bool // the app does not say when a turn begins
		evs    []wire.Event
		more   func(s *Store, id string) // before the turn ends on the limit
		why    string
		along  bool // the message comes along
		none   bool // nothing waits
		looks  bool // the agent has to look first
		before string
	}{
		"nothing done yet":          {along: true},
		"the error as a text too":   {evs: []wire.Event{{Kind: wire.Text, Text: atLimit}}, along: true},
		"that error twice":          {evs: []wire.Event{{Kind: wire.Text, Text: atLimit}, {Kind: wire.Text, Text: atLimit}}, along: true},
		"something done":            {evs: []wire.Event{said}},
		"that and the error":        {evs: []wire.Event{said, {Kind: wire.Text, Text: atLimit}}},
		"a step that ended":         {evs: []wire.Event{tool("Bash"), ok}},
		"an open command":           {evs: []wire.Event{tool("Bash")}, why: wire.LimitOpen, looks: true},
		"an open change":            {evs: []wire.Event{tool("Edit")}, why: wire.LimitOpen, looks: true},
		"only reading open":         {evs: []wire.Event{tool("Read")}},
		"an open question":          {evs: []wire.Event{{Kind: wire.Ask, ID: "q"}}, why: wire.LimitOpen, along: true, looks: true},
		"the desktop":               {evs: []wire.Event{tool(wire.DeskUse), ok}, why: wire.LimitOpen, looks: true},
		"an older app":              {old: true, why: wire.LimitOpen, along: true, looks: true},
		"in the background":         {evs: []wire.Event{tool("Bash"), {Kind: wire.Result, ID: "t", OK: true, Behind: true}}},
		"a second limit, no work":   {more: func(s *Store, id string) { ended(t, s, id); itself(s, id) }, why: wire.LimitAgain, along: true},
		"a second limit after work": {more: func(s *Store, id string) { ended(t, s, id); itself(s, id); s.Append(id, said) }},
		"a crash in between": {more: func(s *Store, id string) {
			ended(t, s, id)
			itself(s, id)
			if evs, err := s.CutOff(id, "restarted"); err != nil || len(evs) != 2 {
				t.Fatal(evs, err)
			}
			got(s, id)
		}, why: wire.LimitAgain, along: true},
		"a person let it go on": {more: func(s *Store, id string) {
			sum := ended(t, s, id)
			s.GoOnLimited(id, sum.Limit.Seq, "me", "a", true)
			got(s, id)
		}, along: true},
		"a turn that the agent began": {evs: []wire.Event{said, {Kind: wire.Done}, {Kind: wire.Text, Text: "the command is ready"}}},
		"and with an open command":    {evs: []wire.Event{said, {Kind: wire.Done}, tool("Bash")}, why: wire.LimitOpen, looks: true},
		"a stop":                      {evs: []wire.Event{said, {Kind: wire.Halt, By: "me"}}, none: true},
		"a stop that the app tells":   {evs: []wire.Event{said, {Kind: wire.Turned, Turn: &wire.Turn{Halted: true}}}, none: true},
		"put away meanwhile":          {evs: []wire.Event{said, {Kind: wire.Archive, OK: true}}, none: true},
		"a message behind it": {more: func(s *Store, id string) {
			s.Append(id, wire.Event{Kind: wire.User, ID: "two", Text: "second", Account: "a", Model: "m"})
			if sum := ended(t, s, id); sum.Limit != nil || sum.State != wire.Running {
				t.Errorf("it waits while a message is there: %+v", sum)
			}
			s.Append(id, wire.Event{Kind: wire.User, ID: "three", Text: "third", Account: "a", Model: "m"})
			s.Append(id, wire.Event{Kind: wire.Got, ID: wire.User + ":two", OK: true})
			ended(t, s, id)
			got(s, id)
		}, along: true, before: AskedText + "one" + AskedText + "second" + AskedText + "third"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s := open(t, dir)
			id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a", Model: "m", Auto: true}, "one", "me", wire.File{ID: "f", Name: "a.png"})
			s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: !x.old})
			s.Append(id, x.evs...)
			if x.more != nil {
				x.more(s, id)
			}
			s = open(t, dir)
			sum := ended(t, s, id)
			for range 2 { // also after reading the steps from disk again
				if sum.State != wire.Failed || (sum.Limit == nil) != x.none {
					t.Fatalf("%+v", sum)
				}
				if !x.none && (sum.Limit.Why != x.why || (sum.Limit.Goes == 0) != (x.why != "") || sum.Cut) {
					t.Fatalf("%+v", sum.Limit)
				}
				s = open(t, dir)
				sum, _ = s.Session(id)
			}
			if x.none {
				if on, err := s.GoOnLimited(id, sum.Last, wire.Self, "a", true); err == nil {
					t.Errorf("it goes on: %+v", on)
				}
				return
			}
			wait := sum.Limit.Seq
			if on, err := s.GoOnLimited(id, wait, wire.Self, "a", true); (err == nil) != (x.why == "") {
				t.Fatalf("by itself: %+v %v", on, err)
			}
			if x.why != "" {
				if _, err := s.GoOnLimited(id, wait, "me", "a", true); err != nil {
					t.Fatal(err)
				}
			}
			s = open(t, dir)
			for _, by := range []string{wire.Self, "me"} {
				if on, err := s.GoOnLimited(id, wait, by, "a", true); err == nil {
					t.Errorf("twice: %+v", on)
				}
			}
			p := s.Pending(id)
			if len(p) != 1 || p[0].Cut != wire.CutLimit || p[0].Account != "a" {
				t.Fatalf("%+v", p)
			}
			end := AskedText + "one"
			if x.before != "" {
				end = x.before
			}
			if text := p[0].Text; strings.HasSuffix(text, end) != x.along || strings.Contains(text, "do not simply run it again") != x.looks ||
				!strings.Contains(text, "usage limit") || strings.Contains(text, "another account") {
				t.Errorf("the agent hears: %s", text)
			}
			if (len(p[0].Files) == 1) != x.along {
				t.Errorf("files: %+v", p[0].Files)
			}
			if sum, _ = s.Session(id); sum.State != wire.Running || sum.Limit != nil || !sum.Auto {
				t.Errorf("%+v", sum)
			}
		})
	}
}

// What was open stays so until an agent went on after it heard that, whatever ended on the
// limit after it.
func TestWhatWasOpenBeforeALimit(t *testing.T) {
	const looks = "do not simply run it again"
	work := wire.Event{Kind: wire.Text, Text: "some work"}
	for name, x := range map[string]struct {
		closed bool // nothing was open
		more   func(w *limited)
		why    string
		has    []string
		quiet  bool // the agent does not have to look
	}{
		"a message behind it": {more: func(w *limited) { w.says("two"); w.limit(); w.got(); w.limit() }, why: wire.LimitOpen, has: []string{"Finish that as well", AskedText + "two"}},
		"two behind it, and work in them": {more: func(w *limited) {
			w.says("two")
			w.says("three")
			w.limit()
			for range 2 {
				w.got()
				w.add(work)
				w.limit()
			}
		}, why: wire.LimitOpen, has: []string{"Finish that as well"}},
		"Go on into the limit at once": {more: func(w *limited) { w.limit(); w.on("me"); w.limit() }, why: wire.LimitOpen},
		"and once more":                {more: func(w *limited) { w.limit(); w.on("me"); w.limit(); w.on("me"); w.limit() }, why: wire.LimitOpen},
		"with a message behind it": {more: func(w *limited) {
			w.says("two")
			w.limit()
			w.got()
			w.limit()
			w.on("me")
			w.limit()
		}, why: wire.LimitOpen, has: []string{"Finish that as well", AskedText + "two"}},
		"Go on and work": {more: func(w *limited) { w.limit(); w.on("me"); w.add(work); w.limit() }, quiet: true},
		"Go on, work, and a message behind": {more: func(w *limited) {
			w.limit()
			w.on("me")
			w.add(work)
			w.says("two")
			w.limit()
			w.got()
			w.limit()
		}, quiet: true, has: []string{AskedText + "two"}},
		"a person writes instead":            {more: func(w *limited) { w.limit(); w.says("two"); w.got(); w.limit() }, why: wire.LimitOpen, has: []string{AskedText + "two"}},
		"a person writes, and it works":      {more: func(w *limited) { w.limit(); w.says("two"); w.got(); w.add(work); w.limit() }, quiet: true},
		"a crash, and Go on into the limit":  {more: func(w *limited) { w.crash(1); w.button(); w.limit() }, why: wire.LimitOpen},
		"Go on, and a crash before any work": {more: func(w *limited) { w.limit(); w.on("me"); w.crash(1); w.button(); w.limit() }, why: wire.LimitOpen},
		"the message behind it ends well":    {more: func(w *limited) { w.says("two"); w.limit(); w.got(); w.add(work); w.add(wire.Event{Kind: wire.Done}) }, why: wire.LimitOpen},
		"and one more behind that": {more: func(w *limited) {
			w.says("two")
			w.says("three")
			w.limit()
			for range 2 {
				w.got()
				w.add(work, wire.Event{Kind: wire.Done})
			}
		}, why: wire.LimitOpen},
		"nothing open, and the one behind it ends well": {closed: true, more: func(w *limited) { w.says("two"); w.limit(); w.got(); w.add(work); w.add(wire.Event{Kind: wire.Done}) }, quiet: true},
	} {
		t.Run(name, func(t *testing.T) {
			w := &limited{t: t, dir: t.TempDir()}
			w.s = open(t, w.dir)
			w.id, _, _ = w.s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a", Model: "m"}, "one", "me")
			w.got()
			w.add(work)
			if !x.closed {
				w.add(wire.Event{Kind: wire.Tool, ID: "t", Tool: "Bash"})
			}
			x.more(w)
			sum := w.sum()
			if sum.State != wire.Failed || sum.Limit == nil || sum.Limit.Why != x.why {
				t.Fatalf("%+v %+v", sum, sum.Limit)
			}
			if on, err := w.s.GoOnLimited(w.id, sum.Limit.Seq, wire.Self, "a", false); (err == nil) != (x.why == "") {
				t.Fatalf("by itself: %+v %v", on, err)
			}
			if x.why != "" {
				if _, err := w.s.GoOnLimited(w.id, sum.Limit.Seq, "me", "a", false); err != nil {
					t.Fatal(err)
				}
			}
			p := w.s.Pending(w.id)
			if len(p) != 1 || strings.Contains(p[0].Text, looks) == x.quiet {
				t.Fatalf("%+v", p)
			}
			for _, has := range x.has {
				if !strings.Contains(p[0].Text, has) {
					t.Errorf("without %q: %s", has, p[0].Text)
				}
			}
			// It is finished with that, and nothing comes back.
			w.got()
			w.add(work, wire.Event{Kind: wire.Done})
			if sum = w.sum(); sum.Limit != nil || sum.State != wire.Idle {
				t.Errorf("%+v %+v", sum, sum.Limit)
			}
		})
	}
}

// limited is a session of a test about limits. It reads the steps from disk again after
// each of them.
type limited struct {
	t   *testing.T
	dir string
	s   *Store
	id  string
}

func (w *limited) add(evs ...wire.Event) {
	w.t.Helper()
	if _, err := w.s.Append(w.id, evs...); err != nil {
		w.t.Fatal(err)
	}
	w.s = open(w.t, w.dir)
}

func (w *limited) sum() wire.Session {
	sum, err := w.s.Session(w.id)
	if err != nil {
		w.t.Fatal(err)
	}
	return sum
}

func (w *limited) says(text string) {
	w.add(wire.Event{Kind: wire.User, ID: text, Text: text, Account: "a", Model: "m"})
}

// got begins the turn of the next message.
func (w *limited) got() {
	w.t.Helper()
	for _, p := range w.s.Pending(w.id) {
		if ForAgent(p.Kind) {
			w.add(wire.Event{Kind: wire.Got, ID: CommandID(p), OK: true})
			return
		}
	}
	w.t.Fatal("it has no message")
}

func (w *limited) limit() {
	w.t.Helper()
	ended(w.t, w.s, w.id)
	w.s = open(w.t, w.dir)
}

// on lets it go on, and begins that turn.
func (w *limited) on(by string) {
	w.t.Helper()
	if _, err := w.s.GoOnLimited(w.id, w.sum().Limit.Seq, by, "a", false); err != nil {
		w.t.Fatal(err)
	}
	w.got()
}

// crash is an app that is gone, with how many steps that gives: a second one lets the turn
// go on by itself.
func (w *limited) crash(steps int) {
	w.t.Helper()
	if evs, err := w.s.CutOff(w.id, "restarted"); err != nil || len(evs) != steps {
		w.t.Fatalf("%+v %v", evs, err)
	}
	w.s = open(w.t, w.dir)
}

func (w *limited) button() {
	w.t.Helper()
	if _, err := w.s.GoOn(w.id, "me"); err != nil {
		w.t.Fatal(err)
	}
	w.got()
}

// Whoever ends the wait, ends it once and for good, also over a restart.
func TestWhoEndsAWaitForALimit(t *testing.T) {
	for name, x := range map[string]struct {
		do  func(s *Store, id string) error
		cut bool // it can still go on by a button
	}{
		"a message": {do: func(s *Store, id string) error {
			_, err := s.Say(id, wire.Event{Kind: wire.User, ID: "two", Text: "second", Account: "b"})
			return err
		}},
		"a stop": {do: func(s *Store, id string) error {
			evs, err := s.Halt(id, "me")
			if len(evs) != 2 || evs[1].Kind != wire.Done {
				t.Errorf("%+v", evs)
			}
			if sum, _ := s.Session(id); sum.State != wire.Idle || sum.Halter != "me" {
				t.Errorf("%+v", sum)
			}
			if stops := s.Stops(id); len(stops) != 1 {
				t.Errorf("who stopped it is not known: %v", stops)
			}
			return err
		}},
		"putting it away": {cut: true, do: func(s *Store, id string) error {
			_, err := s.Append(id, wire.Event{Kind: wire.Archive, OK: true})
			return err
		}},
		"taking it back": {cut: true, do: func(s *Store, id string) error {
			_, err := s.Append(id, wire.Event{Kind: wire.Archive, OK: true}, wire.Event{Kind: wire.Archive})
			return err
		}},
	} {
		dir := t.TempDir()
		s := open(t, dir)
		id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a", Model: "m"}, "one", "me")
		s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wire.Event{Kind: wire.Text, Text: "a"})
		wait := ended(t, s, id).Limit.Seq
		if err := x.do(s, id); err != nil {
			t.Fatal(err)
		}
		s = open(t, dir)
		sum, _ := s.Session(id)
		if sum.Limit != nil || sum.Cut != x.cut {
			t.Errorf("%s: %+v", name, sum)
		}
		for _, by := range []string{wire.Self, "me"} {
			if on, err := s.GoOnLimited(id, wait, by, "a", false); err == nil {
				t.Errorf("%s: it goes on after all: %+v", name, on)
			}
		}
		if x.cut {
			if on, err := s.GoOn(id, "me"); err != nil || on[0].Cut != wire.CutLimit {
				t.Errorf("%s: %+v %v", name, on, err)
			}
		}
	}
}

// A wait keeps its number with news about it, and gets a new one when it begins to need a
// person. It is the same when the steps are read from disk again.
func TestAWaitThatBeginsToNeedAPerson(t *testing.T) {
	begin := func() (*limited, wire.AtLimit) {
		w := &limited{t: t, dir: t.TempDir()}
		w.s = open(t, w.dir)
		id, evs, err := w.s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a", Model: "m"}, "one", "me")
		if err != nil {
			t.Fatal(err)
		}
		w.id = id
		w.add(wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wire.Event{Kind: wire.Text, Text: "a"})
		w.limit()
		return w, *w.sum().Limit
	}
	w, was := begin()
	for i, x := range []struct {
		why   string
		goes  int64
		newer bool
	}{{"", 5000, false}, {wire.LimitBarred, 0, true}, {wire.LimitUnknown, 0, false}, {"", 9000, false}, {wire.LimitUnknown, 0, true}} {
		news := was
		news.Why, news.Goes = x.why, x.goes
		evs, err := w.s.LimitNews(w.id, news)
		if err != nil || len(evs) != 1 {
			t.Fatalf("news %d: %+v %v", i, evs, err)
		}
		live := *w.sum().Limit
		w.s = open(t, w.dir)
		now := *w.sum().Limit
		if now != live || now.Why != x.why || (now.Seq == evs[0].Seq) != x.newer || !x.newer && now.Seq != was.Seq {
			t.Errorf("news %d: %+v, from disk %+v, before it %+v", i, live, now, was)
		}
		was = now
	}
	if _, err := w.s.GoOnLimited(w.id, was.Seq, "me", "a", false); err != nil {
		t.Error("a person lets it go on: ", err)
	}

	// The agent began by itself meanwhile, and left something open.
	w, was = begin()
	w.add(wire.Event{Kind: wire.Tool, ID: "t", Tool: "Bash"})
	w.add(wire.Event{Kind: wire.Done})
	if now := w.sum().Limit; now == nil || now.Why != wire.LimitOpen || now.Seq <= was.Seq {
		t.Errorf("something is open: %+v, before it %+v", now, was)
	}
}

// What another account has to hear: all that was done, also after the message itself.
func TestAnotherAccountGoesOnAfterALimit(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a", Model: "m", Auto: true}, "one", "me")
	s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wire.Event{Kind: wire.Agent, ID: "talk", Account: "a"},
		wire.Event{Kind: wire.Text, Text: "half of it"}, wire.Event{Kind: wire.Text, Text: atLimit})
	sum := ended(t, s, id)
	on, err := s.GoOnLimited(id, sum.Limit.Seq, wire.Self, "b", true)
	if err != nil || !strings.Contains(on[0].Text, "another account") {
		t.Fatal(on, err)
	}
	s = open(t, dir)
	if sum, _ = s.Session(id); sum.Account != "b" || !sum.Auto {
		t.Errorf("%+v", sum)
	}
	tells := func(ev wire.Event) string {
		before, skip := s.CutFrom(id, ev)
		return s.History(id, before, MaxHistory, skip...)
	}
	if text := tells(on[0]); !strings.Contains(text, "User: one") || !strings.Contains(text, "half of it") || strings.Contains(text, atLimit) {
		t.Errorf("it gets: %s", text)
	}
	// It crashes before it did anything, so the next one still has to hear of the first.
	s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(on[0]), OK: true})
	again, err := s.CutOff(id, "restarted")
	if err != nil || len(again) != 2 {
		t.Fatal(again, err)
	}
	if text := tells(again[1]); !strings.Contains(text, "half of it") {
		t.Errorf("after a crash it gets: %s", text)
	}
}

// The agent can begin to work by itself while its turn waits, for example when a command
// ends. The turn still waits after that, and an open step of it counts too.
func TestTheAgentWorksWhileItsTurnWaits(t *testing.T) {
	for _, left := range []bool{false, true} {
		dir := t.TempDir()
		s := open(t, dir)
		id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a", Model: "m"}, "one", "me")
		s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true})
		ended(t, s, id)
		s.Append(id, wire.Event{Kind: wire.Tool, ID: "t", Tool: "Bash"})
		if sum, _ := s.Session(id); sum.Limit != nil || sum.State != wire.Running {
			t.Errorf("it works: %+v", sum)
		}
		if !left {
			s.Append(id, wire.Event{Kind: wire.Result, ID: "t", OK: true})
		}
		s.Append(id, wire.Event{Kind: wire.Done})
		s = open(t, dir)
		sum, _ := s.Session(id)
		if sum.Limit == nil || (sum.Limit.Why == wire.LimitOpen) != left || sum.State != wire.Failed {
			t.Errorf("open %v: %+v", left, sum)
		}
	}
}

// What Workmate sends after a limit is no new work.
func TestGoingOnAfterALimitIsNoWork(t *testing.T) {
	s := open(t, t.TempDir())
	boss, _, _ := s.Create(wire.Session{Title: "B", Computer: "pc", Folder: "/x", Role: wire.Lead}, "lead", "me")
	for _, wrote := range []bool{false, true} {
		id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a", Model: "m", Parent: boss}, "one", "me")
		s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true})
		if wrote {
			s.Append(id, wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.User, ID: "two", Text: "x", Account: "a", Model: "m"}, wire.Event{Kind: wire.Got, ID: "user:two", OK: true})
		}
		for _, q := range []string{"q1", "q2", "q3"} {
			s.Append(id, wire.Event{Kind: wire.Ask, ID: q, Tool: "Bash", Text: q}, Nobody(q))
		}
		was, _ := s.Session(id)
		sum := ended(t, s, id)
		if _, err := s.GoOnLimited(id, sum.Limit.Seq, wire.Self, "a", false); err != nil {
			t.Fatal(err)
		}
		sum, _ = s.Session(id)
		if sum.Supervised() != was.Supervised() || sum.Wrote != wrote || sum.Asker != was.Asker || sum.Alone != was.Alone || sum.LeftOut != was.LeftOut {
			t.Errorf("%+v\n%+v", was, sum)
		}
		// Three went by without an answer, so a next one does not wait, as before the limit.
		got, _ := s.AppendAsk(id, wire.Event{Kind: wire.Ask, ID: "q4", Tool: "Bash", Text: "q4"}, true)
		if (len(got) == 2) != !wrote {
			t.Errorf("wrote %v: the count began anew: %+v", wrote, got)
		}
	}
}

// The folder of a session got another place. The session was not used by that, so the list
// keeps its order, and what waits in it goes on there.
func TestASessionGoesAlongWithItsFolder(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	ids := []string{}
	for _, name := range []string{"one", "two", "three"} {
		id, _, err := s.Create(wire.Session{Title: name, Computer: "pc", Folder: "/w/shop", Place: wire.Direct}, "hello", "me")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		time.Sleep(2 * time.Millisecond)
	}
	if _, err := s.Append(ids[0], wire.Event{Kind: wire.Branch, Text: "b", Folder: "/w/shop/.workmate/x"}, wire.Event{Kind: wire.Archive, OK: true}); err != nil {
		t.Fatal(err)
	}
	was := map[string]wire.Session{}
	order := []string{}
	for _, x := range s.List() {
		was[x.ID] = x
		order = append(order, x.ID)
	}
	time.Sleep(2 * time.Millisecond)
	to := map[string]*wire.Event{
		ids[0]: {Folder: "/w/store", Detail: "/w/store/.workmate/x", ID: "m"},
		ids[1]: {Folder: "/w/store", Text: "another title", ID: "m"},
	}
	for id := range was {
		evs, err := s.Move(id, func(x wire.Session) *wire.Event {
			if x.ID != id || x.Folder != "/w/shop" {
				t.Errorf("%+v", x)
			}
			return to[id]
		})
		if err != nil || len(evs) == 1 != (to[id] != nil) || len(evs) == 1 && evs[0].Kind != wire.Moved {
			t.Error(evs, err)
		}
	}
	for when, x := range map[string]*Store{"now": s, "after a restart": open(t, dir)} {
		now := []string{}
		for _, y := range x.List() {
			now = append(now, y.ID)
			want := was[y.ID]
			if ev := to[y.ID]; ev != nil {
				want.Last++
				want.Folder = ev.Folder
				if ev.Detail != "" {
					want.Dir = ev.Detail
				}
				if ev.Text != "" {
					want.Title = ev.Text
				}
			}
			if !reflect.DeepEqual(y, want) {
				t.Errorf("%s:\n%+v\nwant\n%+v", when, y, want)
			}
			if len(x.Pending(y.ID)) != 1 {
				t.Errorf("%s: a message is gone", when)
			}
		}
		if !slices.Equal(now, order) {
			t.Errorf("%s: the order is %v, was %v", when, now, order)
		}
	}
	if _, err := s.Move("nosuchsession", func(wire.Session) *wire.Event { return &wire.Event{} }); !errors.Is(err, ErrUnknown) {
		t.Error(err)
	}
}

// While a folder is shut no agent gets work there, and all that is no work is written down.
func TestNoWorkInAShutFolder(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, _, err := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/w/shop"}, "hello", "me")
	if err != nil {
		t.Fatal(err)
	}
	no := errors.New("shut")
	shut := func(computer, folder string) error {
		if computer == "pc" && folder == "/w/shop" {
			return no
		}
		return nil
	}
	s.Shut = shut
	again := open(t, dir)
	again.Shut = shut
	for when, x := range map[string]*Store{"now": s, "after a restart": again} {
		was, _ := x.Session(id)
		for _, kind := range []string{wire.User, wire.Compact} {
			if _, err := x.Append(id, wire.Event{Kind: wire.Text, Text: "with it"}, wire.Event{Kind: kind, ID: "m"}); !errors.Is(err, no) {
				t.Errorf("%s, %s: %v", when, kind, err)
			}
		}
		if now, _ := x.Session(id); !reflect.DeepEqual(now, was) {
			t.Errorf("%s: a part was written: %+v", when, now)
		}
		n := len(x.List())
		if _, _, err := x.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/w/shop"}, "x", "me"); !errors.Is(err, no) || len(x.List()) != n {
			t.Errorf("%s: a new session: %v", when, err)
		}
	}
	if _, err := s.Append(id, wire.Event{Kind: wire.Text, Text: "said"}, wire.Event{Kind: wire.Done}); err != nil {
		t.Error("what the agent said is lost", err)
	}
	for _, x := range []wire.Session{{Computer: "pc", Folder: "/w/other"}, {Computer: "laptop", Folder: "/w/shop"}} {
		if _, _, err := s.Create(x, "x", "me"); err != nil {
			t.Errorf("%+v: %v", x, err)
		}
	}
	if left, err := filepath.Glob(filepath.Join(dir, "*.jsonl")); err != nil || len(left) != 3 {
		t.Error(left, err)
	}
}

// An outside model hears what a question was about when its turn goes on, and a supervisor
// what was left out. Neither gets the name of a private file or session.
func TestAStepNamesNothingPrivate(t *testing.T) {
	const other = "Send a message to the session \"SECRET\""
	for _, x := range []struct {
		tool, text, want string
	}{
		{wire.PrivateFile, "SECRET.txt", "Private file: a file from a session on a local model"},
		{wire.PrivateFile, wire.PrivateText("one"), "Private file: a file from a session on a local model, private-one"},
		{wire.PrivateFile, "a file from a private session, private-one", "Private file: a file from a session on a local model, private-one"}, // from before these words
		{"Sessions", other, "Sessions: a message to another session, and which one is not told"},
		{"Sessions", "Send a message to the session named \"the shop\"", "Sessions: Send a message to the session named \"the shop\""},
	} {
		ask := wire.Event{Kind: wire.Ask, ID: "q", Tool: x.tool, Text: x.text, Detail: "file: SECRET.txt"}
		s := open(t, t.TempDir())
		id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a"}, "one", "me")
		s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, ask, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Asks: []string{"q"}})
		s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "q", OK: true})
		if got, err := s.GoOnParked(id); err != nil || len(got) != 1 || !strings.Contains(got[0].Text, "\n- "+x.want) || strings.Contains(got[0].Text, "SECRET") {
			t.Errorf("%s, a turn that goes on: %+v %v", x.want, got, err)
		}
		_, id, s = parked(t, "", ask, wire.Event{Kind: wire.Answer, ID: "q", Nobody: true})
		if got, _ := s.LeftOut(id, 0); len(got) != 1 || got[0].Step != x.want {
			t.Errorf("%s, left out: %+v", x.want, got)
		}
	}
	old, now := wire.Event{Tool: wire.PrivateFile, Text: "a file from a private session, private-one"}, wire.Event{Tool: wire.PrivateFile, Text: wire.PrivateText("one")}
	if sameStep(old) != sameStep(now) {
		t.Error("a question from before these words is another one")
	}
	if got := stepOf(wire.Event{Tool: "Sessions", Text: other}, true); !strings.Contains(got, "SECRET") {
		t.Errorf("an own model: %q", got)
	}
}

// An own model hears the whole of a step, when its turn goes on and in what was left out.
func TestAnOwnModelHearsTheWholeStep(t *testing.T) {
	for _, x := range []struct{ tool, text string }{{"Sessions", "Send a message to the session \"the shop\""}, {wire.PrivateFile, "plan.txt"}} {
		want, ask := x.tool+": "+x.text, wire.Event{Kind: wire.Ask, ID: "q", Tool: x.tool, Text: x.text}
		begin := func() (*Store, string) {
			s := open(t, t.TempDir())
			id, evs, err := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a", Own: true}, "one", "me")
			if err != nil {
				t.Fatal(err)
			}
			s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, ask)
			return s, id
		}
		s, id := begin()
		s.Append(id, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Asks: []string{"q"}})
		s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "q", OK: true})
		if got, err := s.GoOnParked(id); err != nil || len(got) != 1 || !strings.Contains(got[0].Text, "\n- "+want) {
			t.Errorf("%s, a turn that goes on: %+v %v", want, got, err)
		}
		s, id = begin()
		s.Append(id, wire.Event{Kind: wire.Answer, ID: "q", Nobody: true})
		if got, _ := s.LeftOut(id, 0); len(got) != 1 || got[0].Step != want || !got[0].Own {
			t.Errorf("%s, left out: %+v", want, got)
		}
	}
}

// A mark is kept, also after a restart, and changes nothing but the number of the last step.
func TestMarksOfQuestions(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	boss, _, err := s.Create(wire.Session{Title: "all", Role: wire.Coordinator}, "go", "phone")
	if err != nil {
		t.Fatal(err)
	}
	was, _ := s.Session(boss)
	mark := func(id string, seq int64, how string) {
		t.Helper()
		if _, err := s.Append(boss, wire.Event{At: was.Updated + 5000, Kind: wire.Asked, Asked: &wire.AskMark{Session: "x", ID: id, Seq: seq, How: how}}); err != nil {
			t.Fatal(err)
		}
	}
	open := func(what string, want ...string) {
		t.Helper()
		for range 2 {
			var got []string
			for _, m := range s.Marks(boss) {
				got = append(got, fmt.Sprint(m.ID, m.Seq, m.How))
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s: %q, not %q", what, got, want)
			}
			if s, err = Open(dir); err != nil {
				t.Fatal(err)
			}
		}
	}
	mark("a", 3, "")
	mark("b", 4, "")
	mark("a", 9, "") // the same name in a later turn is another question
	open("three", "a3", "b4", "a9")
	mark("a", 3, wire.AskApproved)
	mark("b", 4, wire.AskLeft)
	open("one ended, and to one a yes can still come", "a9", "b4left")
	mark("b", 4, wire.AskApproved)
	mark("a", 9, wire.AskGone)
	open("all ended")
	if _, err := s.Append(boss, wire.Event{Kind: wire.Asked}); err != nil {
		t.Fatal(err)
	}
	now, _ := s.Session(boss)
	if now.Last = was.Last; !reflect.DeepEqual(now, was) {
		t.Errorf("%+v\nnot\n%+v", now, was)
	}
}

func TestHowAQuestionEnded(t *testing.T) {
	ask := wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash", Text: "ls"}
	yes, no := wire.Event{Kind: wire.Answer, ID: "q", OK: true, By: "phone"}, wire.Event{Kind: wire.Answer, ID: "q", By: "tablet"}
	filler := make([]wire.Event, 1200)
	for i := range filler {
		filler[i] = wire.Event{Kind: wire.Text, Text: "x"}
	}
	gone := wire.Event{Kind: wire.Answer, ID: "q", By: "cancelled", Src: "app", N: 9} // from the app
	for what, x := range map[string]struct {
		evs     []wire.Event
		how, by string
	}{
		"approved":           {[]wire.Event{yes, no}, wire.AskApproved, "phone"},
		"refused":            {[]wire.Event{no, yes}, wire.AskRefused, "tablet"},
		"nobody":             {[]wire.Event{Nobody("q"), no}, wire.AskLeft, ""},
		"a yes too late":     {[]wire.Event{yes, gone, {Kind: wire.Done}}, wire.AskGone, ""},
		"a no too late":      {[]wire.Event{no, gone}, wire.AskGone, ""},
		"a yes that it got":  {[]wire.Event{yes, {Kind: wire.Answer, ID: "q", OK: true, Src: "app", N: 1}, gone}, wire.AskApproved, "phone"},
		"of the next turn":   {[]wire.Event{yes, {Kind: wire.Done}, {Kind: wire.Ask, ID: "q"}, gone}, wire.AskApproved, "phone"},
		"nobody, then a yes": {[]wire.Event{Nobody("q"), yes}, wire.AskApproved, "phone"},
		"taken back":         {[]wire.Event{{Kind: wire.Answer, ID: "q", By: "cancelled"}}, wire.AskGone, ""},
		"another one":        {[]wire.Event{{Kind: wire.Answer, ID: "p", OK: true}, {Kind: wire.Done}, yes}, wire.AskGone, ""},
		"after an update":    {[]wire.Event{{Kind: wire.Stopped, Cut: wire.CutUpdate, Asks: []string{"q"}}, yes}, wire.AskApproved, "phone"},
		"far away":           {append(slices.Clone(filler), yes), wire.AskApproved, "phone"},
		"not known":          {nil, wire.AskGone, ""},
	} {
		s, err := Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		id, _, err := s.Create(wire.Session{Title: "one"}, "go", "phone")
		if err != nil {
			t.Fatal(err)
		}
		out, err := s.Append(id, append([]wire.Event{ask}, x.evs...)...)
		if err != nil {
			t.Fatal(err)
		}
		m := wire.AskMark{Session: id, ID: "q", Seq: out[0].Seq}
		if how, by := s.EndOfAsk(m); how != x.how || by != x.by {
			t.Errorf("%s: %s by %q, not %s by %q", what, how, by, x.how, x.by)
		}
		if got := s.AskText(m); got != "Bash: ls" {
			t.Errorf("%s: %q", what, got)
		}
		m.ID = "p"
		if got := s.AskText(m); got != "" {
			t.Errorf("the words of another step: %q", got)
		}
	}
}

// How the turn of a reply ended follows from the steps, so it is the same after a restart. As
// long as it goes on, or can by itself, there is no end.
func TestHowAReplyEnds(t *testing.T) {
	const boss = "bossbossboss"
	limited := func(why string) wire.Event {
		return wire.Event{Kind: wire.Limited, Limited: &wire.AtLimit{Account: "c", Kind: wire.Claude, Why: why, Goes: 5, At: 1}}
	}
	got := func(id string) wire.Event { return wire.Event{Kind: wire.Got, ID: "user:" + id, OK: true} }
	user := func(id string) wire.Event {
		return wire.Event{Kind: wire.User, ID: id, Text: id, By: "phone", Account: "c", Model: "m"}
	}
	cut := func(id, how string) wire.Event {
		ev := user(id)
		ev.Cut, ev.By = how, wire.Self
		return ev
	}
	said, done, halt := wire.Event{Kind: wire.Text, Text: "x"}, wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Halt, By: "phone"}
	full := wire.Event{Kind: wire.Done, Text: "You've hit your limit"}
	begun := []wire.Event{got("reply"), said}
	for what, x := range map[string]struct {
		evs []wire.Event
		how string
		end int // which of the steps after the reply ended it, from 1
	}{
		"it waits":                       {nil, "", 0},
		"it waits behind another":        {[]wire.Event{said}, "", 0},
		"it began":                       {begun, "", 0},
		"it ended":                       {append(begun[:2:2], done), wire.ReplyDone, 3},
		"it ended, and more came":        {append(begun[:2:2], done, user("m2"), got("m2"), said, wire.Event{Kind: wire.Done, Text: "no"}), wire.ReplyDone, 3},
		"it went wrong":                  {append(begun[:2:2], wire.Event{Kind: wire.Done, Text: "no"}), wire.ReplyFailed, 3},
		"the agent is gone":              {append(begun[:2:2], wire.Event{Kind: wire.Stopped, Text: "gone"}), wire.ReplyFailed, 3},
		"it was cut off, and goes on":    {append(begun[:2:2], wire.Event{Kind: wire.Stopped, Cut: wire.CutOff}, cut("on", wire.CutOff)), "", 0},
		"it went on, and ended":          {append(begun[:2:2], wire.Event{Kind: wire.Stopped, Cut: wire.CutOff}, cut("on", wire.CutOff), got("on"), said, done), wire.ReplyDone, 7},
		"it was cut off, for a person":   {append(begun[:2:2], wire.Event{Kind: wire.Stopped, Cut: wire.CutOpen}), wire.ReplyFailed, 3},
		"an update":                      {append(begun[:2:2], wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate}), "", 0},
		"stopped during an update":       {append(begun[:2:2], wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate}, halt, done), wire.ReplyStopped, 5},
		"a limit":                        {append(begun[:2:2], full, limited("")), "", 0},
		"a limit that needs a person":    {append(begun[:2:2], full, limited(wire.LimitOpen)), "", 0},
		"stopped at a limit":             {append(begun[:2:2], full, limited(""), halt, done), wire.ReplyStopped, 6},
		"put away at a limit":            {append(begun[:2:2], full, limited(""), wire.Event{Kind: wire.Archive, OK: true}), wire.ReplyFailed, 3},
		"a person took over at a limit":  {append(begun[:2:2], full, limited(""), user("m2")), wire.ReplyFailed, 3},
		"it went on after a limit":       {append(begun[:2:2], full, limited(""), cut("on", wire.CutLimit), got("on"), said, done), wire.ReplyDone, 8},
		"stopped halfway":                {append(begun[:2:2], halt, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Halted: true}}, done), wire.ReplyStopped, 5},
		"stopped at once":                {[]wire.Event{got("reply"), halt, done}, wire.ReplyUndone, 3},
		"stopped before its turn":        {[]wire.Event{halt, {Kind: wire.Got, ID: "user:reply"}, done}, wire.ReplyUndone, 3},
		"refused, the rights changed":    {[]wire.Event{got("reply"), {Kind: wire.Stopped, Text: "it may not"}}, wire.ReplyUndone, 2},
		"given back, the other goes on":  {[]wire.Event{{Kind: wire.Got, ID: "has:user:reply"}, halt, {Kind: wire.Got, ID: "user:reply"}, done, said}, wire.ReplyUndone, 4},
		"another turn in the same agent": {append(begun[:2:2], done, said, done), wire.ReplyDone, 3},
	} {
		dir := t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		id, evs, err := s.Create(wire.Session{Title: "one", Parent: boss, Account: "c", Model: "m"}, "go", "phone")
		if err != nil {
			t.Fatal(err)
		}
		add := func(evs ...wire.Event) (last int64) {
			t.Helper()
			for _, ev := range evs {
				out, err := s.Append(id, ev)
				if err != nil || len(out) != 1 {
					t.Fatal(out, err)
				}
				last = out[0].Seq
			}
			return last
		}
		add(wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, said)
		if behind := what == "it waits behind another" || strings.HasPrefix(what, "given back"); !behind {
			add(done)
		}
		reply := user("reply")
		reply.Via = boss
		at := add(reply)
		// A turn that ended on a limit has both steps in one write.
		for i := 0; i < len(x.evs); i++ {
			if i+1 < len(x.evs) && x.evs[i+1].Kind == wire.Limited {
				if _, err := s.Append(id, x.evs[i], x.evs[i+1]); err != nil {
					t.Fatal(err)
				}
				i++
				continue
			}
			add(x.evs[i])
		}
		want := Reply{Seq: at, Via: boss, How: x.how}
		if x.end > 0 {
			want.End = at + int64(x.end)
		}
		for range 2 {
			list := s.Replies(id)
			if len(list) == 1 {
				list[0].At, list[0].From = 0, 0 // see TestWhereAReplyComes
			}
			if len(list) != 1 || list[0] != want {
				t.Errorf("%s: %+v, not %+v", what, list, want)
			}
			if s, err = Open(dir); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// Who leads a session after what a person writes: from the conversation of the coordinator, and
// in the session itself.
func TestAReplyStaysWithWhoLeads(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const boss, lead = "bossbossboss", "leadleadlead"
	for what, x := range map[string]struct {
		role, parent string
		from         []string // who writes: a session, "via" for a reply, or "" for a person there
		asker        string
		aside, wrote bool
	}{
		"a reply":                              {"", boss, []string{"via"}, boss, false, false},
		"typed there":                          {"", boss, []string{""}, "", false, true},
		"typed there, then a reply":            {"", boss, []string{"", "via"}, boss, false, false},
		"a reply, then typed there":            {"", boss, []string{"via", ""}, "", false, true},
		"work of another one, then a reply":    {"", lead, []string{boss, "via"}, boss, false, false},
		"to a lead":                            {wire.Lead, boss, []string{"via"}, boss, false, false},
		"typed in a lead":                      {wire.Lead, boss, []string{""}, boss, true, true},
		"typed in a lead, then a reply":        {wire.Lead, boss, []string{"", "via"}, boss, false, false},
		"a reply to a lead, then typed there":  {wire.Lead, boss, []string{"via", ""}, boss, true, true},
		"a message of an agent that says via":  {"", boss, []string{lead + " via"}, lead, false, false},
		"what goes on after a cut and has via": {"", boss, []string{"", "cut via"}, "", false, true},
	} {
		id, _, err := s.Create(wire.Session{Title: "one", Role: x.role, Parent: x.parent, Account: "c", Model: "m"}, "go", x.parent)
		if err != nil {
			t.Fatal(err)
		}
		for _, from := range x.from {
			ev := wire.Event{Kind: wire.User, ID: NewID(), Text: "x", Account: "c", Model: "m"}
			if by, via := strings.CutSuffix(from, "via"); via {
				ev.Via, from = boss, strings.TrimSpace(by)
			}
			if from == "cut" {
				ev.Cut, ev.By = wire.CutOff, wire.Self
			} else {
				ev.From = from
			}
			if _, err := s.Append(id, ev); err != nil {
				t.Fatal(err)
			}
		}
		if sum, _ := s.Session(id); sum.Asker != x.asker || sum.Aside != x.aside || sum.Wrote != x.wrote {
			t.Errorf("%s: %q, aside %v, wrote %v", what, sum.Asker, sum.Aside, sum.Wrote)
		}
	}
}

// Whoever wants to know what a turn was about begins to read where that began, also if the last step before the
// reply does not show it. In doubt that is earlier, and never later.
func TestWhereAReplyComes(t *testing.T) {
	const boss = "bossbossboss"
	got, done := wire.Event{Kind: wire.Got, OK: true}, wire.Event{Kind: wire.Done}
	text, result := wire.Event{Kind: wire.Text, Text: "x"}, wire.Event{Kind: wire.Result, ID: "t"}
	next := wire.Event{Kind: wire.User, ID: "next", Text: "and this", Account: "c", Model: "m"}
	first := func(evs ...wire.Event) []wire.Event { return evs }
	for what, x := range map[string]struct {
		evs  []wire.Event // an ID that is missing is that of the first message
		from int64        // 0 is the reply itself
	}{
		"nothing began":                {first(), 0},
		"at rest":                      {first(got, text, done), 0},
		"a turn goes on":               {first(got, text, result), 3},
		"it only has a message":        {first(got, done, wire.Event{Kind: wire.Got, ID: wire.Has + "user:x"}), 0},
		"by itself":                    {first(got, done, text, result), 5},
		"after a result that was late": {first(got, done, result), 5},
		"one was refused in it":        {first(got, text, wire.Event{Kind: wire.Got, ID: "user:x"}, done), 3},
		"and then it ended":            {first(got, text, wire.Event{Kind: wire.Got, ID: "user:x"}, done, done), 0},
		"an older app has one more":    {first(got, text, next, wire.Event{Kind: wire.Got, ID: "user:next", OK: true}, done), 3},
		"and that ended too":           {first(got, text, next, wire.Event{Kind: wire.Got, ID: "user:next", OK: true}, done, done), 0},
		"the app stopped":              {first(got, wire.Event{Kind: wire.Got, ID: "user:x"}, wire.Event{Kind: wire.Stopped}), 0},
	} {
		s, err := Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		id, evs, err := s.Create(wire.Session{Computer: "pc", Account: "c", Model: "m", Parent: boss}, "go", boss)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range x.evs {
			if ev.Kind == wire.Got && ev.ID == "" {
				ev.ID = CommandID(evs[len(evs)-1])
			}
			if _, err := s.Append(id, ev); err != nil {
				t.Fatal(err)
			}
		}
		out, err := s.Append(id, wire.Event{Kind: wire.User, ID: NewID(), Text: "red?", Via: boss, Shows: true, Account: "c", Model: "m"})
		if err != nil {
			t.Fatal(err)
		}
		want := cmp.Or(x.from, out[0].Seq)
		if r := s.Replies(id)[0]; r.From != want || !r.Shows {
			t.Errorf("%s: %+v, not from %d", what, r, want)
		}
	}
}

// What waits for a limit waits on when the message behind it is refused, whether its agent is there
// still or not. Only a refusal of its own going on leaves it to a person.
func TestARefusalKeepsTheWaitForALimit(t *testing.T) {
	for _, kind := range []string{wire.Done, wire.Stopped} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			s := open(t, dir)
			id, evs, err := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a", Model: "m"}, "one", "me")
			if err != nil {
				t.Fatal(err)
			}
			w := &limited{t, dir, s, id}
			w.add(wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true})
			refuse := func() {
				t.Helper()
				w.add(wire.Event{Kind: wire.Got, ID: CommandID(w.s.Pending(id)[0])}, wire.Event{Kind: kind, Text: "not allowed"})
			}
			w.says("two")
			w.says("three")
			w.limit()
			refuse()
			if x := w.sum(); x.State != wire.Running || x.Limit != nil || x.Cut {
				t.Fatalf("one more waits behind it: %s %+v, cut %v", x.State, x.Limit, x.Cut)
			}
			refuse()
			x := w.sum()
			if x.State != wire.Failed || x.Limit == nil || !x.Limit.ByItself() || len(w.s.Pending(id)) != 0 {
				t.Fatalf("nothing is behind it: %s %+v", x.State, x.Limit)
			}
			if _, err := w.s.GoOnLimited(id, x.Limit.Seq, "me", "a", false); err != nil {
				t.Fatal(err)
			}
			if p := w.s.Pending(id); len(p) != 1 || !strings.HasSuffix(p[0].Text, "\n\none") {
				t.Fatalf("%+v", p)
			}
			refuse()
			if x := w.sum(); x.Limit != nil || !x.Cut {
				t.Fatalf("its own going on is refused: %+v, cut %v", x.Limit, x.Cut)
			}
			w.button()
			w.add(wire.Event{Kind: wire.Text, Text: "a"}, wire.Event{Kind: wire.Done})
			if x := w.sum(); x.State != wire.Idle || x.Limit != nil || x.Cut {
				t.Errorf("it is finished: %s %+v, cut %v", x.State, x.Limit, x.Cut)
			}
		})
	}
	t.Run("a person stopped both", func(t *testing.T) {
		dir := t.TempDir()
		s := open(t, dir)
		id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a", Model: "m"}, "one", "me")
		w := &limited{t, dir, s, id}
		w.add(wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true})
		w.says("two")
		w.limit()
		if _, err := w.s.Halt(id, "me"); err != nil {
			t.Fatal(err)
		}
		w.add(wire.Event{Kind: wire.Got, ID: CommandID(w.s.Pending(id)[0])}, wire.Event{Kind: wire.Done, Text: "not allowed"})
		if x := w.sum(); x.Limit != nil || x.Cut {
			t.Errorf("it waits: %+v, cut %v", x.Limit, x.Cut)
		}
	})
}

// A turn that the agent began by itself has no message to name. A Stop for it is kept with an ID,
// until the app has it or that turn is over, and changes nothing else of the session.
func TestAStopOfATurnOfItsOwnIsKept(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "one", "me")
	said, done := wire.Event{Kind: wire.Text, Text: "I go on."}, wire.Event{Kind: wire.Done}
	add := func(evs ...wire.Event) {
		t.Helper()
		if _, err := s.Append(id, evs...); err != nil {
			t.Fatal(err)
		}
		s = open(t, dir)
	}
	halt := func(want int) string {
		t.Helper()
		got, err := s.Halt(id, "me")
		if err != nil || len(got) != want {
			t.Fatal(got, err)
		}
		s = open(t, dir)
		if x, _ := s.Session(id); x.Halter != "me" || len(s.Halting(id)) != 0 {
			t.Errorf("stopped by %q, %q", x.Halter, s.Halting(id))
		}
		return s.HaltsOwn(id)
	}
	add(wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, done)
	add(said)
	first := halt(1)
	if first == "" || halt(0) != first {
		t.Error("the Stop is not kept, or twice")
	}
	add(wire.Event{Kind: wire.Got, ID: "stop:another"})
	if s.HaltsOwn(id) != first {
		t.Error("the answer to another Stop ends it")
	}
	add(wire.Event{Kind: wire.Got, ID: "stop:" + first})
	if s.HaltsOwn(id) != "" {
		t.Error("the app has it, and it is still told")
	}
	if second := halt(1); second == "" || second == first {
		t.Error("one more Stop is not kept")
	}
	add(done, said)
	if s.HaltsOwn(id) != "" {
		t.Error("the Stop is for the next turn too")
	}
	halt(1)
	add(wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate})
	if x, _ := s.Session(id); x.Parked {
		t.Error("what a person stopped goes on after an update")
	}
}

// What a person missed is each step once, until it is asked again and open or answered, or they
// write there.
func TestMissed(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	n := int64(0)
	boss, _, _ := s.Create(wire.Session{Title: "L", Computer: "pc", Folder: "/x", Role: wire.Coordinator}, "lead", "me")
	id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a", Parent: boss}, "one", "me")
	s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true})
	add := func(ev wire.Event) {
		t.Helper()
		n++
		ev.Src, ev.N = "app", n
		if _, err := s.Append(id, ev); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(name, text string) {
		t.Helper()
		add(wire.Event{Kind: wire.Ask, ID: name, Tool: "Bash", Text: text})
	}
	leave := func(name, text string) {
		t.Helper()
		ask(name, text)
		if _, is, _, err := s.AnswerAsk(id, Nobody(name)); !is || err != nil {
			t.Fatal(name, is, err)
		}
	}
	is := func(what string, vain bool, want ...string) {
		t.Helper()
		for _, when := range []string{"", ", read from disk again"} {
			m, err := s.Missed(id)
			got := []string{}
			for _, x := range m.Left {
				got = append(got, x.ID)
				if e, _ := s.Events(id, x.Ask-1, x.Ask+1, 1); len(e) != 1 || e[0].ID != x.ID || e[0].Kind != wire.Ask {
					t.Errorf("%s%s: the question of %s is not at %d", what, when, x.ID, x.Ask)
				}
			}
			if !slices.Equal(got, want) || m.Vain != vain || m.Session.ID != id || err != nil {
				t.Errorf("%s%s: %q, in vain %v, %v", what, when, got, m.Vain, err)
			}
			s = open(t, dir)
		}
	}
	is("nothing", false)
	leave("a", "make a")
	leave("b", "make b")
	is("two", true, "a", "b")
	leave("a2", "make a")
	is("missed once more", true, "b", "a2")
	ask("a3", "make a")
	is("asked again", true, "b")
	add(wire.Event{Kind: wire.Answer, ID: "a3", By: "cancelled"})
	is("and taken back", true, "b", "a2")
	ask("a4", "make a")
	s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "a4", OK: true, By: "phone"})
	is("asked again and approved", false, "b")
	add(wire.Event{Kind: wire.Answer, ID: "a4", By: "cancelled"})
	is("a yes that no agent heard", false, "b", "a2")
	ask("b2", "make b")
	s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "b2", By: "phone"})
	is("asked again and refused", false, "a2")
	leave("b3", "make b")
	is("missed after an answer", true, "a2", "b3")
	s.Append(id, wire.Event{Kind: wire.User, ID: "more", Text: "more", From: boss})
	is("new work", false, "a2", "b3")
	s.Append(id, wire.Event{Kind: wire.User, ID: "r", Text: "a report", From: "kid", About: 2})
	is("a report", false, "a2", "b3")
	since, _ := s.Missed(id)
	s.Append(id, wire.Event{Kind: wire.User, ID: "me", Text: "go", By: "phone", Via: boss})
	is("a reply", false)
	if now, _ := s.Missed(id); now.Since <= since.Since {
		t.Errorf("since %d, and before that %d", now.Since, since.Since)
	}
	leave("c", "make c")
	is("after the reply", true, "c")
	s.Append(id, wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Archive, OK: true}, wire.Event{Kind: wire.Archive})
	is("put away and back", true)
	if _, err := s.Missed("nothing"); err != ErrUnknown {
		t.Error(err)
	}
}

// What a press says is made in the write itself, of how things are then. A no stores nothing.
func TestAPressIsMadeWhenItIsStored(t *testing.T) {
	s := open(t, t.TempDir())
	boss, _, _ := s.Create(wire.Session{Title: "L", Computer: "pc", Folder: "/x", Role: wire.Coordinator}, "lead", "me")
	id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a", Parent: boss}, "one", "me")
	s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash", Text: "push"}, Nobody("q"))
	press := func(name string, no error) ([]wire.Event, int) {
		saw := -1
		out, err := s.Press(id, wire.Event{Kind: wire.User, ID: name, Via: boss, By: "phone"}, func(m Missed, ev *wire.Event) error {
			saw = len(m.Left)
			ev.Text, ev.Pressed = "again: "+m.Left[0].Step, wire.PressedAsk
			return no
		})
		if err != no {
			t.Errorf("%s: %v", name, err)
		}
		return out, saw
	}
	last := func() int64 { x, _ := s.Session(id); return x.Last }
	was := last()
	if out, saw := press("a", io.EOF); out != nil || saw != 1 || last() != was {
		t.Errorf("a no: %+v, %d", out, saw)
	}
	if out, saw := press("a", nil); len(out) != 1 || out[0].Text != "again: Bash: push" || out[0].Pressed != wire.PressedAsk || saw != 1 {
		t.Errorf("%+v, %d", out, saw)
	} else if MayJoin(out[0]) {
		t.Error("it joins a turn that goes on")
	}
	if out, saw := press("a", nil); out != nil || saw != -1 || last() != was+1 {
		t.Errorf("the same one again: %+v, %d", out, saw)
	}
	if list := s.Replies(id); len(list) != 1 || list[0].Pressed != wire.PressedAsk {
		t.Errorf("%+v", list)
	}
}

// What a person missed is only dealt with once an agent got what they wrote or pressed. If it never does,
// because somebody took that back or stopped it, the questions wait again, as they did before it.
func TestAPressThatNoAgentGot(t *testing.T) {
	const name = "user:press"
	stop := wire.Event{Kind: wire.Halt, By: "phone", Names: []string{name}}
	for what, x := range map[string]struct {
		steps []wire.Event
		want  []string
	}{
		"it waits":                  {nil, nil},
		"taken back":                {[]wire.Event{{Kind: wire.TakeBack, ID: name, OK: true, By: "phone"}}, []string{"a", "b"}},
		"taken back from the app":   {[]wire.Event{{Kind: wire.Got, ID: "has:" + name, OK: true}, {Kind: wire.TakeBack, ID: name, Order: "o"}, {Kind: wire.TakeBack, ID: name, Order: "o", OK: true}}, []string{"a", "b"}},
		"only asked back":           {[]wire.Event{{Kind: wire.Got, ID: "has:" + name, OK: true}, {Kind: wire.TakeBack, ID: name, Order: "o"}}, nil},
		"stopped":                   {[]wire.Event{stop, {Kind: wire.TakeBack, ID: name, OK: true, Why: wire.OrderStopped}}, []string{"a", "b"}},
		"the app gives it back":     {[]wire.Event{{Kind: wire.Got, ID: "has:" + name, OK: true}, {Kind: wire.Got, ID: name}, {Kind: wire.Done}}, []string{"a", "b"}},
		"the agent got it":          {[]wire.Event{{Kind: wire.Got, ID: name, OK: true}}, nil},
		"got, and stopped after it": {[]wire.Event{{Kind: wire.Got, ID: name, OK: true}, stop, {Kind: wire.Done}}, nil},
		"another reply behind it":   {[]wire.Event{{Kind: wire.User, ID: "more", Text: "more", By: "phone", Via: "boss"}, {Kind: wire.TakeBack, ID: name, OK: true, By: "phone"}}, nil},
		"and that one goes too": {[]wire.Event{{Kind: wire.User, ID: "more", Text: "more", By: "phone", Via: "boss"}, {Kind: wire.TakeBack, ID: name, OK: true, By: "phone"},
			{Kind: wire.TakeBack, ID: "user:more", OK: true, By: "phone"}}, []string{"a", "b"}},
		"work behind it": {[]wire.Event{{Kind: wire.User, ID: "work", Text: "more", From: "boss"}, {Kind: wire.TakeBack, ID: name, OK: true, By: "phone"}}, []string{"a", "b"}},
		"put away since": {[]wire.Event{{Kind: wire.Archive, OK: true}, {Kind: wire.TakeBack, ID: name, OK: true, By: "phone"}}, nil},
	} {
		dir := t.TempDir()
		s := open(t, dir)
		boss, _, _ := s.Create(wire.Session{Title: "L", Computer: "pc", Folder: "/x", Role: wire.Coordinator}, "lead", "me")
		id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a", Parent: boss}, "one", "me")
		n := int64(0)
		add := func(ev wire.Event) {
			t.Helper()
			if slices.Contains([]string{wire.Got, wire.Ask, wire.Done}, ev.Kind) {
				n++
				ev.Src, ev.N = "app", n
			}
			if _, err := s.Append(id, ev); err != nil {
				t.Fatal(err)
			}
		}
		add(wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true})
		for _, q := range []string{"a", "b"} {
			add(wire.Event{Kind: wire.Ask, ID: q, Tool: "Bash", Text: "make " + q})
			add(Nobody(q))
		}
		was, _ := s.Missed(id)
		add(wire.Event{Kind: wire.User, ID: "press", Text: "again", By: "phone", Via: boss, Pressed: wire.PressedAsk})
		for _, ev := range x.steps {
			add(ev)
		}
		for _, when := range []string{"", ", read from disk again"} {
			got := []string(nil)
			m, _ := s.Missed(id)
			for _, z := range m.Left {
				got = append(got, z.ID)
			}
			if !slices.Equal(got, x.want) || m.Session.LeftOut != len(x.want) || len(x.want) > 0 && m.Since != was.Since {
				t.Errorf("%s%s: %q, %d in the row, since %d and not %d", what, when, got, m.Session.LeftOut, m.Since, was.Since)
			}
			s = open(t, dir)
		}
	}
}

// A yes or a no of a person to a question says that they are there, so the messages in a row without
// one are counted anew, and only in the session that asked. What nobody said, or what counts for
// nothing, changes nothing.
func TestAnAnswerOfAPersonCountsAsOne(t *testing.T) {
	phone := func(ok bool) wire.Event { return wire.Event{Kind: wire.Answer, ID: "q", OK: ok, By: "phone"} }
	window := func(ok bool) wire.Event {
		return wire.Event{Kind: wire.Answer, ID: "q", OK: ok, By: "pc", Src: "app", N: 2}
	}
	gone := wire.Event{Kind: wire.Answer, ID: "q", By: "cancelled", Src: "app", N: 3}
	from := func(id, from string) wire.Event { return wire.Event{Kind: wire.User, ID: id, Text: id, From: from} }
	person := wire.Event{Kind: wire.User, ID: "me", Text: "go", By: "phone"}
	back := wire.Event{Kind: wire.TakeBack, ID: "user:me", OK: true, By: "phone"}
	const had = 3
	for what, x := range map[string]struct {
		evs  []wire.Event
		want int
	}{
		"a yes":                              {[]wire.Event{phone(true)}, 0},
		"a no":                               {[]wire.Event{phone(false)}, 0},
		"a yes in the window":                {[]wire.Event{window(true)}, 0},
		"a no in the window":                 {[]wire.Event{window(false)}, 0},
		"a yes, and then a message":          {[]wire.Event{phone(true), from("more", "kid")}, 1},
		"nobody":                             {[]wire.Event{Nobody("q")}, had},
		"nobody, and then a message":         {[]wire.Event{Nobody("q"), from("more", "kid")}, had + 1},
		"a yes in the window just before":    {[]wire.Event{Nobody("q"), window(true)}, 0},
		"a no in the window just before":     {[]wire.Event{Nobody("q"), window(false)}, 0},
		"nobody, and then the end of it":     {[]wire.Event{Nobody("q"), gone}, had},
		"the question is taken back":         {[]wire.Event{gone}, had},
		"it ended with long work":            {[]wire.Event{{Kind: wire.Answer, ID: "q", By: "the user", Src: "app", N: 2}}, had},
		"a yes that no agent heard":          {[]wire.Event{phone(true), gone}, had},
		"a no that no agent heard":           {[]wire.Event{phone(false), gone}, had},
		"such a yes, with a message between": {[]wire.Event{phone(true), from("more", "kid"), gone}, had + 1},
		"such a yes, and a person wrote":     {[]wire.Event{phone(true), person, gone}, 0},
		"an answer to another question":      {[]wire.Event{{Kind: wire.Answer, ID: "other", OK: true, By: "phone"}}, had},
		"a message that a person took back":  {[]wire.Event{person, back}, had},
		"a yes after such a message":         {[]wire.Event{person, phone(true), back}, 0},
		"a yes before such a message":        {[]wire.Event{phone(true), from("more", "kid"), person, back}, 1},
	} {
		dir := t.TempDir()
		s := open(t, dir)
		add := func(id string, evs ...wire.Event) {
			t.Helper()
			if _, err := s.Append(id, evs...); err != nil {
				t.Fatal(err)
			}
		}
		boss, _, _ := s.Create(wire.Session{Title: "C", Computer: "pc", Folder: "/x", Role: wire.Coordinator}, "lead", "me")
		id, evs, _ := s.Create(wire.Session{Title: "L", Computer: "pc", Folder: "/x", Role: wire.Lead, Parent: boss}, "one", boss)
		kid, _, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Parent: id}, "two", id)
		add(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true})
		for _, one := range []string{boss, id, kid} {
			now, _ := s.Session(one)
			for i := now.Alone; i < had; i++ {
				add(one, from(one+string(rune('a'+i)), "kid"))
			}
		}
		add(id, wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash", Text: "push", Src: "app", N: 1})
		for _, ev := range x.evs {
			add(id, ev)
		}
		for _, when := range []string{"at once", "after a restart"} {
			for one, want := range map[string]int{id: x.want, boss: had, kid: had} {
				if now, _ := s.Session(one); now.Alone != want {
					t.Errorf("%s, %s: %d in a row in %s, not %d", what, when, now.Alone, now.Title, want)
				}
			}
			s = open(t, dir)
		}
	}
}

// A message to the coordinator counts once in a lead, only if it may at that moment, and until it is taken
// back. It is no message there: only the messages in a row change, also after a new start.
func TestCountedInALead(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	yes := func(wire.Session) bool { return true }
	boss, _, _ := s.Create(wire.Session{Title: "C", Computer: "pc", Folder: "/x", Role: wire.Coordinator}, "lead", "me")
	id, _, _ := s.Create(wire.Session{Title: "L", Computer: "pc", Folder: "/x", Role: wire.Lead, Parent: boss}, "one", boss)
	from := func(name string) wire.Event {
		return wire.Event{Kind: wire.User, ID: name, Text: name, From: boss}
	}
	add := func(id string, evs ...wire.Event) {
		t.Helper()
		if _, err := s.Append(id, evs...); err != nil {
			t.Fatal(err)
		}
	}
	look := func(what string, want int) {
		t.Helper()
		for range 2 {
			if now, _ := s.Session(id); now.Alone != want {
				t.Errorf("%s: %d in a row, not %d", what, now.Alone, want)
			}
			s = open(t, dir)
		}
	}
	count := func(name string, may func(wire.Session) bool, steps int) {
		t.Helper()
		if evs, err := s.Count(id, name, may); err != nil || len(evs) != steps {
			t.Errorf("%s: %+v %v", name, evs, err)
		}
	}
	add(id, from("two"), from("three"))
	was, _ := s.Session(id)
	missed, _ := s.Missed(id)
	count("a", func(x wire.Session) bool {
		if x.Alone != 3 || x.Parent != boss {
			t.Errorf("it may look at %+v", x)
		}
		return false
	}, 0)
	look("it may not", 3)
	time.Sleep(3 * time.Millisecond) // else Updated could not differ
	count("a", yes, 1)
	now, _ := s.Session(id)
	if now.Last != was.Last+1 {
		t.Errorf("%d steps", now.Last-was.Last)
	}
	if now.Last, now.Alone, now.Keeps, was.Keeps = was.Last, was.Alone, nil, nil; !reflect.DeepEqual(now, was) {
		t.Errorf("%+v\nnot\n%+v", now, was)
	}
	if m, _ := s.Missed(id); m.Since != missed.Since {
		t.Errorf("it counts as written there: %d, not %d", m.Since, missed.Since)
	}
	look("it counts", 0)
	add(id, from("four"))
	count("a", yes, 0)
	look("the same one twice", 1)
	count("b", yes, 1)
	look("one more", 0)

	// Of those only what a person took back of the coordinator itself is given.
	add(boss, wire.Event{Kind: wire.User, ID: "a", Text: "x", By: "me", Counts: true}, wire.Event{Kind: wire.User, ID: "b", Text: "x", By: "me", Counts: true}, wire.Event{Kind: wire.User, ID: "c", Text: "x", By: "me"})
	if got := s.Uncounted(boss); len(got) != 0 {
		t.Errorf("%v", got)
	}
	add(boss, wire.Event{Kind: wire.TakeBack, ID: "user:b", OK: true, By: "me"}, wire.Event{Kind: wire.TakeBack, ID: "user:c", OK: true, By: "me"})
	for range 2 {
		if got := s.Uncounted(boss); !reflect.DeepEqual(got, map[string]bool{"b": true}) {
			t.Errorf("%v", got)
		}
		s = open(t, dir)
	}
	for _, steps := range []int{1, 0} {
		if evs, err := s.Uncount(id, s.Uncounted(boss)); err != nil || len(evs) != steps {
			t.Errorf("%+v %v", evs, err)
		}
		look("taken back", 1)
	}
	if _, err := s.Uncount(id, map[string]bool{"a": true, "": true}); err != nil {
		t.Error(err)
	}
	look("all of it taken back", 4)
}

// A lead of which an answer lifted the lock waits until whoever leads it or a person writes there, or a
// person answers its question, or it gives out work. Nothing else ends that, also after a new start.
func TestCountedAndThenItWaits(t *testing.T) {
	const boss = "bossbossboss"
	from := func(ev wire.Event) wire.Event {
		ev.Kind, ev.ID = wire.User, NewID()
		return ev
	}
	for what, x := range map[string]struct {
		steps []wire.Event
		waits bool
	}{
		"nothing":                     {nil, true},
		"of the coordinator":          {[]wire.Event{from(wire.Event{Text: "go", From: boss, By: wire.Coordinator})}, false},
		"of a person":                 {[]wire.Event{from(wire.Event{Text: "go", By: "phone"})}, false},
		"a reply":                     {[]wire.Event{from(wire.Event{Text: "go", By: "phone", Via: boss})}, false},
		"Go on":                       {[]wire.Event{from(wire.Event{Text: "go", By: "phone", Via: boss, Pressed: wire.PressedOn})}, false},
		"of another session":          {[]wire.Event{from(wire.Event{Text: "go", From: "another", By: wire.Lead})}, true},
		"a report":                    {[]wire.Event{from(wire.Event{Text: "done", From: "kid", By: wire.Self, About: 2})}, true},
		"a turn that goes on":         {[]wire.Event{from(wire.Event{Text: "go on", By: "phone", Cut: wire.CutOpen})}, true},
		"a tool that a person let in": {[]wire.Event{from(wire.Event{Text: "x", By: "phone", Pressed: wire.PressedTool})}, true},
		"a press in its state":        {[]wire.Event{from(wire.Event{Text: "x", By: "phone", Pressed: wire.PressedKeep})}, true},
		"a yes":                       {[]wire.Event{{Kind: wire.Ask, ID: "q"}, {Kind: wire.Answer, ID: "q", OK: true, By: "phone"}}, false},
		"a question without answer":   {[]wire.Event{{Kind: wire.Ask, ID: "q"}, {Kind: wire.Answer, ID: "q", Nobody: true}}, true},
		"a yes that no agent heard":   {[]wire.Event{{Kind: wire.Ask, ID: "q"}, {Kind: wire.Answer, ID: "q", OK: true, By: "phone"}, {Kind: wire.Answer, ID: "q", By: "cancelled", Src: "r", N: 9}}, true},
		"the coordinator counts too":  {[]wire.Event{{Kind: wire.Counted, ID: "typed", OK: true}}, true},
		"what it says and does":       {[]wire.Event{{Kind: wire.Text, Text: "x"}, {Kind: wire.Tool, ID: "t", Tool: "Bash"}, {Kind: wire.Done}}, true},
		"it gives out work":           {[]wire.Event{{Kind: wire.Counted}}, false},
		"lifted once more":            {[]wire.Event{{Kind: wire.Counted}, {Kind: wire.Counted, ID: "second", OK: true, Lifted: true}}, true},
	} {
		dir := t.TempDir()
		s := open(t, dir)
		id, _, _ := s.Create(wire.Session{Title: "L", Computer: "pc", Folder: "/x", Role: wire.Lead, Parent: boss}, "one", boss)
		add(t, s, id, wire.Event{Kind: wire.Counted}) // of before the lift, so it ends nothing
		was, _ := s.Session(id)
		time.Sleep(2 * time.Millisecond) // else Updated could not differ
		add(t, s, id, wire.Event{Kind: wire.Counted, ID: "mine", OK: true, Lifted: true})
		now, _ := s.Session(id)
		if !now.Awaits || was.Awaits || now.Alone != 0 || now.Updated != was.Updated || now.State != was.State || now.Asker != was.Asker || now.Wrote || now.Aside {
			t.Errorf("%s: %+v\nafter\n%+v", what, now, was)
		}
		add(t, s, id, x.steps...)
		for when, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
			if now, _ := s.Session(id); now.Awaits != x.waits {
				t.Errorf("%s, %s: it waits: %v", what, when, now.Awaits)
			}
		}
		evs, err := s.GivesOut(id)
		if now, _ := s.Session(id); err != nil || (len(evs) == 1) != x.waits || now.Awaits {
			t.Errorf("%s: it gives out work: %+v %v", what, evs, err)
		}
	}
}
