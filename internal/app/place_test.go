package app

import (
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
		k.places = true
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
	eventually(x.t, "nothing waits any more", func() bool { _, is := x.app.moves.get(); return !is && x.app.LinkState() == Linked })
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
		for c, no := range map[string]bool{"git push origin HEAD": no, "git -C " + slashed(l.shop) + " push origin HEAD": no, "cd " + slashed(l.shop) + " && gh pr create --fill": away, "gh pr create -R me/shop": away, "gh pr merge 3 -R me/shop": no} {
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

var _ = []any{errors.New, maps.Keys[map[string]int], http.MethodGet, os.Remove, strings.Contains, kinds.Any, store.NewID}
