package rights

import (
	"encoding/json"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

func list() []wire.Folder {
	return []wire.Folder{{Path: "/a", Sandbox: true, Who: map[string]wire.Rule{"x": {Write: wire.Asks, Run: wire.Asks, Net: wire.No, Push: wire.No}, "z": Default},
		Models: map[string]map[string]string{"z": {"big": wire.No}}}}
}

func TestWhatIsWider(t *testing.T) {
	for _, c := range []struct {
		change wire.Change
		wider  bool
	}{
		{wire.Change{What: wire.Write, Account: "x", To: wire.Yes}, true},
		{wire.Change{What: wire.Write, Account: "x", To: wire.Asks}, false},
		{wire.Change{What: wire.Write, Account: "x", To: wire.No}, false},
		{wire.Change{What: wire.Net, Account: "x", To: wire.Asks}, true},
		{wire.Change{What: wire.Who, Account: "y", To: wire.Yes}, true},
		{wire.Change{What: wire.Who, Account: "x", To: wire.Yes}, false},
		{wire.Change{What: wire.Who, Account: "x", To: wire.No}, false},
		{wire.Change{What: wire.Who, Account: "x", To: wire.Asks}, false},
		{wire.Change{What: wire.Who, Account: "y", To: wire.Asks}, false}, // that is how it was
		{wire.Change{What: wire.Who, Account: "x", Model: "small", To: wire.No}, false},
		{wire.Change{What: wire.Who, Account: "y", Model: "small", To: wire.Yes}, true},
		{wire.Change{What: wire.Who, Account: "z", Model: "big", To: wire.Asks}, true},
		{wire.Change{What: wire.Who, Account: "z", Model: "big", To: ""}, true}, // goes back to the yes of its account
		{wire.Change{What: wire.Direct, To: wire.Yes}, true},
		{wire.Change{What: wire.Link, Folder: "/b", To: wire.Yes}, true},
		{wire.Change{What: wire.Link, To: wire.No}, false},
	} {
		if c.change.Folder == "" {
			c.change.Folder = "/a"
		}
		if _, wider, err := Apply(list(), c.change); err != nil || wider != c.wider {
			t.Errorf("%+v: %v %v", c.change, wider, err)
		}
	}
	both := list()
	both[0].Direct = true
	if _, wider, err := Apply(both, wire.Change{Folder: "/a", What: wire.Sandbox, To: wire.No}); err != nil || !wider {
		t.Error("taking the wall away does not count as wider: ", err)
	}
}

func TestWhatCannotBe(t *testing.T) {
	for _, c := range []wire.Change{
		{Folder: "/a", What: wire.Who, To: ""},
		{Folder: "/a", What: wire.Link, To: ""},
		{Folder: "/a", What: wire.Write, Account: "x", To: "always"},
		{Folder: "/a", What: "everything", Account: "x", To: wire.Yes},
		{Folder: "/a", What: wire.Direct, To: wire.Asks},
		{Folder: "/a", What: wire.Sandbox, To: wire.No},
		{Folder: "/b", What: wire.Direct, To: wire.Yes},
		{What: wire.Link, To: wire.Yes},
	} {
		if out, _, err := Apply(list(), c); err == nil {
			t.Errorf("%+v gives %+v", c, out)
		}
	}
	old := list()
	Apply(old, wire.Change{Folder: "/a", What: wire.Who, Account: "x", To: wire.No})
	if !Same(old, list()) {
		t.Error("a change shows in the old list")
	}
}

// Without rules of its own a person decides everything, and "ask first" must
// not quietly give more than that.
func TestAskFirstGivesNoOtherRights(t *testing.T) {
	out, wider, err := Apply(list(), wire.Change{Folder: "/a", What: wire.Who, Account: "new", To: wire.Asks})
	if r := out[0].Who["new"]; err != nil || wider || r.Write != wire.Asks || r.Run != wire.Asks {
		t.Errorf("%+v %v %v", r, wider, err)
	}
}

func TestLevel(t *testing.T) {
	f := &wire.Folder{Who: map[string]wire.Rule{"yes": Default, "no": {Use: wire.No}, "ask": {Use: wire.Asks}, "odd": {Use: "always"}},
		Models: map[string]map[string]string{"yes": {"m-2": wire.No}, "no": {"m-1": wire.Yes}},
		Known:  map[string][]string{"yes": {"m-1", "m-2"}, "ask": {"m-1"}}}
	for _, c := range []struct{ account, model, want string }{
		{"yes", "m-1", wire.Yes}, {"yes", "m-2", wire.No}, {"yes", "m-3", wire.Asks}, {"yes", "", wire.Asks},
		{"no", "m-1", wire.Yes}, {"no", "m-3", wire.No}, {"no", "", wire.No},
		{"ask", "m-1", wire.Asks}, {"ask", "m-3", wire.Asks}, {"odd", "m-1", wire.No}, {"new", "m-1", wire.Asks},
	} {
		if got := Level(f, c.account, c.model); got != c.want {
			t.Errorf("%s with %q: %s, want %s", c.account, c.model, got, c.want)
		}
	}
	if !Ever(f, "no") || Ever(f, "odd") {
		t.Error("Ever")
	}
}

func TestDescribe(t *testing.T) {
	now, _, _ := Apply(list(), wire.Change{Folder: "/a", What: wire.Net, Account: "x", To: wire.Yes})
	got := Describe(list(), now, func(id string) string { return "Seat " + id })
	if !slices.Equal(got, []string{"/a: Seat x may use the internet: no → yes"}) {
		t.Errorf("%q", got)
	}
	if got := Describe(list(), nil, func(id string) string { return id }); !slices.Equal(got, []string{"/a: not linked any more"}) {
		t.Errorf("%q", got)
	}
}

// What may always go on in a project counts for all accounts and folders, and
// nothing else can be approved for all accounts.
func TestAProjectForEveryAccount(t *testing.T) {
	from := []wire.Folder{{Path: "/a", Sandbox: true, Who: map[string]wire.Rule{}}, {Path: "/a/b", Sandbox: true, Who: map[string]wire.Rule{}}, {Path: "/c", Sandbox: true, Who: map[string]wire.Rule{}}}
	always := func(folder, account, kind, to string) wire.Change {
		return wire.Change{Folder: folder, Account: account, What: wire.Always, Allow: kind, To: to}
	}
	for _, c := range []wire.Change{always("/a", "x", "land me/shop", wire.Yes), always("/a", "", "*", wire.Yes), always("/a", "", "auto", wire.Yes), always("/a", "", "land ", wire.Yes), always("/a", "", "", wire.No)} {
		if _, _, err := Apply(from, c); err == nil {
			t.Errorf("%+v goes", c)
		}
	}
	on, wider, err := Apply(from, always("/a/b", "", "land me/shop", wire.Yes))
	if err != nil || !wider || !Lands(on, "Me/Shop") || Lands(on, "me/shop2") || Lands(from, "me/shop") {
		t.Errorf("%+v %v %v", on, wider, err)
	}
	if again, wider, _ := Apply(on, always("/c", "", "land me/shop", wire.Yes)); wider || !Same(on, again) {
		t.Error("it is there twice")
	}
	if off, wider, err := Apply(on, always("/c", "", "land ME/shop", wire.No)); err != nil || wider || Lands(off, "me/shop") {
		t.Errorf("taken back from another folder: %+v %v %v", off, wider, err)
	}
	// It is no more right in the folder around it, as it counts there too.
	up, _, _ := Apply(from, always("/a", "", "land me/shop", wire.Yes))
	if _, wider, _ := Apply(up, wire.Change{Folder: "/a/b", What: wire.Link, To: wire.No}); wider {
		t.Error("taking own rules away gives more")
	}
}

func TestName(t *testing.T) {
	list := []wire.Folder{{Path: `C:\Work`}, {Path: `C:\Work\Shop\Work`}, {Path: "/home/me/work"}, {Path: "/home/me/work/shop"}, {Path: "/home/me/workshop"}}
	for in, want := range map[string]string{`C:\Work\Shop\Work`: "work/shop/work", "/home/me/work/shop/": "work/shop", "/home/me/work": "work", `C:\Work`: "work",
		"/home/me/workshop": "workshop", "/elsewhere/Site": "site"} {
		if got := Name(list, in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

func TestAFolderFollowsTheOneAroundIt(t *testing.T) {
	list := []wire.Folder{{Path: `D:\Work`}, {Path: `D:\Work\Client`}, {Path: "/srv/work"}, {Path: "/"}}
	for path, want := range map[string]string{
		`D:\Work`: `D:\Work`, `d:\work\private\site`: `D:\Work`, `D:\Work\client\a`: `D:\Work\Client`, "D:/Work/Client": `D:\Work\Client`,
		`D:\Work\Clients`: `D:\Work`, `D:\Work\Client\..\private`: "", `D:\Workshop`: "", `D:\`: "", `D:\Work\..`: "", `C:\Work`: "", "": "", "work": "",
		"/srv/work/x": "/srv/work", "/srv/Work/x": "/", "/srv/work/../../etc": "",
	} {
		got := ""
		if f := Around(list, path); f != nil {
			got = f.Path
		}
		if got != want {
			t.Errorf("%q: %q, want %q", path, got, want)
		}
	}
}

func TestTakingOwnRulesAwayCanGiveMore(t *testing.T) {
	all, some := map[string]wire.Rule{"x": Default, "y": Default}, map[string]wire.Rule{"x": Default}
	strict := map[string]wire.Rule{"x": {Write: wire.Yes, Run: wire.No, Net: wire.Asks, Push: wire.Asks}}
	for name, c := range map[string]struct {
		outer, inner wire.Folder
		wider        bool
	}{
		"the same":                 {wire.Folder{Sandbox: true, Who: all}, wire.Folder{Sandbox: true, Who: all}, false},
		"the outer has less":       {wire.Folder{Sandbox: true, Who: some}, wire.Folder{Sandbox: true, Who: all}, false},
		"another account":          {wire.Folder{Sandbox: true, Who: all}, wire.Folder{Sandbox: true, Who: some}, true},
		"a higher level":           {wire.Folder{Sandbox: true, Who: some}, wire.Folder{Sandbox: true, Who: strict}, true},
		"a model that never may":   {wire.Folder{Sandbox: true, Who: some}, wire.Folder{Sandbox: true, Who: some, Models: map[string]map[string]string{"x": {"big": wire.No}}}, true},
		"never against a question": {wire.Folder{Sandbox: true, Who: some}, wire.Folder{Sandbox: true, Who: map[string]wire.Rule{"x": Default, "y": {Use: wire.No}}}, true},
		"past the VPN":             {wire.Folder{Sandbox: true, NoVPN: true, Who: some}, wire.Folder{Sandbox: true, Who: some}, true},
		"work without a wall":      {wire.Folder{Sandbox: true, Direct: true, Who: some}, wire.Folder{Sandbox: true, Who: some}, true},
		"other repositories":       {wire.Folder{Sandbox: true, Who: some, Repos: []string{"me/a"}}, wire.Folder{Sandbox: true, Who: some, Repos: []string{"me/b"}}, true},
		"the same ones":            {wire.Folder{Sandbox: true, Who: some, Repos: []string{"me/a"}}, wire.Folder{Sandbox: true, Who: some}, false},
	} {
		c.outer.Path, c.inner.Path = "/a", "/a/b"
		if _, wider, err := Apply([]wire.Folder{c.outer, c.inner}, wire.Change{Folder: "/a/b", What: wire.Link, To: wire.No}); err != nil || wider != c.wider {
			t.Errorf("%s: wider is %v, %v", name, wider, err)
		}
	}
}

// A folder that is only for the accounts of now keeps an account that comes later out. Its
// rules go away from elsewhere only if the folder around it says the same.
func TestTheRulesOfAFolderAfterTheyWereTakenAway(t *testing.T) {
	kept, open := map[string][]string{"": {wire.Others}}, map[string][]string(nil)
	for name, c := range map[string]struct {
		top, outer, inner map[string][]string
		wider             bool
	}{
		"only for these accounts":     {open, open, kept, true},
		"the one around it too":       {open, kept, kept, false},
		"the one around that one too": {kept, open, kept, false},
		"only the one around it":      {open, kept, open, false},
		"later ones may come":         {open, open, open, false},
	} {
		for _, mode := range []string{wire.ModeAsk, wire.ModeAuto, wire.ModeSandbox} {
			list := []wire.Folder{}
			for path, set := range map[string]map[string][]string{"/a": c.top, "/a/b": c.outer, "/a/b/c": c.inner} {
				list = append(list, wire.Folder{Path: path, Sandbox: true, Who: map[string]wire.Rule{}, Set: set})
			}
			s := Setting{Mode: mode, Chosen: true, Accounts: map[string]bool{"x": false}}
			for i := range list { // those of now may work everywhere
				list[i].Who["x"] = wire.Rule{Write: wire.Yes, Run: wire.Yes, Net: wire.Asks, Push: wire.Asks}
				list[i].Set = maps.Clone(list[i].Set)
				mark(&list[i], "x", wire.Who)
			}
			list = Fill(list, s)
			now, wider, err := Apply(list, wire.Change{Folder: "/a/b/c", What: wire.Link, To: wire.No})
			if err != nil || wider != c.wider {
				t.Errorf("%s, %s: wider is %v, %v", name, mode, wider, err)
			}
			s.Accounts = map[string]bool{"x": false, "later": false}
			was, is := Fill(list, s), Fill(now, s)
			a, b := Level(Around(was, "/a/b/c"), "later", "m"), Level(Around(is, "/a/b/c"), "later", "m")
			if more := Least(a, b) != b; more != c.wider {
				t.Errorf("%s, %s: a later account goes from %s to %s", name, mode, a, b)
			}
		}
	}
}

// Whatever the rules are: unlinking gives nobody more, changes no other folder
// but that those in it are unlinked too, and can be turned around.
func TestUnlinkingGivesNobodyMore(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	fresh, had := 0, 0
	for i := range 2500 {
		s := setting("", false)
		mode, was := Settle(made(r, s), s)
		if s = setting(mode, i%2 == 0); i%3 == 0 {
			s = setting([]string{wire.ModeAsk, wire.ModeAuto, wire.ModeSandbox}[r.IntN(3)], true)
		}
		was = Fill(was, s)
		for _, f := range was {
			for id, x := range f.Who {
				f.Who[id] = tidy(x) // the same, but written in one way
			}
		}
		path := []string{"/w/new", "/w/a", "/w/a/b/new", "/y"}[r.IntN(4)]
		now := Shut(was, path, s)
		if Around(was, path) == nil {
			shutIn(was, path)
			if !Same(was, now) {
				t.Fatalf("%d: a folder that is not linked got rules", i)
			}
			continue
		}
		old, f := Find(was, path), Find(now, path)
		open := func(f wire.Folder) bool { return within(path, f.Path) && !f.Local }
		if f == nil || slices.ContainsFunc(now, open) || Wider(was, now) || !Same(Fill(now, s), now) {
			t.Fatalf("%d: %s\n%s\n%s", i, path, shown(was), shown(now))
		}
		others := func(list []wire.Folder) []wire.Folder {
			list = slices.DeleteFunc(Clone(list), func(f wire.Folder) bool { return f.Path == path })
			shutIn(list, path)
			return list
		}
		// A right that it keeps on ask counts for the folders in it too.
		if !Same(others(was), others(now)) && (old != nil || f.Set == nil) || !Same(now, Shut(now, path, s)) {
			t.Fatalf("%d: more than %s changed\n%s\n%s", i, path, shown(was), shown(now))
		}
		if old == nil {
			fresh++
			// What is in it stays unlinked, from then on by itself.
			want := others(was)
			alone(want, path)
			if back := Open(now, path, s); !Same(back, want) {
				t.Fatalf("%d: linked again it is not as it was\n%s\n%s", i, shown(was), shown(back))
			}
		} else if back := Find(Open(now, path, s), path); !old.Local {
			had++ // rules that say nothing of their own may go
			if back != nil && !Same([]wire.Folder{*old}, []wire.Folder{*back}) {
				t.Fatalf("%d: its own rules changed\n%s\n%s", i, shown(was), shown([]wire.Folder{*back}))
			}
		}
	}
	if fresh < 500 || had < 200 {
		t.Errorf("it tests too little: %d and %d", fresh, had)
	}
}

// Who unlinked a folder: a person did it to that one, or only to the one around it.
func TestWhoUnlinkedAFolder(t *testing.T) {
	s := Setting{}
	at := func(paths ...string) (list []wire.Folder) {
		for _, p := range paths {
			list = append(list, work(func(f *wire.Folder) { f.Path, f.Root = p, false }))
		}
		return list
	}
	local := func(list []wire.Folder, path, to string) []wire.Folder {
		t.Helper()
		out, _, err := Apply(list, wire.Change{Folder: path, What: wire.Local, To: to})
		if err != nil {
			t.Fatal(err)
		}
		return Fill(out, s)
	}
	unlink := func(list []wire.Folder, paths ...string) []wire.Folder {
		t.Helper()
		for _, p := range paths {
			list = local(list, p, wire.Yes)
		}
		return list
	}
	const outer, inner, deep = "/w", "/w/a", "/w/a/b"
	all := at(outer, inner, deep, "/wide")
	older := unlink(all, outer) // as a version that did not know it kept it
	for i := range older {
		older[i].LocalAround = false
	}
	only := at(outer, inner)
	only[0].Local, only[1].OnlyFor = true, "me/shop"
	none := func(list []wire.Folder, path string) []wire.Folder {
		t.Helper()
		out, _, err := Apply(list, wire.Change{Folder: path, What: wire.Link, To: wire.No})
		if err != nil {
			t.Fatal(err)
		}
		return Fill(out, s)
	}
	for _, c := range []struct {
		what   string
		list   []wire.Folder
		around []string // unlinked only with the one around it
		alone  []string // by itself
	}{
		{"nothing", all, nil, nil},
		{"the outer one", unlink(all, outer), []string{inner, deep}, []string{outer}},
		{"the outer one twice", unlink(all, outer, outer), []string{inner, deep}, []string{outer}},
		{"the outer one, then the inner one", unlink(all, outer, inner), []string{deep}, []string{outer, inner}},
		{"the inner one, then the outer one", unlink(all, inner, outer), []string{deep}, []string{outer, inner}},
		{"linked again around it", local(unlink(all, outer), outer, wire.No), nil, []string{inner, deep}},
		{"and unlinked once more", unlink(local(unlink(all, outer), outer, wire.No), outer), nil, []string{outer, inner, deep}},
		{"the middle one linked again", local(unlink(all, outer), inner, wire.No), nil, []string{outer, deep}},
		{"opened, by another way", Open(unlink(all, outer), outer, s), nil, []string{inner, deep}},
		{"from before it was known", older, nil, []string{outer, inner, deep}},
		{"from before, and unlinked again", unlink(older, outer), nil, []string{outer, inner, deep}},
		{"the rules around it are gone, and those around that are linked", none(unlink(all, inner), inner), nil, []string{deep}},
		{"the rules around it are gone, and those around that are unlinked", none(unlink(all, outer), inner), []string{deep}, []string{outer}},
		{"nothing is around it any more", none(unlink(all, outer), outer), nil, []string{inner, deep}},
		{"open for one repository", unlink(only, outer), nil, []string{outer, inner}},
		{"unlinked with rules of its own", Shut(unlink(at(outer), outer), inner, s), nil, []string{outer, inner}},
		{"the same, and it had some", Shut(unlink(all, outer), inner, s), []string{deep}, []string{outer, inner}},
	} {
		for _, f := range c.list {
			around, alone := slices.Contains(c.around, f.Path), slices.Contains(c.alone, f.Path)
			if f.LocalAround != around || f.Local != (around || alone) {
				t.Errorf("%s: %s is unlinked %v, only around it %v", c.what, f.Path, f.Local, f.LocalAround)
			}
		}
	}

	// It is something to keep, and no right.
	a, b := unlink(all, outer), unlink(all, outer, inner)
	if Same(a, b) || !Same(a, Clone(a)) || !Alike(a, b) || Wider(a, b) || Wider(b, a) || len(Describe(a, b, func(id string) string { return id })) > 0 {
		t.Error("who did it counts as a right, or is not kept")
	}
	if !OnlyWho(a, b) || OnlyWho(a, all) {
		t.Error("it does not know when nothing else changed")
	}
	// Nobody says it in a change, from a phone or in a proposal.
	var c wire.Change
	if err := json.Unmarshal([]byte(`{"folder":"/w/a","what":"localAround","to":"yes","localAround":true}`), &c); err != nil {
		t.Fatal(err)
	}
	c.Account = "x"
	if _, _, err := Apply(b, c); err == nil {
		t.Error("it can be set")
	}
	c.What = wire.Local
	if now, _, err := Apply(a, c); err != nil || Find(now, inner).LocalAround {
		t.Errorf("it came along with a change: %v", err)
	}
}

func TestDescribeUnlinking(t *testing.T) {
	name := func(id string) string { return id }
	shut := Shut(list(), "/a/b", Setting{})
	if got := Describe(list(), shut, name); !slices.Contains(got, "/a/b: unlinked from GitHub: nothing goes there from here, also not after an earlier yes") {
		t.Errorf("%q", got)
	}
	// Without the rules of its own it can go there again, so that has to be said.
	for _, now := range [][]wire.Folder{list(), Open(shut, "/a/b", Setting{})} {
		if got := Describe(shut, now, name); !slices.Contains(got, "/a/b: "+again) {
			t.Errorf("%q", got)
		}
	}
}

func within(up, path string) bool { return path == up || strings.HasPrefix(path, up+"/") }

func TestAFolderUnlinkedByItselfStaysThat(t *testing.T) {
	one := func(path string, local, around bool) []wire.Folder {
		return []wire.Folder{{Path: path, Local: local, LocalAround: around}}
	}
	only := func(path string, local bool) []wire.Folder {
		return []wire.Folder{{Path: path, Local: local, OnlyFor: "me/shop"}}
	}
	for _, c := range []struct {
		what     string
		old, now []wire.Folder
		around   bool
	}{
		{"by itself", one("/w/a", true, false), one("/w/a", true, true), false},
		{"in other capitals on Windows", one(`C:\w\a`, true, false), one(`C:\W\A`, true, true), false},
		{"another folder in capitals", one("/w/a", true, false), one("/w/A", true, true), true},
		{"only around it", one("/w/a", true, true), one("/w/a", true, true), true},
		{"linked", one("/w/a", false, false), one("/w/a", true, true), true},
		{"open for one repository", only("/w/a", false), one("/w/a", true, true), false},
		{"it was open for one repository", only("/w/a", true), one("/w/a", true, true), false},
		{"another folder open for one repository", only("/w/b", false), one("/w/a", true, true), true},
		{"the one around it open for one repository", only("/w", false), one("/w/a", true, true), true},
		{"new in the list", one("/w", true, false), one("/w/a", true, true), true},
	} {
		if KeepWho(c.old, c.now); !c.now[0].Local || c.now[0].LocalAround != c.around {
			t.Errorf("%s: %+v", c.what, c.now[0])
		}
	}
}
