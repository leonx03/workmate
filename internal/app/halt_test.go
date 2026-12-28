package app

import (
	"slices"
	"testing"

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
