package server

import (
	"testing"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// A session that another one starts, or gives a message, stays with an account,
// and so with the auto mode that this account has and no other.
func TestASupervisorGivesTheAutoModeOfTheAccount(t *testing.T) {
	n, pc := supervisorNet(t)
	l := n.srv.linkOf(pc)
	n.srv.mu.Lock()
	rights.Find(l.hello.Rights, "/w").Always = map[string][]string{"c": {"auto"}}
	n.srv.mu.Unlock()
	boss := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	start := func(q wire.SupervisorAsk) wire.Session {
		t.Helper()
		had := map[string]bool{}
		for _, x := range n.srv.store.List() {
			had[x.ID] = true
		}
		q.Session, q.Do, q.Folder, q.Text = boss, "start", "/w/group/project", "x"
		if _, err := n.ask(q); err != "" {
			t.Fatal(err)
		}
		for _, x := range n.srv.store.List() {
			if !had[x.ID] {
				return x
			}
		}
		t.Fatal("no session")
		return wire.Session{}
	}
	kid := start(wire.SupervisorAsk{})
	if kid.Account != "c" {
		t.Errorf("it works with %s", kid.Account)
	}
	n.finish(kid.ID, "done")
	n.finish(boss, "done")
	if _, err := n.ask(wire.SupervisorAsk{Session: boss, Do: "send", To: kid.ID, Text: "again"}); err != "" || n.session(kid.ID).Account != "c" {
		t.Errorf("after a message: %s %s", n.session(kid.ID).Account, err)
	}
	if x := start(wire.SupervisorAsk{Account: "Home", Model: "qwen"}); x.Account != "o" {
		t.Errorf("another account: %s", x.Account)
	}
}

func TestAPhoneOnlySwitchesAutoModeOff(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	zero := int64(0)
	h := withFolder(&zero)
	cmds, _ := n.connect("pc", "key", h)
	set := func(to string) int {
		return n.do("phone", "", "POST", "/api/folders", map[string]string{"computer": pc, "folder": "/home/me/Shop", "account": "a", "what": wire.Always, "allow": "auto", "to": to})
	}
	if got := set(wire.Yes); got != 403 {
		t.Errorf("on: %d", got)
	}
	h.Rights[0].Always = map[string][]string{"a": {"auto"}}
	n.do("pc", "key", "POST", "/api/app/folders", h.Rights)
	if got := set(wire.No); got != 204 {
		t.Errorf("off: %d", got)
	}
	if c := command(t, cmds); c.Cut == nil || c.Cut.Allow != "auto" || c.Cut.To != wire.No || c.Cut.By != "phone" {
		t.Errorf("%+v", c.Cut)
	}
}
