package rights

import (
	"cmp"
	"fmt"
	"maps"
	"math/rand/v2"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

func TestRebase(t *testing.T) {
	for _, c := range []struct{ from, to, path, want string }{
		{"/a/b", "/a/x", "/a/b", "/a/x"},
		{"/a/b", "/a/x", "/a/b/c/D", "/a/x/c/D"},
		{"/a/b", "/a/x", "/a/bc", "/a/bc"},
		{"/a/b", "/a/x", "/a/bc/b", "/a/bc/b"},
		{"/a/b", "/a/x", "/a", "/a"},
		{"/a/b", "/a/x", "/a/B/c", "/a/B/c"},
		{"/a/b", "/a/x", "/a/b/../c", "/a/b/../c"},
		{"/a/b/", "/a/x/", "/a/b/c", "/a/x/c"},
		{"/a/b", "/a/B", "/a/b/c", "/a/B/c"},
		{"/a/b", "/c/d/b", "/a/b/a/b", "/c/d/b/a/b"},
		{`D:\Work\Shop`, `D:\Work\Store`, `D:\Work\Shop\.workmate\one`, `D:\Work\Store\.workmate\one`},
		{`D:\Work\Shop`, `D:\Work\Store`, `d:\work\SHOP\Site`, `D:\Work\Store\Site`},
		{`D:\Work\Shop`, `D:\Work\Store`, `D:/Work/Shop/Site`, `D:\Work\Store/Site`},
		{`D:\Work\Shop`, `D:\Work\Store`, `D:\Work\Shops`, `D:\Work\Shops`},
		{`D:\Work\Shop`, `D:\Work\shop`, `D:\Work\Shop\a`, `D:\Work\shop\a`},
		{`D:\İstanbul`, `D:\Ankara`, `D:\İstanbul\Site`, `D:\Ankara\Site`}, // small letters are longer here
		{`\\server\share\Shop`, `\\server\share\Store`, `\\server\share\Shop\a`, `\\server\share\Store\a`},
		{"/a/b", "/a/x", "", ""},
		{"/a/b", "/a/x", "a/b", "a/b"},
		{"", "/a/x", "/a/b", "/a/b"},
	} {
		got := Rebase(c.from, c.to, c.path)
		if got != c.want {
			t.Errorf("%q from %q to %q: %q, want %q", c.path, c.from, c.to, got, c.want)
		}
		if again := Rebase(c.from, c.to, got); again != got {
			t.Errorf("%q from %q to %q: %q the second time", c.path, c.from, c.to, again)
		}
	}
}

func TestRename(t *testing.T) {
	at := func(path string, change func(*wire.Folder)) wire.Folder {
		return work(func(f *wire.Folder) {
			f.Path, f.Root = path, false
			if change != nil {
				change(f)
			}
		})
	}
	closed := func(f *wire.Folder) { f.Local = true }
	along := func(f *wire.Folder) { f.Local, f.LocalAround = true, true }
	open := func(f *wire.Folder) { f.OnlyFor = "me/shop" }
	was := []wire.Folder{
		at("/w", closed), at("/w/shop", open), at("/w/shop/deep", open), at("/w/shop/plain", nil), at("/w/shop/shut", along),
		at("/w/shopping", open), at("/w/site", open),
	}
	before := Clone(was)
	now := Rename(was, "/w/shop", "/w/store")
	if !Same(was, before) {
		t.Error("it changed the list that it was given")
	}
	shut := func(f *wire.Folder) { f.Local, f.OnlyFor = true, "me/shop" }
	want := []wire.Folder{
		// What was open for one repository closes, with all in it, as when it leads elsewhere.
		at("/w", closed), at("/w/store", shut), at("/w/store/deep", shut), at("/w/store/plain", along), at("/w/store/shut", along),
		at("/w/shopping", open), at("/w/site", open),
	}
	if !Same(now, want) {
		t.Errorf("%s\nwant\n%s", shown(now), shown(want))
	}
	if again := Rename(now, "/w/shop", "/w/store"); !Same(again, now) {
		t.Errorf("the second time: %s", shown(again))
	}
	if !Wider(Rename(now, "/w/store", "/w/shop"), was) {
		t.Error("back again it is open")
	}

	// Without such an opening nothing changes but the paths, in either system.
	for _, c := range [][3]string{{"/w", "/work", "/work/a"}, {`D:\W`, `D:\w`, `D:\w\a`}} {
		sep := c[0][len(c[0])-2 : len(c[0])-1]
		list := []wire.Folder{at(c[0], closed), at(c[0]+sep+"a", along), at(c[0]+sep+"a"+sep+"b", nil)}
		now := Rename(list, c[0], c[1])
		if now[0].Path != c[1] || now[1].Path != c[2] {
			t.Errorf("%s", shown(now))
		}
		for i := range now {
			now[i].Path = list[i].Path
		}
		if !Same(now, list) {
			t.Errorf("more than the paths changed:\n%s\n%s", shown(list), shown(now))
		}
	}
}

// two gives two places next to each other, with a folder in the first one that has rules of
// its own, and one deeper. One without any is not in the list.
func two(change func(old, in, deep, place *wire.Folder)) []wire.Folder {
	list := []wire.Folder{}
	for _, p := range []string{"/w", "/w/old", "/w/old/in", "/w/old/in/deep", "/w/new"} {
		list = append(list, wire.Folder{Path: p, Root: p == "/w", Sandbox: true, Who: map[string]wire.Rule{}, Always: map[string][]string{}, Models: map[string]map[string]string{}, Known: map[string][]string{}})
	}
	change(&list[1], &list[2], &list[3], &list[4])
	return list
}

// goes moves a folder, and fails if that is not possible or changes the list it was given.
func goes(t *testing.T, list []wire.Folder, from, to string, keep bool, s Setting) ([]wire.Folder, []Row) {
	t.Helper()
	before := Clone(list)
	now, rows, err := Move(list, from, to, keep, s)
	if err != nil {
		t.Fatalf("%s to %s: %v\n%s", from, to, err, shown(list))
	}
	if !Same(list, before) {
		t.Fatalf("%s to %s: it changed the list that it was given\n%s", from, to, shown(list))
	}
	if again := Fill(now, s); !Same(again, now) {
		t.Fatalf("%s to %s: filling in changes it:\n%s\n%s", from, to, shown(now), shown(again))
	}
	return now, rows
}

func said(rows []Row) (out []string) {
	for _, r := range rows {
		id, m := r.Account, r.Model
		if r.Later {
			id = "later"
		}
		if r.Unknown {
			m = "?"
		}
		text := strings.Join(strings.Fields(strings.Join([]string{r.Folder, id, m, r.What, r.Repo, strings.ReplaceAll(r.Allow, " ", ":"), r.Was, r.To}, " ")), " ")
		if r.More {
			text += " more"
		}
		if r.Place != "" {
			text += " but " + r.Place
		}
		if r.Apart {
			text += " apart"
		}
		if len(r.Covers) > 0 {
			text += " with " + strings.Join(r.Covers, " ")
		}
		out = append(out, text)
	}
	return out
}

// but gives the rows that are not about what an own model reads. That has a test of its own.
func but(rows []Row) []Row {
	return slices.DeleteFunc(slices.Clone(rows), func(r Row) bool { return r.What == Reads })
}

// counted is all that counts in a folder, for each account and model, also one that the
// list does not name. GitHub is not in it: that has a table of its own.
func counted(list []wire.Folder, path string, s Setting) string {
	f := Around(list, path)
	out := []string{fmt.Sprint(f.Sandbox, f.Direct, f.NoVPN)}
	for _, id := range slices.Sorted(maps.Keys(s.Accounts)) {
		for _, m := range []string{"", "m", "n", "later"} {
			out = append(out, id+" with "+m+": "+Level(f, id, m)+" "+Reach(f, id, m))
		}
		for _, what := range marks {
			l := level(f, id, what)
			out = append(out, id+" "+what+": "+Least(l, l))
		}
		out = append(out, fmt.Sprint(id, GoesOn(f, id), Free(f, id), slices.Sorted(slices.Values(f.Always[id]))))
	}
	return strings.Join(out, "\n")
}

// Each right, in both directions, for a folder without rules of its own, for one with rules
// where nobody set this, for one deeper, and for one where a person set it.
func TestMoveEachRight(t *testing.T) {
	s := setting(wire.ModeAsk, true)
	s.Desk = true
	place := func(sandbox, direct bool) func(*wire.Folder) {
		return func(f *wire.Folder) { f.Sandbox, f.Direct = sandbox, direct; markPlace(f) }
	}
	type side struct {
		put  func(*wire.Folder)
		says string
	}
	type kind struct {
		name, what string
		less, more side
	}
	kinds := []kind{{"directly on the computer", wire.Direct, side{place(true, false), wire.No}, side{place(true, true), wire.Yes}},
		{"the sandbox", wire.Sandbox, side{place(true, true), wire.Yes}, side{place(false, true), wire.No}}}
	for _, id := range []string{"a", "own"} {
		for _, what := range marks {
			for _, x := range [][2]string{{wire.No, wire.Asks}, {wire.No, wire.Yes}, {wire.Asks, wire.Yes}} {
				if what == wire.Desk && x[1] == wire.Yes || what == wire.Auto && (x[0] != wire.No || x[1] != wire.Yes) {
					continue
				}
				to := func(l string) side {
					return side{func(f *wire.Folder) {
						for _, w := range marks[1:5] { // so that auto mode is only about itself
							set(f, id, w, wire.Yes)
							mark(f, id, w)
						}
						set(f, id, what, l)
						mark(f, id, what)
					}, l}
				}
				kinds = append(kinds, kind{id + " " + what + " " + x[0] + " and " + x[1], id + " " + what, to(x[0]), to(x[1])})
			}
		}
	}
	for _, c := range kinds {
		for _, up := range []bool{true, false} {
			from, to := c.less, c.more
			if !up {
				from, to = to, from
			}
			list := Fill(two(func(old, in, deep, place *wire.Folder) { from.put(old); to.put(place) }), s)
			for _, path := range []string{"/w/old/in", "/w/old/plain"} {
				name := fmt.Sprintf("%s, more: %v, %s", c.name, up, path)
				now, rows := goes(t, list, path, "/w/new/x", false, s)
				want := []string{}
				for _, p := range []string{"/w/new/x", "/w/new/x/deep"} {
					if p == "/w/new/x/deep" && path == "/w/old/plain" {
						continue
					}
					if counted(now, p, s) != counted(list, "/w/new", s) {
						t.Errorf("%s: %s does not follow the new place:\n%s", name, p, shown(now))
					}
					text := p + " " + c.what + " " + from.says + " " + to.says
					if up {
						text += " more"
					}
					want = append(want, text)
				}
				got := slices.DeleteFunc(said(but(rows)), func(r string) bool { return strings.Contains(r, " auto ") && !strings.Contains(c.what, "auto") })
				if !slices.Equal(got, want) {
					t.Errorf("%s: the table says\n%s\nwant\n%s", name, strings.Join(got, "\n"), strings.Join(want, "\n"))
				}

				now, rows = goes(t, list, path, "/w/new/x", true, s)
				if len(but(rows)) > 0 || counted(now, "/w/new/x", s) != counted(list, path, s) || path == "/w/old/in" && counted(now, "/w/new/x/deep", s) != counted(list, "/w/old/in/deep", s) {
					t.Errorf("%s: keeping it changes %q:\n%s", name, said(rows), shown(now))
				}
			}
			// What a person set in the folder goes along, and the one in it follows that. Where
			// the new place gives less, the table says that it goes on.
			own := Fill(two(func(old, in, deep, place *wire.Folder) { from.put(old); from.put(in); to.put(place) }), s)
			goesOn := []string{}
			for _, p := range []string{"/w/new/x", "/w/new/x/deep"} {
				if !up {
					goesOn = append(goesOn, p+" "+c.what+" "+from.says+" "+from.says+" but "+to.says)
				}
			}
			if now, rows := goes(t, own, "/w/old/in", "/w/new/x", false, s); !slices.Equal(said(rows), goesOn) || counted(now, "/w/new/x/deep", s) != counted(own, "/w/old/in/deep", s) {
				t.Errorf("%s, more: %v: a rule of its own does not go along: %q", c.name, up, said(rows))
			}
		}
	}
}

// Models, the VPN and lasting yeses are not filled in. A folder without rules of its own has
// those of the new place, and one with rules keeps its own, whichever button it is.
func TestMoveWhatIsNotFilledIn(t *testing.T) {
	s := setting(wire.ModeAsk, true)
	list := Fill(two(func(old, in, deep, place *wire.Folder) {
		for _, f := range []*wire.Folder{old, in, deep, place} {
			for id := range s.Accounts {
				set(f, id, wire.Who, wire.Asks)
			}
			set(f, "a", wire.Who, wire.Yes)
		}
		mark(old, "a", wire.Who)
		mark(place, "a", wire.Who)
		old.Models["a"], in.Models["a"], place.Models["a"] = map[string]string{"m": wire.No}, map[string]string{"m": wire.No}, map[string]string{"n": wire.No}
		place.NoVPN = true
		old.Always["a"], in.Always["a"], place.Always["a"] = []string{kinds.Site + "a.example"}, []string{kinds.Site + "a.example"}, []string{kinds.Site + "b.example"}
		old.Repos, place.Repos = []string{"me/one"}, []string{"me/two"}
		mark(old, "", wire.Others)
	}), s)
	follow := []string{
		"/w/new/x vpn yes no more", "/w/new/x others yes no more",
		"/w/new/x a m account no yes more", "/w/new/x a n account yes no",
		"/w/new/x a always site:a.example yes no", "/w/new/x a always site:b.example no yes more",
	}
	// What goes on although the new place says less stands there too.
	goesOn := []string{
		"/w/new/x others yes no more", "/w/new/x a n account yes yes but no", "/w/new/x a always site:a.example yes yes but no",
		"/w/new/x/deep others yes no more", "/w/new/x/deep a ? account yes yes but no", "/w/new/x/deep a n account yes yes but no",
	}
	for _, c := range []struct {
		path string
		keep bool
		want []string
	}{
		{"/w/old/plain", false, follow},
		{"/w/old/plain", true, nil},
		{"/w/old/in", false, goesOn},
		{"/w/old/in", true, nil},
	} {
		now, rows := goes(t, list, c.path, "/w/new/x", c.keep, s)
		rows = slices.DeleteFunc(but(rows), func(r Row) bool { return r.Repo != "" }) // see TestMoveCopiesOfRepositories
		if got := said(rows); !slices.Equal(got, c.want) {
			t.Errorf("%s, keep %v:\n%s\nwant\n%s", c.path, c.keep, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
		was := counted(list, c.path, s)
		if c.path == "/w/old/plain" && !c.keep {
			was = counted(list, "/w/new", s)
		}
		if counted(now, "/w/new/x", s) != was {
			t.Errorf("%s, keep %v: other rights:\n%s", c.path, c.keep, shown(now))
		}
		later := s
		later.Accounts = maps.Clone(s.Accounts)
		later.Accounts["z"] = false
		if got, want := Level(Around(Fill(now, later), "/w/new/x"), "z", "m") == wire.No, c.keep; got != want {
			t.Errorf("%s, keep %v: a later account is kept out: %v", c.path, c.keep, got)
		}
	}
	// For which models a yes is goes with the yes.
	list = Fill(two(func(old, in, deep, place *wire.Folder) {
		for _, f := range []*wire.Folder{old, in, deep, place} {
			set(f, "a", wire.Who, wire.Yes)
			set(f, "b", wire.Who, wire.Yes)
			f.Known["a"], f.Known["b"] = []string{"m"}, []string{"m"}
		}
		place.Known["a"], place.Known["b"] = []string{"n"}, []string{"n"}
		mark(old, "a", wire.Who)
		mark(place, "a", wire.Who)
		mark(in, "b", wire.Who)
	}), s)
	now, _ := goes(t, list, "/w/old/in", "/w/new/x", false, s)
	for _, p := range []string{"/w/new/x", "/w/new/x/deep"} {
		if f := Find(now, p); !slices.Equal(f.Known["a"], []string{"n"}) || !slices.Equal(f.Known["b"], []string{"m"}) {
			t.Errorf("%s: the yes is for %v", p, f.Known)
		}
	}
}

// A model with a yes of its own goes on where the account may not work any more, and so do the
// VPN and a lasting yes of a folder with rules of its own. The table says each of these.
func TestMoveWhatGoesOn(t *testing.T) {
	s := setting(wire.ModeAsk, true)
	for _, c := range []struct {
		what          string
		models        map[string]string
		before, place string // of the account
		at            map[string]string
		want          []string
	}{
		{"never at the new place", map[string]string{"m": wire.Yes}, wire.Yes, wire.No, nil,
			[]string{"a account yes no", "a ? account ask no", "a m account yes yes but no"}},
		{"ask at the new place", map[string]string{"m": wire.Yes, "n": wire.No}, wire.Yes, wire.Asks, nil,
			[]string{"a account yes ask", "a ? account no no", "a m account yes yes but ask", "a n account no no"}},
		{"never at both", map[string]string{"m": wire.Yes}, wire.No, wire.No, nil,
			[]string{"a m account yes yes but no"}},
		{"never at both, but for that model", map[string]string{"m": wire.Yes}, wire.No, wire.No, map[string]string{"m": wire.Yes}, nil},
		{"never before", map[string]string{"m": wire.No}, wire.No, wire.Yes, nil,
			[]string{"a account no yes more", "a ? account no no", "a m account no no"}},
	} {
		list := Fill(two(func(old, in, deep, place *wire.Folder) {
			set(old, "a", wire.Who, c.before)
			set(place, "a", wire.Who, c.place)
			mark(old, "a", wire.Who)
			mark(place, "a", wire.Who)
			in.Models["a"], deep.Models["a"], place.Models["a"] = c.models, c.models, c.at
		}), s)
		now, rows := goes(t, list, "/w/old/in", "/w/new/x", false, s)
		want := []string{}
		for _, p := range []string{"/w/new/x", "/w/new/x/deep"} {
			for _, x := range c.want {
				want = append(want, p+" "+x)
			}
		}
		if got := said(rows); !slices.Equal(got, want) || Level(Find(now, "/w/new/x"), "a", "m") != c.models["m"] {
			t.Errorf("%s:\n%s\nwant\n%s", c.what, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
	// If only one model that nobody knows changes, that is not the account.
	list := Fill(two(func(old, in, deep, place *wire.Folder) {
		for _, f := range []*wire.Folder{old, place} {
			set(f, "a", wire.Who, wire.Yes)
			mark(f, "a", wire.Who)
		}
		place.Models["a"] = map[string]string{"m": wire.Yes}
	}), s)
	if _, rows := goes(t, list, "/w/old/plain", "/w/new/x", false, s); !slices.Equal(said(rows), []string{"/w/new/x a ? account yes ask"}) {
		t.Errorf("only for a model that nobody knows: %q", said(rows))
	}

	list = Fill(two(func(old, in, deep, place *wire.Folder) {
		in.NoVPN, in.Always["a"] = true, []string{kinds.Site + "a.example", kinds.Issues + "me/shop"}
	}), s)
	want := []string{"/w/new/x vpn no no but yes", "/w/new/x a always issues:me/shop yes yes but no", "/w/new/x a always site:a.example yes yes but no"}
	if _, rows := goes(t, slices.Delete(list, 3, 4), "/w/old/in", "/w/new/x", false, s); !slices.Equal(said(rows), want) {
		t.Errorf("it says %q", said(rows))
	}

	// The account goes on where the new place says never, and there one model of it has a yes.
	list = Fill(slices.Delete(two(func(old, in, deep, place *wire.Folder) {
		for f, l := range map[*wire.Folder]string{old: wire.Yes, in: wire.Yes, place: wire.No} {
			set(f, "a", wire.Who, l)
			mark(f, "a", wire.Who)
		}
		place.Models["a"] = map[string]string{"m": wire.Yes}
	}), 3, 4), s)
	want = []string{"/w/new/x a account yes yes but no", "/w/new/x a m account yes yes"}
	if _, rows := goes(t, list, "/w/old/in", "/w/new/x", false, s); !slices.Equal(said(rows), want) {
		t.Errorf("one model with a yes at the new place: %q", said(rows))
	}

	// Auto mode at the new place lets go on what a lasting yes does, but for a command, and
	// not where a right there asks.
	s = setting(wire.ModeAuto, true)
	for _, asks := range []bool{false, true} {
		list = Fill(slices.Delete(two(func(old, in, deep, place *wire.Folder) {
			in.Always["a"] = []string{kinds.Site + "a.example", kinds.Run + "make"}
			for _, f := range []*wire.Folder{old, place} {
				if asks {
					set(f, "a", wire.Net, wire.Asks)
					mark(f, "a", wire.Net)
				}
			}
		}), 3, 4), s)
		want = []string{"/w/new/x a always run:make yes yes but no"}
		if asks {
			want = append(want, "/w/new/x a always site:a.example yes yes but no")
		}
		if _, rows := goes(t, list, "/w/old/in", "/w/new/x", false, s); !slices.Equal(said(rows), want) {
			t.Errorf("auto mode at the new place, and a right that asks %v: %q", asks, said(rows))
		}
	}
}

// An own model reads a folder in the one of its session without a question, also if it asks
// before it works there, unless a person set that. So the level alone does not say it.
func TestMoveWhatAnOwnModelReads(t *testing.T) {
	s := setting(wire.ModeAsk, true)
	put := func(f *wire.Folder, level string) {
		if level != "" {
			set(f, "own", wire.Who, level)
			mark(f, "own", wire.Who)
		}
	}
	for _, c := range []struct {
		what, old, place string
		follow, keep     []string
	}{
		{"set, and then by nobody", wire.Asks, "", []string{"own read no yes more"}, nil},
		{"by nobody, and then set", "", wire.Asks, []string{"own read yes no"}, []string{"own read yes no"}},
		{"by nobody", "", "", nil, []string{"own read yes no"}},
		{"set in both", wire.Asks, wire.Asks, nil, nil},
		{"yes, and then by nobody", wire.Yes, "", []string{"own account yes ask", "own read yes yes"}, nil},
		{"yes, and then set", wire.Yes, wire.Asks, []string{"own account yes ask", "own read yes no"}, nil},
		{"never, and then by nobody", wire.No, "", []string{"own account no ask more", "own read no yes more"}, nil},
	} {
		list := Fill(two(func(old, in, deep, place *wire.Folder) { put(old, c.old); put(place, c.place) }), s)
		for _, path := range []string{"/w/old/plain", "/w/old/in/deep"} {
			for keep, want := range map[bool][]string{false: c.follow, true: c.keep} {
				_, rows := goes(t, list, path, "/w/new/x", keep, s)
				got := said(rows)
				for i := range got {
					got[i] = strings.TrimPrefix(got[i], "/w/new/x ")
				}
				if !slices.Equal(got, want) {
					t.Errorf("%s, %s, keep %v: %q, want %q", c.what, path, keep, got, want)
				}
			}
		}
	}
}

// A model on Never reads nothing, also where its account asks and nobody set that. And it
// takes a folder around it to read from.
func TestMoveWhoReadsAtAll(t *testing.T) {
	s := setting(wire.ModeAsk, true)
	asks := func(f *wire.Folder) { set(f, "own", wire.Who, wire.Asks); mark(f, "own", wire.Who) }
	list := Fill(slices.Delete(two(func(old, in, deep, place *wire.Folder) {
		asks(old)
		in.Models["own"] = map[string]string{"m": wire.No}
	}), 3, 4), s)
	want := []string{"/w/new/x own read no yes more", "/w/new/x own ? read no no", "/w/new/x own m read no no"}
	if _, rows := goes(t, list, "/w/old/in", "/w/new/x", false, s); !slices.Equal(said(rows), want) {
		t.Errorf("one model on Never in the folder: %q", said(rows))
	}
	list = Fill(two(func(old, in, deep, place *wire.Folder) { old.Models["own"] = map[string]string{"m": wire.No} }), s)
	want = []string{"/w/new/x own ? account no ask more", "/w/new/x own m account no ask more", "/w/new/x own ? read no yes more", "/w/new/x own m read no yes more"}
	if _, rows := goes(t, list, "/w/old/plain", "/w/new/x", false, s); !slices.Equal(said(rows), want) {
		t.Errorf("one model on Never at the old place: %q", said(rows))
	}

	// The outermost folder: until now nobody worked around it.
	for _, never := range []bool{false, true} {
		list = Fill([]wire.Folder{{Path: "/w", Sandbox: true}, {Path: "/x", Sandbox: true}}, s)
		if want = []string{"/w/x own read no yes more", "/w/x later read no yes more"}; never {
			f := Find(list, "/w")
			set(f, "own", wire.Who, wire.No)
			mark(f, "own", wire.Who)
			set(&list[1], "own", wire.Who, wire.Asks)
			want = []string{"/w/x own account ask no", "/w/x later read no yes more"}
		}
		if _, rows := goes(t, list, "/x", "/w/x", false, s); !slices.Equal(said(rows), want) {
			t.Errorf("the outermost folder, and never around it %v: %q", never, said(rows))
		}
	}
}

// Which repositories a session gets goes by the folder that gives them, and not only by their
// names, and so does pushing from there. No rule of a folder keeps that away.
func TestMoveCopiesOfRepositories(t *testing.T) {
	s := setting(wire.ModeAsk, true)
	list := func(change func(old, in, place *wire.Folder)) []wire.Folder {
		out := two(func(old, in, deep, place *wire.Folder) {
			old.Repos, place.Repos = []string{"me/one"}, []string{"Me/One"}
			for _, f := range []*wire.Folder{old, in, place} {
				for _, what := range []string{wire.Who, wire.Push} {
					set(f, "a", what, wire.Yes)
					mark(f, "a", what)
				}
			}
			change(old, in, place)
		})
		return Fill(slices.Delete(out, 3, 4), s)
	}
	for _, c := range []struct {
		what   string
		list   []wire.Folder
		want   []string
		follow []string // only there
	}{
		{"the same", list(func(old, in, place *wire.Folder) {}), nil, nil},
		{"never at the old place", list(func(old, in, place *wire.Folder) { set(old, "a", wire.Who, wire.No) }),
			[]string{"a repo me/one no yes more", "a push me/one no yes more"}, nil},
		{"never at the new place", list(func(old, in, place *wire.Folder) { set(place, "a", wire.Who, wire.No) }),
			[]string{"a repo me/one yes no"}, []string{"a account yes yes but no"}},
		{"one model at the old place", list(func(old, in, place *wire.Folder) { old.Models["a"] = map[string]string{"m": wire.No} }),
			[]string{"a ? repo me/one no yes more", "a m repo me/one no yes more", "a ? push me/one no yes more", "a m push me/one no yes more"}, nil},
		{"pushing asks at the old place", list(func(old, in, place *wire.Folder) { set(old, "a", wire.Push, wire.Asks) }),
			[]string{"a push me/one ask yes more"}, nil},
		{"the old place is away from GitHub", list(func(old, in, place *wire.Folder) { old.Local = true }),
			[]string{"a push me/one no yes more"}, nil},
		{"the clone at the old place is closed to it", append(list(func(old, in, place *wire.Folder) {}),
			wire.Folder{Path: "/w/old/one", Sandbox: true, Who: map[string]wire.Rule{"a": {Use: wire.No}}, Set: map[string][]string{"a": {wire.Who}}}),
			[]string{"a repo me/one no yes more", "a push me/one no yes more"}, nil},
		{"later ones could not come", list(func(old, in, place *wire.Folder) {
			for id := range s.Accounts {
				set(old, id, wire.Who, wire.Yes)
				set(place, id, wire.Who, wire.Yes)
				mark(old, id, wire.Who)
				mark(place, id, wire.Who)
			}
			mark(old, "", wire.Others)
			place.Repos = []string{"me/two"}
		}), nil, nil},
	} {
		c.list = Fill(c.list, s)
		for _, keep := range []bool{false, true} {
			_, rows := goes(t, c.list, "/w/old/in", "/w/new/x", keep, s)
			got := slices.DeleteFunc(said(but(rows)), func(r string) bool { return !strings.HasPrefix(r, "/w/new/x a ") })
			for i := range got {
				got[i] = strings.TrimPrefix(got[i], "/w/new/x ")
			}
			want := slices.Clone(c.want)
			if !keep {
				want = append(slices.Clone(c.follow), want...)
			}
			if c.what == "later ones could not come" {
				if !keep && !slices.Contains(said(rows), "/w/new/x others yes no more") {
					t.Errorf("%s: %q", c.what, said(rows))
				}
				continue
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s, keep %v:\n%s\nwant\n%s", c.what, keep, strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		}
	}
	// Whoever may work there gets those of the folder around the new place, with both buttons,
	// and the table says that for each account, also for one that comes later.
	all := Fill(two(func(old, in, deep, place *wire.Folder) {
		place.Repos = []string{"me/one"}
		for id := range s.Accounts {
			set(place, id, wire.Who, wire.Yes)
			mark(place, id, wire.Who)
			set(old, id, wire.Who, wire.Yes)
			mark(old, id, wire.Who)
		}
		set(old, "c", wire.Who, wire.No)
	}), setting(wire.ModeAuto, true))
	for _, path := range []string{"/w/old/in", "/w/old/plain"} {
		_, rows := goes(t, all, path, "/w/new/x", true, setting(wire.ModeAuto, true))
		got := slices.DeleteFunc(said(rows), func(r string) bool { return !strings.HasPrefix(r, "/w/new/x ") })
		want := []string{}
		for _, id := range []string{"a", "b", "own", "later"} { // c may not work there
			want = append(want, "/w/new/x "+id+" repo me/one no yes more", "/w/new/x "+id+" push me/one no yes more")
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s, kept: %q", path, got)
		}
	}
	// A clone goes by the name of the repository as it is there, also in other capitals.
	capitals := Fill(append(list(func(old, in, place *wire.Folder) {}),
		wire.Folder{Path: "/w/new/One", Sandbox: true, Who: map[string]wire.Rule{"a": {Use: wire.No}}, Set: map[string][]string{"a": {wire.Who}}}), s)
	if _, rows := goes(t, capitals, "/w/old/in", "/w/new/x", false, s); !slices.Equal(said(rows), []string{"/w/new/x a repo me/one yes no"}) {
		t.Errorf("a clone in other capitals: %q", said(rows))
	}
	// An account that comes later gets them too, where one could not come before.
	s = setting(wire.ModeAuto, true)
	all = Fill(two(func(old, in, deep, place *wire.Folder) { place.Repos = []string{"me/one"}; mark(old, "", wire.Others) }), s)
	for keep, want := range map[bool]bool{false: true, true: false} {
		if _, rows := goes(t, all, "/w/old/in", "/w/new/x", keep, s); slices.Contains(said(rows), "/w/new/x later repo me/one no yes more") != want {
			t.Errorf("later, keep %v: %q", keep, said(rows))
		}
	}
}

// The corners: a model that nobody knows, an account that no folder names yet, and a computer
// where nobody confirmed the setting, so that Fill leaves what no person set as it is.
func TestMoveCorners(t *testing.T) {
	s := setting(wire.ModeAsk, true)
	list := Fill(two(func(old, in, deep, place *wire.Folder) {
		for _, f := range []*wire.Folder{old, place} {
			set(f, "a", wire.Who, wire.Yes)
			mark(f, "a", wire.Who)
		}
		old.Models["a"] = map[string]string{"m": wire.Yes}
	}), s)
	if _, rows := goes(t, list, "/w/old/plain", "/w/new/x", false, s); !slices.Equal(said(rows), []string{"/w/new/x a ? account ask yes more"}) {
		t.Errorf("a model that nobody knows did ask: %q", said(rows))
	}

	s = setting(wire.ModeAuto, false)
	list = Fill(two(func(old, in, deep, place *wire.Folder) {
		for id := range s.Accounts {
			for _, f := range []*wire.Folder{old, in, deep, place} {
				set(f, id, wire.Who, wire.Asks)
			}
		}
		set(old, "a", wire.Who, wire.No)
		mark(old, "a", wire.Who)
		for _, f := range []*wire.Folder{old, in, deep} { // nothing is said of it, but for a model
			delete(f.Who, "b")
			f.Models["b"] = map[string]string{"m": wire.Yes}
		}
	}), s)
	if Level(Find(list, "/w/old/in"), "a", "m") != wire.No || Level(Find(list, "/w/new"), "a", "m") != wire.Asks || Level(Find(list, "/w/old/in"), "b", "m") != wire.Asks {
		t.Fatalf("it is not what this is about:\n%s", shown(list))
	}
	now, _ := goes(t, list, "/w/old/in", "/w/new/x", false, s)
	for _, p := range []string{"/w/new/x", "/w/new/x/deep"} {
		if got := Level(Find(now, p), "a", "m"); got != wire.Asks {
			t.Errorf("%s: it is %s, and the new place says ask", p, got)
		}
	}
	for _, path := range []string{"/w/old/in", "/w/old/plain"} {
		if now, rows := goes(t, list, path, "/w/new/x", true, s); counted(now, "/w/new/x", s) != counted(list, path, s) || len(but(rows)) > 0 {
			t.Errorf("%s: keeping it changes %q:\n%s", path, said(rows), shown(now))
		}
	}
}

// Until a person confirmed the setting, Fill does not look at auto mode that follows nothing
// but that. A folder where a right asks does not get it: it would go on as soon as that
// right is on yes.
func TestMoveGivesNoAutoModeThatWaits(t *testing.T) {
	s := setting(wire.ModeAuto, false)
	for _, asks := range []bool{false, true} {
		list := Fill(slices.Delete(two(func(old, in, deep, place *wire.Folder) {
			for _, f := range []*wire.Folder{old, in, place} {
				f.Who["a"] = every
			}
			mark(old, "a", wire.Auto) // off there
			set(place, "a", wire.Auto, wire.Yes)
			if asks {
				set(in, "a", wire.Push, wire.Asks)
				mark(in, "a", wire.Push)
			}
		}), 3, 4), s)
		now, rows := goes(t, list, "/w/old/in", "/w/new/x", false, s)
		if f := Find(now, "/w/new/x"); level(f, "a", wire.Auto) != yesNo(!asks) || slices.Contains(said(rows), "/w/new/x a auto no yes more") != !asks {
			t.Errorf("pushing asks: %v, and auto mode is %s: %q", asks, level(f, "a", wire.Auto), said(rows))
		}
	}
}

// The table of the plan about GitHub, with both buttons, for a folder and for the ones in
// it, and there and back.
func TestMoveAndGitHub(t *testing.T) {
	s := setting(wire.ModeAsk, true)
	const open, itself, around, one = "linked", "by itself", "only around it", "one repository"
	put := func(f *wire.Folder, how string) {
		f.Local, f.LocalAround = how == itself || how == around, how == around
		if how == one {
			f.OnlyFor = "me/shop"
		}
	}
	for _, c := range []struct {
		what                string
		up, in, deep, place string // how each is before; an empty in has no rules of its own
		follow, keep        string // how that one and the one in it are after
	}{
		{"linked to linked", open, open, open, open, "linked, linked", "linked, linked"},
		{"linked to unlinked", open, open, open, itself, "only around it, only around it", "only around it, only around it"},
		{"no rules, linked to linked", open, "", open, open, "none linked, linked", "linked, linked"},
		{"no rules, linked to unlinked", open, "", open, itself, "none unlinked, only around it", "only around it, only around it"},
		{"around it to unlinked", itself, around, around, itself, "only around it, only around it", "only around it, only around it"},
		{"around it to linked", itself, around, around, open, "linked, linked", "by itself, by itself"},
		{"no rules, around it to linked", itself, "", around, open, "none linked, linked", "by itself, by itself"},
		{"around it to linked, by itself in it", itself, around, itself, open, "linked, by itself", "by itself, by itself"},
		{"no rules, to linked, by itself in it", itself, "", itself, open, "none linked, by itself", "by itself, by itself"},
		{"no rules, around it to unlinked", itself, "", around, itself, "none unlinked, only around it", "only around it, only around it"},
		{"by itself to linked", open, itself, around, open, "by itself, only around it", "by itself, by itself"},
		{"by itself in an unlinked one, to linked", itself, itself, around, open, "by itself, only around it", "by itself, by itself"},
		{"by itself to unlinked", itself, itself, around, itself, "by itself, only around it", "by itself, only around it"},
		{"by itself in a linked one, to unlinked", open, open, itself, itself, "only around it, by itself", "only around it, by itself"},
		{"one repository to linked", itself, one, open, open, "by itself, only around it", "by itself, by itself"},
		{"one repository to unlinked", itself, one, open, itself, "by itself, only around it", "by itself, only around it"},
		{"around it to linked, one repository in it", itself, around, one, open, "linked, by itself", "by itself, by itself"},
		{"no rules, in one for one repository, to linked", one, "", open, open, "by itself, only around it", "by itself, by itself"},
		{"linked to one for one repository", open, open, open, one, "by itself, only around it", "by itself, only around it"},
		{"no rules, linked to one for one repository", open, "", open, one, "by itself, only around it", "by itself, only around it"},
		{"no rules, around it to one for one repository", itself, "", around, one, "by itself, only around it", "by itself, only around it"},
	} {
		list := two(func(old, in, deep, place *wire.Folder) {
			put(old, c.up)
			put(in, c.in)
			put(deep, c.deep)
			put(place, c.place)
		})
		list[0].Local = slices.Contains([]string{c.up, c.place}, one)
		if c.in == "" {
			list = slices.Delete(list, 2, 3)
		}
		list = Fill(list, s)
		look := func(now []wire.Folder, path string) string {
			f := Find(now, path)
			none := ""
			if f == nil {
				none, f = "none ", Around(now, path)
				if f.Local {
					return "none unlinked"
				}
			}
			switch {
			case IsOnly(f):
				return none + one
			case f.Local && f.LocalAround:
				return around
			case f.Local:
				return itself
			}
			return none + open
		}
		both := func(now []wire.Folder, path string) string { return look(now, path) + ", " + look(now, path+"/deep") }
		for keep, want := range map[bool]string{false: c.follow, true: c.keep} {
			now, rows := goes(t, list, "/w/old/in", "/w/new/in", keep, s)
			if got := both(now, "/w/new/in"); got != want {
				t.Errorf("%s, keep %v: %s, want %s", c.what, keep, got, want)
			}
			for _, p := range []string{"in", "in/deep"} {
				was, f := Around(list, "/w/old/"+p), Around(now, "/w/new/"+p)
				i := slices.IndexFunc(rows, func(r Row) bool { return r.Folder == "/w/new/"+p && r.What == wire.Local })
				apart := f.Local && c.place == open
				if (i >= 0) != (was.Local != f.Local || apart) || i >= 0 && (rows[i].More != (was.Local && !f.Local) || rows[i].Apart != apart) {
					t.Errorf("%s, keep %v, %s: the table says %q", c.what, keep, p, said(rows))
				}
				if was.OnlyFor != "" && f.OnlyFor != was.OnlyFor {
					t.Errorf("%s, keep %v, %s: nothing says which repository it was for", c.what, keep, p)
				}
			}
			// Back again it is as before. Only what was open for one repository is not, and what
			// a person kept closed stays that.
			back, _ := goes(t, now, "/w/new/in", "/w/old/in", keep, s)
			if got, was := both(back, "/w/old/in"), both(list, "/w/old/in"); !keep && !slices.Contains([]string{c.up, c.in, c.deep, c.place}, one) && got != was {
				t.Errorf("%s, there and back: %s, and it was %s", c.what, got, was)
			}
			for _, p := range []string{"/w/old/in", "/w/old/in/deep"} {
				if keep && Held(Around(list, p)) && !Around(back, p).Local {
					t.Errorf("%s, kept there and back: %s opened", c.what, p)
				}
			}
		}
	}
}

// From before LocalAround was there nobody knows who closed a folder. It stays closed, also
// in one that opens.
func TestMoveAnOldSetup(t *testing.T) {
	s := setting(wire.ModeAsk, true)
	for _, known := range []bool{false, true} {
		list := Fill(two(func(old, in, deep, place *wire.Folder) {
			old.Local, in.Local, deep.Local, in.LocalAround = true, true, true, known
		}), s)
		for _, keep := range []bool{false, true} {
			want := []string{"/w/new/in local yes yes apart", "/w/new/in/deep local yes yes apart"}
			if known && !keep {
				want[0] = "/w/new/in local yes no more"
			}
			now, rows := goes(t, list, "/w/old/in", "/w/new/in", keep, s)
			if Find(now, "/w/new/in").Local != (keep || !known) || !Find(now, "/w/new/in/deep").Local || !slices.Equal(said(but(rows)), want) {
				t.Errorf("known %v, keep %v: %q\n%s", known, keep, said(rows), shown(now))
			}
		}
	}
}

// What comes with GitHub when it opens stands under it, and yeses that slept do not wake up.
func TestMoveOpensGitHub(t *testing.T) {
	s := setting(wire.ModeAsk, true)
	list := Fill(two(func(old, in, deep, place *wire.Folder) {
		old.Local, in.Local, in.LocalAround, deep.Local, deep.LocalAround = true, true, true, true, true
		for _, f := range []*wire.Folder{old, in, place} {
			set(f, "a", wire.Push, wire.Yes)
			mark(f, "a", wire.Push)
			f.Always["a"] = []string{kinds.Issues + "me/shop", kinds.Run + "gh pr", kinds.Site + "a.example"}
		}
		set(place, "b", wire.Who, wire.No)
		set(place, "b", wire.Push, wire.Yes)
		mark(place, "b", wire.Who, wire.Push)
		place.Always[""] = []string{kinds.Land + "me/shop"}
		old.Always[""] = []string{kinds.Land + "Me/Shop"}
	}), s)
	now, rows := goes(t, list, "/w/old/plain", "/w/new/x", false, s)
	want := []string{
		"/w/new/x local yes no more", "/w/new/x always land:Me/Shop no yes more", "/w/new/x a push no yes more",
		"/w/new/x a always issues:me/shop no yes more", "/w/new/x a always run:gh:pr no yes more",
		"/w/new/x b account ask no", "/w/new/x b push ask yes", // it does not work there
	}
	if got := said(rows); !slices.Equal(got, want) || Find(now, "/w/new/x") != nil {
		t.Errorf("it says\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	now, rows = goes(t, list, "/w/old/in", "/w/new/x", false, s)
	if f := Find(now, "/w/new/x"); f.Local || !slices.Equal(f.Always["a"], []string{kinds.Site + "a.example"}) {
		t.Errorf("a yes that slept wakes up: %v", f.Always)
	}
	if got := said(rows); !slices.Contains(got, "/w/new/x a always issues:me/shop yes no") {
		t.Errorf("it says %q", got)
	}
	// Closed, it keeps them, and they sleep.
	now, _ = goes(t, list, "/w/old/plain", "/w/new/x", true, s)
	if f := Find(now, "/w/new/x"); !f.Local || len(f.Always["a"]) != 3 || len(f.Always[""]) > 0 {
		t.Errorf("%+v", f)
	}
	// In a folder that closes by the move too, because one of the places is or was open for
	// one repository. The one in it does not open on the way.
	for _, one := range []string{"/w/old", "/w/new"} {
		only := Clone(list)
		if Find(only, one).OnlyFor = "me/shop"; one == "/w/new" {
			Find(only, "/w").Local = true
		}
		Find(only, "/w/old/in/deep").Always["a"] = []string{kinds.Issues + "me/shop"}
		now, _ = goes(t, slices.Delete(only, 2, 3), "/w/old/in", "/w/new/x", false, s)
		if f := Find(now, "/w/new/x/deep"); !f.Local || !f.LocalAround || len(f.Always["a"]) != 1 {
			t.Errorf("%s was for one repository: %+v", one, f)
		}
	}
}

// When a folder opens, auto mode covers more than before, whatever an account may push. So
// does it for an account that comes later.
func TestMoveSaysWhatAutoModeCovers(t *testing.T) {
	list := func(s Setting, change func(old, in, place *wire.Folder)) []wire.Folder {
		return Fill(slices.Delete(two(func(old, in, deep, place *wire.Folder) {
			old.Local, in.Local, in.LocalAround = true, true, true
			change(old, in, place)
		}), 3, 4), s)
	}
	auto := func(f *wire.Folder, push string) {
		for _, what := range marks[1:5] {
			set(f, "a", what, wire.Yes)
			mark(f, "a", what)
		}
		set(f, "a", wire.Push, push)
		set(f, "a", wire.Auto, wire.Yes)
		mark(f, "a", wire.Auto)
	}
	const covers = " with issues pulls comments labels people"
	s := setting(wire.ModeAsk, true)
	for _, c := range []struct {
		what   string
		change func(old, in, place *wire.Folder)
		want   []string
	}{
		{"on before and after, and pushing never", func(old, in, place *wire.Folder) { auto(old, wire.No); auto(place, wire.No) },
			[]string{"local yes no more", "a auto yes yes more" + covers}},
		{"on from now on", func(old, in, place *wire.Folder) {
			auto(place, wire.No)
			set(old, "a", wire.Push, wire.No)
			mark(old, "a", wire.Push)
		},
			[]string{"local yes no more", "a net ask yes more", "a auto no yes more" + covers}},
		{"pushing asks, so it does nothing", func(old, in, place *wire.Folder) { auto(old, wire.Asks); auto(place, wire.Asks) },
			[]string{"local yes no more"}},
		{"it may not work there", func(old, in, place *wire.Folder) {
			auto(old, wire.No)
			auto(place, wire.No)
			set(place, "a", wire.Who, wire.No)
			mark(place, "a", wire.Who)
		}, []string{"local yes no more", "a account ask no"}},
		{"it stays closed", func(old, in, place *wire.Folder) { auto(old, wire.No); auto(place, wire.No); place.Local = true }, nil},
	} {
		l := list(s, c.change)
		for _, path := range []string{"/w/old/in", "/w/old/plain"} {
			_, rows := goes(t, l, path, "/w/new/x", false, s)
			got := said(rows)
			for i := range got {
				got[i] = strings.TrimPrefix(got[i], "/w/new/x ")
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("%s, %s:\n%s\nwant\n%s", c.what, path, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		}
	}
	for _, k := range atGitHub { // or the words would not be true
		if !kinds.ByAuto(k+"me/shop") || !sleeps(k+"me/shop") {
			t.Errorf("auto mode does not cover %q, or it does not go to GitHub", k)
		}
	}

	s = setting(wire.ModeAuto, true)
	_, rows := goes(t, list(s, func(old, in, place *wire.Folder) {}), "/w/old/in", "/w/new/x", false, s)
	for _, want := range []string{"/w/new/x later push no yes more", "/w/new/x later auto yes yes more" + covers} {
		if !slices.Contains(said(rows), want) {
			t.Errorf("not %q: %q", want, said(rows))
		}
	}
}

// What gives nobody anything is in the table, and is not more.
func TestMoveNothingForNobody(t *testing.T) {
	s := setting(wire.ModeAsk, true)
	never := func(f *wire.Folder, accounts ...string) {
		for _, id := range accounts {
			set(f, id, wire.Who, wire.No)
			mark(f, id, wire.Who)
		}
	}
	more := func(f *wire.Folder) {
		for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push, wire.Auto} {
			set(f, "a", what, wire.Yes)
			mark(f, "a", what)
		}
		f.Always["a"] = append(f.Always["a"], kinds.Issues+"me/shop", kinds.Site+"a.example")
	}
	for _, c := range []struct {
		what   string
		change func(old, place *wire.Folder)
		want   []string
	}{
		{"it may not work there", func(old, place *wire.Folder) { never(old, "a"); never(place, "a"); more(place) },
			[]string{"a net ask yes", "a push ask yes", "a auto no yes", "a always issues:me/shop no yes", "a always site:a.example no yes"}},
		{"one model of it may", func(old, place *wire.Folder) {
			never(old, "a")
			never(place, "a")
			more(place)
			old.Models["a"], place.Models["a"] = map[string]string{"m": wire.Yes}, map[string]string{"m": wire.Yes}
		}, []string{"a net ask yes more", "a push ask yes more", "a auto no yes more", "a always issues:me/shop no yes more", "a always site:a.example no yes more"}},
		{"closed for GitHub", func(old, place *wire.Folder) { old.Local, place.Local = true, true; more(place) },
			[]string{"a net ask yes more", "a push ask yes", "a auto no yes more", "a always issues:me/shop no yes", "a always site:a.example no yes more"}},
		{"nobody works there", func(old, place *wire.Folder) {
			for _, f := range []*wire.Folder{old, place} {
				never(f, "a", "b", "c", "own")
				mark(f, "", wire.Others)
			}
			old.Local, place.NoVPN, place.Direct, place.Sandbox = true, true, true, false
			markPlace(place)
			place.Always[""] = []string{kinds.Land + "me/shop"}
		}, []string{"local yes no more", "always land:me/shop no yes", "sandbox yes no", "direct no yes", "vpn yes no"}},
		{"only one that comes later", func(old, place *wire.Folder) {
			never(old, "a", "b", "c", "own")
			never(place, "a", "b", "c", "own")
			old.Local, place.NoVPN, place.Direct, place.Sandbox = true, true, true, false
			markPlace(place)
			place.Always[""] = []string{kinds.Land + "me/shop"}
		}, []string{"local yes no more", "always land:me/shop no yes more", "sandbox yes no more", "direct no yes more", "vpn yes no more"}},
		{"nobody pushes there", func(old, place *wire.Folder) {
			for _, f := range []*wire.Folder{old, place} {
				never(f, "b", "c", "own")
				mark(f, "", wire.Others)
				set(f, "a", wire.Push, wire.No)
				mark(f, "a", wire.Push)
			}
			old.Local, place.Always[""] = true, []string{kinds.Land + "me/shop"}
		}, []string{"local yes no more", "always land:me/shop no yes"}},
	} {
		list := Fill(two(func(old, in, deep, place *wire.Folder) { c.change(old, place) }), s)
		_, rows := goes(t, list, "/w/old/plain", "/w/new/x", false, s)
		got := said(rows)
		for i := range got {
			got[i] = strings.TrimPrefix(got[i], "/w/new/x ")
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s:\n%s\nwant\n%s", c.what, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
	}
}

func TestMoveIsNotPossible(t *testing.T) {
	s := setting(wire.ModeAsk, true)
	list := Fill(two(func(old, in, deep, place *wire.Folder) {}), s)
	for _, c := range [][3]string{
		{"/x", "/w/new/x", "not linked"}, {"w/old", "/w/new/x", "not linked"}, {"/w/old", "/w/old/in/x", "into itself"}, {"/w/old", "/x", "not in a linked folder"},
		{"/w/old", "/w/new/../../x", "not in a linked folder"}, {"/w", "/x", "not in a linked folder"}, {"/w/old/in", "/w/new", "rules for the new place"}, {"/w/new", "/w/old/in", "rules for the new place"},
	} {
		if now, rows, err := Move(list, c[0], c[1], false, s); err == nil || now != nil || rows != nil || !strings.Contains(err.Error(), c[2]) {
			t.Errorf("%s to %s: %v", c[0], c[1], err)
		}
	}
	list = append(list, wire.Folder{Path: "/x", Sandbox: true})
	if _, _, err := Move(list, "/w", "/x/w", true, s); err == nil || !strings.Contains(err.Error(), "work folder") {
		t.Errorf("the work folder: %v", err)
	}
	// On Windows other capitals are the same folder.
	list = []wire.Folder{{Path: `D:\W`, Sandbox: true}, {Path: `D:\W\Shop`, Sandbox: true, Local: true}, {Path: `D:\Open`, Sandbox: true}}
	now, _, err := Move(list, `d:\w\shop`, `D:\Open\Shop`, false, s)
	if err != nil || len(now) != 3 || now[1].Path != `D:\Open\Shop` || !now[1].Local {
		t.Errorf("%v\n%s", err, shown(now))
	}
}

const seed = 266

// places gives a random list with places to move from and to, as a computer keeps it.
func places(r *rand.Rand) ([]wire.Folder, Setting) {
	some := func(from ...string) string { return from[r.IntN(len(from))] }
	s := setting("", false)
	s.Desk = r.IntN(2) == 0
	list := made(r, s)
	for i := range list {
		list[i].Root = false
	}
	for _, p := range []string{"/w", "/x"} {
		if Find(list, p) == nil {
			list = append(list, wire.Folder{Path: p, Sandbox: true})
		}
	}
	_, list = Settle(list, s)
	s = setting(some(wire.ModeAuto, wire.ModeAsk, wire.ModeAsk, wire.ModeSandbox), r.IntN(4) > 0)
	s.Desk, s.Direct = r.IntN(2) == 0, r.IntN(2) == 0
	for i := range list {
		f := &list[i]
		f.NoVPN = r.IntN(4) == 0
		if f.Local {
			f.LocalAround = r.IntN(2) == 0
		}
		if r.IntN(6) == 0 {
			f.OnlyFor = "me/shop"
		}
		if r.IntN(3) == 0 {
			f.Repos = []string{some("me/one", "me/two"), some("me/a", "me/b", "me/d")} // some of these clones have rules
		}
		if r.IntN(4) == 0 {
			f.Always[""] = append(f.Always[""], kinds.Land+"me/shop")
		}
		if r.IntN(4) == 0 {
			mark(f, "", wire.Others)
		}
		for _, id := range slices.Sorted(maps.Keys(s.Accounts)) {
			if _, in := f.Who[id]; in && r.IntN(6) == 0 { // no model has a rule without its account
				if f.Models == nil {
					f.Models = map[string]map[string]string{}
				}
				f.Models[id] = map[string]string{"m": some(wire.Yes, wire.No), "n": some(wire.Yes, wire.Asks, wire.No)}
			}
			for _, k := range []string{kinds.Issues + "me/shop", kinds.Run + "gh pr", kinds.Site + "a.example"} {
				if r.IntN(4) == 0 {
					f.Always[id] = append(f.Always[id], k)
				}
			}
			for _, what := range marks { // a person sets something, or lets it follow
				if r.IntN(6) == 0 {
					to := some(wire.Yes, wire.Asks, wire.No)
					if what == wire.Desk && to == wire.Yes {
						to = wire.Asks
					}
					set(f, id, what, to)
					mark(f, id, what)
				} else if r.IntN(3) == 0 {
					unmark(f, id, what)
				}
			}
		}
		if r.IntN(3) == 0 {
			unplace(f)
		}
	}
	return Fill(list, s), s
}

var ways = [][2]string{{"/w/a", "/x/a"}, {"/w/a/b", "/w/d/b"}, {"/w/a/b", "/x/b"}, {"/w/d", "/w/a/d"}, {"/w/a/new", "/x/new"}, {"/x", "/w/x"}, {"/w", "/x/w"}}

// Over many of those lists, moved with one of the buttons.
func TestMoveByChance(t *testing.T) {
	r := rand.New(rand.NewPCG(seed, 14))
	kept, seen := 0, map[string]int{}
	for i := range 4000 {
		list, s := places(r)
		way, keep := ways[r.IntN(len(ways))], r.IntN(2) == 0
		if up := Around(list, path.Dir(way[0])); up != nil && r.IntN(3) > 0 { // a person closes the folder around it
			shutIn(list, up.Path)
			for j := range list {
				list[j].LocalAround = list[j].LocalAround && r.IntN(4) > 0
			}
			list = Fill(list, s)
		}
		now, rows, err := Move(list, way[0], way[1], keep, s)
		if err != nil {
			t.Fatalf("seed %d, list %d, %v: %v\n%s", seed, i, way, err, shown(list))
		}
		problem := nothingElse(list, now, rows, way[0], way[1])
		if keep && problem == "" {
			kept++
			problem = exactly(list, now, rows, way[0], way[1], s)
		}
		if problem == "" {
			problem = silent(list, now, rows, way[0], way[1], keep, s, seen)
		}
		for _, r := range rows {
			seen[r.What+" "+yesNo(r.Repo != "")]++
			seen["later "+yesNo(r.Later)]++
			seen["unknown "+yesNo(r.Unknown)]++
			seen["goes on "+yesNo(r.Place != "")]++
			seen["apart "+yesNo(r.Apart)]++
			seen["covers "+yesNo(len(r.Covers) > 0)]++
		}
		if problem != "" {
			t.Fatalf("seed %d, list %d, %v, keep %v, %s, chosen %v: %s\n%s\nafter\n%s\n%s", seed, i, way, keep, s.Mode, s.Chosen, problem, shown(list), shown(now), strings.Join(said(rows), "\n"))
		}
	}
	if kept < 1000 {
		t.Errorf("it tests too little: %d", kept)
	}
	for _, what := range []string{"account no", "others no", Reads + " no", wire.Repo + " yes", wire.Push + " yes", "later yes", "unknown yes", "goes on yes",
		"apart yes", "covers yes", "somebody gets more", "nobody gets it", "a folder opens", "a later account gets more"} {
		if seen[what] < 100 {
			t.Errorf("it tests too little of %q: %d", what, seen[what])
		}
	}
}

// at gives the places that moved: the folder, and each one in it with rules of its own.
func at(list []wire.Folder, from string) []string {
	out := []string{from}
	for _, f := range list {
		if Within(from, f.Path) && f.Path != from {
			out = append(out, f.Path)
		}
	}
	return out
}

// exactly says what is not the same with keep, for each account and model.
func exactly(list, now []wire.Folder, rows []Row, from, to string, s Setting) string {
	// Whatever is chosen later at the new place, or for the computer, does not reach it.
	later := Clone(now)
	for i := range later {
		if f := &later[i]; !Within(to, f.Path) {
			for id := range s.Accounts {
				for _, what := range marks {
					l := wire.No
					if level(f, id, what) == wire.No {
						l = most(what)
					}
					set(f, id, what, l)
					mark(f, id, what)
				}
			}
			f.Sandbox, f.Direct = true, !f.Direct
			markPlace(f)
		}
	}
	s.Desk, s.Direct = !s.Desk, !s.Direct
	later = Fill(later, s)
	for _, p := range at(list, from) {
		q := Rebase(from, to, p)
		for _, x := range [][]wire.Folder{now, later} {
			if a, b := counted(list, p, s), counted(x, q, s); a != b {
				return "other rights in " + q + ":\n" + a + "\nand\n" + b
			}
		}
		if Around(list, p).Local && !Around(now, q).Local {
			return q + " opened"
		}
	}
	// No rule of a folder keeps the repositories around it away. And an own model that comes
	// later reads in a folder that had none around it before.
	for _, r := range rows {
		if r.More && r.Repo == "" && !(r.Later && r.What == Reads) || r.Place != "" {
			return "somebody gets more"
		}
	}
	return ""
}

// can gives what an account can do in a folder with a model, by the functions that decide it.
// Those about an own model are hides and reposFor in the app; see Reads and ReposFor.
func can(list []wire.Folder, path, id, model string, own bool) map[string]string {
	f := Around(list, path)
	out := map[string]string{wire.Who: Reach(f, id, model)}
	if own {
		out[Reads] = yesNo(Level(f, id, model) == wire.Yes || JustAsks(list, f, id, model) && slices.ContainsFunc(list, func(g wire.Folder) bool {
			// from a folder around it, and one without rules is in the folder that has them
			return Within(g.Path, path) && !Within(path, g.Path) && Reach(&g, id, model) != wire.No
		}))
	}
	for _, r := range []string{"me/one", "me/two", "me/a", "me/b", "me/d"} {
		out[wire.Repo+" "+r], out[wire.Push+" "+r] = wire.No, wire.No
		from := ReposFor(list, path, id, model)
		if from == nil || !slices.Contains(from.Repos, r) || Reach(f, id, model) == wire.No {
			continue
		}
		clone := path2(from.Path, r)
		if in := Find(list, clone); in != nil && !Lets(list, in, path, id, model) {
			continue
		}
		out[wire.Repo+" "+r] = wire.Yes
		if x, y := Of(f, id), Of(from, id); !Local(list, path) && !Local(list, from.Path) && !Local(list, clone) && Reaches(list, r, path, clone, from.Path) {
			out[wire.Push+" "+r] = Least(Least(x.Push, x.Write), Least(y.Push, y.Write))
		}
	}
	for _, what := range marks[1:] {
		l := level(f, id, what)
		out[what] = Least(l, l)
	}
	out[wire.Auto] = auto(f, id)
	for _, k := range f.Always[id] {
		if k != kinds.Auto {
			out[wire.Always+" "+k] = wire.Yes
		}
	}
	return out
}

func path2(folder, repo string) string { return path.Join(folder, path.Base(repo)) }

// github is what auto mode does at GitHub, as a thing of can.
const github = "covers"

// able is can without what does nothing: a right of an account or model that may not work in
// the folder, and what is about GitHub where the folder is away from that.
func able(list []wire.Folder, path, id, model string, own bool) map[string]string {
	f, out := Around(list, path), can(list, path, id, model, own)
	out[github] = yesNo(GoesOn(f, id))
	for thing := range out {
		_, about, _ := strings.Cut(thing, " ")
		if out[wire.Who] == wire.No || f.Local && (thing == wire.Push || thing == github || sleeps(about)) {
			out[thing] = wire.No
		}
	}
	return out
}

// silent reads the table as a person does: what was there before, with the rows laid over it. It
// says where an account or model then can do something else than the table says, where one can
// do more and no row says more, and where one says more and nobody can.
func silent(list, now []wire.Folder, rows []Row, from, to string, keep bool, s Setting, seen map[string]int) string {
	later := s
	later.Accounts = maps.Clone(s.Accounts)
	later.Accounts["y"], later.Accounts["z"] = true, false // these come after the move, or would have come without it
	list, now = Fill(list, later), Fill(now, later)
	place := Around(slices.DeleteFunc(slices.Clone(now), func(f wire.Folder) bool { return Within(to, f.Path) }), to).Path
	for _, p := range at(list, from) {
		q := Rebase(from, to, p)
		before, after, around := Around(list, p), Around(now, q), Around(now, place)
		opened, shut := before.Local && !after.Local, after.Local
		real := make([]bool, len(rows)) // whether somebody gets something by a row
		row := func(what string, fits func(r Row) bool) int {
			return slices.IndexFunc(rows, func(r Row) bool { return r.Folder == q && r.What == what && (fits == nil || fits(r)) })
		}
		find := func(id, model, thing string) int {
			what, about, _ := strings.Cut(thing, " ")
			if thing == github {
				what = wire.Auto
			}
			found := -1
			for i, r := range rows {
				comes := id == "y" || id == "z"
				if r.Folder != q || r.What != what || r.Repo+r.Allow != about || r.Later != comes || !comes && r.Account != id {
					continue
				}
				if r.Unknown && model == "" || r.Model != "" && r.Model == model {
					return i
				} else if r.Model == "" && !r.Unknown {
					found = i
				}
			}
			return found
		}
		home, others := row(wire.Local, nil), row(wire.Others, nil)
		if apart := shut && !Held(around); (home >= 0) != (before.Local != shut || apart) || home >= 0 && (rows[home].Apart != apart || rows[home].More != opened) {
			return fmt.Sprintf("%s: closed: %v, it was %v, and the table does not say that", q, shut, before.Local)
		} else if opened {
			real[home] = true
			seen["a folder opens"]++
		}
		some, sends := false, false
		for id, own := range later.Accounts {
			comes := id == "y" || id == "z"
			for _, model := range []string{"", "m", "n", "later"} {
				was, is, says := can(list, p, id, model, own), can(now, q, id, model, own), can(now, place, id, model, own)
				had, has := able(list, p, id, model, own), able(now, q, id, model, own)
				some, sends = some || has[wire.Who] != wire.No, sends || has[wire.Push] != wire.No
				things := maps.Clone(had)
				maps.Copy(things, has)
				begins := had[wire.Who] == wire.No && has[wire.Who] != wire.No
				for thing := range things {
					what, about, _ := strings.Cut(thing, " ")
					perModel := what == wire.Who || what == Reads || what == wire.Repo || what == wire.Push && about != ""
					a, b := cmp.Or(was[thing], wire.No), cmp.Or(is[thing], wire.No)
					who := fmt.Sprintf("%s: %s with %q, %s: %s, and it was %s", q, id, model, thing, b, a)
					i := find(id, model, thing)
					if comes && what == wire.Who {
						i = others
					}
					// Who gets more, by what each can do.
					gets, more := gains(cmp.Or(had[thing], wire.No), cmp.Or(has[thing], wire.No)), i >= 0 && rows[i].More
					switch {
					case gets && more:
						real[i] = true
						seen["somebody gets more"]++
						if comes {
							seen["a later account gets more"]++
						}
					case gets && begins && more == false && rows[max(0, find(id, model, wire.Who), others)].More: // that it may work there says it
					case gets && opened && thing == wire.Push && has[thing] == wire.Asks: // a person says yes to each one
					case gets:
						return who + ", and no row says more"
					case more && perModel && !(comes && what == wire.Who):
						return who + ", and the table says more"
					}
					if thing == github || comes && what == wire.Who {
						continue
					}
					// What each row says.
					if i >= 0 && (rows[i].To != b && !(what == wire.Push && about != "" && b == wire.No) || perModel && rows[i].Was != a) || i < 0 && a != b && !(perModel && what == wire.Push && is[wire.Repo+" "+about] == wire.No) {
						return who + ", and the table says something else"
					}
					if thing == Reads && is[wire.Who] != was[wire.Who] && b == wire.Yes && is[wire.Who] != wire.Yes && i < 0 {
						return who + ", and only the level says something"
					}
					// Where the folder goes on with more than the new place gives.
					if keep || perModel && what != wire.Who {
						continue
					}
					there := cmp.Or(says[thing], wire.No)
					if what == wire.Always && kinds.ByAuto(about) && GoesOn(around, id) {
						there = wire.Yes
					}
					want := ""
					if gains(there, b) && (what == wire.Who || Ever(after, id)) && !(shut && (thing == wire.Push || sleeps(about))) {
						want = there
					}
					if i < 0 && want != "" || i >= 0 && rows[i].Place != want {
						return who + ", the new place says " + there + ", and the table does not"
					}
				}
			}
		}
		// Of a folder: whether a wall is off that the new place has, or that was there before.
		open := func(f *wire.Folder) map[string]bool {
			return map[string]bool{wire.Sandbox: !f.Sandbox, wire.Direct: f.Direct, wire.VPN: f.NoVPN}
		}
		was, is, there := open(before), open(after), open(around)
		for what := range is {
			i, more := row(what, nil), some && is[what] && !was[what]
			if on := !keep && is[what] && !there[what]; (i >= 0) != (was[what] != is[what] || on) || i >= 0 && (rows[i].More != more || (rows[i].Place != "") != on) {
				return fmt.Sprintf("%s: %s is open: %v, it was %v, at the new place %v, and the table does not say that", q, what, is[what], was[what], there[what])
			} else if more {
				real[i] = true
			}
		}
		for i, r := range rows {
			if r.Folder != q {
				continue
			}
			land := strings.HasPrefix(r.Allow, kinds.Land)
			switch {
			case land && (r.More != sends || !opened):
				return fmt.Sprintf("%s: somebody pushes there: %v, and the table says %q", q, sends, said(rows)[i])
			case r.More && !real[i] && !land:
				return "nobody gets anything by " + said(rows)[i]
			case !r.More && gains(r.Was, r.To):
				seen["nobody gets it"]++
			}
			if covers := opened && r.What == wire.Auto && r.To == wire.Yes && r.More; covers != (len(r.Covers) > 0) {
				return "what auto mode covers is not right: " + said(rows)[i]
			}
		}
		if opened && slices.ContainsFunc(now, func(f wire.Folder) bool { return len(f.Always[""]) > 0 }) && row(wire.Always, func(r Row) bool { return strings.HasPrefix(r.Allow, kinds.Land) }) < 0 {
			return q + ": it does not say that merging was approved"
		}
	}
	return ""
}

// nothingElse says which other folder changed, or which one opened that a person closed.
func nothingElse(list, now []wire.Folder, rows []Row, from, to string) string {
	for _, f := range list {
		if !Within(from, f.Path) {
			if g := Find(now, f.Path); g == nil || !Same([]wire.Folder{f}, []wire.Folder{*g}) {
				return f.Path + " changed"
			}
		} else if g := Find(now, Rebase(from, to, f.Path)); g == nil || (f.Local && !f.LocalAround || f.OnlyFor != "") && (!g.Local || g.OnlyFor != f.OnlyFor) {
			return f.Path + " opened, or is gone"
		}
	}
	for i, r := range rows {
		// A row where nothing changed says that something goes on: more than the new place
		// gives, or for this model and not for the account.
		alone := slices.ContainsFunc(rows, func(x Row) bool {
			return x.Folder == r.Folder && x.Account == r.Account && x.Later == r.Later && x.What == r.What && x.Repo == r.Repo && x.Model == "" && !x.Unknown
		})
		if r.Folder == "" || r.Was == r.To && !r.More && r.Place == "" && !r.Apart && r.What != Reads && !(alone && (r.Model != "" || r.Unknown)) {
			return "an empty row: " + said(rows)[i]
		}
	}
	return ""
}

// Following there and back is the same as before, where nothing closed or opened: that asks
// a person again.
func TestThereAndBack(t *testing.T) {
	r := rand.New(rand.NewPCG(seed, 15))
	for i := range 1500 {
		list, s := places(r)
		s.Chosen = true // before that, what nobody set stays as it once began
		for j := range list {
			f := &list[j]
			f.Local, f.LocalAround, f.OnlyFor = false, false, ""
			if f.Known == nil {
				f.Known = map[string][]string{}
			}
		}
		for _, f := range inward(list) { // one that follows has the models that its yes was for
			for id := range s.Accounts {
				if up := outward(list, f); len(up) > 0 && !Marked(f, id, wire.Who) {
					if delete(f.Known, id); len(up[0].Known[id]) > 0 {
						f.Known[id] = slices.Clone(up[0].Known[id])
					}
				}
			}
		}
		list = Fill(list, s)
		way := ways[r.IntN(len(ways)-2)]
		there, _ := goes(t, list, way[0], way[1], false, s)
		back, _ := goes(t, there, way[1], way[0], false, s)
		for _, l := range [][]wire.Folder{back, list} {
			for _, f := range l {
				for id := range f.Who { // no desktop is written in two ways
					f.Who[id] = tidy(f.Who[id])
				}
			}
		}
		if !Same(back, list) {
			t.Fatalf("seed %d, list %d, %v, %s:\n%s\nback\n%s", seed, i, way, s.Mode, shown(list), shown(back))
		}
		// With keep the rules are its own from then on, and give the same.
		there, _ = goes(t, list, way[0], way[1], true, s)
		back, _ = goes(t, there, way[1], way[0], true, s)
		for _, p := range at(list, way[0]) {
			if a, b := counted(list, p, s), counted(back, p, s); a != b {
				t.Fatalf("seed %d, list %d, %v, %s, kept: %s\n%s\nback\n%s", seed, i, way, s.Mode, p, a, b)
			}
		}
	}
}

// Whoever adds a field to a folder or a rule has to say here what a move does with it.
func TestMoveForgetsNothing(t *testing.T) {
	s := setting(wire.ModeAsk, false) // so that nothing but a mark changes what is in the lists
	differ := func(change func(old, place *wire.Folder)) []Row {
		list := two(func(old, in, deep, place *wire.Folder) {
			old.Who["a"], place.Who["a"] = every, every
			change(old, place)
		})
		list = Fill(slices.Delete(list, 2, 4), s) // it has no rules of its own, so the new place counts
		_, rows, err := Move(list, "/w/old/in", "/w/new/in", false, s)
		if err != nil {
			t.Fatal(err)
		}
		_, kept, err := Move(list, "/w/old/in", "/w/new/in", true, s)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range kept {
			if x.Repo == "" && x.What != wire.Local && x.What != Reads {
				t.Errorf("keep changes %q", said([]Row{x}))
			}
		}
		return rows
	}
	// What a row is called for each field, with something that differs in it. Without a
	// row the reason stands there.
	fields := map[string]struct {
		what   string
		change func(old, place *wire.Folder)
	}{
		"Path":        {"", nil}, // Rebase gives it
		"Root":        {"", nil}, // that folder does not move
		"LocalAround": {"", nil}, // it is no right; see shutByItself
		"Off":         {"", nil}, // the same: who did it, and when
		"Set":         {"", nil}, // what counts because of it is in the other fields, but for later accounts
		"Sandbox":     {wire.Sandbox, func(old, place *wire.Folder) { place.Sandbox, place.Direct, old.Direct = false, true, true }},
		"Direct":      {wire.Direct, func(old, place *wire.Folder) { place.Direct = true }},
		"Local":       {wire.Local, func(old, place *wire.Folder) { old.Local = true }},
		"OnlyFor":     {wire.Local, func(old, place *wire.Folder) { old.OnlyFor = "me/shop" }},
		"NoVPN":       {wire.VPN, func(old, place *wire.Folder) { place.NoVPN = true }},
		"Who":         {wire.Who, func(old, place *wire.Folder) { old.Who["b"] = wire.Rule{Use: wire.No} }},
		"Models":      {wire.Who, func(old, place *wire.Folder) { old.Models["a"] = map[string]string{"m": wire.No} }},
		"Known":       {wire.Who, func(old, place *wire.Folder) { old.Known["a"] = []string{"m"} }},
		"Repos":       {wire.Repo, func(old, place *wire.Folder) { place.Repos = []string{"me/shop"} }},
		"Always":      {wire.Always, func(old, place *wire.Folder) { place.Always["a"] = []string{kinds.Search} }},
	}
	for i := range reflect.TypeFor[wire.Folder]().NumField() {
		name := reflect.TypeFor[wire.Folder]().Field(i).Name
		x, in := fields[name]
		if !in {
			t.Errorf("wire.Folder has a new field %s: say what a move does with it, in Move and here", name)
		} else if x.change != nil && !slices.ContainsFunc(differ(x.change), func(r Row) bool { return r.What == x.what }) {
			t.Errorf("a move does not say that %s is something else", name)
		}
		delete(fields, name)
	}
	if len(fields) > 0 {
		t.Errorf("not in wire.Folder any more: %v", slices.Collect(maps.Keys(fields)))
	}
	if rows := differ(func(old, place *wire.Folder) { mark(old, "", wire.Others) }); !slices.ContainsFunc(rows, func(r Row) bool { return r.What == wire.Others && r.More }) {
		t.Error("a move does not say that a later account may come")
	}

	// Each level of a rule has a row, and is kept.
	for i := range reflect.TypeFor[wire.Rule]().NumField() {
		name := reflect.TypeFor[wire.Rule]().Field(i).Name
		rows := differ(func(old, place *wire.Folder) {
			for f, to := range map[*wire.Folder]string{old: wire.No, place: wire.Asks} {
				r := every
				reflect.ValueOf(&r).Elem().Field(i).SetString(to)
				if f.Who["a"] = r; name == "Desk" { // it goes by its switch, unless it is a rule
					mark(f, "a", wire.Desk)
				}
			}
		})
		if len(rows) != 1 || rows[0].Account != "a" || rows[0].Was != wire.No || rows[0].To != wire.Asks || !rows[0].More {
			t.Errorf("wire.Rule.%s is something else at the new place, and the table says %q: add it to Move", name, said(rows))
		}
	}
}
