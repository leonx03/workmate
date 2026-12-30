package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// inner is what a version from before kept of a turn that a person stopped.
const inner = "[ede_diagnostic] result_type=user last_content_type=n/a stop_reason=tool_use\nended: error_during_execution"

// turned is what the app of now says before the end of a turn.
func turned(halted bool) wire.Event {
	return wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Halted: halted}}
}

// Each way in which a message can end without being carried out, as the steps tell it. The
// message is step 2. The same has to be there after a new start of the server.
func TestAMessageThatWasNotCarriedOut(t *testing.T) {
	const one = wire.User + ":one"
	user := func(id string) wire.Event { return wire.Event{Kind: wire.User, ID: id, Text: id, By: "phone"} }
	halt := wire.Event{Kind: wire.Halt, By: "phone"}
	has, back := wire.Event{Kind: wire.Got, ID: wire.Has + one}, wire.Event{Kind: wire.Got, ID: one, Src: "r"}
	begins := wire.Event{Kind: wire.Got, ID: one, OK: true, Src: "r"}
	text, done := wire.Event{Kind: wire.Text, Text: "I begin."}, wire.Event{Kind: wire.Done}
	problem := wire.Event{Kind: wire.Done, Text: "Not logged in"}
	refused := wire.Event{Kind: wire.Stopped, Text: "this account may not work here"}
	x := func(seq, end int64) wire.Undone { return wire.Undone{Seq: seq, End: end} }
	sent := func(end int64, did bool, by string) wire.Undone {
		return wire.Undone{Seq: 2, End: end, Sent: true, Did: did, By: by}
	}
	by := func(u wire.Undone) wire.Undone { u.By = "phone"; return u }
	for name, c := range map[string]struct {
		steps []wire.Event
		want  []wire.Undone
	}{
		"stopped at once":                                        {[]wire.Event{has, halt, back, done}, []wire.Undone{by(x(2, 6))}},
		"stopped, and it never left the server":                  {[]wire.Event{halt, {Kind: wire.Got, ID: one}, done}, []wire.Undone{by(x(2, 5))}},
		"stopped by an app that does not say when a turn begins": {[]wire.Event{{Kind: wire.Got, ID: one, Src: "r"}, halt, done}, []wire.Undone{sent(5, false, "phone")}},
		"refused":                           {[]wire.Event{has, back, refused}, []wire.Undone{x(2, 5)}},
		"stopped before there was a word":   {[]wire.Event{has, begins, halt, turned(true), done}, []wire.Undone{sent(7, false, "phone")}},
		"stopped halfway":                   {[]wire.Event{has, begins, text, halt, turned(true), done}, []wire.Undone{sent(8, true, "phone")}},
		"stopped by the version before":     {[]wire.Event{has, begins, halt, turned(false), {Kind: wire.Done, Text: inner}}, []wire.Undone{sent(7, false, "phone")}},
		"stopped, and then the app closed":  {[]wire.Event{has, begins, halt, turned(true), {Kind: wire.Stopped, Text: "Workmate stopped the agent on this computer"}}, []wire.Undone{sent(7, false, "phone")}},
		"an error":                          {[]wire.Event{has, begins, turned(false), problem}, []wire.Undone{sent(6, false, "")}},
		"parked for an update, and stopped": {[]wire.Event{has, begins, text, {Kind: wire.Stopped, Cut: wire.CutUpdate}, halt, done}, []wire.Undone{sent(8, true, "phone")}},
		"a limit, and the wait was stopped": {[]wire.Event{has, begins, turned(false), {Kind: wire.Done, Text: "limit"}, {Kind: wire.Limited, Limited: &wire.AtLimit{Account: "a", At: 1}}, halt, done}, []wire.Undone{sent(9, false, "phone")}},

		"it waits for a limit":              {[]wire.Event{has, begins, turned(false), {Kind: wire.Done, Text: "limit"}, {Kind: wire.Limited, Limited: &wire.AtLimit{Account: "a", At: 1}}}, nil},
		"it ended well":                     {[]wire.Event{has, begins, text, turned(false), done}, nil},
		"cut off, with a button of its own": {[]wire.Event{has, begins, text, {Kind: wire.Stopped, Cut: wire.CutOpen}}, nil},
		"parked for an update":              {[]wire.Event{has, begins, text, {Kind: wire.Stopped, Cut: wire.CutUpdate}}, nil},
		"another one waited behind it":      {[]wire.Event{has, begins, user("two"), halt, turned(true), done}, nil},
		"the person wrote again":            {[]wire.Event{has, halt, back, done, user("two")}, nil},
		"the agent goes on by itself":       {[]wire.Event{has, begins, halt, turned(true), done, text}, nil},

		"two that were not sent":           {[]wire.Event{user("two"), halt, {Kind: wire.Got, ID: one}, done, {Kind: wire.Got, ID: wire.User + ":two"}, done}, []wire.Undone{by(x(2, 6)), by(x(3, 8))}},
		"the first of them goes again":     {[]wire.Event{user("two"), halt, {Kind: wire.Got, ID: one}, done, {Kind: wire.Got, ID: wire.User + ":two"}, done, {Kind: wire.User, ID: "three", By: "phone", Again: 2}}, []wire.Undone{by(x(3, 8))}},
		"only a report came after it":      {[]wire.Event{has, halt, back, done, {Kind: wire.User, ID: "r", By: wire.Self, From: "other", About: 3}}, []wire.Undone{by(x(2, 6))}},
		"one behind a turn was refused":    {[]wire.Event{has, begins, user("two"), {Kind: wire.Got, ID: wire.Has + wire.User + ":two"}, {Kind: wire.Got, ID: wire.User + ":two", Src: "r"}, {Kind: wire.Done, Text: "it may not"}, text, turned(false), done}, []wire.Undone{x(5, 8)}},
		"what Workmate did after the turn": {[]wire.Event{has, begins, halt, turned(true), done, {Kind: wire.Tool, Tool: wire.Self, ID: "t"}, {Kind: wire.Result, ID: "t"}}, []wire.Undone{sent(7, false, "phone")}},
	} {
		dir := t.TempDir()
		s := open(t, dir)
		id, _, err := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "one", "phone")
		if err != nil {
			t.Fatal(err)
		}
		// Create gives the message a name of its own.
		first := s.Pending(id)[0].ID
		n := int64(0)
		for _, ev := range c.steps {
			ev.ID = strings.Replace(ev.ID, one, wire.User+":"+first, 1)
			if ev.Src != "" {
				n++
				ev.N = n
			}
			if _, err := s.Append(id, ev); err != nil {
				t.Fatal(err)
			}
		}
		for when, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
			if sum, _ := s.Session(id); !reflect.DeepEqual(append([]wire.Undone{}, sum.Undone...), append([]wire.Undone{}, c.want...)) {
				t.Errorf("%s, %s: %+v, want %+v", name, when, sum.Undone, c.want)
			}
		}
	}
}

// Of a stopped turn with more messages each can be sent again, in any order, until a person writes
// something else. What the agent does with the first of them, also if that is stopped, takes nothing
// away.
func TestTheOthersOfAStoppedTurnCanStillBeSentAgain(t *testing.T) {
	again := func(seq int64) wire.Event {
		ev := wrote(fmt.Sprint("again", seq))
		ev.Again = seq
		return ev
	}
	halt, done := wire.Event{Kind: wire.Halt, By: "phone"}, wire.Event{Kind: wire.Done}
	got := func(seq int64) wire.Event { return wire.Event{Kind: wire.Got, ID: CommandID(again(seq)), OK: true} }
	dir := t.TempDir()
	s, id := begunOne(t, dir)
	left := func(when string, want ...int64) {
		t.Helper()
		for how, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
			x, _ := s.Session(id)
			list := []int64{}
			for _, u := range x.Undone {
				list = append(list, u.Seq)
			}
			if !slices.Equal(list, want) {
				t.Errorf("%s, %s: %v can be sent again, not %v", when, how, list, want)
			}
		}
	}
	add(t, s, id, wrote("two"), wrote("three"), given("two"), readOf("two"), readOf("three"), halt, turned(true), done)
	x, _ := s.Session(id)
	if len(x.Undone) != 3 {
		t.Fatalf("%+v", x.Undone)
	}
	one, two, three := x.Undone[0].Seq, x.Undone[1].Seq, x.Undone[2].Seq
	add(t, s, id, again(two))
	left("the second one was sent again", one, three)
	add(t, s, id, got(two), wire.Event{Kind: wire.Text, Text: "I begin."})
	left("the agent is at it", one, three)
	add(t, s, id, halt, turned(true), done)
	x, _ = s.Session(id)
	if len(x.Undone) != 3 || x.Undone[2].Seq <= three {
		t.Fatalf("%+v", x.Undone)
	}
	fourth := x.Undone[2].Seq
	add(t, s, id, again(fourth))
	left("that was stopped, and goes once more", one, three)
	add(t, s, id, got(fourth), done, wire.Event{Kind: wire.User, ID: "r", By: wire.Coordinator, From: "other", Text: "x"}, wire.Event{Kind: wire.Got, ID: ofUser + "r", OK: true}, wire.Event{Kind: wire.Text, Text: "Fine."}, done)
	left("another session gave work", one, three)
	add(t, s, id, again(one))
	left("the first one goes too", three)
	if _, err := s.Undone(id, three); err != nil {
		t.Error(err)
	}
	add(t, s, id, wrote("something else"))
	left("the person wrote something else")
}

// After a Stop that the app did not survive, all of it can be sent again, also what an agent had
// already: whatever the order in which the others end.
func TestAStopThatTheAppDoesNotSurvive(t *testing.T) {
	no := func(id string) wire.Event { return wire.Event{Kind: wire.Got, ID: ofUser + id, Src: "r"} }
	has := func(id string) wire.Event { return wire.Event{Kind: wire.Got, ID: wire.Has + ofUser + id, Src: "r"} }
	back := func(id string) wire.Event {
		return wire.Event{Kind: wire.TakeBack, ID: ofUser + id, OK: true, Why: wire.OrderStopped}
	}
	done, over := wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Stopped, Text: "Workmate stopped the agent on this computer"}
	text := wire.Event{Kind: wire.Text, Text: "I was at it."}
	for name, steps := range map[string][]wire.Event{
		"one after the other":                      {over, no("two"), done, no("three"), done},
		"the last one first":                       {over, no("three"), done, no("two"), done},
		"the next app has them again":              {over, has("two"), has("three"), no("two"), done, no("three"), done},
		"both, and then the ends":                  {over, has("two"), has("three"), no("two"), no("three"), done, done},
		"one before the end of the turn":           {back("two"), over, no("three"), done},
		"both before it":                           {back("two"), back("three"), over},
		"both before the last words of that agent": {back("two"), back("three"), text, over},
	} {
		dir := t.TempDir()
		s, id := begunOne(t, dir)
		add(t, s, id, wrote("two"), wrote("three"), given("two"), given("three"))
		seqs := []int64{2}
		for _, p := range s.Pending(id) {
			seqs = append(seqs, p.Seq)
		}
		if _, err := s.HaltAll(id, "phone"); err != nil {
			t.Fatal(err)
		}
		for i := range steps {
			if steps[i].Src != "" {
				steps[i].N = int64(100 + i)
			}
		}
		add(t, s, id, steps...)
		for when, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
			x, _ := s.Session(id)
			list := []int64{}
			for _, u := range x.Undone {
				list = append(list, u.Seq)
			}
			if slices.Sort(list); !slices.Equal(list, seqs) || len(s.Pending(id)) > 0 || x.State == wire.Running {
				t.Errorf("%s, %s: %v can be sent again, not %v; %d wait, and it is %s", name, when, list, seqs, len(s.Pending(id)), x.State)
			}
		}
	}
}

// What another session gave is not for a person to send again.
func TestATaskIsNotSentAgain(t *testing.T) {
	s := open(t, t.TempDir())
	id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Parent: "lead"}, "one", wire.Coordinator)
	s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wire.Event{Kind: wire.Halt, By: "phone"}, turned(true), wire.Event{Kind: wire.Done})
	if sum, _ := s.Session(id); len(sum.Undone) != 0 {
		t.Errorf("%+v", sum.Undone)
	}
}

// A turn that went on after a restart is about the message from before that, whole.
func TestSendingAgainGivesTheMessageItself(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "one", "me", wire.File{ID: "f", Name: "a.png"})
	s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wire.Event{Kind: wire.Text, Text: "a"})
	on, err := s.CutOff(id, "restarted")
	if err != nil || len(on) != 2 {
		t.Fatal(on, err)
	}
	s.Append(id, wire.Event{Kind: wire.Got, ID: CommandID(on[1]), OK: true}, wire.Event{Kind: wire.Halt, By: "me"}, turned(true), wire.Event{Kind: wire.Done})
	s = open(t, dir)
	sum, _ := s.Session(id)
	if len(sum.Undone) != 1 || sum.Undone[0].Seq != 2 || !sum.Undone[0].Did {
		t.Fatalf("%+v", sum.Undone)
	}
	ev, err := s.Undone(id, 2)
	if err != nil || ev.Text != "one" || len(ev.Files) != 1 {
		t.Errorf("%+v %v", ev, err)
	}
	if _, err := s.Undone(id, 4); !errors.Is(err, ErrWentOn) {
		t.Error("another step can be sent again:", err)
	}
	// Twice at the same moment: once.
	for i, want := range []error{nil, ErrWentOn} {
		if _, err := s.Say(id, wire.Event{Kind: wire.User, ID: NewID(), Text: "one", By: "me", Again: 2}); !errors.Is(err, want) {
			t.Errorf("press %d: %v", i+1, err)
		}
	}
}

// The words of an agent for itself were kept by the version before. They stay on disk as
// they are, and nobody reads them any more.
func TestInnerWordsOfBeforeAreNotTold(t *testing.T) {
	dir := t.TempDir()
	const id = "fromanolderone"
	line := strings.ReplaceAll(inner, "\n", `\n`)
	kept := `{"seq":1,"at":1,"kind":"created","text":"T","computer":"pc","folder":"/x"}
{"at":1,"kind":"user","id":"m","text":"one","by":"phone"}
{"at":1,"kind":"got","id":"user:m","ok":true,"src":"r","n":1}
{"at":2,"kind":"done","text":"` + line + `","src":"r","n":2}
{"at":3,"kind":"user","id":"n","text":"two","by":"phone"}
{"at":3,"kind":"got","id":"user:n","ok":true,"src":"r","n":3}
{"at":4,"kind":"done","text":"No conversation found\n` + line + `","src":"r","n":4}
{"at":5,"kind":"text","text":"` + line + `"}
`
	path := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(path, []byte(kept), 0o600); err != nil {
		t.Fatal(err)
	}
	s := open(t, dir)
	evs, err := s.Events(id, 0, 0, 100)
	if err != nil || len(evs) != 8 {
		t.Fatal(evs, err)
	}
	if evs[3].Text != wire.BrokeOff || evs[6].Text != "No conversation found" {
		t.Errorf("%q and %q", evs[3].Text, evs[6].Text)
	}
	if evs[7].Text != inner {
		t.Errorf("a person can have asked about that line: %q", evs[7].Text)
	}
	if sum, _ := s.Session(id); strings.Contains(sum.Now.Text, "ede_") {
		t.Errorf("the row has it: %q", sum.Now.Text)
	}
	if b, _ := os.ReadFile(path); string(b) != kept {
		t.Error("what is on disk changed")
	}
}

// A message that never went to its computer ends when a person stops it, and no other does.
func TestAStopOfWhatNeverLeft(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, evs, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "one", "me")
	s.Leaves(id, CommandID(evs[1]))
	s.Append(id, wire.Event{Kind: wire.User, ID: "two", By: "me"})
	s.Halt(id, "me")
	if _, err := s.SettleHere(id); err != nil {
		t.Fatal(err)
	}
	if sum, _ := s.Session(id); len(s.Pending(id)) != 1 || len(sum.Undone) != 1 || sum.Undone[0].Seq != 3 {
		t.Errorf("%+v, %d wait", sum.Undone, len(s.Pending(id)))
	}
	s = open(t, dir) // now nobody knows whether it went
	if evs, err := s.SettleHere(id); evs != nil || err != nil {
		t.Errorf("%+v %v", evs, err)
	}
}
