package server

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/laid"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// lead begins a lead that the coordinator started, and makes it the thread that asks.
func (k *askNet) lead() (coordinator string) {
	k.t.Helper()
	id, _, err := k.srv.store.Create(wire.Session{Title: "a lead", Parent: k.boss, Role: wire.Lead, Computer: k.pc, Place: wire.Direct, Folder: "/w", Account: "c", Model: "big"}, "go", wire.Coordinator)
	if err != nil {
		k.t.Fatal(err)
	}
	coordinator, k.boss = k.boss, id
	return coordinator
}

// words are the messages about a private task that the thread that asked got.
func (k *askNet) words() []wire.Event {
	k.t.Helper()
	evs, err := k.srv.store.Events(k.boss, 0, 0, 1000)
	if err != nil {
		k.t.Fatal(err)
	}
	return slices.DeleteFunc(evs, func(ev wire.Event) bool {
		return ev.Kind != wire.User || !strings.Contains(ev.Text, "The private task that you asked for: ")
	})
}

func (k *askNet) forgets() {
	k.t.Helper()
	k.srv.privateNews("")
	k.until("nothing is left to tell", func() bool { k.srv.asks.mu.Lock(); defer k.srv.asks.mu.Unlock(); return len(k.srv.asks.all) == 0 })
}

// What Workmate tells of a private task wakes the thread that asked, once, and is no message of a
// person: who leads that thread and how long it went on without one stay as they were.
func TestTheEndOfAPrivateTaskIsNoMessageOfAPerson(t *testing.T) {
	for _, led := range []bool{false, true} {
		for _, wrote := range []bool{false, true} {
			t.Run(fmt.Sprintf("led %v, a person wrote %v", led, wrote), func(t *testing.T) {
				k := newAskNet(t)
				if led {
					k.lead()
				}
				x := k.asks()
				k.finish(k.boss, "I wait")
				if wrote {
					k.write(k.boss, "and this")
					k.finish(k.boss, "yes")
				}
				was := k.session(k.boss)
				k.says(map[string]any{"do": "refuse", "ask": x.ID}, 200)
				k.hears("did not start")
				k.until("its agent gets it", func() bool {
					c := command(k.t.(*testing.T), k.line)
					return c.Type == wire.User && c.Session == k.boss && strings.Contains(c.Text, "did not start")
				})
				k.forgets()
				list := k.words()
				if len(list) != 1 {
					t.Fatalf("it heard %d", len(list))
				}
				now := k.session(k.boss)
				if now.Alone != was.Alone+1 {
					t.Errorf("%d in a row without a person, and it was %d", now.Alone, was.Alone)
				}
				if now.Wrote != was.Wrote || now.Aside || now.Asker != now.Parent || now.Supervised() != (led && !wrote) {
					t.Errorf("wrote %v, aside %v, asker %q, supervised %v", now.Wrote, now.Aside, now.Asker, now.Supervised())
				}
				if _, is := byPerson(list[0]); is || !list[0].ByWorkmate() {
					t.Errorf("it passes for a message of a person: %+v", list[0])
				}
				if who, _ := k.srv.backMessage(now, list[0]); who != "Workmate" {
					t.Errorf("%q wrote it", who)
				}
			})
		}
	}
}

// A question that a led thread asks after that is left out in time, as before.
func TestAQuestionAfterAPrivateTaskIsLeftOut(t *testing.T) {
	k := newAskNet(t)
	k.hello.Nobody = true
	k.links()
	k.lead()
	x := k.asks()
	k.finish(k.boss, "I wait")
	k.says(map[string]any{"do": "refuse", "ask": x.ID}, 200)
	k.hears("did not start")
	k.net.takes(k.boss)
	k.happen(k.boss, wire.Event{Kind: wire.Ask, ID: "one", Tool: "Bash", Text: "make it"})
	k.srv.lookNobody()
	k.srv.nobody.mu.Lock()
	k.srv.nobody.now = func() time.Time { return time.Now().Add(usualWaits.Wait) }
	k.srv.nobody.mu.Unlock()
	k.srv.lookNobody()
	if !k.srv.store.WasLeft(k.boss, "one") {
		t.Error("it waits on")
	}
}

// After too many in a row it hears nothing, and then all the same once a person wrote there.
func TestTheEndOfAPrivateTaskWaitsForAPerson(t *testing.T) {
	k := newAskNet(t)
	x := k.asks()
	k.finish(k.boss, "I wait")
	for range maxAlone - 1 {
		k.srv.store.Append(k.boss, wire.Event{Kind: wire.User, ID: store.NewID(), Text: "x", From: "someone", Account: "c", Model: "big"}, wire.Event{Kind: wire.Done})
	}
	k.says(map[string]any{"do": "refuse", "ask": x.ID}, 200)
	k.hears("did not start")
	k.forgets()
	k.net.takes(k.boss)
	x = k.asks()
	k.finish(k.boss, "I wait again")
	k.says(map[string]any{"do": "refuse", "ask": x.ID}, 200)
	if !k.srv.tellAsks() || len(k.words()) != 1 {
		t.Errorf("it heard %d", len(k.words()))
	}
	k.write(k.boss, "go on")
	k.until("it hears it now", func() bool { return len(k.words()) == 2 })
	k.forgets()
	if n := len(k.words()); n != 2 || k.session(k.boss).Alone != 1 {
		t.Errorf("it heard %d, and %d in a row", n, k.session(k.boss).Alone)
	}
}

// The same for what Workmate tells of a key change.
func TestAWordOfAKeyChangeIsNoMessageOfAPerson(t *testing.T) {
	k := newKeyNet(t, true)
	id, _, err := k.srv.store.Create(wire.Session{Title: "a lead", Parent: k.boss, Role: wire.Lead, Computer: k.pc, Place: wire.Direct, Folder: "/w", Account: "c", Model: "big"}, "go", wire.Coordinator)
	if err != nil {
		t.Fatal(err)
	}
	k.finish(id, "I wait")
	was := k.session(id)
	if code, text := k.said("pc", "key", "POST", "/api/app/keychanges/tell", wire.KeyTell{ID: "one", Session: id, End: laid.StillWorks}); code != 204 {
		t.Fatalf("%d %s", code, text)
	}
	if now := k.session(id); now.Alone != was.Alone+1 || !now.Supervised() || now.Asker != k.boss {
		t.Errorf("%d in a row and it was %d, supervised %v, asker %q", now.Alone, was.Alone, now.Supervised(), now.Asker)
	}
	if list := k.srv.store.Pending(id); len(list) != 1 || !strings.HasPrefix(list[0].Text, store.FromWorkmate) || !list[0].ByWorkmate() {
		t.Errorf("it hears %+v", list)
	}
}
