package app

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// unnamed is an app with one account that has three models. Without a name its agent
// takes the usual one, which nobody knows if that is empty.
func unnamed(t *testing.T, usual string, models map[string]string) (m *memoryTest, say func(text string, answer bool) []string) {
	m = newMemoryTest(t, 16<<30)
	id := m.cfg.Accounts[0].ID
	m.usage[id] = wire.Account{ID: id, SignedIn: true, Usual: usual, Models: []wire.Model{{ID: "big", Real: "big-1"}, {ID: "mid", Real: "mid-1"}, {ID: "small", Real: "small-1"}}}
	m.cfg.Folders[0].Models = map[string]map[string]string{id: models}
	// say gives the session a message without a name for a model, and tells what came of it.
	return m, func(text string, answer bool) (out []string) {
		t.Helper()
		m.until("the turn before is over", func() bool { return !m.opt.Agent.Working("s") })
		was := len(m.events("s"))
		m.do(t.Context(), wire.Command{Type: wire.User, Session: "s", ID: fmt.Sprint(was), Folder: m.cfg.Folders[0].Path, Account: id, Place: wire.Direct, Text: text})
		seen := map[string]bool{}
		m.until("an end of: "+text, func() bool {
			out = nil
			for _, ev := range m.events("s")[was:] {
				switch ev.Kind {
				case wire.Ask:
					out = append(out, "asks "+ev.Text)
					if !seen[ev.ID] {
						seen[ev.ID] = true
						m.answered("s", ev.ID, answer, false)
					}
				case wire.Text:
					out = append(out, ev.Text)
				case wire.Stopped:
					out = append(out, "refused: "+ev.Text)
					return true
				case wire.Done:
					return true
				}
			}
			return false
		})
		m.works.pending.Wait()
		return out
	}
}

// The setting of a model holds too for a message that names none.
func TestTheRuleOfAModelThatNobodyNames(t *testing.T) {
	const never, which = "refused: this account may not work in this folder", "refused: Workmate cannot tell which model"
	for _, x := range []struct {
		name, usual string
		models      map[string]string
		use         string // of the account
		want, again []string
	}{
		{name: "the usual one never may", usual: "big-1", models: map[string]string{"big-1": wire.No}, want: []string{never}, again: []string{never}},
		{name: "the usual one asks first", usual: "big-1", models: map[string]string{"big-1": wire.Asks}, want: []string{"asks Claude with big-1", "runs big-1"}, again: []string{"runs big-1"}},
		{name: "another one never may", usual: "small-1", models: map[string]string{"big-1": wire.No}, want: []string{"runs small-1"}, again: []string{"runs small-1"}},
		{name: "only the usual one may", usual: "big-1", use: wire.No, models: map[string]string{"big-1": wire.Yes}, want: []string{"runs big-1"}, again: []string{"runs big-1"}},
		{name: "only another one may", usual: "small-1", use: wire.No, models: map[string]string{"big-1": wire.Yes}, want: []string{never}, again: []string{never}},
		{name: "unknown, and one never may", models: map[string]string{"big-1": wire.No}, want: []string{which}, again: []string{which}},
		{name: "unknown, and one asks first", models: map[string]string{"big-1": wire.Asks}, want: []string{"asks Claude with a model that Workmate does not know", "runs its usual one"}, again: []string{"runs its usual one"}},
		{name: "nothing per model", usual: "big-1", want: []string{"runs big-1"}, again: []string{"runs big-1"}},
		{name: "nothing per model, and unknown", want: []string{"runs its usual one"}, again: []string{"runs its usual one"}},
		{name: "nothing per model, and the account asks", usual: "big-1", use: wire.Asks, want: []string{"asks Claude with big-1", "runs big-1"}, again: []string{"runs big-1"}},
	} {
		t.Run(x.name, func(t *testing.T) {
			m, say := unnamed(t, x.usual, x.models)
			m.cfg.Folders[0].Who = map[string]wire.Rule{m.cfg.Accounts[0].ID: {Use: x.use}}
			same := func(got, want []string) bool {
				return slices.EqualFunc(got, want, func(a, b string) bool { return a == b || strings.HasPrefix(b, "refused") && strings.HasPrefix(a, b) })
			}
			if got := say("which model", true); !same(got, x.want) {
				t.Errorf("%q, and not %q", got, x.want)
			}
			if got := say("which model now", true); !same(got, x.again) {
				t.Errorf("the next message: %q, and not %q", got, x.again)
			}
		})
	}
}

// A yes that named no model is none for one that gets a setting later.
func TestAYesWithoutAModelIsNotForOneThatNeverMay(t *testing.T) {
	for usual, first := range map[string][]string{"big-1": {"asks Claude with big-1", "runs big-1"}, "": {"asks Claude", "runs its usual one"}} {
		m, say := unnamed(t, usual, nil)
		id := m.cfg.Accounts[0].ID
		m.cfg.Folders[0].Who = map[string]wire.Rule{id: {Use: wire.Asks}}
		if got := say("which model", true); !slices.Equal(got, first) {
			t.Fatalf("%q", got)
		}
		m.say(t.Context(), "s", "think")
		m.until("it is at work", func() bool { return m.opt.Agent.Working("s") && len(m.preparing()) == 0 })
		let(t, m.App, wire.Change{Folder: m.cfg.Folders[0].Path, Account: id, Model: "big-1", What: wire.Who, To: wire.No})
		m.until("the turn stops at once", func() bool { return m.has("s", wire.Stopped) })
		if got := say("which model", true); len(got) != 1 || !strings.HasPrefix(got[0], "refused") {
			t.Errorf("usual %q: %q", usual, got)
		}
	}
}

// Without a person, such as when Workmate wakes a session, nothing is asked.
func TestAWokenAgentKeepsToTheRuleOfItsUsualModel(t *testing.T) {
	for usual, level := range map[string]string{"big-1": wire.No, "mid-1": wire.Asks, "": wire.No, "small-1": ""} {
		m, _ := unnamed(t, usual, map[string]string{"big-1": wire.No, "mid-1": wire.Asks})
		err := m.wake(t.Context(), wire.Command{Session: "s", Folder: m.cfg.Folders[0].Path, Account: m.cfg.Accounts[0].ID, Place: wire.Direct})
		if (err == nil) != (level == "") || m.has("s", wire.Ask) || level != "" && m.opt.Agent.Has("s", m.cfg.Accounts[0].ID) {
			t.Errorf("usual %q: %v", usual, err)
		}
	}
}

// A name that Workmate does not know can be that of any model.
func TestAnUnknownNameOfAModelIsNoWayAroundNever(t *testing.T) {
	f := wire.Folder{Path: "/w", Direct: true, Who: map[string]wire.Rule{"c": {}}, Models: map[string]map[string]string{"c": {"big-1": wire.No}}}
	w := work{Folder: "/w", Account: "c", Model: "big-1[x]", Place: wire.Direct, Uses: []string{"c "}}
	if err := may([]wire.Folder{f}, w); err != errWhich {
		t.Error(err)
	}
	f.Models["c"]["big-1"] = wire.Asks
	if err := may([]wire.Folder{f}, w); err != nil || rights.Unsure(&f, "c", "") {
		t.Error(err)
	}
	if err := may([]wire.Folder{f}, work{Folder: "/w", Account: "c", Place: wire.Direct}); err != errNotYet {
		t.Error(err)
	}
	a, _ := newApp(t)
	if got := a.usualModel(t.Context(), agent.Account{ID: "gone"}); got != "" {
		t.Error(got)
	}
}

// A linked folder inside keeps its rule for the model that does the work, also if the
// folder of the session has none for single models.
func TestAFolderInsideKeepsItsRuleForAModelThatNobodyNames(t *testing.T) {
	for _, x := range []struct{ name, usual, level, want string }{
		{"it never may", "big-1", wire.No, "refused"},
		{"it asks first", "big-1", wire.Asks, "asks"},
		{"another one never may", "small-1", wire.No, "reads"},
		{"another one asks first", "small-1", wire.Asks, "reads"},
		{"unknown, and one never may", "", wire.No, "refused"},
		{"unknown, and one asks first", "", wire.Asks, "asks"},
	} {
		t.Run(x.name, func(t *testing.T) {
			m, _ := unnamed(t, x.usual, nil)
			id, outer := m.cfg.Accounts[0].ID, m.cfg.Folders[0].Path
			m.cfg.Folders[0].Who = map[string]wire.Rule{id: {Write: wire.Yes, Run: wire.Yes}}
			inner := folder(t, outer, "inner")
			note := filepath.Join(inner, "x.txt")
			put1(t, note, "plum")
			m.cfg.Folders = append(m.cfg.Folders, wire.Folder{Path: inner, Direct: true, Who: map[string]wire.Rule{id: {Write: wire.Yes, Run: wire.Yes}}, Models: map[string]map[string]string{id: {"big-1": x.level}}})
			m.say(t.Context(), "s", "think")
			m.until("it is at work", func() bool { return m.opt.Agent.Working("s") && len(m.preparing()) == 0 })
			write := agent.Action{What: wire.Write, Paths: []string{note}}
			if got := m.decide("s", write); (got == wire.No) != (x.want == "refused") {
				t.Errorf("writing there: %s", got)
			}
			in, _ := json.Marshal(map[string]string{"path": note, "reason": "x"})
			done := make(chan string, 1)
			go func() { got, _ := m.readOutside("s", m.works.get("s"), in); done <- got }()
			got, text := "", ""
			m.until("an end", func() bool {
				for _, ev := range m.events("s") {
					if ev.Kind == wire.Ask && got == "" {
						got = "asks"
						m.answered("s", ev.ID, true, false)
					}
				}
				select {
				case text = <-done:
					return true
				default:
					return false
				}
			})
			if read := strings.Contains(text, "plum"); got == "" && read {
				got = "reads"
			} else if !read {
				got += "refused"
			}
			if got != x.want {
				t.Errorf("%s, and not %s: %s", got, x.want, text)
			}
		})
	}
}

// The same for a session on another computer.
func TestAnotherComputerKeepsItsRuleForAModelThatNobodyNames(t *testing.T) {
	s, home := visited(t)
	outer, p := filepath.Join(home, "work"), filepath.Join(home, "work", "p")
	s.a.mu.Lock()
	s.a.usage["c"] = wire.Account{SignedIn: true, Models: []wire.Model{{ID: "big", Real: "big-1"}, {ID: "small", Real: "small-1"}}}
	s.a.mu.Unlock()
	let(t, s.a, wire.Change{Folder: p, Account: "c", Model: "big-1", What: wire.Who, To: wire.No})
	for _, x := range []struct{ real, at, want string }{ // want is for one that goes on by itself where it runs
		{"big-1", p, "refused"}, {"small-1", p, "goes on"}, {"", p, "refused"}, // as from an older app or server
		{"not here", p, "refused"}, // nobody can say here whether that is the same one
		{"big-1", outer, "goes on"}, {"", outer, "goes on"},
	} {
		for _, do := range []string{wire.FarLook, wire.FarRun} {
			for _, free := range []bool{true, false} {
				s.a.works.change("s", func(w *work) { w.Places = nil })
				_, err := s.step(t, wire.Far{Do: do, Path: x.at, Command: "echo hi", Kind: wire.Claude, Account: "Claude", Free: free, Real: x.real})
				got, want := "goes on", x.want
				if len(s.asked) > 0 {
					got = "asks"
				} else if err != nil {
					got = "refused"
				}
				if want == "goes on" && !free {
					want = "asks"
				}
				if s.asked = nil; got != want {
					t.Errorf("%q, %s in %s, free %v: %s, and not %s (%v)", x.real, do, filepath.Base(x.at), free, got, want, err)
				}
			}
		}
	}
	// A name that the session does give goes before that.
	w, _ := s.a.visit(&far{Far: wire.Far{Session: "s", Kind: wire.Claude, Account: "Claude", Model: "big", Real: "small-1"}})
	if w.Real != "big-1" {
		t.Errorf("it goes by %q", w.Real)
	}
}

// Where nothing is set for single models, that the name is known now asks nothing anew.
func TestANameThatIsNewAsksNothingAnew(t *testing.T) {
	m, say := unnamed(t, "big-1", nil)
	id, dir := m.cfg.Accounts[0].ID, m.cfg.Folders[0].Path
	m.cfg.Folders[0].Who = map[string]wire.Rule{id: {Use: wire.Asks}}
	m.works.change("s", func(w *work) { // from before the update
		w.Folder, w.Account, w.Place, w.Uses, w.Out, w.Wide = dir, id, wire.Direct, []string{id + " "}, id+" ", id+" "
	})
	for range 2 {
		if got := say("which model", false); !slices.Equal(got, []string{"runs big-1"}) {
			t.Errorf("%q", got)
		}
		if w := m.works.get("s"); w.Real != "big-1" || w.Out != id+" big-1" || w.Wide != id+" big-1" {
			t.Errorf("%+v", w)
		}
	}
	m.usage[id] = wire.Account{ID: id, SignedIn: true, Usual: "small-1", Models: m.usage[id].Models}
	say("which model", true)
	if w := m.works.get("s"); w.Real != "small-1" || w.Out != "" || w.Wide != "" {
		t.Errorf("another model keeps the yes to leave: %+v", w)
	}
	m.cfg.Folders[0].Models = map[string]map[string]string{id: {"small-1": wire.Asks}}
	if got := say("which model", true); !slices.Equal(got, []string{"asks Claude with small-1", "runs small-1"}) {
		t.Errorf("with a setting for this one: %q", got)
	}
}
