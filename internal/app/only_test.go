package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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

// keptRepos links two repositories to a folder, with the clone of me/shop kept for some
// models. Inside a second folder, that is kept itself and has me/site, is an open one.
func keptRepos(t *testing.T, a *App, home string) (dir, open string) {
	t.Helper()
	withGitHub(t, a, home, "me/shop", "me/site")
	dir, shut := folder(t, home, "work"), folder(t, home, "shut")
	open = folder(t, shut, "open")
	shop := filepath.Join(dir, "shop")
	for _, f := range []string{dir, shut, open} {
		if rights.Find(a.Config().Folders, f) == nil {
			if err := a.LinkFolder(f); err != nil {
				t.Fatal(err)
			}
		}
	}
	let(t, a, link(dir, "me/shop", wire.Yes), link(dir, "me/site", wire.Yes), link(shut, "me/site", wire.Yes))
	a.getRepos(t.Context())
	if err := a.LinkFolder(shop); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.usage["c"] = wire.Account{ID: "c", SignedIn: true, Models: []wire.Model{{ID: "opus"}, {ID: "big", Real: "big-1"}}}
	a.mu.Unlock()
	a.keep(func(c *Config) {
		c.Folders = rights.Clone(c.Folders)
		for i := range c.Folders {
			f := &c.Folders[i]
			f.Sandbox, f.Direct = true, true
			f.Who["c"] = wire.Rule{Use: wire.Yes, Write: wire.Yes, Run: wire.Yes}
			delete(f.Models, "c")
			delete(f.Known, "c")
			if f.Path == shop || f.Path == shut {
				f.Who["c"] = wire.Rule{Use: wire.No, Write: wire.Yes, Run: wire.Yes}
				f.Models["c"] = map[string]string{"opus": wire.Yes, "big-1": wire.Yes}
			}
		}
	})
	return dir, open
}

// A linked repository that is kept for some models does not come along under a short name,
// and neither do those of a kept folder around the one of the session.
func TestAShortNameGetsNoKeptRepository(t *testing.T) {
	a, home := newApp(t)
	dir, open := keptRepos(t, a, home)
	for _, x := range []struct{ session, folder, real, want string }{
		{"shortwork1", dir, "opus", "me/site"},
		{"fullywork1", dir, "big-1", "me/shop me/site"},
		{"shortopen1", open, "opus", ""},
		{"fullyopen1", open, "big-1", "me/site"},
	} {
		a.works.change(x.session, func(w *work) {
			w.Folder, w.Account, w.Place, w.Model, w.Real = x.folder, "c", wire.Direct, x.real, x.real
		})
		top, err := a.place(t.Context(), wire.Command{Session: x.session, Folder: x.folder, Account: "c", Model: x.real, Place: wire.Direct})
		if err != nil {
			t.Errorf("%s: %v", x.session, err)
			continue
		}
		got := []string{}
		for _, name := range []string{"shop", "site"} { // what is on the disk counts
			if b, err := os.ReadFile(filepath.Join(top, name, "is.txt")); err == nil {
				got = append(got, string(b))
			}
		}
		if s := strings.Join(got, " "); s != x.want || len(a.works.get(x.session).Copies) != len(got) {
			t.Errorf("%s has %q in its copy, want %q", x.session, s, x.want)
		}
	}
}

// The same for what goes into a sandbox.
func TestAShortNameTakesNoKeptRepositoryIntoTheSandbox(t *testing.T) {
	d := newDockerTest(t)
	d.put("agent")
	dir, open := keptRepos(t, d.App, filepath.Dir(d.cfg.Folders[0].Path))
	d.keep(func(c *Config) {
		c.Accounts = slices.Clone(c.Accounts)
		c.Accounts[0].Sandbox = true
	})
	for _, x := range []struct{ session, folder, model, want string }{
		{"shortwork1", dir, "opus", "work/site"},
		{"fullywork1", dir, "big", "work/shop work/site"},
		{"shortopen1", open, "opus", ""},
		{"fullyopen1", open, "big", "open/site"},
	} {
		before := len(d.calls())
		d.prepare(t.Context(), wire.Command{Session: x.session, Folder: x.folder, Account: "c", Model: x.model, Place: wire.Sandbox, Text: "hello"},
			agent.Job{Session: x.session, Folder: x.folder, Account: d.Config().Accounts[0], Model: x.model})
		d.until(x.session+" ends", func() bool { return d.has(x.session, wire.Done) || d.has(x.session, wire.Stopped) })
		d.works.pending.Wait()
		if d.has(x.session, wire.Stopped) {
			t.Errorf("%s: %s", x.session, d.stopped(x.session))
		}
		got := []string{}
		for line := range strings.Lines(d.calls()[before:]) {
			if _, in, ok := strings.Cut(line, "/opt/box/take-in "); ok {
				got = append(got, strings.Fields(in)[0])
			}
		}
		slices.Sort(got)
		if s := strings.Join(got, " "); s != x.want || len(d.works.get(x.session).Copies) != len(got) {
			t.Errorf("%s took %q into its sandbox, want %q", x.session, s, x.want)
		}
		if d.works.get(x.session).Box == "" {
			t.Errorf("%s has no sandbox", x.session)
		}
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

// Who merges for a session that it started goes by its own rules, and not by those of that
// session: a short name opens a kept folder for neither of the two.
func TestACoordinatorMergesByItsOwnRules(t *testing.T) {
	d := newDock(t)
	mode(t, d.a, wire.ModeAuto)
	d.a.keep(func(c *Config) {
		c.Folders = rights.Clone(c.Folders)
		f := rights.Find(c.Folders, d.dir)
		r := f.Who["c"]
		r.Use = wire.No
		f.Who["c"], f.Models["c"] = r, map[string]string{"opus": wire.Yes, "big-1": wire.Yes}
	})
	as := func(session, real string) {
		d.a.works.change(session, func(w *work) { w.Account, w.Model, w.Real = "c", real, real })
	}
	for _, x := range []struct {
		session, coordinator string
		may                  bool
	}{
		{"big-1", "big-1", true},
		{"big-1", "opus", false},
		{"opus", "big-1", false},
	} {
		as("s", x.session)
		as("other", x.coordinator)
		if free, _, _, err := d.a.mergesIn("s", d.dir, "other", "me/shop"); (err == nil) != x.may || free != x.may {
			t.Errorf("a session on %s that one on %s started: free %v, %v", x.session, x.coordinator, free, err)
		}
	}
}

// A session does not go on with a copy of a kept repository if its model may not work
// there. The copy stays as it is, and a lost one is not made again for that model.
func TestACopyOfAKeptRepositoryStaysWithItsModels(t *testing.T) {
	a, home := newApp(t)
	dir, open := keptRepos(t, a, home)
	for _, x := range []struct{ session, folder, repo string }{
		{"workwork1", dir, "shop"},  // the clone is kept
		{"openopen1", open, "site"}, // the folder that it is linked to is
	} {
		as := func(real string) work {
			return a.works.change(x.session, func(w *work) {
				w.Folder, w.Account, w.Place, w.Model, w.Real = x.folder, "c", wire.Direct, real, real
			})
		}
		place := func(real string) (string, error) {
			as(real)
			return a.place(t.Context(), wire.Command{Session: x.session, Folder: x.folder, Account: "c", Model: real, Place: wire.Direct})
		}
		top, err := place("big-1")
		if err != nil {
			t.Fatal(err)
		}
		mine, copied := filepath.Join(top, x.repo, "mine.txt"), a.works.get(x.session).Copies
		put1(t, mine, "not saved elsewhere")
		for _, real := range []string{"small-1", "opus", ""} {
			w := as(real)
			if err := may(a.rules(w), w); err == nil || !strings.Contains(err.Error(), "copy of me/"+x.repo) {
				t.Errorf("%s goes on with %q: %v", x.session, real, err)
			}
			if got := a.decide(x.session, agent.Action{What: wire.Write, Paths: []string{mine}}); got != wire.No {
				t.Errorf("%s changes its copy with %q: %s", x.session, real, got)
			}
		}
		away := top + "-away" // lost, for the moment
		if err := os.Rename(filepath.Join(top, x.repo), away); err != nil {
			t.Fatal(err)
		}
		if _, err := place("small-1"); err == nil || there(filepath.Join(top, x.repo)) {
			t.Errorf("%s: a lost copy is made again: %v", x.session, err)
		}
		if err := os.Rename(away, filepath.Join(top, x.repo)); err != nil {
			t.Fatal(err)
		}
		if _, err := place("big-1"); err != nil {
			t.Errorf("%s does not go on with the model that may: %v", x.session, err)
		}
		if w := a.works.get(x.session); may(a.rules(w), w) != nil || !slices.EqualFunc(w.Copies, copied, func(x, y repoCopy) bool { return x.Dir == y.Dir && x.Base == y.Base }) {
			t.Errorf("%s has other copies than before: %+v", x.session, w.Copies)
		}
		if b, _ := os.ReadFile(mine); string(b) != "not saved elsewhere" {
			t.Errorf("%s lost work: %q", x.session, b)
		}
	}

	// A clone with open rules of its own does not open the kept folder that it is linked to.
	if err := a.LinkFolder(filepath.Join(filepath.Dir(open), "site")); err != nil {
		t.Fatal(err)
	}
	a.keep(func(c *Config) {
		c.Folders = rights.Clone(c.Folders)
		f := rights.Find(c.Folders, filepath.Join(filepath.Dir(open), "site"))
		f.Who["c"], f.Models, f.Known = wire.Rule{Use: wire.Yes}, nil, nil
	})
	o := a.works.change("openopen1", func(w *work) { w.Model, w.Real = "small-1", "small-1" })
	if err := may(a.rules(o), o); err == nil || !strings.Contains(err.Error(), "copy of me/site") {
		t.Errorf("a clone with rules of its own in a kept folder: %v", err)
	}

	// A copy of what nobody keeps for some models goes on with any model that may work
	// there, also one that asks first.
	a.keep(func(c *Config) {
		c.Folders = rights.Clone(c.Folders)
		f := rights.Find(c.Folders, filepath.Join(dir, "shop"))
		f.Who["c"], f.Models["c"] = wire.Rule{Use: wire.Asks}, nil
	})
	w := a.works.change("workwork1", func(w *work) { w.Model, w.Real = "small-1", "small-1" })
	if err := may(a.rules(w), w); err != nil {
		t.Errorf("a folder that is not kept: %v", err)
	}
}

// Nobody is asked about a copy. So a model that asks first goes on with one, until the
// clone or the folder that it is linked to is kept for some models, also if it is one of
// those.
func TestAModelThatAsksGoesOnWithNoCopyOfAKeptRepository(t *testing.T) {
	a, home := newApp(t)
	dir, open := keptRepos(t, a, home)
	shut := filepath.Dir(open)
	site := filepath.Join(shut, "site")
	if err := a.LinkFolder(site); err != nil {
		t.Fatal(err)
	}
	asks := func(path string, kept bool) { // small-1 asks first there, and big-1 does not
		a.keep(func(c *Config) {
			c.Folders = rights.Clone(c.Folders)
			f, use := rights.Find(c.Folders, path), wire.Asks
			if kept {
				use = wire.No
			}
			f.Who["c"] = wire.Rule{Use: use, Write: wire.Yes, Run: wire.Yes}
			f.Models = map[string]map[string]string{"c": {"big-1": wire.Yes, "small-1": wire.Asks}}
		})
	}
	for _, x := range []struct{ session, folder, clone, kept string }{
		{"cloneask1", dir, filepath.Join(dir, "shop"), filepath.Join(dir, "shop")},
		{"aboveask1", open, site, shut}, // the clone has rules of its own, that are not kept
	} {
		asks(x.clone, false)
		asks(x.kept, false)
		as := func(real string) error { // what a message with that model comes to
			w := a.works.change(x.session, func(w *work) {
				w.Folder, w.Account, w.Place, w.Model, w.Real = x.folder, "c", wire.Direct, real, real
			})
			_, err := a.place(t.Context(), wire.Command{Session: x.session, Folder: x.folder, Account: "c", Model: real, Place: wire.Direct})
			if said := may(a.rules(w), w); (said == nil) != (err == nil) {
				t.Errorf("%s with %s: may says %v, and its place %v", x.session, real, said, err)
			}
			return err
		}
		if err := as("big-1"); err != nil {
			t.Fatal(err)
		}
		had := a.works.get(x.session).Copies
		i := slices.IndexFunc(had, func(c repoCopy) bool { return c.Clone == x.clone })
		if i < 0 {
			t.Fatalf("%s has no copy of %s, so this proves nothing: %+v", x.session, x.clone, had)
		}
		mine := filepath.Join(had[i].Dir, "mine.txt")
		put1(t, mine, "not saved elsewhere")
		untouched := func(when string) {
			t.Helper()
			if b, _ := os.ReadFile(mine); string(b) != "not saved elsewhere" {
				t.Errorf("%s lost work %s: %q", x.session, when, b)
			}
			if got := a.works.get(x.session).Copies; !reflect.DeepEqual(got, had) {
				t.Errorf("%s has other copies %s: %+v", x.session, when, got)
			}
		}
		if err := as("small-1"); err != nil {
			t.Errorf("%s, where nothing is kept: %v", x.session, err)
		}
		untouched("where nothing is kept")
		asks(x.kept, true)
		if err := as("small-1"); err == nil || !strings.Contains(err.Error(), "copy of "+had[i].Repo) {
			t.Errorf("%s goes on with a model that asks first: %v", x.session, err)
		}
		untouched("after it was refused")
		if err := as("big-1"); err != nil {
			t.Errorf("%s does not go on with the model that may: %v", x.session, err)
		}
		asks(x.kept, false)
		if err := as("small-1"); err != nil {
			t.Errorf("%s, where nothing is kept any more: %v", x.session, err)
		}
		untouched("at the end")
	}
}

// The same with an agent, on the computer and in the sandbox: a message for another model
// is refused, and a session at work stops when the clone becomes kept.
func TestNoAgentGoesOnWithACopyThatItsModelMayNotHave(t *testing.T) {
	d := newDockerTest(t)
	d.put("agent")
	dir, _ := keptRepos(t, d.App, filepath.Dir(d.cfg.Folders[0].Path))
	d.keep(func(c *Config) {
		c.Accounts = slices.Clone(c.Accounts)
		c.Accounts[0].Sandbox = true
	})
	d.mu.Lock()
	d.usage["c"] = wire.Account{ID: "c", SignedIn: true, Models: []wire.Model{{ID: "opus"}, {ID: "big", Real: "big-1"}, {ID: "small", Real: "small-1"}}}
	d.mu.Unlock()
	shop := filepath.Join(dir, "shop")
	kept := func(models ...string) {
		t.Helper()
		onlyModels(t, d.App, map[string]any{"folder": shop, "picks": map[string][]string{"c": models}})
	}
	for _, place := range []string{wire.Direct, wire.Sandbox} {
		session := place + "work1"
		kept("big-1")
		say := func(model, text string) (stopped string) {
			t.Helper()
			was := len(d.events(session))
			d.held.join(session, text, false) // as each message that comes from the server
			d.prepare(t.Context(), wire.Command{Session: session, Folder: dir, Account: "c", Model: model, Place: place, Text: text},
				agent.Job{Session: session, Message: text, Folder: dir, Account: d.Config().Accounts[0], Model: model})
			d.until(text+" ends in "+place, func() bool {
				for _, ev := range d.events(session)[was:] {
					if ev.Kind == wire.Stopped {
						stopped = ev.Text
					}
					if ev.Kind == wire.Stopped || ev.Kind == wire.Done {
						return true
					}
				}
				return text == "think" && d.opt.Agent.Working(session) && len(d.preparing()) == 0
			})
			return stopped
		}
		if got := say("big", "hello"); got != "" {
			t.Fatalf("%s: %s", place, got)
		}
		if n := len(d.works.get(session).Copies); n != 2 {
			t.Fatalf("%s: %d copies, so this proves nothing", place, n)
		}
		for _, model := range []string{"small", "opus"} {
			if got := say(model, "hello again"); !strings.Contains(got, "copy of me/shop") || model == "small" && !strings.Contains(got, "only these models may: big-1.") {
				t.Errorf("%s: %s goes on: %q", place, model, got)
			}
		}
		if got := say("big", "hello once more"); got != "" {
			t.Errorf("%s: the model that may does not go on: %s", place, got)
		}
		kept("big-1", "small-1")
		if got := say("small", "think"); got != "" {
			t.Errorf("%s: a model that may now: %s", place, got)
		}
		kept("big-1")
		d.until("it stops in "+place, func() bool { return !d.opt.Agent.Working(session) })
		if n := len(d.works.get(session).Copies); n != 2 {
			t.Errorf("%s: %d copies are left", place, n)
		}
	}
}

// When a folder becomes kept for some models, an agent at rest there goes: it can begin a
// turn by itself, with other models for its helpers. One at work goes after its turn. The
// next message gets one that is held.
func TestAnAgentOfBeforeDoesNotStayInAKeptFolder(t *testing.T) {
	for _, works := range []bool{false, true} {
		m, id, say := keptFor(t, false)
		if works {
			m.sayWith(t, "s", "big", "hello (waits)")
			m.until("it is at work", func() bool { return m.opt.Agent.Working("s") && len(m.preparing()) == 0 })
		} else {
			say("s", "big", "serve")
		}
		if !m.opt.Agent.Has("s", id) {
			t.Fatal("there is no agent, so this proves nothing")
		}
		onlyModels(t, m.App, map[string]any{"folder": m.Config().Folders[0].Path, "picks": map[string][]string{id: {"big-1"}}})
		if works {
			if !m.opt.Agent.Working("s") {
				t.Fatal("the turn with a tick stopped")
			}
			put1(t, filepath.Join(m.Config().Folders[0].Path, "1.goes"), "")
		}
		m.until("the agent of before is gone", func() bool { return !m.opt.Agent.Has("s", id) })
		if m.has("s", wire.Stopped) {
			t.Errorf("at work %v: the session stopped", works)
		}
		if got := say("s", "big", "which helpers"); got != "helpers run big-1" {
			t.Errorf("at work %v: %s", works, got)
		}
	}
}

// Who is refused because of a copy hears what helps. A model that asks first is no model
// with a yes, and where the whole account never may, no other model of it helps.
func TestARefusalOfACopySaysWhatHelps(t *testing.T) {
	dir := t.TempDir()
	shop := filepath.Join(dir, "shop")
	kept := func(models map[string]string) wire.Folder {
		return wire.Folder{Path: shop, Who: map[string]wire.Rule{"c": {Use: wire.No}}, Models: map[string]map[string]string{"c": models}, Set: map[string][]string{"": {wire.Others}}}
	}
	never := kept(nil)
	never.Set = nil
	for name, x := range map[string]struct {
		clone     wire.Folder
		has, lack []string
	}{
		"asks first, and nobody has a yes": {kept(map[string]string{"big-1": wire.Asks}), []string{"big-1 asks first", "yes in the Workmate window of that computer"}, []string{"only these", "Choose a model", "with a yes there:"}},
		"asks first, beside one that may":  {kept(map[string]string{"big-1": wire.Asks, "small-1": wire.Yes}), []string{"big-1 asks first", "yes in the Workmate window of that computer", "Models with a yes there: small-1"}, []string{"only these"}},
		"no tick, beside one that asks":    {kept(map[string]string{"other-1": wire.Asks, "small-1": wire.Yes}), []string{"only these models may: small-1."}, []string{"other-1"}},
		"no tick, and all others ask":      {kept(map[string]string{"other-1": wire.Asks}), []string{"no model of this account has a yes there"}, []string{"other-1", "only these"}},
		"the whole account never may":      {never, []string{"this account may not work there"}, []string{"this model", "only these", "Choose a model"}},
	} {
		list := []wire.Folder{{Path: dir, Who: map[string]wire.Rule{"c": {Use: wire.Yes}}}, x.clone}
		w := work{Folder: dir, Account: "c", Real: "big-1", Copies: []repoCopy{{Repo: "me/shop", Clone: shop}}}
		err := keepsCopies(list, w)
		if err == nil {
			t.Errorf("%s: it goes on", name)
			continue
		}
		for _, want := range append(x.has, "a copy of me/shop", "The copy stays as it is") {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: it does not say %q: %s", name, want, err)
			}
		}
		for _, not := range x.lack {
			if strings.Contains(err.Error(), not) {
				t.Errorf("%s: it says %q: %s", name, not, err)
			}
		}
	}
}
