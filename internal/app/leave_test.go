package app

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// asker stands for the server and a person: it answers each question that this
// computer asks about its own use.
type asker struct {
	a         *App
	yes       bool
	asked     []wire.FarStep
	meanwhile func() // happens while a question is open
	n         int
}

func (s *asker) RoundTrip(r *http.Request) (*http.Response, error) {
	var q wire.FarStep
	if strings.HasSuffix(r.URL.Path, "/step") {
		json.NewDecoder(r.Body).Decode(&q)
	}
	if q.Do == "ask" {
		s.asked = append(s.asked, q)
		if s.meanwhile != nil {
			s.meanwhile()
		}
		id := strings.Split(r.URL.Path, "/")[4]
		s.a.far(context.Background(), wire.Command{Type: wire.FarAnswer, ID: id, OK: s.yes})
	}
	return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
}

// step carries out what a session on another computer asks of this one.
func (s *asker) step(t *testing.T, q wire.Far) (string, error) {
	t.Helper()
	s.n++
	q.ID, q.Session, q.To = "x"+string(rune('a'+s.n%26))+string(rune('a'+s.n/26)), "s", "pc"
	x := &far{Far: q, stop: func() {}, answer: make(chan bool, 1)}
	s.a.fars.mu.Lock()
	if s.a.fars.all == nil {
		s.a.fars.all = map[string]*far{}
	}
	s.a.fars.all[q.ID] = x
	s.a.fars.mu.Unlock()
	return s.a.farDo(t.Context(), x)
}

// reasons gives what was asked and why, and forgets it.
func (s *asker) reasons() (out []string) {
	for _, q := range s.asked {
		out = append(out, q.Tool+": "+q.Why)
	}
	s.asked = nil
	return out
}

// visited is a computer that can be used from sessions, with a folder for all, p only
// for Claude, and q that asks.
func visited(t *testing.T) (s *asker, home string) {
	a, home := newApp(t)
	for _, d := range []string{"work", "work/p", "work/q", "elsewhere"} {
		put1(t, filepath.Join(folder(t, home, filepath.FromSlash(d)), "x.txt"), "plum")
	}
	work := filepath.Join(home, "work")
	a.LinkFolder(work)
	if err := a.SetMode(wire.ModeAuto, nil); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"p", "q"} {
		a.LinkFolder(filepath.Join(work, d))
	}
	let(t, a, wire.Change{Folder: filepath.Join(work, "p"), Account: "o", What: wire.Who, To: wire.No}, wire.Change{Folder: filepath.Join(work, "p"), What: wire.Others, To: wire.Yes},
		wire.Change{Folder: filepath.Join(work, "q"), Account: "c", What: wire.Who, To: wire.Asks}, wire.Change{Folder: filepath.Join(work, "q"), Account: "o", What: wire.Who, To: wire.Asks})
	a.keep(func(c *Config) { c.Name, c.Server = "pc", "server" })
	s = &asker{a: a, yes: true}
	a.opt.Client.Transport = s
	return s, home
}

// A session that goes on by itself where it runs also does here, if agents do so here
// and a person confirmed that. Else each step asks, and says why.
func TestStepsFromAnotherComputer(t *testing.T) {
	const own = "Where this session runs, it does not go on by itself with this"
	for name, x := range map[string]struct {
		free bool
		set  func(a *App)
		why  string // nothing: it goes on
	}{
		"both go on by themselves":       {free: true},
		"it does not where it runs":      {why: own},
		"an older app or server":         {why: own},
		"this computer asks first":       {free: true, why: whyFirst, set: func(a *App) { a.SetMode(wire.ModeAsk, seen(a, wire.ModeAsk)) }},
		"nobody confirmed this computer": {free: true, why: whyNotYet, set: func(a *App) { a.keep(func(c *Config) { c.Chosen = false }) }},
		"a setting that is not known":    {free: true, why: whyFirst, set: func(a *App) { a.keep(func(c *Config) { c.Mode = "x" }) }},
		"a session of that name was here earlier": {why: own, set: func(a *App) {
			a.works.change("s", func(w *work) { *w = work{Folder: a.cfg.Folders[0].Path, Account: "c", Place: wire.Direct, Out: "c "} })
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s, home := visited(t)
			if x.set != nil {
				x.set(s.a)
			}
			at := filepath.Join(home, "elsewhere")
			var want []string
			for _, do := range []string{wire.FarRun, wire.FarStart, wire.FarLook} {
				q := wire.Far{Do: do, Path: at, Command: "echo hi", Kind: wire.Claude, Account: "Claude", Free: x.free}
				if do == wire.FarLook {
					q.Path = filepath.Join(at, "x.txt")
				}
				if text, err := s.step(t, q); err != nil || do == wire.FarLook && text != "plum" {
					t.Errorf("%s: %q %v", do, text, err)
				}
				if x.why != "" {
					want = append(want, map[string]string{wire.FarRun: "Run", wire.FarStart: "Start", wire.FarLook: "Read"}[do]+": "+x.why)
				}
			}
			if got := s.reasons(); !slices.Equal(got, want) {
				t.Errorf("it asked %q, not %q", got, want)
			}
		})
	}
}

// The computer that is asked goes by its own folders and its own list of releases,
// also for an account that it does not know.
func TestAnotherComputerKeepsItsRules(t *testing.T) {
	s, home := visited(t)
	work := filepath.Join(home, "work")
	p, q, elsewhere := filepath.Join(work, "p"), filepath.Join(work, "q"), filepath.Join(home, "elsewhere")
	folder(t, home, ".ssh")
	claude, mine, unknown := wire.Far{Kind: wire.Claude, Account: "claude"}, wire.Far{Kind: wire.Own, Account: "Home", Model: "m"}, wire.Far{Kind: wire.OpenAI, Account: "Nobody here"}
	refused, asks := "refused", whyRule(q)
	s.yes = false // it is about the question
	for _, x := range []struct {
		who           wire.Far
		what, at, run string // without a command it reads
		want          string
	}{
		{claude, "reading in p", p, "", ""},
		{claude, "a command in p", p, "echo x", ""},
		{mine, "reading in p", p, "", refused},
		{mine, "a command in p", p, "echo x", refused},
		{mine, "p by its path", elsewhere, "cat ../work/p/x.txt", refused},
		{unknown, "reading in p", p, "", refused},
		{unknown, "a command in p", p, "echo x", refused},
		{unknown, "p by its path", elsewhere, "cat ../work/p/x.txt", refused},
		{unknown, "reading in the folder around it", work, "", ""},
		{claude, "reading in q", q, "", asks},
		{claude, "a command in q", q, "echo x", asks},
		{claude, "q by its path", elsewhere, "cat ../work/q/x.txt", asks},
		{claude, "elsewhere", elsewhere, "cat x.txt", ""},
		{claude, "sign-ins", filepath.Join(home, ".ssh"), "", refused},
		{claude, "a release", elsewhere, "npm publish", whyRelease + ": npm publish"},
		{claude, "a merge", elsewhere, "gh pr merge 3 -R me/shop", whyLand},
		{claude, "throwing work away", elsewhere, "git reset --hard", "This looks as if it throws away work that is not committed"},
	} {
		for _, free := range []bool{true, false} {
			f := x.who
			if f.Do, f.Path, f.Command, f.Free = wire.FarLook, x.at, x.run, free; x.run != "" {
				f.Do = wire.FarRun
			}
			want := x.want
			if !free && want != refused {
				want = "Where this session runs, it does not go on by itself with this"
			}
			_, err := s.step(t, f)
			got := ""
			switch {
			case len(s.asked) == 1:
				got = s.asked[0].Why
			case len(s.asked) > 1:
				t.Errorf("%s: it asked %q", x.what, s.reasons())
			case err != nil:
				got = refused
			}
			if s.asked = nil; got != want {
				t.Errorf("%s, %s, goes on where it runs %v: %q, want %q (%v)", x.who.Account, x.what, free, got, want, err)
			}
		}
	}

	// Always for a project counts here too, and a push where that is never allowed is
	// refused.
	merge := wire.Far{Do: wire.FarRun, Path: elsewhere, Command: "true || gh pr merge 3 -R me/shop", Kind: wire.Claude, Account: "Claude", Free: true}
	if runtime.GOOS == "windows" { // its PowerShell has no ||; this does not run the merge either
		merge.Command = "if ($false) { gh pr merge 3 -R me/shop }"
	}
	if s.step(t, merge); len(s.asked) != 1 || s.asked[0].Why != whyLand {
		t.Errorf("before always: %q", s.reasons())
	}
	s.asked, s.yes = nil, true
	let(t, s.a, wire.Change{Folder: work, What: wire.Always, Allow: kinds.Land + "me/shop", To: wire.Yes})
	if _, err := s.step(t, merge); err != nil || len(s.asked) > 0 {
		t.Errorf("after always: %v %q", err, s.reasons())
	}
	let(t, s.a, wire.Change{Folder: work, Account: "c", What: wire.Push, To: wire.No})
	for _, free := range []bool{true, false} {
		push := wire.Far{Do: wire.FarRun, Path: work, Command: "git push origin x", Kind: wire.Claude, Account: "Claude", Free: free}
		if _, err := s.step(t, push); err == nil || err.Error() != whyNever+"." || len(s.asked) > 0 {
			t.Errorf("a push that is never allowed: %v %q", err, s.reasons())
		}
	}
}

// What is taken away while a question is open counts.
func TestARuleThatComesWhileItAsks(t *testing.T) {
	s, home := visited(t)
	q := filepath.Join(home, "work", "q")
	for _, do := range []string{wire.FarRun, wire.FarLook} {
		let(t, s.a, wire.Change{Folder: q, Account: "c", What: wire.Who, To: wire.Asks})
		s.meanwhile = func() { let(t, s.a, wire.Change{Folder: q, Account: "c", What: wire.Who, To: wire.No}) }
		if text, err := s.step(t, wire.Far{Do: do, Path: q, Command: "echo hi", Kind: wire.Claude, Account: "Claude", Free: true}); err == nil || len(s.asked) != 1 {
			t.Errorf("%s: %q %v, %d questions", do, text, err, len(s.asked))
		}
		s.asked = nil
	}
	s.meanwhile = nil
	if s.a.SetFar(false); s.a.Config().Far {
		t.Fatal("it is still on")
	}
	if _, err := s.step(t, wire.Far{Do: wire.FarRun, Command: "echo x", Kind: wire.Claude, Account: "Claude", Free: true}); err != errFarOff {
		t.Errorf("switched off: %v", err)
	}
}

// A turn that ends takes its question back. That is no answer, so the next turn asks
// again. Here no agent is at work at all.
func TestATurnThatEndsIsNoAnswer(t *testing.T) {
	s, home := visited(t)
	s.a.works.change("s", func(w *work) {
		*w = work{Folder: filepath.Join(home, "work"), Account: "c", Place: wire.Sandbox}
	})
	if err := s.a.leave("s", "x", "", false); err != errNoTurn || len(s.a.fars.stays) > 0 || s.a.works.get("s").Out != "" {
		t.Errorf("%v, %v", err, s.a.fars.stays)
	}
}

// Switching the use from sessions off ends the yes to leave the sandbox for each session
// that is known here, and nothing else that is kept with it. Switching it on brings no
// yes back.
func TestSwitchingOffEndsTheYes(t *testing.T) {
	for name, off := range map[string]func(a *App) error{
		"the switch":          func(a *App) error { return a.SetFar(false) },
		"only in the sandbox": func(a *App) error { return a.SetMode(wire.ModeSandbox, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			s, home := visited(t)
			a, dir := s.a, filepath.Join(home, "work")
			for id, w := range map[string]work{
				"rests":   {Place: wire.Sandbox, Out: "c big", Wide: "c big"},
				"older":   {Place: wire.Sandbox, Out: "c big"}, // from before one question counted for all
				"loose":   {Place: wire.Sandbox, Out: "c big", Wide: "c big", Apart: true},
				"was out": {Place: wire.Direct, Out: "c big", Wide: "c big"},
			} {
				w.Folder, w.Account, w.Real, w.Active = dir, "c", "big", 1
				w.Allow, w.Reads, w.Hosts, w.Uses, w.Places = []string{"c x"}, []string{home}, []string{"example.com"}, []string{"c big"}, []string{home}
				a.works.change(id, func(x *work) { *x = w })
			}
			check := func(when string, a *App) {
				t.Helper()
				for id, w := range a.works.all {
					if w.Out != "" || w.Wide != "" || w.Places != nil {
						t.Errorf("%s, %s: it may still go out: %q, %q, %q", when, id, w.Out, w.Wide, w.Places)
					}
					if len(w.Allow) != 1 || len(w.Reads) != 1 || len(w.Hosts) != 1 || len(w.Uses) != 1 || w.Account != "c" || w.Real != "big" || w.Folder != dir || w.Active != 1 {
						t.Errorf("%s, %s: more is gone: %+v", when, id, w)
					}
				}
			}
			if err := a.leave("rests", "x", "", false); err != nil {
				t.Fatalf("the yes does not count before: %v", err)
			}
			if err := off(a); err != nil || a.Config().Far {
				t.Fatalf("it is not off: %v", err)
			}
			check("off", a)
			check("off and a new start", again(t, home))
			if err := a.SetMode(wire.ModeAuto, nil); err != nil {
				t.Fatal(err)
			}
			if err := a.SetFar(true); err != nil {
				t.Fatal(err)
			}
			check("on again", a)
			check("on again and a new start", again(t, home))
			for _, id := range []string{"rests", "older", "loose"} {
				if err := a.leave(id, "x", "", true); err != errNoTurn { // it asks, and here no agent is at work
					t.Errorf("%s does not ask: %v", id, err)
				}
			}
			if err := a.leave("was out", "x", "", false); err != nil {
				t.Errorf("directly on the computer there is nothing to leave: %v", err)
			}
		})
	}
	// Only off takes it back.
	s, home := visited(t)
	s.a.SetFar(false)
	s.a.works.change("s", func(w *work) {
		*w = work{Folder: filepath.Join(home, "work"), Account: "c", Place: wire.Sandbox, Out: "c ", Wide: "c "}
	})
	s.a.SetFar(true)
	if err := s.a.leave("s", "x", "", false); err != nil {
		t.Errorf("a yes from while it was off: %v", err)
	}
}

// A yes to a question that was open when the use from sessions was switched off does
// not count, however long it takes to come. A yes to the next question does.
func TestAYesFromBeforeTheSwitch(t *testing.T) {
	m := memoryTestAt(t, 16<<30, &http.Client{Transport: trip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Header: http.Header{}}, nil
	})}, "workmate.example")
	if err := m.SetMode(wire.ModeAuto, nil); err != nil {
		t.Fatal(err)
	}
	m.say(t.Context(), "s", "think")
	m.until("it is at work", func() bool { return m.opt.Agent.Working("s") })
	m.works.change("s", func(w *work) { w.Place = wire.Sandbox })
	seen := 0
	leave := func() (id string, end chan error) {
		t.Helper()
		end = make(chan error, 1)
		go func() { end <- m.leave("s", "x", "", false) }()
		m.until("it asks", func() bool {
			asks := slices.DeleteFunc(m.events("s"), func(ev wire.Event) bool { return ev.Kind != wire.Ask })
			if len(asks) > seen {
				id = asks[seen].ID
				if !strings.Contains(asks[seen].Detail, "or when you switch Use from sessions off on this computer") {
					t.Errorf("it does not say how the yes ends: %s", asks[seen].Detail)
				}
			}
			return id != ""
		})
		if seen++; id == "" {
			t.FailNow()
		}
		return id, end
	}
	out := func() bool { w := m.works.get("s"); return w.Out != "" || w.Wide != "" }
	for _, x := range []struct {
		name string
		do   func(yes func())
	}{
		{"off", func(yes func()) { m.SetFar(false); yes() }},
		{"off and on", func(yes func()) { m.SetFar(false); m.SetFar(true); yes() }},
		{"the yes is held for an update that does not come", func(yes func()) {
			m.opt.Agent.Pause()
			yes()
			m.SetFar(false)
			m.opt.Agent.Lift()
		}},
	} {
		m.SetFar(true)
		id, end := leave()
		x.do(func() {
			if !m.answered("s", id, true, false) {
				t.Errorf("%s: the question is not open", x.name)
			}
		})
		if err := <-end; err != errOther || out() {
			t.Errorf("%s: %v, it may go out: %v", x.name, err, out())
		}
	}
	id, end := leave()
	m.answered("s", id, true, false)
	if err := <-end; err != nil || !out() {
		t.Errorf("a new yes: %v", err)
	}
	if err := m.leave("s", "x", "", false); err != nil {
		t.Errorf("it asks once more: %v", err)
	}

	// What outlives an update says which tool asked, which is how the switch finds it.
	m.SetFar(false)
	id, end = leave()
	m.opt.Agent.Pause()
	m.answered("s", id, true, false)
	kept := m.works.get("s").Kept
	if len(kept) != 1 || kept[0].Tool != toLeave || kept[0].Hash == "" {
		t.Errorf("%+v", kept)
	}
	m.opt.Agent.Lift()
	<-end
}

// Neither does one to a question that outlives an update: who asked it asks again.
// Other questions keep their answer.
func TestAYesFromBeforeTheSwitchAndAnUpdate(t *testing.T) {
	yes := agent.Said{OK: true}
	for name, x := range map[string]struct {
		q      agent.Kept
		do     func(a *App, keep, answer func())
		counts bool
	}{
		"no switch":                      {agent.Kept{Tool: toLeave}, func(a *App, keep, answer func()) { a.works.asks("s"); keep(); answer() }, true},
		"switched on":                    {agent.Kept{Tool: toLeave}, func(a *App, keep, answer func()) { a.works.asks("s"); keep(); answer(); a.SetFar(true) }, true},
		"answered, then off":             {agent.Kept{Tool: toLeave}, func(a *App, keep, answer func()) { a.works.asks("s"); keep(); answer(); a.SetFar(false) }, false},
		"off, then answered":             {agent.Kept{Tool: toLeave}, func(a *App, keep, answer func()) { a.works.asks("s"); keep(); a.SetFar(false); answer() }, false},
		"off, then stopped and answered": {agent.Kept{Tool: toLeave}, func(a *App, keep, answer func()) { a.works.asks("s"); a.SetFar(false); keep(); answer() }, false},
		"asked after it":                 {agent.Kept{Tool: toLeave}, func(a *App, keep, answer func()) { a.SetFar(false); a.works.asks("s"); keep(); answer() }, true},
		"kept by an older version":       {agent.Kept{}, func(a *App, keep, answer func()) { keep(); answer(); a.SetFar(false) }, false},
		"a command":                      {agent.Kept{Tool: "Bash"}, func(a *App, keep, answer func()) { keep(); answer(); a.SetFar(false) }, true},
		"before a turn":                  {agent.Kept{First: true}, func(a *App, keep, answer func()) { keep(); answer(); a.SetFar(false) }, true},
	} {
		t.Run(name, func(t *testing.T) {
			s, home := visited(t)
			s.a.SetFar(name != "switched on")
			x.q.ID, x.q.Hash = "q", "h"
			k := keeps{&s.a.works}
			x.do(s.a, func() {
				if err := k.Keep("s", x.q); err != nil {
					t.Fatal(err)
				}
			}, func() {
				if !s.a.answerKept("s", "q", yes, true, x.q.First) { // else the session waits for it for ever
					t.Error("it cannot be answered")
				}
			})
			b := again(t, home)
			if got, there := (keeps{&b.works}).Answer("s", "h", nil); there != x.counts || got.OK != x.counts {
				t.Errorf("after a new start the answer counts: %v %+v", there, got)
			}
			if got, there := k.Answer("s", "h", nil); there != x.counts || got.OK != x.counts {
				t.Errorf("the answer counts: %v %+v", there, got)
			}
		})
	}
}

// Each question of Workmate itself says why it asks.
func TestEachQuestionHasAReason(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	n := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		set := token.NewFileSet()
		f, err := parser.ParseFile(set, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(x ast.Node) bool {
			call, ok := x.(*ast.CallExpr)
			if !ok {
				return true
			}
			to, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || !slices.Contains([]string{"Ask", "AskFor", "Answered", "ask", "asksOr"}, to.Sel.Name) {
				return true
			}
			for _, arg := range call.Args {
				if ev, ok := arg.(*ast.CompositeLit); ok {
					n++
					if !slices.ContainsFunc(ev.Elts, func(e ast.Expr) bool {
						kv, ok := e.(*ast.KeyValueExpr)
						return ok && kv.Key.(*ast.Ident).Name == "Why"
					}) {
						t.Errorf("%s: a question without a reason", set.Position(ev.Pos()))
					}
				}
			}
			return true
		})
	}
	if n < 10 {
		t.Errorf("only %d questions were found", n)
	}
}

// The reasons are true: a rule is only named where a person set one.
func TestTheReasonIsTheRealOne(t *testing.T) {
	a, home := newApp(t)
	work := folder(t, home, "work")
	in := folder(t, work, "in")
	a.LinkFolder(work)
	a.LinkFolder(in)
	w := work2(work, "c")
	check := func(when string, want map[string]string) {
		t.Helper()
		for what, want := range want {
			if got := a.whyAsks(w, what); got != want {
				t.Errorf("%s: %s: %q, want %q", when, what, got, want)
			}
		}
	}
	a.SetMode(wire.ModeAsk, seen(a, wire.ModeAsk))
	check("ask first", map[string]string{wire.Who: whyFirst, wire.Net: whyFirst, wire.Auto: whyFirst, wire.Place: whyFirst})
	if got := a.whyReads(w, filepath.Join(in, "x")); got != whyFirst {
		t.Errorf("a folder without a rule: %q", got)
	}
	let(t, a, wire.Change{Folder: work, Account: "c", What: wire.Net, To: wire.No}, wire.Change{Folder: in, Account: "c", What: wire.Who, To: wire.No})
	let(t, a, wire.Change{Folder: in, Account: "c", What: wire.Who, To: wire.Asks})
	check("a rule", map[string]string{wire.Net: whyRule(work), wire.Push: whyFirst})
	a.SetMode(wire.ModeAuto, nil)
	if got := a.whyReads(w, filepath.Join(in, "x")); got != whyRule(in) || rights.Level(rights.Find(a.Config().Folders, in), "c", "") != wire.Asks {
		t.Errorf("a folder with a rule: %q", got)
	}
	let(t, a, wire.Change{Folder: work, Account: "c", What: wire.Push, To: wire.Asks})
	if got := a.whyWaits(w, true); got != whyRule(work) {
		t.Errorf("a right that asks: %q", got)
	}
	a.SetMode(wire.ModeSandbox, nil)
	if got := a.whyWaits(work2(in, "o"), true); got != whyBoxed {
		t.Errorf("only in the sandbox: %q", got)
	}
}

func work2(dir, account string) work { return work{Folder: dir, Account: account, Place: wire.Direct} }

// From the sandbox at GitHub all goes on where agents go on by themselves, except the
// end of the main branch.
func TestAtGitHubAllGoesOn(t *testing.T) {
	a, home := newApp(t)
	dir := project(t, "me/shop", home, "work")
	a.LinkFolder(dir)
	sent, hub := hubFor(t, a)
	defer hub.Close()
	a.works.change("s", func(w *work) { *w = work{Folder: dir, Account: "c", Place: wire.Sandbox, Box: "/work/shop"} })
	for _, x := range []struct {
		mode, method, path string
		goes               bool
	}{
		{wire.ModeAuto, "DELETE", "/git/refs/heads/old", true},
		{wire.ModeAuto, "DELETE", "/git/refs/heads/main", false},
		{wire.ModeAuto, "POST", "/issues/1/comments", true},
		{wire.ModeAsk, "DELETE", "/git/refs/heads/old", false},
		{wire.ModeAsk, "POST", "/issues/1/comments", false},
	} {
		if err := a.SetMode(x.mode, seen(a, x.mode)); err != nil {
			t.Fatal(err)
		}
		a.works.change("s", func(w *work) { w.Uses = []string{"c "} }) // a person let it begin
		if goes := sent(x.method, x.path); goes != x.goes {
			t.Errorf("%s: %s %s goes on: %v", x.mode, x.method, x.path, goes)
		}
	}
}

// hubFor stands for GitHub, and tells whether a request of session s got there.
// Nobody is there to answer, so what asks is refused.
func hubFor(t *testing.T, a *App) (goes func(method, path string) bool, hub *httptest.Server) {
	n := 0
	hub = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { n++; io.WriteString(w, `{}`) }))
	a.opt.GitHub = &github.Client{URL: hub.URL, Token: func(context.Context) (string, error) { return "x", nil }}
	return func(method, path string) bool {
		was := n
		a.gitHub("s", httptest.NewRecorder(), httptest.NewRequest(method, "http://api.github.com/repos/me/shop"+path, strings.NewReader(`{"body":"x"}`)))
		return n > was
	}, hub
}
