package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

func TestAModelAsksOnceInASession(t *testing.T) {
	a, home := newApp(t)
	dir := folder(t, home, "work")
	a.LinkFolder(dir)
	a.works.change("s", func(w *work) { w.Folder, w.Account, w.Place, w.Real = dir, "c", wire.Sandbox, "big-1" })
	look := agent.Action{What: wire.Run}
	if a.decide("s", look) != wire.No {
		t.Error("a session got something before there was an answer")
	}
	try := func(answer func(id string)) error {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- a.letIn(t.Context(), "s", a.works.get("s")) }()
		for range 500 {
			a.mu.Lock()
			id := ""
			for x := range a.asks {
				id = x
			}
			a.mu.Unlock()
			if id != "" {
				answer(id)
				break
			}
			select {
			case err := <-done:
				return err
			case <-time.After(5 * time.Millisecond):
			}
		}
		select {
		case err := <-done:
			return err
		case <-time.After(inTime):
			t.Fatal("no end")
			return nil
		}
	}
	if err := try(func(id string) {
		if a.answered("another session", id, true, false) {
			t.Error("another session gave the answer")
		}
		a.answered("s", id, false, false)
	}); err == nil {
		t.Error("it goes on after no")
	}
	if err := try(func(string) { a.interrupt("s") }); err == nil {
		t.Error("it goes on after stop")
	}
	if err := try(func(id string) { a.answered("s", id, true, false) }); err != nil {
		t.Fatal(err)
	}
	if a.decide("s", look) == wire.No {
		t.Error("nothing works after yes")
	}
	never := func(string) { t.Error("it asked again") }
	if err := try(never); err != nil {
		t.Error(err)
	}
	a.works.change("s", func(w *work) { w.Real = "big-2" })
	if err := may(a.Config().Folders, a.works.get("s")); err != errNotYet {
		t.Errorf("another model did not ask: %v", err)
	}
	if err := a.Change("phone", false, false, wire.Change{Folder: dir, Account: "c", Model: "big-2", What: wire.Who, To: wire.No}); err != nil {
		t.Fatal(err)
	}
	if err := try(never); err == nil {
		t.Error("a model works that never may")
	}
}

// After stop and a new message at once, the end of the stopped turn closes its
// own question and not the one about the new message.
func TestAQuestionOutlivesTheTurnBefore(t *testing.T) {
	m := newMemoryTest(t, 16<<30)
	m.opt.Agent.Decide = nil // so everything asks
	asks := func(n int) func() bool {
		return func() bool {
			got := 0
			for _, ev := range m.events("s") {
				if ev.Kind == wire.Ask {
					got++
				}
			}
			return got == n
		}
	}
	m.say(t.Context(), "s", "slow")
	m.until("the first turn asks", asks(1))
	m.mu.Lock()
	m.cfg.Folders[0].Who = map[string]wire.Rule{"default": {Use: wire.Asks}}
	m.mu.Unlock()
	m.halt("s")
	m.say(t.Context(), "s", "hello")
	m.until("the new message asks", asks(2))
	m.until("the first turn ends", func() bool { return m.has("s", wire.Done) })

	// What the server makes of it, also after it starts again.
	dir := t.TempDir()
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	id, _, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "slow", "me")
	s.Append(id, wire.Event{Kind: wire.User, ID: "2", Text: "hello"})
	last := ""
	for _, ev := range m.events("s") {
		if ev.Kind == wire.Ask {
			last = ev.ID
		}
		s.Append(id, ev)
	}
	if s, err = store.Open(dir); err != nil {
		t.Fatal(err)
	}
	if sum, _ := s.Session(id); sum.State != wire.Asking {
		t.Errorf("the session is %s while it waits for an answer", sum.State)
	}
	if _, open, _, _ := s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "old", OK: true}); open || m.answered("s", "old", true, true) {
		t.Error("the question of the stopped turn can still be answered")
	}
	if _, open, _, _ := s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: last, OK: true}); !open {
		t.Error("the question of the new turn cannot be answered")
	}
	if !m.answered("s", last, false, true) {
		t.Error("nobody waits for the answer any more")
	}
}

func TestALaterModelAsksFirst(t *testing.T) {
	a, home := newApp(t)
	dir := folder(t, home, "work")
	a.LinkFolder(dir)
	has := func(names ...string) {
		u := wire.Account{ID: "c", SignedIn: true}
		for _, n := range names {
			u.Models = append(u.Models, wire.Model{ID: n[:3], Real: n})
		}
		a.mu.Lock()
		a.usage["c"] = u
		a.mu.Unlock()
	}
	level := func(model string) string { return rights.Level(&a.Config().Folders[0], "c", model) }
	yes := wire.Change{Folder: dir, Account: "c", What: wire.Who, To: wire.Yes}

	// The models are not known yet when a person says yes.
	if err := a.Change("me", true, false, yes); err != nil {
		t.Fatal(err)
	}
	has("big-1")
	a.remember()
	has("big-2")
	a.remember()
	if level("big-1") != wire.Yes || level("big-2") != wire.Asks {
		t.Errorf("%s %s", level("big-1"), level("big-2"))
	}
	if err := a.Change("phone", false, false, yes); err != errWider {
		t.Errorf("a yes for later models from elsewhere: %v", err)
	}
	if err := a.Change("me", true, false, yes); err != nil || level("big-2") != wire.Yes {
		t.Errorf("%v %s", err, level("big-2"))
	}
	// A short name is not a model.
	if got := a.realModel(t.Context(), agent.Account{ID: "c"}, "big"); got != "big-2" {
		t.Error(got)
	}
}

// An older model that a session starts by its name keeps to what the user set for it.
func TestAnOlderModelKeepsItsRule(t *testing.T) {
	list := []wire.Folder{{Path: "/w", Direct: true, Who: map[string]wire.Rule{"c": {Use: wire.Yes}},
		Models: map[string]map[string]string{"c": {"claude-opus-4-6": wire.Asks, "claude-opus-4-7": wire.No}}}}
	at := func(model string) work {
		return work{Folder: "/w", Account: "c", Model: model, Real: model, Place: wire.Direct}
	}
	if err := may(list, at("claude-opus-4-8")); err != nil {
		t.Errorf("one without a rule: %v", err)
	}
	if err := may(list, at("claude-opus-4-6")); err != errNotYet {
		t.Errorf("one that asks first: %v", err)
	}
	if err := may(list, at("claude-opus-4-7")); err == nil || err == errNotYet {
		t.Errorf("one that never may: %v", err)
	}
}

// An own model reads a folder in its own one where nobody set anything. What is set there
// for one model counts for that model.
func TestAnOwnModelKeepsToTheRuleOfAModel(t *testing.T) {
	a, home := newApp(t)
	outer, inner := folder(t, home, "all"), folder(t, home, "all", "client")
	put1(t, filepath.Join(inner, "x.txt"), "plum")
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=x", "-c", "user.email=x@localhost", "commit", "-qm", "x"}} {
		c := exec.Command("git", args...)
		c.Dir, c.Env = outer, append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	a.LinkFolder(outer)
	if err := a.SetMode(wire.ModeAsk, nil); err != nil {
		t.Fatal(err)
	}
	let(t, a, wire.Change{Folder: outer, Account: "o", What: wire.Who}, wire.Change{Folder: inner, What: wire.Link, To: wire.Yes})
	look := func(what string, shut map[string]bool) {
		t.Helper()
		list := a.Config().Folders
		for model, want := range shut {
			w := work{Folder: outer, Account: "o", Model: model, Real: model, Place: wire.Direct}
			if got := slices.Contains(a.toldClosed(w), inner); got != want {
				t.Errorf("%s, %q: told that it is closed: %v", what, model, got)
			}
			if got := !a.mayRead(w, filepath.Join(inner, "x.txt")); got != want {
				t.Errorf("%s, %q: closed for reading: %v", what, model, got)
			}
			if got := a.nearby(list, w, "s", outer)(filepath.Join(inner, "x.txt")); got == want {
				t.Errorf("%s, %q: a command may name it: %v", what, model, got)
			}
			if !want {
				continue // the copy is made then, and that needs a sandbox
			}
			func() {
				defer func() {
					if recover() != nil {
						t.Errorf("%s, %q: it goes into the copy", what, model)
					}
				}()
				if _, err := a.fill(t.Context(), nil, outer, "o", model, "x", "x"); err == nil || !strings.Contains(err.Error(), "may not work in") {
					t.Errorf("%s, %q: the copy: %v", what, model, err)
				}
			}()
		}
	}
	if list := a.Config().Folders; !rights.JustAsks(list, rights.Find(list, inner), "o", "big") {
		t.Fatalf("it does not ask by the setting: %+v", list)
	}
	look("nothing set", map[string]bool{"big": false, "small": false, "": false})
	let(t, a, wire.Change{Folder: inner, Account: "o", Model: "big", What: wire.Who, To: wire.No})
	look("one on never", map[string]bool{"big": true, "small": false, "": true})
	let(t, a, wire.Change{Folder: inner, Account: "o", Model: "big", What: wire.Who, To: wire.Asks})
	look("one asks first", map[string]bool{"big": true, "small": false, "": true})
	let(t, a, wire.Change{Folder: inner, Account: "o", Model: "big", What: wire.Who, To: wire.Yes})
	look("one may", map[string]bool{"big": false, "small": false, "": false})
}

// Where a person set that an account or a model asks in a folder inside, taking that away is
// for the window, if a session around it then reads there. What gives nobody more goes from
// another device too.
func TestARuleThatAsksInAFolderInside(t *testing.T) {
	who := func(at, account, model, to string) wire.Change {
		return wire.Change{Folder: at, Account: account, Model: model, What: wire.Who, To: to}
	}
	for name, x := range map[string]struct {
		set   func(outer, inner string) []wire.Change
		off   func(inner string) wire.Change
		about string // the account and model that ask
		here  bool   // only in the window
	}{
		"own, one model": {func(o, i string) []wire.Change { return []wire.Change{who(i, "o", "big", wire.Asks)} },
			func(i string) wire.Change { return who(i, "o", "big", "") }, "o big", true},
		"own, one model, own rules":   {func(o, i string) []wire.Change { return []wire.Change{who(i, "o", "big", wire.Asks)} }, nil, "o big", true},
		"own, the account, own rules": {func(o, i string) []wire.Change { return []wire.Change{who(i, "o", "", wire.Asks)} }, nil, "o big", true},
		"own, both on ask, own rules": {func(o, i string) []wire.Change {
			return []wire.Change{who(o, "o", "", wire.Asks), who(i, "o", "", wire.Asks)}
		}, nil, "o big", true},
		"own, it follows, own rules":     {func(o, i string) []wire.Change { return []wire.Change{who(o, "o", "", wire.Asks)} }, nil, "o big", true},
		"claude, the account, own rules": {func(o, i string) []wire.Change { return []wire.Change{who(i, "c", "", wire.Asks)} }, nil, "c opus-1", true},
		"claude, one model, own rules":   {func(o, i string) []wire.Change { return []wire.Change{who(i, "c", "opus-1", wire.Asks)} }, nil, "c opus-1", true},

		"claude, one model": {func(o, i string) []wire.Change { return []wire.Change{who(i, "c", "opus-1", wire.Asks)} },
			func(i string) wire.Change { return who(i, "c", "opus-1", "") }, "c opus-1", false},
		"own, the account asks too": {func(o, i string) []wire.Change {
			return []wire.Change{who(i, "o", "", wire.Asks), who(i, "o", "big", wire.Asks)}
		},
			func(i string) wire.Change { return who(i, "o", "big", "") }, "o big", false},
		"own, never around it": {func(o, i string) []wire.Change {
			return []wire.Change{who(i, "o", "", wire.Asks), who(o, "o", "", wire.No), who(o, "c", "", wire.No)}
		}, nil, "", false},
		"nothing set": {func(o, i string) []wire.Change { return []wire.Change{who(o, "c", "", wire.No)} }, nil, "", false},

		"claude, by the setting": {func(o, i string) []wire.Change { return nil }, nil, "c opus-1", true},
		"claude, it follows":     {func(o, i string) []wire.Change { return []wire.Change{who(o, "c", "", wire.Asks)} }, nil, "c opus-1", true},
		// A yes is for the models of then. Another one asks, and one that is not known.
		"claude, yes inside and ask around it": {func(o, i string) []wire.Change { return []wire.Change{who(i, "c", "", wire.Yes)} }, nil, "c opus-3", true},
		"own, yes inside and ask around it": {func(o, i string) []wire.Change {
			return []wire.Change{who(o, "c", "", wire.No), who(i, "o", "", wire.Yes)}
		}, nil, "o ", true},
		"claude, yes in both": {func(o, i string) []wire.Change {
			return []wire.Change{who(i, "c", "", wire.Yes), who(o, "c", "", wire.Yes)}
		}, nil, "c ", true},
	} {
		t.Run(name, func(t *testing.T) {
			a, home := newApp(t)
			a.mu.Lock() // so a yes is for the models of now
			a.usage["c"] = wire.Account{ID: "c", SignedIn: true, Models: []wire.Model{{ID: "opus-1"}, {ID: "opus-2"}}}
			a.usage["o"] = wire.Account{ID: "o", SignedIn: true, Models: []wire.Model{{ID: "big"}, {ID: "small"}}}
			a.mu.Unlock()
			outer, inner := folder(t, home, "all"), folder(t, home, "all", "client")
			put1(t, filepath.Join(inner, "x.txt"), "plum")
			a.LinkFolder(outer)
			if err := a.SetMode(wire.ModeAsk, nil); err != nil {
				t.Fatal(err)
			}
			let(t, a, who(outer, "o", "", ""), who(outer, "c", "", ""), wire.Change{Folder: inner, What: wire.Link, To: wire.Yes})
			if set := x.set(outer, inner); len(set) > 0 {
				let(t, a, set...)
			}
			off, cut := wire.Change{Folder: inner, What: wire.Link, To: wire.No}, wire.Cut{N: 9, Folder: "all/client", Path: inner, What: wire.Link, To: wire.No}
			if x.off != nil {
				off = x.off(inner)
				cut = wire.Cut{N: 9, Folder: "all/client", Kind: wire.Own, Account: "Home", Model: off.Model, What: off.What}
				if off.Account == "c" {
					cut.Kind, cut.Account = wire.Claude, "Claude"
				}
			}
			reads := func() bool {
				id, model, _ := strings.Cut(x.about, " ")
				return id != "" && a.mayRead(work{Folder: outer, Account: id, Model: model, Real: model, Place: wire.Direct}, filepath.Join(inner, "x.txt"))
			}
			if reads() {
				t.Fatal("it does not ask")
			}
			was := a.Config().Folders
			if x.here {
				if err := a.Change("phone", false, false, off); err != errWider {
					t.Errorf("from elsewhere: %v", err)
				}
			}
			a.narrow(cut) // the app decides by itself what it does with it
			if same := rights.Same(was, a.Config().Folders); same != x.here || reads() {
				t.Errorf("after it came from elsewhere: the same %v, reads %v", same, reads())
			}
			if x.here {
				a.keep(func(c *Config) { c.Folders, c.Pending = was, nil })
				let(t, a, off)
				if !reads() {
					t.Error("a person here took it away, and it still asks")
				}
				if l := a.Config().Pending; len(l) > 0 {
					t.Errorf("other computers hear of it: %+v", l)
				}
			}
		})
	}
}

// Where the level stays the same, the words of a change say what is different.
func TestWhatIsSaidOfARuleThatAsks(t *testing.T) {
	a, home := newApp(t)
	outer, inner := folder(t, home, "all"), folder(t, home, "all", "client")
	a.LinkFolder(outer)
	if err := a.SetMode(wire.ModeAsk, nil); err != nil {
		t.Fatal(err)
	}
	let(t, a, wire.Change{Folder: outer, Account: "o", What: wire.Who}, wire.Change{Folder: outer, Account: "c", What: wire.Who}, wire.Change{Folder: inner, What: wire.Link, To: wire.Yes})
	who := func(account, model, to string) wire.Change {
		return wire.Change{Folder: inner, Account: account, Model: model, What: wire.Who, To: to}
	}
	reads := " reads here without a question, from a folder around it"
	for _, x := range []struct {
		c    wire.Change
		want []string
	}{
		{who("o", "big", wire.Asks), []string{"Home with big: work here: stays ask, also when its account changes"}},
		{who("o", "big", ""), []string{"Home with big: work here: follows its account again", "Home with a model that is not known" + reads, "Home with big" + reads}},
		{who("c", "opus-1", wire.Asks), []string{"Claude with opus-1: work here: stays ask, also when its account changes"}},
		{who("c", "opus-1", ""), []string{"Claude with opus-1: work here: follows its account again"}},
		{who("o", "", wire.Asks), []string{"Home: work here: stays ask, also when the setting changes"}},
		{wire.Change{Folder: inner, What: wire.Link, To: wire.No}, []string{"no own rules any more; those of " + outer + " count", "Claude" + reads, "Home" + reads}},
	} {
		for i := range x.want {
			x.want[i] = inner + ": " + x.want[i]
		}
		_, text, _, err := a.plan([]wire.Change{x.c})
		if err != nil || !slices.Equal(text, x.want) {
			t.Errorf("%+v: %v\n%s\nwant\n%s", x.c, err, strings.Join(text, "\n"), strings.Join(x.want, "\n"))
		}
		let(t, a, x.c)
	}
}

func TestNeverIsAlsoNeverFromAbove(t *testing.T) {
	a, home := newApp(t)
	outer, inner := folder(t, home, "all"), folder(t, home, "all", "client")
	a.LinkFolder(outer)
	a.LinkFolder(inner)
	w := work{Folder: outer, Account: "o", Place: wire.Direct}
	if got := a.hidden(a.Config().Folders, outer, "o", ""); len(got) != 0 || !a.mayRead(w, inner) {
		t.Errorf("an own model with a yes: %q", got)
	}
	a.Change("me", true, false, wire.Change{Folder: inner, Account: "o", What: wire.Who, To: wire.No})
	if got := a.hidden(a.Config().Folders, outer, "o", ""); !slices.Equal(got, []string{inner}) {
		t.Errorf("hidden: %q", got)
	}
	a.Change("me", true, false, wire.Change{Folder: outer, What: wire.Direct, To: wire.Yes})
	a.works.change("s", func(x *work) { *x = w })
	write := agent.Action{What: wire.Write, Paths: []string{filepath.Join(inner, "x.txt")}}
	if got := a.decide("s", write); got != wire.No {
		t.Errorf("it may write from above: %s", got)
	}
	a.Change("me", true, false, wire.Change{Folder: inner, Account: "o", What: wire.Who, To: wire.Asks})
	if got := a.decide("s", write); got != wire.Asks {
		t.Errorf("it may write from above without a question: %s", got)
	}
	a.Change("me", true, false, wire.Change{Folder: inner, Account: "o", What: wire.Who, To: wire.No})
	w.Reads = []string{inner}
	if a.mayRead(w, inner) {
		t.Error("an old yes for reading goes over never")
	}
}

func TestBeforeThereWasAskingNotSetMeantNo(t *testing.T) {
	list := []wire.Folder{{Path: "/a", Who: map[string]wire.Rule{"in": rights.Default}}}
	keepOut(list, []agent.Account{{ID: "in", Kind: wire.Claude}, {ID: "out", Kind: wire.Claude}})
	if rights.Level(&list[0], "in", "") != wire.Yes || rights.Level(&list[0], "out", "") != wire.No {
		t.Errorf("%+v", list)
	}
}

// A question before a session starts is about its own folder. Repositories of a
// folder around that need a yes there, or there would be no question at all.
func TestRepositoriesOfAFolderThatAsksFirst(t *testing.T) {
	outer := wire.Folder{Path: "/w", Repos: []string{"me/shop"}, Who: map[string]wire.Rule{"c": {Use: wire.Asks, Push: wire.Yes}}}
	inner := wire.Folder{Path: "/w/in", Who: map[string]wire.Rule{"c": rights.Default}}
	list := []wire.Folder{outer, inner}
	if reposFor(list, work{Folder: "/w", Account: "c"}) == nil {
		t.Error("a session gets no repositories of its own folder")
	}
	if w := (work{Folder: "/w/in", Account: "c"}); reposFor(list, w) != nil || mayMerge(list, w, "/w/in", "me/shop", wire.Asks) {
		t.Error("a way around the question")
	}
}

func TestAnswersThatAreKept(t *testing.T) {
	a, home := newApp(t)
	k := keeps{&a.works}
	yes := agent.Said{OK: true}
	for _, q := range []agent.Kept{{ID: "one", Hash: "1", Kinds: []string{"run make"}}, {ID: "here", Hash: "2", Here: true}, {ID: "none", Hash: "3"}} {
		if err := k.Keep("s", q); err != nil {
			t.Fatal(err)
		}
	}
	if a.answered("s", "here", true, false) {
		t.Error("only this window may approve that")
	}
	if a.answered("another", "one", true, true) || a.answered("s", "unknown", true, true) {
		t.Error("another question got the answer")
	}
	if !a.answered("s", "one", true, false) || !a.answered("s", "one", true, false) {
		t.Error("the same answer comes twice after a crash, and that does no harm")
	}
	if !a.answered("s", "here", false, false) || a.answered("s", "here", true, true) {
		t.Error("a no became a yes")
	}

	// After a start of the app, and once.
	a = again(t, home)
	k = keeps{&a.works}
	if _, there := k.Answer("s", "3", nil); there {
		t.Error("a question without an answer counts as one")
	}
	if _, there := k.Answer("another", "1", nil); there {
		t.Error("the answer counts in another session")
	}
	if _, there := k.Answer("s", "1", []string{"one"}); there {
		t.Error("the answer goes to another than who asked")
	}
	if got, there := k.Answer("s", "1", nil); !there || got != yes {
		t.Errorf("%+v %v", got, there)
	}
	if got, there := k.Answer("s", "2", nil); !there || got.OK {
		t.Errorf("%+v %v", got, there)
	}
	for _, x := range []*App{a, again(t, home)} {
		if _, there := (keeps{&x.works}).Answer("s", "1", nil); there {
			t.Error("the yes counts twice")
		}
		if x.answered("s", "one", true, true) {
			t.Error("a used answer comes back")
		}
	}

	// What cannot be written down does not count.
	k.Keep("s", agent.Kept{ID: "last", Hash: "4", Got: &yes})
	mend := breaks(a)
	if _, there := k.Answer("s", "4", nil); there {
		t.Error("a yes counts that can come back")
	}
	if k.Keep("s", agent.Kept{ID: "more", Hash: "5"}) == nil || len(a.works.get("s").Kept) != 1 {
		t.Errorf("%+v", a.works.get("s").Kept)
	}
	mend()
	if _, there := k.Answer("s", "4", nil); there {
		t.Error("a yes counts later, after the person was asked anew")
	}

	// It goes off the disk with the end of the turn, if not before.
	k.Keep("s", agent.Kept{ID: "left", Hash: "6", Got: &yes})
	mend = breaks(a)
	if k.Drop("s", "left") == nil || a.forgetAsked("s") == nil || len(a.works.get("s").Kept) != 0 {
		t.Errorf("%+v", a.works.get("s").Kept)
	}
	mend()
	if err := a.forgetAsked("s"); err != nil {
		t.Error(err)
	}
	if left := again(t, home).works.get("s").Kept; len(left) != 0 {
		t.Errorf("after a start: %+v", left)
	}
}

// breaks lets nothing be written about the sessions, until mend.
func breaks(a *App) (mend func()) {
	path := a.works.path
	set := func(to string) {
		a.works.mu.Lock()
		defer a.works.mu.Unlock()
		a.works.path = to
	}
	set(filepath.Join(path, "no", "such"))
	return func() { set(path) }
}

// Before a turn too, a yes only counts when an earlier one cannot come back.
func TestAYesBeforeATurnThatCannotBeUsedUp(t *testing.T) {
	a, _ := newApp(t)
	ev := wire.Event{Tool: "Rights", Text: "may it"}
	hash := agent.Same("before a turn", ev.Tool, ev.Text, ev.Detail, ev.Why)
	(keeps{&a.works}).Keep("s", agent.Kept{ID: "old", Hash: hash, First: true, Got: &agent.Said{OK: true}})
	mend := breaks(a)
	over := make(chan bool, 1)
	a.update.enter(t.Context(), "s")
	go func() { over <- a.ask(t.Context(), "s", ev).OK }()
	other := func(than string) (id string) {
		t.Helper()
		for range 1000 {
			a.mu.Lock()
			for x := range a.asks {
				id = x
			}
			a.mu.Unlock()
			if id != "" && id != than {
				return id
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("it is not asked anew")
		return ""
	}
	first := other("")
	if !a.answered("s", first, true, true) {
		t.Fatal("the answer is not taken")
	}
	next := other(first)
	mend()
	if !a.answered("s", next, true, true) || !<-over {
		t.Error("who asked did not get the yes")
	}
	if _, there := (keeps{&a.works}).Answer("s", hash, nil); there {
		t.Error("the yes from before counts too")
	}
}

// An answer is for the turn that goes on, and not for what comes after it.
func TestAnAnswerEndsWithItsTurn(t *testing.T) {
	a, _ := newApp(t)
	yes := &agent.Said{OK: true}
	left := func() int { return len(a.works.get("s").Kept) }
	keep := func() { keeps{&a.works}.Keep("s", agent.Kept{ID: "one", Hash: "1", Got: yes}) }
	for _, c := range []struct {
		name string
		do   func()
		left int
	}{
		{"it goes on", func() { a.held.join("s", "user:1", true); a.begins("s", "user:1", nil) }, 1},
		{"another message", func() { a.held.join("s", "user:2", false); a.begins("s", "user:2", nil) }, 0},
		{"the end", func() { a.opt.Agent.Emit("s", wire.Event{Kind: wire.Done}) }, 0},
		{"cut off", func() { a.opt.Agent.Emit("s", wire.Event{Kind: wire.Stopped, Cut: wire.CutOpen}) }, 1},
		{"parked", func() { a.opt.Agent.Emit("s", wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate}) }, 1},
		{"stopped", func() { a.interrupt("s") }, 0},
	} {
		if keep(); left() != 1 {
			t.Fatal("not kept")
		}
		if c.do(); left() != c.left {
			t.Errorf("%s: %d left", c.name, left())
		}
	}
}

// A kind can be approved with a question that waits for the end of an update.
func TestAKindOfAQuestionThatIsKept(t *testing.T) {
	a, dir, _ := direct(t)
	session := ""
	for id := range a.works.all {
		session = id
	}
	k := keeps{&a.works}
	k.Keep(session, agent.Kept{ID: "one", Hash: "1", Kinds: []string{"run git fetch"}})
	if err := a.allow(session, "one", wire.ThisSession); err != nil {
		t.Fatal(err)
	}
	if w := a.works.get(session); !slices.Contains(w.Allow, w.Account+" run git fetch") {
		t.Errorf("%q in %s", w.Allow, dir)
	}
	a.answered(session, "one", false, true)
	if err := a.allow(session, "one", wire.ThisSession); err == nil {
		t.Error("a kind is approved with a question that got a no")
	}
}

func TestPlacesAndHostsOutliveAStart(t *testing.T) {
	a, home := newApp(t)
	dir, stuff := folder(t, home, "work"), folder(t, home, "stuff")
	a.LinkFolder(dir)
	if err := a.Change("me", true, false, wire.Change{Folder: dir, Account: "c", What: wire.Who, To: wire.Yes}, wire.Change{Folder: dir, Account: "c", What: wire.Net, To: wire.Asks}); err != nil {
		t.Fatal(err)
	}
	a.keep(func(c *Config) { c.Far = true })
	a.works.change("s", func(w *work) {
		w.Folder, w.Account, w.Place, w.Hosts = dir, "c", wire.Sandbox, []string{"example.com"}
	})
	a.works.change("elsewhere", func(w *work) { w.Places = []string{stuff} })
	look := func(a *App, session, path string) error {
		ctx, stop := context.WithTimeout(t.Context(), 100*time.Millisecond) // a question finds no server here
		defer stop()
		_, err := a.farRead(ctx, &far{Far: wire.Far{ID: "f", Session: session, Do: wire.FarLook, Path: path}, answer: make(chan bool, 1)})
		return err
	}
	b := again(t, home)
	if ok, _ := b.mayReach("s", "example.com"); !ok {
		t.Error("the host is asked again")
	}
	other, _ := b.mayReach("s", "example.org")
	if elsewhere, _ := b.mayReach("elsewhere", "example.com"); other || elsewhere {
		t.Error("a yes counts for another host or session")
	}
	if err := look(b, "elsewhere", filepath.Join(stuff, "a")); err != nil {
		t.Errorf("the place is asked again: %v", err)
	}
	if look(b, "s", stuff) == nil || look(b, "elsewhere", home) == nil {
		t.Error("a yes counts for another place or session")
	}
	// The rights of this moment go first, and the switch takes the places back.
	if err := b.Change("me", true, false, wire.Change{Folder: dir, Account: "c", What: wire.Net, To: wire.No}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := b.mayReach("s", "example.com"); ok {
		t.Error("it reaches what is not allowed any more")
	}
	b.farChanged(false)
	b.farChanged(true)
	if look(again(t, home), "elsewhere", stuff) == nil {
		t.Error("the switch does not take a place back")
	}
}

func TestAHostIsApprovedOnce(t *testing.T) {
	m := newMemoryTest(t, 16<<30)
	m.cfg.Folders[0].Who = map[string]wire.Rule{"default": {Net: wire.Asks}}
	m.say(t.Context(), "s", "think")
	m.until("it is at work", func() bool { return m.opt.Agent.Working("s") })
	reach := make(chan bool, 1)
	go func() { ok, _ := m.mayReach("s", "example.com"); reach <- ok }()
	ask := ""
	m.until("it asks", func() bool {
		for _, ev := range m.events("s") {
			if ev.Kind == wire.Ask {
				ask = ev.ID
			}
		}
		return ask != ""
	})
	if !m.answered("s", ask, true, false) || !<-reach {
		t.Fatal("a yes is no yes")
	}
	var after works // as a new start reads it
	if err := after.open(m.works.path); err != nil || !slices.Equal(after.get("s").Hosts, []string{"example.com"}) {
		t.Errorf("%+v %v", after.get("s"), err)
	}
}

// asking waits until Workmate asks something before a turn, and gives its name.
func asking(t *testing.T, a *App) (id string) {
	t.Helper()
	eventually(t, "something is asked", func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		for x := range a.asks {
			id = x
		}
		return id != ""
	})
	return id
}

// What Workmate asks by itself ends too when nobody answers, and says that.
func TestNobodyAnsweredIsTold(t *testing.T) {
	a, home := newApp(t)
	dir := folder(t, home, "work")
	a.LinkFolder(dir)
	a.works.change("s", func(w *work) { w.Folder, w.Account, w.Place, w.Real = dir, "c", wire.Sandbox, "big-1" })

	// Before a turn: that does not begin.
	done := make(chan error, 1)
	begin := func() { go func() { done <- a.letIn(t.Context(), "s", a.works.get("s")) }() }
	leave := func(id string) {
		a.do(t.Context(), wire.Command{Type: wire.Answer, Session: "s", ID: id, OK: true, Keep: wire.ThisSession, Nobody: true}) // also with OK it is a no
	}
	begin()
	leave(asking(t, a))
	if err := <-done; err == nil || !strings.HasPrefix(err.Error(), "Nobody answered within 10 minutes") || !strings.Contains(err.Error(), "did not refuse") {
		t.Errorf("%v", err)
	}
	if len(a.works.get("s").Uses) > 0 {
		t.Error("it may work there")
	}

	// Kept over an update.
	k := keeps{&a.works}
	for _, first := range []bool{true, false} {
		q, y := fmt.Sprint("q", first), fmt.Sprint("y", first)
		k.Keep("s", agent.Kept{ID: q, Hash: "h", First: first})
		leave(q)
		if a.answered("s", q, true, true) || a.answered("s", q, false, true) {
			t.Error("an answer after it counts")
		}
		if got, there := k.Answer("s", "h", nil); !there || got.OK || !got.Nobody {
			t.Errorf("%+v", got)
		}
		k.Keep("s", agent.Kept{ID: y, Hash: "y", First: first})
		a.answered("s", y, true, true)
		leave(y)
		if got, there := k.Answer("s", "y", nil); !there || !got.OK || got.Nobody {
			t.Errorf("the yes that was first does not stand: %+v", got)
		}
	}

	// A tool of Workmate gives it in place of its words about the user.
	d := newDock(t)
	let(t, d.a, landsBy(d.dir, wire.No))
	d.person = func(wire.Event) (bool, bool) { return true, true }
	d.begin("s", greenAsk)
	d.a.lands.ask = func(string, wire.Event) (agent.Said, bool) { return agent.Said{Nobody: true}, true }
	if text, ok := d.use("other", greenAsk); ok || text != wire.NobodyText {
		t.Errorf("%v %q", ok, text)
	}
	if n := len(d.a.works.get("s").Lands); n != 1 {
		t.Errorf("%d wait: it counts as a refusal of the merge", n)
	}

	// About this computer, from a session elsewhere.
	x := &far{Far: wire.Far{ID: "f", Session: "s"}, asks: true, answer: make(chan bool, 1)}
	a.fars.all = map[string]*far{"f": x}
	a.do(t.Context(), wire.Command{Type: wire.FarAnswer, Session: "s", ID: "f", OK: true, Nobody: true})
	if <-x.answer || !x.nobody {
		t.Error("it is a yes, or a no of the user")
	}
}

// A command that waits in the middle of a step hears it itself: the turn can end with
// that command.
func TestNobodyAnsweredIsToldToACommand(t *testing.T) {
	m := memoryTestAt(t, 16<<30, &http.Client{Transport: trip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Header: http.Header{}}, nil
	})}, "workmate.example")
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m.cfg.Folders[0].Path = project(t, "me/shop", home, "work")
	m.cfg.Folders[0].Who = map[string]wire.Rule{"default": {Write: wire.Yes, Run: wire.Yes, Net: wire.Asks, Push: wire.Asks}}
	m.cfg.Folders[0].Always = map[string][]string{m.cfg.Accounts[0].ID: {kinds.Search}} // that says nothing about a site
	m.say(t.Context(), "s", "think")
	m.until("it is at work", func() bool { return m.opt.Agent.Working("s") })
	seen := 0
	for name, command := range map[string]func(n int) string{
		"GitHub": func(int) string {
			w := httptest.NewRecorder()
			m.gitHub("s", w, httptest.NewRequest("POST", "http://api.github.com/repos/me/shop/issues/1/comments", strings.NewReader(`{"body":"x"}`)))
			if w.Code != http.StatusForbidden {
				t.Errorf("the command got %d", w.Code)
			}
			return w.Body.String()
		},
		"the internet": func(n int) string {
			ok, why := m.mayReach("s", fmt.Sprintf("example%d.com", n))
			if ok {
				t.Error("the command reaches it")
			}
			if _, again := m.mayReach("s", fmt.Sprintf("example%d.com", n)); again != why {
				t.Errorf("a moment later it hears %q", again)
			}
			return why
		},
	} {
		for n, nobody := range []bool{true, false} {
			said := make(chan string, 1)
			go func() { said <- command(n) }()
			ask := ""
			m.until("it asks", func() bool {
				asks := slices.DeleteFunc(m.events("s"), func(ev wire.Event) bool { return ev.Kind != wire.Ask })
				if len(asks) > seen {
					ask = asks[seen].ID
				}
				return ask != "" || len(said) > 0
			})
			if ask == "" {
				t.Fatalf("%s: nothing is asked, and the command hears %q", name, <-said)
			}
			seen++
			m.do(t.Context(), wire.Command{Type: wire.Answer, Session: "s", ID: ask, Nobody: nobody})
			if got := <-said; strings.Contains(got, wire.NobodyText) != nobody || nobody && strings.Contains(got, "the user did not approve") {
				t.Errorf("%s, nobody answered: %v: the command hears %q", name, nobody, got)
			}
		}
	}
}

// Nobody answered, so what a person says after that in the window changes nothing.
func TestALateYesNeverCounts(t *testing.T) {
	a, dir, _ := direct(t)
	session := ""
	for id := range a.works.all {
		session = id
	}
	win := a.Window(Desktop{LoginURL: func() string { return "" }})
	press := func(id, more string) (int, string) {
		w := httptest.NewRecorder()
		win.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/sessions/"+session+"/answer", strings.NewReader(`{"id":"`+id+`","ok":true`+more+`}`)))
		return w.Code, w.Body.String()
	}
	k := keeps{&a.works}
	kinds := []string{"run git fetch"}
	rights := func() string { return fmt.Sprint(a.works.get(session).Allow, a.Config().Folders) }
	before := rights()
	k.Keep(session, agent.Kept{ID: "one", Hash: "1", Kinds: kinds})
	a.do(t.Context(), wire.Command{Type: wire.Answer, Session: session, ID: "one", Nobody: true})
	for _, more := range []string{"", `,"keep":"session"`, `,"keep":"always"`} {
		if code, text := press("one", more); code != http.StatusConflict || !strings.Contains(text, wire.LateText) {
			t.Errorf("%s: %d %s", more, code, text)
		}
	}
	if got, there := k.Answer(session, "1", nil); !there || got.OK || rights() != before {
		t.Errorf("%+v, %s in %s", got, rights(), dir)
	}

	// In time, in the same window: that stands, also what it approves for later.
	k.Keep(session, agent.Kept{ID: "two", Hash: "2", Kinds: kinds})
	if code, text := press("two", `,"keep":"session"`); code != http.StatusNoContent {
		t.Fatal(code, text)
	}
	a.do(t.Context(), wire.Command{Type: wire.Answer, Session: session, ID: "two", Nobody: true})
	if got, there := k.Answer(session, "2", nil); !there || !got.OK || rights() == before {
		t.Errorf("%+v, %s", got, rights())
	}
}
