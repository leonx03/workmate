package rights

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"path"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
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
	now, table, err := Move(list, from, to, keep, s)
	if err != nil {
		t.Fatalf("%s to %s: %v\n%s", from, to, err, shown(list))
	}
	if !Same(list, before) {
		t.Fatalf("%s to %s: it changed the list that it was given\n%s", from, to, shown(list))
	}
	if again := Fill(now, s); !Same(again, now) {
		t.Fatalf("%s to %s: filling in changes it:\n%s\n%s", from, to, shown(now), shown(again))
	}
	return now, table.Rows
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
		if r.Sleeps {
			text += " sleeps"
		}
		if r.Linkable {
			text += " linkable"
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

// hubKinds is what a table says of auto mode that begins to do things at GitHub.
const hubKinds = " with issues pulls comments labels people"

// begins gives the rows of what an account or model can do that could do nothing before, in
// a folder with the rights of a new one.
func begins(who string) []string {
	return []string{who + " write no yes more", who + " run no yes more", who + " net no ask more", who + " push no ask more"}
}

// asksNow gives the rows of who can push from a folder that opens, after a question.
func asksNow(ids ...string) (out []string) {
	for _, id := range ids {
		out = append(out, id+" push no ask more")
	}
	return out
}

// in puts a folder before what a table says.
func in(folder string, list ...[]string) (out []string) {
	for _, x := range slices.Concat(list...) {
		out = append(out, folder+" "+x)
	}
	return out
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
					if up && strings.HasSuffix(c.what, " "+wire.Desk) {
						text = strings.Replace(text, "more", "sleeps", 1) // there is only the sandbox
					}
					if up && strings.HasSuffix(c.what, " "+wire.Auto) {
						text += hubKinds
					}
					want = append(want, text)
					if c.what == wire.Sandbox && !up { // each command asked, and in the sandbox none does
						for _, x := range []string{"a", "b", "c", "own", "later"} {
							want = append(want, p+" "+x+" run ask yes more")
						}
					}
					if !up {
						continue
					}
					// What was written there already, and could do nothing until now, or less.
					id, what, _ := strings.Cut(c.what, " ")
					switch {
					case what == wire.Who && from.says == wire.No:
						for _, x := range []string{wire.Write, wire.Run, wire.Net, wire.Push} {
							want = append(want, p+" "+id+" "+x+" no yes more")
						}
					case what == wire.Write:
						waits := map[string]string{wire.Asks: " sleeps"}[to.says] // no more than changing files
						want = append(want, p+" "+id+" run "+from.says+" yes more"+waits, p+" "+id+" push "+from.says+" yes more"+waits)
					case c.what == wire.Direct:
						for _, x := range []string{"a", "b", "c", "own", "later"} {
							want = append(want, p+" "+x+" desk no ask more")
						}
					}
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
				if !up && !strings.HasSuffix(c.what, " "+wire.Desk) { // that does nothing in the sandbox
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
	follow := in("/w/new/x", []string{"vpn yes no more", "others yes no more", "a m account no yes more", "a n account yes no"}, begins("a m"),
		[]string{"a always site:a.example yes no", "a always site:b.example no yes more"}, begins("later"))
	// What goes on although the new place says less stands there too.
	goesOn := slices.Concat(
		in("/w/new/x", []string{"others yes no more", "a n account yes yes but no", "a always site:a.example yes yes but no"}, begins("later")),
		in("/w/new/x/deep", []string{"others yes no more", "a ? account yes yes but no", "a n account yes yes but no"}, begins("later")))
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
		// See TestMoveCopiesOfRepositories. Without a copy its files come back to the folder itself.
		rows = slices.DeleteFunc(but(rows), func(r Row) bool {
			return r.Repo != "" || r.What == wire.Write && r.Was == r.To
		})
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
			slices.Concat([]string{"a account no yes more", "a ? account no no", "a m account no no"}, begins("a"))},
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
		{"never, and then by nobody", wire.No, "", slices.Concat([]string{"own account no ask more", "own read no yes more"}, begins("own")), nil},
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

// A model on Never reads nothing, also where its account asks and nobody set that. One that a
// person set to ask first does not either, and with each of these one without a name. And it
// takes a folder around it to read from.
func TestMoveWhoReadsAtAll(t *testing.T) {
	s := setting(wire.ModeAsk, true)
	asks := func(f *wire.Folder) { set(f, "own", wire.Who, wire.Asks); mark(f, "own", wire.Who) }
	list, want := []wire.Folder(nil), []string{"/w/new/x own read no yes more", "/w/new/x own ? read no no", "/w/new/x own m read no no"}
	for _, level := range []string{wire.No, wire.Asks} { // one without a name can be that one
		list = Fill(slices.Delete(two(func(old, in, deep, place *wire.Folder) {
			asks(old)
			in.Models["own"] = map[string]string{"m": level}
		}), 3, 4), s)
		if _, rows := goes(t, list, "/w/old/in", "/w/new/x", false, s); !slices.Equal(said(rows), want) {
			t.Errorf("one model on %s in the folder: %q", level, said(rows))
		}
	}
	list = Fill(two(func(old, in, deep, place *wire.Folder) { old.Models["own"] = map[string]string{"m": wire.No} }), s)
	want = []string{"/w/new/x own ? account no ask more", "/w/new/x own m account no ask more", "/w/new/x own ? read no yes more", "/w/new/x own m read no yes more"}
	for i, x := range begins("own ?") {
		want = append(want, "/w/new/x "+x, "/w/new/x "+begins("own m")[i])
	}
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
			[]string{"a repo me/one no yes more", "a push me/one no yes more", "a merge me/one no ask more"}, nil},
		{"never at the new place", list(func(old, in, place *wire.Folder) { set(place, "a", wire.Who, wire.No) }),
			[]string{"a write yes yes more", "a repo me/one yes no", "a merge me/one ask no"}, []string{"a account yes yes but no"}},
		{"one model at the old place", list(func(old, in, place *wire.Folder) { old.Models["a"] = map[string]string{"m": wire.No} }),
			[]string{"a ? repo me/one no yes more", "a m repo me/one no yes more", "a ? push me/one no yes more", "a m push me/one no yes more",
				"a ? merge me/one no ask more", "a m merge me/one no ask more"}, nil},
		{"pushing asks at the old place", list(func(old, in, place *wire.Folder) { set(old, "a", wire.Push, wire.Asks) }),
			[]string{"a push me/one ask yes more"}, nil},
		{"the old place is away from GitHub", list(func(old, in, place *wire.Folder) { old.Local = true }),
			[]string{"a push me/one no yes more", "a merge me/one no ask more"}, nil},
		{"the clone at the old place is closed to it", append(list(func(old, in, place *wire.Folder) {}),
			wire.Folder{Path: "/w/old/one", Sandbox: true, Who: map[string]wire.Rule{"a": {Use: wire.No}}, Set: map[string][]string{"a": {wire.Who}}}),
			[]string{"a begin no yes more", "a repo me/one no yes more", "a push me/one no yes more"}, nil},
		{"a folder in the clone at the old place is closed to it", append(list(func(old, in, place *wire.Folder) {}),
			wire.Folder{Path: "/w/old/one/secret", Sandbox: true, Who: map[string]wire.Rule{"a": {Use: wire.Asks}}, Set: map[string][]string{"a": {wire.Who}}}),
			[]string{"a begin no yes more", "a all of the copy me/one no yes more"}, nil},
		{"a folder in the clone at the new place is closed to it", append(list(func(old, in, place *wire.Folder) {}),
			wire.Folder{Path: "/w/new/One/secret", Sandbox: true, Who: map[string]wire.Rule{"a": {Use: wire.No}}, Set: map[string][]string{"a": {wire.Who}}}),
			[]string{"a begin yes no", "a all of the copy me/one yes no"}, nil},
		{"no repository at the new place, and the clone at the old one is closed", append(list(func(old, in, place *wire.Folder) { place.Repos = nil }),
			wire.Folder{Path: "/w/old/one", Sandbox: true, Who: map[string]wire.Rule{"a": {Use: wire.Asks}}, Set: map[string][]string{"a": {wire.Who}}}),
			[]string{"a begin no yes more"}, nil},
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
	if _, rows := goes(t, capitals, "/w/old/in", "/w/new/x", false, s); !slices.Equal(said(rows), []string{"/w/new/x a begin yes no", "/w/new/x a write yes yes more", "/w/new/x a repo me/one yes no"}) {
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
		if f := Find(now, "/w/new/x"); level(f, "a", wire.Auto) != yesNo(!asks) || slices.Contains(said(rows), "/w/new/x a auto no yes more"+hubKinds) != !asks {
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
				linkable := f.Local && !Held(Outer(now, "/w/new/"+p)) // one in a closed folder is not
				if (i >= 0) != (was.Local != f.Local || linkable) || i >= 0 && (rows[i].More != (was.Local && !f.Local) || rows[i].Linkable != linkable) {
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
			want := []string{"/w/new/in local yes yes linkable"}
			if known && !keep {
				want = append(in("/w/new/in", []string{"local yes no more"}, asksNow("a", "b", "c", "own", "later")), "/w/new/in/deep local yes yes linkable")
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
		"/w/new/x local yes no more", "/w/new/x always land:Me/Shop no yes sleeps", "/w/new/x a push no yes more",
		"/w/new/x a always issues:me/shop no yes more", "/w/new/x a always run:gh:pr no yes more",
		"/w/new/x b account ask no", "/w/new/x b push ask yes sleeps", // it does not work there
	}
	want = append(want, in("/w/new/x", asksNow("c", "own", "later"))...)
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
	s := setting(wire.ModeAsk, true)
	for _, c := range []struct {
		what   string
		change func(old, in, place *wire.Folder)
		want   []string
	}{
		{"on before and after, and pushing never", func(old, in, place *wire.Folder) { auto(old, wire.No); auto(place, wire.No) },
			[]string{"local yes no more"}},
		{"on before and after, and pushing on yes", func(old, in, place *wire.Folder) { auto(old, wire.Yes); auto(place, wire.Yes) },
			[]string{"local yes no more", "a push no yes more", "a auto yes yes more" + hubKinds}},
		{"on from now on", func(old, in, place *wire.Folder) {
			auto(place, wire.No)
			set(old, "a", wire.Push, wire.No)
			mark(old, "a", wire.Push)
		},
			[]string{"local yes no more", "a net ask yes more", "a auto no yes more"}},
		{"pushing asks, so it does nothing", func(old, in, place *wire.Folder) { auto(old, wire.Asks); auto(place, wire.Asks) },
			[]string{"local yes no more", "a push no ask more"}},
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
			if len(c.want) > 0 {
				got = slices.DeleteFunc(got, func(r string) bool { return slices.Contains(asksNow("b", "c", "own", "later"), r) })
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
	for _, want := range []string{"/w/new/x later push no yes more", "/w/new/x later auto yes yes more" + hubKinds} {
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
			[]string{"a net ask yes sleeps", "a push ask yes sleeps", "a auto no yes sleeps", "a always issues:me/shop no yes sleeps", "a always site:a.example no yes sleeps"}},
		{"one model of it may", func(old, place *wire.Folder) {
			never(old, "a")
			never(place, "a")
			more(place)
			old.Models["a"], place.Models["a"] = map[string]string{"m": wire.Yes}, map[string]string{"m": wire.Yes}
		}, []string{"a net ask yes sleeps", "a m net ask yes more", "a push ask yes sleeps", "a m push ask yes more", "a auto no yes sleeps", "a m auto no yes more" + hubKinds,
			"a always issues:me/shop no yes sleeps", "a m always issues:me/shop no yes more", "a always site:a.example no yes sleeps", "a m always site:a.example no yes more"}},
		{"closed for GitHub", func(old, place *wire.Folder) { old.Local, place.Local = true, true; more(place) },
			[]string{"a net ask yes more", "a push ask yes sleeps", "a auto no yes more", "a always issues:me/shop no yes sleeps", "a always site:a.example no yes more"}},
		{"it changes no files", func(old, place *wire.Folder) {
			for _, f := range []*wire.Folder{old, place} {
				set(f, "a", wire.Write, wire.No)
				mark(f, "a", wire.Write)
			}
			for _, what := range []string{wire.Run, wire.Push} {
				set(place, "a", what, wire.Yes)
				mark(place, "a", what)
			}
			set(old, "a", wire.Run, wire.Asks)
			mark(old, "a", wire.Run)
			place.Always["a"] = []string{kinds.Run + "make"}
		}, []string{"a run ask yes sleeps", "a push ask yes sleeps", "a always run:make no yes sleeps"}},
		{"the desktop in the sandbox", func(old, place *wire.Folder) { set(place, "a", wire.Desk, wire.Asks); mark(place, "a", wire.Desk) }, []string{"a desk no ask sleeps"}},
		{"the desktop beside the sandbox", func(old, place *wire.Folder) {
			old.Direct, place.Direct = true, true
			markPlace(old)
			markPlace(place)
			set(place, "a", wire.Desk, wire.Asks)
			mark(place, "a", wire.Desk)
		}, []string{"a desk no ask more"}},
		{"nobody works there", func(old, place *wire.Folder) {
			for _, f := range []*wire.Folder{old, place} {
				never(f, "a", "b", "c", "own")
				mark(f, "", wire.Others)
			}
			old.Local, place.NoVPN, place.Direct, place.Sandbox = true, true, true, false
			markPlace(place)
			place.Always[""] = []string{kinds.Land + "me/shop"}
		}, []string{"local yes no more", "always land:me/shop no yes sleeps", "sandbox yes no sleeps", "direct no yes sleeps", "vpn yes no sleeps"}},
		{"only one that comes later", func(old, place *wire.Folder) {
			never(old, "a", "b", "c", "own")
			never(place, "a", "b", "c", "own")
			old.Local, place.NoVPN, place.Direct, place.Sandbox = true, true, true, false
			markPlace(place)
			place.Always[""] = []string{kinds.Land + "me/shop"}
		}, []string{"local yes no more", "always land:me/shop no yes sleeps", "sandbox yes no more", "direct no yes more", "vpn yes no sleeps", "later push no ask more"}},
		{"nobody pushes there", func(old, place *wire.Folder) {
			for _, f := range []*wire.Folder{old, place} {
				never(f, "b", "c", "own")
				mark(f, "", wire.Others)
				set(f, "a", wire.Push, wire.No)
				mark(f, "a", wire.Push)
			}
			old.Local, place.Always[""] = true, []string{kinds.Land + "me/shop"}
		}, []string{"local yes no more", "always land:me/shop no yes sleeps"}},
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

	// Before a person confirmed the setting, no folder names a later account. It asks, so it is
	// somebody.
	s = setting(wire.ModeAsk, false)
	list := Fill(two(func(old, in, deep, place *wire.Folder) {
		never(old, "a", "b", "c", "own")
		never(place, "a", "b", "c", "own")
		place.Direct = true
		markPlace(place)
	}), s)
	if _, rows := goes(t, list, "/w/old/plain", "/w/new/x", false, s); !slices.Equal(said(rows), []string{"/w/new/x direct no yes more"}) {
		t.Errorf("only a later account, and nobody confirmed the setting: %q", said(rows))
	}
}

// What was written in a folder all along, and could do nothing until now, has a row for each
// thing that somebody can do from then on.
func TestMoveSaysWhatBeginsToCount(t *testing.T) {
	never := func(f *wire.Folder, what string) { set(f, "a", what, wire.No); mark(f, "a", what) }
	// Auto mode, with more or less all there is.
	list := func(change func(old, place *wire.Folder)) []wire.Folder {
		s := setting(wire.ModeAuto, true)
		s.Desk = true
		return Fill(two(func(old, in, deep, place *wire.Folder) {
			for _, f := range []*wire.Folder{old, place} {
				f.NoVPN, f.Always["a"] = true, []string{kinds.Run + "make", kinds.Site + "a.example"}
			}
			old.Always[""] = []string{kinds.Land + "me/shop"}
			change(old, place)
		}), s)
	}
	s := setting(wire.ModeAuto, true)
	s.Desk = true
	all := func(who string) []string {
		return in(who, []string{"direct no yes more", "vpn yes no more", "write no yes more", "run no yes more", "net no yes more", "push no yes more", "desk no ask more", "auto no yes more" + hubKinds})
	}
	always := func(who string) []string {
		return in(who, []string{"always run:make no yes more", "always site:a.example no yes more", "always land:me/shop no yes more"})
	}
	for _, c := range []struct {
		what   string
		change func(old, place *wire.Folder)
		want   []string
	}{
		{"an account", func(old, place *wire.Folder) { never(old, wire.Who) }, slices.Concat([]string{"a account no yes more"}, all("a"), always("a"))},
		{"one model", func(old, place *wire.Folder) {
			never(old, wire.Who)
			never(place, wire.Who)
			place.Models["a"] = map[string]string{"m": wire.Yes}
		}, slices.Concat([]string{"a m account no yes more"}, all("a m"), always("a m"))},
		{"an own model", func(old, place *wire.Folder) { set(old, "own", wire.Who, wire.No); mark(old, "own", wire.Who) },
			slices.Concat([]string{"own account no yes more", "own read no yes more"}, all("own"), []string{"own always land:me/shop no yes more"})},
		{"a later account", func(old, place *wire.Folder) {
			for _, id := range []string{"a", "b", "c", "own"} {
				for _, f := range []*wire.Folder{old, place} {
					set(f, id, wire.Who, wire.Yes)
					mark(f, id, wire.Who)
				}
			}
			mark(old, "", wire.Others)
		}, slices.Concat([]string{"others yes no more", "later read no yes more"}, all("later"), []string{"later always land:me/shop no yes more"})},
		{"changing files", func(old, place *wire.Folder) { never(old, wire.Write) },
			[]string{"a write no yes more", "a run no yes more", "a push no yes more", "a auto yes yes more" + hubKinds, "a always run:make no yes more", "a always site:a.example yes yes more", "a always land:me/shop no yes more"}},
	} {
		l := list(c.change)
		_, rows := goes(t, l, "/w/old/plain", "/w/new/x", false, s)
		got := said(rows)
		for i := range got {
			got[i] = strings.TrimPrefix(got[i], "/w/new/x ")
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s:\n%s\nwant\n%s", c.what, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
		// If somebody lets it do less at the new place in the meantime, the table is another one.
		for _, what := range []string{wire.Push, wire.Direct, wire.Run} {
			less := Clone(l)
			f := Find(less, "/w/new")
			for id := range s.Accounts {
				if what != wire.Direct {
					set(f, id, what, wire.Asks)
					mark(f, id, what)
				}
			}
			if what == wire.Direct {
				f.Direct = false
				markPlace(f)
			}
			_, before := goes(t, Fill(less, s), "/w/old/plain", "/w/new/x", false, s)
			if c.what != "a later account" && !Unseen(Table{Rows: before}, Table{Rows: rows}) {
				t.Errorf("%s: a person saw less of %s, and that is not noticed: %q", c.what, what, said(before))
			}
		}
	}
}

// What was approved for good and did nothing until now has a row of its own as soon as it does
// something, whatever held it back: another right, where somebody works, or auto mode.
func TestMoveSaysWhatALastingYesBeginsToDo(t *testing.T) {
	s := setting(wire.ModeAsk, true)
	right := func(f *wire.Folder, what, to string) { set(f, "a", what, to); mark(f, "a", what) }
	auto := func(f *wire.Folder) {
		for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push, wire.Auto} {
			right(f, what, wire.Yes)
		}
	}
	at := func(f *wire.Folder, sandbox, direct bool) { f.Sandbox, f.Direct = sandbox, direct; markPlace(f) }
	type kase struct {
		what   string
		kinds  []string // approved at both places
		land   bool
		change func(old, place *wire.Folder)
		want   []string // the rows of this account
	}
	cases := []kase{
		{"pushing, for the rest at GitHub", []string{"issues me/shop", "pulls me/shop", "comments me/shop", "labels me/shop", "people me/shop"}, false,
			func(old, place *wire.Folder) { right(old, wire.Push, wire.No); right(place, wire.Push, wire.Asks) },
			[]string{"push no ask more", "always comments:me/shop no yes more", "always issues:me/shop no yes more", "always labels:me/shop no yes more", "always people:me/shop no yes more", "always pulls:me/shop no yes more"}},
		{"pushing, for commands of GitHub in the sandbox", []string{"run gh pr view"}, false,
			func(old, place *wire.Folder) { right(old, wire.Push, wire.No); right(place, wire.Push, wire.Asks) },
			[]string{"push no ask more", "always run:gh:pr:view no yes more"}},
		{"pushing, for auto mode", nil, false,
			func(old, place *wire.Folder) { auto(old); auto(place); right(old, wire.Push, wire.No) },
			[]string{"push no yes more", "auto yes yes more" + hubKinds}},
		{"direct work, for a command", []string{"run make"}, false,
			func(old, place *wire.Folder) { at(old, true, false); at(place, true, true) }, []string{"always run:make yes yes more"}},
		{"direct work, for changing files", []string{"write"}, false,
			func(old, place *wire.Folder) { at(old, true, false); at(place, true, true) }, []string{"always write yes yes more"}},
		{"direct work, for a command that reads from a site", []string{"site a.example"}, false,
			func(old, place *wire.Folder) { at(old, true, false); at(place, true, true) }, []string{"always site:a.example yes yes more"}},
		{"direct work, for deleting and for merging", []string{"*"}, true,
			func(old, place *wire.Folder) { auto(old); auto(place); at(old, true, false); at(place, true, true) },
			[]string{"auto yes yes more" + hubKinds, "always * no yes more", "always land:Me/Shop no yes more"}},
		{"auto mode, for deleting and for merging", []string{"*"}, true,
			func(old, place *wire.Folder) {
				auto(old)
				auto(place)
				right(old, wire.Net, wire.Asks)
				at(old, true, true)
				at(place, true, true)
			}, []string{"net ask yes more", "auto no yes more" + hubKinds, "always * no yes more", "always land:Me/Shop no yes more"}},
		{"pushing without a question, for merging", nil, true,
			func(old, place *wire.Folder) {
				auto(old)
				auto(place)
				right(old, wire.Push, wire.No)
				at(old, true, true)
				at(place, true, true)
			}, []string{"push no yes more", "auto yes yes more with issues pulls comments labels people", "always land:Me/Shop no yes more"}},
		{"the sandbox", []string{"back", "reach a.example"}, false,
			func(old, place *wire.Folder) { at(old, false, true); at(place, true, false) },
			[]string{"run ask yes more", "always back no yes more", "always reach:a.example no yes more"}},
		{"the internet", []string{"reach a.example", "search", "site a.example"}, false,
			func(old, place *wire.Folder) { right(old, wire.Net, wire.No); right(place, wire.Net, wire.Asks) },
			[]string{"net no ask more", "always reach:a.example no yes more", "always search no yes more", "always site:a.example no yes more"}},
		{"changing files", []string{"back", "run make", "write"}, false,
			func(old, place *wire.Folder) {
				right(old, wire.Write, wire.No)
				right(place, wire.Write, wire.Asks)
				right(old, wire.Push, wire.No)
				right(place, wire.Push, wire.No)
			}, []string{"write no ask more", "run no yes more sleeps", "always back no yes more", "always run:make no yes more", "always write no yes more"}},
		{"working there", []string{"tool mcp__x__say"}, false,
			func(old, place *wire.Folder) { right(old, wire.Who, wire.No); right(place, wire.Who, wire.Asks) },
			append([]string{"account no ask more"}, append(begins("")[:4:4], "always tool:mcp__x__say no yes more")...)},
		{"a place to work", []string{"run make"}, false,
			func(old, place *wire.Folder) { at(old, false, false) }, append([]string{"account no ask more"}, append(begins("")[:4:4], "always run:make no yes more")...)},
		{"nothing, for the folder is no place to work", []string{"run make"}, false,
			func(old, place *wire.Folder) {
				at(old, false, false)
				at(place, false, false)
				right(old, wire.Net, wire.No)
				right(place, wire.Net, wire.Asks)
			}, []string{"net no ask sleeps"}},
		{"nothing, for pushing is still never", nil, false, func(old, place *wire.Folder) {
			old.Local = true
			for _, f := range []*wire.Folder{old, place} {
				auto(f)
				right(f, wire.Push, wire.No)
			}
			place.Always["a"] = append(place.Always["a"], "issues me/shop")
		}, []string{"always issues:me/shop no yes sleeps"}},
	}
	for _, c := range cases {
		list := Fill(two(func(old, in, deep, place *wire.Folder) {
			for _, f := range []*wire.Folder{old, place} {
				f.Always["a"] = slices.Clone(c.kinds)
				if c.land {
					f.Always[""] = []string{kinds.Land + "Me/Shop"}
				}
			}
			c.change(old, place)
		}), s)
		_, rows := goes(t, list, "/w/old/plain", "/w/new/x", false, s)
		got, want := said(slices.DeleteFunc(rows, func(r Row) bool { return r.Account != "a" })), in("/w/new/x a", nil)
		for _, x := range c.want {
			want = append(want, "/w/new/x a "+strings.TrimSpace(x))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s:\n%s\nwant\n%s", c.what, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}

	// Merging in a repository of which it has a copy goes by the folder of that one as well.
	list := Fill(two(func(old, in, deep, place *wire.Folder) {
		place.Repos, place.Always[""] = []string{"me/one"}, []string{kinds.Land + "me/one"}
		for _, f := range []*wire.Folder{old, in, place} {
			auto(f)
			at(f, true, true)
			right(f, wire.Who, wire.Yes)
		}
	}), s)
	for _, push := range []string{wire.Yes, wire.Asks} {
		right(Find(list, "/w/new"), wire.Push, push)
		to := merges(list, "/w/new/x", "a", "", "me/one")
		if moved, _ := goes(t, list, "/w/old/in", "/w/new/x", false, s); to != push || merges(moved, "/w/new/x", "a", "", "me/one") != push || merges(moved, "/w/new/x", "a", "", "me/two") != wire.Yes {
			t.Errorf("pushing is %s in the folder that it is linked to, and merging there is %s", push, to)
		}
		clone := append(Clone(list), wire.Folder{Path: "/w/new/one", Sandbox: true, Local: true})
		if to := merges(clone, "/w/new/x", "a", "", "me/one"); to != wire.No {
			t.Errorf("its clone was unlinked, and merging there is %s", to)
		}
	}
}

// Commands directly on the computer go by each copy that a session gets, and merging by each
// folder with that repository. What was refused for one that is unlinked by itself, and is not
// at the new place, has a row.
func TestMoveLeavesAnUnlinkedRepository(t *testing.T) {
	s := setting(wire.ModeAsk, true)
	put := func(f *wire.Folder, sandbox, direct, auto bool) {
		f.Sandbox, f.Direct = sandbox, direct
		markPlace(f)
		set(f, "a", wire.Who, wire.Yes)
		mark(f, "a", wire.Who)
		for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push, wire.Auto} {
			if to := wire.Yes; auto || what == wire.Push {
				set(f, "a", what, to)
				mark(f, "a", what)
			}
		}
	}
	// One of the two places has the repository, and with shut its clone stays away from GitHub.
	list := func(at string, has, shut, sandbox, direct, auto bool, always ...string) []wire.Folder {
		out := two(func(old, in, deep, place *wire.Folder) {
			for _, f := range []*wire.Folder{old, place} {
				put(f, sandbox, direct, auto)
				if f.Always["a"] = append(f.Always["a"], always...); has && f.Path == at {
					f.Repos = []string{"me/one"}
				}
			}
		})
		clone := wire.Folder{Path: at + "/one", Local: shut, Who: map[string]wire.Rule{}, Always: map[string][]string{}}
		put(&clone, sandbox, direct, auto)
		return Fill(append(slices.Delete(out, 2, 4), clone), s)
	}
	look := func(list []wire.Folder) (Table, []string) {
		_, table, err := Move(list, "/w/old/in", "/w/new/in", false, s)
		if err != nil {
			t.Fatal(err)
		}
		got := said(slices.DeleteFunc(slices.Clone(table.Rows), func(r Row) bool { return r.Account != "a" }))
		for i := range got {
			got[i] = strings.TrimPrefix(got[i], "/w/new/in a ")
		}
		return table, got
	}
	gh := kinds.Run + "gh pr view"
	for _, c := range []struct {
		what                  string
		has                   bool // it is still in the list of the folder
		sandbox, direct, auto bool
		always                []string
		land                  bool // merging in it was approved for good
		want                  []string
	}{
		{"auto mode", true, false, true, true, nil, false, []string{"auto yes yes more" + hubKinds, "github no yes more", "repo me/one yes no", "merge me/one no ask more"}},
		{"a command that was approved", true, false, true, false, []string{gh}, false, []string{"github no ask more", "always run:gh:pr:view yes yes more", "repo me/one yes no", "merge me/one no ask more"}},
		{"each command asks", true, false, true, false, nil, false, []string{"github no ask more", "repo me/one yes no", "merge me/one no ask more"}},
		{"only the sandbox", true, true, false, false, nil, false, []string{"write yes yes more", "repo me/one yes no", "merge me/one no ask more"}},
		{"it is in no list any more", false, true, true, false, nil, false, []string{"merge one no ask more"}},
		{"merging was approved, and commands ask", true, false, true, false, nil, true, []string{"github no ask more", "repo me/one yes no", "merge me/one no ask more"}},
		{"merging was approved, with auto mode", true, false, true, true, nil, true,
			[]string{"auto yes yes more" + hubKinds, "github no yes more", "always land:me/one yes yes more", "repo me/one yes no", "merge me/one no yes more"}},
		{"approved, and in no list any more", false, true, false, false, nil, true, []string{"merge me/one no ask more"}},
	} {
		list := func(at string, has, shut, sandbox, direct, auto bool, always ...string) []wire.Folder {
			out := list(at, has, shut, sandbox, direct, auto, always...)
			if c.land {
				Find(out, "/w").Always[""] = []string{kinds.Land + "me/one"}
			}
			return out
		}
		if _, got := look(list("/w/old", c.has, true, c.sandbox, c.direct, c.auto, c.always...)); !slices.Equal(got, c.want) {
			t.Errorf("%s:\n%s\nwant\n%s", c.what, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
		if _, got := look(list("/w/old", c.has, false, c.sandbox, c.direct, c.auto, c.always...)); slices.ContainsFunc(got, func(r string) bool { return strings.Contains(r, "more") && r != "write yes yes more" }) { // see ofFolder
			t.Errorf("%s, and it was linked: %q", c.what, got)
		}
		// The new place had it at the look, and then it is out of that folder or linked again.
		shown, _ := look(list("/w/new", c.has, true, c.sandbox, c.direct, c.auto, c.always...))
		gone := slices.DeleteFunc(list("/w/new", false, true, c.sandbox, c.direct, c.auto, c.always...), func(f wire.Folder) bool { return f.Path == "/w/new/one" })
		for what, then := range map[string][]wire.Folder{"gone": gone, "linked again": list("/w/new", c.has, false, c.sandbox, c.direct, c.auto, c.always...)} {
			if fresh, got := look(then); !Unseen(shown, fresh) || Unseen(fresh, fresh) {
				t.Errorf("%s: it is %s, and that is not noticed: %q", c.what, what, got)
			}
		}
	}

	// From directly on the computer, where one copy holds back all of them, to the sandbox, where
	// the other one goes to GitHub.
	l := list("/w/old", true, true, false, true, true)
	Find(l, "/w/old").Repos, Find(l, "/w/new").Repos = []string{"me/one", "me/two"}, []string{"me/two"}
	put(Find(l, "/w/new"), true, false, true)
	if _, got := look(Fill(l, s)); !slices.Contains(got, "auto yes yes more"+hubKinds) {
		t.Errorf("auto mode begins in the sandbox: %q", got)
	}

	// Where pushing or commands end, that row says it.
	for _, what := range []string{wire.Push, wire.Run} {
		l := list("/w/old", true, false, false, true, false)
		set(Find(l, "/w/new"), "a", what, wire.No)
		mark(Find(l, "/w/new"), "a", what)
		if _, got := look(Fill(l, s)); slices.ContainsFunc(got, func(r string) bool {
			return strings.HasPrefix(r, map[string]string{wire.Push: Merge, wire.Run: Hub}[what])
		}) {
			t.Errorf("%s ends: %q", what, got)
		}
	}

	// Which copies count: only those that the account gets, and also by the folder that they are
	// linked to. A folder that opens says itself that GitHub comes back.
	for _, c := range []struct {
		what   string
		change func(old, in, clone *wire.Folder)
		github bool
		opens  bool
	}{
		{"its clone is closed to the account", func(old, in, clone *wire.Folder) { set(clone, "a", wire.Who, wire.No) }, false, false},
		{"only its folder is unlinked", func(old, in, clone *wire.Folder) { old.Local, clone.Local = true, false }, true, false},
		{"the folder itself was closed", func(old, in, clone *wire.Folder) { old.Local, in.Local, in.LocalAround = true, true, true }, false, true},
	} {
		l := append(list("/w/old", true, true, false, true, false), wire.Folder{Path: "/w/old/in", Who: map[string]wire.Rule{}, Always: map[string][]string{}})
		put(&l[len(l)-1], false, true, false)
		c.change(Find(l, "/w/old"), Find(l, "/w/old/in"), Find(l, "/w/old/one"))
		table, got := look(Fill(l, s))
		opens := slices.ContainsFunc(table.Rows, func(r Row) bool { return r.What == wire.Local && r.More })
		if slices.Contains(got, "github no ask more") != c.github || opens != c.opens {
			t.Errorf("%s: %q", c.what, said(table.Rows))
		}
	}

	// A repository that only the folder of before has goes by the clone at the new place too.
	shown := append(list("/w/old", true, false, true, true, false), wire.Folder{Path: "/w/new/one", Sandbox: true, Local: true})
	fresh := Clone(shown)
	fresh[len(fresh)-1].Local = false
	a, _ := look(Fill(shown, s))
	if b, got := look(Fill(fresh, s)); !Unseen(a, b) {
		t.Errorf("its clone was linked again, and that is not noticed: %q", got)
	}
}

// Each thing that asks, or never goes, at the old place and goes on by itself at the new one has a
// row about just that. Where the new place is as the old one there is none, and a new place that
// becomes so between the look and the press is noticed.
func TestMoveGoesOnSomewhere(t *testing.T) {
	yes, asks, no := wire.Yes, wire.Asks, wire.No
	all, commands := every, rule("", yes, asks, yes, yes)
	type place struct {
		sandbox, direct, auto bool
		who                   wire.Rule // of the folder around it
		repos                 []string
		away                  string // the clone that was unlinked by itself
		open                  bool   // nobody set whether it may push
	}
	put := func(f *wire.Folder, p place) {
		f.Sandbox, f.Direct, f.Repos, f.Who["a"] = p.sandbox, p.direct, p.repos, p.who
		if markPlace(f); p.auto {
			f.Always["a"] = []string{kinds.Auto}
		}
		for _, what := range marks {
			if what != wire.Push || !p.open {
				mark(f, "a", what)
			}
		}
	}
	one, both := []string{"me/one"}, []string{"me/one", "me/two"}
	for _, c := range []struct {
		what     string
		mode     string
		old, now place
		always   []string  // what was approved for good in the folder that moves
		land     bool      // merging in me/one was
		own      wire.Rule // of that folder itself, if it does not follow
		inner    string    // whether the account may work in the folder in it
		want     []string  // the rows that say more, but for those of Direct
	}{
		{"an approved command, from directly to the sandbox", wire.ModeAsk, place{direct: true, who: commands}, place{sandbox: true, who: commands},
			[]string{kinds.Run + "make"}, false, wire.Rule{}, no, []string{"always run:make yes yes more but no"}},
		{"an approved command, and the sandbox beside it", wire.ModeAsk, place{direct: true, who: commands}, place{sandbox: true, direct: true, who: commands},
			[]string{kinds.Run + "make"}, false, wire.Rule{}, asks, []string{"always run:make yes yes more but no"}},
		{"an approved command, where agents ask nobody", wire.ModeAuto, place{direct: true, who: commands}, place{sandbox: true, who: commands},
			[]string{kinds.Run + "make"}, false, wire.Rule{}, no, []string{"always run:make yes yes more but no"}},
		{"an approved command, and not all are any more", wire.ModeAsk, place{sandbox: true, direct: true, who: all}, place{sandbox: true, who: commands},
			[]string{kinds.Any, kinds.Run + "make"}, false, wire.Rule{}, no, []string{"always run:make yes yes more but no"}},
		{"an approved command, and the folder in it is open", wire.ModeAsk, place{direct: true, who: commands}, place{sandbox: true, direct: true, who: commands},
			[]string{kinds.Run + "make"}, false, wire.Rule{}, yes, nil},
		{"an approved command, in a copy", wire.ModeAsk, place{direct: true, who: commands}, place{direct: true, who: commands, repos: one},
			[]string{kinds.Run + "make"}, false, wire.Rule{}, no, []string{"always run:make yes yes more but no", "repo me/one no yes more", "push me/one no yes more"}},
		{"an approved command, and auto mode is off", wire.ModeAsk, place{direct: true, auto: true, who: all}, place{direct: true, who: commands},
			[]string{kinds.Run + "make"}, false, wire.Rule{}, yes, []string{"always run:make yes yes more but no"}},
		{"all commands, and auto mode is off", wire.ModeAsk, place{sandbox: true, direct: true, auto: true, who: all}, place{sandbox: true, who: all},
			nil, false, wire.Rule{}, yes, []string{"run yes yes more"}},
		{"all commands, and auto mode is off, on a computer where it is on", wire.ModeAuto, place{sandbox: true, direct: true, auto: true, who: all}, place{sandbox: true, who: all},
			nil, false, wire.Rule{}, yes, nil},
		{"files of a folder without copies", wire.ModeAsk, place{sandbox: true, who: all, repos: one}, place{sandbox: true, who: all},
			[]string{kinds.Back}, false, wire.Rule{}, yes, []string{"write yes yes more", "always back no yes more but no"}},
		{"the same with auto mode", wire.ModeAuto, place{sandbox: true, auto: true, who: all, repos: one}, place{sandbox: true, auto: true, who: all},
			nil, false, wire.Rule{}, yes, []string{"write yes yes more", "auto yes yes more"}},
		{"commits of a copy", wire.ModeAsk, place{sandbox: true, who: rule("", no, yes, yes, yes), repos: one}, place{sandbox: true, who: rule("", yes, yes, yes, no), repos: one},
			nil, false, rule("", yes, yes, yes, no), yes, []string{"repo me/one yes yes more"}},
		{"pushing from a copy", wire.ModeAsk, place{sandbox: true, who: rule("", yes, yes, yes, no), repos: one}, place{sandbox: true, who: commands, repos: one},
			nil, false, commands, yes, []string{"push me/one no yes more", "merge me/one no ask more"}},
		{"pushing from a copy with the tool", wire.ModeAuto, place{sandbox: true, who: rule("", yes, no, yes, asks), repos: one}, place{sandbox: true, auto: true, who: rule("", yes, no, yes, asks), repos: one},
			nil, false, rule("", yes, no, yes, yes), yes, []string{"auto no yes more but ask"}},
		{"pushing from a copy with the tool, where nobody set that", wire.ModeAsk, place{sandbox: true, who: rule("", yes, no, yes, asks), repos: one, open: true}, place{sandbox: true, auto: true, who: rule("", yes, no, yes, asks), repos: one, open: true},
			nil, false, rule("", yes, no, yes, yes), yes, []string{"auto no yes more but ask"}},
		{"commands about a copy, beside one that is away", wire.ModeAsk, place{direct: true, who: commands, repos: both, away: "two"}, place{sandbox: true, direct: true, who: commands, repos: both, away: "two"},
			nil, false, wire.Rule{}, yes, []string{"push me/one yes yes more"}},
		{"merging from another folder", wire.ModeAuto, place{sandbox: true, auto: true, who: rule("", yes, yes, yes, asks), repos: one}, place{sandbox: true, auto: true, who: all, repos: one},
			nil, true, all, yes, []string{"auto yes yes more with issues pulls comments labels people", "always land:me/one no yes more", "push me/one ask yes more"}},
		{"GitHub directly on the computer", wire.ModeAsk, place{direct: true, who: all, repos: one, away: "one"}, place{direct: true, who: all, repos: one},
			nil, false, wire.Rule{}, yes, []string{"github no ask more", "push me/one no yes more", "merge me/one no ask more"}},
	} {
		s := setting(c.mode, true)
		look := func(now place) (Table, []string) {
			list := two(func(old, in, deep, new *wire.Folder) {
				put(old, c.old)
				put(new, now)
				if in.Always["a"] = slices.Clone(c.always); c.land {
					in.Always[""] = []string{kinds.Land + "me/one"}
				}
				if c.own != (wire.Rule{}) {
					in.Who["a"] = c.own
					for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push} {
						mark(in, "a", what)
					}
				}
				set(deep, "a", wire.Who, c.inner)
				mark(deep, "a", wire.Who)
			})
			for top, p := range map[string]place{"/w/old/": c.old, "/w/new/": now} {
				if p.away != "" {
					list = append(list, wire.Folder{Path: top + p.away, Sandbox: true, Local: true, Who: map[string]wire.Rule{}})
				}
			}
			_, table, err := Move(Fill(list, s), "/w/old/in", "/w/new/x", false, s)
			if err != nil {
				t.Fatal(err)
			}
			got := said(slices.DeleteFunc(slices.Clone(table.Rows), func(r Row) bool {
				return r.Folder != "/w/new/x" || r.Account != "a" || !r.More || r.What == wire.Direct
			}))
			for i := range got {
				got[i] = strings.TrimPrefix(got[i], "/w/new/x a ")
			}
			return table, got
		}
		shown, same := look(c.old)
		fresh, got := look(c.now)
		if len(same) > 0 {
			t.Errorf("%s: the new place is as the old one, and the table says %q", c.what, same)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s:\n%s\nwant\n%s", c.what, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
		if len(c.want) > 0 && (!Unseen(shown, fresh) || !newCount(shown.Counts, fresh.Counts)) {
			t.Errorf("%s: that comes after the look, and it is not noticed", c.what)
		}
	}
}

// Between the start and the first message a session can be refused by what is closed in the copies of
// it, or in the folder itself if that is a repository. The table says that in words, and that it ends.
func TestMoveSaysWhetherASessionBegins(t *testing.T) {
	const cannot = " now. Until now it could not, because of what is closed in the repositories that it gets a copy of."
	type rules struct {
		repos  []string
		closed map[string]string // folders in it that the account asks for first, or never may work in
		away   bool              // from GitHub
		change func(f *wire.Folder)
		direct bool // that is on there too, for a folder that follows
	}
	const gone, commit = "If the files of this repository are gone here, a session gets them from GitHub again now.", "What a session commits in its copy comes to the branch of this repository now."
	never := func(f *wire.Folder) { set(f, "a", wire.Write, wire.No) }
	one := []string{"me/one"}
	secret := map[string]string{"one/secret": wire.Asks}
	for _, c := range []struct {
		what            string
		sandbox, direct bool
		old, now        rules
		never           string // what the folder that moves never may
		want            []string
		text            []string
	}{
		{"all repositories are closed, and the new place has none", true, true, rules{repos: one, closed: map[string]string{"one": wire.Asks}}, rules{}, "",
			[]string{"begin no yes more"}, []string{"A session can begin here" + cannot}},
		{"the same with a no", true, false, rules{repos: one, closed: map[string]string{"one": wire.No}}, rules{}, "",
			[]string{"begin no yes more"}, []string{"A session can begin here" + cannot}},
		{"a folder in the clone is closed, in the sandbox", true, false, rules{repos: one, closed: secret}, rules{repos: one}, "",
			[]string{"begin no yes more", "all of the copy me/one no yes more"}, []string{"A session can begin here" + cannot, "A session can use all of its copy of me/one now. Until now a folder in it was closed."}},
		{"the same with a no, directly on the computer", false, true, rules{repos: one, closed: map[string]string{"one/secret": wire.No}}, rules{repos: one}, "",
			[]string{"all of the copy me/one no yes more"}, []string{"A session can use all of its copy of me/one now. Until now a folder in it was closed."}},
		{"the same, in both", true, true, rules{repos: one, closed: secret}, rules{repos: one}, "",
			[]string{"begin in the sandbox no yes more", "all of the copy me/one no yes more"}, []string{"A session can begin here in the sandbox" + cannot, "A session can use all of its copy of me/one now. Until now a folder in it was closed."}},
		{"a folder in the clone is open", true, true, rules{repos: one, closed: map[string]string{"one/secret": wire.Yes}}, rules{repos: one}, "", nil, nil},
		{"the files of the repository are gone", true, false, rules{repos: one, away: true, change: func(f *wire.Folder) { set(f, "a", wire.Push, wire.No) }}, rules{repos: one, change: func(f *wire.Folder) { set(f, "a", wire.Push, wire.No) }}, "",
			[]string{"repo me/one yes yes more"}, []string{gone}},
		{"commits, and the folder never lets files change", true, false, rules{repos: one, change: never}, rules{repos: one}, wire.Write, nil, nil},
		{"the same, and the new place also works directly", true, false, rules{repos: one}, rules{repos: one, direct: true}, wire.Write, nil, nil},
		{"commits, and the folder never runs commands", true, false, rules{repos: one, change: never}, rules{repos: one}, wire.Run,
			[]string{"write no yes more", "push no yes more", "push me/one no yes more"}, []string{"", "", ""}},
		{"commits begin to come", true, false, rules{repos: one, change: never}, rules{repos: one}, wire.Push,
			[]string{"write no yes more", "run no yes more", "repo me/one yes yes more"}, []string{"", "", commit}},
		{"commits, and the files are gone", true, false, rules{repos: one, away: true, change: never}, rules{repos: one}, wire.Push,
			[]string{"repo me/one yes yes more"}, []string{gone + " " + commit}},
	} {
		s := setting(wire.ModeAsk, true)
		look := func(now rules) (Table, []Row) {
			list := two(func(old, in, deep, place *wire.Folder) {
				for f, x := range map[*wire.Folder]rules{old: c.old, place: now} {
					f.Sandbox, f.Direct, f.Repos = c.sandbox, c.direct || x.direct, x.repos
					markPlace(f)
					for _, what := range []string{wire.Who, wire.Write, wire.Run, wire.Push} {
						set(f, "a", what, wire.Yes)
						mark(f, "a", what)
					}
					if x.change != nil {
						x.change(f)
					}
				}
				if c.never != "" {
					set(in, "a", c.never, wire.No)
					mark(in, "a", c.never)
				}
			})
			list = slices.Delete(list, 3, 4)
			for top, x := range map[string]rules{"/w/old/": c.old, "/w/new/": now} {
				if x.away {
					list = append(list, wire.Folder{Path: top + "one", Sandbox: true, Local: true, Who: map[string]wire.Rule{}})
				}
				for _, p := range slices.Sorted(maps.Keys(x.closed)) {
					list = append(list, wire.Folder{Path: top + p, Sandbox: true, Who: map[string]wire.Rule{"a": {Use: x.closed[p]}}, Set: map[string][]string{"a": {wire.Who}}})
				}
			}
			_, table, err := Move(Fill(list, s), "/w/old/in", "/w/new/x", false, s)
			if err != nil {
				t.Fatal(err)
			}
			return table, slices.DeleteFunc(slices.Clone(table.Rows), func(r Row) bool { return r.Account != "a" || !r.More })
		}
		shown, same := look(c.old)
		fresh, rows := look(c.now)
		if len(same) > 0 {
			t.Errorf("%s: the new place is as the old one, and the table says %q", c.what, said(same))
		}
		got, text := []string{}, []string{}
		for i, r := range said(rows) {
			if r = strings.TrimPrefix(r, "/w/new/x a "); c.old.away && rows[i].What != wire.Repo {
				continue // reading is of another test
			}
			got, text = append(got, r), append(text, rows[i].Text)
		}
		if !slices.Equal(got, c.want) || !slices.Equal(text, c.text) {
			t.Errorf("%s:\n%s\n%s\nwant\n%s\n%s", c.what, strings.Join(got, "\n"), strings.Join(text, "\n"), strings.Join(c.want, "\n"), strings.Join(c.text, "\n"))
		}
		if unseen := Unseen(shown, fresh); unseen != (len(c.want) > 0 || c.now.direct) || unseen != newCount(shown.Counts, fresh.Counts) {
			t.Errorf("%s: that comes after the look: noticed %v", c.what, unseen)
		}
	}
	// A folder that opens in the one that moves, which can be a repository itself.
	list := Fill(two(func(old, in, deep, place *wire.Folder) {
		for _, f := range []*wire.Folder{old, place} {
			set(f, "a", wire.Who, wire.Yes)
			mark(f, "a", wire.Who)
		}
		set(in, "a", wire.Who, wire.Yes)
		mark(in, "a", wire.Who)
	}), setting(wire.ModeAsk, true))
	shut := Clone(list)
	set(&shut[3], "a", wire.Who, wire.Asks)
	mark(&shut[3], "a", wire.Who)
	_, was, _ := Move(shut, "/w/old/in", "/w/new/x", false, setting(wire.ModeAsk, true))
	_, is, _ := Move(list, "/w/old/in", "/w/new/x", false, setting(wire.ModeAsk, true))
	if can := func(t Table) bool {
		return slices.ContainsFunc(t.Counts, func(c Count) bool {
			return c.Folder == "/w/new/x" && c.Account == "a" && c.Can[Boxed+", "+asRepo] == wire.Yes
		})
	}; can(was) || !can(is) || !Unseen(was, is) {
		t.Errorf("a repository itself, with a closed folder in it: %v, then %v", can(was), can(is))
	}
}

// What somebody can do counts too, beside the rows. A repository that was not in it goes by what
// counts for any.
func TestUnseenInTheCounts(t *testing.T) {
	yes, asks, no := wire.Yes, wire.Asks, wire.No
	for _, c := range []struct {
		what       string
		shown, now map[string]string
		unseen     bool
	}{
		{"GitHub from now on", nil, map[string]string{Hub: asks}, true},
		{"GitHub without a question", map[string]string{Hub: asks}, map[string]string{Hub: yes}, true},
		{"GitHub, but less", map[string]string{Hub: yes}, map[string]string{Hub: asks}, false},
		{"no GitHub after all", map[string]string{Hub: asks}, nil, false},
		{"merging from now on", map[string]string{Merge: asks, Merge + " me/one": no}, map[string]string{Merge: asks, Merge + " me/one": asks}, true},
		{"merging without a question", map[string]string{Merge: asks, Merge + " me/one": asks}, map[string]string{Merge: asks, Merge + " me/one": yes}, true},
		{"merging in any repository", map[string]string{Merge: no}, map[string]string{Merge: asks}, true},
		{"a repository that goes as any other does", map[string]string{Merge: asks}, map[string]string{Merge: asks, Merge + " me/one": asks}, false},
		{"a repository that goes better than any other", map[string]string{Merge: asks}, map[string]string{Merge: asks, Merge + " me/one": yes}, true},
		{"one that was refused goes as any other does", map[string]string{Merge: asks, Merge + " me/one": no}, map[string]string{Merge: asks}, true},
		{"one that is refused from now on", map[string]string{Merge: asks}, map[string]string{Merge: asks, Merge + " me/one": no}, false},
	} {
		table := func(can map[string]string) Table {
			return Table{Counts: []Count{{Folder: "/w/x", Account: "a", Model: later, Can: can}}}
		}
		if got := Unseen(table(c.shown), table(c.now)); got != c.unseen {
			t.Errorf("%s: %v", c.what, got)
		}
	}
}

// Two rules that another one also covers.
func TestMoveByItself(t *testing.T) {
	list := two(func(old, in, deep, place *wire.Folder) {
		old.Direct, old.NoVPN, old.OnlyFor = true, true, "me/shop"
		old.Who["a"] = every
	})
	for _, sandbox := range []bool{true, false} {
		list[1].Sandbox = sandbox
		if got := able(list, "/w/old", &list[1], "a", "", false, true, nil, nil, nil).level(wire.VPN); got != yesNo(sandbox) {
			t.Errorf("the sandbox is on: %v, and going around the VPN is %s", sandbox, got)
		}
	}
	for repo, want := range map[string]string{"me/shop": wire.Yes, "me/one": wire.No} {
		if got := merges(list, "/w/old", "a", "", repo); got != want {
			t.Errorf("merging in %s is %s in a folder that is only for one repository", repo, got)
		}
	}
}

// What somebody approves after the look makes it another move, also where it counts at both
// places and no row says it. The same moment twice is always the same.
func TestUnseenWhatIsApprovedMeanwhile(t *testing.T) {
	s := setting(wire.ModeAsk, true)
	list := Fill(two(func(old, in, deep, place *wire.Folder) {
		for _, f := range []*wire.Folder{old, in, deep, place} {
			f.Sandbox, f.Direct = true, true
			markPlace(f)
			f.Always["a"] = []string{"run make"}
			for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push, wire.Auto} {
				set(f, "a", what, wire.Yes)
				mark(f, "a", what)
			}
			set(f, "b", wire.Net, wire.Asks)
			mark(f, "b", wire.Net)
		}
	}), s)
	look := func(list []wire.Folder) Table {
		t.Helper()
		_, table, err := Move(list, "/w/old/in", "/w/new/x", false, s)
		if err != nil {
			t.Fatal(err)
		}
		return table
	}
	shown := look(list)
	b, _ := json.Marshal(shown) // it can go to a page and back
	var back Table
	if json.Unmarshal(b, &back); Unseen(shown, look(list)) || Unseen(back, look(list)) || Unseen(look(list), back) {
		t.Error("the same moment twice is something new")
	}
	for _, c := range []struct {
		what   string
		unseen bool
		change func(f *wire.Folder)
	}{
		{"a merge without a question", true, func(f *wire.Folder) { f.Always[""] = []string{"land me/shop"} }},
		{"all commands that delete", true, func(f *wire.Folder) { f.Always["a"] = append(f.Always["a"], kinds.Any) }},
		{"a command", true, func(f *wire.Folder) { f.Always["b"] = []string{"run make"} }},
		{"issues", true, func(f *wire.Folder) { f.Always["b"] = []string{"issues me/shop"} }},
		{"a right of its own", true, func(f *wire.Folder) { set(f, "b", wire.Net, wire.Yes) }},
		{"one model may not work there, and that was set", false, func(f *wire.Folder) { f.Models["b"] = map[string]string{"m": wire.No} }},
		{"a yes for one that may not do it", false, func(f *wire.Folder) { set(f, "b", wire.Net, wire.No); f.Always["b"] = []string{"search"} }},
		{"less of a right", false, func(f *wire.Folder) { set(f, "b", wire.Net, wire.No) }},
		{"a yes that was taken back", false, func(f *wire.Folder) { f.Always["a"] = []string{kinds.Auto} }},
		{"it goes around the VPN", true, func(f *wire.Folder) { f.NoVPN = true }},
	} {
		then := Clone(list)
		for _, p := range []string{"/w/old/in", "/w/old/in/deep"} {
			c.change(Find(then, p))
		}
		then = Fill(then, s)
		if got := Unseen(shown, look(then)); got != c.unseen {
			t.Errorf("%s: %v", c.what, got)
		}
		if again := look(then); Unseen(again, look(then)) {
			t.Errorf("%s: the same moment twice is something new", c.what)
		}
	}

	// A folder in it with less than the ones around it, and then its rules are gone.
	less := Clone(list)
	set(Find(less, "/w/old/in/deep"), "a", wire.Push, wire.No)
	mark(Find(less, "/w/old/in/deep"), "a", wire.Push)
	less = Fill(less, s)
	gone := slices.DeleteFunc(Clone(less), func(f wire.Folder) bool { return f.Path == "/w/old/in/deep" })
	if !Unseen(look(less), look(gone)) || Unseen(look(gone), look(less)) {
		t.Error("the rules of a folder in it are gone, or came")
	}

	// What counts for a folder or a model that only one of the tables names. There are no rows.
	can := func(folder, model, net string) Count {
		return Count{Folder: folder, Account: "a", Model: model, Can: map[string]string{wire.Net: net}}
	}
	merge := func(each, one string) Count { // each repository, and one with a name of its own in the table
		x := Count{Folder: "/w/x", Account: "a", Model: later, Can: map[string]string{Merge: each}}
		if one != "" {
			x.Can[Merge+" me/one"] = one
		}
		return x
	}
	all := []Count{can("/w/x", later, wire.Asks), {Folder: "/w/x", Model: later, Later: true}}
	for _, c := range []struct {
		what       string
		shown, now []Count
		unseen     bool
	}{
		{"a model that goes with its account now, and had less", append(slices.Clone(all), can("/w/x", "m", wire.No)), all, true},
		{"one that had more", append(slices.Clone(all), can("/w/x", "m", wire.Yes)), all, false},
		{"a model that somebody named, with the same", all, append(slices.Clone(all), can("/w/x", "m", wire.Asks)), false},
		{"one with more", all, append(slices.Clone(all), can("/w/x", "m", wire.Yes)), true},
		{"a folder in it that has no rules now, and had less", append(slices.Clone(all), can("/w/x/in", later, wire.No)), all, true},
		{"one that has rules now, and less", all, append(slices.Clone(all), can("/w/x/in", later, wire.No)), false},
		{"merging in a repository that nobody names now, and it was refused", []Count{merge(wire.Asks, wire.No)}, []Count{merge(wire.Asks, "")}, true},
		{"in one that has a name now, and it is refused", []Count{merge(wire.Asks, "")}, []Count{merge(wire.Asks, wire.No)}, false},
		{"in one that has a name now, and it asks as each one did", []Count{merge(wire.Asks, "")}, []Count{merge(wire.Asks, wire.Asks)}, false},
		{"in one that has a name now, and each other one was refused", []Count{merge(wire.No, "")}, []Count{merge(wire.No, wire.Asks)}, true},
		{"an account that is new, with more than a later one", all, append(slices.Clone(all), Count{Folder: "/w/x", Account: "b", Model: later, Can: map[string]string{wire.Net: wire.Asks}}), true},
	} {
		if got := Unseen(Table{Counts: c.shown}, Table{Counts: c.now}); got != c.unseen {
			t.Errorf("%s: %v", c.what, got)
		}
	}

	// Nobody works there, and it opens.
	shut := Clone(list)
	for i := range shut {
		for id := range s.Accounts {
			set(&shut[i], id, wire.Who, wire.No)
			mark(&shut[i], id, wire.Who)
		}
		mark(&shut[i], "", wire.Others)
	}
	open := Fill(shut, s)
	Find(shut, "/w/old/in").Local = true
	if shut = Fill(shut, s); !Unseen(look(shut), look(open)) {
		t.Error("a folder opens where nobody works")
	}
}

// Windows does not mind capitals, so two rules can be for one folder there. Only the first one
// counts, and only that one is in the table.
func TestMoveTwoRulesForOneFolder(t *testing.T) {
	s := setting(wire.ModeAsk, true)
	list := []wire.Folder{}
	for _, p := range []string{`D:\W`, `D:\W\Shop`, `D:\W\shop`, `D:\W\Shop\In`, `D:\W\shop\in`, `D:\W\New`} {
		list = append(list, wire.Folder{Path: p, Sandbox: true, Who: map[string]wire.Rule{}, Always: map[string][]string{}})
	}
	for i, to := range map[int]string{1: wire.Asks, 2: wire.Yes, 3: wire.Asks, 4: wire.Yes, 5: wire.No} { // the second gives more
		set(&list[i], "a", wire.Net, to)
		mark(&list[i], "a", wire.Net)
	}
	list = Fill(list, s)
	for _, from := range []string{`D:\W\Shop`, `d:\w\shop`} {
		now, table, err := Move(list, from, `D:\W\New\Shop`, false, s)
		if err != nil {
			t.Fatal(err)
		}
		if Unseen(table, table) {
			t.Errorf("%s: the same moment twice is something new", from)
		}
		for _, x := range table.Counts {
			if f := Around(now, x.Folder); x.Account == "a" && x.Can[wire.Net] != wire.Asks || f.Path != x.Folder {
				t.Errorf("%s: this does not count: %+v", from, x)
			}
		}
		want := []string{`D:\W\New\Shop a net ask ask but no`, `D:\W\New\Shop\In a net ask ask but no`}
		if got := said(but(table.Rows)); !slices.Equal(got, want) {
			t.Errorf("%s: %q", from, got)
		}
	}
}

// A table is seen if it says nothing new, and nothing that gives more than was shown.
func TestUnseen(t *testing.T) {
	row := func(what, was, to string, more bool) Row {
		return Row{Change: wire.Change{Folder: "/w/x", Account: "a", What: what, To: to}, Was: was, More: more}
	}
	with := func(r Row, change func(r *Row)) Row { change(&r); return r }
	less, asks, yes := row(wire.Push, wire.Yes, wire.Asks, false), row(wire.Push, wire.No, wire.Asks, true), row(wire.Push, wire.No, wire.Yes, true)
	model := func(r *Row) { r.Model = "m" }
	shut := row(wire.Local, wire.Yes, wire.Yes, false)
	auto := with(row(wire.Auto, wire.Yes, wire.Yes, true), func(r *Row) { r.Covers = []string{"issues"} })
	for _, c := range []struct {
		what       string
		shown, now []Row
		unseen     bool
	}{
		{"nothing", nil, nil, false},
		{"the same, in another order", []Row{less, auto}, []Row{auto, less}, false},
		{"a row that is new", []Row{less}, []Row{less, auto}, true},
		{"a loss that is new", nil, []Row{less}, true},
		{"it was shown for another account", []Row{asks}, []Row{with(asks, func(r *Row) { r.Account = "b" })}, true},
		{"for one model", []Row{asks}, []Row{asks, with(asks, model)}, true},
		{"for one that nobody knows", []Row{with(asks, model)}, []Row{with(asks, func(r *Row) { r.Unknown = true })}, true},
		{"for a later account", []Row{with(asks, func(r *Row) { r.Account = "" })}, []Row{with(asks, func(r *Row) { r.Account, r.Later = "", true })}, true},
		{"for another repository", []Row{with(asks, func(r *Row) { r.Repo = "me/one" })}, []Row{with(asks, func(r *Row) { r.Repo = "me/two" })}, true},
		{"more than was shown", []Row{asks}, []Row{yes}, true},
		{"less than was shown", []Row{yes}, []Row{asks}, false},
		{"it loses even more", []Row{less}, []Row{row(wire.Push, wire.Yes, wire.No, false)}, false},
		{"it gets nothing after all", []Row{yes}, nil, false},
		{"it does not lose it after all", []Row{less}, nil, true},
		{"one model does not lose it, and its account does", []Row{less, with(row(wire.Push, wire.Yes, wire.No, false), model)}, []Row{less}, true},
		{"one model goes the way of its account", []Row{less, with(row(wire.Push, wire.Yes, wire.Yes, false), model)}, []Row{less}, false},
		{"one model gets what its account gets", []Row{asks, with(row(wire.Push, wire.No, wire.No, false), model)}, []Row{asks}, true},
		{"the word more", []Row{with(auto, func(r *Row) { r.More = false })}, []Row{auto}, true},
		{"auto mode covers more", []Row{with(auto, func(r *Row) { r.Covers = nil })}, []Row{auto}, true},
		{"auto mode covers less", []Row{auto}, []Row{with(auto, func(r *Row) { r.Covers = nil })}, false},
		{"it did nothing yet", []Row{with(yes, func(r *Row) { r.Sleeps = true })}, []Row{yes}, true},
		{"it does nothing any more", []Row{yes}, []Row{with(yes, func(r *Row) { r.More, r.Sleeps = false, true })}, false},
		{"the new place gives less", []Row{less}, []Row{with(less, func(r *Row) { r.Place = wire.No })}, true},
		{"the new place gives as much", []Row{with(less, func(r *Row) { r.Place = wire.No })}, []Row{less}, false},
		{"a folder opens", []Row{shut}, []Row{row(wire.Local, wire.Yes, wire.No, true)}, true},
		{"a folder stays closed after all", []Row{row(wire.Local, wire.Yes, wire.No, true)}, []Row{shut}, false},
		{"it can be linked again", []Row{shut}, []Row{with(shut, func(r *Row) { r.Linkable = true })}, true},
		{"the sandbox goes off", []Row{row(wire.Sandbox, wire.No, wire.Yes, false)}, []Row{row(wire.Sandbox, wire.No, wire.No, false)}, true},
		{"the sandbox stays after all, and it can go around the VPN", []Row{row(wire.Sandbox, wire.Yes, wire.No, true)}, nil, true},
		{"the sandbox does not come after all", []Row{row(wire.Sandbox, wire.No, wire.Yes, false)}, nil, true},
		{"around the VPN after all", []Row{row(wire.VPN, wire.No, wire.Yes, false)}, nil, true},
		{"later accounts can come after all", []Row{row(wire.Others, wire.No, wire.Yes, false)}, nil, true},
	} {
		if got := Unseen(Table{Rows: c.shown}, Table{Rows: c.now}); got != c.unseen {
			t.Errorf("%s: %v", c.what, got)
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
		if now, rows, err := Move(list, c[0], c[1], false, s); err == nil || now != nil || rows.Rows != nil || !strings.Contains(err.Error(), c[2]) {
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
		if (path.Base(f.Path) == "a" || path.Base(f.Path) == "d") && r.IntN(4) == 0 { // the clone of a repository, unlinked
			f.Local = true
		}
		if f.Local {
			f.LocalAround = r.IntN(2) == 0
		}
		if r.IntN(6) == 0 {
			f.OnlyFor = "me/shop"
		}
		if r.IntN(3) == 0 {
			f.Repos = []string{some("me/one", "me/two"), some("me/a", "me/b", "me/d")} // some of these clones have rules
		}
		if r.IntN(2) == 0 {
			f.Always[""] = append(f.Always[""], kinds.Land+some("me/shop", "me/a"))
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
			for _, k := range slices.Sorted(maps.Keys(lasting)) {
				if r.IntN(5) == 0 && !slices.Contains(f.Always[id], k) {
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

// Over many of those lists, moved with one of the buttons. It takes long, so it is two tests. The checks
// of a pull request deal the slowest tests out first, each to another job; see check/part.
func TestMoveByChance(t *testing.T)     { moveByChance(t, 0) }
func TestMoveByChanceMore(t *testing.T) { moveByChance(t, 4) }

func moveByChance(t *testing.T, first uint64) {
	// It makes much that is gone at once, and keeps little: that way half of the time was for that.
	defer debug.SetGCPercent(debug.SetGCPercent(400))
	kept, seen := 0, map[string]int{}
	var mu sync.Mutex
	t.Run("lists", func(t *testing.T) {
		for part := first; part < first+4; part++ { // side by side, so that it is quick
			t.Run(fmt.Sprint(part), func(t *testing.T) {
				t.Parallel()
				k, some := moveLists(t, 14+part*100, 400)
				mu.Lock()
				defer mu.Unlock()
				kept += k
				for what, n := range some {
					seen[what] += n
				}
			})
		}
	})
	if kept < 500 {
		t.Errorf("it tests too little: %d", kept)
	}
	for _, what := range []string{"account no", "others no", Reads + " no", wire.Repo + " yes", wire.Push + " yes", "later yes", "unknown yes", "goes on yes",
		"linkable yes", "sleeps yes", "merging from now on", "the new place changed, and it was not shown", "something else was approved, and no row says it", "the new place changed, and nobody gets more", "covers yes", "an act goes better", "somebody gets more", "nobody gets it", "a folder opens", "a later account gets more", Hub + " from now on", Merge + " from now on",
		"begi: more yes", "begi: more no", "all : more yes", "all : more no"} {
		if seen[what] < 20 {
			t.Errorf("it tests too little of %q: %d", what, seen[what])
		}
	}
}

func moveLists(t *testing.T, stream uint64, lists int) (kept int, seen map[string]int) {
	r := rand.New(rand.NewPCG(seed, stream))
	seen = map[string]int{}
	for i := range lists {
		list, s := places(r)
		way, keep := ways[r.IntN(len(ways))], r.IntN(2) == 0
		if up := Around(list, path.Dir(way[0])); up != nil && r.IntN(3) > 0 { // a person closes the folder around it
			shutIn(list, up.Path)
			for j := range list {
				list[j].LocalAround = list[j].LocalAround && r.IntN(4) > 0
			}
			list = Fill(list, s)
		}
		now, table, err := Move(list, way[0], way[1], keep, s)
		if err != nil {
			t.Fatalf("seed %d, stream %d, list %d, %v: %v\n%s", seed, stream, i, way, err, shown(list))
		}
		rows := table.Rows
		problem := nothingElse(list, now, rows, way[0], way[1])
		if keep && problem == "" {
			kept++
			problem = exactly(list, now, rows, way[0], way[1], s)
		}
		if problem == "" {
			problem = silent(list, now, rows, way[0], way[1], keep, s, seen)
		}
		if problem == "" {
			problem = meanwhile(r, list, now, table, way[0], way[1], keep, s, seen)
		}
		for _, r := range rows {
			seen[r.What+" "+yesNo(r.Repo != "")]++
			seen["later "+yesNo(r.Later)]++
			seen["unknown "+yesNo(r.Unknown)]++
			seen["goes on "+yesNo(r.Place != "")]++
			seen["linkable "+yesNo(r.Linkable)]++
			seen["sleeps "+yesNo(r.Sleeps)]++
		}
		if problem != "" {
			t.Fatalf("seed %d, stream %d, list %d, %v, keep %v, %s, chosen %v: %s\n%s\nafter\n%s\n%s", seed, stream, i, way, keep, s.Mode, s.Chosen, problem, shown(list), shown(now), strings.Join(said(rows), "\n"))
		}
	}
	return kept, seen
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
		if r.More && (r.Was == r.To || r.Allow == kinds.Back) && slices.ContainsFunc(rows, func(x Row) bool {
			return (x.More || x.To == wire.No) && (x.Repo != "" || x.What == Hub) && x.Folder == r.Folder && x.Account == r.Account && x.Later == r.Later
		}) {
			continue // the same, in a copy of one of those or without one
		}
		if r.More && r.Repo == "" && r.What != Hub && r.What != Begin && r.What != Boxed && !strings.HasPrefix(r.Allow, kinds.Land) && !(r.Later && r.What == Reads) || r.Place != "" {
			return "somebody gets more"
		}
	}
	return ""
}

// home is the repository of a folder itself, and everywhere are all of them in these lists, with
// one that none of them has.
const home = "me/shop"

var everywhere = []string{"me/one", "me/two", "me/a", "me/b", "me/d", "me/shop", "me/other"}

// others are in no list, and have a name that a clone in these lists can have.
var others = []string{"you/a", "you/b", "you/c", "you/d", "you/new", "you/w", "you/x"}

// written gives what counts for an account in a folder with a model, as it is written, by the functions that decide it.
// Those about an own model are hides and reposFor in the app; see Reads and ReposFor.
func written(list []wire.Folder, path, id, model string, own bool) map[string]string {
	f := Around(list, path)
	out := map[string]string{wire.Who: Reach(f, id, model)}
	if own {
		out[Reads] = yesNo(Level(f, id, model) == wire.Yes || JustAsks(list, f, id, model) && slices.ContainsFunc(list, func(g wire.Folder) bool {
			// from a folder around it, and one without rules is in the folder that has them
			return Within(g.Path, path) && !Within(path, g.Path) && Reach(&g, id, model) != wire.No
		}))
	}
	for _, r := range everywhere {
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
			if in := Find(list, clone); in != nil {
				z := Of(in, id)
				out[wire.Push+" "+r] = Least(out[wire.Push+" "+r], Least(z.Push, z.Write))
			}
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

// An act is one thing that somebody does. What it comes to depends on where: directly on the
// computer or in the sandbox.
const (
	makes   = "run make"
	looks   = "look at a pull request with gh"
	itself  = "look at a pull request with gh, in a folder that is a repository"
	clears  = "delete on the computer with a command"
	curls   = "read a site with a command"
	sends   = "send to a site from a command that runs"
	visits  = "read a site"
	finds   = "search the web"
	files   = "change a file of the folder"
	calls   = "use a tool of a service"
	nets    = "the network of Codex"
	notes   = "remember something"
	issues  = "open an issue in "
	its     = "open an issue in the folder, which is a repository"
	merging = "merge in "
	pushing = "push to the main branch of "
	pushes2 = "push from the folder itself to the main branch of "
	release = "run something of that kind that auto mode asks about"
	commit  = "commit in the copy of "
	viewing = "look with a command at a pull request of "
	tool    = "push with the tool from the copy of "
	besides = "merge from another folder in "

	// Before the first message. The last two are about the copy of a repository.
	starts  = "begin a session"
	itsOwn  = "begin a session in a folder that is a repository"
	useAll  = "use all of the copy of "
	refetch = "begin a session where the files are gone of "
)

// lasting has the acts that a lasting yes is about, for each kind that there is.
var lasting = map[string][]string{
	kinds.Run + "make":         {makes, release},
	kinds.Run + "gh pr view":   {looks, itself},
	kinds.Any:                  {clears},
	kinds.Site + "a.example":   {visits, curls},
	kinds.Reach + "a.example":  {sends},
	kinds.Search:               {finds},
	kinds.Write:                {files},
	kinds.Back:                 {files},
	kinds.Tool + "mcp__x__say": {calls},
	kinds.Issues + "me/shop":   {issues + "me/shop", its},
	kinds.Issues + "me/a":      {issues + "me/a"},
	kinds.Comments + "me/shop": {issues + "me/shop", its},
}

// landings are the same for what was approved about a repository, for everyone.
var landings = map[string][]string{
	kinds.Land + "me/shop": {pushing + "me/shop", pushes2 + "me/shop", merging + "me/shop", besides + "me/shop"},
	kinds.Land + "me/a":    {pushing + "me/a", pushes2 + "me/a", merging + "me/a", besides + "me/a"},
}

// A person is a model of an account in a folder, with all that the app looks at.
type person struct {
	f           *wire.Folder
	id, model   string
	works       bool
	whole       bool              // it works in copies, or no folder in it is hidden from it
	free, looks bool              // commands go on directly, and what the sandbox asks about is looked at
	commits     map[string]bool   // whether those of the sandbox come to that repository
	push        string            // what mayPush says
	away        bool              // one of its copies stays away from GitHub
	copies      map[string]string // the same for the repositories of which it has a copy: mayPushCopy
	asks        map[string]bool   // of those: pushing asks, where it is linked or for its clone, also under auto mode
	merges      map[string]string // what mayMerge lets it do in a repository
	lands, does map[string]bool

	linked, none bool            // the folder gives repositories, and no folder in it is hidden
	open, near   map[string]bool // of those copies: no folder in it is hidden, and it does not stay away from GitHub
}

func meets(list []wire.Folder, path, id, model string, own bool, mode string) *person {
	f := Around(list, path)
	p := &person{f: f, id: id, model: model, works: Reach(f, id, model) != wire.No, push: Least(Of(f, id).Push, Of(f, id).Write), copies: map[string]string{}, asks: map[string]bool{}, commits: map[string]bool{}, merges: map[string]string{}, lands: map[string]bool{}, open: map[string]bool{}, near: map[string]bool{}}
	if f.Local {
		p.push = wire.No
	}
	all := func(at string) bool {
		return !slices.ContainsFunc(list, func(g wire.Folder) bool {
			return g.Path != at && Within(at, g.Path) && Level(&g, id, model) != wire.Yes && !(own && JustAsks(list, &g, id, model))
		})
	}
	p.none, p.linked = all(path), ReposFor(list, path, id, model) != nil
	p.whole = p.none
	r := Of(f, id)
	p.free = f.Direct && Free(f, id)
	p.looks = p.free || mode == wire.ModeAuto || mode == wire.ModeSandbox || f.Direct && slices.Contains(f.Always[id], kinds.Any) && r.Write == wire.Yes && r.Run == wire.Yes && r.Net == wire.Yes && r.Push == wire.Yes
	is := written(list, path, id, model, false)
	for _, r := range everywhere {
		if is[wire.Repo+" "+r] == wire.Yes {
			p.copies[r] = is[wire.Push+" "+r]
			from := ReposFor(list, path, id, model)
			p.away = p.away || Local(list, from.Path) || Local(list, path2(from.Path, r))
			p.whole, p.commits[r] = true, Least(Of(from, id).Write, wire.Yes) != wire.No && Least(Of(f, id).Write, wire.Yes) != wire.No
			clone := path2(from.Path, r)
			for _, at := range []string{from.Path, clone} {
				if g := Find(list, at); g != nil {
					for what, l := range map[string]string{wire.Push: Of(g, id).Push, wire.Write: Of(g, id).Write} {
						p.asks[r] = p.asks[r] || l == wire.Asks && (what == wire.Push || RuleOf(list, g, id, what) != nil)
					}
				}
			}
			p.open[r], p.near[r] = all(clone), !Local(list, from.Path) && !Local(list, clone)
		}
	}
	around := []*wire.Folder{}
	for i := range list {
		if Within(list[i].Path, path) {
			around = append(around, &list[i])
		}
	}
	for _, r := range append(others, everywhere...) { // approved for good or not: it can be refused either way
		p.lands[kinds.Land+r], p.merges[r] = Lands(list, r), wire.Yes
		for _, g := range around {
			clone := path2(g.Path, r)
			if at := Around(list, clone); at != g && at.Local {
				p.merges[r] = wire.No
			}
			if g != f && !slices.Contains(g.Repos, r) {
				continue
			}
			if g.Local || !Reaches(list, r, g.Path) || !Lets(list, g, path, id, model) || slices.Contains(g.Repos, r) && Local(list, clone) {
				p.merges[r] = wire.No
			}
			p.merges[r] = Least(p.merges[r], Of(g, id).Push)
			switch Least(Of(g, id).Write, wire.Yes) {
			case wire.No:
				p.merges[r] = wire.No
			case wire.Asks:
				if RuleOf(list, g, id, wire.Write) != nil {
					p.merges[r] = Least(p.merges[r], wire.Asks)
				}
			}
			if h := Find(list, clone); h != nil && slices.Contains(g.Repos, r) {
				for what, l := range map[string]string{wire.Push: Of(h, id).Push, wire.Write: Of(h, id).Write} {
					if l = Least(l, wire.Yes); l == wire.No || l == wire.Asks && (what == wire.Push || RuleOf(list, h, id, what) != nil) {
						p.merges[r] = Least(p.merges[r], l)
					}
				}
			}
		}
	}
	return p
}

// may says what an act comes to in one place, as decide, mayReach, gitHub and mergesIn do in
// the app: it goes on, it asks, or it is not possible. With only, of all that was approved for
// good only that counts.
func (p *person) may(direct bool, act string, only ...string) string {
	r, yes, asks, no := Of(p.f, p.id), wire.Yes, wire.Asks, wire.No
	if !p.works || direct && !p.f.Direct || !direct && !p.f.Sandbox {
		return no
	}
	for _, l := range []*string{&r.Write, &r.Run, &r.Net, &r.Push} {
		*l = Least(*l, *l) // what is not a level counts as no
	}
	has := func(k string) bool {
		return (len(only) == 0 || slices.Contains(only, k)) && (slices.Contains(p.f.Always[p.id], k) || p.lands[k])
	}
	auto := has(kinds.Auto) && !slices.Contains([]string{r.Write, r.Run, r.Net, r.Push}, asks)
	all := p.f.Direct && auto && r.Run == yes && r.Write == yes
	granted := func(list ...string) bool {
		return slices.ContainsFunc(list, func(k string) bool { return has(k) || auto && kinds.ByAuto(k) })
	}
	goesIf := func(is bool) string {
		if is {
			return yes
		}
		return asks
	}
	command := func(kinds ...string) string {
		level := Least(r.Run, r.Write)
		switch {
		case level == no:
			return no
		case direct:
			return goesIf(all || granted(kinds...) && (p.whole || act == itself))
		}
		return goesIf(level == yes || granted(kinds...))
	}
	what, repo := act, ""
	if i := strings.LastIndex(act, " ") + 1; strings.Contains(act, "/") {
		what, repo = act[:i], act[i:]
	}
	switch what {
	case makes:
		return command(kinds.Run + "make")
	case release:
		if command() == no || direct && p.free || !direct && p.looks {
			return Least(command(), asks)
		}
		return command(kinds.Run + "make")
	case looks, itself:
		// With copies the sandbox reaches those, and else the folder if that is a repository.
		reach := p.push != no
		if act == looks {
			reach = slices.ContainsFunc(slices.Collect(maps.Values(p.copies)), func(to string) bool { return to != no })
		}
		if direct && (p.f.Local || p.away && act == looks) || !direct && !reach {
			return no
		}
		return command(kinds.Run + "gh pr view")
	case clears:
		if !direct { // there it is only the copy of that session
			return no
		}
		return Least(command(), goesIf(has(kinds.Any)))
	case curls:
		if r.Net == no {
			return command()
		}
		return command(kinds.Site + "a.example")
	case sends:
		switch {
		case command() == no:
			return no
		case direct: // nothing holds it then
			return yes
		case r.Net == asks:
			return goesIf(granted(kinds.Reach + "a.example"))
		}
		return Least(r.Net, yes)
	case visits, finds:
		if r.Net != asks {
			return Least(r.Net, yes)
		}
		return goesIf(granted(map[string]string{visits: kinds.Site + "a.example", finds: kinds.Search}[what]))
	case files:
		switch {
		case r.Write == no:
			return no
		case direct:
			return goesIf(r.Write == yes || granted(kinds.Write))
		case len(p.copies) > 0: // only their commits come back
			return no
		}
		return goesIf(granted(kinds.Back))
	case calls:
		return goesIf(has(kinds.Tool + "mcp__x__say"))
	case notes:
		return goesIf(auto)
	case nets:
		return goesIf(auto && r.Net != no)
	case issues, its:
		if direct { // with gh; of that no kind says enough
			if Least(r.Run, r.Write) == no || p.f.Local || p.away && act != its || p.push == no {
				return no
			}
			to, copy := p.copies[repo]
			if copy && act != its && to == no {
				return no
			}
			return goesIf(all && (!copy || act == its || !p.asks[repo]))
		}
		if command() == no { // nothing else goes there
			return no
		}
		level := p.push
		if to, copy := p.copies[repo]; act == its {
			repo = home
		} else if copy {
			level = to
		} else {
			return no // it is not of this session
		}
		if level == no {
			return no
		}
		if p.asks[repo] && act != its { // then only what was approved for good counts
			return goesIf(has(kinds.Issues+repo) || has(kinds.Comments+repo))
		}
		return goesIf(granted(kinds.Issues+repo) || granted(kinds.Comments+repo))
	case starts, itsOwn, useAll, refetch: // copiesFor, boxable and hiddenCopies in the app
		_, copy := p.copies[repo]
		return map[bool]string{true: yes, false: no}[map[string]bool{
			starts:  !p.linked || len(p.copies) > 0 && (direct || !slices.Contains(slices.Collect(maps.Values(p.open)), false)),
			itsOwn:  direct || p.none,
			useAll:  copy && p.open[repo],
			refetch: copy && p.near[repo],
		}[what]]
	case commit:
		if _, copy := p.copies[repo]; !copy || !direct && !p.commits[repo] {
			return no
		}
		return command()
	case viewing:
		if to := cmp.Or(p.copies[repo], no); to == no || direct && (p.f.Local || p.away) {
			return no
		}
		return command()
	case tool:
		if to := cmp.Or(p.copies[repo], no); to != asks {
			return to
		}
		return goesIf(auto && !p.asks[repo])
	case besides: // it is the same wherever sessions of this folder run
		if p.push == no || p.merges[repo] == no {
			return no
		}
		return goesIf(auto && r.Run == yes && r.Write == yes && p.push == yes && p.merges[repo] == yes && has(kinds.Land+repo))
	case pushing, pushes2:
		if !direct || p.away && what == pushing || p.push == no || Least(r.Run, r.Write) == no {
			return no
		}
		return goesIf(all && p.push == yes && has(kinds.Land+repo))
	case merging:
		if p.push == no || p.merges[repo] == no {
			return no
		}
		return goesIf(all && p.push == yes && p.merges[repo] == yes && has(kinds.Land+repo))
	}
	panic(act)
}

// best is the same for wherever that goes best, or only directly on the computer.
func (p *person) best(direct bool, act string, only ...string) string {
	to := p.may(true, act, only...)
	if box := wire.No; !direct {
		if box = p.may(false, act, only...); gains(to, box) {
			return box
		}
	}
	return to
}

// anywhere are the acts that are the same wherever somebody works.
var anywhere = func() []string {
	out := []string{visits, finds, calls, notes, nets}
	for _, r := range append(others, everywhere...) {
		out = append(out, besides+r, tool+r)
	}
	return out
}()

// lets gives where a lasting yes lets an act go on, also if something else does that too.
func (p *person) lets(k string, acts []string) map[string]bool {
	out := map[string]bool{}
	if !slices.Contains(p.f.Always[p.id], k) && !p.lands[k] {
		return out
	}
	repo := *p // the same in a folder that is a repository itself, where a session has all of it
	repo.whole = true
	with := []string{k}
	if k == kinds.Any || p.lands[k] { // these count where commands go on
		with = append(with, kinds.Auto)
	}
	for _, act := range acts {
		for repo, to := range p.copies {
			if act == looks {
				out["in "+repo] = p.may(false, makes) != wire.No && to != wire.No
			}
		}
		if act == its {
			continue // see below
		} else if repo, ok := strings.CutPrefix(act, issues); ok {
			// The table does not know which repository a folder is of, so it can be this one too.
			out["from the folder"] = p.works && p.may(false, makes) != wire.No && p.push != wire.No
			out["from a copy"] = p.works && p.may(false, makes) != wire.No && cmp.Or(p.copies[repo], wire.No) != wire.No
			continue
		}
		if act == visits || act == finds { // of these the table has a part for each place
			net := p.works && Least(Of(p.f, p.id).Net, wire.Yes) != wire.No
			out["by commands"] = net && p.best(false, makes) != wire.No
			out["in the sandbox"] = net && p.may(false, makes) != wire.No
		}
		for _, direct := range []bool{false, true} {
			if direct && slices.Contains(anywhere, act) {
				continue
			}
			if act == files && k == kinds.Write && !direct { // in the copy that the sandbox has
				out[act+yesNo(direct)] = p.works && p.f.Sandbox && Least(Of(p.f, p.id).Write, wire.Yes) != wire.No || p.best(true, act, with...) == wire.Yes
			} else if act == curls && Least(Of(p.f, p.id).Net, wire.Yes) == wire.No { // then that command has no kind
				out[act+yesNo(direct)] = false
			} else if k == kinds.Back || act == sends { // and these about the sandbox
				out[act+yesNo(direct)] = p.may(false, act, with...) == wire.Yes
			} else {
				whole := repo
				if act == looks { // without copies none of them stays away; with them, see below
					whole.away = false
				}
				out[act+yesNo(direct)] = whole.best(direct, act, with...) == wire.Yes
				if slices.Contains([]string{makes, release, looks, itself, curls}, act) && (direct || act != curls) {
					out[act+" in all of it"+yesNo(direct)] = p.best(direct, act, with...) == wire.Yes
				}
			}
		}
	}
	return out
}

// gainsPart reports whether somebody gets more of a thing than its level says: a command that auto
// mode asks about, files of the folder that come back, and what is done in the copy of a repository.
func gainsPart(before, after *person, what, repo string) bool {
	better := func(act string) bool {
		return gains(before.best(false, act, "nothing"), after.best(false, act, "nothing"))
	}
	could := func(p *person, act string) bool { // as far as commands may run
		return p.may(true, act) != wire.No || p.may(false, act) != wire.No
	}
	switch {
	case what == wire.Run:
		return after.may(false, release, "nothing") == wire.Yes && before.may(false, release, "nothing") != wire.Yes
	case what == wire.Write:
		return better(files) && (before.f.Direct || !after.f.Direct)
	case what == wire.Repo:
		_, had := before.copies[repo]
		_, has := after.copies[repo]
		if had && better(refetch+repo) && !gains(before.copies[repo], after.copies[repo]) && !gainsPart(before, after, wire.Push, repo) { // else that row says it
			return true
		}
		if had && !has && before.f.Direct && !before.f.Local && !before.away && before.may(true, makes) != wire.No && gains(before.may(true, issues+repo), after.may(true, issues+repo)) && before.may(true, issues+repo) == wire.No {
			return true // without a copy its own rules do not count
		}
		return has && could(after, commit+repo) && !(had && could(before, commit+repo))
	case what == wire.Push && repo != "":
		return could(after, viewing+repo) && !could(before, viewing+repo) || gains(before.best(false, tool+repo), after.best(false, tool+repo))
	}
	return false
}

// autos gives the acts that go on by auto mode from now on, and did not go on before, also if a
// lasting yes says the same.
func autos(before, after *person) (out []string, hub bool) {
	for _, act := range slices.Sorted(maps.Keys(reasons)) {
		for _, direct := range []bool{false, true} {
			if direct && (act == files || slices.Contains(anywhere, act)) {
				continue
			} else if strings.HasPrefix(act, commit) || strings.HasPrefix(act, viewing) || strings.HasPrefix(act, tool) {
				continue // the rows of that repository are about these
			}
			was, is := before.best(direct, act, kinds.Auto), after.best(direct, act, kinds.Auto)
			if gains(was, is) && is == wire.Yes && (after.best(direct, act, "nothing") != wire.Yes || act == files && GoesOn(after.f, after.id)) {
				out, hub = append(out, act), hub || strings.HasPrefix(act, issues) && !direct
			}
		}
	}
	return out, hub
}

// reasons has all acts but pushing to the main branch, with the rows that can say why one goes
// better than before.
var reasons = func() map[string][]string {
	run := []string{wire.Who, wire.Direct, wire.Write, wire.Run, wire.Auto}
	hub := append([]string{wire.Local, wire.Push, wire.Repo, Hub}, run...)
	out := map[string][]string{makes: run, looks: hub, itself: hub, its: hub, clears: run, curls: append([]string{wire.Net}, run...), sends: append([]string{wire.Net}, run...),
		visits: {wire.Who, wire.Direct, wire.Net}, finds: {wire.Who, wire.Direct, wire.Net}, files: {wire.Who, wire.Direct, wire.Write, wire.Auto}, calls: {wire.Who, wire.Direct}, notes: {wire.Who, wire.Direct, wire.Auto}, nets: {wire.Who, wire.Direct, wire.Net, wire.Auto},
	}
	out[release] = run
	out[starts], out[itsOwn] = []string{wire.Who, wire.Direct, Begin}, []string{wire.Who, wire.Direct, Begin, Boxed}
	for _, r := range everywhere {
		out[issues+r], out[viewing+r], out[commit+r], out[tool+r] = hub, hub, hub, hub
		out[useAll+r], out[refetch+r] = []string{wire.Who, wire.Direct, wire.Repo, Whole + " " + r}, []string{wire.Who, wire.Direct, wire.Repo}
	}
	for _, r := range append(others, everywhere...) {
		out[besides+r] = append([]string{wire.Local, wire.Push, Merge + " " + r, Merge + " " + path.Base(r), Merge + " me/" + path.Base(r), wire.Always + " " + kinds.Land + r}, run...)
		out[merging+r] = out[besides+r]
	}
	for k, acts := range lasting {
		for _, act := range acts {
			out[act] = append(slices.Clone(out[act]), wire.Always+" "+k)
		}
	}
	return out
}()

// does is what an account can do in a folder with a model: written without what does nothing
// there. A yes for a wall is that it is off.
func does(list []wire.Folder, path, id, model string, own bool, p *person) map[string]string {
	f, out := p.f, written(list, path, id, model, own)
	out[wire.Direct], out[wire.VPN] = yesNo(f.Direct), yesNo(f.NoVPN && f.Sandbox)
	out[wire.Run], out[wire.Push] = p.best(false, makes, kinds.Auto), p.push // that kind of command, without a yes of its own
	if !f.Direct {
		out[wire.Desk] = wire.No
	}
	out[wire.Auto] = yesNo(GoesOn(f, id))
	out[Begin], out[Boxed] = p.best(false, starts), p.may(false, starts)
	for r := range p.copies {
		out[Whole+" "+r] = p.best(false, useAll+r)
	}
	for _, all := range []map[string][]string{lasting, landings} {
		for k, acts := range all {
			lets := p.lets(k, acts)
			out[wire.Always+" "+k] = yesNo(slices.ContainsFunc(acts, func(act string) bool { return lets[act+wire.No] || lets["from the folder"] }))
		}
	}
	if out[wire.Who] == wire.No {
		for thing := range out {
			out[thing] = wire.No
		}
	}
	return out
}

// meanwhile changes something after a person saw the table, at the new place, in the folder
// itself or around it, and says where somebody can then do more than they would have, and Unseen
// does not notice it.
func meanwhile(r *rand.Rand, list, now []wire.Folder, table Table, from, to string, keep bool, s Setting, seen map[string]int) string {
	if _, again, err := Move(list, from, to, keep, s); err != nil || Unseen(table, table) || Unseen(table, again) {
		return "the same table was not seen"
	}
	list = Clone(list)
	place := &list[r.IntN(len(list))]
	some := func(from ...string) string { return from[r.IntN(len(from))] }
	for range 1 + r.IntN(2) {
		id := some("a", "b", "c", "own")
		switch r.IntN(9) {
		case 7:
			place.Always[""] = append(place.Always[""], some(kinds.Land+"me/shop", kinds.Land+"me/a"))
		case 6:
			if place.Models[id] == nil {
				place.Models[id] = map[string]string{}
			}
			if m := some("m", "n"); place.Models[id][m] == "" {
				place.Models[id][m] = some(wire.Yes, wire.No)
			} else {
				delete(place.Models[id], m)
			}
		case 0:
			place.Sandbox, place.Direct = true, !place.Direct
			markPlace(place)
		case 1:
			if place.Local {
				place.Local, place.LocalAround = false, false
			} else {
				shutIn(list, place.Path)
			}
		case 2:
			if place.NoVPN = !place.NoVPN; Marked(place, "", wire.Others) {
				unmark(place, "", wire.Others)
			}
		case 3:
			place.Always[id] = append(place.Always[id], some(slices.Sorted(maps.Keys(lasting))...))
		default:
			what := some(marks...)
			set(place, id, what, some(wire.Yes, wire.Asks, wire.No))
			mark(place, id, what)
		}
	}
	list = Fill(list, s)
	then, fresh, err := Move(list, from, to, keep, s)
	if err != nil {
		return err.Error()
	}
	later := s
	later.Accounts = maps.Clone(s.Accounts)
	later.Accounts["y"], later.Accounts["z"] = true, false
	if Unseen(table, fresh) {
		if seen["the new place changed, and it was not shown"]++; slices.Equal(said(table.Rows), said(fresh.Rows)) {
			seen["something else was approved, and no row says it"]++
		}
		return ""
	}
	list, now, then = Fill(list, later), Fill(now, later), Fill(then, later)
	for _, p := range at(list, from) {
		q := Rebase(from, to, p)
		if Around(now, q).Local && !Around(then, q).Local {
			return q + " opens in the meantime, and nothing notices it"
		}
		for id, own := range later.Accounts {
			for _, model := range named(id) {
				x, y := meets(now, q, id, model, own, s.Mode), meets(then, q, id, model, own, s.Mode)
				shown, is := does(now, q, id, model, own, x), does(then, q, id, model, own, y)
				for thing, l := range is {
					if gains(cmp.Or(shown[thing], wire.No), l) {
						return fmt.Sprintf("%s: %s with %q, %s: %s, and the person saw %s; now it says\n%s", q, id, model, thing, l, shown[thing], strings.Join(said(fresh.Rows), "\n"))
					}
				}
				for act := range reasons {
					for _, direct := range []bool{false, true} {
						if a, b := x.best(direct, act), y.best(direct, act); gains(a, b) {
							return fmt.Sprintf("%s: %s with %q can %s: %s, and the person saw %s; now it says\n%s", q, id, model, act, b, a, strings.Join(said(fresh.Rows), "\n"))
						}
					}
				}
				for _, all := range []map[string][]string{lasting, landings} {
					for k, acts := range all {
						could := x.lets(k, acts)
						for act, yes := range y.lets(k, acts) {
							if yes && !could[act] {
								return fmt.Sprintf("%s: %s with %q can %s by %s, and the person did not see that", q, id, model, act, k)
							}
						}
					}
				}
			}
		}
	}
	if !slices.Equal(said(table.Rows), said(fresh.Rows)) {
		seen["the new place changed, and nobody gets more"]++
	}
	return ""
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
			if repo, all := strings.CutPrefix(thing, Whole+" "); all || thing == Boxed {
				if what, about = Boxed, ""; all {
					what, about = Whole, repo
				}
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
			if found < 0 && (what == wire.Direct || what == wire.VPN || strings.HasPrefix(about, kinds.Land)) { // it can be about the folder
				return row(what, func(r Row) bool { return r.Account == "" && !r.Later && r.Allow == about })
			}
			return found
		}
		closes, others := row(wire.Local, nil), row(wire.Others, nil)
		if linkable := shut && !Held(Outer(now, q)); (closes >= 0) != (before.Local != shut || linkable) || closes >= 0 && (rows[closes].Linkable != linkable || rows[closes].More != opened) {
			return fmt.Sprintf("%s: closed: %v, it was %v, and the table does not say that", q, shut, before.Local)
		} else if opened {
			real[closes] = true
			seen["a folder opens"]++
		}
		some, sends := false, map[string]bool{}
		for id, own := range later.Accounts {
			comes := id == "y" || id == "z"
			for _, model := range named(id) {
				was, is, says := written(list, p, id, model, own), written(now, q, id, model, own), written(now, place, id, model, own)
				then, there := meets(list, p, id, model, own, s.Mode), meets(now, q, id, model, own, s.Mode)
				had, has := does(list, p, id, model, own, then), does(now, q, id, model, own, there)
				some = some || has[wire.Who] != wire.No
				things := maps.Clone(had)
				maps.Copy(things, has)
				gone := has[wire.Who] == wire.No && model != "later" // then the table has no rights of it
				if problem := begun(then, there, comes || model == "later", func(thing string) *Row {
					if i := find(id, model, thing); i >= 0 {
						real[i] = real[i] || rows[i].More
						return &rows[i]
					}
					return nil
				}, seen); problem != "" {
					return fmt.Sprintf("%s: %s with %q, %s", q, id, model, problem)
				}
				for thing := range things {
					if thing == Begin || thing == Boxed || strings.HasPrefix(thing, Whole) {
						continue // see begun
					}
					what, about, _ := strings.Cut(thing, " ")
					perModel := what == wire.Who || what == Reads || what == wire.Repo || what == wire.Push && about != ""
					land, wall := strings.HasPrefix(about, kinds.Land), what == wire.Direct || what == wire.VPN
					a, b := cmp.Or(was[thing], wire.No), cmp.Or(is[thing], wire.No)
					x, y := cmp.Or(had[thing], wire.No), cmp.Or(has[thing], wire.No)
					who := fmt.Sprintf("%s: %s with %q, %s: %s, and it was %s", q, id, model, thing, b, a)
					i := find(id, model, thing)
					if comes && what == wire.Who {
						i = others
					}
					// Who gets more, by what each can do.
					gets, more := gains(x, y), i >= 0 && rows[i].More
					if acts := slices.Concat(lasting[about], landings[about]); what == wire.Always && len(acts) > 0 {
						// A lasting yes that lets something go on where it did not until now.
						could := then.lets(about, acts)
						gets = false
						for act, yes := range there.lets(about, acts) {
							gets = gets || yes && !could[act]
						}
						sends[about] = sends[about] || land && gets
					} else if what == wire.Auto {
						acts, hub := autos(then, there)
						who += fmt.Sprintf(" (from now on %q)", acts)
						if gets = len(acts) > 0; i >= 0 && !gone && hub != (len(rows[i].Covers) > 0) || i < 0 && hub {
							return fmt.Sprintf("%s: auto mode lets %v go on from now on, and the table says %q", who, acts, said(rows))
						} else if hub {
							seen["covers yes"]++
						}
					}
					gets = gets || !gone && gainsPart(then, there, what, about)
					switch {
					case gets && more:
						real[i] = true
						seen["somebody gets more"]++
						if comes {
							seen["a later account gets more"]++
						}
						if land && rows[i].Account != "" {
							seen["merging from now on"]++
						}
					case gets:
						return who + ", it can do " + y + " after " + x + ", and no row says more"
					case more && !gone && !(comes && what == wire.Who) && rows[i].Account+yesNo(rows[i].Later) != wire.No: // that one is about the folder, see below
						return who + ", it can do " + y + " after " + x + ", and the table says more"
					}
					if comes && what == wire.Who || land || wall || gone && !perModel {
						continue
					}
					// What each row says.
					if perModel {
						if i >= 0 && (rows[i].To != b && !(what == wire.Push && b == wire.No) || rows[i].Was != a) || i < 0 && a != b && !(what == wire.Push && is[wire.Repo+" "+about] == wire.No) {
							return who + ", and the table says something else"
						}
					} else {
						if more {
							a = x
						}
						if i >= 0 && (rows[i].To != b || rows[i].Was != a) || i < 0 && a != b {
							return who + ", and the table says something else"
						}
						if i >= 0 && rows[i].Sleeps != gains(y, b) {
							return who + ", and it can do " + y + ": the table does not say that right"
						}
					}
					if thing == Reads && is[wire.Who] != was[wire.Who] && b == wire.Yes && is[wire.Who] != wire.Yes && i < 0 {
						return who + ", and only the level says something"
					}
					// Where the folder goes on with more than the new place gives.
					if keep || perModel && what != wire.Who {
						continue
					}
					at := cmp.Or(says[thing], wire.No)
					if what == wire.Always && kinds.ByAuto(about) && GoesOn(around, id) {
						at = wire.Yes
					}
					want := ""
					if gains(at, b) && y != wire.No {
						want = at
					}
					if i < 0 && want != "" || i >= 0 && rows[i].Place != want {
						return who + ", the new place says " + at + ", and the table does not"
					}
				}
				// Whatever lets an act go better than before, a row says more of one of its reasons.
				for act, why := range reasons {
					for _, direct := range []bool{false, true} {
						a, b := then.best(direct, act), there.best(direct, act)
						if !gains(a, b) {
							continue
						}
						for _, thing := range why { // of these two the acts say whether somebody gets more
							if i := find(id, model, thing); i >= 0 && (thing == Hub || strings.HasPrefix(thing, Merge)) && rows[i].More {
								real[i] = true
								seen[rows[i].What+" from now on"]++
							}
						}
						if seen["an act goes better"]++; !slices.ContainsFunc(why, func(thing string) bool {
							is := []int{find(id, model, thing)}
							if thing == wire.Local {
								is = []int{closes}
							} else if thing == wire.Who && comes {
								is = []int{others}
							} else if thing == wire.Repo {
								is = nil
								for _, r := range everywhere {
									is = append(is, find(id, model, wire.Repo+" "+r), find(id, model, wire.Push+" "+r))
								}
							}
							return slices.ContainsFunc(is, func(i int) bool { return i >= 0 && rows[i].More })
						}) {
							return fmt.Sprintf("%s: %s with %q can %s, only directly: %v: %s, and it was %s; no row says why", q, id, model, act, direct, b, a)
						}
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
			i := row(what, func(r Row) bool { return r.Account == "" && !r.Later })
			had, has := was[what], is[what]
			if what == wire.VPN { // that is about the sandbox
				had, has = had && before.Sandbox, has && after.Sandbox
			}
			more := some && has && !had
			if on := !keep && is[what] && !there[what]; (i >= 0) != (was[what] != is[what] || on || more) || i >= 0 && (rows[i].More != more || rows[i].Sleeps != (is[what] && !(some && has)) || (rows[i].Place != "") != on) {
				return fmt.Sprintf("%s: %s is open: %v, it was %v, at the new place %v, and the table does not say that", q, what, is[what], was[what], there[what])
			} else if more {
				real[i] = true
			}
		}
		for i, r := range rows {
			if r.Folder != q {
				continue
			}
			land := strings.HasPrefix(r.Allow, kinds.Land) && r.Account == "" && !r.Later
			switch {
			case land && (r.More != sends[r.Allow] || r.Sleeps == r.More || !opened):
				return fmt.Sprintf("%s: somebody pushes there: %v, and the table says %q", q, sends, said(rows)[i])
			case r.More && !real[i] && !land:
				return "nobody gets anything by " + said(rows)[i]
			case !r.More && gains(r.Was, r.To) && slices.Contains(append(marks[1:], wire.Always), r.What):
				if seen["nobody gets it"]++; !r.Sleeps {
					return "it does not say that this does nothing yet: " + said(rows)[i]
				}
			}
		}
		if opened && slices.ContainsFunc(now, func(f wire.Folder) bool { return len(f.Always[""]) > 0 }) && row(wire.Always, func(r Row) bool { return strings.HasPrefix(r.Allow, kinds.Land) }) < 0 {
			return q + ": it does not say that merging was approved"
		}
	}
	return ""
}

// begun says what is wrong with the rows about how a session begins, and about what it has of a copy.
func begun(before, after *person, always bool, find func(thing string) *Row, seen map[string]int) string {
	if !after.works && !always { // then the table has no rights of it
		return ""
	}
	type news struct {
		had, has string
		more     bool
	}
	is := func(act string, at func(p *person, act string) string) news {
		x := news{had: at(before, act), has: at(after, act)}
		x.more = gains(x.had, x.has)
		return x
	}
	anywhere := func(p *person, act string) string { return p.best(false, act) }
	boxed := func(p *person, act string) string { return p.may(false, act) }
	who := gains(Reach(before.f, before.id, before.model), Reach(after.f, after.id, after.model))
	check := func(thing string, x news, says bool) string {
		switch r := find(thing); {
		case r == nil && says && (x.more || x.had != x.has):
			return fmt.Sprintf("%s: %s, and it was %s, more %v; no row says it", thing, x.has, x.had, x.more)
		case r != nil && always && (before.id == "y" || before.id == "z"): // of these two only one can be in the row
			if x.more && !r.More {
				return thing + ": more, and the table does not say that"
			}
		case r != nil && (r.Was != x.had || r.To != x.has || r.More != x.more || (r.Text == "") != (r.Was == r.To && !r.More)):
			return fmt.Sprintf("%s: %s, and it was %s, more %v; the table says %q", thing, x.has, x.had, x.more, said([]Row{*r}))
		case r != nil:
			seen[thing[:len(Begin)-1]+": more "+yesNo(r.More)]++
		}
		return ""
	}
	both := before.works && after.works
	first, box := is(starts, anywhere), is(starts, boxed)
	if own := is(itsOwn, anywhere); own.more && !who && (before.f.Direct || !after.f.Direct) {
		first.more = true
	}
	if own := is(itsOwn, boxed); own.more && !who {
		box.more = true
	}
	if problem := check(Begin, first, both); problem != "" {
		return problem
	}
	if before.f.Sandbox && after.f.Sandbox {
		if problem := check(Boxed, box, both && box != first); problem != "" {
			return problem
		}
	}
	for _, r := range everywhere {
		_, had := before.copies[r]
		_, has := after.copies[r]
		if problem := check(Whole+" "+r, is(useAll+r, anywhere), had && has); problem != "" {
			return problem
		}
	}
	return ""
}

// named gives the models to look at: one without a name, those that these lists name, and one
// that comes later. An account that comes later has no names.
func named(id string) []string {
	if id == "y" || id == "z" {
		return []string{"", "later"}
	}
	return []string{"", "m", "n", "later"}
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
		if r.Folder == "" || r.Was == r.To && !r.More && r.Place == "" && !r.Linkable && r.What != Reads && !(alone && (r.Model != "" || r.Unknown)) {
			return "an empty row: " + said(rows)[i]
		}
	}
	return ""
}

// Following there and back is the same as before, where nothing closed or opened: that asks
// a person again.
func TestThereAndBack(t *testing.T) {
	for part := range uint64(4) { // side by side, so that it is quick
		t.Run(fmt.Sprint(part), func(t *testing.T) {
			t.Parallel()
			thereAndBack(t, 15+part*100, 375)
		})
	}
}

func thereAndBack(t *testing.T, stream uint64, lists int) {
	r := rand.New(rand.NewPCG(seed, stream))
	for i := range lists {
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
			t.Fatalf("seed %d, stream %d, list %d, %v, %s:\n%s\nback\n%s", seed, stream, i, way, s.Mode, shown(list), shown(back))
		}
		// With keep the rules are its own from then on, and give the same.
		there, _ = goes(t, list, way[0], way[1], true, s)
		back, _ = goes(t, there, way[1], way[0], true, s)
		for _, p := range at(list, way[0]) {
			if a, b := counted(list, p, s), counted(back, p, s); a != b {
				t.Fatalf("seed %d, stream %d, list %d, %v, %s, kept: %s\n%s\nback\n%s", seed, stream, i, way, s.Mode, p, a, b)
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
		_, table, err := Move(list, "/w/old/in", "/w/new/in", false, s)
		if err != nil {
			t.Fatal(err)
		}
		_, kept, err := Move(list, "/w/old/in", "/w/new/in", true, s)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range kept.Rows {
			if x.Repo == "" && x.What != wire.Local && x.What != Reads {
				t.Errorf("keep changes %q", said([]Row{x}))
			}
		}
		return table.Rows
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
		if name == "Desk" { // there is only the sandbox
			if !slices.Equal(said(rows), []string{"/w/new/in a desk no ask sleeps"}) {
				t.Errorf("the desktop: %q", said(rows))
			}
			continue
		}
		if name == "Use" || name == "Write" { // other rights begin to count by these
			rows = rows[:min(1, len(rows))]
		}
		if len(rows) != 1 || rows[0].Account != "a" || rows[0].Was != wire.No || rows[0].To != wire.Asks || !rows[0].More {
			t.Errorf("wire.Rule.%s is something else at the new place, and the table says %q: add it to Move", name, said(rows))
		}
	}
}
