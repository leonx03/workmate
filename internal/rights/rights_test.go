package rights

import (
	"slices"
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
		{Folder: "/a", What: wire.Who, Account: "x", To: ""},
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

func TestHasAll(t *testing.T) {
	f := func(change func(*wire.Folder, *wire.Rule)) *wire.Folder {
		r := wire.Rule{Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes}
		f := &wire.Folder{Path: "/a", Direct: true, Always: map[string][]string{"x": {"*", "auto"}}, Models: map[string]map[string]string{}}
		change(f, &r)
		f.Who = map[string]wire.Rule{"x": r}
		return f
	}
	if !HasAll(f(func(*wire.Folder, *wire.Rule) {}), "x", "m") || HasAll(f(func(*wire.Folder, *wire.Rule) {}), "y", "m") || HasAll(nil, "x", "m") {
		t.Error("all of it, another account, or no folder")
	}
	for what, change := range map[string]func(*wire.Folder, *wire.Rule){
		"direct work": func(f *wire.Folder, _ *wire.Rule) { f.Direct = false }, "auto mode": func(f *wire.Folder, _ *wire.Rule) { f.Always["x"] = []string{"*"} }, "all commands": func(f *wire.Folder, _ *wire.Rule) { f.Always["x"] = []string{"auto"} },
		"working there": func(_ *wire.Folder, r *wire.Rule) { r.Use = wire.Asks }, "files": func(_ *wire.Folder, r *wire.Rule) { r.Write = wire.Asks }, "commands": func(_ *wire.Folder, r *wire.Rule) { r.Run = wire.Asks }, "the internet": func(_ *wire.Folder, r *wire.Rule) { r.Net = wire.No }, "pushing": func(_ *wire.Folder, r *wire.Rule) { r.Push = "" },
		"this model": func(f *wire.Folder, _ *wire.Rule) { f.Models["x"] = map[string]string{"m": wire.Asks} },
	} {
		if HasAll(f(change), "x", "m") {
			t.Errorf("without %s", what)
		}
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
