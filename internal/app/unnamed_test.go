package app

import (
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
		was := len(m.events("s"))
		m.say(t.Context(), "s", text)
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
		{name: "nothing per model", usual: "big-1", want: []string{"runs its usual one"}, again: []string{"runs its usual one"}},
		{name: "nothing per model, and the account asks", usual: "big-1", use: wire.Asks, want: []string{"asks Claude", "runs its usual one"}, again: []string{"runs its usual one"}},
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
	for _, usual := range []string{"big-1", ""} {
		m, say := unnamed(t, usual, nil)
		id := m.cfg.Accounts[0].ID
		m.cfg.Folders[0].Who = map[string]wire.Rule{id: {Use: wire.Asks}}
		if got := say("which model", true); !slices.Equal(got, []string{"asks Claude", "runs its usual one"}) {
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
