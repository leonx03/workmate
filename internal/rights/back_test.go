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
			for i := range 100 {
				list, s := places(r)
				way := ways[r.IntN(len(ways))]
				if way[0] == "/w" || way[0] == "/x" { // so that the folder around it is not in the way
					list = slices.DeleteFunc(list, func(f wire.Folder) bool { return Within(way[1], f.Path) })
				}
				if s.Chosen = i%5 > 0; s.Chosen { // before that, what nobody set can be less than it was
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
				} else if s.Chosen && !reflect.DeepEqual(a, b) {
					t.Fatalf("list %d, %v, keep %v, %s:\n%s\nback\n%s", i, way, i%2 == 0, s.Mode, shown(a), shown(b))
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
			if done < 40 {
				t.Errorf("only %d lists could move", done)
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
		"no place, and it": {Fill(slices.DeleteFunc(Clone(there), func(f wire.Folder) bool { return Within(to, f.Path) }), s), to, "/y/in"},
	} {
		if _, _, err := Back(x.list, nil, nil, x.from, x.to, s); err == nil {
			t.Errorf("%s: it can be put back", name)
		}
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
