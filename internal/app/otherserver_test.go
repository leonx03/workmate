package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/inside"
	"github.com/leonx03/workmate/internal/wire"
)

// madeUpHome is a server inside the app that only has notes.
type madeUpHome struct {
	ownServer
	n *noted
}

func (h madeUpHome) App() http.RoundTripper { return trip(h.n.answers) }
func (madeUpHome) Empty() bool              { return true }
func (madeUpHome) Close()                   {}

// switches are all the ways by which the app goes from one server to another: before gets it to
// the first, and goes to the second.
var switches = map[string]struct {
	from, to     string
	before, goes func(n *noted) error
}{
	"another name":   {"server", "other", nil, func(n *noted) error { return n.a.SetServer("other") }},
	"another choice": {"server", "other", nil, func(n *noted) error { return n.a.SetHome(HomeServer, "other") }},
	"to work alone":  {"server", inside.Host, nil, keepsHere},
	"from alone":     {inside.Host, "other", keepsHere, func(n *noted) error { return n.a.SetHome(HomeServer, "other") }},
}

func keepsHere(n *noted) error {
	n.a.homes.set(madeUpHome{n: n})
	return n.a.SetHome(HomeHere, "")
}

func paint(n int64, models ...string) wire.Note {
	return wire.Note{Kind: wire.Skill, Name: "paint", About: "about paint", Text: "text of paint", Models: models, N: n}
}

// What a server said of the notes counts for that server alone, whatever the numbers of its
// versions are.
func TestNotesOfAnotherServer(t *testing.T) {
	rules := wire.Note{Kind: wire.Instructions, Text: "rules of the other", N: 9}
	for name, way := range switches {
		// Each gets the app to the second server, where the skill is closed to its model.
		for what, does := range map[string]func(n *noted, goes func()){
			"before all of its notes are read": func(n *noted, goes func()) {
				n.learns()
				goes()
			},
			"with the same last number": func(n *noted, goes func()) {
				n.learns()
				goes()
				n.learns()
				n.a.files.mu.Lock()
				defer n.a.files.mu.Unlock()
				if !slices.ContainsFunc(n.a.files.list, func(x wire.Note) bool { return x.Text == rules.Text }) {
					n.t.Errorf("the files go by %+v", n.a.files.list)
				}
			},
			"an answer that comes late": func(n *noted, goes func()) {
				arrivesLate(n, goes, func() { n.a.notes(n.t.Context(), n.command(wire.User, "", "").Folder, false) })
			},
			"all notes that come late": func(n *noted, goes func()) {
				arrivesLate(n, goes, func() {
					n.a.files.mu.Lock()
					defer n.a.files.mu.Unlock()
					n.a.fetchNotes(n.t.Context())
				})
			},
		} {
			t.Run(name+", "+what, func(t *testing.T) {
				n := newNoted(t, wire.Claude)
				n.others = map[string][]wire.Note{
					way.from: {paint(9)},
					way.to:   {paint(3, "chatgpt"), rules},
				}
				if way.before != nil {
					if err := way.before(n); err != nil {
						t.Fatal(err)
					}
				}
				does(n, func() {
					t.Helper()
					if err := way.goes(n); err != nil {
						t.Fatal(err)
					}
				})
				n.says("a (ends)")
				n.got("a", noNews)
				all := strings.Join(n.briefs(), "\n")
				n.names("the instructions", all, "paint", false)
				n.names("the instructions", all, rules.Text, true)
			})
		}
	}
}

// arrivesLate goes to the other server while an answer of the first is on its way.
func arrivesLate(n *noted, goes, asks func()) {
	n.t.Helper()
	wait, done := make(chan struct{}), make(chan struct{})
	n.mu.Lock()
	n.late = wait
	n.mu.Unlock()
	go func() {
		defer close(done)
		asks()
	}()
	eventually(n.t, "it was asked", func() bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		return n.late == nil
	})
	goes()
	close(wait)
	<-done
}

// A message that waits goes on by what its own server said, before the app went to another.
func TestAMessageOfTheServerBefore(t *testing.T) {
	n := newNoted(t, wire.Claude)
	n.gives(wire.User, "a (waits)")
	n.message("a")
	n.talk = "talk"
	n.changes(wire.Note{Kind: wire.Instructions, Text: "be kind\nrule two"})
	n.skill("paint")
	n.gives(wire.User, "b (ends)")
	n.skill("paint", "chatgpt")
	n.learns()
	n.mu.Lock()
	n.others = map[string][]wire.Note{"other": {paint(50)}}
	n.mu.Unlock()
	if err := n.a.SetServer("other"); err != nil {
		t.Fatal(err)
	}
	n.learns()
	n.goes()
	n.rests()
	n.got("b", "one>two")
	n.names("the message", n.message("b"), "paint", false)
}

// A person approves a change of what one server has. It does not go to another.
func TestAProposalForTheServerBefore(t *testing.T) {
	n := newNoted(t, wire.Claude)
	n.others = map[string][]wire.Note{"other": {{Kind: wire.Instructions, Text: "rules of the other", N: 1}}}
	asked, emit := make(chan string, 1), n.a.opt.Agent.Emit
	n.a.opt.Agent.Emit = func(session string, ev wire.Event) {
		emit(session, ev)
		if ev.Kind == wire.Ask {
			asked <- ev.ID
		}
	}
	n.gives(wire.User, "a (waits)")
	n.message("a")
	said := make(chan string, 1)
	go func() {
		text, _ := n.a.proposeNote("s", n.a.works.get("s"), json.RawMessage(`{"kind":"instructions","folder":"*","text":"new","reason":"x"}`))
		said <- text
	}()
	id := ""
	select {
	case id = <-asked:
	case text := <-said:
		t.Fatalf("it does not ask: %q", text)
	}
	if err := n.a.SetServer("other"); err != nil {
		t.Fatal(err)
	}
	if !n.a.answered("s", id, true, true) {
		t.Fatal("it cannot be answered")
	}
	if text := <-said; !strings.Contains(text, "another server") {
		t.Errorf("the agent hears %q", text)
	}
	n.goes()
	n.rests()
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.wrote) > 0 {
		t.Errorf("it went to %v", n.wrote)
	}
}

// What a person saw of a changed file is what one server has. With another one they look again.
func TestAChangedFileForTheServerBefore(t *testing.T) {
	n := newNoted(t, wire.Claude)
	mine, other := paint(9), paint(9)
	mine.Folder, other.Folder, other.Text = "work", "work", "another text"
	n.list, n.others = []wire.Note{mine}, map[string][]wire.Note{"other": {other}}
	file := filepath.Join(n.dir, "work", git.Dir, "skills", "paint", "SKILL.md")
	if _, err := n.a.Drafts(t.Context()); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, append(b, "more\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := n.a.Drafts(t.Context())
	if err != nil || len(list) != 1 {
		t.Fatalf("%v %+v", err, list)
	}
	if err := n.a.SetServer("other"); err != nil {
		t.Fatal(err)
	}
	if err := n.a.Decide(t.Context(), list[0].ID, true); !errors.Is(err, errOtherFile) {
		t.Errorf("%v", err)
	}
	if len(n.wrote) > 0 {
		t.Errorf("it went to %v", n.wrote)
	}
}

// An agent that did not begin yet gets its instructions for the message that it begins with.
func TestTheInstructionsAreForTheFirstMessage(t *testing.T) {
	for _, kind := range []string{wire.Claude, wire.OpenAI} {
		t.Run(kind, func(t *testing.T) {
			n := newNoted(t, kind)
			n.a.mu.Lock()
			n.a.usage["c"] = wire.Account{ID: "c", Models: []wire.Model{{ID: "model-a"}, {ID: "model-b"}}}
			n.a.mu.Unlock()
			n.skill("paint")
			gives := func(id string) {
				t.Helper()
				c := n.command(wire.User, id, id+" (ends)")
				c.Model = "model-" + id
				n.a.do(t.Context(), c)
				eventually(t, id+" is on its way", func() bool { return len(n.a.preparing()) == 0 })
			}
			n.a.opt.Agent.Pause()
			gives("a")
			n.a.halt("s", wire.User+":a")
			gives("b")
			n.skill("paint", "model-a")
			n.learns()
			n.a.opt.Agent.Lift()
			n.rests()
			n.got("b", noNews)
			n.names("the instructions", strings.Join(n.briefs(), "\n"), "paint", false)
			if len(n.briefs()) != 1 || strings.Contains(strings.Join(n.heard(), "\n"), "a (") {
				t.Errorf("it is not one agent with one message: %q", n.heard())
			}
		})
	}
}
