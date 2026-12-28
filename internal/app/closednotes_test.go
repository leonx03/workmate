package app

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// skill changes one skill, or adds it, and says for which models it is.
func (n *noted) skill(name string, models ...string) {
	n.changes(wire.Note{Kind: wire.Skill, Name: name, About: "about " + name, Text: "text of " + name, Models: models})
}

func (n *noted) changes(x wire.Note) {
	n.mu.Lock()
	defer n.mu.Unlock()
	x.N = 2
	for _, y := range n.list {
		x.N = max(x.N, y.N+1)
	}
	n.list = append(slices.DeleteFunc(slices.Clone(n.list), func(y wire.Note) bool { return y.Kind == x.Kind && y.Name == x.Name }), x)
}

// learns lets the app hear of the notes as it does now and then.
func (n *noted) learns() {
	n.t.Helper()
	n.a.files.mu.Lock()
	defer n.a.files.mu.Unlock()
	if err := n.a.fetchNotes(n.t.Context()); err != nil {
		n.t.Fatal(err)
	}
}

// message gives what the agent got with the only message that has this in it.
func (n *noted) message(text string) (got string) {
	n.t.Helper()
	eventually(n.t, "the agent hears "+text, func() bool {
		i := slices.IndexFunc(n.heard(), func(s string) bool { return strings.Contains(s, text+" (") })
		if i >= 0 {
			got = n.heard()[i]
		}
		return i >= 0
	})
	return got
}

// briefs gives the instructions with which each agent began.
func (n *noted) briefs() (list []string) {
	b, _ := os.ReadFile(n.file() + ".brief")
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if s, err := strconv.Unquote(l); err == nil {
			list = append(list, s)
		}
	}
	return list
}

// names checks whether a text has a word in it.
func (n *noted) names(what, text, word string, want bool) {
	n.t.Helper()
	if strings.Contains(text, word) != want {
		n.t.Errorf("%s: %q is in it: %v, want %v\n%s", what, word, !want, want, text)
	}
}

// What an agent gets of the notes is what its model may have when the turn begins, also if
// that changed while the message waited.
func TestAClosedNoteIsNotNamed(t *testing.T) {
	for _, kind := range []string{wire.Claude, wire.OpenAI} {
		mine, others := "claude", "chatgpt"
		if kind == wire.OpenAI {
			mine, others = others, mine
		}
		// behind gives a message that waits behind a turn, while the notes change.
		behind := func(n *noted, text string, before, then func()) {
			n.gives(wire.User, "a (waits)")
			n.message("a")
			n.talk = "talk"
			before()
			n.gives(wire.User, text)
			then()
			n.goes()
		}
		for what, does := range map[string]func(n *noted){
			"closed": func(n *noted) {
				behind(n, "b (ends)", func() { n.rules("two"); n.skill("paint"); n.skill("sing") }, func() { n.skill("paint", others); n.learns() })
				n.rests()
				n.names("the message", n.message("b"), "paint", false)
				n.names("the message", n.message("b"), "sing: about sing", true)
				n.names("the message", n.message("b"), "+ rule two", true)
				n.says("c (ends)")
				n.got("c", noNews)
			},
			"removed": func(n *noted) {
				behind(n, "b (ends)", func() { n.skill("paint") }, func() { n.changes(wire.Note{Kind: wire.Skill, Name: "paint", Gone: true}); n.learns() })
				n.rests()
				n.got("b", noNews)
			},
			"a memory that was removed": func(n *noted) {
				behind(n, "b (ends)", func() { n.changes(wire.Note{Kind: wire.MemoryNote, Name: "colour", About: "it is blue", Text: "blue"}) },
					func() { n.changes(wire.Note{Kind: wire.MemoryNote, Name: "colour", Gone: true}); n.learns() })
				n.rests()
				n.got("b", noNews)
			},
			"another session heard of it": func(n *noted) {
				behind(n, "b (ends)", func() { n.skill("paint") }, func() {
					n.skill("paint", others)
					if _, err := n.a.notes(t.Context(), n.command(wire.User, "", "").Folder, false); err != nil {
						n.t.Fatal(err)
					}
				})
				n.rests()
				n.got("b", noNews)
			},
			"opened": func(n *noted) {
				behind(n, "b (ends)", func() { n.skill("paint", others) }, func() { n.skill("paint", mine); n.learns() })
				n.rests()
				n.names("the message", n.message("b"), "paint: about paint", true)
				n.says("c (ends)")
				n.got("c", noNews)
			},
			"told before": func(n *noted) { // that stays, and it hears that it is gone
				n.skill("paint")
				n.says("a (ends)")
				n.gives(wire.User, "b (waits)")
				n.message("b")
				n.gives(wire.User, "c (ends)")
				n.skill("paint", others)
				n.learns()
				n.goes()
				n.rests()
				n.names("the message", n.message("c"), "- - paint", true)
				n.names("the message", n.message("c"), "text of paint", false)
				n.says("d (ends)")
				n.got("d", noNews)
			},
			"the skill of the message": func(n *noted) {
				behind(n, "/paint b (ends)", func() { n.skill("paint") }, func() { n.skill("paint", others); n.learns() })
				eventually(n.t, "it does not begin", func() bool { return len(n.a.opt.Agent.Live()) == 0 })
				n.says("c (ends)")
				n.got("c", noNews)
				n.names("all messages", strings.Join(n.heard(), "\n"), "paint", false)
			},
			"a skill of the message that stays": func(n *noted) {
				behind(n, "/paint b (ends)", func() { n.skill("paint") }, func() { n.skill("sing"); n.learns() })
				n.rests()
				n.names("the message", n.message("b"), "text of paint", true)
			},
			"a new agent": func(n *noted) {
				n.skill("paint")
				n.skill("sing")
				n.a.opt.Agent.Pause()
				n.gives(wire.User, "a (ends)")
				n.skill("paint", others)
				n.learns()
				n.a.opt.Agent.Lift()
				n.rests()
				n.got("a", noNews)
				all := strings.Join(n.briefs(), "\n")
				n.names("the instructions", all, "paint", false)
				n.names("the instructions", all, "sing: about sing", true)
				n.says("b (ends)")
				n.got("b", noNews)
				n.changes(wire.Note{Kind: wire.Instructions, Text: "be kind\nrule two"}) // what it began with is what it really got
				n.says("c (ends)")
				n.got("c", "one>two")
				n.summary()
				n.says("d (ends)")
				n.got("d", "one>two")
			},
			"what was said before": func(n *noted) {
				n.skill(wire.Coordinator)
				n.a.opt.Agent.Pause()
				c := n.command(wire.User, "a", "a (ends)")
				c.Role, c.History = wire.Coordinator, "the user: hello"
				n.a.do(n.t.Context(), c)
				eventually(n.t, "it is on its way", func() bool { return len(n.a.preparing()) == 0 })
				n.skill(wire.Coordinator, others)
				n.learns()
				n.a.opt.Agent.Lift()
				eventually(n.t, "it does not begin", func() bool { return len(n.a.opt.Agent.Live()) == 0 })
				n.names("all", strings.Join(append(n.heard(), n.briefs()...), "\n"), "text of coordinator", false)
			},
			"the notes cannot be read": func(n *noted) {
				behind(n, "b (ends)", func() { n.rules("two"); n.skill("paint") }, func() {
					n.skill("paint", others)
					n.learns()
					n.mu.Lock()
					n.away = true
					n.mu.Unlock()
				})
				n.rests()
				n.names("the message", n.message("b"), "+ rule two", true)
				n.names("the message", n.message("b"), "paint", false)
			},
		} {
			t.Run(what+", "+kind, func(t *testing.T) { does(newNoted(t, kind)) })
		}
	}
}

// Two accounts of a session with models of a different kind each get what is for theirs, as
// it is when their turn begins.
func TestAClosedNoteOfTwoAccounts(t *testing.T) {
	for _, kind := range []string{wire.Claude, wire.OpenAI} {
		t.Run(kind, func(t *testing.T) {
			n := newNoted(t, kind)
			mine, others := "claude", "chatgpt"
			if kind == wire.OpenAI {
				mine, others = others, mine
			}
			n.says("a (ends)")
			n.gives(wire.User, "b (waits)")
			n.message("b")
			n.skill("paint")
			n.gives(wire.User, "c (ends)")
			n.skill("paint", others)
			n.learns()
			n.goes()
			n.rests()
			n.got("c", noNews)

			n.who, n.talk = "o", ""
			n.says("d (ends)")
			n.got("d", noNews)
			list := n.briefs()
			n.names("the instructions of the other", list[len(list)-1], "paint: about paint", true)
			n.gives(wire.User, "e (waits)")
			n.message("e")
			n.skill("sing", others)
			n.gives(wire.User, "f (ends)")
			n.skill("sing", mine)
			n.learns()
			n.goes()
			n.rests()
			n.got("f", noNews)

			n.who = "c"
			n.says("g (ends)")
			n.names("the first one again", n.message("g"), "sing: about sing", true)
			n.names("the first one again", n.message("g"), "paint", false)
		})
	}
}

// Messages for two models of one account wait together, and each names what its own may have.
func TestAClosedNoteOfTwoModels(t *testing.T) {
	n := newNoted(t, wire.Claude)
	n.gives(wire.User, "a (waits)")
	n.message("a")
	n.talk = "talk"
	n.skill("paint")
	n.a.mu.Lock()
	n.a.usage["c"] = wire.Account{ID: "c", Models: []wire.Model{{ID: "model-b"}, {ID: "model-c"}}}
	n.a.mu.Unlock()
	for _, x := range []string{"b", "c"} {
		c := n.command(wire.User, x, x+" (ends)")
		c.Model = "model-" + x
		n.a.do(t.Context(), c)
		eventually(t, x+" is on its way", func() bool { return len(n.a.preparing()) == 0 })
	}
	n.skill("paint", "model-c")
	n.learns()
	n.goes()
	n.rests()
	n.got("b", noNews)
	n.names("the message", n.message("c"), "+ - paint: about paint", true)
}

// An agent can end before it got its message. What comes before that is then worked out once
// more, from what the conversation had before it.
func TestAClosedNoteForAnotherAgent(t *testing.T) {
	n := newNoted(t, wire.Claude)
	n.says("a (ends)")
	n.rules("two")
	n.skill("paint")
	n.a.held.join("s", "b", false)
	job := agent.Job{Session: "s", Message: "b", Account: n.a.Config().Accounts[0], Conversation: "talk"}
	if _, news, err := n.a.withNotes(t.Context(), n.command(wire.User, "b", "b"), &job); err != nil {
		t.Fatal(err)
	} else {
		n.a.held.tells("s", "b", news)
	}
	begins := func() string {
		t.Helper()
		before, err := n.a.begins("s", "b", nil)
		if err != nil {
			t.Fatal(err)
		}
		return before
	}
	n.names("the first agent", begins(), "paint", true)
	n.skill("paint", "chatgpt")
	n.learns()
	again := begins()
	n.names("the next agent", again, "paint", false)
	n.names("the next agent", again, "- rule one\n+ rule two\n", true)
	n.names("the next agent", again, "propose_note", false)
	n.a.keepsNews("s", wire.Event{Kind: wire.Done})
	n.says("c (ends)")
	n.got("c", noNews)
}

// The app keeps the newest version of a note that it heard of, whatever told it first.
func TestTheNewestNotes(t *testing.T) {
	note := func(n int64, name string) wire.Note {
		return wire.Note{Kind: wire.Skill, Name: name, About: name, N: n}
	}
	gone := note(5, "a")
	gone.Gone = true
	var k newest
	had := []wire.Note{note(1, "a"), note(2, "b")}
	is := func(what string, want ...int64) {
		t.Helper()
		got := []int64{}
		for _, n := range k.now(had) {
			got = append(got, n.N)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", what, got, want)
		}
	}
	is("nothing heard", 1, 2)
	k.hearAll(wire.AllNotes{N: 5, Notes: []wire.Note{gone, note(2, "b"), note(4, "c")}})
	is("removed", 2)
	k.hear([]wire.Note{note(1, "a"), note(6, "b")})
	is("an old answer and a new one", 6)
	k.hearAll(wire.AllNotes{N: 5, Notes: []wire.Note{gone, note(2, "b")}})
	is("a list from before that", 6)
	k.hearAll(wire.AllNotes{N: 3, Notes: []wire.Note{note(1, "a"), note(3, "b")}})
	is("the server went back", 1, 3)
}
