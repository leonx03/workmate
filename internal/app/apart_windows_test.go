package app

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// leadsTo makes all on the made-up drive P: lead to what at gives.
func leadsTo(t *testing.T, at func() string) {
	t.Helper()
	opensNothing(t)
	name, follow := nameOf, follows
	nameOf = func(path string) string {
		if strings.EqualFold(path[:2], "P:") {
			return at()
		}
		return name(path)
	}
	follows = func(path string) (string, error) {
		if strings.EqualFold(path[:2], "P:") {
			return at(), nil
		}
		return follow(path)
	}
}

// TestAChangeAfterAYesCountsForASessionWithoutAFolder: what turns out to be elsewhere
// goes by the rules of that session, and the folder around its own one is not its own.
func TestAChangeAfterAYesCountsForASessionWithoutAFolder(t *testing.T) {
	a, home := apartApp(t, wire.ModeAsk)
	own := apart(t, a, apartID, "c")
	if err := a.LinkFolder(home); err != nil {
		t.Fatal(err)
	}
	at := ""
	leadsTo(t, func() string { return at })
	after := a.after(apartID, agent.Action{What: wire.Write, Paths: []string{`P:\shop\x.txt`}})
	if after == nil {
		t.Fatal("nothing is looked at after the yes")
	}
	around, mine := made(t, home, "plain", "x.txt"), made(t, own, "x.txt")
	goes := func(when string, want bool) {
		t.Helper()
		for _, at = range []string{around, mine} {
			if _, ok := after(); ok != want {
				t.Errorf("%s, a change in %s goes on: %v", when, at, ok)
			}
		}
	}
	goes("as it was", true)
	a.keep(func(c *Config) {
		r := c.Folders[0].Who["c"]
		r.Write = wire.No
		c.Folders[0].Who["c"] = r
	})
	at = around
	if _, ok := after(); ok {
		t.Error("a change goes on in the folder around it, where that is never")
	}
	a.Change("me", true, false, wire.Change{Folder: home, What: wire.Link, To: wire.No})
	at = mine
	if _, ok := after(); !ok {
		t.Error("nothing is linked any more: a change of its own file does not go on")
	}
	a.keep(func(c *Config) { c.Apart = nil })
	if _, ok := after(); ok {
		t.Error("its account was taken out during the question, and the change goes on")
	}
}

// TestASecondQuestionAboutReadingCountsForASessionWithoutAFolder: it is not asked, and
// nothing is read, where the session may never read by then.
func TestASecondQuestionAboutReadingCountsForASessionWithoutAFolder(t *testing.T) {
	const id = "aaaaaaaa1111"
	m, _ := apartLive(t, wire.ModeAsk)
	own, err := apartAt(id)
	if err != nil {
		t.Fatal(err)
	}
	leadsTo(t, func() string { return filepath.Join(own, "x.txt") })
	follow, text := follows, "" // where a path leads, if the other computer only says the name of it
	follows = func(path string) (string, error) {
		if text != "" && strings.EqualFold(path[:2], "P:") {
			return text, nil
		}
		return follow(path)
	}
	seen := map[string]bool{}
	asks := func(tool string) (ask wire.Event) { // one that was not seen before
		for _, ev := range m.events(id) {
			if ev.Kind == wire.Ask && ev.Tool == tool && !seen[ev.ID] {
				ask = ev
			}
		}
		return ask
	}
	next := func(tool string) (ask wire.Event) {
		t.Helper()
		m.until("it asks: "+tool, func() bool { ask = asks(tool); return ask.ID != "" })
		seen[ask.ID] = true
		return ask
	}
	m.sayApart(id, "c", "think")
	m.answered(id, next("Start").ID, true, true)
	m.until("it is at work", func() bool { return m.opt.Agent.Working(id) && len(m.preparing()) == 0 })
	made(t, own, "x.txt")
	const read = "Read outside the folder"
	type answer struct {
		text string
		ok   bool
	}
	look := func(reason string) (got chan answer, first wire.Event) {
		got = make(chan answer, 1)
		go func() {
			in, _ := json.Marshal(map[string]string{"path": `P:\shop\x.txt`, "reason": reason})
			text, ok := m.readOutside(id, m.works.get(id), in)
			got <- answer{text, ok}
		}()
		if first = next(read); first.Text != `P:\shop\x.txt` {
			t.Errorf("the first question is about %s", first.Text)
		}
		return got, first
	}
	// With its account still in, it is asked about the real place, and then read.
	got, first := look("one")
	m.answered(id, first.ID, true, true)
	second := next(read)
	if second.Text != filepath.Join(own, "x.txt") {
		t.Errorf("the second question is about %s", second.Text)
	}
	m.answered(id, second.ID, true, true)
	if x := <-got; !x.ok || x.text != "MADE-UP" {
		t.Errorf("after both it reads %+v", x)
	}
	m.works.change(id, func(w *work) { w.Reads = nil })

	for _, x := range []string{"", `P:\shop\x.txt`} {
		text = x
		got, first = look("then " + x)
		m.keep(func(c *Config) { c.Apart = nil }) // SetApart also stops it; that is another wall
		m.answered(id, first.ID, true, true)
		got1, done := answer{}, false
		m.until("there is an answer or a question", func() bool {
			select {
			case got1 = <-got:
				done = true
			default:
			}
			return done || asks(read).ID != ""
		})
		if !done {
			t.Error("it is asked again, where it may never read")
			m.answered(id, next(read).ID, true, true)
			got1 = <-got
		}
		if got1.ok || len(m.works.get(id).Reads) > 0 {
			t.Errorf("it may read %q, and got %q", m.works.get(id).Reads, got1.text)
		}
		m.keep(func(c *Config) { c.Apart = []string{"c"} })
	}
}

// TestTheNetworkAroundASessionWithoutAFolder: with a home folder on the network its own
// folder there is open to it, and one around it that asks is not opened before a yes.
func TestTheNetworkAroundASessionWithoutAFolder(t *testing.T) {
	a, _ := apartApp(t, wire.ModeAuto)
	opened := opensNothing(t)
	w := work{Folder: `P:\home\workmate-sessions\abcdefgh`, Account: "c", Real: "m", Place: wire.Direct, Apart: true}
	a.keep(func(c *Config) {
		c.Folders = []wire.Folder{{Path: `P:\home`, Direct: true, Who: map[string]wire.Rule{"c": {Use: wire.Asks, Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes}}, Set: map[string][]string{"c": {wire.Who}}}}
	})
	for path, want := range map[string]bool{w.Folder + `\x.txt`: false, `P:\home\x.txt`: true, `P:\home\workmate-sessions\zzzzzzzz\x.txt`: true} {
		if _, yes := a.unopened(w, path); yes != want {
			t.Errorf("%s is held until a yes: %v", path, yes)
		}
	}
	if list := opened(); len(list) > 0 {
		t.Errorf("opened %q", list)
	}
}

// TestASessionWithoutAFolderByEveryName: the linked folder around it, its own one and
// what is closed to its account count by each name that they have.
func TestASessionWithoutAFolderByEveryName(t *testing.T) {
	a, home := apartApp(t, wire.ModeAuto)
	other, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	own := apart(t, a, apartID, "c")
	junction, around, all, mine := links()["junction"], filepath.Join(other, "around"), filepath.Join(other, "all"), filepath.Join(other, "mine")
	junction(t, home, around)
	junction(t, filepath.Dir(own), all)
	junction(t, own, mine)
	ok := func() bool { w := a.works.get(apartID); return may(a.rules(w), w) == nil }
	run := func(command string) string { return a.decide(apartID, agent.Action{What: wire.Run, Command: command}) }
	change := func(at, what, to string) {
		t.Helper()
		account := "c"
		if what == wire.Link || what == wire.Direct || what == wire.Local {
			account = ""
		}
		if err := a.Change("me", true, false, wire.Change{Folder: at, Account: account, What: what, To: to}); err != nil {
			t.Fatalf("%s: %s: %v", at, what, err)
		}
	}
	for _, at := range []string{around, all, mine} {
		change(at, wire.Link, wire.Yes)
		if f := a.Config().Folders[0].Path; f != at {
			t.Fatalf("%s was linked as %s, so this proves nothing", at, f)
		}
		if !ok() || run("ls") != wire.Yes {
			t.Fatalf("%s: linked without rules, it cannot work", at)
		}
		for _, x := range [][2]string{{wire.Who, wire.No}, {wire.Direct, wire.No}, {wire.Push, wire.No}, {wire.Run, wire.Asks}, {wire.Local, wire.Yes}} {
			change(at, x[0], x[1])
			w := a.works.get(apartID)
			held := !ok()
			switch x[0] {
			case wire.Push:
				held = held || run("git push") == wire.No
			case wire.Run:
				held = held || run("ls") == wire.Asks
			case wire.Local:
				held = held || run("gh pr list") == wire.No && a.staysHere(w)
			}
			if !held {
				t.Errorf("%s: %s %s does not count", at, x[0], x[1])
			}
			change(at, x[0], map[string]string{wire.No: wire.Yes, wire.Asks: wire.Yes, wire.Yes: wire.No}[x[1]])
		}
		if at == mine {
			change(at, wire.Run, wire.Asks)
			if !ok() || run("ls") != wire.Asks {
				t.Error("a person linked its own folder by another name, and its rules do not count as such")
			}
			choose(t, a, "g")
			if ok() {
				t.Error("its folder is linked by another name, and an account that was not chosen works there")
			}
			choose(t, a, "c", "g", "o")
		}
		change(at, wire.Link, wire.No)
	}

	// Another session does not start there or delete there by another name.
	change(other, wire.Link, wire.Yes)
	put := made(t, own, "x.txt")
	if err := a.workable(mine); err == nil || !strings.Contains(err.Error(), "belongs to a session") {
		t.Errorf("another session starts there: %v", err)
	}
	if err := a.workable(all); err != nil {
		t.Errorf("the folder around it: %v", err)
	}
	for _, at := range []string{mine, filepath.Join(mine, "x.txt"), filepath.Join(all, filepath.Base(own)), filepath.Join(around, apartDir, filepath.Base(own), "x.txt")} {
		if !a.others("s", other, at) {
			t.Errorf("another session may delete %s", at)
		}
	}
	if a.others(apartID, own, put) || a.others("s", other, filepath.Join(around, "x")) {
		t.Error("what is its own, or of nobody, counts as that of another session")
	}
	change(mine, wire.Link, wire.Yes)
	if err := a.workable(mine); err != nil {
		t.Errorf("one that a person linked: %v", err)
	}
	change(mine, wire.Link, wire.No)
	change(other, wire.Link, wire.No)

	// It hears of a folder on never by the name that was linked, and by the real one.
	real, link := folder(t, home, "never"), filepath.Join(other, "link")
	junction(t, real, link)
	change(link, wire.Link, wire.Yes)
	change(link, wire.Who, wire.No)
	made(t, real, "x.txt")
	w := a.works.get(apartID)
	if told := a.toldClosed(w); !slices.Contains(told, link) || !slices.Contains(told, real) {
		t.Errorf("it hears of %q", told)
	}
	for _, at := range []string{real, link} {
		for _, what := range []string{"Read", wire.Write} {
			if got := a.decide(apartID, agent.Action{What: what, Paths: []string{filepath.Join(at, "x.txt")}}); got != wire.No {
				t.Errorf("%s in %s: %s", what, at, got)
			}
		}
		if got := a.decide(apartID, agent.Action{What: wire.Run, Command: "Get-Content '" + filepath.Join(at, "x.txt") + "'", Power: true}); got != wire.No {
			t.Errorf("a command that names %s: %s", at, got)
		}
	}
}
