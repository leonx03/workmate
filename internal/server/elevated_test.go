package server

import (
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

func TestWhoSwitchesAdmin(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("laptop", "key2")
	n.join("phone", "")
	zero := int64(0)
	hello := withFolder(&zero)
	hello.Admin = &wire.Admin{Ready: true, Sessions: map[string]wire.AdminOn{}}
	cmds, _ := n.connect("pc", "key", hello)
	n.connect("laptop", "key2", withFolder(&zero))
	id, _, _ := n.srv.store.Create(wire.Session{Title: "t", Computer: pc, Folder: "/home/me/Shop"}, "hi", "me")
	put, _, _ := n.srv.store.Create(wire.Session{Title: "away", Computer: pc, Folder: "/home/me/Shop"}, "hi", "me")
	n.finish(put, "done")
	way := "/api/computers/" + pc + "/admin"
	next := func() (c wire.Command) {
		t.Helper()
		for c.Type != wire.UseAdmin {
			c = command(t, cmds)
		}
		return c
	}
	on := wire.AdminWord{Do: wire.AdminTurnOn}
	for _, x := range []struct {
		name, peer, key string
		word            wire.AdminWord
		want            int
	}{
		{"the computer itself", "pc", "key", on, 403},
		{"a browser beside its agents", "pc", "", on, 403},
		{"another computer", "laptop", "key2", on, 403},
		{"a browser beside other agents", "laptop", "", on, 403},
		{"somebody that is not let in", "stranger", "", on, 403},
		{"a time that nobody can choose", "phone", "", wire.AdminWord{Do: wire.AdminTurnOn, Minutes: 7}, 400},
		{"what only Workmate says", "phone", "", wire.AdminWord{Do: wire.AdminDrop, Session: id}, 400},
		{"a session that is not there", "phone", "", wire.AdminWord{Do: wire.AdminTurnOn, Session: "none"}, 404},
	} {
		if got := n.do(x.peer, x.key, "POST", way, x.word); got != x.want {
			t.Errorf("%s: %d, want %d", x.name, got, x.want)
		}
	}
	if got := n.do("phone", "", "POST", way, wire.AdminWord{Do: wire.AdminTurnOn, Session: id, Minutes: 60}); got != 204 {
		t.Fatalf("a phone: %d", got)
	}
	if c := next(); c.Text != wire.AdminTurnOn || c.Session != id || c.Minutes != 60 || c.By == "" {
		t.Errorf("%+v", c)
	}
	for _, peer := range []string{"pc", "laptop", "phone"} { // whoever wants less gets it
		key := map[string]string{"pc": "key", "laptop": "key2"}[peer]
		if got := n.do(peer, key, "POST", way, wire.AdminWord{Do: wire.AdminNone}); got != 204 {
			t.Errorf("%s switches it off: %d", peer, got)
		} else if c := next(); c.Text != wire.AdminNone {
			t.Errorf("%+v", c)
		}
	}
	if got := n.do("phone", "", "POST", "/api/sessions/"+put+"/archive", map[string]bool{"ok": true}); got != 204 {
		t.Errorf("putting away: %d", got)
	} else if c := next(); c.Text != wire.AdminDrop || c.Session != put {
		t.Errorf("putting a session away: %+v", c)
	}

	// The page shows what the app says, and only the app of that computer says it.
	now := wire.Admin{Sessions: map[string]wire.AdminOn{id: {By: "phone"}}}
	if got := n.do("phone", "", "POST", "/api/app/admin", now); got != 403 {
		t.Errorf("a phone says how it is: %d", got)
	}
	if got := n.do("pc", "key", "POST", "/api/app/admin", now); got != 204 {
		t.Errorf("the app says how it is: %d", got)
	}
	for _, c := range n.srv.state().Computers {
		if c.ID == pc && (c.Admin == nil || c.Admin.Sessions[id].By != "phone") || c.ID != pc && c.Admin != nil {
			t.Errorf("%s: %+v", c.Name, c.Admin)
		}
	}
	if got := n.do("phone", "", "POST", way, on); got != 409 {
		t.Errorf("before the helper is set up: %d", got)
	}
}

func TestAnAppThatDoesNotKnowAdmin(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	zero := int64(0)
	n.connect("pc", "key", withFolder(&zero))
	if got := n.do("phone", "", "POST", "/api/computers/"+pc+"/admin", wire.AdminWord{Do: wire.AdminTurnOn}); got != 400 {
		t.Errorf("%d", got)
	}
}

// A coordinator puts a session away in its own way, and that takes Admin away too.
func TestASupervisorPutsAwayWhatHasAdmin(t *testing.T) {
	n, pc := supervisorNet(t)
	boss := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	if _, err := n.ask(wire.SupervisorAsk{Session: boss, Do: "start", Folder: "/w/a", Account: "c", Model: "small", Text: "the hall", Title: "Hall"}); err != "" {
		t.Fatal(err)
	}
	kid := ""
	for _, x := range n.srv.store.List() {
		if x.Parent == boss {
			kid = x.ID
		}
	}
	n.finish(kid, "done")
	hello := n.srv.linkOf(pc).hello
	hello.Admin = &wire.Admin{Ready: true, Sessions: map[string]wire.AdminOn{kid: {}}}
	cmds, _ := n.connect("pc", "key", hello)
	if _, err := n.ask(wire.SupervisorAsk{Session: boss, Do: "archive", To: kid}); err != "" || !n.session(kid).Archived {
		t.Fatal("not archived: ", err)
	}
	for {
		if c := command(t, cmds); c.Type == wire.UseAdmin {
			if c.Text != wire.AdminDrop || c.Session != kid {
				t.Errorf("%+v", c)
			}
			return
		}
	}
}
