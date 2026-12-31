//go:build !windows

package app

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// twoAccounts is a folder where only the account o goes on without a question.
func twoAccounts(t *testing.T) (*network, *http.Client, *App, string, agent.Action) {
	n, phone := newNetwork(t)
	a := n.computer("pc")
	dir, _ := filepath.EvalSymlinks(folder(t, t.TempDir(), "shop"))
	linkDirect(t, a, dir)
	if err := a.Change("me", true, false, wire.Change{Folder: dir, Account: "o", What: wire.Net, To: wire.Yes}, wire.Change{Folder: dir, Account: "c", What: wire.Net, To: wire.Asks}); err != nil {
		t.Fatal(err)
	}
	return n, phone, a, dir, agent.Action{What: wire.Net, URL: "https://example.com"}
}

// A message for another account can come in while the agent of the first one is
// at work. That is refused, and the session stays with the account at work.
func TestARefusedMessageKeepsTheAccount(t *testing.T) {
	n, phone, a, dir, act := twoAccounts(t)
	id := n.session(phone, a, dir, "c")
	was, may := a.works.get(id), a.decide(id, act)
	a.do(t.Context(), wire.Command{Type: wire.User, Session: id, ID: "two", Folder: dir, Place: wire.Direct, Account: "o", Model: "m", Text: "go on"})
	eventually(t, "it is refused", func() bool { return len(a.preparing()) == 0 })
	if !a.opt.Agent.Working(id) || !a.opt.Agent.Ready(id, "c", "", nil) {
		t.Fatal("the first agent is not at work any more")
	}
	if now := a.works.get(id); now.Account != was.Account || now.Real != was.Real || a.decide(id, act) != may {
		t.Errorf("the agent of %s goes by the account %s: %s, and was %s", was.Account, now.Account, a.decide(id, act), may)
	}
}

// models is a keeper whose account has two models by name.
func models(t *testing.T, change ...func(*keeper)) *keeper {
	k := newKeeper(t, change...)
	k.app.mu.Lock()
	k.app.usage["c"] = wire.Account{SignedIn: true, Models: []wire.Model{{ID: "", Real: "first-1"}, {ID: "other", Real: "other-1"}}}
	k.app.mu.Unlock()
	return k
}

// sends gives the app a message for an account and model, and waits until the
// agent has it, or has it in line.
func (k *keeper) sends(id, account, model, text string) {
	k.t.Helper()
	k.app.do(k.t.Context(), wire.Command{Type: wire.User, Session: k.id, ID: id, Folder: filepath.Join(k.dir, "work"), Place: wire.Direct, Account: account, Model: model, Text: text})
	eventually(k.t, id+" is on its way", func() bool { return len(k.app.preparing()) == 0 })
}

func (k *keeper) goesBy(when, account, real string) {
	k.t.Helper()
	if w := k.app.works.get(k.id); w.Account != account || w.Real != real {
		k.t.Errorf("%s: the session goes by %s with %q, not %s with %q", when, w.Account, w.Real, account, real)
	}
}

// The agent at work also keeps its model, and a message that is taken back
// while it waits changes nothing.
func TestAWaitingMessageKeepsTheModel(t *testing.T) {
	k := models(t)
	k.begin("think about one")
	eventually(t, "the first is at work", func() bool { return k.times("one") == 1 && len(k.app.preparing()) == 0 })
	k.sends("two", "c", "other", "answer two")
	k.goesBy("while the message waits", "c", "first-1")
	k.app.halt(k.id, wire.User+":two")
	k.goesBy("after it is taken back", "c", "first-1")
}

// The model changes when the turn of the message begins, not before it.
func TestAModelChangesWithItsTurn(t *testing.T) {
	k := models(t)
	host, before := k.app.opt.Agent, make(chan work, 2)
	begin := host.Begin
	host.Begin = func(session, id string, first *string) (string, error) {
		before <- k.app.works.get(session)
		return begin(session, id, first)
	}
	k.begin("slow one")
	eventually(t, "the first is at work", func() bool { return k.times("one") == 1 && len(k.app.preparing()) == 0 })
	<-before
	k.sends("two", "c", "other", "think about two")
	eventually(t, "the second is at work", func() bool { return k.times("two") == 1 })
	if w := <-before; w.Real != "first-1" {
		t.Errorf("the turn before it ended with %q", w.Real)
	}
	k.goesBy("in the turn of the message", "c", "other-1")
}

// An agent at rest makes way for that of another account, and is gone before
// the session goes by the other one.
func TestAnAgentAtRestMakesWay(t *testing.T) {
	k := models(t)
	k.app.keep(func(c *Config) {
		c.Accounts = append(c.Accounts, agent.Account{ID: "d", Name: "Other seat", Kind: wire.Claude, Dir: folder(t, k.dir, "other")})
		c.Folders[0].Who["d"] = wire.Rule{}
	})
	k.begin("answer one")
	eventually(t, "the first is answered", func() bool { return k.count(wire.Done) == 1 && len(k.app.preparing()) == 0 })
	k.sends("two", "d", "", "think about two")
	eventually(t, "the second is at work", func() bool { return k.times("two") == 1 })
	k.goesBy("after the switch", "d", "")
	if !k.app.opt.Agent.Has(k.id, "d") {
		t.Error("another agent is at work")
	}
}

// A message can wait long, and what its model may do can change meanwhile.
func TestATurnBeginsByTheRulesOfNow(t *testing.T) {
	a, home := newApp(t)
	dir := folder(t, home, "work")
	a.LinkFolder(dir)
	a.keep(func(c *Config) {
		c.Folders[0].Sandbox = true
		c.Folders[0].Who = map[string]wire.Rule{"c": {}}
		c.Folders[0].Models = map[string]map[string]string{"c": {"big-1": wire.No}}
	})
	a.works.change("s", func(w *work) { w.Folder, w.Account, w.Place, w.Real = dir, "c", wire.Sandbox, "small-1" })
	a.held.join("s", "two", false)
	a.held.changes("s", "two", func(w *work) { w.Real = "big-1" })
	if _, err := a.begins("s", "two", nil); err == nil || a.works.get("s").Real != "small-1" {
		t.Errorf("the turn begins: %v, with %q", err, a.works.get("s").Real)
	}
	a.held.changes("s", "two", func(w *work) { w.Real = "small-2" })
	if _, err := a.begins("s", "two", nil); err != nil || a.works.get("s").Real != "small-2" {
		t.Errorf("the turn does not begin: %v, with %q", err, a.works.get("s").Real)
	}
}
