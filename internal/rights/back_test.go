package rights

import (
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// inOf gives the own rules of a folder and of those in it.
func inOf(list []wire.Folder, path string) []wire.Folder {
	return slices.DeleteFunc(Clone(list), func(f wire.Folder) bool { return !Within(path, f.Path) })
}

// tidied is a list without what is written in two ways and says the same.
func tidied(list []wire.Folder) []wire.Folder {
	list = Clone(list)
	for i := range list {
		f := &list[i]
		for id := range f.Who {
			f.Who[id] = tidy(f.Who[id])
		}
		for id, l := range f.Always {
			if slices.Sort(l); len(l) == 0 {
				delete(f.Always, id)
			}
		}
		for id, l := range f.Set {
			slices.Sort(l)
			f.Set[id] = l
		}
		if len(f.Known) == 0 {
			f.Known = nil
		}
	}
	slices.SortFunc(list, func(a, b wire.Folder) int { return strings.Compare(a.Path, b.Path) })
	return list
}

// Whatever a move did, putting it back gives what was there, if nobody changed anything. Only
// what was open for one repository is closed then.
func TestBackGivesWhatWasThere(t *testing.T) {
	for part := range uint64(4) {
		t.Run(string(rune('a'+part)), func(t *testing.T) {
			t.Parallel()
			r, done := rand.New(rand.NewPCG(seed, 9000+part)), 0
			for i := range 160 {
				list, s := places(r)
				way := ways[r.IntN(len(ways))]
				if way[0] == "/w" || way[0] == "/x" { // so that the folder around it is not in the way
					list = slices.DeleteFunc(list, func(f wire.Folder) bool { return Within(way[1], f.Path) })
				}
				if s.Chosen = i%5 > 1; s.Chosen {
					for _, f := range inward(list) { // one that follows has the models that its yes was for
						for id := range s.Accounts {
							if up := outward(list, f); len(up) > 0 && !Marked(f, id, wire.Who) {
								if delete(f.Known, id); len(up[0].Known[id]) > 0 {
									if f.Known == nil {
										f.Known = map[string][]string{}
									}
									f.Known[id] = slices.Clone(up[0].Known[id])
								}
							}
						}
					}
				}
				for _, f := range inward(list) { // nothing is linked in a folder that is not
					if Held(Outer(list, f.Path)) && !f.Local {
						f.Local, f.LocalAround = true, true
					}
				}
				list = Fill(list, s)
				there, _, err := Move(list, way[0], way[1], i%2 == 0, s)
				if err != nil {
					continue
				}
				done++
				was, after := inOf(list, way[0]), inOf(there, way[1])
				back, table, err := Back(there, was, after, way[1], way[0], s)
				if err != nil {
					t.Fatalf("list %d, %v: %v", i, way, err)
				}
				want := Clone(list)
				for _, f := range list {
					if IsOnly(&f) && Within(way[0], f.Path) {
						shutIn(want, f.Path)
					}
				}
				want = Fill(want, s)
				a, b := tidied(inOf(want, way[0])), tidied(inOf(back, way[0]))
				for j := range a { // who closed it gives no right
					a[j].LocalAround = false
				}
				for j := range b {
					b[j].LocalAround = false
				}
				if f := Around(list, way[0]); IsOnly(f) && !Within(way[0], f.Path) { // it does not come back in that opening
					if own := Find(back, way[0]); own == nil || !own.Local {
						t.Fatalf("list %d, %v: it goes to GitHub again: %+v", i, way, own)
					}
				} else if !reflect.DeepEqual(a, b) {
					t.Fatalf("list %d, %v, keep %v, chosen %v, %s:\n%s\nback\n%s", i, way, i%2 == 0, s.Chosen, s.Mode, shown(a), shown(b))
				}
				if a, b := tidied(back), tidied(list); !Same(slices.DeleteFunc(a, func(f wire.Folder) bool { return Within(way[0], f.Path) }), slices.DeleteFunc(b, func(f wire.Folder) bool { return Within(way[0], f.Path) })) {
					t.Fatalf("list %d, %v: another folder has other rules", i, way)
				}
				// Nobody can do more than before it all. Where an opening closes, a session has no copies
				// any more, and works in the folder itself; Shut does the same.
				d := newDiffer(list, back, s)
				for _, p := range at(back, way[0]) {
					if f := Around(list, p); f.OnlyFor != "" {
						continue
					}
					if d.folder(p, p, Around(d.old, p), Around(d.now, p)); slices.ContainsFunc(d.rows, func(r Row) bool { return r.More }) {
						t.Fatalf("list %d, %v: %q is more than before", i, way, said(d.rows))
					}
				}
				if Unseen(table, table) {
					t.Fatalf("list %d: a table is more than itself", i)
				}
			}
			if done < 70 {
				t.Errorf("only %d lists could move", done)
			}
		})
	}
}

// What a person made less at the new place is never more at the old one than it was before the move,
// whatever it is and also before a person confirmed the setup. And if somebody can do more there than
// before the move, because a person allowed that since, the table says so.
func TestBackGivesNoMoreThanAPersonLeft(t *testing.T) {
	for part := range uint64(4) {
		t.Run(string(rune('a'+part)), func(t *testing.T) {
			t.Parallel()
			r, done := rand.New(rand.NewPCG(seed, 9700+part)), 0
			for i := range 200 {
				list, s := places(r)
				way := ways[r.IntN(len(ways))]
				if way[0] == "/w" || way[0] == "/x" { // so that the folder around it is not in the way
					list = slices.DeleteFunc(list, func(f wire.Folder) bool { return Within(way[1], f.Path) })
				}
				for j := range list { // which copies a session gets goes by who has the rules; what was open for one repository closes
					list[j].Repos, list[j].OnlyFor = nil, ""
				}
				for _, f := range inward(list) { // nothing is linked in a folder that is not
					if Held(Outer(list, f.Path)) && !f.Local {
						f.Local, f.LocalAround = true, true
					}
				}
				list = Fill(list, s)
				there, _, err := Move(list, way[0], way[1], i%2 == 0, s)
				if err != nil {
					continue
				}
				was, after, now, all := inOf(list, way[0]), inOf(there, way[1]), there, []wire.Change{}
				allows := i%4 > 1 // a person gives something too
				for range 3 {
					in := inOf(now, way[1])
					if len(in) == 0 { // it follows the folder around it, until a person gives it rules
						now = Own(now, way[1], s)
						in = inOf(now, way[1])
					}
					c := narrowing(r, &in[r.IntN(len(in))])
					if allows && r.IntN(2) == 0 && c.What != wire.Always {
						if c.To = wire.Yes; c.What == wire.Local || c.What == wire.VPN || c.What == wire.Others || c.What == wire.Sandbox {
							c.To = wire.No
						} else if c.What == wire.Desk {
							c.To = wire.Asks
						}
					}
					next, wider, err := Apply(now, c)
					if err != nil || wider && !allows {
						continue
					}
					if next = Fill(next, s); !allows { // a no lets auto mode begin where only a question was in the way
						next = Fill(Hold(now, next), s)
					}
					now, all = next, append(all, c)
				}
				back, table, err := Back(now, was, after, way[1], way[0], s)
				if err != nil {
					t.Fatalf("list %d, %v: %v", i, way, err)
				}
				done++
				for _, p := range at(back, way[0]) {
					for _, x := range moreAt(list, back, p, s) {
						if (x.What == wire.Run || x.What == wire.Always && strings.HasPrefix(x.Allow, kinds.Run)) && x.Was == x.To { // auto mode looks at what a command does too, and goes on by itself
							continue
						}
						says := slices.ContainsFunc(table.Rows, func(r Row) bool {
							a, b := r.Change, x.Change
							a.To, b.To, a.Model, b.Model = "", "", "", ""
							return r.More && a == b
						})
						// In the sandbox commands go on that asked without it, so a person who leaves only that gives that.
						gives := allows || slices.ContainsFunc(all, func(c wire.Change) bool { return c.What == wire.Sandbox || c.What == wire.Direct })
						if !gives || !says {
							t.Fatalf("list %d, %v, keep %v, chosen %v, %+v: %q is more than before the move, said %v:\n%s\nafter it\n%s\nthen\n%s\nback\n%s", i, way, i%2 == 0, s.Chosen, all, said([]Row{x}), says, shown(list), shown(after), shown(inOf(now, way[1])), shown(inOf(back, way[0])))
						}
					}
				}
			}
			if done < 90 {
				t.Errorf("only %d moves were put back", done)
			}
		})
	}
}

// What a person changed since the move stays, and all else goes back.
func TestBackKeepsWhatAPersonChanged(t *testing.T) {
	const from, to = "/w/old/in", "/w/new/in"
	s := setting(wire.ModeAsk, true)
	begin := func(change func(old, in, deep, place *wire.Folder)) []wire.Folder { return Fill(two(change), s) }
	own := func(f *wire.Folder, id, what, to string) { set(f, id, what, to); mark(f, id, what) }
	open := func(old, in, deep, place *wire.Folder) {
		old.Who["a"], place.Who["a"] = every, every
		mark(old, "a", wire.Write)
		own(in, "a", wire.Net, wire.No)
	}
	for _, c := range []struct {
		name   string
		start  func(old, in, deep, place *wire.Folder)
		keep   bool
		since  func(list []wire.Folder) []wire.Folder
		check  func(t *testing.T, now []wire.Folder, rows []Row)
		noRule bool // the folder has none of its own at first
	}{
		{"a right", open, false, func(list []wire.Folder) []wire.Folder {
			own(Find(list, to), "a", wire.Push, wire.No)
			return list
		}, func(t *testing.T, now []wire.Folder, rows []Row) {
			if f := Find(now, from); level(f, "a", wire.Push) != wire.No || level(f, "a", wire.Net) != wire.No || Marked(f, "a", wire.Run) {
				t.Errorf("%+v", f)
			}
		}, false},
		{"a right after keep, without rules before", open, true, func(list []wire.Folder) []wire.Folder {
			own(Find(list, to), "a", wire.Push, wire.No)
			return list
		}, func(t *testing.T, now []wire.Folder, rows []Row) {
			if f := Find(now, from); f == nil || level(f, "a", wire.Push) != wire.No || Marked(f, "a", wire.Run) {
				t.Errorf("%+v", f)
			}
		}, true},
		{"nothing after keep, without rules before", open, true, func(list []wire.Folder) []wire.Folder { return list }, func(t *testing.T, now []wire.Folder, rows []Row) {
			if f := Find(now, from); f != nil {
				t.Errorf("it has rules: %+v", f)
			}
		}, true},
		{"a lasting yes", open, false, func(list []wire.Folder) []wire.Folder {
			Find(list, to).Always["a"] = append(Find(list, to).Always["a"], kinds.Search)
			return list
		}, func(t *testing.T, now []wire.Folder, rows []Row) {
			if !slices.Contains(Find(now, from).Always["a"], kinds.Search) {
				t.Error("the yes is gone")
			}
		}, false},
		{"a model", open, false, func(list []wire.Folder) []wire.Folder {
			Find(list, to).Models["a"] = map[string]string{"m": wire.No}
			return list
		}, func(t *testing.T, now []wire.Folder, rows []Row) {
			if Level(Find(now, from), "a", "m") != wire.No {
				t.Error("the model may work there")
			}
		}, false},
		{"unlinked since", open, false, func(list []wire.Folder) []wire.Folder { return Shut(list, to, s) }, func(t *testing.T, now []wire.Folder, rows []Row) {
			if !Find(now, from).Local {
				t.Error("it goes to GitHub again")
			}
		}, false},
		{"rules since, and none before", open, false, func(list []wire.Folder) []wire.Folder { return Shut(list, to, s) }, func(t *testing.T, now []wire.Folder, rows []Row) {
			if f := Find(now, from); f == nil || !f.Local {
				t.Errorf("%+v", f)
			}
		}, true},
		{"opened by the move", func(old, in, deep, place *wire.Folder) {
			open(old, in, deep, place)
			old.Local, in.Local, in.LocalAround, deep.Local, deep.LocalAround = true, true, true, true, true
		}, false, func(list []wire.Folder) []wire.Folder {
			if Find(list, to).Local {
				panic("the move did not open it")
			}
			return list
		}, func(t *testing.T, now []wire.Folder, rows []Row) {
			if !Find(now, from).Local {
				t.Error("it stays open")
			}
		}, false},
		{"opened by the move, and the old place since", func(old, in, deep, place *wire.Folder) {
			open(old, in, deep, place)
			old.Local, in.Local, in.LocalAround, deep.Local, deep.LocalAround = true, true, true, true, true
		}, false, func(list []wire.Folder) []wire.Folder { return Open(list, "/w/old", s) }, func(t *testing.T, now []wire.Folder, rows []Row) {
			if !Find(now, from).Local {
				t.Error("it stays open")
			}
		}, false},
		{"closed by the move", func(old, in, deep, place *wire.Folder) {
			open(old, in, deep, place)
			place.Local = true
		}, false, func(list []wire.Folder) []wire.Folder { return list }, func(t *testing.T, now []wire.Folder, rows []Row) {
			if f := Find(now, from); f.Local || !slices.ContainsFunc(rows, func(r Row) bool { return r.Folder == from && r.What == wire.Local && r.More }) {
				t.Errorf("it is %+v, and the table says %q", f, said(rows))
			}
		}, false},
		{"closed by the move, and by a person since", func(old, in, deep, place *wire.Folder) {
			open(old, in, deep, place)
			place.Local = true
		}, false, func(list []wire.Folder) []wire.Folder { return Shut(list, to, s) }, func(t *testing.T, now []wire.Folder, rows []Row) {
			if !Find(now, from).Local {
				t.Error("what a person closed is open")
			}
		}, false},
		{"open for one repository", func(old, in, deep, place *wire.Folder) {
			open(old, in, deep, place)
			in.OnlyFor = "me/shop"
		}, false, func(list []wire.Folder) []wire.Folder { return list }, func(t *testing.T, now []wire.Folder, rows []Row) {
			if f := Find(now, from); !f.Local {
				t.Errorf("it is open again: %+v", f)
			}
		}, false},
		{"what the old place says now", open, false, func(list []wire.Folder) []wire.Folder {
			own(Find(list, "/w/old"), "a", wire.Run, wire.No)
			return Fill(list, s)
		}, func(t *testing.T, now []wire.Folder, rows []Row) {
			if level(Find(now, from), "a", wire.Run) != wire.No {
				t.Error("it does not follow the old place")
			}
		}, false},
		{"only directly on the computer", func(old, in, deep, place *wire.Folder) {
			open(old, in, deep, place)
			markPlace(in) // it says already where it works
		}, false, func(list []wire.Folder) []wire.Folder {
			f := Find(list, to)
			f.Sandbox, f.Direct = false, true
			markPlace(f)
			return list
		}, func(t *testing.T, now []wire.Folder, rows []Row) {
			if f := Find(now, from); f.Sandbox || !f.Direct || !Marked(f, "", wire.Place) {
				t.Errorf("%+v", f)
			}
		}, false},
		{"where it works follows again", func(old, in, deep, place *wire.Folder) {
			open(old, in, deep, place)
			markPlace(in)
			for _, f := range []*wire.Folder{old, place} {
				f.Direct = true
				markPlace(f)
			}
		}, false, func(list []wire.Folder) []wire.Folder {
			unplace(Find(list, to))
			return Fill(list, s)
		}, func(t *testing.T, now []wire.Folder, rows []Row) {
			if f := Find(now, from); !f.Direct || Marked(f, "", wire.Place) {
				t.Errorf("%+v", f)
			}
		}, false},
		{"only for some accounts", open, false, func(list []wire.Folder) []wire.Folder {
			mark(Find(list, to), "", wire.Others)
			return list
		}, func(t *testing.T, now []wire.Folder, rows []Row) {
			if !Marked(Find(now, from), "", wire.Others) {
				t.Error("an account that comes later gets in")
			}
		}, false},
		{"without a VPN", open, false, func(list []wire.Folder) []wire.Folder {
			Find(list, to).NoVPN = true
			return list
		}, func(t *testing.T, now []wire.Folder, rows []Row) {
			if !Find(now, from).NoVPN {
				t.Error("it is gone")
			}
		}, false},
		{"a repository", open, false, func(list []wire.Folder) []wire.Folder {
			Find(list, to).Repos = []string{"me/shop"}
			return list
		}, func(t *testing.T, now []wire.Folder, rows []Row) {
			if !slices.Equal(Find(now, from).Repos, []string{"me/shop"}) {
				t.Error("it is not linked any more")
			}
		}, false},
		{"who let auto mode go on", open, false, func(list []wire.Folder) []wire.Folder {
			Find(list, to).Off = map[string]wire.Off{"a": {By: "phone", At: 5}}
			return list
		}, func(t *testing.T, now []wire.Folder, rows []Row) {
			if Find(now, from).Off["a"].By != "phone" {
				t.Error("nobody knows it any more")
			}
		}, false},
		{"rules since at a place that is closed", func(old, in, deep, place *wire.Folder) {
			open(old, in, deep, place)
			place.Local = true
		}, false, func(list []wire.Folder) []wire.Folder {
			f := Clone([]wire.Folder{*Find(list, "/w/new")})[0]
			f.Path, f.LocalAround = to, true
			f.Always["a"] = []string{kinds.Issues + "me/shop", kinds.Search} // the first one does nothing there
			return Fill(append(list, f), s)
		}, func(t *testing.T, now []wire.Folder, rows []Row) {
			if f := Find(now, from); f == nil || f.Local || !slices.Equal(f.Always["a"], []string{kinds.Search}) {
				t.Errorf("%+v", f)
			}
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			list := begin(c.start)
			if c.noRule {
				list = Fill(slices.DeleteFunc(list, func(f wire.Folder) bool { return Within(from, f.Path) }), s)
			}
			there, _, err := Move(list, from, to, c.keep, s)
			if err != nil {
				t.Fatal(err)
			}
			now, table, err := Back(c.since(Clone(there)), inOf(list, from), inOf(there, to), to, from, s)
			if err != nil {
				t.Fatal(err)
			}
			c.check(t, now, table.Rows)
		})
	}

	list := begin(open)
	there, _, _ := Move(list, from, to, false, s)
	for name, x := range map[string]struct {
		list     []wire.Folder
		from, to string
	}{
		"not linked":       {there, "/y/in", from},
		"into itself":      {there, to, to + "/x"},
		"rules there":      {append(Clone(there), wire.Folder{Path: from}), to, from},
		"the work folder":  {append(Clone(there), wire.Folder{Path: to + "/home", Root: true}), to, from},
		"no place, and it": {Fill(slices.DeleteFunc(Clone(there), func(f wire.Folder) bool { return Within(to, f.Path) }), s), to, "/y/in"},
	} {
		if _, _, err := Back(x.list, nil, nil, x.from, x.to, s); err == nil {
			t.Errorf("%s: it can be put back", name)
		}
	}
}

// What a person made less since the move is never more than it was before. What they made more stays, and
// the table says so.
func TestBackTakesTheLeast(t *testing.T) {
	const from, to = "/w/old/in", "/w/new/in"
	s := setting(wire.ModeAsk, true)
	own := func(f *wire.Folder, id, what, to string) { set(f, id, what, to); mark(f, id, what) }
	say := func(what, model, to string) func(list []wire.Folder) []wire.Folder {
		return func(list []wire.Folder) []wire.Folder {
			c := wire.Change{Folder: "/w/new/in", Account: "a", Model: model, What: what, To: to}
			if what == wire.Sandbox {
				c.Account = ""
			}
			now, _, err := Apply(list, c)
			if err != nil {
				t.Fatal(err)
			}
			return Fill(now, s)
		}
	}
	for _, c := range []struct {
		name  string
		start func(old, in, deep, place *wire.Folder)
		since func(list []wire.Folder) []wire.Folder
		check func(f, deep *wire.Folder) bool
		more  string // what the table says that a person allowed
	}{
		{"commands", func(old, in, deep, place *wire.Folder) { own(old, "a", wire.Run, wire.No) }, say(wire.Run, "", wire.Asks),
			func(f, deep *wire.Folder) bool { return level(f, "a", wire.Run) == wire.No }, ""},
		{"commands that asked before", func(old, in, deep, place *wire.Folder) { own(old, "a", wire.Run, wire.Asks) }, say(wire.Run, "", wire.No),
			func(f, deep *wire.Folder) bool { return level(f, "a", wire.Run) == wire.No }, ""},
		{"the account", func(old, in, deep, place *wire.Folder) { own(old, "a", wire.Who, wire.No) }, say(wire.Who, "", wire.Asks),
			func(f, deep *wire.Folder) bool { return level(f, "a", wire.Who) == wire.No }, ""},
		{"a model", func(old, in, deep, place *wire.Folder) {
			old.Models["a"] = map[string]string{"m": wire.No}
			in.Path, deep.Path = "/w/other", "/w/other/deep" // it has no rules
		}, func(list []wire.Folder) []wire.Folder { return say(wire.Who, "m", wire.Asks)(Own(list, to, s)) },

			func(f, deep *wire.Folder) bool { return Level(f, "a", "m") == wire.No }, ""},
		{"the sandbox beside direct work", func(old, in, deep, place *wire.Folder) {
			place.Sandbox, place.Direct = false, true
			markPlace(place)
		}, say(wire.Sandbox, "", wire.Yes),
			func(f, deep *wire.Folder) bool { return !f.Direct && f.Sandbox }, ""},
		{"a folder in it", func(old, in, deep, place *wire.Folder) {
			own(old, "a", wire.Run, wire.No)
			own(deep, "a", wire.Net, wire.Asks)
		}, say(wire.Run, "", wire.Asks), func(f, deep *wire.Folder) bool { return level(deep, "a", wire.Run) == wire.No }, ""},
		{"commands that asked in auto mode", func(old, in, deep, place *wire.Folder) {
			own(old, "a", wire.Run, wire.Asks)
			own(old, "a", wire.Auto, wire.Yes)
			own(place, "a", wire.Run, wire.No)
			in.Path, deep.Path = "/w/other", "/w/other/deep"
		}, func(list []wire.Folder) []wire.Folder { return say(wire.Run, "", wire.No)(Own(list, to, s)) },
			func(f, deep *wire.Folder) bool { return level(f, "a", wire.Run) == wire.No && !GoesOn(f, "a") }, ""},
		{"an own model that a person let ask", func(old, in, deep, place *wire.Folder) {
			old.Models["own"] = map[string]string{"n": wire.Asks} // without that it reads there, as one that nobody set
			in.Path, deep.Path = "/w/other", "/w/other/deep"
		}, func(list []wire.Folder) []wire.Folder { return say(wire.Net, "", wire.No)(Own(list, to, s)) },
			func(f, deep *wire.Folder) bool { return f.Models["own"]["n"] == wire.Asks }, ""},
		{"a right that was no at the old place is made more", func(old, in, deep, place *wire.Folder) {
			own(old, "a", wire.Run, wire.No)
			own(place, "a", wire.Run, wire.Asks)
		}, say(wire.Run, "", wire.Yes), func(f, deep *wire.Folder) bool { return level(f, "a", wire.Run) == wire.Yes }, wire.Run},
		{"something else is made less", func(old, in, deep, place *wire.Folder) {
			own(old, "a", wire.Run, wire.No)
			own(place, "a", wire.Run, wire.Yes)
		}, say(wire.Net, "", wire.No), func(f, deep *wire.Folder) bool {
			return level(f, "a", wire.Run) == wire.No && level(f, "a", wire.Net) == wire.No
		}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			list := two(func(old, in, deep, place *wire.Folder) {
				for _, f := range []*wire.Folder{old, place} {
					f.Who["a"] = every
					mark(f, "a", wire.Who, wire.Write, wire.Run, wire.Net, wire.Push)
				}
				own(in, "b", wire.Net, wire.No) // rules of its own, and nothing of a
				own(deep, "b", wire.Net, wire.No)
				c.start(old, in, deep, place)
			})
			list = Fill(list, s)
			there, _, err := Move(list, from, to, false, s)
			if err != nil {
				t.Fatal(err)
			}
			now := c.since(Clone(there))
			back, table, err := Back(now, inOf(list, from), inOf(there, to), to, from, s)
			if err != nil {
				t.Fatal(err)
			}
			if !c.check(Around(back, from), Around(back, from+"/deep")) {
				t.Errorf("then\n%s\nback\n%s", shown(inOf(now, to)), shown(inOf(back, from)))
			}
			for _, r := range table.Rows {
				if r.More && (r.Folder == from || r.Folder == to) && r.What == c.more {
					return
				}
			}
			if c.more != "" {
				t.Errorf("the table does not say that a person allowed it: %q", said(table.Rows))
			}
		})
	}
}

// A yes of a session is taken off where it begins to do something, and stays where it did.
func TestWhichYesesWakeUp(t *testing.T) {
	s := setting(wire.ModeAsk, true)
	at := func(change func(f *wire.Folder)) Place {
		f := wire.Folder{Path: "/w", Sandbox: true, Who: map[string]wire.Rule{"a": {}}, Always: map[string][]string{}}
		if change != nil {
			change(&f)
		}
		return Place{[]wire.Folder{f}, "/w"}
	}
	rule := func(r wire.Rule) func(*wire.Folder) { return func(f *wire.Folder) { f.Who["a"] = r } }
	asksAll := wire.Rule{Write: wire.Asks, Run: wire.Asks, Net: wire.Asks, Push: wire.Asks}
	but := func(what, to string) wire.Rule { r := asksAll; *field(&r, what) = to; return r }
	auto := func(f *wire.Folder) { f.Who["a"] = every; f.Always["a"] = []string{kinds.Auto} }
	local := func(f *wire.Folder) { f.Who["a"] = asksAll; f.Local = true }
	merges := func(f *wire.Folder) { auto(f); f.Direct = true }
	for _, c := range []struct {
		name, kind string
		was, now   func(*wire.Folder)
		want       bool
	}{
		{"it did it there too", kinds.Run + "make", rule(asksAll), rule(asksAll), false},
		{"commands were refused", kinds.Run + "make", rule(but(wire.Run, wire.No)), rule(asksAll), true},
		{"and are now", kinds.Run + "make", rule(asksAll), rule(but(wire.Run, wire.No)), false},
		{"away from GitHub", kinds.Issues + "me/shop", local, rule(asksAll), true},
		{"away from GitHub now", kinds.Issues + "me/shop", rule(asksAll), local, false},
		{"it went on by itself", kinds.Issues + "me/shop", auto, rule(asksAll), true},
		{"it goes on by itself now", kinds.Issues + "me/shop", rule(asksAll), auto, false},
		{"the internet was closed", kinds.Reach + "example.com", rule(but(wire.Net, wire.No)), rule(asksAll), true},
		{"files were closed", kinds.Write, rule(but(wire.Write, wire.No)), rule(asksAll), true},
		{"it is a lasting one there", kinds.Search, rule(asksAll), func(f *wire.Folder) { f.Who["a"] = asksAll; f.Always["a"] = []string{kinds.Search} }, false},
		{"a model was refused", kinds.Run + "make", func(f *wire.Folder) {
			f.Who["a"], f.Models = asksAll, map[string]map[string]string{"a": {"m": wire.No}}
		}, func(f *wire.Folder) {
			f.Who["a"], f.Models = asksAll, map[string]map[string]string{"a": {"n": wire.No}}
		}, true},
		{"a session gets a copy of that repository", kinds.Issues + "me/shop", rule(asksAll), func(f *wire.Folder) { f.Who["a"], f.Repos = asksAll, []string{"me/shop"} }, true},
		{"it got one there", kinds.Issues + "me/shop", func(f *wire.Folder) { f.Who["a"], f.Repos = asksAll, []string{"me/shop"} }, rule(asksAll), false},
		{"merging was refused", kinds.Land + "me/shop", rule(but(wire.Push, wire.No)), merges, true},
		{"merging is approved there already", kinds.Land + "me/shop", rule(but(wire.Push, wire.No)), func(f *wire.Folder) {
			merges(f)
			f.Always[""] = []string{kinds.Land + "me/shop"}
		}, false},
		{"it was a lasting one", kinds.Search, func(f *wire.Folder) { f.Who["a"] = asksAll; f.Always["a"] = []string{kinds.Search} }, rule(asksAll), true},
	} {
		if got := Wakes(at(c.was), at(c.now), "a", c.kind, s); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	if x := at(rule(asksAll)); More(x, x, "a", "", s) || !More(at(rule(but(wire.Net, wire.No))), x, "a", "", s) || !More(Place{nil, "/w"}, x, "a", "", s) || More(x, Place{nil, "/w"}, "a", "", s) {
		t.Error("what is more is wrong")
	}
}

// around gives a folder with a rule of its own in one of two folders, moved to the other one, and put back
// after a person changed something around the old place. It also gives what the folder would have if it had
// never moved.
func around(t *testing.T, s Setting, since func(list []wire.Folder) []wire.Folder) (back, never []wire.Folder, rows []Row) {
	t.Helper()
	const from, to = "/w/old/in", "/w/new/in"
	list := two(func(old, in, deep, place *wire.Folder) {
		for _, f := range []*wire.Folder{old, in, deep, place} {
			f.Who["a"] = wire.Rule{Net: wire.Asks, Push: wire.Asks}
		}
		set(in, "a", wire.Net, wire.No) // a rule of its own, about something else
		mark(in, "a", wire.Net)
	})
	list = Fill(list, s)
	there, _, err := Move(list, from, to, false, s)
	if err != nil {
		t.Fatal(err)
	}
	back, table, err := Back(since(Clone(there)), inOf(list, from), inOf(there, to), to, from, s)
	if err != nil {
		t.Fatal(err)
	}
	return back, since(Clone(list)), table.Rows
}

// allowed is a yes of a person in the window for the folder around the old place, as App.plannedFrom does it.
func allowed(t *testing.T, s Setting, c wire.Change) func(list []wire.Folder) []wire.Folder {
	return func(list []wire.Folder) []wire.Folder {
		c.Folder = "/w/old"
		now, _, err := Apply(list, c)
		if err != nil {
			t.Fatal(err)
		}
		return Loosen(Fill(now, s), s, c)
	}
}

// Direct work that a person allowed around the old place meanwhile counts for the folder that comes back,
// as for one that never moved, and the folder gets no rule about it that nobody gave.
func TestBackFollowsDirectWorkAllowedMeanwhile(t *testing.T) {
	s := setting(wire.ModeAsk, true)
	back, never, rows := around(t, s, allowed(t, s, wire.Change{What: wire.Direct, To: wire.Yes}))
	f, want := Find(back, "/w/old/in"), Find(never, "/w/old/in")
	if !want.Direct || !f.Direct || Marked(f, "", wire.Place) || Marked(f, "", wire.Direct) {
		t.Errorf("it is %+v, and without the move it is %+v", f, want)
	}
	if !slices.ContainsFunc(rows, func(r Row) bool {
		return r.Folder == "/w/old/in" && r.What == wire.Direct && r.To == wire.Yes && r.More
	}) {
		t.Errorf("the table does not say it: %q", said(rows))
	}
}

// In a setup that nobody confirmed, what no rule says stays as it was before the move. Nobody can tell there
// whether a folder that never moved had followed, and following could give more than that one has. So the
// folder has less then, and the table says so.
func TestBackSaysWhereItStaysBehind(t *testing.T) {
	for _, c := range []struct {
		mode string // in which a yes says the same as the setting, so that it is no rule
		wire.Change
	}{
		{wire.ModeAsk, wire.Change{What: wire.Direct, To: wire.Yes}},
		{wire.ModeAuto, wire.Change{What: wire.Net, Account: "b", To: wire.Yes}},
		{wire.ModeAuto, wire.Change{What: wire.Push, Account: "a", To: wire.Yes}},
	} {
		s := setting(c.mode, false)
		s.Direct = true
		has := func(list []wire.Folder, path string) string {
			if f := Find(list, path); c.What != wire.Direct {
				return level(f, c.Account, c.What)
			} else {
				return yesNo(f.Direct)
			}
		}
		says := func(rows []Row) bool {
			return slices.ContainsFunc(rows, func(r Row) bool {
				return r.Folder == "/w/old/in" && r.What == c.What && r.Account == c.Account && r.Text == behindText && r.To != wire.Yes && !r.More
			})
		}
		back, never, rows := around(t, s, allowed(t, s, c.Change))
		if has(back, "/w/old") != wire.Yes || has(never, "/w/old/in") != wire.Yes || has(back, "/w/old/in") == wire.Yes {
			t.Fatalf("%s: %s around it, %s in it, and %s without the move", c.What, has(back, "/w/old"), has(back, "/w/old/in"), has(never, "/w/old/in"))
		}
		if !says(rows) {
			t.Errorf("%s: the table does not say that it stays behind: %q", c.What, said(rows))
		}
		if _, _, rows = around(t, s, func(list []wire.Folder) []wire.Folder { return list }); says(rows) {
			t.Errorf("%s: the table says it though nothing changed: %q", c.What, said(rows))
		}
	}

	// Following could give more: a no around it that is taken away again leaves one that never moved at no.
	s := setting(wire.ModeAsk, false)
	list := Fill(two(func(old, in, deep, place *wire.Folder) {
		for _, f := range []*wire.Folder{old, in, deep, place} {
			f.Who["a"] = every
		}
		set(old, "a", wire.Net, wire.No)
		mark(old, "a", wire.Net)
	}), s)
	now, _, err := Apply(list, wire.Change{Folder: "/w/old", Account: "a", What: wire.Net})
	if err != nil {
		t.Fatal(err)
	}
	if now = Fill(now, s); level(Find(now, "/w/old/in"), "a", wire.Net) != wire.No || level(Find(now, "/w/old"), "a", wire.Net) == wire.No {
		t.Errorf("a folder that never moved follows here, so one that comes back can too: %+v", Find(now, "/w/old/in"))
	}
	if Marked(Find(now, "/w/old"), "a", wire.Net) {
		t.Error("it is still a rule")
	}
}
