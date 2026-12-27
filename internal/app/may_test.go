package app

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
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
		case <-time.After(5 * time.Second):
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
	go func() { over <- a.ask(t.Context(), "s", ev) }()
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
		{"it goes on", func() { a.held.join("s", "user:1", true); a.begins("s", "user:1") }, 1},
		{"another message", func() { a.held.join("s", "user:2", false); a.begins("s", "user:2") }, 0},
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
	if !b.mayReach("s", "example.com") {
		t.Error("the host is asked again")
	}
	if b.mayReach("s", "example.org") || b.mayReach("elsewhere", "example.com") {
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
	if b.mayReach("s", "example.com") {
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
	go func() { reach <- m.mayReach("s", "example.com") }()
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
