package rights

import (
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// moreAt gives the rows of what somebody can do more at a place, with other rules in the list.
func moreAt(was, now []wire.Folder, path string, s Setting) []Row {
	d := newDiffer(was, now, s)
	d.folder(path, path, Around(d.old, path), Around(d.now, path))
	return slices.DeleteFunc(d.rows, func(r Row) bool { return !r.More })
}

// narrowing gives a change by chance that takes something away in a folder, or nothing.
func narrowing(r *rand.Rand, f *wire.Folder) wire.Change {
	some := func(from ...string) string { return from[r.IntN(len(from))] }
	id := some("a", "b", "own")
	switch c := (wire.Change{Folder: f.Path}); r.IntN(8) {
	case 0:
		c.What, c.To = wire.Direct, wire.No
		if !f.Sandbox {
			c.What, c.To = wire.Sandbox, wire.Yes
		}
		return c
	case 1:
		c.What, c.To = wire.Local, wire.Yes
		return c
	case 2:
		c.What, c.To = wire.VPN, wire.Yes
		return c
	case 3:
		if l := f.Always[id]; len(l) > 0 {
			c.Account, c.What, c.Allow, c.To = id, wire.Always, some(l...), wire.No
			return c
		}
		fallthrough
	case 4:
		c.Account, c.What, c.Model, c.To = id, wire.Who, some("m", "n"), wire.No
		return c
	case 5:
		c.What, c.To = wire.Others, wire.Yes
		return c
	default:
		c.Account, c.What, c.To = id, some(marks[:len(marks)-1]...), some(wire.Asks, wire.No)
		return c
	}
}

// Rules that a folder gets of its own while it waits give what the folder around it gave, and lose what
// that one loses, whatever it is and whether a person confirmed the setup or not.
func TestAFolderThatWaitsLosesWhatIsLostAroundIt(t *testing.T) {
	for part := range uint64(4) {
		t.Run(string(rune('a'+part)), func(t *testing.T) {
			t.Parallel()
			r, done := rand.New(rand.NewPCG(seed, 9500+part)), 0
			for i := range 120 {
				list, s := places(r)
				for j := range list { // which copies a session gets goes by who has the rules, for each folder
					list[j].Repos = nil
				}
				path := []string{"/w/a/new", "/x/new", "/w/new"}[i%3]
				own := Own(list, path, s)
				if more := append(moreAt(list, own, path, s), moreAt(own, list, path, s)...); len(more) > 0 {
					t.Fatalf("list %d: rules of its own change %q:\n%s\n%s", i, said(more), shown(list), shown(own))
				}
				for range 3 {
					up := Around(list, path)
					c := narrowing(r, up)
					next, wider, err := Apply(list, c)
					if err != nil || wider {
						continue
					}
					list = Fill(next, s)
					now, _, err := Apply(own, c)
					if err != nil {
						t.Fatal(err)
					}
					now = Fill(now, s)
					if !covers(*up, *Around(list, path)) { // auto mode can begin by a no; see Hold
						break
					}
					Lose(Find(now, path), up, Around(list, path), false)
					own = Fill(now, s)
					done++
					if more := moreAt(list, own, path, s); len(more) > 0 {
						t.Fatalf("list %d, chosen %v, %+v: it kept %q:\n%s\n%s", i, s.Chosen, c, said(more), shown(list), shown(own))
					}
				}
			}
			if done < 100 {
				t.Errorf("only %d changes took something away", done)
			}
		})
	}
}

// Each thing that a folder can lose, and that what a person set in the other one stays less.
func TestLose(t *testing.T) {
	begin := func(change func(f *wire.Folder)) *wire.Folder {
		f := &wire.Folder{Path: "/w", Sandbox: true, Direct: true, NoVPN: true, Who: map[string]wire.Rule{"a": every, "b": every}, Models: map[string]map[string]string{}, Always: map[string][]string{"a": {kinds.Search, kinds.Auto}, "": {kinds.Land + "me/shop"}}}
		if change != nil {
			change(f)
		}
		return f
	}
	to := func(what, l string) func(*wire.Folder) { return func(f *wire.Folder) { set(f, "a", what, l) } }
	for _, c := range []struct {
		name string
		was  func(*wire.Folder)
		now  func(*wire.Folder)
		f    func(*wire.Folder)
		is   func(f *wire.Folder) bool
		not  bool // nothing is lost
	}{
		{"nothing", nil, nil, nil, func(f *wire.Folder) bool { return f.Who["a"] == every }, true},
		{"more is not less", to(wire.Net, wire.No), nil, to(wire.Net, wire.Asks), func(f *wire.Folder) bool { return level(f, "a", wire.Net) == wire.Asks }, true},
		{"a right", nil, to(wire.Net, wire.Asks), nil, func(f *wire.Folder) bool {
			return level(f, "a", wire.Net) == wire.Asks && level(f, "b", wire.Net) == wire.Yes
		}, false},
		{"it had less already", nil, to(wire.Net, wire.Asks), to(wire.Net, wire.No), func(f *wire.Folder) bool { return level(f, "a", wire.Net) == wire.No }, false},
		{"who may work there", nil, to(wire.Who, wire.No), nil, func(f *wire.Folder) bool { return level(f, "a", wire.Who) == wire.No }, false},
		{"auto mode", nil, to(wire.Auto, wire.No), nil, func(f *wire.Folder) bool { return level(f, "a", wire.Auto) == wire.No }, false},
		{"a lasting yes", nil, func(f *wire.Folder) { f.Always["a"] = []string{kinds.Auto} }, nil, func(f *wire.Folder) bool { return slices.Equal(f.Always["a"], []string{kinds.Auto}) }, false},
		{"one about a project counts everywhere", nil, func(f *wire.Folder) { delete(f.Always, "") }, nil, func(f *wire.Folder) bool { return len(f.Always[""]) == 1 }, true},
		{"a model", nil, func(f *wire.Folder) { f.Models["a"] = map[string]string{"m": wire.No} }, nil, func(f *wire.Folder) bool { return Level(f, "a", "m") == wire.No && Level(f, "a", "n") == wire.Yes }, false},
		{"a model, where nobody set the account", nil, func(f *wire.Folder) { f.Models["a"] = map[string]string{"m": wire.No} }, func(f *wire.Folder) { delete(f.Who, "a") }, func(f *wire.Folder) bool { return Level(f, "a", "m") == wire.No && Level(f, "a", "n") == wire.Asks }, false},
		{"models that come later", nil, func(f *wire.Folder) { f.Known = map[string][]string{"a": {"m", "n"}} }, func(f *wire.Folder) { f.Known = map[string][]string{"a": {"n", "o"}} }, func(f *wire.Folder) bool {
			return Level(f, "a", "n") == wire.Yes && Level(f, "a", "m") == wire.Asks && Level(f, "a", later) == wire.Asks
		}, false},
		{"and none of them is known in it", nil, func(f *wire.Folder) { f.Known = map[string][]string{"a": {"m"}} }, func(f *wire.Folder) { f.Known = map[string][]string{"a": {"o"}} }, func(f *wire.Folder) bool {
			return Level(f, "a", "o") == wire.Asks && Level(f, "a", later) == wire.Asks
		}, false},
		{"the way around the VPN", nil, func(f *wire.Folder) { f.NoVPN = false }, nil, func(f *wire.Folder) bool { return !f.NoVPN }, false},
		{"direct work", nil, func(f *wire.Folder) { f.Direct = false }, func(f *wire.Folder) { f.Sandbox = false }, func(f *wire.Folder) bool { return f.Sandbox && !f.Direct }, false},
		{"work without the sandbox", func(f *wire.Folder) { f.Sandbox = false }, nil, func(f *wire.Folder) { f.Sandbox = false; markPlace(f) }, func(f *wire.Folder) bool { return f.Sandbox && f.Direct && Marked(f, "", wire.Sandbox) }, false},
		{"GitHub", nil, func(f *wire.Folder) { f.Local = true }, nil, func(f *wire.Folder) bool { return f.Local && f.LocalAround }, false},
		{"all of GitHub but one", nil, func(f *wire.Folder) { f.OnlyFor = "me/shop" }, nil, func(f *wire.Folder) bool { return f.Local }, false},
		{"it was closed by itself", nil, func(f *wire.Folder) { f.Local = true }, func(f *wire.Folder) { f.Local = true }, func(f *wire.Folder) bool { return f.Local && !f.LocalAround }, false},
	} {
		f := begin(c.f)
		if lost := Lose(f, begin(c.was), begin(c.now), false); lost == c.not || !c.is(f) {
			t.Errorf("%s: lost %v, %+v", c.name, lost, f)
		}
		if slices.Contains(f.Set["a"], wire.Net) {
			t.Errorf("%s: it does not follow any more", c.name)
		}
		f = begin(c.f)
		if Lose(f, begin(c.was), begin(c.now), true); !c.is(f) && !f.Local {
			t.Errorf("%s, by itself: %+v", c.name, f)
		}
	}
	f := begin(nil)
	if Lose(f, begin(nil), begin(func(f *wire.Folder) { set(f, "a", wire.Net, wire.No); mark(f, "", wire.Others); f.Direct = false }), true); !Marked(f, "a", wire.Net) || !Marked(f, "", wire.Others) || !Marked(f, "", wire.Place) || Marked(f, "a", wire.Push) {
		t.Errorf("by itself it has %+v", f.Set)
	}
}
