package server

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

func TestStressLink(t *testing.T) {
	var most time.Duration
	seen := 0
	for i := range 25 {
		n := newNet(t)
		pc := n.join("pc", "key")
		n.join("phone", "")
		hello := wire.Hello{Run: "r1", Pauses: true, Folders: []string{"/w"}, Accounts: []wire.Account{{ID: "c", Kind: wire.Claude, SignedIn: true}}}
		r, cut := n.connect("pc", "key", hello)
		ids := []string{}
		for range 6 {
			id := n.begin(pc, "/w", "c", "", "")
			n.happen(id, wire.Event{Kind: wire.Got, OK: true, ID: wire.User + ":" + n.srv.store.Pending(id)[0].ID}, wire.Event{Kind: wire.Text, Text: "a"})
			ids = append(ids, id)
		}
		n.srv.Prepare("")
		p := until(t, r, wire.PauseGather)
		n.srv.updates.change(p.ID, func(x *update) { x.Phase = wire.UpdateReady })
		for _, id := range ids[:3] {
			n.happen(id, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate})
		}
		if i%2 == 0 {
			cut()
		}
		hello.Run, hello.Live = "r2", ids
		var wg sync.WaitGroup
		for k, id := range ids[3:] {
			wg.Go(func() {
				time.Sleep(time.Duration(i%5) * time.Millisecond)
				if code := n.do("pc", "key", "POST", "/api/app/events", []wire.Posted{{Session: id, Event: wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Src: "late" + fmt.Sprint(i, k), N: 1}}}); code != 204 {
					t.Error(code)
				}
			})
		}
		if i%3 == 0 {
			wg.Go(func() { n.srv.CallOff() })
		}
		var linked, done time.Time
		wg.Go(func() {
			for end := time.Now().Add(20 * time.Second); time.Now().Before(end); {
				x := n.srv.UpdateState(false)
				on := len(x.Apps) == 1 && x.Apps[0].Run == "r2"
				if on && linked.IsZero() {
					linked = time.Now()
				}
				if on && x.Phase == wire.UpdateReady {
					seen++
				}
				if on && x.Phase != wire.UpdateReady {
					done = time.Now()
					return
				}
			}
		})
		n.connect("pc", "key", hello)
		wg.Wait()
		if done.IsZero() {
			t.Fatalf("round %d: it stays ready: %+v", i, n.srv.UpdateState(false))
		}
		most = max(most, done.Sub(linked))
		for _, id := range ids {
			ons := 0
			evs, _ := n.srv.store.Events(id, 0, 0, 500)
			for _, ev := range evs {
				if ev.Kind == wire.User && ev.Cut == wire.CutUpdate {
					ons++
				}
			}
			if n.session(id).Parked || ons != 1 {
				t.Errorf("round %d: %+v went on %d times", i, n.session(id), ons)
			}
		}
	}
	t.Logf("looked while ready and linked %d times, at most %v", seen, most)
}
