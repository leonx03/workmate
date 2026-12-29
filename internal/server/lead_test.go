package server

import (
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// A report that comes while the folder of a coordinator is held waits, and the coordinator
// hears it once, at the new place. It still leads the sessions that went along.
func TestACoordinatorMovesWithItsSessions(t *testing.T) {
	n, pc := supervisorNet(t)
	boss := n.begin(pc, "/w/a", "c", "big", wire.Coordinator)
	n.takes(boss)
	made, why := n.ask(wire.SupervisorAsk{Session: boss, Do: "start", Text: "paint it", Title: "Paint"})
	if why != "" {
		t.Fatal(why)
	}
	id := strings.TrimSuffix(strings.Fields(made.Text)[2], ".")
	n.finish(boss, "It is at work.")
	m := &moving{net: n, pc: pc}
	if x := m.hold(id1, "/w/a", "/w/b"); len(x.InWay) != 1 || x.InWay[0].ID != id {
		t.Fatalf("%+v", x)
	}

	// The end of that work comes while the folder of the coordinator is held. The server
	// looks at the sessions once more after that, so it is put in between here.
	n.srv.reports.Lock() // no report goes yet
	done1 := make(chan struct{})
	go func() { n.finish(id, "It is painted."); close(done1) }()
	for n.session(id).State != wire.Idle {
	}
	if x := m.hold(id1, "/w/a", "/w/b"); !x.Held {
		t.Fatalf("%+v", x)
	}
	n.srv.reports.Unlock()
	<-done1
	if x := n.session(boss); busy(x) {
		t.Fatal("the coordinator got work in a folder that is held")
	}
	m.must(wire.MoveAsk{Do: wire.MoveDone, ID: id1, Folders: moved(n.srv.linkOf(pc).hello.Rights, "/w/a", "/w/b")})
	x := n.session(boss)
	if x.Folder != "/w/b" || x.Title != "Coordinator of b" || !busy(x) {
		t.Fatalf("%+v", x)
	}
	if ev := n.last(boss); ev.Kind != wire.User || ev.From != id || !strings.Contains(ev.Text, "It is painted.") {
		t.Errorf("%+v", ev)
	}
	n.srv.tellHeld(pc)
	reports := 0
	evs, _ := n.srv.store.Events(boss, 0, 0, 100)
	for _, ev := range evs {
		if ev.From == id {
			reports++
		}
	}
	if reports != 1 {
		t.Errorf("it heard that %d times", reports)
	}
	if look, why := n.ask(wire.SupervisorAsk{Session: boss, Do: "look"}); why != "" || !strings.Contains(look.Text, id) || !strings.Contains(look.Text, "/w/b") {
		t.Errorf("%s %s", look.Text, why)
	}
	if got := n.session(id); got.Folder != "/w/b" || got.Parent != boss {
		t.Errorf("%+v", got)
	}
}

func moved(list []wire.Folder, from, to string) (out []wire.Folder) {
	for _, f := range list {
		if f.Path == from {
			f.Path = to
		}
		out = append(out, f)
	}
	return out
}
