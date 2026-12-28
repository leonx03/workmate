package rights

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

var (
	modes = []string{wire.ModeAuto, wire.ModeAsk, wire.ModeSandbox}
	seats = []string{"a", "b", "c", "own"}
)

type picks = map[string][]string

// step carries changes out as the app does, and reports whether one of them gave more.
func step(t *testing.T, list []wire.Folder, s Setting, changes ...wire.Change) (now []wire.Folder, wider bool) {
	t.Helper()
	now = list
	for _, c := range changes {
		next, w, err := Apply(now, c)
		if err != nil {
			t.Fatalf("%+v: %v", c, err)
		}
		next = Loosen(Fill(next, s), s, c)
		wider = wider || w || Wider(now, next)
		now = next
	}
	return now, wider
}

// chosen keeps a folder for some models, and those in it too if they go along.
func chosen(t *testing.T, list []wire.Folder, s Setting, path string, p picks, less, inside bool) (now []wire.Folder, wider bool) {
	t.Helper()
	all, err := Choose(list, path, seats, p, less)
	if err != nil {
		t.Fatal(err)
	}
	if inside {
		in, err := ChooseInside(list, path, seats, p, less)
		if err != nil {
			t.Fatal(err)
		}
		all = append(in, all...)
	}
	return step(t, list, s, all...)
}

func expect(t *testing.T, when string, list []wire.Folder, path string, want map[string]string) {
	t.Helper()
	for who, want := range want {
		id, model, _ := strings.Cut(who, " ")
		if got := Level(Around(list, path), id, model); got != want {
			t.Errorf("%s: %s with %q in %s: %s, want %s", when, id, model, path, got, want)
		}
	}
}

// Whatever tries to work in such a folder with another model gets a no, under each
// setting, also when the setting changes afterwards.
func TestOnlyTheseModelsMayWork(t *testing.T) {
	for _, mode := range modes {
		for _, confirmed := range []bool{true, false} {
			s := setting(mode, confirmed)
			list := Fill([]wire.Folder{work(func(f *wire.Folder) {
				f.Who = map[string]wire.Rule{"a": every, "b": every, "c": {Use: wire.No}, "own": every}
				f.Models = map[string]map[string]string{"a": {"m-2": wire.Yes}, "b": {"m-1": wire.Asks}, "c": {"m-1": wire.Yes}}
				f.Known = map[string][]string{"a": {"m-1", "m-2"}}
				f.Set = map[string][]string{"a": {wire.Who}, "c": {wire.Who}}
			}), {Path: "/w/in", Sandbox: true}}, s)
			if _, only := Only(list, &list[0]); only {
				t.Errorf("%s: it is kept for some models from the start", mode)
			}
			now, wider := chosen(t, list, s, "/w", picks{"a": {"m-1"}}, false, false)
			if wider {
				t.Errorf("%s: a step gives more, and the model could work already", mode)
			}
			if may, only := Only(now, &now[0]); !only || len(may) != 1 || !slices.Equal(may["a"], []string{"m-1"}) {
				t.Errorf("%s: %v %v", mode, may, only)
			}
			for _, then := range modes {
				x := setting(then, true)
				x.Accounts["later"], x.Accounts["later-own"] = false, true
				after := Fill(now, x)
				expect(t, mode+", then "+then, after, "/w", map[string]string{"a m-1": wire.Yes, "a m-2": wire.No, "a m-9": wire.No, "a ": wire.No, "a m": wire.No, "a M-1": wire.No,
					"b m-1": wire.No, "b ": wire.No, "c m-1": wire.No, "own m-1": wire.No, "later m-1": wire.No, "later ": wire.No, "later-own m-1": wire.No})
				expect(t, mode+", then "+then, after, "/w/new/deep", map[string]string{"a m-1": wire.Yes, "a m-2": wire.No, "later m-1": wire.No})
				// It follows, so there too nobody gets in that may not here.
				expect(t, mode+", then "+then, after, "/w/in", map[string]string{"a m-2": wire.No, "a ": wire.No, "b m-1": wire.No, "later m-1": wire.No})
				if _, only := Only(after, &after[0]); !only {
					t.Errorf("%s, then %s: an account that came later opens it", mode, then)
				}
			}
			if again, _ := chosen(t, now, s, "/w", picks{"a": {"m-1"}}, false, false); !Same(again, now) {
				t.Errorf("%s: the same choice changes something:\n%s\n%s", mode, shown(now), shown(again))
			}
		}
	}
}

// A choice that says nothing, or that would say more than it seems to, does nothing.
func TestWhatCannotBeChosen(t *testing.T) {
	list := Fill([]wire.Folder{work(func(f *wire.Folder) {
		f.Who["b"], f.Set = wire.Rule{Use: wire.No}, map[string][]string{"b": {wire.Who}}
	}), {Path: "/w/in", Sandbox: true}}, setting(wire.ModeAuto, true))
	for name, x := range map[string]struct {
		path string
		p    picks
		less bool
	}{
		"nothing":                       {"/w", nil, false},
		"an account without a model":    {"/w", picks{"a": {}}, false},
		"an unknown account":            {"/w", picks{"x": {"m-1"}}, false},
		"an unknown account beside one": {"/w", picks{"a": {"m-1"}, "x": nil}, false},
		"no account":                    {"/w", picks{"": {"m-1"}}, false},
		"a model without a name":        {"/w", picks{"a": {""}}, false}, // that would be the whole account
		"one without a name beside one": {"/w", picks{"a": {"m-1", ""}}, false},
		"a folder that is not linked":   {"/w/other", picks{"a": {"m-1"}}, false},
		"one on never, from a phone":    {"/w", picks{"a": {"m-1"}, "b": {"m-1"}}, true},
	} {
		if out, err := Choose(list, x.path, seats, x.p, x.less); err == nil || out != nil {
			t.Errorf("%s: %+v", name, out)
		}
		if name == "one on never, from a phone" {
			continue // each folder in it only loses then
		}
		if out, err := ChooseInside(list, x.path, seats, x.p, x.less); err == nil || out != nil {
			t.Errorf("%s, inside: %+v", name, out)
		}
	}
	for _, path := range []string{"/w", "/w/in", "/other"} {
		if out, err := Every(list, path); err == nil || out != nil {
			t.Errorf("every model in %s, which is not kept for some: %+v", path, out)
		}
	}
}

// From elsewhere a model that asked first keeps asking, and nothing gives more.
func TestLessKeepsTheQuestion(t *testing.T) {
	for _, mode := range modes {
		s := setting(mode, true)
		list := Fill([]wire.Folder{work(func(f *wire.Folder) {
			f.Who = map[string]wire.Rule{"a": every, "b": {Use: wire.Asks, Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes}}
			f.Models = map[string]map[string]string{"a": {"m-2": wire.Asks}}
			f.Set = map[string][]string{"a": {wire.Who}, "b": {wire.Who}}
		})}, s)
		now, wider := chosen(t, list, s, "/w", picks{"a": {"m-1", "m-2"}, "b": {"m-1"}}, true, true)
		if wider {
			t.Errorf("%s: it gives more", mode)
		}
		expect(t, mode, now, "/w", map[string]string{"a m-1": wire.Yes, "a m-2": wire.Asks, "b m-1": wire.Asks, "b m-2": wire.No, "a m-3": wire.No})
		if may, only := Only(now, &now[0]); !only || len(may["a"]) != 2 || len(may["b"]) != 1 {
			t.Errorf("%s: one that asks first may work too: %v", mode, may)
		}
		// In the window a tick is a yes.
		here, wider := chosen(t, now, s, "/w", picks{"b": {"m-1"}}, false, false)
		expect(t, mode, here, "/w", map[string]string{"b m-1": wire.Yes, "a m-1": wire.No})
		if !wider {
			t.Errorf("%s: a yes for one that asked is not seen as more", mode)
		}
	}
}

// A folder in it that had the same models gets the choice whole. Another one only
// loses what has no tick.
func TestTheFoldersInside(t *testing.T) {
	for _, mode := range modes {
		s := setting(mode, true)
		all := map[string][]string{"a": {wire.Who}, "b": {wire.Who}, "c": {wire.Who}, "own": {wire.Who}}
		who := func(b string) map[string]wire.Rule {
			return map[string]wire.Rule{"a": every, "b": {Use: b}, "c": {Use: wire.No}, "own": {Use: wire.No}}
		}
		list := Fill([]wire.Folder{
			{Path: "/w", Root: true, Sandbox: true, Who: who(wire.Asks), Set: all},
			{Path: "/w/follows", Sandbox: true},
			{Path: "/w/same", Sandbox: true, Who: who(wire.Asks), Set: all},
			{Path: "/w/same/deep", Sandbox: true, Who: who(wire.No), Models: map[string]map[string]string{"a": {"m-1": wire.No, "m-2": wire.Asks}}, Set: all},
			{Path: "/w/other", Sandbox: true, Who: map[string]wire.Rule{"a": {Use: wire.No}, "b": {Use: wire.No}, "c": {Use: wire.No}, "own": every}, Models: map[string]map[string]string{"a": {"m-7": wire.Yes}}, Set: all},
			{Path: "/x", Sandbox: true, Who: who(wire.Asks), Set: all},
		}, s)
		tick := picks{"a": {"m-1", "m-2"}, "b": {"m-1"}}
		now, _ := chosen(t, list, s, "/w", tick, false, true)
		for _, path := range []string{"/w", "/w/follows", "/w/same"} {
			expect(t, mode, now, path, map[string]string{"a m-1": wire.Yes, "a m-2": wire.Yes, "b m-1": wire.Yes, "b m-2": wire.No, "a m-3": wire.No, "own m-1": wire.No, "a ": wire.No})
		}
		expect(t, mode, now, "/w/same/deep", map[string]string{"a m-1": wire.No, "a m-2": wire.Asks, "a m-3": wire.No, "b m-1": wire.No, "a ": wire.No})
		expect(t, mode, now, "/w/other", map[string]string{"a m-1": wire.No, "a m-2": wire.No, "a m-7": wire.No, "own m-1": wire.No, "a ": wire.No})
		x := setting(mode, true)
		x.Accounts["later"] = false
		after := Fill(now, x)
		for i := range after {
			_, only := Only(after, &after[i])
			if beside := after[i].Path == "/x"; only == beside {
				t.Errorf("%s: %s is kept for some models: %v", mode, after[i].Path, only)
			} else if got := Level(&after[i], "later", "m-1"); !beside && got != wire.No {
				t.Errorf("%s: a later account in %s: %s", mode, after[i].Path, got)
			}
		}
		if !Same([]wire.Folder{*Find(list, "/x")}, []wire.Folder{*Find(now, "/x")}) {
			t.Errorf("%s: a folder beside it changed", mode)
		}
		// Without them only what follows goes along, and nobody gets more in it.
		alone, _ := chosen(t, list, s, "/w", tick, false, false)
		for _, path := range []string{"/w/same", "/w/same/deep", "/w/other"} {
			if !Alike([]wire.Folder{*Find(list, path)}, []wire.Folder{*Find(alone, path)}) {
				t.Errorf("%s: %s went along", mode, path)
			}
		}
		if covers := !more(Find(list, "/w/follows"), Find(alone, "/w/follows"), "a"); !covers {
			t.Errorf("%s: a folder that follows gives more", mode)
		}
	}
}

// Going back gives those with a tick all their models, and nobody else.
func TestEveryModelOpensNoClosedAccount(t *testing.T) {
	for _, mode := range modes {
		s := setting(mode, true)
		list := Fill([]wire.Folder{work(func(f *wire.Folder) {
			f.Who = map[string]wire.Rule{"a": every, "b": every, "c": {Use: wire.No}, "own": every}
			f.Set = map[string][]string{"a": {wire.Who}, "c": {wire.Who}}
		}), {Path: "/w/same", Sandbox: true}, {Path: "/w/other", Sandbox: true, Who: map[string]wire.Rule{"b": every, "c": {Use: wire.No}, "a": {Use: wire.No}, "own": {Use: wire.No}},
			Set: map[string][]string{"a": {wire.Who}, "b": {wire.Who}, "own": {wire.Who}}}}, s)
		list, _ = step(t, list, s, wire.Change{Folder: "/w", Account: "own", What: wire.Who, To: wire.Asks}, wire.Change{Folder: "/w/same", Account: "own", What: wire.Who, To: wire.Asks})
		// The own model keeps asking, because the choice came from elsewhere.
		kept, _ := chosen(t, list, s, "/w", picks{"a": {"m-1"}, "own": {"m-1"}}, true, true)
		back, err := Every(kept, "/w")
		if err != nil {
			t.Fatal(err)
		}
		in, err := EveryInside(kept, "/w")
		if err != nil {
			t.Fatal(err)
		}
		now, _ := step(t, kept, s, append(back, in...)...)
		x := setting(mode, true)
		x.Accounts["later"] = false
		now = Fill(now, x)
		for _, path := range []string{"/w", "/w/same"} {
			expect(t, mode, now, path, map[string]string{"a m-1": wire.Yes, "a m-2": wire.Yes, "b m-1": wire.No, "b ": wire.No, "c m-1": wire.No, "own m-1": wire.Asks, "own m-2": wire.Asks, "later m-1": wire.No})
			if _, only := Only(now, Find(now, path)); only {
				t.Errorf("%s: %s is still kept for some models", mode, path)
			}
		}
		if !Alike([]wire.Folder{*Find(Fill(kept, x), "/w/other")}, []wire.Folder{*Find(now, "/w/other")}) {
			t.Errorf("%s: a folder inside with other models changed", mode)
		}
	}
	// With no tick left there is nothing to give back.
	s := setting(wire.ModeAuto, true)
	none := Fill([]wire.Folder{{Path: "/w", Sandbox: true, Set: map[string][]string{"": {wire.Others}}}}, s)
	if may, only := Only(none, &none[0]); !only || len(may) != 0 {
		t.Fatalf("%v %v", may, only)
	}
	if out, err := Every(none, "/w"); err == nil {
		t.Errorf("%+v", out)
	}
}

// Nothing says "only these models" while something else can still get in.
func TestWhatIsNotOnlyTheseModels(t *testing.T) {
	never, one := wire.Rule{Use: wire.No}, map[string]map[string]string{"a": {"m-1": wire.Yes}}
	shut := func() map[string]wire.Rule {
		return map[string]wire.Rule{"a": never, "b": never, "c": never, "own": never}
	}
	others := map[string][]string{"": {wire.Others}}
	with := func(id, use string) map[string]wire.Rule {
		who := shut()
		who[id] = wire.Rule{Use: use}
		return who
	}
	without := shut()
	delete(without, "b")
	for name, x := range map[string]struct {
		list []wire.Folder
		only bool
	}{
		"it is":                        {[]wire.Folder{{Path: "/w", Who: shut(), Models: one, Set: others}}, true},
		"it follows one that is":       {[]wire.Folder{{Path: "/w", Who: shut(), Models: one}, {Path: "/", Who: shut(), Set: others}}, true},
		"later accounts may come":      {[]wire.Folder{{Path: "/w", Who: shut(), Models: one}}, false},
		"one asks first":               {[]wire.Folder{{Path: "/w", Who: with("b", wire.Asks), Models: one, Set: others}}, false},
		"one may":                      {[]wire.Folder{{Path: "/w", Who: with("b", ""), Models: one, Set: others}}, false},
		"nobody is in it":              {[]wire.Folder{{Path: "/w", Set: others}}, false},
		"nobody said something of one": {[]wire.Folder{{Path: "/w", Who: without, Models: one}, {Path: "/", Who: shut(), Set: others}}, false},
		"only one beside it is":        {[]wire.Folder{{Path: "/w", Who: shut(), Models: one}, {Path: "/x", Who: shut(), Set: others}}, false},
		"only one inside it is":        {[]wire.Folder{{Path: "/w", Who: shut(), Models: one}, {Path: "/w/in", Who: shut(), Set: others}}, false},
	} {
		may, only := Only(x.list, &x.list[0])
		if only != x.only || !only && may != nil {
			t.Errorf("%s: %v %v", name, may, only)
		}
	}
}

// Whatever the rules are: if the ticked models could work already, no step on the way
// gives anybody more, in no folder. After it nothing else can work there.
func TestNoStepOnTheWayGivesMore(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	tried, inner := 0, 0
	for i := range 800 {
		s := setting("", false)
		mode, list := Settle(made(r, s), s)
		if s = setting(mode, i%2 == 0); i%3 == 0 {
			s = setting(modes[r.IntN(3)], true)
		}
		list = Fill(list, s)
		if len(list) == 0 {
			continue
		}
		f, less, p := &list[r.IntN(len(list))], i%2 == 0, picks{}
		for _, id := range seats {
			for _, m := range []string{"m", "n"} {
				if l := Level(f, id, m); (l == wire.Yes || less && l == wire.Asks) && r.IntN(2) == 0 {
					p[id] = append(p[id], m)
				}
			}
		}
		if len(p) == 0 {
			continue
		}
		tried++
		now, wider := chosen(t, list, s, f.Path, p, less, true)
		if wider || Wider(list, now) {
			t.Fatalf("%d: %s for %v gives more:\n%s\n%s", i, f.Path, p, shown(list), shown(now))
		}
		x := setting(modes[r.IntN(3)], true)
		x.Accounts["later"] = false
		for _, g := range Fill(now, x) {
			if !Within(f.Path, g.Path) {
				continue
			}
			if g.Path != f.Path {
				inner++
			}
			for _, id := range append(slices.Clone(seats), "later") {
				for _, m := range []string{"m", "n", "later", ""} {
					was, got := wire.No, Level(&g, id, m)
					if id != "later" {
						was = Level(Find(list, g.Path), id, m)
					}
					if tick := slices.Contains(p[id], m); !tick && got != wire.No || Least(was, got) != got || tick && got != was {
						t.Fatalf("%d: %s with %q in %s: %s, and it was %s; ticked in %s: %v\n%s", i, id, m, g.Path, got, was, f.Path, p, shown(list))
					}
				}
			}
		}
	}
	if tried < 250 || inner < 150 {
		t.Errorf("it tests too little: %d and %d", tried, inner)
	}
}

// The history and a question say it in one line, and leave nothing out.
func TestDescribeOnlyTheseModels(t *testing.T) {
	s := setting(wire.ModeAuto, true)
	list := Fill([]wire.Folder{work(func(f *wire.Folder) { f.Always = nil })}, s)
	name := func(id string) string { return strings.ToUpper(id) }
	says := func(old, now []wire.Folder, want ...string) {
		t.Helper()
		if got := Describe(old, now, name); !slices.Equal(got, want) {
			t.Errorf("it says %q\nwant %q", got, want)
		}
	}
	two, _ := chosen(t, list, s, "/w", picks{"b": {"m-1"}, "a": {"m-2", "m-1"}}, false, false)
	says(list, two, "/w: only these models may work here, and no later one: A with m-1, A with m-2, B with m-1")
	says(two, two)
	one, _ := chosen(t, two, s, "/w", picks{"a": {"m-1"}}, true, false)
	says(two, one, "/w: only these models may work here, and no later one: A with m-1; before: A with m-1, A with m-2, B with m-1")
	back, err := Every(one, "/w")
	if err != nil {
		t.Fatal(err)
	}
	all, _ := step(t, one, s, back...)
	says(one, all, "/w: not only A with m-1 may work here any more; now: every model of A")
	// Whoever opens it in another way is named as well, with what differs from that.
	open, _ := step(t, one, s, wire.Change{Folder: "/w", Account: "b", What: wire.Who, To: wire.Asks}, wire.Change{Folder: "/w", Account: "b", Model: "m-2", What: wire.Who, To: wire.No})
	says(one, open, "/w: not only A with m-1 may work here any more; now: A with m-1, every model of B (asks first), B with m-1 (no), B with m-2 (no)")
	none, _ := step(t, one, s, wire.Change{Folder: "/w", Account: "a", Model: "m-1", What: wire.Who, To: wire.No})
	says(one, none, "/w: no model may work here, and no later one; before: A with m-1")
	// What is not about models still has its own lines.
	more, _ := step(t, two, s, wire.Change{Folder: "/w", Account: "a", What: wire.Net, To: wire.No})
	says(list, more, "/w: only these models may work here, and no later one: A with m-1, A with m-2, B with m-1", "/w: A may use the internet: yes → no")
}
