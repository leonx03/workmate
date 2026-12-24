package app

import (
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
