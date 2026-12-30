package app

import (
	"slices"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// told gives what the server hears of these messages, and each end.
func (a *App) told(session string) (list []string) {
	a.outbox.mu.Lock()
	defer a.outbox.mu.Unlock()
	for _, x := range a.outbox.queue {
		if ev := x.Event; x.Session == session && ev.Kind == wire.Got && ev.OK {
			list = append(list, ev.ID+" begins")
		} else if x.Session == session && ev.Kind == wire.Got {
			list = append(list, ev.ID)
		} else if x.Session == session && (ev.Kind == wire.Done || ev.Kind == wire.Stopped) {
			list = append(list, ev.Kind)
		}
	}
	return list
}

// A stop of a message that is not here ends it all the same: it was given back for an
// update, or it never came. That is told once, or it could end a later turn.
func TestAStopOfWhatIsNotHere(t *testing.T) {
	a, _ := newApp(t)
	stop := func(only ...string) { a.do(t.Context(), wire.Command{Type: "stop", Session: "s", Only: only}) }
	is := func(what string, want ...string) {
		t.Helper()
		if got := a.told("s"); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	stop("user:one")
	is("it never came", "user:one", wire.Done)

	// An older server can still send it after that.
	a.do(t.Context(), wire.Command{Type: wire.User, Session: "s", ID: "one", Text: "the work"})
	a.works.pending.Wait()
	is("it comes after its stop", "user:one", wire.Done)

	a.mu.Lock()
	a.taken["s"+"user:two"] = true
	a.mu.Unlock()
	a.held.join("s", "user:two", false)
	a.dropped("s", []string{"user:two"})
	stop("user:two", "user:three")
	is("given back", "user:one", wire.Done, "user:two", wire.Done, "user:three", wire.Done)

	stop("user:two") // told again after a break. Nothing here works, so it hears an end, as before.
	is("once more", "user:one", wire.Done, "user:two", wire.Done, "user:three", wire.Done, wire.Done)
}

// While an update holds all, a message that is given back does not break the link. The
// server is asked for it once all goes on: it can have sent it just before that.
func TestWhatIsGivenBackDuringAnUpdate(t *testing.T) {
	a, _ := newApp(t)
	asked := 0
	a.mu.Lock()
	a.relink = func() { asked++ }
	a.taken["s"+"user:one"], a.taken["s"+"user:two"] = true, true
	a.mu.Unlock()
	a.held.join("s", "user:one", false)
	a.held.join("s", "user:two", false)

	a.update.close()
	a.do(t.Context(), wire.Command{Type: wire.User, Session: "s", ID: "one", Text: "the work"}) // it is here still
	a.dropped("s", []string{"user:one"})
	if asked != 0 {
		t.Error("the link broke while all was held")
	}
	if a.taken["s"+"user:one"] {
		t.Error("it does not count when it comes again")
	}
	if a.reopen(); asked != 1 {
		t.Errorf("asked %d times when all went on", asked)
	}
	if a.reopen(); asked != 1 {
		t.Error("asked again for nothing")
	}
	if a.dropped("s", []string{"user:two"}); asked != 2 {
		t.Error("without an update it does not ask at once")
	}
}

// Beside a turn that goes on, only that message ends.
func TestAStopOfWhatIsNotHereLeavesTheTurn(t *testing.T) {
	n := newNoted(t, wire.Claude)
	one := n.gives(wire.User, "a (waits)")
	n.got("a", noNews)
	has := wire.Has + one
	want := []string{has, one + " begins", "user:gone", wire.Done}
	n.a.halt("s", "user:gone")
	n.a.halt("s", "user:gone")
	if got := n.a.told("s"); !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	n.goes()
	n.rests()
	if got := n.a.told("s"); !slices.Equal(got, append(want, wire.Done)) {
		t.Errorf("after the turn: %q", got)
	}
}

// The app says that it has a Stop before it says how the message of it ends. The same Stop
// once more is only confirmed: the message that a person sent again meanwhile goes on.
func TestAStopIsConfirmedBeforeItsMessageEnds(t *testing.T) {
	n := newNoted(t, wire.Claude)
	stop := func(id string) {
		n.a.do(t.Context(), wire.Command{Type: "stop", ID: id, Session: "s", Only: []string{"user:gone"}})
	}
	is := func(what string, want ...string) {
		t.Helper()
		if got := n.a.told("s"); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	stop("one")
	want := []string{"stop:one", "user:gone", wire.Done}
	is("it is not here", want...)

	again := n.gives(wire.User, "a (waits)")
	n.got("a", noNews)
	want = append(want, wire.Has+again, again+" begins")
	is("sent again", want...)
	stop("one")
	stop("two")
	want = append(want, "stop:one", "stop:two")
	is("the Stop once more, and another one", want...)
	n.goes()
	n.rests()
	is("it ended by itself", append(want, wire.Done)...)
}

// A message can come in just when older ones are given back. It goes back with them, before its
// agent gets it and without an end, and what comes after it on the same line is left alone.
func TestWhatComesWhileOthersAreGivenBack(t *testing.T) {
	a, _ := newApp(t)
	a.mu.Lock()
	a.relink = func() {}
	a.line = &downlink{}
	a.mu.Unlock()
	taken := func(id string) bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.taken["s"+id]
	}
	comes := func(id string) { // as in do, once it was seen that nothing was given back
		a.mu.Lock()
		a.taken["s"+id] = true
		a.mu.Unlock()
		a.held.join("s", id, false)
	}
	gives := func(id string) {
		a.prepare(t.Context(), wire.Command{Type: wire.User, Session: "s", Place: wire.Direct}, agent.Job{Session: "s", Message: id})
		a.works.pending.Wait()
	}
	comes("user:one")
	comes("user:two")
	a.dropped("s", []string{"user:one"})
	gives("user:two")
	a.do(t.Context(), wire.Command{Type: wire.User, Session: "s", ID: "three", Text: "the work"})
	if taken("user:one") || taken("user:two") || taken("user:three") {
		t.Error("one of them does not count when it comes again")
	}
	if got := a.told("s"); len(got) != 0 {
		t.Errorf("told %q", got)
	}

	a.mu.Lock()
	a.line = &downlink{} // the next line
	a.mu.Unlock()
	comes("user:two")
	gives("user:two") // there is no account, so it is refused
	if got := a.told("s"); !taken("user:two") || len(got) != 2 || got[0] != "user:two" {
		t.Errorf("on the next line: told %q", got)
	}
}
