package server

import (
	"slices"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// until waits for what the server does after some time.
func (p *tide) until(what string, is func() bool) {
	p.t.Helper()
	for end := time.Now().Add(inTime); !is(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			p.t.Fatal("not in time: " + what)
		}
	}
}

// soonLate has a Stop count as late after a moment.
func soonLate(t *testing.T) {
	was := hearsIn
	hearsIn = 20 * time.Millisecond
	t.Cleanup(func() { hearsIn = was })
}

func only(list []wire.Command, kinds ...string) []wire.Command {
	return slices.DeleteFunc(slices.Clone(list), func(c wire.Command) bool { return !slices.Contains(kinds, c.Type) })
}

// TestALateStopLeavesWhatWasSentAgain: a Stop is about its message alone. Whatever comes of
// it later does nothing to the message that a person sent again, and that one has a Stop of
// its own. The page says that a Stop did not arrive, or how its message ended, and not both.
func TestALateStopLeavesWhatWasSentAgain(t *testing.T) {
	for name, x := range map[string]struct{ begun, older bool }{
		"stopped before its turn":               {false, false},
		"stopped during its turn":               {true, false},
		"stopped before its turn, an older app": {false, true},
		"stopped during its turn, an older app": {true, true},
	} {
		t.Run(name, func(t *testing.T) {
			soonLate(t)
			p := newTide(t)
			p.l.hello.Presses = !x.older
			id, evs, err := p.s.store.Create(wire.Session{Title: "T", Computer: p.pc, Place: wire.Direct, Folder: "/w", Account: "c", Model: "m"}, "the work", "phone")
			if err != nil {
				t.Fatal(err)
			}
			path, one := "/api/sessions/"+id, wire.User+":"+evs[1].ID
			sent, _ := p.truly()
			p.happen(id, wire.Event{Kind: wire.Got, ID: wire.Has + one})
			if x.begun {
				p.happen(id, wire.Event{Kind: wire.Got, ID: one, OK: true}, wire.Event{Kind: wire.Text, Text: "half of it"})
			}
			// late waits until a Stop would be late, and looks at what the page says of it.
			late := func(what string) {
				t.Helper()
				if x.older {
					time.Sleep(3 * hearsIn)
				} else {
					p.until(what, func() bool { return p.row(id).Unheard })
				}
				if y := p.row(id); y.Unheard == x.older || len(y.Undone) != 0 || !busy(y) {
					t.Errorf("%s: %s, did not arrive %v, %+v", what, y.State, y.Unheard, y.Undone)
				}
			}
			ended := func(what string, seq int64) {
				t.Helper()
				if y := p.row(id); y.Unheard || busy(y) || len(y.Undone) != 1 || y.Undone[0].Seq != seq || y.Undone[0].By != "phone" {
					t.Fatalf("%s: %s, did not arrive %v, %+v", what, y.State, y.Unheard, y.Undone)
				}
			}
			goes := func(what string) {
				t.Helper()
				if y := p.row(id); y.Unheard || !busy(y) || len(y.Undone) != 0 {
					t.Errorf("%s: %s, did not arrive %v, %+v", what, y.State, y.Unheard, y.Undone)
				}
			}

			p.must("phone", "POST", path+"/stop", nil)
			p.must("phone", "POST", path+"/stop", nil)
			stops := only(sent(), "stop")
			if len(stops) != 2 || !slices.Equal(stops[0].Only, []string{one}) || !slices.Equal(stops[1].Only, []string{one}) {
				t.Fatalf("%+v", stops)
			}
			late("on a silent line")
			sent, _ = p.truly(id)
			again := only(sent(), "stop", wire.User)
			if len(again) != 1 || again[0].Type != "stop" || !slices.Equal(again[0].Only, []string{one}) || (again[0].ID == "") != x.older {
				t.Fatalf("over the next line: %+v", again)
			}
			late("over the next line")

			// The app confirms the Stop, and then ends the message.
			end := []wire.Event{{Kind: wire.Got, ID: one}, {Kind: wire.Done}}
			if x.begun {
				end = end[1:]
			}
			if !x.older {
				end = append([]wire.Event{{Kind: wire.Got, ID: "stop:" + again[0].ID}}, end...)
			}
			p.happen(id, end...)
			ended("it arrived", evs[1].Seq)
			if got := p.row(id).Undone[0].Sent; got != x.begun {
				t.Errorf("an agent had it: %v", got)
			}

			p.must("phone", "POST", path+"/messages", map[string]any{"again": evs[1].Seq, "account": "c", "model": "m"})
			goes("sent again")
			second := p.messages(id)[1]
			two := wire.User + ":" + second.ID
			if two == one {
				t.Fatal("both have the same name")
			}
			// What the app still says of the Stops from before, while the message is on its way.
			echo := []wire.Event{{Kind: wire.Done}}
			if !x.older {
				echo = []wire.Event{{Kind: wire.Got, ID: "stop:" + stops[0].ID}, {Kind: wire.Got, ID: "stop:" + stops[1].ID}, {Kind: wire.Done}}
			}
			p.happen(id, echo...)
			goes("a late word of the app")
			p.happen(id, wire.Event{Kind: wire.Got, ID: wire.Has + two}, wire.Event{Kind: wire.Got, ID: two, OK: true})
			time.Sleep(3 * hearsIn)
			goes("its turn")
			if list := only(sent(), "stop", wire.User); len(list) != 2 || list[1].Type != wire.User || list[1].ID != second.ID || list[1].Text != "the work" {
				t.Errorf("the app got %+v", list)
			}
			sent, _ = p.truly(id)
			if list := only(sent(), "stop", wire.User); len(list) != 0 {
				t.Errorf("over one more line: %+v", list)
			}
			goes("over one more line")

			pressed := time.Now()
			p.must("phone", "POST", path+"/stop", nil)
			if y := p.row(id); y.Unheard && time.Since(pressed) < hearsIn {
				t.Error("its own Stop counts as late at once")
			}
			own := only(sent(), "stop")
			if len(own) != 1 || !slices.Equal(own[0].Only, []string{two}) {
				t.Fatalf("its own Stop: %+v", own)
			}
			late("its own Stop")
			if !x.older {
				p.happen(id, wire.Event{Kind: wire.Got, ID: "stop:" + own[0].ID})
				goes("the agent takes a while to end")
			}
			p.happen(id, wire.Event{Kind: wire.Done})
			ended("its own end", second.Seq)
		})
	}
}

// TestAStopBesideWhatNeverLeft: one Stop ends a message that an update holds at the server,
// and is still on its way for the one before it, which the app has. Each says so for itself,
// and each goes away by itself.
func TestAStopBesideWhatNeverLeft(t *testing.T) {
	soonLate(t)
	p := newTide(t)
	p.l.hello.Presses = true
	id, evs, err := p.s.store.Create(wire.Session{Title: "T", Computer: p.pc, Place: wire.Direct, Folder: "/w", Account: "c", Model: "m"}, "the work", "phone")
	if err != nil {
		t.Fatal(err)
	}
	path, one := "/api/sessions/"+id, evs[1]
	p.s.deliver(id, evs[1:])
	p.happen(id, wire.Event{Kind: wire.Got, ID: wire.Has + wire.User + ":" + one.ID})
	p.updating(nil)
	sent, _ := p.truly(id)
	p.must("phone", "POST", path+"/messages", map[string]any{"text": "and this"})
	two := p.messages(id)[1]
	p.must("phone", "POST", path+"/stop", nil)
	list := only(sent(), "stop", wire.User)
	if len(list) != 1 || !slices.Equal(list[0].Only, []string{wire.User + ":" + one.ID}) {
		t.Fatalf("%+v", list)
	}
	p.until("the Stop is late", func() bool { return p.row(id).Unheard })
	if x := p.row(id); !busy(x) || len(x.Undone) != 1 || x.Undone[0].Seq != two.Seq || x.Undone[0].Sent {
		t.Errorf("%s %+v", x.State, x.Undone)
	}
	p.happen(id, wire.Event{Kind: wire.Got, ID: "stop:" + list[0].ID})
	if x := p.row(id); x.Unheard || !busy(x) || len(x.Undone) != 1 {
		t.Errorf("it arrived: %s, did not arrive %v, %+v", x.State, x.Unheard, x.Undone)
	}
	p.happen(id, wire.Event{Kind: wire.Got, ID: wire.User + ":" + one.ID}, wire.Event{Kind: wire.Done})
	if x := p.row(id); x.Unheard || busy(x) || len(x.Undone) != 2 || x.Undone[1].Seq != one.Seq || x.Undone[1].Sent {
		t.Errorf("it ended: %s, did not arrive %v, %+v", x.State, x.Unheard, x.Undone)
	}
}
