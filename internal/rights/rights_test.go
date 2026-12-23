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

func TestBase(t *testing.T) {
	for in, want := range map[string]string{`C:\Work\Site`: "site", "/home/me/site/": "site", `C:\`: "c:"} {
		if got := Base(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}
