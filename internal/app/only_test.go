package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// keptFor is an app whose folder is kept for big-1, or for nothing. Say gives a session
// a message with a model, and tells what came of it.
func keptFor(t *testing.T, only bool) (m *memoryTest, id string, say func(session, model, text string) string) {
	m = newMemoryTest(t, 64<<30)
	id = m.cfg.Accounts[0].ID
	twoModels(m.App, id)
	if only {
		onlyModels(t, m.App, map[string]any{"folder": m.cfg.Folders[0].Path, "picks": map[string][]string{id: {"big-1"}}})
	}
	return m, id, func(session, model, text string) string {
		t.Helper()
		was := len(m.events(session))
		m.sayWith(t, session, model, text)
		said := ""
		m.until("an end of: "+text, func() bool {
			for _, ev := range m.events(session)[was:] {
				switch ev.Kind {
				case wire.Ask:
					said = "asks " + ev.Text
					return true
				case wire.Text, wire.Stopped:
					said = ev.Text
				}
				if ev.Kind == wire.Done || ev.Kind == wire.Stopped {
					return true
				}
			}
			return false
		})
		m.works.pending.Wait()
		return said
	}
}

func (m *memoryTest) sayWith(t *testing.T, session, model, text string) {
	x, dir := m.Config().Accounts[0], m.Config().Folders[0].Path
	m.held.join(session, text, false) // as each message that comes from the server
	m.prepare(t.Context(), wire.Command{Session: session, Folder: dir, Account: x.ID, Model: model, Place: wire.Direct, Text: text},
		agent.Job{Session: session, Message: text, Folder: dir, Account: x, Model: model})
}

func (m *memoryTest) names(id, model, real string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usage[id] = wire.Account{ID: id, SignedIn: true, Models: []wire.Model{{ID: model, Real: real}, {ID: "small", Real: "small-1"}}}
}

// In a folder that is kept for some models the agent never gets a short name: it could
// mean another model by the time that the agent looks it up.
func TestTheAgentGetsTheNameThatWasChecked(t *testing.T) {
	m, id, say := keptFor(t, true)
	if got := say("s", "big", "which model"); got != "runs big-1" {
		t.Errorf("a short name: %s", got)
	}
	if got := say("s", "big-1", "which model"); !strings.Contains(got, "only these models may work here: big-1") {
		t.Errorf("a name that the account does not give: %s", got)
	}
	m.names(id, "big", "big-2") // it was updated
	if got := say("s", "big", "which model"); !strings.Contains(got, "only these models may work here: big-1") {
		t.Errorf("the short name means another model now: %s", got)
	}
	if got := say("s", "", "which model"); !strings.Contains(got, "only these models") {
		t.Errorf("no name at all: %s", got)
	}
	for _, short := range []string{"opus", "opus[1m]"} { // the account does not tell which one that is
		m.names(id, short, "")
		if got := say("s", short, "which model"); !strings.Contains(got, "may not work in this folder") {
			t.Errorf("%s: %s", short, got)
		}
		m.keep(func(c *Config) { c.Folders = rights.Clone(c.Folders); c.Folders[0].Models[id][short] = wire.Yes })
		if got := say("s", short, "which model"); !strings.Contains(got, "may not work in this folder") {
			t.Errorf("%s with a tick: %s", short, got)
		}
	}
}

// The helpers go by that name too. In any other folder all of this stays as it was.
func TestOnlyAKeptFolderHoldsTheAgent(t *testing.T) {
	for _, only := range []bool{true, false} {
		m, id, say := keptFor(t, only)
		model, helpers := "runs big", "helpers run "
		if only {
			model, helpers = "runs big-1", "helpers run big-1"
		}
		if got := say("s", "big", "which model"); got != model {
			t.Errorf("only %v: %s", only, got)
		}
		if got := say("s", "big", "which helpers"); got != helpers {
			t.Errorf("only %v: %s", only, got)
		}
		if only {
			continue
		}
		if got := say("s", "small", "which model"); got != "runs small" {
			t.Errorf("another model: %s", got)
		}
		m.names(id, "opus", "")
		if got := say("s", "opus", "which model"); got != "runs opus" {
			t.Errorf("a short name alone: %s", got)
		}
		if got := say("s", "odd", "which model"); got != "runs odd" {
			t.Errorf("a name that nobody knows: %s", got)
		}
	}
}

// A message that waited while its folder was kept for some models does not go to the
// agent of before: that one can use other models too.
func TestAMessageThatWaitedGetsANewAgent(t *testing.T) {
	m, id, say := keptFor(t, false)
	m.sayWith(t, "s", "big", "hello (waits)")
	m.until("it is at work", func() bool { return m.opt.Agent.Working("s") && len(m.preparing()) == 0 })
	m.sayWith(t, "s", "big", "which model")
	m.works.pending.Wait()
	onlyModels(t, m.App, map[string]any{"folder": m.Config().Folders[0].Path, "picks": map[string][]string{id: {"big-1"}}})
	if m.has("s", wire.Stopped) || !m.opt.Agent.Working("s") {
		t.Fatal("the turn with a tick stopped")
	}
	put1(t, filepath.Join(m.Config().Folders[0].Path, "1.goes"), "") // the turn ends by itself
	m.until("the message is given back, or carried out", func() bool { return !m.held.anew("s", "which model") })
	m.until("nobody is at work", func() bool { return !m.opt.Agent.Working("s") })
	if n, text := m.count("s", wire.Text); n != 0 {
		t.Errorf("the agent of before got the message that waited: %s", text)
	}
	if got := say("s", "big", "which model"); got != "runs big-1" { // the server sends it again
		t.Errorf("then: %s", got)
	}
}

// A session elsewhere on this computer does not reach such a folder with a name that can
// mean any model, and gets no question either.
func TestAShortNameReachesNoKeptFolder(t *testing.T) {
	a, home := newApp(t)
	outer, inner := folder(t, home, "all"), folder(t, home, "all", "kept")
	put1(t, filepath.Join(inner, "x.txt"), "plum")
	a.LinkFolder(outer)
	a.LinkFolder(inner)
	if err := a.SetMode(wire.ModeAuto, nil); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.usage["c"] = wire.Account{ID: "c", SignedIn: true, Models: []wire.Model{{ID: "opus"}, {ID: "big", Real: "big-1"}}}
	a.mu.Unlock()
	kept := map[string]string{"opus": wire.Yes, "big-1": wire.Yes}
	set := func(use string) {
		a.keep(func(c *Config) {
			c.Folders = rights.Clone(c.Folders)
			f := rights.Find(c.Folders, inner)
			f.Who["c"], f.Models["c"] = wire.Rule{Use: use, Write: wire.Yes, Run: wire.Yes}, kept
		})
	}
	for _, use := range []string{wire.No, wire.Yes} {
		set(use)
		for real, want := range map[string]bool{"opus": use == wire.Yes, "big-1": true, "": false, "big-9": use == wire.Yes} {
			if use == wire.Yes && real == "" {
				continue // that is for the tests of a model that nobody names
			}
			w := work{Folder: outer, Account: "c", Real: real, Place: wire.Direct}
			list := a.rules(w)
			if got := !never(list, filepath.Join(inner, "x.txt"), "c", real); got != want {
				t.Errorf("account on %s, %q reaches it: %v", use, real, got)
			}
			if hides := slices.Contains(a.hiddenFrom(list, w), inner); hides == want {
				t.Errorf("account on %s, %q: hidden %v", use, real, hides)
			}
			w.Folder = inner
			if err := may(a.rules(w), w); (err == nil) != want {
				t.Errorf("account on %s, %q works there: %v", use, real, err)
			}
			if at, err := a.withOwn(a.Config().Folders, w), may(a.withOwn(a.Config().Folders, w), w); len(at) != 2 || (err == nil) != want { // as when the rights change
				t.Errorf("account on %s, %q goes on there: %v", use, real, err)
			}
		}
	}
}

// Nor does a copy for a sandbox take it along.
func TestAShortNameTakesNoKeptFolderAlong(t *testing.T) {
	a, home := newApp(t)
	outer, inner := folder(t, home, "all"), folder(t, home, "all", "kept")
	put1(t, filepath.Join(inner, "x.txt"), "plum")
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=x", "-c", "user.email=x@localhost", "commit", "-qm", "x"}} {
		c := exec.Command("git", args...)
		c.Dir, c.Env = outer, append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	a.LinkFolder(outer)
	a.LinkFolder(inner)
	a.keep(func(c *Config) {
		c.Folders = rights.Clone(c.Folders)
		f := rights.Find(c.Folders, inner)
		f.Who["c"], f.Models["c"] = wire.Rule{Use: wire.No}, map[string]string{"opus": wire.Yes}
	})
	if _, err := a.fill(t.Context(), nil, outer, "c", "opus", "x", "x"); err == nil || !strings.Contains(err.Error(), "may not work in") {
		t.Errorf("%v", err)
	}
}

// On another computer a short name can mean another model than here. What the computer
// of the session says counts, and without that such a name opens nothing.
func TestAnotherComputerDoesNotTrustAShortName(t *testing.T) {
	s, home := visited(t)
	p, q := filepath.Join(home, "work", "p"), filepath.Join(home, "work", "q")
	s.a.mu.Lock()
	s.a.usage["c"] = wire.Account{SignedIn: true, Models: []wire.Model{{ID: "big", Real: "big-1"}, {ID: "small", Real: "small-1"}, {ID: "opus"}}}
	s.a.mu.Unlock()
	s.a.keep(func(c *Config) {
		c.Folders = rights.Clone(c.Folders)
		for path, use := range map[string]string{p: wire.No, q: wire.Yes} {
			f := rights.Find(c.Folders, path)
			f.Who["c"] = wire.Rule{Use: use, Write: wire.Yes, Run: wire.Yes}
			f.Models["c"] = map[string]string{"big-1": wire.Yes, "opus": wire.Yes}
		}
	})
	for _, x := range []struct {
		model, real, account string
		want                 string // in p, that is kept for some models
	}{
		{"big", "big-1", "Claude", "goes on"},
		{"big-1", "", "Claude", "refused"}, // no name that this account gives
		{"", "big-1", "Claude", "goes on"},
		{"big", "big-2", "Claude", "refused"},   // newer there
		{"big", "small-1", "Claude", "refused"}, // another one there
		{"big", "", "Claude", "refused"},        // from an older app
		{"small", "big-1", "Claude", "refused"},
		{"opus", "claude-opus-9-1", "Claude", "refused"},
		{"opus", "opus", "Claude", "refused"}, // nobody knows it, there or here
		{"opus", "", "Claude", "refused"},
		{"", "", "Claude", "refused"},
		{"odd", "", "Claude", "refused"},
		{"big", "big-1", "Somebody", "refused"},
	} {
		for _, do := range []string{wire.FarLook, wire.FarRun} {
			_, err := s.step(t, wire.Far{Do: do, Path: p, Command: "echo hi", Kind: wire.Claude, Account: x.account, Free: true, Model: x.model, Real: x.real})
			got := "goes on"
			if len(s.asked) > 0 {
				got = "asks"
			} else if err != nil {
				got = "refused"
			}
			if s.asked = nil; got != x.want {
				t.Errorf("%q, that is %q there, of %s: %s %s, want %s (%v)", x.model, x.real, x.account, do, got, x.want, err)
			}
		}
	}
	// In any other folder that changes nothing: the name goes by what it is here.
	for _, real := range []string{"big-1", "big-2", ""} {
		if _, err := s.step(t, wire.Far{Do: wire.FarLook, Path: q, Kind: wire.Claude, Account: "Claude", Free: true, Model: "big", Real: real}); err != nil || len(s.asked) > 0 {
			t.Errorf("elsewhere, %q: %v, asked %d", real, err, len(s.asked))
		}
		s.asked = nil
	}
}

// A model that is named by its full name in both places does reach it, also from an app
// that does not tell more.
func TestAFullNameFromAnOlderApp(t *testing.T) {
	s, home := visited(t)
	p := filepath.Join(home, "work", "p")
	s.a.mu.Lock()
	s.a.usage["c"] = wire.Account{SignedIn: true, Models: []wire.Model{{ID: "claude-opus-4-6"}}}
	s.a.mu.Unlock()
	s.a.keep(func(c *Config) {
		c.Folders = rights.Clone(c.Folders)
		f := rights.Find(c.Folders, p)
		f.Who["c"], f.Models["c"] = wire.Rule{Use: wire.No}, map[string]string{"claude-opus-4-6": wire.Yes}
	})
	if _, err := s.step(t, wire.Far{Do: wire.FarLook, Path: p, Kind: wire.Claude, Account: "Claude", Free: true, Model: "claude-opus-4-6"}); err != nil {
		t.Error(err)
	}
}
