package rights

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// a, b and c are accounts; own is an own model.
func setting(mode string, chosen bool) Setting {
	return Setting{Mode: mode, Chosen: chosen, Accounts: map[string]bool{"a": false, "b": false, "c": false, "own": true}, Wide: func(p string) bool { return p == "/" }}
}

func rule(use, write, run, net, push string) wire.Rule {
	return wire.Rule{Use: use, Write: write, Run: run, Net: net, Push: push}
}

var (
	every  = rule("", wire.Yes, wire.Yes, wire.Yes, wire.Yes)
	first  = rule("", wire.Yes, wire.Yes, wire.Asks, wire.Asks) // as a folder begins
	hasIt  = map[string][]string{"a": {kinds.Any, kinds.Auto}}
	noRule = map[string][]string(nil)
)

func work(change func(*wire.Folder)) wire.Folder {
	f := wire.Folder{Path: "/w", Root: true, Sandbox: true, Direct: true, Who: map[string]wire.Rule{"a": every}, Always: map[string][]string{"a": {kinds.Any, kinds.Auto}}}
	if change != nil {
		change(&f)
	}
	return f
}

// The start of a computer that was there already. The names are those of the
// table in the plan.
func TestTheStart(t *testing.T) {
	inner := func(r wire.Rule, always ...string) wire.Folder {
		return wire.Folder{Path: "/w/in", Sandbox: true, Direct: true, Who: map[string]wire.Rule{"a": r}, Always: map[string][]string{"a": always}}
	}
	for name, x := range map[string]struct {
		list []wire.Folder
		mode string
		set  []map[string][]string // the marks of each folder
		goes map[string]bool       // whether commands of an account go on in a folder
	}{
		"a has it all in W": {list: []wire.Folder{work(func(f *wire.Folder) {
			for _, id := range []string{"b", "c", "own"} {
				f.Who[id], f.Always[id] = every, []string{kinds.Auto, kinds.Any}
			}
		})}, mode: wire.ModeAuto, set: []map[string][]string{noRule}, goes: map[string]bool{"a /w": true, "b /w": true}},
		"b has no": {list: []wire.Folder{work(func(f *wire.Folder) { f.Who["b"] = rule(wire.No, wire.Yes, wire.Yes, wire.Asks, wire.Asks) })},
			mode: wire.ModeAuto, set: []map[string][]string{{"b": {"account", "net", "push"}, "c": {"account", "write", "run", "net", "push"}, "own": {"account", "write", "run", "net", "push"}}}, goes: map[string]bool{"a /w": true, "b /w": false}},
		"a has it all in a folder in W too": {list: []wire.Folder{work(nil), inner(every, kinds.Any, kinds.Auto)},
			mode: wire.ModeAuto, set: []map[string][]string{{"b": {"account", "write", "run", "net", "push"}, "c": {"account", "write", "run", "net", "push"}, "own": {"account", "write", "run", "net", "push"}}, noRule}, goes: map[string]bool{"a /w": true, "a /w/in": true}},
		"commands ask in a folder in W": {list: []wire.Folder{work(nil), inner(rule("", wire.Yes, wire.Asks, wire.Yes, wire.Yes), kinds.Any, kinds.Auto)},
			mode: wire.ModeAuto, set: []map[string][]string{{"b": {"account", "write", "run", "net", "push"}, "c": {"account", "write", "run", "net", "push"}, "own": {"account", "write", "run", "net", "push"}}, {"a": {"run"}}}, goes: map[string]bool{"a /w": true, "a /w/in": false}},
		"a has auto mode without all commands": {list: []wire.Folder{work(func(f *wire.Folder) { f.Always["a"] = []string{kinds.Auto} })},
			mode: wire.ModeAsk, set: []map[string][]string{{"": {"place", "sandbox", "direct"}, "a": {"account", "net", "push"}}}, goes: map[string]bool{"a /w": false}},
		"pushing asks": {list: []wire.Folder{work(func(f *wire.Folder) { f.Who["a"] = rule("", wire.Yes, wire.Yes, wire.Yes, wire.Asks) })},
			mode: wire.ModeAsk, set: []map[string][]string{{"": {"place", "sandbox", "direct"}, "a": {"account", "net"}}}, goes: map[string]bool{"a /w": false}},
		"a has it all only in a folder in W": {list: []wire.Folder{{Path: "/w", Root: true, Sandbox: true}, inner(every, kinds.Any, kinds.Auto)},
			mode: wire.ModeAsk, set: []map[string][]string{noRule, {"": {"place", "sandbox", "direct"}, "a": {"account", "net", "push", "auto"}}}, goes: map[string]bool{"a /w": false, "a /w/in": true}},
		"nobody set anything": {list: []wire.Folder{{Path: "/w", Root: true, Sandbox: true, Who: map[string]wire.Rule{"own": first}}, {Path: "/w/in", Sandbox: true}},
			mode: wire.ModeAsk, set: []map[string][]string{noRule, noRule}},
		"without a work folder the outermost one counts": {list: []wire.Folder{work(func(f *wire.Folder) { f.Root = false })}, mode: wire.ModeAuto},
		"nothing is linked": {mode: wire.ModeAsk},
	} {
		s := setting("", false)
		mode, now := Settle(x.list, s)
		if mode != x.mode {
			t.Errorf("%s: it starts at %s", name, mode)
		}
		for i, want := range x.set {
			if got := now[i].Set; !same(got, want) {
				t.Errorf("%s: %s has the marks %v, want %v", name, now[i].Path, got, want)
			}
		}
		for at, want := range x.goes {
			id, p, _ := strings.Cut(at, " ")
			if f := Find(now, p); GoesOn(f, id) != want {
				t.Errorf("%s: %s goes on: %v", name, at, !want)
			}
		}
		s.Mode = mode
		if again := Keep(now, s); !Same(now, again) {
			t.Errorf("%s: other marks a second time:\n%+v\n%+v", name, now, again)
		}
		if again := Fill(now, s); !Same(now, again) {
			t.Errorf("%s: filling in changes it:\n%+v\n%+v", name, now, again)
		}
	}
}

// Who asked first, or was not set, still asks before it begins.
func TestWhoAskedStillAsks(t *testing.T) {
	_, now := Settle([]wire.Folder{work(func(f *wire.Folder) { f.Who["b"] = rule(wire.Asks, wire.Yes, wire.Yes, wire.Yes, wire.Yes) })}, setting("", false))
	for _, mode := range []string{wire.ModeAuto, wire.ModeAsk, wire.ModeSandbox} {
		list := Fill(now, setting(mode, true))
		for id, want := range map[string]string{"a": wire.Yes, "b": wire.Asks, "c": wire.Asks} {
			if got := Level(&list[0], id, "m"); mode != wire.ModeAsk && got != want {
				t.Errorf("%s: %s: %s", mode, id, got)
			}
		}
	}
}

// What the setting gives where nobody set anything.
func TestWhatTheSettingGives(t *testing.T) {
	for mode, want := range map[string]struct {
		direct, use, files, net string
		goes                    bool
	}{
		wire.ModeAuto: {wire.Yes, wire.Yes, wire.Yes, wire.Yes, true}, wire.ModeAsk: {wire.No, wire.Asks, wire.Yes, wire.Asks, false}, wire.ModeSandbox: {wire.No, wire.Yes, wire.Yes, wire.Yes, false},
		"": {wire.No, wire.Asks, wire.Yes, wire.Asks, false}, "something new": {wire.No, wire.Asks, wire.Yes, wire.Asks, false},
	} {
		list := Fill([]wire.Folder{{Path: "/w", Sandbox: true, Known: map[string][]string{"a": {"old"}}}, {Path: "/"}}, setting(mode, true))
		f := &list[0]
		r := Of(f, "a")
		if !f.Sandbox || yesNo(f.Direct) != want.direct || use(r) != want.use || r.Write != want.files || r.Run != want.files || r.Net != want.net || r.Push != want.net || GoesOn(f, "a") != want.goes || len(f.Always[""]) > 0 || f.Set != nil {
			t.Errorf("%q gives %+v", mode, f)
		}
		if got := Level(f, "a", "new"); got != want.use {
			t.Errorf("%q: a model that comes later: %s", mode, got)
		}
		if home := Of(&list[1], "a"); mode == wire.ModeAsk && (home.Write != wire.Asks || home.Run != wire.Asks) {
			t.Errorf("a whole disk: %+v", home)
		}
	}
	// Before the click a folder stays as it is, and an account that is new asks.
	was := []wire.Folder{{Path: "/w", Sandbox: true, Who: map[string]wire.Rule{"a": first}}}
	if now := Fill(was, setting(wire.ModeAuto, false)); !Same(was, now) {
		t.Errorf("before the click: %+v", now)
	}
}

func TestAFolderFollowsWhatWasSetAroundIt(t *testing.T) {
	s := setting(wire.ModeAuto, true)
	list := Fill([]wire.Folder{{Path: "/w"}, {Path: "/w/in"}, {Path: "/w/in/deep"}, {Path: "/x"}}, s)
	change := func(c wire.Change) {
		t.Helper()
		now, _, err := Apply(list, c)
		if err != nil {
			t.Fatal(err)
		}
		list = Loosen(Fill(now, s), s, c)
	}
	says := func(p, what string) string { return level(Find(list, p), "b", what) }
	change(wire.Change{Folder: "/w/in", Account: "b", What: wire.Net, To: wire.Asks})
	if says("/w", wire.Net) != wire.Yes || says("/w/in/deep", wire.Net) != wire.Asks || GoesOn(Find(list, "/w/in/deep"), "b") || !GoesOn(Find(list, "/w/in"), "a") {
		t.Errorf("a right of the folder between: %+v", list)
	}
	change(wire.Change{Folder: "/w", What: wire.Direct, To: wire.No})
	if Find(list, "/w/in/deep").Direct || !Find(list, "/x").Direct {
		t.Errorf("a place: %+v", list)
	}
	// Without the folder between, those in it keep what they had from there.
	change(wire.Change{Folder: "/w/in", What: wire.Link, To: wire.No})
	if says("/w/in/deep", wire.Net) != wire.Asks || !Marked(Find(list, "/w/in/deep"), "b", wire.Net) {
		t.Errorf("after unlinking: %+v", list)
	}
	// A yes that says the same as the setting is no rule any more.
	change(wire.Change{Folder: "/w/in/deep", Account: "b", What: wire.Net, To: wire.Yes})
	change(wire.Change{Folder: "/w", What: wire.Direct, To: wire.Yes})
	for _, f := range list {
		if f.Set != nil {
			t.Errorf("%s still has %v", f.Path, f.Set)
		}
	}
}

func TestTakingARuleAway(t *testing.T) {
	s := setting(wire.ModeAuto, true)
	start, _, _ := Apply(Fill([]wire.Folder{{Path: "/w"}, {Path: "/w/in"}}, s), wire.Change{Folder: "/w/in", Account: "b", What: wire.Who, To: wire.No})
	start, _, _ = Apply(start, wire.Change{Folder: "/w/in", What: wire.Others, To: wire.Yes})
	start, _, _ = Apply(start, wire.Change{Folder: "/w/in", What: wire.Direct, To: wire.No})
	start, _, _ = Apply(start, wire.Change{Folder: "/w/in", Account: "a", Model: "big", What: wire.Who, To: wire.No})
	start = Fill(start, s)
	for what, c := range map[string]wire.Change{"one": {Account: "b", What: wire.Who}, "the place": {What: wire.Place}, "for others": {What: wire.Others}, "all": {What: wire.Rules}} {
		c.Folder = "/w/in"
		now, wider, err := Apply(start, c)
		if err != nil || !wider {
			t.Fatalf("%s: %v %v", what, wider, err)
		}
		f := &Fill(now, s)[1]
		if b := Level(f, "b", ""); (b == wire.Yes) != (what != "the place") {
			t.Errorf("%s: b: %s", what, b)
		}
		if f.Direct != (what == "the place" || what == "all") || Marked(f, "", wire.Others) != (what == "one" || what == "the place") || (Level(f, "a", "big") == wire.No) == (what == "all") {
			t.Errorf("%s: %+v", what, f)
		}
		if what == "all" && f.Set != nil {
			t.Errorf("still has %v", f.Set)
		}
	}
	for _, c := range []wire.Change{{What: wire.Rules, To: wire.No}, {What: wire.Place, To: wire.Yes}, {Account: "b", What: wire.Auto, To: wire.Yes}, {What: wire.Repo, Repo: "me/x"}, {What: wire.Direct}} {
		c.Folder = "/w/in"
		if _, _, err := Apply(start, c); err == nil {
			t.Errorf("%+v goes", c)
		}
	}
}

// With the switch on everybody may ask for the desktop, also who comes later,
// but not where a person set never. That stays when the switch goes off and on.
func TestTheDesktopFollowsItsSwitch(t *testing.T) {
	for _, mode := range []string{wire.ModeAuto, wire.ModeAsk, wire.ModeSandbox} {
		for _, chosen := range []bool{true, false} {
			s := setting(mode, chosen)
			list := Fill([]wire.Folder{{Path: "/w", Sandbox: true}, {Path: "/w/never", Sandbox: true}, {Path: "/w/never/in", Sandbox: true}}, s)
			is := func(when, account string, want ...string) {
				t.Helper()
				list = Fill(list, s)
				for i, l := range want {
					if got := level(&list[i], account, wire.Desk); got != l {
						t.Errorf("%s, confirmed %v, %s: %s has %s in %s", mode, chosen, when, account, got, list[i].Path)
					}
				}
			}
			is("off", "a", wire.No, wire.No, wire.No)
			now, _, err := Apply(list, wire.Change{Folder: "/w/never", Account: "a", What: wire.Desk, To: wire.No})
			if err != nil {
				t.Fatal(err)
			}
			list = now
			for range 2 {
				s.Desk = true
				is("on", "a", wire.Asks, wire.No, wire.No)
				is("on", "b", wire.Asks, wire.Asks, wire.Asks)
				if Marked(&list[0], "a", wire.Desk) || Marked(&list[0], "b", wire.Desk) {
					t.Errorf("%s: the switch is a rule of a folder", mode)
				}
				s.Desk = false
				is("off again", "a", wire.No, wire.No, wire.No)
				is("off again", "b", wire.No, wire.No, wire.No)
			}
			s.Desk, s.Accounts["later"] = true, false
			list = append(list, wire.Folder{Path: "/w/new"})
			is("on", "later", wire.Asks, wire.Asks, wire.Asks, wire.Asks)
		}
	}
	// A list from before there were marks says no to who was never asked about.
	s := setting("", false)
	s.Desk = true
	mode, list := Settle([]wire.Folder{{Path: "/w", Who: map[string]wire.Rule{"a": every}}}, s)
	s.Mode = mode
	if list = Fill(list, s); level(&list[0], "a", wire.Desk) != wire.Asks {
		t.Errorf("after an update: %s", shown(list))
	}
}

// With the switch off no setting gives the desktop to anybody. What a person set
// follows in the folders in it, and taking it away takes it from all of them.
func TestTheDesktopIsARuleOfAFolder(t *testing.T) {
	for _, mode := range []string{wire.ModeAuto, wire.ModeAsk, wire.ModeSandbox} {
		s := setting(mode, true)
		list := Fill([]wire.Folder{{Path: "/w"}, {Path: "/w/in"}, {Path: "/w/own"}}, s)
		step := func(folder, to string, more bool, want ...string) {
			t.Helper()
			c := wire.Change{Folder: folder, Account: "a", What: wire.Desk, To: to}
			now, _, err := Apply(list, c)
			if err != nil {
				t.Fatal(err)
			}
			now = Loosen(Fill(now, s), s, c)
			if got := Wider(list, now); got != more {
				t.Errorf("%s: %s in %s gives more: %v", mode, to, folder, got)
			}
			list = now
			for i, l := range want {
				if got := level(&list[i], "a", wire.Desk); got != l || level(&list[i], "b", wire.Desk) != wire.No {
					t.Errorf("%s: after %q in %s: %s in %s", mode, to, folder, got, list[i].Path)
				}
			}
		}
		step("/w/own", wire.No, false, wire.No, wire.No, wire.No)
		step("/w", wire.Asks, true, wire.Asks, wire.Asks, wire.No)
		step("/w/in", wire.Asks, false, wire.Asks, wire.Asks, wire.No)
		if Marked(&list[1], "a", wire.Desk) {
			t.Errorf("%s: what is the same is a rule", mode)
		}
		step("/w/own", "", true, wire.Asks, wire.Asks, wire.Asks)
		step("/w", wire.No, false, wire.No, wire.No, wire.No)
		if _, _, err := Apply(list, wire.Change{Folder: "/w", Account: "a", What: wire.Desk, To: wire.Yes}); err == nil {
			t.Errorf("%s: it goes on by itself", mode)
		}
	}
}

// A folder that is only for some accounts stays that for one that comes later.
func TestAFolderForSomeAccounts(t *testing.T) {
	only := func(root bool) []wire.Folder {
		w := work(func(f *wire.Folder) { f.Root = root })
		return []wire.Folder{w, {Path: "/w/p", Sandbox: true, Direct: true, Who: map[string]wire.Rule{"a": every, "b": {Use: wire.No}, "c": {Use: wire.No}, "own": {Use: wire.No}}, Always: hasIt}}
	}
	for _, root := range []bool{true, false} {
		_, now := Settle(only(root), setting("", false))
		if !Marked(&now[1], "", wire.Others) || Marked(&now[0], "", wire.Others) {
			t.Fatalf("the marks: %v and %v", now[0].Set, now[1].Set)
		}
		for _, mode := range []string{wire.ModeAuto, wire.ModeAsk, wire.ModeSandbox} {
			for _, chosen := range []bool{false, true} {
				s := setting(mode, chosen)
				s.Accounts["later"] = false
				list := Fill(now, s)
				for id, want := range map[string]string{"a": wire.Yes, "b": wire.No, "own": wire.No, "later": wire.No} {
					if got := Level(&list[1], id, "m"); got != want {
						t.Errorf("%s: %s: %s", mode, id, got)
					}
				}
				if got := Level(&list[0], "later", "m"); (got == wire.Yes) != (chosen && mode != wire.ModeAsk) {
					t.Errorf("%s: a new account elsewhere: %s", mode, got)
				}
			}
		}
	}
	// One that asks is not kept out, so then it is no such folder.
	list := only(true)
	list[1].Who["c"] = wire.Rule{Use: wire.Asks}
	if _, now := Settle(list, setting("", false)); Marked(&now[1], "", wire.Others) {
		t.Error("a folder where one asks")
	}
}

// made gives a random list from before there was a setting.
func made(r *rand.Rand, s Setting) []wire.Folder {
	levels := []string{wire.Yes, wire.Yes, wire.Yes, wire.Asks, wire.No, ""}
	some := func(from ...string) string { return from[r.IntN(len(from))] }
	list := []wire.Folder{}
	for _, p := range []string{"/w", "/w/a", "/w/a/b", "/w/a/b/c", "/w/d", "/x", "/"} {
		if r.IntN(3) == 0 {
			continue
		}
		f := wire.Folder{Path: p, Direct: r.IntN(3) > 0, Local: r.IntN(8) == 0, Who: map[string]wire.Rule{}, Models: map[string]map[string]string{}, Known: map[string][]string{}, Always: map[string][]string{}}
		f.Sandbox = !f.Direct || r.IntN(4) > 0
		for _, id := range slices.Sorted(maps.Keys(s.Accounts)) { // so that a seed gives the same each time
			switch r.IntN(5) {
			case 0:
				continue
			case 1, 2:
				f.Who[id], f.Always[id] = every, []string{kinds.Auto, kinds.Any}
			default:
				f.Who[id] = rule(some("", "", wire.Asks, wire.No), some(levels...), some(levels...), some(levels...), some(levels...))
				if r.IntN(2) == 0 {
					f.Always[id] = append(f.Always[id], kinds.Any)
				}
				if r.IntN(2) == 0 {
					f.Always[id] = append(f.Always[id], kinds.Auto)
				}
			}
			if x, in := f.Who[id]; in {
				x.Desk = some("", "", wire.Asks)
				f.Who[id] = x
			}
			if r.IntN(4) == 0 {
				f.Models[id] = map[string]string{"m": some(wire.Yes, wire.Asks, wire.No)}
			}
			if r.IntN(3) == 0 {
				f.Known[id] = []string{"m"}
			}
		}
		list = append(list, f)
	}
	if len(list) > 0 && r.IntN(2) == 0 {
		list[0].Root = true
	}
	return list
}

func shown(list []wire.Folder) string {
	out := []string{}
	for _, f := range list {
		b, _ := json.Marshal(f)
		out = append(out, string(b))
	}
	return strings.Join(out, "\n")
}

// Whatever was there: nobody gets more by the start, and what is on no is still
// on no under each choice.
func TestNobodyGetsMoreByTheStart(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	modes := map[string]int{}
	for i := range 4000 {
		was := made(r, setting("", false))
		s := setting("", false)
		mode, now := Settle(was, s)
		modes[mode]++
		s.Mode = mode
		if again := Fill(now, s); !Same(again, now) {
			t.Fatalf("%d: filling in changes it:\n%s\n%s", i, shown(now), shown(again))
		}
		if more := gained(was, now, s); more != "" {
			t.Fatalf("%d: %s:\n%s\n%s", i, more, shown(was), shown(now))
		}
		for _, mode := range []string{wire.ModeAuto, wire.ModeAsk, wire.ModeSandbox, wire.ModeAuto} {
			now = Fill(now, setting(mode, true))
			if more := opened(was, now, s); more != "" {
				t.Fatalf("%d: under %s: %s:\n%s\n%s", i, mode, more, shown(was), shown(now))
			}
		}
	}
	if modes[wire.ModeAuto] < 200 || modes[wire.ModeAsk] < 200 {
		t.Errorf("it tests too little: %v", modes)
	}
}

// before says whether something went on by itself in a folder before there was
// a setting. Auto mode answered what was on ask.
func before(f *wire.Folder, id, what string) bool {
	l := level(f, id, what)
	return l == wire.Yes || l == wire.Asks && slices.Contains(f.Always[id], kinds.Auto)
}

// gained names what an account got that asked, or was refused, before.
func gained(was, now []wire.Folder, s Setting) string {
	for i := range now {
		old, f := &was[i], &now[i]
		if f.Direct && !old.Direct || f.Sandbox && !old.Sandbox || old.Local && !f.Local {
			return "a place in " + f.Path
		}
		for id := range s.Accounts {
			for _, model := range []string{"", "m", "later"} {
				if a, b := Level(old, id, model), Level(f, id, model); Least(a, b) != b {
					return fmt.Sprintf("%s with %q in %s: %s, was %s", id, model, f.Path, b, a)
				}
			}
			for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push} {
				if a, b := level(old, id, what), level(f, id, what); a != b && (a == wire.No || a == "" || !before(old, id, what)) {
					return fmt.Sprintf("%s: %s in %s: %s, was %s", id, what, f.Path, b, a)
				}
			}
			if a, b := level(old, id, wire.Desk), level(f, id, wire.Desk); a != b {
				return fmt.Sprintf("%s: the desktop in %s: %s, was %s", id, f.Path, b, a)
			}
			if GoesOn(f, id) && !(slices.Contains(old.Always[id], kinds.Any) && level(old, id, wire.Run) != wire.Asks && level(old, id, wire.Write) != wire.Asks) {
				return id + " goes on in " + f.Path
			}
			if slices.Contains(f.Always[id], kinds.Any) != slices.Contains(old.Always[id], kinds.Any) {
				return id + " has all commands in " + f.Path
			}
		}
	}
	return ""
}

// opened names what was on no and is not any more, or where direct work was off
// and is on.
func opened(was, now []wire.Folder, s Setting) string {
	for i := range now {
		old, f := &was[i], &now[i]
		if old.Local && !f.Local {
			return "it goes to GitHub: " + f.Path
		}
		for id := range s.Accounts {
			for _, what := range []string{wire.Who, wire.Write, wire.Run, wire.Net, wire.Push} {
				if a := level(old, id, what); a == wire.No && level(f, id, what) != wire.No {
					return id + ": " + what + " in " + path.Base(f.Path)
				}
			}
			if a, b := level(old, id, wire.Desk), level(f, id, wire.Desk); a != b {
				return id + ": the desktop in " + f.Path + ": " + b
			}
			if Level(old, id, "m") == wire.No && Level(f, id, "m") != wire.No {
				return id + ": a model in " + f.Path
			}
		}
	}
	return ""
}

// Where sessions work, in lists from before Ask first gave direct work: an app
// that comes later changes nothing, whether the setting was confirmed or not.
// Only the press does, and never where a folder has a rule. An app from before
// that starts on what is there then gives no more than it did.
func TestAskFirstGivesDirectWorkOnlyAfterThePress(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	places := func(list []wire.Folder) (out []string) {
		for _, f := range list {
			out = append(out, fmt.Sprint(f.Path, " ", f.Sandbox, " ", f.Direct))
		}
		return out
	}
	opened, ruled, onward, inner := 0, 0, 0, 0
	for i := range 2000 {
		s := setting("", false)
		mode, list := Settle(made(r, s), s)
		if s.Mode = mode; i%4 > 0 {
			s = setting([]string{wire.ModeAuto, wire.ModeAsk, wire.ModeSandbox}[i%4-1], true)
			list = Fill(list, s)
		}
		// Rules that a person made since, also where only the sandbox was allowed.
		for range r.IntN(4) {
			if len(list) == 0 {
				break
			}
			in, id := list[r.IntN(len(list))].Path, []string{"a", "b", "own"}[r.IntN(3)]
			changes := []wire.Change{{What: wire.Always, Allow: kinds.Auto, To: wire.Yes}}
			for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push} {
				changes = append(changes, wire.Change{What: what, To: wire.Yes})
			}
			if r.IntN(3) == 0 {
				changes = append(changes, wire.Change{What: wire.Who, To: wire.No})
			}
			if r.IntN(3) == 0 {
				changes = append(changes, wire.Change{What: wire.Who, Model: "m", To: wire.Yes})
			}
			for _, c := range changes {
				c.Folder, c.Account = in, id
				now, _, err := Apply(list, c)
				if err != nil {
					t.Fatal(err)
				}
				list = Loosen(Fill(now, s), s, c)
			}
		}
		for _, p := range []string{"/w/a/b/c/later", "/later"} { // linked later, with less than the setting could give
			f := wire.Folder{Path: p, Sandbox: true, Who: map[string]wire.Rule{}}
			now := Fill(append(Clone(list), f), s)
			got, up := Find(now, p), source(now, &f, "", wire.Place)
			want := s.Chosen && s.Mode == wire.ModeAuto
			if up != nil && s.Mode != wire.ModeSandbox {
				want = Marked(up, "", wire.Direct)
			}
			if got.Direct != want {
				t.Fatalf("%d: %s in %+v: direct %v\n%s", i, p, s.Mode, got.Direct, shown(now))
			}
		}
		if again := Fill(list, s); !Same(again, list) {
			t.Fatalf("%d: the update changes it:\n%s\n%s", i, shown(list), shown(again))
		}
		press, before := setting(wire.ModeAsk, true), Fill(list, setting(wire.ModeAsk, true))
		press.Direct = true
		now := Fill(list, press)
		shows := Goes(now, []string{"a", "b", "c", "own"})
		for j := range now {
			f, was := &now[j], &before[j]
			if up := RuleOf(now, f, "", wire.Place); up != nil {
				if ruled++; f.Direct != Marked(up, "", wire.Direct) || f.Sandbox != Marked(up, "", wire.Sandbox) {
					t.Fatalf("%d: the rule of %s is gone in %s:\n%s", i, up.Path, f.Path, shown(now))
				}
			} else if opened++; !f.Direct || !f.Sandbox || was.Direct {
				t.Fatalf("%d: %s: direct %v, was %v", i, f.Path, f.Direct, was.Direct)
			}
			for id := range press.Accounts {
				for _, what := range marks {
					if a, b := level(was, id, what), level(f, id, what); a != b {
						t.Fatalf("%d: the press gives more than a place: %s, %s in %s: %s, was %s", i, id, what, f.Path, b, a)
					}
				}
				// The list that a person sees has all whose commands go on, and nobody else.
				r, in := f.Who[id]
				goes := in && f.Direct && slices.Contains(f.Always[id], kinds.Auto) && r.Write == wire.Yes && r.Run == wire.Yes && r.Net != wire.Asks && r.Push != wire.Asks // a no there is no question
				goes = goes && (r.Use != wire.No || f.Models[id]["m"] == wire.Yes || f.Models[id]["m"] == wire.Asks)
				if at := slices.IndexFunc(shows, func(x Onward) bool { return x.Folder == f.Path }); goes != (at >= 0 && slices.Contains(shows[at].Accounts, id)) {
					t.Fatalf("%d: commands of %s go on in %s: %v, and it shows %+v", i, id, f.Path, goes, shows)
				}
				if goes {
					if onward++; RuleOf(now, f, id, wire.Auto) == nil {
						t.Fatalf("%d: commands of %s go on in %s without a rule", i, id, f.Path)
					}
					if !Marked(f, id, wire.Auto) {
						inner++
					}
				}
			}
		}
		if older := Fill(now, setting(wire.ModeAsk, true)); !slices.Equal(places(older), places(before)) {
			t.Fatalf("%d: back to an older app:\n%q\n%q", i, places(before), places(older))
		}
	}
	if opened < 200 || ruled < 200 || onward < 200 || inner < 50 {
		t.Errorf("it tests too little: %d opened, %d with a rule, %d go on, %d of those by the folder around it", opened, ruled, onward, inner)
	}
}

// An older server or app reads the list as it was, as all that counts is in it.
func TestAnOlderReaderKnowsTheList(t *testing.T) {
	type older struct {
		Path    string                       `json:"path"`
		Sandbox bool                         `json:"sandbox"`
		Direct  bool                         `json:"direct"`
		Who     map[string]wire.Rule         `json:"who"`
		Models  map[string]map[string]string `json:"models"`
		Always  map[string][]string          `json:"always"`
	}
	_, now := Settle([]wire.Folder{work(func(f *wire.Folder) { f.Who["b"] = wire.Rule{Use: wire.No} }), {Path: "/w/in", Sandbox: true}}, setting("", false))
	now = Fill(now, setting(wire.ModeAuto, true))
	b, err := json.Marshal(now)
	if err != nil {
		t.Fatal(err)
	}
	var old []older
	if err := json.Unmarshal(b, &old); err != nil {
		t.Fatal(err)
	}
	for i, x := range old {
		f := wire.Folder{Path: x.Path, Sandbox: x.Sandbox, Direct: x.Direct, Who: x.Who, Models: x.Models, Always: x.Always}
		for _, id := range []string{"a", "b", "c", "own"} {
			for _, what := range marks {
				if level(&f, id, what) != level(&now[i], id, what) {
					t.Errorf("%s: %s: %s", x.Path, id, what)
				}
			}
			if _, in := x.Who[id]; !in {
				t.Errorf("%s: %s is not in the list", x.Path, id)
			}
		}
		if f.Direct != now[i].Direct || f.Sandbox != now[i].Sandbox {
			t.Errorf("the places of %s", x.Path)
		}
	}
	// And an older app gives a list without marks.
	var from []wire.Folder
	if err := json.Unmarshal([]byte(`[{"path":"/w","sandbox":true,"direct":false,"who":{}}]`), &from); err != nil || from[0].Set != nil {
		t.Errorf("%+v %v", from, err)
	}
}

// A change from elsewhere never makes commands go on by themselves.
func TestANoFromElsewhereLetsNothingGo(t *testing.T) {
	s := setting(wire.ModeAuto, true)
	list := Fill([]wire.Folder{{Path: "/w"}}, s)
	asks, _, _ := Apply(list, wire.Change{Folder: "/w", Account: "a", What: wire.Push, To: wire.Asks})
	asks = Fill(asks, s)
	no, _, _ := Apply(asks, wire.Change{Folder: "/w", Account: "a", What: wire.Push, To: wire.No})
	no = Fill(no, s)
	if GoesOn(&asks[0], "a") || !GoesOn(&no[0], "a") {
		t.Fatal("this test tests nothing")
	}
	if held := Fill(Hold(asks, no), s); GoesOn(&held[0], "a") || Of(&held[0], "a").Push != wire.No {
		t.Errorf("%+v", held)
	}
}

// What another device takes away always arrives: it never counts as more,
// whatever was there.
func TestANoFromElsewhereArrives(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	held := 0
	for i := range 1200 {
		s := setting("", false)
		mode, list := Settle(made(r, s), s)
		s.Mode = mode
		if i%4 > 0 {
			s = setting([]string{wire.ModeAuto, wire.ModeAsk, wire.ModeSandbox}[i%4-1], true)
			list = Fill(list, s)
		}
		if len(list) == 0 {
			continue
		}
		if Wider(list, list) {
			t.Fatalf("%d: it is more than itself:\n%s", i, shown(list))
		}
		f := list[r.IntN(len(list))]
		for id := range s.Accounts {
			changes := []wire.Change{{What: wire.Who, To: wire.No}, {What: wire.Who, Model: "m", To: wire.No}, {What: wire.Always, Allow: kinds.Auto, To: wire.No}, {What: wire.Always, Allow: kinds.Any, To: wire.No}}
			for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push} {
				changes = append(changes, wire.Change{What: what, To: wire.No})
			}
			for _, c := range changes {
				c.Folder, c.Account = f.Path, id
				now, wider, err := Apply(list, c)
				if err != nil {
					t.Fatal(err)
				}
				now = Loosen(Fill(now, s), s, c)
				if Wider(list, now) {
					held++
				}
				if now = Hold(list, now); wider || Wider(list, now) || ReadsMore(list, now, s.Accounts) {
					t.Fatalf("%d: %+v counts as more:\n%s\n%s", i, c, shown(list), shown(now))
				}
				if g := Find(now, f.Path); c.What == wire.Who && Level(g, id, c.Model) != wire.No || field(&wire.Rule{}, c.What) != nil && level(g, id, c.What) != wire.No {
					t.Fatalf("%d: %+v did not arrive:\n%s", i, c, shown(now))
				}
			}
		}
	}
	if held < 100 {
		t.Errorf("it tests too little: %d", held)
	}
}

// A level that is not known counts as no, and is no more than itself.
func TestALevelThatIsNotKnown(t *testing.T) {
	odd := []wire.Folder{{Path: "/w", Sandbox: true, Who: map[string]wire.Rule{"a": {Net: "sometimes"}, "b": every}}}
	no, _, err := Apply(odd, wire.Change{Folder: "/w", Account: "b", What: wire.Who, To: wire.No})
	if err != nil || Wider(odd, odd) || Wider(odd, no) {
		t.Errorf("a no for another account counts as more: %v", err)
	}
	if yes, _, _ := Apply(odd, wire.Change{Folder: "/w", Account: "a", What: wire.Net, To: wire.Yes}); !Wider(odd, yes) {
		t.Error("a yes does not count as more")
	}
}
