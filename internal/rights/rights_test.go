package rights

import (
	"slices"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

func list() []wire.Folder {
	return []wire.Folder{{Path: "/a", Sandbox: true, Who: map[string]wire.Rule{"x": {Write: wire.Asks, Run: wire.Asks, Net: wire.No, Push: wire.No}}}}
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
		{Folder: "/a", What: wire.Write, Account: "y", To: wire.Yes},
		{Folder: "/a", What: wire.Write, Account: "x", To: "always"},
		{Folder: "/a", What: "everything", Account: "x", To: wire.Yes},
		{Folder: "/a", What: wire.Who, Account: "x", To: wire.Asks},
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

func TestName(t *testing.T) {
	list := []wire.Folder{{Path: `C:\Work`}, {Path: `C:\Work\Shop\Work`}, {Path: "/home/me/work"}, {Path: "/home/me/work/shop"}, {Path: "/home/me/workshop"}}
	for in, want := range map[string]string{`C:\Work\Shop\Work`: "work/shop/work", "/home/me/work/shop/": "work/shop", "/home/me/work": "work", `C:\Work`: "work",
		"/home/me/workshop": "workshop", "/elsewhere/Site": "site"} {
		if got := Name(list, in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}
