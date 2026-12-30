package app

import (
	"bytes"
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// earlier starts the app with a setup from before there was a setting for the
// computer. The accounts are "a", "b", and the own model "o".
func earlier(t *testing.T, make func(home string) Config) (a *App, home string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cfg := make(home)
	cfg.Asking = true
	cfg.Accounts = []agent.Account{{ID: "a", Name: "A", Kind: wire.Claude}, {ID: "b", Name: "B", Kind: wire.OpenAI}, {ID: "o", Name: "Home", Kind: wire.Own, URL: "http://127.0.0.1:1"}}
	b, _ := json.Marshal(cfg)
	put1(t, filepath.Join(home, ownDir, "config.json"), string(b))
	return again(t, home), home
}

func again(t *testing.T, home string) *App {
	t.Helper()
	a, err := Open(Options{Dir: filepath.Join(home, ownDir), Client: &http.Client{}, Agent: &agent.Host{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.repos.pending.Wait(); a.outbox.file.Close() })
	return a
}

var allOfIt = wire.Rule{Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes}

// closedTo is a work folder where a has it all, with a folder "p" in it that is
// only for a, and one, "q", that asks for a and b.
func closedTo(t *testing.T) (a *App, home string) {
	return earlier(t, func(home string) Config {
		w := project(t, "me/shop", home, "work")
		p, q := folder(t, w, "p"), folder(t, w, "q")
		no, asks, always := wire.Rule{Use: wire.No}, wire.Rule{Use: wire.Asks, Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes}, map[string][]string{"a": {kinds.Any, kinds.Auto}, "b": {kinds.Any, kinds.Auto}, "o": {kinds.Any, kinds.Auto}}
		return Config{Folders: []wire.Folder{
			{Path: w, Root: true, Sandbox: true, Direct: true, Who: map[string]wire.Rule{"a": allOfIt, "b": allOfIt, "o": allOfIt}, Always: always},
			{Path: p, Sandbox: true, Direct: true, Who: map[string]wire.Rule{"a": allOfIt, "b": no, "o": no}, Always: always},
			{Path: q, Sandbox: true, Direct: true, Who: map[string]wire.Rule{"a": asks, "b": asks, "o": asks}, Always: always},
		}}
	})
}

func sessionOf(a *App, id, account, dir, place string) {
	a.works.change(id, func(w *work) { *w = work{Folder: dir, Account: account, Real: "m-1", Place: place} })
	if place == wire.Sandbox {
		a.works.change(id, func(w *work) { w.Box = "/work/x" })
	}
}

func TestAComputerWhereItAllWentOn(t *testing.T) {
	a, home := closedTo(t)
	w := filepath.Join(home, "work")
	if cfg := a.Config(); cfg.Mode != wire.ModeAuto || cfg.Chosen || cfg.Far {
		t.Fatalf("it starts at %q, chosen %v, use from sessions %v", cfg.Mode, cfg.Chosen, cfg.Far)
	}
	if len(a.History(1)) != 0 {
		t.Error("the start is a change in the history, that somebody could take back")
	}
	sessionOf(a, "s", "a", w, wire.Direct)
	sessionOf(a, "box", "a", w, wire.Sandbox)
	for _, c := range []string{"./anything $(x)", "cat ~/.ssh/config", "git push origin x", "sudo ls"} {
		if got := runIn(a, "s", c); got != wire.Yes {
			t.Errorf("a new question: %s", c)
		}
	}
	if a.Config().Folders[0].Set != nil {
		t.Errorf("the work folder has rules: %v", a.Config().Folders[0].Set)
	}
	// A second start changes nothing.
	was, _ := os.ReadFile(filepath.Join(home, ownDir, "config.json"))
	b := again(t, home)
	if now, _ := os.ReadFile(filepath.Join(home, ownDir, "config.json")); string(now) != string(was) || !rights.Same(a.Config().Folders, b.Config().Folders) {
		t.Errorf("a second start changes it:\n%s\n%s", was, now)
	}
}

func TestAComputerThatWasCareful(t *testing.T) {
	a, home := earlier(t, func(home string) Config {
		return Config{Far: true, Folders: []wire.Folder{{Path: folder(t, home, "work"), Root: true, Sandbox: true, Direct: true, Who: map[string]wire.Rule{"a": allOfIt}, Always: map[string][]string{"a": {kinds.Auto}}}}}
	})
	if cfg := a.Config(); cfg.Mode != wire.ModeAsk || cfg.Chosen || !cfg.Far {
		t.Fatalf("it starts at %q, chosen %v, use from sessions %v", cfg.Mode, cfg.Chosen, cfg.Far)
	}
	dir := filepath.Join(home, "work")
	sessionOf(a, "s", "a", dir, wire.Direct)
	sessionOf(a, "box", "a", dir, wire.Sandbox)
	if runIn(a, "s", "./x $(y)") != wire.Asks || runIn(a, "box", "./x $(y)") != wire.Yes {
		t.Error("commands directly on the computer have to ask, and those in the sandbox to go on")
	}
}

// A computer that is new begins with asking. The page offers to change that.
func TestANewComputerAsks(t *testing.T) {
	a, home := newApp(t)
	if cfg := a.Config(); cfg.Mode != wire.ModeAsk || cfg.Chosen {
		t.Errorf("%q %v", cfg.Mode, cfg.Chosen)
	}
	a.LinkFolder(folder(t, home, "work"))
	if f := a.Config().Folders[0]; !f.Direct || !f.Sandbox || rights.GoesOn(&f, "c") || rights.Level(&f, "c", "m") != wire.Asks || rights.Level(&f, "o", "") != wire.Yes {
		t.Errorf("%+v", f)
	}
	sessionOf(a, "s", "o", filepath.Join(home, "work"), wire.Direct)
	if got := runIn(a, "s", "./x"); got != wire.Asks {
		t.Errorf("a command directly on the computer: %s", got)
	}
	// It stays that after a restart, and an inner folder follows.
	if b := again(t, home); !b.Config().Direct || b.LinkFolder(folder(t, home, "work", "in")) != nil || !b.Config().Folders[1].Direct {
		t.Errorf("after a restart: %+v", b.Config().Folders)
	}
	// And so does one with a setting that this version does not know.
	a.keep(func(c *Config) { c.Mode, c.Chosen = "something new", true })
	if a.mode() != wire.ModeAsk || a.setting().Direct {
		t.Error(a.mode(), a.setting().Direct)
	}
}

// seen is what the page shows and sends with Ask first, and nothing with the others.
func seen(a *App, mode string) *Opening {
	if mode != wire.ModeAsk {
		return nil
	}
	o := a.opening()
	return &o
}

// What the version before this kept: it did not know direct work under Ask first.
func fromBefore(t *testing.T, home string) {
	t.Helper()
	at, c := filepath.Join(home, ownDir, "config.json"), map[string]any{}
	b, err := os.ReadFile(at)
	if err != nil || json.Unmarshal(b, &c) != nil {
		t.Fatal(err)
	}
	delete(c, "direct")
	b, _ = json.Marshal(c)
	put1(t, at, string(b))
}

func placesOf(a *App) map[string]bool {
	out := map[string]bool{}
	for _, f := range a.Config().Folders {
		out[f.Path] = f.Direct
	}
	return out
}

// A computer that is there already gets no direct work by the update, whatever
// was set there and whatever comes later: a folder, one in another, an account,
// a switch, or a person who confirms what there is. After the press only a
// folder without a rule has it, and an older app does not give it.
func TestTheUpdateGivesNoDirectWork(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 8))
	opened, ruled, onward := 0, 0, 0
	for i := range 16 {
		a, home := earlier(t, func(home string) Config {
			c := Config{Far: r.IntN(2) == 0}
			for _, p := range []string{"work", "work/a", "work/a/b", "x", "x/y"} {
				f := wire.Folder{Path: folder(t, home, filepath.FromSlash(p)), Root: p == "work", Direct: r.IntN(2) == 0, Who: map[string]wire.Rule{}, Always: map[string][]string{}}
				f.Sandbox = !f.Direct || r.IntN(3) > 0
				for _, id := range []string{"a", "b", "o"} {
					if f.Who[id] = allOfIt; r.IntN(3) > 0 {
						f.Always[id] = []string{kinds.Any, kinds.Auto}
					}
				}
				if p == "work" || r.IntN(4) > 0 {
					c.Folders = append(c.Folders, f)
				}
			}
			return c
		})
		if a.Config().Direct {
			t.Fatal("it opens by the first start with a setting")
		}
		if mode := []string{"", wire.ModeAuto, wire.ModeAsk, wire.ModeSandbox}[i%4]; mode != "" {
			if err := a.SetMode(mode, nil); err != nil {
				t.Fatal(err)
			}
		}
		had := a.Config()
		fromBefore(t, home)
		a = again(t, home)
		if !rights.Same(had.Folders, a.Config().Folders) || a.Config().Mode != had.Mode || a.Config().Chosen != had.Chosen {
			t.Fatalf("%d: the update changes it", i)
		}
		was := placesOf(a)
		// As before: only who chose to go on by themselves gets it in a new folder.
		goes := had.Mode == wire.ModeAuto && had.Chosen
		same := func(when string) {
			t.Helper()
			for p, direct := range placesOf(a) {
				want, there := was[p]
				if !there {
					if want = goes; filepath.Base(p) == "inner" {
						want = was[filepath.Dir(p)]
					}
				}
				if direct != want {
					t.Fatalf("%d, %s %v, %s: direct in %s: %v", i, had.Mode, had.Chosen, when, p, direct)
				}
			}
		}
		for _, p := range []string{"later", "work/inner"} {
			if err := a.LinkFolder(folder(t, home, filepath.FromSlash(p))); err != nil {
				t.Fatal(err)
			}
		}
		same("a folder that is linked later")
		if _, err := a.AddAccount(t.Context(), agent.Account{Name: "Later", Kind: wire.Own, URL: "http://127.0.0.1:1"}); err != nil {
			t.Fatal(err)
		}
		same("an account that comes later")
		if had.Mode != wire.ModeAsk {
			continue
		}
		// As the button Continue does, also that of a page from before.
		if code := atWindow(a, "POST", "/app/mode", map[string]any{"Mode": wire.ModeAsk}); code >= 300 || a.Config().Direct {
			t.Fatalf("%d: %d, direct %v", i, code, a.Config().Direct)
		}
		same("it is confirmed")
		// The press counts for what the page showed, and not once that changed.
		shown := seen(a, wire.ModeAsk)
		if i%8 == 2 {
			root := filepath.Join(home, "work")
			late := agent.Account{Name: "Later still", Kind: wire.Own, URL: "http://127.0.0.1:1"}
			if _, err := a.AddAccount(t.Context(), late); err != nil {
				t.Fatal(err)
			}
			for _, x := range a.Config().Accounts {
				let(t, a, wire.Change{Folder: root, Account: x.ID, What: wire.Net, To: wire.Yes}, wire.Change{Folder: root, Account: x.ID, What: wire.Push, To: wire.Yes}, wire.Change{Folder: root, Account: x.ID, What: wire.Always, Allow: kinds.Auto, To: wire.Yes})
			}
			was = placesOf(a)
			if code := atWindow(a, "POST", "/app/mode", map[string]any{"Mode": wire.ModeAsk, "Direct": shown}); code < 400 || a.Config().Direct {
				t.Fatalf("%d: it opens more than was shown: %d", i, code)
			}
			shown = seen(a, wire.ModeAsk)
		}
		if code := atWindow(a, "POST", "/app/mode", map[string]any{"Mode": wire.ModeAsk, "Direct": shown}); code >= 300 || !a.Config().Direct {
			t.Fatalf("%d: the press: %d", i, code)
		}
		list := a.Config().Folders
		for _, f := range list {
			want := true
			if up := rights.RuleOf(list, &f, "", wire.Place); up != nil {
				ruled++
				want = rights.Marked(up, "", wire.Direct)
			} else {
				opened++
			}
			if f.Direct != want {
				t.Fatalf("%d: after the press, direct in %s: %v", i, f.Path, f.Direct)
			}
		}
		// What was shown is what really goes on, in each folder and for each account.
		for _, f := range list {
			at := slices.IndexFunc(shown.Goes, func(x rights.Onward) bool { return x.Folder == f.Path })
			for _, x := range a.Config().Accounts {
				sessionOf(a, "try", x.ID, f.Path, wire.Direct)
				a.works.change("try", func(w *work) { w.Uses = []string{x.ID + " m-1"} }) // a person let it start
				says, goes := at >= 0 && slices.Contains(shown.Goes[at].Accounts, x.ID), runIn(a, "try", "./x $(y)") == wire.Yes
				if says != goes {
					t.Fatalf("%d: %s in %s: it shows %v, and commands go on: %v", i, x.Name, f.Path, says, goes)
				}
				if goes {
					onward++
				}
			}
		}
		if h := a.History(1)[0]; h.Text[0] != "how agents work on this computer: Ask first, only in the sandbox → Ask first" {
			t.Errorf("the history says %q", h.Text)
		}
		// Back to an app that does not know it, and to this one again.
		pressed := placesOf(a)
		fromBefore(t, home)
		a = again(t, home)
		for _, f := range a.Config().Folders { // the start already takes away what the page says is not there
			if f.Direct && rights.RuleOf(a.Config().Folders, &f, "", wire.Place) == nil {
				t.Fatalf("%d: after an older app, direct in %s", i, f.Path)
			}
		}
		for p, direct := range placesOf(a) {
			if direct && !pressed[p] {
				t.Fatalf("%d: back to an older app: direct in %s", i, p)
			}
		}
		if err := a.LinkFolder(folder(t, home, "last")); err != nil {
			t.Fatal(err)
		}
		pressed = placesOf(a)
		for p, direct := range was {
			if pressed[p] != direct {
				t.Fatalf("%d: an older app fills in: direct in %s: %v, was %v", i, p, pressed[p], direct)
			}
		}
		if pressed[filepath.Join(home, "last")] {
			t.Fatalf("%d: a folder linked in an older app", i)
		}
	}
	if opened < 5 || ruled < 5 || onward < 5 {
		t.Errorf("it tests too little: %d opened, %d with a rule, %d go on", opened, ruled, onward)
	}
}

// A computer without any folder that ran before is no new one.
func TestAComputerWithoutFoldersFromBefore(t *testing.T) {
	for _, mode := range []string{"", wire.ModeAsk} {
		a, home := earlier(t, func(string) Config { return Config{Mode: mode, Key: "x", Server: "workmate", Name: "desktop"} })
		if err := a.LinkFolder(folder(t, home, "work")); err != nil {
			t.Fatal(err)
		}
		if f := a.Config().Folders[0]; a.Config().Direct || f.Direct || !f.Sandbox {
			t.Errorf("%q: %+v", mode, f)
		}
	}
}

// Put back takes direct work away again, and gives it only as it was.
func TestThePressIsPutBack(t *testing.T) {
	a, home := earlier(t, func(home string) Config {
		return Config{Folders: []wire.Folder{{Path: folder(t, home, "work"), Root: true, Sandbox: true, Who: map[string]wire.Rule{"a": allOfIt}}}}
	})
	direct := func() bool { return a.Config().Folders[0].Direct }
	for _, on := range []bool{false, true} {
		var shown *Opening
		if on {
			shown = seen(a, wire.ModeAsk)
		}
		if err := a.SetMode(wire.ModeAsk, shown); err != nil || direct() != on || again(t, home).Config().Direct != on {
			t.Fatalf("%v: %v %v", on, direct(), err)
		}
	}
	if err := a.Restore(a.History(1)[0].At); err != nil || direct() || a.Config().Direct {
		t.Errorf("put back: %v %v", direct(), err)
	}
	if h := a.History(1)[0]; h.Text[0] != "how agents work on this computer: Ask first → Ask first, only in the sandbox" || !h.Direct {
		t.Errorf("the history says %q, direct %v", h.Text, h.Direct)
	}
	if err := a.Restore(a.History(1)[0].At); err != nil || !direct() || !a.Config().Direct {
		t.Errorf("put back again: %v %v", direct(), err)
	}
	// Another choice does not keep it, unless a person chooses it with that.
	for _, x := range []struct {
		mode string
		send bool
		want bool
	}{{wire.ModeSandbox, true, false}, {wire.ModeAsk, false, false}, {wire.ModeAuto, true, true}, {wire.ModeAsk, false, false}, {wire.ModeAsk, true, true}, {wire.ModeAsk, false, true}} {
		var shown *Opening
		if x.send {
			shown = seen(a, wire.ModeAsk)
		}
		if err := a.SetMode(x.mode, shown); err != nil || direct() != x.want {
			t.Errorf("%+v: %v %v", x, direct(), err)
		}
	}
}

// Under each choice what a person refused stays refused, also for an account
// that comes later in a folder that is only for others.
func TestAFolderForOneAccountStaysThat(t *testing.T) {
	a, home := closedTo(t)
	w := filepath.Join(home, "work")
	p := filepath.Join(w, "p")
	check := func(when string, later bool) {
		t.Helper()
		list := a.Config().Folders
		for _, id := range []string{"b", "o", "later"} {
			if id == "later" && !later {
				continue
			}
			for _, place := range []string{wire.Sandbox, wire.Direct} {
				if err := may(list, work{Folder: p, Account: id, Real: "m-1", Place: place}); err == nil || err == errNotYet {
					t.Errorf("%s: %s begins in p, %s: %v", when, id, place, err)
				}
			}
		}
		if got := rights.Level(rights.Find(list, p), "a", "m-1"); got != wire.Yes {
			t.Errorf("%s: a in p: %s", when, got)
		}
	}
	check("at the start", false)
	id, err := a.AddAccount(t.Context(), agent.Account{Name: "Later", Kind: wire.Own, URL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	list := a.Config().Folders
	if got := rights.Level(rights.Find(list, p), id, ""); got != wire.No {
		t.Errorf("a later account in p: %s", got)
	}
	for _, mode := range []string{wire.ModeAuto, wire.ModeAsk, wire.ModeSandbox, wire.ModeAuto} {
		if err := a.SetMode(mode, nil); err != nil {
			t.Fatal(err)
		}
		check(mode, false)
		if got := rights.Level(rights.Find(a.Config().Folders, p), id, ""); got != wire.No {
			t.Errorf("%s: a later account in p: %s", mode, got)
		}
		if got := rights.Level(rights.Find(a.Config().Folders, w), id, "m"); mode != wire.ModeAsk && got != wire.Yes {
			t.Errorf("%s: a later account elsewhere: %s", mode, got)
		}
	}
}

func TestChoosing(t *testing.T) {
	a, home := closedTo(t)
	w := filepath.Join(home, "work")
	outer := func() *wire.Folder { return rights.Find(a.Config().Folders, w) }
	if err := a.SetMode("everything", nil); err == nil || a.Config().Chosen {
		t.Error("something that is no choice")
	}
	for _, x := range []struct {
		mode         string
		direct, goes bool
		far          bool
	}{{wire.ModeAuto, true, true, true}, {wire.ModeSandbox, false, false, false}, {wire.ModeAsk, true, false, false}, {wire.ModeAuto, true, true, true}, {wire.ModeAsk, true, false, true}} {
		if code := atWindow(a, "POST", "/app/mode", map[string]any{"Mode": x.mode, "Direct": seen(a, x.mode)}); code != 204 && code != 200 {
			t.Fatalf("%s: %d", x.mode, code)
		}
		cfg, f := a.Config(), outer()
		if cfg.Mode != x.mode || !cfg.Chosen || cfg.Far != x.far || f.Direct != x.direct || rights.GoesOn(f, "a") != x.goes || !f.Sandbox {
			t.Errorf("%s: far %v, %+v", x.mode, cfg.Far, f)
		}
		if h := a.History(1); !strings.Contains(h[0].Text[0], modeNames[x.mode]) {
			t.Errorf("%s: the history says %q", x.mode, h[0].Text)
		}
		if x.mode == wire.ModeSandbox {
			if err := a.SetFar(true); err == nil {
				t.Error("use from sessions, where sessions stay in the sandbox")
			}
			for _, c := range []wire.Change{{Folder: w, What: wire.Direct, To: wire.Yes}, {Folder: w, What: wire.Sandbox, To: wire.No}} {
				if err := a.ChangeHere(c); err == nil {
					t.Errorf("%+v goes", c)
				}
			}
		}
		if again := again(t, home); again.Config().Mode != x.mode || !again.Config().Chosen {
			t.Errorf("%s is gone after a restart", x.mode)
		}
	}
	// The history puts the setting back, and the use from sessions with it.
	h := a.History(2)
	if err := a.Restore(h[0].At); err != nil {
		t.Fatal(err)
	}
	if cfg := a.Config(); cfg.Mode != wire.ModeAuto || !cfg.Chosen || !cfg.Far || !rights.GoesOn(outer(), "a") || !outer().Direct {
		t.Errorf("put back: %q %v %v %+v", cfg.Mode, cfg.Chosen, cfg.Far, outer())
	}
	if h := a.History(1); !strings.Contains(h[0].Text[0], "Ask first → Go on by themselves") {
		t.Errorf("the history says %q", h[0].Text)
	}
}

// What the history has from before there was a setting comes back with marks, so
// that nobody gets more by the setting of now.
func TestAnOlderLineOfTheHistory(t *testing.T) {
	a, home := closedTo(t)
	w := filepath.Join(home, "work")
	if err := a.SetMode(wire.ModeAuto, nil); err != nil {
		t.Fatal(err)
	}
	old := Changed{At: 5, By: "me", Text: []string{"x"}, Asking: true, Before: []wire.Folder{{Path: w, Sandbox: true, Who: map[string]wire.Rule{"a": {Write: wire.Yes, Run: wire.Yes, Net: wire.Asks, Push: wire.No}, "b": {Use: wire.No}}}}}
	line, _ := json.Marshal(old)
	path := filepath.Join(home, ownDir, "setup.jsonl")
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	was, _ := os.ReadFile(path)
	os.WriteFile(path, append(append(line, '\n'), was...), 0o600)
	if err := a.Restore(5); err != nil {
		t.Fatal(err)
	}
	f := rights.Find(a.Config().Folders, w)
	r := rights.Of(f, "a")
	if a.Config().Mode != wire.ModeAuto || f.Direct || r.Net != wire.Asks || r.Push != wire.No || rights.Level(f, "b", "m") != wire.No || rights.Level(f, "o", "m") == wire.Yes || rights.GoesOn(f, "a") {
		t.Errorf("%+v", f)
	}
}

// No agent, no phone and no server comes to that setting, or takes a rule away.
func TestOnlyAPersonHereChooses(t *testing.T) {
	a, home := closedTo(t)
	w := filepath.Join(home, "work")
	p := filepath.Join(w, "p")
	if err := a.SetMode(wire.ModeAsk, nil); err != nil {
		t.Fatal(err)
	}
	sessionOf(a, "s", "a", w, wire.Direct)
	before, _ := json.Marshal(a.Config())
	for _, what := range []string{"mode", wire.Auto, wire.Rules, wire.Place, wire.Others, wire.Who, wire.Push, wire.Direct} {
		for _, to := range []string{"", wire.Yes, wire.ModeAuto} {
			c := wire.Change{Folder: p, Account: "b", What: what, To: to}
			if to == wire.Yes && what == wire.Others { // that takes from others
				continue
			}
			if err := a.Change("phone", false, true, c); err == nil {
				t.Errorf("a phone: %+v", c)
			}
			a.narrow(wire.Cut{N: 99, By: "phone", Folder: "work/p", Kind: wire.OpenAI, Account: "B", What: what, To: to})
			c.Account = "B"
			in, _ := json.Marshal(map[string]any{"reason": "x", "changes": []wire.Change{c}})
			if got := a.call("s", "", "propose_setup", in); got.OK && !strings.Contains(got.Text, "already") {
				t.Errorf("an agent: %+v: %s", c, got.Text)
			}
		}
	}
	if after, _ := json.Marshal(a.Config()); strings.Replace(string(after), `"cut":99`, `"cut":0`, 1) != string(before) && !sameSetup(before, after) {
		t.Errorf("it changed:\n%s\n%s", before, after)
	}
	// Even one that a person approves in a session cannot name it.
	for _, c := range []wire.Change{{Folder: p, What: wire.Rules}, {Folder: p, What: wire.Others}, {Folder: p, Account: "B", What: wire.Who}, {Folder: p, What: "mode", To: wire.ModeAuto}, {What: "mode", To: wire.ModeAsk}} {
		in, _ := json.Marshal(map[string]any{"reason": "x", "changes": []wire.Change{c}})
		if got := a.call("s", "", "propose_setup", in); got.OK || strings.Contains(got.Text, "did not approve") {
			t.Errorf("it asks a person about %+v: %s", c, got.Text)
		}
	}
	// Nor can the program that an agent runs.
	if got := a.decide("s", agent.Action{What: wire.Write, Paths: []string{filepath.Join(home, ownDir, "config.json")}}); got != wire.No {
		t.Errorf("it writes the setting itself: %s", got)
	}
	if code := atWindow(a, "POST", "/api/app/mode", map[string]any{"Mode": wire.ModeAuto}); code < 400 {
		t.Errorf("through the server: %d", code)
	}
}

func sameSetup(a, b []byte) bool {
	var x, y Config
	json.Unmarshal(a, &x)
	json.Unmarshal(b, &y)
	return x.Mode == y.Mode && x.Chosen == y.Chosen && x.Direct == y.Direct && x.Far == y.Far && rights.Same(x.Folders, y.Folders)
}

// What can be put back gets marks too, so its rules are still there then.
func TestWhatWasDeletedKeepsItsRules(t *testing.T) {
	a, _ := earlier(t, func(home string) Config {
		w := folder(t, home, "work")
		return Config{Folders: []wire.Folder{{Path: w, Root: true, Sandbox: true, Direct: true, Who: map[string]wire.Rule{"a": allOfIt}, Always: map[string][]string{"a": {kinds.Any, kinds.Auto}}}},
			Deleted: []Deleted{{ID: "x", Path: filepath.Join(w, "gone"), At: 1, Rules: []wire.Folder{{Path: filepath.Join(w, "gone"), Sandbox: true, Who: map[string]wire.Rule{"a": {Use: wire.No}}}}}, {ID: "y", Path: filepath.Join(w, "plain"), At: 1}}}
	})
	gone := a.Config().Deleted
	if len(gone) != 2 || !rights.Marked(&gone[0].Rules[0], "a", wire.Who) || !rights.Marked(&gone[0].Rules[0], "", wire.Place) || len(a.Config().Folders) != 1 {
		t.Errorf("%+v", gone)
	}
}

func TestTakingRulesAwayInTheWindow(t *testing.T) {
	a, home := closedTo(t)
	p := filepath.Join(home, "work", "p")
	if err := a.SetMode(wire.ModeAuto, nil); err != nil {
		t.Fatal(err)
	}
	if err := a.ChangeHere(wire.Change{Folder: p, What: wire.Rules}); err != nil {
		t.Fatal(err)
	}
	f := rights.Find(a.Config().Folders, p)
	if f.Set != nil || rights.Level(f, "b", "m") != wire.Yes || !rights.GoesOn(f, "b") {
		t.Errorf("%+v", f)
	}
	if h := a.History(1); !slices.ContainsFunc(h[0].Text, func(s string) bool { return strings.Contains(s, "B") }) {
		t.Errorf("the history says %q", h[0].Text)
	}
	if err := a.Restore(a.History(1)[0].At); err != nil {
		t.Fatal(err)
	}
	if f := rights.Find(a.Config().Folders, p); rights.Level(f, "b", "m") != wire.No || !rights.Marked(f, "", wire.Others) {
		t.Errorf("put back: %+v", f)
	}
}

// What a session may do in a folder from another one is no more than it was.
func TestTheStartGivesNoMoreFromElsewhere(t *testing.T) {
	yes := func(always ...string) (wire.Rule, []string) { return allOfIt, always }
	a, home := earlier(t, func(home string) Config {
		w, x, y := folder(t, home, "work"), folder(t, home, "x"), folder(t, home, "y")
		in := folder(t, w, "in")
		who := func(r wire.Rule) map[string]wire.Rule { return map[string]wire.Rule{"a": r, "o": r} }
		all, any := yes(kinds.Any)
		return Config{Folders: []wire.Folder{
			{Path: w, Sandbox: true, Direct: true, Who: who(all), Always: map[string][]string{"a": any}},
			{Path: in, Sandbox: true, Direct: true, Who: who(allOfIt), Known: map[string][]string{"o": {"m-0"}}},
			{Path: x, Sandbox: true, Direct: true, Who: who(wire.Rule{Write: wire.Asks, Run: wire.Yes, Net: wire.Asks, Push: wire.Asks}), Always: map[string][]string{"a": {kinds.Auto}}},
			{Path: y, Sandbox: true, Direct: true, Who: who(wire.Rule{Write: wire.No, Run: wire.No})},
		}}
	})
	if a.Config().Mode != wire.ModeAsk {
		t.Fatal(a.Config().Mode)
	}
	w := filepath.Join(home, "work")
	sessionOf(a, "a", "a", w, wire.Direct)
	sessionOf(a, "o", "o", w, wire.Direct)
	for _, x := range []struct{ session, what, path, want string }{
		{"a", wire.Write, filepath.Join(home, "x", "f"), wire.Asks}, // auto mode there counted for sessions there
		{"a", wire.Write, filepath.Join(home, "y", "f"), wire.No},
		{"o", "Read", filepath.Join(w, "in", "f"), wire.No}, // a model that came later asks there
	} {
		if got := a.decide(x.session, agent.Action{What: x.what, Paths: []string{x.path}}); got != x.want {
			t.Errorf("%s: %s %s: %s, want %s", x.session, x.what, x.path, got, x.want)
		}
	}
	if r := rights.Of(rights.Find(a.Config().Folders, filepath.Join(home, "x")), "a"); r.Write != wire.Asks || r.Push != wire.Asks || r.Net != wire.Yes {
		t.Errorf("what auto mode answered: %+v", r)
	}
}

// atWindow asks the window of the computer for something, as its page does.
func atWindow(a *App, method, path string, body any) int {
	return atHandler(a.Window(Desktop{LoginURL: func() string { return "" }}), method, path, body)
}

func atHandler(h http.Handler, method, path string, body any) int {
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	r.Header.Set("X-Workmate", "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}
