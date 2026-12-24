package app

import (
	"net/http"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// deep gives a session in a folder that follows the one two above it, where auto
// mode is on for one account.
func deep(t *testing.T) (a *App, outer, inner string) {
	a, home := newApp(t)
	outer, inner = folder(t, home, "all"), folder(t, home, "all", "group", "project")
	a.LinkFolder(outer)
	if err := a.Change("me", true, false, wire.Change{Folder: outer, What: wire.Direct, To: wire.Yes}, wire.Change{Folder: outer, Account: "c", What: wire.Who, To: wire.Yes}, always(outer, kinds.Auto, wire.Yes)); err != nil {
		t.Fatal(err)
	}
	a.works.change("s", func(w *work) { *w = work{Folder: inner, Account: "o", Real: "m-1", Place: wire.Direct} })
	return a, outer, inner
}

func goesOn(a *App, session string) bool {
	return a.decide(session, agent.Action{What: wire.Run, Command: "./anything $(x)"}) == wire.Yes
}

func TestAutoModeStaysOn(t *testing.T) {
	a, outer, inner := deep(t)
	check := func(after string) {
		t.Helper()
		if !goesOn(a, "s") {
			t.Errorf("auto mode is off after %s", after)
		}
	}
	check("switching it on above")

	off := wire.Cut{N: 5, By: "phone", Folder: "all", Kind: wire.Own, Account: "Home", What: wire.Always, Allow: kinds.Auto, To: wire.No}
	a.narrow(off)
	if goesOn(a, "s") {
		t.Fatal("another device cannot switch it off")
	}
	if x := a.Config().Folders[0].Off["o"]; x.By != "phone" || x.At == 0 {
		t.Errorf("it does not say who switched it off: %+v", x)
	}
	if err := a.Change("me", true, true, always(outer, kinds.Auto, wire.Yes)); err != nil {
		t.Fatal(err)
	}
	a.narrow(off) // the server tells it again when the app connects
	check("connecting again")
	if x := a.Config().Folders[0].Off; len(x) > 0 {
		t.Errorf("it is on, and still says who switched it off: %+v", x)
	}

	for _, c := range []wire.Change{
		{Folder: outer, Account: "o", What: wire.Net, To: wire.Yes}, {Folder: outer, Account: "o", What: wire.Push, To: wire.No},
		{Folder: outer, Account: "o", What: wire.Who, To: wire.Yes},
		{Folder: outer, Account: "c", What: wire.Who, To: wire.No}, {Folder: outer, What: wire.VPN, To: wire.No},
		always(outer, "run git fetch", wire.Yes), always(outer, "run git fetch", wire.No),
	} {
		if err := a.Change("me", true, true, c); err != nil {
			t.Fatal(err)
		}
		check("a change of " + c.What)
	}
	a.mu.Lock()
	a.usage["o"] = wire.Account{SignedIn: true, Models: []wire.Model{{ID: "m", Real: "m-1"}}}
	a.mu.Unlock()
	a.remember()
	check("news about the models")
	a.halt("s")
	check("a stop")

	// Rules of its own begin as a copy.
	if err := a.ChangeHere(wire.Change{Folder: inner, What: wire.Local, To: wire.Yes}); err != nil {
		t.Fatal(err)
	}
	check("rules of its own")

	b, err := Open(Options{Dir: a.opt.Dir, Client: &http.Client{}, Agent: &agent.Host{}})
	if err != nil {
		t.Fatal(err)
	}
	defer b.outbox.file.Close()
	if !goesOn(b, "s") {
		t.Error("auto mode is off after a restart")
	}
}

// What an agent proposed was approved by a person in a session. No device or
// person has the name that the history gives to that.
func TestAutoModeOffAfterAProposal(t *testing.T) {
	a, outer, _ := deep(t)
	now, text, _, err := a.plan([]wire.Change{always(outer, kinds.Auto, wire.No)})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.replace("approved in a session", "s", now, text); err != nil {
		t.Fatal(err)
	}
	if x := a.Config().Folders[0].Off["o"]; x.By != "" || x.At == 0 {
		t.Errorf("%+v", x)
	}
	if h := a.History(1); h[0].By != "approved in a session" {
		t.Errorf("the history says %q", h[0].By)
	}
}

func TestOnlyAPersonHereSwitchesAutoModeOn(t *testing.T) {
	a, outer, _ := deep(t)
	a.Change("me", true, false, always(outer, kinds.Auto, wire.No))
	on := always(outer, kinds.Auto, wire.Yes)
	if err := a.Change("phone", false, false, on); err != errWider {
		t.Errorf("a phone: %v", err)
	}
	a.narrow(wire.Cut{N: 9, Folder: "all", Kind: wire.Own, Account: "Home", What: wire.Always, Allow: kinds.Auto, To: wire.Yes})
	// An agent can only put it to a person, and then it counts as more rights.
	if _, _, wider, err := a.plan([]wire.Change{on}); err != nil || !wider {
		t.Errorf("it does not count as more: %v", err)
	}
	if _, ok := a.call("s", "propose_setup", []byte(`{"reason":"x","changes":[{"what":"always","allow":"auto","to":"yes"}]}`)); ok {
		t.Error("an agent switched it on")
	}
	if goesOn(a, "s") {
		t.Fatal("it is on, and no person here did that")
	}
	// It is for one account. A session with another one does not get it.
	a.Change("me", true, false, on)
	a.works.change("other", func(w *work) { *w = work{Folder: outer, Account: "c", Place: wire.Direct} })
	if !goesOn(a, "s") || goesOn(a, "other") {
		t.Error("it is not for that account alone")
	}
	a.Change("phone", false, false, wire.Change{Folder: outer, Account: "o", What: wire.Run, To: wire.No})
	if got := a.decide("s", agent.Action{What: wire.Run, Command: "ls"}); got != wire.No {
		t.Errorf("never became %s", got)
	}
}
