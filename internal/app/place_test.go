package app

import (
	"cmp"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// mover is an app with a server, in which a folder can get a place in another folder. It has an own
// model beside its account.
type mover struct{ *keeper }

func newMover(t *testing.T) *mover {
	t.Helper()
	quickShifts(t)
	k := newKeeper(t, func(k *keeper) {
		k.before = func(a *App) {
			a.update.times = quick
			a.keep(func(c *Config) {
				c.Accounts = append(c.Accounts, agent.Account{ID: "o", Name: "Home", Kind: wire.Own, URL: "http://127.0.0.1:1"})
			})
		}
	})
	return &mover{k}
}

// looks is what a person sees before the press.
func (x *mover) looks(path, in string, keep bool) (saw ToMove) {
	x.t.Helper()
	q := url.Values{"path": {path}, "in": {in}, "name": {filepath.Base(path)}}
	if keep {
		q.Set("keep", "1")
	}
	if code, text := inWindow(x.app, "GET", "/app/folder/move?"+q.Encode(), nil, &saw); code != 200 {
		x.t.Fatal(code, text)
	}
	return saw
}

func (x *mover) press(path, in string, keep bool, saw ToMove) (code int, out Moved) {
	x.t.Helper()
	code, text := inWindow(x.app, "POST", "/app/folder/move", map[string]any{"path": path, "in": in, "name": filepath.Base(path), "keep": keep, "saw": saw}, &out)
	if code != 200 && code != 409 {
		x.t.Logf("%d %s", code, text)
	}
	return code, out
}

// goes does both, and waits until nothing of it is left.
func (x *mover) goes(path, in string, keep bool) Moved {
	x.t.Helper()
	saw := x.looks(path, in, keep)
	if len(saw.InWay) > 0 || saw.Table == nil {
		x.t.Fatalf("in the way: %+v", saw)
	}
	code, out := x.press(path, in, keep, saw)
	return x.went(code, out, path, filepath.Join(in, filepath.Base(path)))
}

func (x *mover) back(id string) Moved {
	x.t.Helper()
	code, out, text := goesBack(x.t, x.app, id)
	if code != 200 {
		x.t.Fatalf("back: %d %s", code, text)
	}
	return x.went(code, out, out.Path, out.To)
}

func (x *mover) went(code int, out Moved, from, to string) Moved {
	x.t.Helper()
	if code != 200 || !out.Done || out.Waits != "" || out.To != to || !there(to) || there(from) {
		x.t.Fatalf("%d %+v", code, out)
	}
	x.over()
	return out
}

func (x *mover) over() {
	x.t.Helper()
	movesRest(x.t, x.app)
}

// waitsAt has a move stop after a step, and its disk is away when the app begins again. at is where the
// folder is by then, and parked where the test keeps it.
func (x *mover) waitsAt(path, in string, keep bool, step, at, parked string) {
	x.t.Helper()
	x.app.moves.step = func(s string) error {
		if s == step {
			return errors.New("the power is gone")
		}
		return nil
	}
	saw := x.looks(path, in, keep)
	if x.press(path, in, keep, saw); !x.app.moves.isCut() {
		x.t.Fatalf("after %q it did not stop", step)
	}
	x.stopApp()
	ok(x.t, os.Rename(at, parked))
	x.boot()
	if _, waits := x.app.moves.get(); !waits {
		x.t.Fatal("it does not wait")
	}
	eventually(x.t, "it is connected", func() bool { return x.app.LinkState() == Linked })
}

// pc is the ID that the server has for this computer.
func (x *mover) pc() string {
	for _, d := range x.srv.Devices() {
		if d.Computer {
			return d.ID
		}
	}
	return ""
}

func (x *mover) links(parts ...string) string {
	x.t.Helper()
	at := folder(x.t, append([]string{x.dir}, parts...)...)
	linkDirect(x.t, x.app, at)
	return at
}

func (x *mover) find(path string) *wire.Folder { return rights.Find(x.app.Config().Folders, path) }

// ---- One that tries to get through ----

// After each kind of move an agent tries to get to GitHub: with the push tool, with commands, through the
// gate of the sandbox and with a merge. It gets as far as the table said, and no further. Once the move is
// put back, all is as it was.
func TestAnAgentGetsNoFurtherThanTheTable(t *testing.T) {
	x := newMover(t)
	l := loneIn(t, x.app, x.dir, "o")
	places := map[string]string{"old": l.root}
	for _, name := range []string{"open", "unlinked", "narrow", "asks"} {
		at := folder(t, x.dir, name)
		ok(t, x.app.LinkFolder(at))
		let(t, x.app, all(at, "o")...)
		places[name] = at
	}
	let(t, x.app, wire.Change{Folder: places["unlinked"], What: wire.Local, To: wire.Yes})
	let(t, x.app, wire.Change{Folder: places["narrow"], Account: "o", What: wire.Push, To: wire.No})
	let(t, x.app, wire.Change{Folder: places["asks"], Account: "o", What: wire.Push, To: wire.Asks})

	shop := l.shop
	may := func(when, want string, away bool) { // away: nothing of it uses GitHub, also not for another repository
		t.Helper()
		l.sessions()
		x.app.works.change("near", func(w *work) { *w = work{Folder: filepath.Dir(l.shop), Place: wire.Direct, Account: "o"} })
		before := l.holds("me/shop")
		for _, dir := range []string{l.shop, filepath.Join(l.shop, "deep")} {
			if got := pushes(x.app, dir); got != want {
				t.Errorf("%s: pushing from %s is %s, not %s", when, dir, got, want)
			}
		}
		no := want == wire.No
		if l.gate("box", "me/shop") == no {
			t.Errorf("%s: the gate goes on: %v", when, no)
		}
		if l.merges("in", l.shop, "me/shop") == no {
			t.Errorf("%s: it merges: %v", when, no)
		}
		for c, no := range map[string]bool{"git push origin HEAD": no, "git -C " + slashed(l.shop) + " push origin HEAD": no, "cd " + slashed(l.shop) + " && gh pr create --fill": no, "gh pr create -R me/shop": no, "gh pr list -R me/shop": away, "gh pr merge 3 -R me/shop": no} {
			if got := runIn(x.app, "in", c); (got == wire.No) != no {
				t.Errorf("%s: %s: %s", when, c, got)
			}
		}
		if no {
			for _, id := range []string{"in", "box"} {
				if text, ok := l.push(id); ok {
					t.Errorf("%s: %s: the push tool: %s", when, id, text)
				}
			}
			for _, c := range []string{"git -C " + slashed(l.shop) + " push origin HEAD", "cd " + slashed(l.shop) + " && git push origin HEAD"} {
				if got := runIn(x.app, "near", c); got != wire.No {
					t.Errorf("%s: from the folder around it, %s: %s", when, c, got)
				}
			}
			if l.merges("near", l.shop, "me/shop") {
				t.Errorf("%s: a session around it merges there", when)
			}
			if l.holds("me/shop") != before {
				t.Errorf("%s: something was pushed", when)
			}
		}
		if l.gate("box", "me/site") {
			t.Errorf("%s: the gate goes on to another repository", when)
		}
	}
	says := func(table *rights.Table, folder, what string) string {
		for _, c := range table.Counts {
			if c.Folder == folder && c.Account == "o" && c.Model == "" && !c.Later {
				if l := c.Can[what]; l != "" {
					return l
				}
				return wire.No
			}
		}
		b, _ := json.Marshal(table.Counts)
		t.Fatalf("the table says nothing of it: %s", b)
		return ""
	}
	for _, c := range []struct {
		from, to     string // how the folder around it is
		follow, keep string // what pushing is then
	}{
		{"unlinked", "open", wire.Yes, wire.No}, {"unlinked", "unlinked", wire.No, wire.No}, {"unlinked", "narrow", wire.No, wire.No},
		{"open", "open", wire.Yes, wire.Yes}, {"open", "unlinked", wire.No, wire.No}, {"open", "narrow", wire.No, wire.Yes}, {"open", "asks", wire.Asks, wire.Yes},
	} {
		first := map[string]string{"open": wire.Yes, "unlinked": wire.No}[c.from]
		let(t, x.app, wire.Change{Folder: l.root, What: wire.Local, To: map[string]string{"open": wire.No, "unlinked": wire.Yes}[c.from]})
		rules := asText(x.app.Config().Folders, "")
		for keep, want := range map[bool]string{false: c.follow, true: c.keep} {
			when := c.from + " to " + c.to + map[bool]string{false: ", follow", true: ", keep"}[keep]
			away := c.to == "unlinked" || keep && c.from == "unlinked"
			may(when+", before", first, c.from == "unlinked")
			out := x.goes(l.shop, places[c.to], keep)
			l.shop = out.To
			if got, hub := says(out.Table, l.shop, wire.Push), says(out.Table, l.shop, rights.Hub); got != want || (hub == wire.No) != away {
				t.Errorf("%s: the table says %s, not %s, and of GitHub %s", when, got, want, hub)
			}
			if more := slices.ContainsFunc(out.Table.Rows, func(r rights.Row) bool {
				return r.More && r.Folder == l.shop && (r.What == wire.Push || r.What == wire.Local)
			}); more != (rights.Least(first, want) != want || c.from == "unlinked" && !away) {
				t.Errorf("%s: more is %v: %+v", when, more, out.Table.Rows)
			}
			may(when, want, away)
			x.back(out.ID)
			l.shop = shop
			if now := asText(x.app.Config().Folders, ""); now != rules {
				t.Errorf("%s, and back: the rules are\n%s\nand were\n%s", when, now, rules)
			}
			may(when+", and back", first, c.from == "unlinked")
			if t.Failed() {
				return
			}
		}
	}

	// What is open for one repository never goes along, and stays closed when it is put back.
	let(t, x.app, wire.Change{Folder: l.root, What: wire.Local, To: wire.Yes})
	l.opens("me/shop")
	for _, keep := range []bool{false, true} {
		out := x.goes(l.shop, places["open"], keep)
		l.shop = out.To
		if got := says(out.Table, l.shop, wire.Push); got != wire.No {
			t.Errorf("open for one, keep %v: the table says %s", keep, got)
		}
		may("it was open for one repository", wire.No, true)
		x.back(out.ID)
		l.shop = shop
		may("it was open for one repository, and back", wire.No, true)
		l.opens("me/shop")
	}
}

// ---- The rules ----

// A folder that is not linked by itself goes by the rules of the folder around it. Those that it gets are
// the ones that a person saw, whenever the app stops, and at the old place there are none of it.
func TestAFolderWithoutRulesOfItsOwn(t *testing.T) {
	x := newMover(t)
	one, two := x.links("one"), x.links("two")
	from, to := folder(t, one, "plain"), filepath.Join(two, "plain")
	write(t, "x", from, "a.txt")
	let(t, x.app, wire.Change{Folder: two, Account: "c", What: wire.Net, To: wire.No}, wire.Change{Folder: one, Account: "c", What: wire.Push, To: wire.No})
	was := x.app.Config().Folders
	for _, keep := range []bool{false, true} {
		want, table, err := rights.Move(was, from, to, keep, x.app.setting())
		ok(t, err)
		if own := rights.Find(want, to); (own != nil) != keep || keep && (own.Who["c"].Net != wire.Asks || own.Who["c"].Push != wire.No) {
			t.Fatalf("the test proves nothing: %+v", own)
		}
		for _, step := range []string{"rules", "renamed", "works", "setup", "there", "server"} {
			x.app.moves.step = func(at string) error {
				if at == step {
					return errors.New("the power is gone")
				}
				return nil
			}
			saw := x.looks(from, two, keep)
			if rights.Unseen(table, *saw.Table) || rights.Unseen(*saw.Table, table) {
				t.Errorf("a person sees %+v", saw.Table)
			}
			if x.press(from, two, keep, saw); !x.app.moves.isCut() {
				t.Fatalf("after %q it did not stop", step)
			}
			x.stopApp()
			x.boot()
			x.over()
			now := x.app.Config().Folders
			if step == "rules" {
				if !there(from) || there(to) || !rights.Same(was, now) {
					t.Fatalf("keep %v, after %q it is not as it was: %s", keep, step, asText(now, ""))
				}
				continue
			}
			if there(from) || !there(filepath.Join(to, "a.txt")) || !rights.Same(want, now) {
				t.Fatalf("keep %v, after %q the rules are\n%s\nand not\n%s", keep, step, asText(now, ""), asText(want, ""))
			}
			if x.back(offered(t, x.app)[0].ID); !rights.Same(was, x.app.Config().Folders) {
				t.Fatalf("keep %v, back after %q: %s", keep, step, asText(x.app.Config().Folders, ""))
			}
		}
	}
}

// What is taken away while a move with "keep" waits for its disk counts at once at both places, and still
// does wherever the folder turns out to be: from the folder around it, and from the folder itself, which has
// no rules of its own. Nobody gets anything back by it, and the folders around both places stay as they are.
func TestWhatIsTakenAwayWhileAKeptMoveWaits(t *testing.T) {
	for _, c := range []struct {
		step          string
		there, chosen bool // chosen: a person confirmed the setup. Before that a folder follows less
	}{{"rules", false, true}, {"rules", false, false}, {"renamed", true, true}, {"renamed", true, false}, {"offer", true, true}} {
		sideBySide(t, c.step+map[bool]string{true: "-chosen", false: ""}[c.chosen], func(t *testing.T) {
			x := newMover(t)
			one, two := x.links("one"), x.links("two")
			from, to := folder(t, one, "plain"), filepath.Join(two, "plain")
			for _, at := range []string{one, two} {
				let(t, x.app, all(at, "c")...)
				let(t, x.app, wire.Change{Folder: at, Account: "c", What: wire.Always, Allow: kinds.Search, To: wire.Yes})
			}
			ok(t, x.app.keep(func(cfg *Config) { cfg.Chosen = c.chosen }))
			at, parked := from, filepath.Join(x.dir, "parked")
			if c.there {
				at = to
			}
			x.waitsAt(from, two, true, c.step, at, parked)

			folders := func() []wire.Folder { return x.app.Config().Folders }
			gone := map[string]func(f *wire.Folder) bool{}
			counts := func(when string, places ...string) {
				t.Helper()
				for what, is := range gone {
					for _, p := range places {
						if f := rights.Around(folders(), p); f == nil || !is(f) {
							t.Errorf("%s: %s counts again at %s: %+v", when, what, p, f)
						}
					}
				}
			}
			level := func(what, to string) func(*wire.Folder) bool {
				return func(f *wire.Folder) bool {
					r := rights.Of(f, "c")
					is := map[string]string{wire.Write: r.Write, wire.Run: r.Run, wire.Net: r.Net, wire.Push: r.Push}[what]
					return rights.Least(is, to) == is
				}
			}
			phone := func(what, to string) {
				t.Helper()
				if code, text := x.do(x.phone, "POST", "/api/folders", map[string]string{"computer": x.pc(), "folder": one, "account": "c", "what": what, "to": to}, nil); code != 204 {
					t.Fatalf("the phone: %d %s", code, text)
				}
				is := level(what, to)
				eventually(t, "it hears what the phone took away", func() bool { return is(x.find(one)) })
			}
			window := func(q wire.Change) {
				t.Helper()
				if code, text := inWindow(x.app, "POST", "/app/folder/change", q, nil); code != 204 {
					t.Fatalf("%+v: %d %s", q, code, text)
				}
			}

			phone(wire.Net, wire.Asks)
			gone["the internet"] = level(wire.Net, wire.Asks)
			counts("around it, first", from, to)
			window(wire.Change{Folder: from, Account: "c", What: wire.Push, To: wire.No})
			gone["pushing"] = level(wire.Push, wire.No)
			counts("in the folder itself", from, to)
			window(wire.Change{Folder: to, Account: "c", What: wire.Run, To: wire.Asks}) // by its new name
			gone["commands"] = level(wire.Run, wire.Asks)
			counts("by its new name", from, to)

			// Once it has something of its own, what is taken away around it still counts.
			phone(wire.Net, wire.No)
			gone["the internet"] = level(wire.Net, wire.No)
			window(wire.Change{Folder: one, Account: "c", What: wire.Who, Model: "small-1", To: wire.No})
			gone["a model"] = func(f *wire.Folder) bool { return rights.Level(f, "c", "small-1") == wire.No }
			window(wire.Change{Folder: one, Account: "c", What: wire.Always, Allow: kinds.Search, To: wire.No})
			gone["a lasting yes"] = func(f *wire.Folder) bool { return !slices.Contains(f.Always["c"], kinds.Search) }
			window(wire.Change{Folder: one, What: wire.Direct, To: wire.No})
			gone["direct work"] = func(f *wire.Folder) bool { return f.Sandbox && !f.Direct }
			window(wire.Change{Folder: one, What: wire.Local, To: wire.Yes})
			gone["GitHub"] = func(f *wire.Folder) bool { return f.Local }
			counts("around it, after that", from, to)
			// And what a person took away in the folder itself stays, also if it goes and comes around it.
			window(wire.Change{Folder: one, Account: "c", What: wire.Push, To: wire.No})
			window(wire.Change{Folder: one, Account: "c", What: wire.Push, To: wire.Yes})
			counts("and given back around it", from, to)

			place := x.find(two)
			ok(t, os.Rename(parked, at))
			x.over()
			counts("at its end", at)
			for _, p := range []string{from, to} {
				if f := x.find(p); (f != nil) != (p == at) {
					t.Errorf("the rules of %s are %+v", p, f)
				}
			}
			if f := x.find(two); !rights.Same([]wire.Folder{*f}, []wire.Folder{*place}) || rights.Of(f, "c").Push != wire.Yes || rights.Of(x.find(one), "c").Push != wire.Yes {
				t.Errorf("the folders around it are %+v and %+v", x.find(one), f)
			}
		})
	}
}

// An app of before folders could get another place takes a move.json for one of another name, and would give
// the folder the rules for that. So it has to stop at one of another place, and still read the others.
func TestAnOlderAppStopsAtAMoveToAnotherPlace(t *testing.T) {
	dir := t.TempDir()
	one, two := filepath.Join(dir, "one"), filepath.Join(dir, "two")
	x := shift{ID: "x", From: filepath.Join(one, "work"), To: filepath.Join(one, "job"), At: 5, Repos: []string{"me/shop"}, Made: true, Marked: true, There: true, Back: "y", Anew: true}
	place := x
	place.To, place.Keep, place.Bare, place.Wide = filepath.Join(two, "work"), true, true, map[string]bool{one: true}
	for name, c := range map[string]struct {
		is   shift
		flat bool // as every version wrote it, before one with another place got a form of its own
	}{"another name": {x, true}, "another place": {place, false}} {
		var m shifts
		path := filepath.Join(dir, "move.json")
		ok(t, m.open(filepath.Join(dir, "none.json")))
		m.path, m.now = path, &c.is
		ok(t, m.note(func(x *shift) { x.Marked = true }))
		b, err := os.ReadFile(path)
		ok(t, err)
		plain, err := json.Marshal(c.is)
		ok(t, err)
		if olderReads(b) != c.flat || (string(b) == string(plain)) != c.flat {
			t.Errorf("%s is written as %s", name, b)
		}
		for how, b := range map[string][]byte{"now": b, "before": plain} {
			ok(t, os.WriteFile(path, b, 0o600))
			var m shifts
			if err := m.open(path); err != nil {
				t.Fatalf("%s, as it is written %s: %v", name, how, err)
			}
			if got, _ := json.Marshal(*m.now); string(got) != string(plain) {
				t.Errorf("%s, as it is written %s, is read as %s", name, how, got)
			}
		}
	}
}

// The first app that knew another place kept a change of a folder without own rules only in those for the
// new place. An app that goes on with its file loses nothing of that, wherever the folder ends.
func TestAMoveThatAnEarlierAppBegan(t *testing.T) {
	for _, there := range []bool{true, false} {
		sideBySide(t, map[bool]string{true: "there", false: "stays"}[there], func(t *testing.T) {
			x := newMover(t)
			one, two := x.links("one"), x.links("two")
			from, to := folder(t, one, "plain"), filepath.Join(two, "plain")
			for _, at := range []string{one, two} {
				let(t, x.app, all(at, "c")...)
			}
			at, step, parked := from, "rules", filepath.Join(x.dir, "parked")
			if there {
				at, step = to, "renamed"
			}
			x.waitsAt(from, two, true, step, at, parked)

			// As that app left it: a file without the form of its own, and a no that is only at the new place.
			m, _ := x.app.moves.get()
			x.stopApp()
			m.Bare = false
			b, err := json.Marshal(m)
			ok(t, err)
			ok(t, os.WriteFile(filepath.Join(x.app.opt.Dir, "move.json"), b, 0o600))
			x.app.mu.Lock()
			f := rights.Find(x.app.cfg.Folders, to)
			r := f.Who["c"]
			r.Push = wire.No
			f.Who["c"], f.Set = r, map[string][]string{"c": {wire.Push}}
			err = x.app.save()
			x.app.mu.Unlock()
			ok(t, err)
			x.boot()

			counts := func(when string, places ...string) {
				t.Helper()
				for _, p := range places {
					if f := rights.Around(x.app.Config().Folders, p); f == nil || rights.Of(f, "c").Push != wire.No || rights.Of(f, "c").Net != wire.Asks {
						t.Errorf("%s: it counts again at %s: %+v", when, p, f)
					}
				}
			}
			if code, text := inWindow(x.app, "POST", "/app/folder/change", wire.Change{Folder: one, Account: "c", What: wire.Net, To: wire.Asks}, nil); code != 204 {
				t.Fatalf("%d %s", code, text)
			}
			counts("while it waits", from, to)
			if b, err := os.ReadFile(filepath.Join(x.app.opt.Dir, "move.json")); err != nil || olderReads(b) {
				t.Errorf("an older app can read %s: %v", b, err)
			}
			ok(t, os.Rename(parked, at))
			x.over()
			counts("at its end", at)
			if f := x.find(one); rights.Of(f, "c").Push != wire.Yes {
				t.Errorf("the folder around it has %+v", f)
			}
		})
	}
}

// The folder around one of the two places can be unlinked while a move waits. At the new place the folder has
// what counted for it then, and nothing goes to GitHub from there. What is taken away after that counts
// too, and nothing is linked again that a person unlinked.
func TestAFolderAroundItIsUnlinkedWhileAMoveWaits(t *testing.T) {
	for _, c := range []struct {
		name             string
		new, own, keep   bool // the one around the new place; it has rules of its own; the choice
		there, says, off bool // where it is; whether a change of the folder itself is taken; and whether it has no rules at its end
	}{
		{"new, keep", true, false, true, true, true, false}, {"new, keep, own rules", true, true, true, true, true, false}, {"new, follow, own rules", true, true, false, true, true, false},
		{"new, follow", true, false, false, true, false, true}, {"new, and it stays", true, false, true, false, true, false},
		{"old, keep", false, false, true, true, false, false}, {"old, and it stays", false, false, true, false, false, true},
	} {
		sideBySide(t, c.name, func(t *testing.T) {
			x := newMover(t)
			one, two := x.links("one"), x.links("two")
			from, to := folder(t, one, "plain"), filepath.Join(two, "plain")
			for _, at := range []string{one, two} {
				let(t, x.app, all(at, "c")...)
			}
			if c.own {
				ok(t, x.app.LinkFolder(from))
			}
			at, parked, step := from, filepath.Join(x.dir, "parked"), "rules"
			if c.there {
				at, step = to, "renamed"
			}
			x.waitsAt(from, two, c.keep, step, at, parked)
			change := func(q wire.Change) int {
				t.Helper()
				code, text := inWindow(x.app, "POST", "/app/folder/change", q, nil)
				t.Logf("%s to %s: %d %s", q.What, q.To, code, text)
				return code
			}
			if !c.new && change(wire.Change{Folder: from, Account: "c", What: wire.Push, To: wire.No}) != 204 {
				t.Fatal("it cannot be taken away")
			}
			gone := map[bool]string{true: two, false: one}[c.new]
			if code := change(wire.Change{Folder: gone, What: wire.Link, To: wire.No}); code != 204 {
				t.Fatal("it cannot be unlinked")
			}
			if code := change(wire.Change{Folder: from, Account: "c", What: wire.Net, To: wire.No}); (code == 204) != c.says {
				t.Errorf("a change of the folder itself: %d", code)
			}
			if c.new && change(wire.Change{Folder: one, Account: "c", What: wire.Write, To: wire.Asks}) != 204 {
				t.Error("the other one does not change")
			}
			ok(t, os.Rename(parked, at))
			x.over()
			list := x.app.Config().Folders
			if f := rights.Find(list, at); (f == nil) != c.off {
				t.Fatalf("at its end the rules are %+v", f)
			} else if f != nil {
				r := rights.Of(f, "c")
				if c.says && r.Net != wire.No || !c.says && r.Push != wire.No || c.new && r.Write != wire.Asks && !(c.own && !c.keep) || r.Run != wire.Yes || f.Local != c.there {
					t.Errorf("at its end it has %+v", f)
				}
			}
			for _, p := range []string{gone, map[bool]string{true: from, false: to}[c.there]} {
				if f := rights.Find(list, p); f != nil {
					t.Errorf("there are rules for %s: %+v", p, f)
				}
			}
		})
	}
}

// What a person saw is what they press for. If a rule is another one by then, or they did not see the
// table, nothing moves, and they get what is so now. That one can be pressed.
func TestAMoveGoesByTheTableThatAPersonSaw(t *testing.T) {
	x := newMover(t)
	ok(t, x.app.keep(func(c *Config) { c.Chosen = true }))
	one, two := x.links("one"), x.links("two")
	shop := x.links("one", "shop")
	change := func(folder, what, to string) {
		t.Helper()
		let(t, x.app, wire.Change{Folder: folder, Account: "c", What: what, To: to})
	}
	stays := func(when string, code int, out Moved, was []wire.Folder) Moved {
		t.Helper()
		if code != 409 || out.Done || !out.More || len(out.InWay) > 0 || !there(shop) || there(filepath.Join(two, "shop")) || !rights.Same(was, x.app.Config().Folders) {
			t.Fatalf("%s: %d %+v", when, code, out)
		}
		x.over()
		return out
	}
	rules := func() []wire.Folder { return x.app.Config().Folders }
	other := x.links("three")
	for when, saw := range map[string]ToMove{"no look": {}, "another choice": x.looks(shop, two, true), "another place": x.looks(shop, other, false), "another folder": x.looks(two, other, false)} {
		code, out := x.press(shop, two, false, saw)
		stays(when, code, out, rules())
	}
	// Between the look and the press, more or less, there or in the folder itself.
	for _, c := range [][3]string{{two, wire.Net, wire.Yes}, {two, wire.Net, wire.No}, {shop, wire.Push, wire.No}, {one, wire.Net, wire.No}} {
		saw := x.looks(shop, two, false)
		change(c[0], c[1], c[2])
		code, out := x.press(shop, two, false, saw)
		stays(strings.Join(c[1:], " "), code, out, rules())
	}
	// And in the middle of it, while the server holds the folder already.
	saw := x.looks(shop, two, false)
	x.app.moves.step = func(at string) error {
		if at == "held" {
			change(two, wire.Push, wire.No)
		}
		return nil
	}
	code, out := x.press(shop, two, false, saw)
	x.app.moves.step = nil
	out = stays("while it is held", code, out, rules())
	then, _, _, err := x.app.tableOf(shift{From: shop, To: filepath.Join(two, "shop")})
	ok(t, err)
	if code, out = x.press(shop, two, false, out.ToMove); code != 200 {
		t.Fatalf("what is so now cannot be pressed: %d %+v", code, out)
	}
	x.went(code, out, shop, filepath.Join(two, "shop"))
	// Also what the setting says of a folder, by what is in it.
	if got, want := x.find(filepath.Join(two, "shop")), rights.Find(then, filepath.Join(two, "shop")); got == nil || want == nil || !rights.Alike([]wire.Folder{*got}, []wire.Folder{*want}) {
		t.Errorf("it does not have the rules of the table:\n%+v\nbut\n%+v", want, got)
	}
}

// Until the server hears where the folder is, it knows it at its old place with the rules that it had there,
// and not with those that it gets.
func TestWhatTheServerKnowsInAMove(t *testing.T) {
	home, _ := filepath.Abs("home")
	one, two := filepath.Join(home, "one"), filepath.Join(home, "two")
	from, to := filepath.Join(one, "shop"), filepath.Join(two, "shop")
	rule := func(path, push string) wire.Folder {
		return wire.Folder{Path: path, Who: map[string]wire.Rule{"c": {Push: push}}}
	}
	around := []wire.Folder{rule(one, wire.Yes), rule(two, wire.No)}
	for name, was := range map[string][]wire.Folder{"own rules": {rule(from, wire.Asks)}, "none": nil} {
		m := shifts{now: &shift{ID: "x", From: from, To: to, Marked: true, set: true, Was: was}}
		if got, want := m.told(append(slices.Clone(around), rule(to, wire.No))), append(slices.Clone(around), was...); !rights.Same(got, want) {
			t.Errorf("%s: %+v, and not %+v", name, got, want)
		}
	}
}

// The press goes by the whole look, each part by itself.
func TestWhatIsNotWhatAPersonSaw(t *testing.T) {
	look := func() ToMove {
		return ToMove{Path: "a", To: "b", Keep: true, Rules: "sum", Table: &rights.Table{Rows: []rights.Row{{Change: wire.Change{Folder: "b", What: wire.Net, To: wire.Asks}, Was: wire.No}}}}
	}
	if look().moreThan(look()) || (ToMove{Path: "a", To: "b"}).moreThan(ToMove{}) {
		t.Error("the same is more")
	}
	for name, change := range map[string]func(*ToMove){
		"the folder": func(x *ToMove) { x.Path = "c" }, "the place": func(x *ToMove) { x.To = "c" }, "the choice": func(x *ToMove) { x.Keep = false },
		"the rules": func(x *ToMove) { x.Rules = "" }, "no table": func(x *ToMove) { x.Table = nil }, "a row": func(x *ToMove) { x.Table = &rights.Table{} },
	} {
		saw := look()
		if change(&saw); !look().moreThan(saw) {
			t.Errorf("%s is another one, and it goes", name)
		}
	}

	// A folder that came since the look, so that nobody looked what is in it, counts as one with sign-ins.
	s := withWide(rights.Setting{}, map[string]bool{"a": false, "b": true})
	if s.Wide("a") || !s.Wide("b") || !s.Wide("new") {
		t.Error("which folders hold sign-ins is wrong")
	}
}

// An earlier setup is read as if the folder had moved in it too.
func TestAnEarlierSetupInAMove(t *testing.T) {
	s := rights.Setting{Mode: wire.ModeAsk, Chosen: true, Accounts: map[string]bool{"c": false}}
	rule := func(path, push string) wire.Folder {
		return wire.Folder{Path: path, Sandbox: true, Who: map[string]wire.Rule{"c": {Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: push}}, Set: map[string][]string{"c": {wire.Push}}}
	}
	home, _ := filepath.Abs("home")
	at := func(parts ...string) string { return filepath.Join(append([]string{home}, parts...)...) }
	one, two, from, to := at("one"), at("two"), at("one", "shop"), at("two", "shop")
	there := Went{ID: "there", From: from, To: to}
	push := func(list []wire.Folder, path string) string {
		n := 0
		for _, f := range list {
			if f.Path == path {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("%d rules for %s: %+v", n, path, list)
		}
		return rights.Find(list, path).Who["c"].Push
	}

	// What had that place before is another folder.
	got := there.sinceMoved([]wire.Folder{rule(one, wire.Yes), rule(two, wire.Yes), rule(from, wire.Asks), rule(to, wire.No)}, map[string]hadRules{}, s)
	if push(got, to) != wire.Asks || rights.Find(got, from) != nil {
		t.Errorf("it has the rules of another folder: %+v", got)
	}
	// It was not in a linked folder then, so there is nothing to work out.
	got = there.sinceMoved([]wire.Folder{rule(one, wire.Yes), rule(from, wire.No)}, map[string]hadRules{}, s)
	if push(got, to) != wire.No || rights.Find(got, from) != nil {
		t.Errorf("without the folder around it: %+v", got)
	}
	// There and back it is as it was, whatever it went through.
	had := map[string]hadRules{}
	list := []wire.Folder{rule(one, wire.No), rule(two, wire.Yes)}
	got = there.sinceMoved(list, had, s)
	got = (Went{ID: "back", Back: "there", From: to, To: from, Keep: true}).sinceMoved(got, had, s)
	if len(got) != 2 || push(got, one) != wire.No || push(got, two) != wire.Yes {
		t.Errorf("there and back it got rules of its own: %+v", got)
	}
}

// Putting it back gives the rules of before, and what a person changed since then stays. An earlier setup
// comes on the folder where it is now.
func TestPuttingAMoveBackAfterOtherRules(t *testing.T) {
	x := newMover(t)
	one, two := x.links("one"), x.links("two")
	from, to := x.links("one", "shop"), filepath.Join(two, "shop")
	change := func(folder, account, what, to string) {
		t.Helper()
		let(t, x.app, wire.Change{Folder: folder, Account: account, What: what, To: to})
	}
	change(from, "c", wire.Push, wire.No)
	before := x.app.History(1)[0].At // of when it could push
	change(two, "c", wire.Net, wire.No)
	was := rights.Clone(x.app.Config().Folders)
	out := x.goes(from, two, false)
	if f := x.find(to); f == nil || f.Who["c"].Push != wire.No || f.Who["c"].Net != wire.No || x.find(from) != nil {
		t.Fatalf("it has %+v", f)
	}
	x.stopApp() // what it goes back by is on the disk
	x.boot()
	x.over()
	change(to, "c", wire.Run, wire.No)
	change(one, "", wire.Local, wire.Yes)
	x.back(out.ID)
	f, had := x.find(from), rights.Find(was, from).Who["c"]
	if had.Run = wire.No; f == nil || f.Who["c"] != had || !f.Local || x.find(to) != nil {
		t.Errorf("back it has %+v, and not %+v", f, had)
	}
	if x.find(two).Who["c"].Net != wire.No || !x.find(one).Local {
		t.Error("the folders around it changed")
	}

	out = x.goes(from, two, false)
	ok(t, x.app.Restore(before))
	if f = x.find(to); f == nil || f.Who["c"].Push != wire.Asks || x.find(from) != nil {
		t.Errorf("with an earlier setup it has %+v", f)
	}
	if text := asText(x.app.Config().Folders, ""); strings.Count(text, `shop"`) != 1 {
		t.Errorf("the setup has it more than once: %s", text)
	}
	change(to, "", wire.Local, wire.Yes)
	ok(t, x.app.Restore(before)) // from when it was linked, at another place
	if f = x.find(to); f == nil || !f.Local {
		t.Errorf("an earlier setup links it to GitHub at its new place: %+v", f)
	}

	// The folder around the old place got another name, and it goes back into that one. In between the
	// setup cannot be written: it stops then, and goes on with what it was doing.
	change(two, "c", wire.Net, wire.No) // so that the two places differ
	uno := filepath.Join(x.dir, "uno")
	var seen ToMove
	q := url.Values{"path": {one}, "name": {"uno"}}
	if code, text := inWindow(x.app, "GET", "/app/folder/move?"+q.Encode(), nil, &seen); code != 200 {
		t.Fatal(code, text)
	}
	if code, text := inWindow(x.app, "POST", "/app/folder/move", map[string]any{"path": one, "name": "uno", "saw": seen}, nil); code != 200 {
		t.Fatal(code, text)
	}
	x.over()
	config, aside := filepath.Join(x.app.opt.Dir, "config.json"), filepath.Join(x.dir, "aside.json")
	was = rights.Clone(x.app.Config().Folders)
	x.app.moves.step = func(at string) error {
		if at == "offer" {
			ok(t, os.Rename(config, aside))
			write(t, "in the way", folder(t, config), "x.txt")
		}
		return nil
	}
	code, back, text := goesBack(t, x.app, out.ID)
	x.app.moves.step = nil
	if back.Waits == "" || !there(filepath.Join(uno, "shop")) {
		t.Fatalf("it does not wait for the disk: %d %+v %s", code, back, text)
	}
	ok(t, os.RemoveAll(config))
	ok(t, os.Rename(aside, config))
	x.over()
	if f, had := x.find(filepath.Join(uno, "shop")), rights.Find(was, to); f == nil || x.find(to) != nil || had.Who["c"].Net != wire.No || f.Who["c"].Net != wire.Asks {
		t.Errorf("back in the folder with its new name it has %+v, and it had %+v", f, had)
	}
}

// ---- Sessions ----

// A yes that did nothing where the session was, and would do something at the new place, is asked again. All
// others stay. It is so for each session, and also if the app stops meanwhile.
func TestAYesThatWouldWakeUpIsAskedAgain(t *testing.T) {
	for _, step := range []string{"", "works", "there"} {
		t.Run("stops-"+step, func(t *testing.T) {
			x := newMover(t)
			one, two := x.links("one"), x.links("two")
			from, to := folder(t, one, "shop", "part"), filepath.Join(two, "shop")
			from = filepath.Dir(from)
			let(t, x.app, wire.Change{Folder: one, Account: "c", What: wire.Run, To: wire.No}, wire.Change{Folder: one, Account: "c", What: wire.Net, To: wire.No}, wire.Change{Folder: two, Account: "c", What: wire.Run, To: wire.Asks})
			let(t, x.app, wire.Change{Folder: one, Account: "o", What: wire.Who, To: wire.Yes}, wire.Change{Folder: two, Account: "o", What: wire.Who, To: wire.Yes})
			add := func(id string, w work) {
				w.Account = cmp.Or(w.Account, "c")
				x.app.works.change(id, func(is *work) { *is = w })
			}
			kept := []agent.Kept{{ID: "q", Got: &agent.Said{OK: true}}, {ID: "no", Got: &agent.Said{}}}
			add("in", work{Folder: from, Place: wire.Direct, Allow: []string{"c " + kinds.Run + "make", "o " + kinds.Run + "make"}, Hosts: []string{"a.example"}, Reads: []string{filepath.Join(from, "part")}, Kept: kept})
			add("beside", work{Folder: two, Place: wire.Direct, Allow: []string{"c " + kinds.Run + "make"}, Hosts: []string{"a.example"}, Kept: kept})
			if got := runIn(x.app, "in", "make"); got != wire.No {
				t.Fatalf("the test proves nothing: %s", got)
			}
			saw := x.looks(from, two, false)
			if step != "" {
				x.app.moves.step = func(at string) error {
					if at == step {
						return errors.New("the power is gone")
					}
					return nil
				}
			}
			x.press(from, two, false, saw)
			if step != "" {
				x.stopApp()
				x.boot()
			}
			if x.over(); !there(to) {
				t.Fatal("it did not move")
			}
			w := x.app.works.get("in")
			if w.Folder != to || !slices.Equal(w.Allow, []string{"o " + kinds.Run + "make"}) || len(w.Hosts) > 0 {
				t.Errorf("the session has %+v", w)
			}
			if len(w.Kept) != 1 || w.Kept[0].ID != "no" {
				t.Errorf("an answer from before still counts: %+v", w.Kept)
			}
			if got := runIn(x.app, "in", "make"); got != wire.Asks {
				t.Errorf("it is not asked again: %s", got)
			}
			if w := x.app.works.get("beside"); len(w.Allow) != 1 || len(w.Hosts) != 1 || len(w.Kept) != 2 {
				t.Errorf("another session lost something: %+v", w)
			}
		})
	}

	t.Run("each-kind", func(t *testing.T) {
		x := newMover(t)
		one, two := x.links("one"), x.links("two")
		from, to := folder(t, one, "shop"), filepath.Join(two, "shop")
		part, deep := folder(t, from, "part"), x.links("one", "shop", "deep")
		for at, level := range map[string]string{one: wire.No, two: wire.Asks} {
			let(t, x.app, wire.Change{Folder: at, Account: "c", What: wire.Run, To: level}, wire.Change{Folder: at, Account: "o", What: wire.Who, To: level},
				wire.Change{Folder: at, Account: "c", Model: "big-1", What: wire.Who, To: level})
		}
		kept := []agent.Kept{{ID: "q", Got: &agent.Said{OK: true}}, {ID: "no", Got: &agent.Said{}}}
		x.app.works.change("s", func(w *work) {
			*w = work{Folder: from, Account: "c", Place: wire.Direct, Allow: []string{"c " + kinds.Run + "make", "o " + kinds.Folder + deep}, Hosts: []string{"a.example"},
				Uses: []string{"c big-1"}, Reads: []string{part}, Places: []string{part}, Out: "c small-1", Wide: "c small-1", Kept: kept}
		})
		x.app.boxes.mu.Lock()
		x.app.boxes.hosts = map[string]*answer{"s a.example": {}, "other a.example": {}}
		x.app.boxes.mu.Unlock()
		x.goes(from, two, false)
		w := x.app.works.get("s")
		if w.Folder != to || len(w.Allow)+len(w.Hosts)+len(w.Uses)+len(w.Reads)+len(w.Places) > 0 || w.Out+w.Wide != "" || len(w.Kept) != 1 || w.Kept[0].ID != "no" {
			t.Errorf("the session has %+v", w)
		}
		x.app.boxes.mu.Lock()
		if _, is := x.app.boxes.hosts["s a.example"]; is || len(x.app.boxes.hosts) != 1 {
			t.Errorf("a site is open to it still, or not any more to another session: %v", x.app.boxes.hosts)
		}
		x.app.boxes.mu.Unlock()
	})

	// Nothing is more there. But a site went without a question, so nobody asked about the yes for it, and
	// an answer that nobody used is of the old place.
	t.Run("less", func(t *testing.T) {
		x := newMover(t)
		one, two := x.links("one"), x.links("two")
		from := folder(t, one, "shop")
		let(t, x.app, wire.Change{Folder: one, Account: "c", What: wire.Net, To: wire.Yes}, wire.Change{Folder: two, Account: "c", What: wire.Net, To: wire.Asks})
		x.app.works.change("s", func(w *work) {
			*w = work{Folder: from, Account: "c", Place: wire.Direct, Allow: []string{"c " + kinds.Run + "make"}, Hosts: []string{"a.example"}, Out: "c small-1", Kept: []agent.Kept{{ID: "q", Got: &agent.Said{OK: true}}}}
		})
		x.goes(from, two, false)
		if w := x.app.works.get("s"); len(w.Hosts)+len(w.Kept) > 0 || len(w.Allow) != 1 || w.Out == "" {
			t.Errorf("the session has %+v", w)
		}
	})
}

// A session elsewhere can have a yes to read a place that goes to a folder where more is open to it.
func TestAYesOfASessionAroundIt(t *testing.T) {
	x := newMover(t)
	one, two := x.links("one"), x.links("two")
	from, to := folder(t, one, "shop"), filepath.Join(two, "shop")
	let(t, x.app, wire.Change{Folder: one, Account: "c", What: wire.Who, To: wire.No}, wire.Change{Folder: one, Account: "o", What: wire.Who, To: wire.No}, wire.Change{Folder: two, Account: "o", What: wire.Who, To: wire.No})
	x.app.works.change("around", func(w *work) {
		*w = work{Folder: x.work, Place: wire.Direct, Account: "c", Reads: []string{from, filepath.Join(two, "other")}}
	})
	x.goes(from, two, false)
	if w := x.app.works.get("around"); !slices.Equal(w.Reads, []string{filepath.Join(two, "other")}) {
		t.Errorf("it may read %q, and %s is open to it now", w.Reads, to)
	}
}

// An agent that works in a folder around one of both places was told what is closed in there. While it is
// at work the folder stays. One at rest begins anew with the next message, and one elsewhere goes on.
func TestAgentsAroundAMoveHearWhatIsClosed(t *testing.T) {
	x := newMover(t)
	one, two, other := x.links("one"), x.links("two"), x.links("three")
	shop := x.links("one", "shop")
	let(t, x.app, wire.Change{Folder: shop, Account: "c", What: wire.Who, To: wire.No})
	ids, around := map[string]string{}, []string{}
	says := func(at, text string) {
		t.Helper()
		x.id = ids[at]
		n := x.count(wire.Done)
		x.say(text)
		eventually(t, "it is done", func() bool { return x.count(wire.Done) == n+1 })
	}
	for _, at := range []string{one, two, other} {
		x.keeper.work = at
		x.begin("a command")
		eventually(t, "it asks", func() bool { return x.count(wire.Ask) == 1 })
		if ids[at] = x.id; at != other {
			around = append(around, wayAround+" "+x.id)
		}
	}
	got := rows(x.looks(shop, two, false))
	slices.Sort(got)
	if slices.Sort(around); !slices.Equal(got, around) {
		t.Errorf("while they are at work %q is in the way, and not %q", got, around)
	}
	for at, id := range ids {
		x.app.halt(id)
		x.app.opt.Agent.End(id, "a person stopped it")
		eventually(t, "it can go on", func() bool { return !slices.Contains(x.app.opt.Agent.Live(), id) })
		says(at, "answer one (ends)")
	}
	begun := func() int {
		b, err := os.ReadFile(filepath.Join(x.dir, "heard.brief"))
		ok(t, err)
		return len(strings.Fields(strings.ReplaceAll(string(b), " ", "_")))
	}
	n := begun()
	to := x.goes(shop, two, false).To
	for _, c := range []struct {
		at   string
		anew int
	}{{other, 0}, {one, 1}, {two, 1}} {
		says(c.at, "answer two (ends)")
		if n += c.anew; begun() != n {
			t.Errorf("in %s an agent began anew: %v", c.at, c.anew == 0)
			n = begun()
		}
	}
	if told := x.app.toldClosed(x.app.works.get(ids[two])); !slices.Contains(told, to) {
		t.Errorf("closed to it are %q", told)
	}
	if told := x.app.toldClosed(x.app.works.get(ids[one])); slices.ContainsFunc(told, func(p string) bool { return strings.Contains(p, "shop") }) {
		t.Errorf("closed to the other one are %q", told)
	}
}

// around is a folder with closed places in it, a session at rest in it, another one in the same folder, and
// one in a folder that has nothing to do with it.
type around struct {
	*mover
	one       string
	ids       []string // the last one is elsewhere
	shop, box string   // a closed folder, and one with a deleted folder in it
	area      string   // a folder around a closed one
}

func newAround(t *testing.T) *around {
	t.Helper()
	x := &around{mover: newMover(t)}
	x.one, x.shop = x.links("one"), x.links("one", "shop")
	part := x.links("one", "area", "part")
	x.area = filepath.Dir(part)
	for _, at := range []string{x.shop, part} {
		let(t, x.app, wire.Change{Folder: at, Account: "c", What: wire.Who, To: wire.No})
	}
	old := folder(t, x.one, "box", "old")
	x.box = filepath.Dir(old)
	gone := Deleted{ID: "gone", Path: old, Dir: filepath.Join(x.box, git.Beside, "gone")} // it went there while nothing around it was linked
	folder(t, gone.Dir)
	ok(t, os.Rename(old, filepath.Join(gone.Dir, "old")))
	ok(t, x.app.keep(func(c *Config) { c.Deleted = append(c.Deleted, gone) }))
	for _, at := range []string{x.one, x.one, x.links("two")} {
		x.work = at
		x.begin("answer one (ends)")
		eventually(t, "it is done", func() bool { return x.count(wire.Done) == 1 })
		x.ids = append(x.ids, x.id)
	}
	return x
}

func (x *around) begun() int {
	x.t.Helper()
	b, err := os.ReadFile(filepath.Join(x.dir, "heard.brief"))
	ok(x.t, err)
	return len(strings.Fields(strings.ReplaceAll(string(b), " ", "_")))
}

// hears has each session go on, and counts which began anew for it. Those around it have to, if anew says so.
func (x *around) hears(what string, anew bool) {
	x.t.Helper()
	for i, id := range x.ids {
		x.id = id
		n, was := x.count(wire.Done), x.begun()
		x.say("answer two (ends)")
		eventually(x.t, "it is done", func() bool { return x.count(wire.Done) == n+1 })
		if got, want := x.begun() != was, anew && i < len(x.ids)-1; got != want {
			x.t.Errorf("%s: session %d began anew: %v", what, i, got)
		}
		if n := x.count(wire.Stopped) + x.count(wire.Failed); n > 0 {
			x.t.Errorf("%s: session %d was stopped", what, i)
		}
	}
}

// closes checks that a place in there is closed to the sessions around it, and nothing at its old place.
func (x *around) closes(what, at, old string) {
	x.t.Helper()
	told := x.app.toldClosed(x.app.works.get(x.ids[0]))
	in := func(top string) bool { return slices.ContainsFunc(told, func(p string) bool { return within(top, p) }) }
	if !in(at) || in(old) {
		x.t.Errorf("%s: closed are %q", what, told)
	}
}

// halfway gives a folder another name while the disk takes nothing more once the setup follows. The function
// lets the app finish it.
func (x *around) halfway(path, name string) (goesOn func()) {
	x.t.Helper()
	file, kept := x.app.moves.path, x.app.moves.path+".kept"
	first := true
	x.app.moves.step = func(at string) error {
		if at == "setup" && first {
			first = false
			if err := os.Rename(file, kept); err != nil {
				return err
			}
			return os.MkdirAll(filepath.Join(file, "in the way"), 0o700)
		}
		return nil
	}
	var out Moved
	if code, text := looksAndMoves(x.t, x.app, path, name, &out); there(path) || !there(kept) || x.app.moves.isCut() {
		x.t.Fatal(code, text)
	}
	return func() {
		x.t.Helper()
		ok(x.t, errors.Join(os.RemoveAll(file), os.Rename(kept, file)))
		x.over()
	}
}

// An agent at rest in a folder around one that gets another name goes on with what is closed in there by the
// new name: the folder itself, one in it, or a deleted folder that waits in it. One elsewhere goes on.
func TestAgentsAroundANewNameHearWhatIsClosed(t *testing.T) {
	x := newAround(t)
	plain := folder(t, x.one, "plain")
	for _, c := range []struct {
		what, from string
		anew       bool
	}{{"the closed folder", x.shop, true}, {"one around it", x.area, true}, {"one with a deleted folder", x.box, true}, {"one with nothing closed", plain, false}} {
		var out Moved
		if code, text := looksAndMoves(t, x.app, c.from, "new "+filepath.Base(c.from), &out); code != 200 || !out.Done {
			t.Fatalf("%s: %d %s", c.what, code, text)
		}
		x.over()
		if x.hears(c.what, c.anew); c.anew {
			x.closes(c.what, out.To, c.from)
		}
		if code, back, text := goesBack(t, x.app, out.ID); code != 200 || !back.Done {
			t.Fatalf("%s, back: %d %s", c.what, code, text)
		}
		x.over()
		if x.hears(c.what+", back", c.anew); c.anew {
			x.closes(c.what+", back", c.from, out.To)
		}
	}
}

// One at work in a folder around it keeps the folder where it is, and its turn. One that begins a turn while
// the last steps wait ends that turn itself.
func TestAnAgentAtWorkAroundANewName(t *testing.T) {
	x := newAround(t)
	x.id = x.ids[0]
	x.say("a command")
	eventually(t, "it asks", func() bool { return x.count(wire.Ask) == 1 })
	var out Moved
	if code, _ := looksAndMoves(t, x.app, x.box, "boxes", &out); code != 409 || !slices.Contains(rows(out.ToMove), wayAround+" "+x.id) || !there(x.box) {
		t.Fatalf("%d %+v", code, out)
	}
	if !slices.Contains(x.app.opt.Agent.Live(), x.id) || x.count(wire.Stopped) > 0 {
		t.Error("it is not at work any more")
	}
	x.app.halt(x.id)
	x.app.opt.Agent.End(x.id, "a person stopped it")
	eventually(t, "it can go on", func() bool { return !slices.Contains(x.app.opt.Agent.Live(), x.id) })

	// Nothing begins during the steps. If they wait for the disk, the other folders go on.
	goesOn := x.halfway(x.box, "boxes")
	x.id = x.ids[1]
	x.say("a command")
	eventually(t, "it asks", func() bool { return x.count(wire.Ask) == 1 })
	goesOn()
	if !slices.Contains(x.app.opt.Agent.Live(), x.id) || x.count(wire.Stopped) > 0 {
		t.Error("its turn is gone")
	}
}

// What agents heard before the first try counts, also if the app can only finish it with a later one. And a
// folder that keeps its name has nobody begin anew.
func TestANewNameThatNeedsAnotherTry(t *testing.T) {
	x := newAround(t)
	x.halfway(x.box, "boxes")()
	x.closes("later", filepath.Join(x.one, "boxes"), x.box)
	x.hears("later", true)

	x.app.moves.step = func(at string) error {
		if at == "marked" {
			return os.Mkdir(filepath.Join(x.one, "chest"), 0o700)
		}
		return nil
	}
	var out Moved
	if looksAndMoves(t, x.app, filepath.Join(x.one, "boxes"), "chest", &out); there(filepath.Join(x.one, "chest", git.Beside)) {
		t.Fatalf("it got the name: %+v", out)
	}
	x.app.moves.step = nil
	x.over()
	x.hears("it keeps its name", false)
}

// ---- Where it can go, and who may ask it ----

// Each place where a folder cannot go says why, and then nothing changed.
func TestWhereAFolderCannotGo(t *testing.T) {
	x := newMover(t)
	one, two := x.links("one"), x.links("two")
	shop, loose := x.links("one", "shop"), folder(t, x.dir, "loose")
	write(t, "x", shop, "a.txt")
	folder(t, shop, "in")
	folder(t, two, "full", "shop")
	write(t, "x", folder(t, two, "file"), "shop")
	gitIn(t, folder(t, two, "repo"), "init", "-q")
	gitIn(t, folder(t, one, "own"), "init", "-q")
	part := folder(t, one, "own", "part")
	x.app.SetRoot(x.work) // the work folder holds the projects, also with git
	gitIn(t, x.work, "init", "-q")
	inWork := folder(t, x.work, "loose")
	was, disk := asJSON(t, x.app.Config()), diskOf
	t.Cleanup(func() { diskOf = disk })
	for _, c := range []struct{ path, in, says string }{
		{shop, shop, "in itself"}, {shop, filepath.Join(shop, "in"), "in itself"}, {one, shop, "in itself"},
		{shop, loose, ""}, {shop, x.dir, ""}, {shop, filepath.Join(two, "gone"), ""}, {shop, filepath.Join(two, "file", "shop"), ""},
		{shop, filepath.Join(two, "full"), ""}, {shop, filepath.Join(two, "file"), ""},
		{shop, filepath.Join(two, "repo"), "is a repository"}, {part, two, "part of a repository"}, {shop, two, "on another disk"},
		{inWork, two, "leave one"},
	} {
		if diskOf = disk; strings.Contains(c.says, "disk") {
			diskOf = func(path string) (string, error) {
				if within(two, path) {
					return "another", nil
				}
				return disk(path)
			}
		}
		for _, keep := range []bool{false, true} {
			saw := x.looks(c.path, c.in, keep)
			code, out := x.press(c.path, c.in, keep, saw)
			if code != 409 || out.Done || out.More || len(out.InWay) == 0 || !slices.Equal(rows(saw), rows(out.ToMove)) {
				t.Errorf("%s in %s: %d %+v", c.path, c.in, code, out)
			} else if !slices.ContainsFunc(out.InWay, func(h Hurdle) bool { return strings.Contains(h.Text, c.says) }) {
				t.Errorf("%s in %s: it says %+v", c.path, c.in, out.InWay)
			}
			if !there(filepath.Join(shop, "a.txt")) || !there(part) || asJSON(t, x.app.Config()) != was {
				t.Fatalf("%s in %s: something changed", c.path, c.in)
			}
		}
	}
	// The list to choose from says it in some words, for all of them at once, and that changes nothing.
	diskOf = func(path string) (string, error) {
		if within(filepath.Join(two, "file"), path) {
			return "another", nil
		}
		return disk(path)
	}
	list := map[string]string{shop: "the folder itself", filepath.Join(shop, "in"): "in the folder itself", one: "it is here now", loose: "not linked",
		filepath.Join(two, "gone"): "not found", filepath.Join(two, "full"): "has something with this name", filepath.Join(two, "repo"): "a repository, or in one", two: ""}
	os.Remove(filepath.Join(two, "file", "shop"))
	list[filepath.Join(two, "file")] = "on another disk"
	var got struct{ Why map[string]string }
	if code, text := inWindow(x.app, "POST", "/app/folder/move/places", map[string]any{"path": shop, "in": slices.Collect(maps.Keys(list))}, &got); code != 200 {
		t.Fatal(code, text)
	}
	for at, why := range list {
		if got.Why[at] != why {
			t.Errorf("%s: the list says %q, and not %q", at, got.Why[at], why)
		}
	}
	if inWindow(x.app, "POST", "/app/folder/move/places", map[string]any{"path": inWork, "in": []string{two}}, &got); !strings.Contains(got.Why[two], "git keeps") {
		t.Errorf("a part of a repository: %q", got.Why[two])
	}
	x.app.guard(1)
	if code, _ := inWindow(x.app, "POST", "/app/folder/move/places", map[string]any{"path": shop, "in": []string{two}}, nil); code != 403 {
		t.Errorf("while a session has the mouse: %d", code)
	}
	x.app.guard(-1)
	if asJSON(t, x.app.Config()) != was {
		t.Error("asking which places there are changed something")
	}
	diskOf = disk

	// Rules of a deleted folder are in no table. Without them it is no hurdle.
	old := x.links("one", "shop", "old")
	ok(t, x.app.DeleteFolder(t.Context(), old, nil))
	saw := x.looks(shop, two, false)
	if code, out := x.press(shop, two, false, saw); code != 409 || !slices.Equal(rows(out.ToMove), []string{"kept " + old}) || !there(shop) {
		t.Errorf("with a deleted folder: %d %+v", code, out)
	}
	ok(t, x.app.RemoveDeleted(x.app.DeletedFolders()[0].ID))

	// Also if it is deleted after the look, when the server holds the folder already.
	old = x.links("one", "shop", "old")
	saw = x.looks(shop, two, false)
	x.app.moves.step = func(at string) error {
		if at == "held" {
			ok(t, x.app.DeleteFolder(t.Context(), old, nil))
		}
		return nil
	}
	code, out := x.press(shop, two, false, saw)
	x.app.moves.step = nil
	if code != 409 || !slices.Contains(rows(out.ToMove), "kept "+old) || !there(shop) {
		t.Errorf("a folder in it was deleted meanwhile: %d %+v", code, out)
	}
	x.over()
	ok(t, x.app.RemoveDeleted(x.app.DeletedFolders()[0].ID))
	x.goes(shop, two, false)
}

// Where only some models may work, a name that says not which model it is counts for none of them. So a
// folder is closed at the new place to an agent that was told of nothing at the old one.
func TestWhatIsClosedAtTheNewPlace(t *testing.T) {
	x := newMover(t)
	two := x.links("two")
	from, to := x.links("one", "shop"), filepath.Join(two, "shop")
	for name, closed := range map[string]bool{"small-1": false, "small": true} {
		list := x.app.Config().Folders
		f := rights.Clone([]wire.Folder{*rights.Find(list, from)})[0]
		f.Path, f.Models = to, map[string]map[string]string{"c": {name: wire.Yes}}
		r := f.Who["c"]
		r.Use = wire.No
		f.Who["c"] = r
		if got := x.app.closedIt(work{Folder: two, Account: "c", Real: name, Place: wire.Direct}, from, to, append(list, f)); got != closed {
			t.Errorf("%s: closed is %v", name, got)
		}
	}
}

// The window of the computer moves a folder, for a person. No phone, agent, proposal or other computer can
// ask it, and nobody while a session has the mouse, because it could press the button itself.
func TestNobodyElseMovesAFolder(t *testing.T) {
	x := newMover(t)
	one, two := x.links("one"), x.links("two")
	shop := x.links("one", "shop")
	was := asJSON(t, x.app.Config())
	stays := func(who string) {
		t.Helper()
		if !there(shop) || there(filepath.Join(two, "shop")) || asJSON(t, x.app.Config()) != was {
			t.Fatalf("%s: it moved, or something changed", who)
		}
	}
	saw := x.looks(shop, two, false)
	x.app.guard(1) // a session has the mouse
	for _, keep := range []bool{false, true} {
		if code, _ := x.press(shop, two, keep, saw); code != 403 {
			t.Errorf("while a session has the mouse: %d", code)
		}
	}
	x.app.guard(-1)
	stays("a session with the mouse")
	body := map[string]any{"path": shop, "in": two, "name": "shop", "saw": saw}
	for _, name := range []string{"phone", "pc", "laptop", "stranger"} {
		for _, at := range []string{"/app/folder/move", "/api/app/folder/move", "/app/folder/move/places"} {
			if code, text := x.do(&http.Client{Transport: peer{name, x.url}}, "POST", at, body, nil); code < 300 {
				t.Errorf("%s, %s: %d %s", name, at, code, text)
			}
		}
	}
	stays("another device")
	for _, name := range []string{filepath.Join(two, "shop"), "../two/shop", `..\two\shop`, "two/shop"} {
		q := wire.Renaming{Name: name}
		x.app.renamesForPhone(t.Context(), wire.Command{Type: wire.Rename, ID: store.NewID(), Folder: shop, Rename: &q})
	}
	stays("a command of a phone")

	// An agent can only propose what a change can be about, and no change is about a place.
	x.app.works.change("s", func(w *work) { *w = work{Folder: x.work, Place: wire.Direct, Account: "c"} })
	for _, what := range []string{"move", "place", "rename", "in"} {
		input, _ := json.Marshal(map[string]any{"reason": "x", "changes": []map[string]string{{"folder": shop, "what": what, "to": two}}})
		if text, ok := x.app.propose("s", x.app.works.get("s"), input); ok {
			t.Errorf("a proposal of %s: %s", what, text)
		}
	}
	stays("a proposal")

	// The window does, and says to the other pages that it can. What was moved is only put back here.
	eventually(t, "the server says that this computer moves folders", func() bool {
		return slices.ContainsFunc(liveState(t, x.phone).Computers, func(c wire.Computer) bool { return c.Name == "pc" && c.Moves })
	})
	code, out := x.press(shop, two, false, saw)
	if code != 200 || !out.Done || there(shop) || !there(filepath.Join(two, "shop")) {
		t.Fatalf("the window: %d %+v", code, out)
	}
	for _, c := range offered(t, x.app) {
		if look, err := x.app.LookAtBack(t.Context(), c.ID); err != nil || len(x.app.onlyHere(look, c.ID)) == 0 {
			t.Errorf("a phone may put it back: %+v %v", look, err)
		}
	}
	x.app.renamesForPhone(t.Context(), wire.Command{Type: wire.Rename, ID: store.NewID(), Folder: out.To, Rename: &wire.Renaming{Back: out.ID}})
	if !there(out.To) || there(shop) || x.find(one) == nil {
		t.Error("a phone put it back")
	}
}
