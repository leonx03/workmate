package store

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

const ofUser = wire.User + ":"

// begunOne makes a session of which the agent took the first message and did something.
func begunOne(t *testing.T, dir string) (*Store, string) {
	t.Helper()
	s := open(t, dir)
	id, _, err := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a", Model: "m"}, "one", "phone")
	if err != nil {
		t.Fatal(err)
	}
	add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(s.Pending(id)[0]), OK: true}, wire.Event{Kind: wire.Text, Text: "I begin."})
	return s, id
}

func add(t *testing.T, s *Store, id string, evs ...wire.Event) {
	t.Helper()
	if _, err := s.Append(id, evs...); err != nil {
		t.Fatal(err)
	}
}

func wrote(name string) wire.Event {
	return wire.Event{Kind: wire.User, ID: name, Text: "text of " + name, By: "phone", Account: "a", Model: "m"}
}

func given(name string) wire.Event {
	return wire.Event{Kind: wire.Given, ID: ofUser + name, OK: true, Cuts: true}
}

func readOf(name string) wire.Event { return wire.Event{Kind: wire.Read, ID: ofUser + name} }

func TestOneEndForThreeMessages(t *testing.T) {
	dir := t.TempDir()
	s, id := begunOne(t, dir)
	look := func(when string, state string, unread ...string) {
		t.Helper()
		for how, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
			x, _ := s.Session(id)
			names := []string{}
			for _, u := range x.Unread {
				names = append(names, u.ID)
			}
			if x.State != state || !slices.Equal(names, unread) && len(names)+len(unread) > 0 {
				t.Errorf("%s, %s: %s %q, not %s %q", when, how, x.State, names, state, unread)
			}
		}
	}
	add(t, s, id, wrote("two"), wrote("three"))
	look("sent", wire.Running, "two", "three")
	add(t, s, id, given("two"), given("three"))
	look("given", wire.Running, "two", "three")
	if x, _ := s.Session(id); !x.Unread[0].Given || !x.Unread[0].Back || !x.Unread[0].Now {
		t.Errorf("%+v", x.Unread[0])
	}
	add(t, s, id, readOf("two"))
	look("the first was read", wire.Running, "three")
	add(t, s, id, readOf("three"), wire.Event{Kind: wire.Text, Text: "Done all three."})
	look("both were read", wire.Running)
	add(t, s, id, turned(false), wire.Event{Kind: wire.Done})
	look("one end", wire.Idle)
	if left := s.Pending(id); len(left) != 0 || s.Busy(id) {
		t.Errorf("it still has %+v", left)
	}
	// Late or twice changes nothing.
	was, _ := s.Session(id)
	add(t, s, id, given("two"), readOf("two"), readOf("three"), readOf("nobody"))
	now, _ := s.Session(id)
	if now.State != was.State || now.Unread != nil || len(s.Pending(id)) != 0 || s.Busy(id) {
		t.Errorf("a late word made it %+v", now)
	}
}

// Whatever stops at whatever moment: the next agent gets the second message once more or not at
// all, and once more only with a line that says so, if the one before can have read it.
func TestAMessageAtEachPointOfACut(t *testing.T) {
	const says = "text of two"
	for name, c := range map[string]struct {
		steps  []wire.Event
		waits  bool // it is still on its own
		marked bool
		along  bool // it goes with the turn that goes on
	}{
		"sent":                   {nil, true, false, false},
		"the app has it":         {[]wire.Event{{Kind: wire.Got, ID: wire.Has + ofUser + "two"}}, true, false, false},
		"given":                  {[]wire.Event{given("two")}, true, true, false},
		"read":                   {[]wire.Event{given("two"), readOf("two")}, false, false, true},
		"read, and a helper ran": {[]wire.Event{readOf("two"), {Kind: wire.Tool, ID: "h", Tool: "Read", Parent: "sub"}, {Kind: wire.Result, ID: "h", OK: true, Parent: "sub"}}, false, false, true},
		"read and worked on":     {[]wire.Event{given("two"), readOf("two"), {Kind: wire.Text, Text: "I see."}}, false, false, false},
	} {
		for _, again := range []bool{false, true} { // the server starts anew too, before and after
			for _, cut := range []string{wire.CutOff, wire.CutUpdate} {
				dir := t.TempDir()
				s, id := begunOne(t, dir)
				restart := func() {
					if again {
						s = open(t, dir)
					}
				}
				two := wrote("two")
				two.Files = []wire.File{{ID: "f", Name: "a.png"}}
				add(t, s, id, two)
				add(t, s, id, c.steps...)
				restart()
				if cut == wire.CutOff {
					if _, err := s.CutOff(id, "gone"); err != nil {
						t.Fatal(err)
					}
					s.Settle(id, false)
				} else {
					add(t, s, id, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate})
					if _, err := s.GoOnParked(id); err != nil {
						t.Fatal(err)
					}
				}
				restart()
				for range 2 { // and it is cut off again before it did anything
					what := fmt.Sprintf("%s, %s, new start %v", name, cut, again)
					n, files, all := 0, 0, s.Pending(id)
					for _, p := range all {
						n += strings.Count(p.Text, says)
						for _, f := range p.Files {
							if f.ID == "f" {
								files++
							}
						}
						if p.ID == "two" && s.Twice(id, CommandID(p)) != c.marked {
							t.Errorf("%s: marked is %v", what, !c.marked)
						}
						if p.ID != "two" && strings.Contains(p.Text, AskedText+says) != c.along {
							t.Errorf("%s: it goes on with %q", what, p.Text)
						}
					}
					want := 0
					if c.waits || c.along {
						want = 1
					}
					if n != want || files != want {
						t.Errorf("%s: %d times, with %d files, not %d", what, n, files, want)
					}
					if len(all) == 0 || all[0].Cut == "" {
						t.Fatalf("%s: the turn does not go on: %+v", what, all)
					}
					add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(all[0]), OK: true}, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate})
					if _, err := s.GoOnParked(id); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
	}
}

// A turn that ends on a usage limit just after it read a message has that with it when it goes on.
func TestAMessageThatJoinedBeforeALimit(t *testing.T) {
	s, id := begunOne(t, t.TempDir())
	add(t, s, id, wrote("two"), readOf("two"), wire.Event{Kind: wire.Text, Text: "You hit your limit"}, turned(false))
	if _, err := s.EndAtLimit(id, wire.Event{Kind: wire.Done, Text: "You hit your limit", Src: "r", N: 1}, wire.AtLimit{Account: "a", At: 1}); err != nil {
		t.Fatal(err)
	}
	x, _ := s.Session(id)
	if x.Limit == nil {
		t.Fatalf("%+v", x)
	}
	evs, err := s.GoOnLimited(id, x.Limit.Seq, "phone", "b", false)
	if err != nil || len(evs) != 1 || strings.Count(evs[0].Text, "text of two") != 1 {
		t.Fatalf("%+v %v", evs, err)
	}
	if _, skip := s.CutFrom(id, evs[0]); !slices.Contains(skip, 5) { // else the other account gets it twice
		t.Errorf("%v", skip)
	}
}

// The agent can read a message in a turn that it began by itself. That turn has one end too.
func TestAMessageJoinsWhatTheAgentDoesByItself(t *testing.T) {
	s, id := begunOne(t, t.TempDir())
	add(t, s, id, wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Tool, ID: "t", Tool: "Bash", Text: "make"}, wrote("two"), given("two"), readOf("two"))
	if x, _ := s.Session(id); x.State != wire.Running || !s.Busy(id) || x.Now == nil || x.Now.Tool != "Bash" {
		t.Errorf("%+v", x)
	}
	if evs, _ := s.CutOff(id, "gone"); len(evs) != 1 || evs[0].Cut != wire.CutOpen { // the command was open
		t.Errorf("%+v", evs)
	}
	s, id = begunOne(t, t.TempDir())
	add(t, s, id, wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Text, Text: "By myself."}, wrote("two"), readOf("two"), wire.Event{Kind: wire.Done})
	if got := state(t, s, id); got != wire.Idle {
		t.Error(got)
	}
}

func TestWhyAMessageWaits(t *testing.T) {
	other := wrote("two")
	other.Model = "n"
	effort := wrote("two")
	effort.Effort = "high"
	command := wrote("two")
	command.Text = " /review"
	task := wire.Event{Kind: wire.User, ID: "task", Text: "do it", By: wire.Coordinator, From: "boss", Account: "a", Model: "m"}
	has := func(why string, cuts bool) wire.Event {
		return wire.Event{Kind: wire.Got, ID: wire.Has + ofUser + "two", Why: why, Cuts: cuts}
	}
	x := func(name string, seq int64, why string) wire.Unread {
		return wire.Unread{ID: name, Seq: seq, Why: why, Back: true}
	}
	now := x("two", 5, "")
	now.Now = true
	stuck := wire.Unread{ID: "two", Seq: 5, Given: true, Now: true}
	for name, c := range map[string]struct {
		steps []wire.Event
		want  []wire.Unread
	}{
		"it goes along":                       {[]wire.Event{wrote("two")}, []wire.Unread{x("two", 5, "")}},
		"and the app can send it now":         {[]wire.Event{wrote("two"), has("", true)}, []wire.Unread{now}},
		"it cannot be taken back any more":    {[]wire.Event{wrote("two"), given("two"), {Kind: wire.Given, ID: ofUser + "two", Cuts: true}}, []wire.Unread{stuck}},
		"for another model, and one after it": {[]wire.Event{other, wrote("three")}, []wire.Unread{x("two", 5, wire.UnreadModel), x("three", 6, wire.UnreadBehind)}},
		"for another effort":                  {[]wire.Event{effort}, []wire.Unread{x("two", 5, wire.UnreadModel)}},
		"a command":                           {[]wire.Event{command}, []wire.Unread{x("two", 5, wire.UnreadCommand)}},
		"behind a task of another session":    {[]wire.Event{task, wrote("two")}, []wire.Unread{x("two", 6, wire.UnreadBehind)}},
		"the app says that it cannot":         {[]wire.Event{wrote("two"), has(wire.UnreadOlder, true)}, []wire.Unread{x("two", 5, wire.UnreadOlder)}},
		"a word that nobody knows":            {[]wire.Event{wrote("two"), has("because", false)}, []wire.Unread{x("two", 5, "")}},
		"a summary is made":                   {[]wire.Event{{Kind: wire.Done}, {Kind: wire.Compact, ID: "c"}, {Kind: wire.Got, ID: "compact:c", OK: true}, wrote("two")}, []wire.Unread{x("two", 8, wire.UnreadCompact)}},
		"it begins now":                       {[]wire.Event{{Kind: wire.Done}, wrote("two")}, nil},
		"the one behind it does not":          {[]wire.Event{{Kind: wire.Done}, wrote("two"), wrote("three")}, []wire.Unread{x("three", 7, "")}},
		"only a task of another session":      {[]wire.Event{task}, nil},
		"the agent stopped, and nobody has it": {[]wire.Event{wrote("two"), {Kind: wire.Given, ID: ofUser + "two"}, {Kind: wire.Stopped, Cut: wire.CutOpen}, wrote("three")},
			[]wire.Unread{x("two", 5, ""), x("three", 8, "")}},
	} {
		dir := t.TempDir()
		s, id := begunOne(t, dir)
		add(t, s, id, c.steps...)
		for how, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
			if sum, _ := s.Session(id); !reflect.DeepEqual(sum.Unread, c.want) {
				t.Errorf("%s, %s:\n%+v\n%+v", name, how, sum.Unread, c.want)
			}
		}
	}
}

// What ends badly can be sent again: each message of a person in it, and no task.
func TestAJoinedMessageCanBeSentAgain(t *testing.T) {
	halt := wire.Event{Kind: wire.Halt, By: "phone"}
	s, id := begunOne(t, t.TempDir())
	add(t, s, id, wrote("two"), readOf("two"), halt, turned(true), wire.Event{Kind: wire.Done})
	want := []wire.Undone{{Seq: 2, End: 9, Sent: true, Did: true, By: "phone"}, {Seq: 5, End: 9, Sent: true, By: "phone"}}
	if x, _ := s.Session(id); !reflect.DeepEqual(x.Undone, want) || !s.Stops(id)[5] || s.Stops(id)[2] {
		t.Errorf("%+v %v", x.Undone, s.Stops(id))
	}

	// The work was of a coordinator, and only the message that joined is of a person.
	s = open(t, t.TempDir())
	id, _, _ = s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Parent: "boss", Account: "a", Model: "m"}, "one", wire.Coordinator)
	add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(s.Pending(id)[0]), OK: true}, wrote("two"), readOf("two"), wire.Event{Kind: wire.Text, Text: "yes"}, halt, turned(true), wire.Event{Kind: wire.Done})
	if x, _ := s.Session(id); len(x.Undone) != 1 || x.Undone[0].Seq != 4 || !x.Undone[0].Did {
		t.Errorf("%+v", x.Undone)
	}

	// An agent had it, so nobody may say that it was not sent.
	s, id = begunOne(t, t.TempDir())
	add(t, s, id, wire.Event{Kind: wire.Done}, wrote("two"), given("two"), halt)
	if _, err := s.Settle(id, false); err != nil {
		t.Fatal(err)
	}
	if x, _ := s.Session(id); len(x.Undone) != 1 || !x.Undone[0].Sent || x.State != wire.Idle {
		t.Errorf("%s %+v", x.State, x.Undone)
	}
}
