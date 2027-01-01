package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// onPhone is a person with a linked phone, who asks another name for a folder of a computer.
type onPhone struct {
	*network
	client *http.Client
	pc     string // the ID of the computer
}

// person is one at a phone who has the computer of this app on the page.
func (n *network) person(client *http.Client, a *App) onPhone {
	n.t.Helper()
	r, err := a.request(n.t.Context(), "GET", "/api/me", nil)
	ok(n.t, err)
	resp, err := a.client().Do(r)
	ok(n.t, err)
	defer resp.Body.Close()
	var me struct{ ID string }
	ok(n.t, json.NewDecoder(resp.Body).Decode(&me))
	p := onPhone{n, client, me.ID}
	p.waits()
	return p
}

// waits until the computer is on.
func (p onPhone) waits() {
	p.t.Helper()
	eventually(p.t, "the computer is on", func() bool {
		return slices.ContainsFunc(liveState(p.t, p.client).Computers, func(c wire.Computer) bool { return c.ID == p.pc && c.Online && c.Renames })
	})
}

func (x *renaming) byPhone() onPhone { return x.person(x.phone, x.app) }

type phoneLook struct {
	ToMove
	Look string
}

func (p onPhone) looks(folder string, q wire.Renaming) (code int, out phoneLook, text string) {
	p.t.Helper()
	var x wire.Looked
	code, text = p.do(p.client, "GET", "/api/folders?"+url.Values{"about": {wire.AskRename}, "computer": {p.pc}, "folder": {folder}, "name": {q.Name}, "back": {q.Back}}.Encode(), nil, &x)
	if code == 200 {
		ok(p.t, json.Unmarshal(x.Rename, &out))
	}
	return code, out, text
}

func (p onPhone) presses(id, folder string, q wire.Renaming) (int, string) {
	p.t.Helper()
	return p.do(p.client, "POST", "/api/folders/rename", map[string]string{"id": id, "computer": p.pc, "folder": folder, "name": q.Name, "back": q.Back, "saw": q.Saw}, nil)
}

func (p onPhone) wish(id string) wire.Wish {
	p.t.Helper()
	for _, w := range liveState(p.t, p.client).Wishes {
		if w.ID == id {
			return w
		}
	}
	return wire.Wish{}
}

// ends waits until the server knows how it ended.
func (p onPhone) ends(id string) (w wire.Wish) {
	p.t.Helper()
	eventually(p.t, "the phone hears how it ended", func() bool {
		w = p.wish(id)
		return w.Phase == wire.WishDone || w.Phase == wire.WishNot
	})
	return w
}

// renames does what the page on a phone does: it looks, and sends with the press which look that was.
func (p onPhone) renames(folder string, q wire.Renaming) wire.Wish {
	p.t.Helper()
	code, look, text := p.looks(folder, q)
	if code != 200 || len(look.InWay) > 0 {
		p.t.Fatalf("the look: %d %s", code, text)
	}
	id := store.NewID()
	q.Saw = look.Look
	if code, text := p.presses(id, folder, q); code != 200 {
		p.t.Fatalf("the press: %d %s", code, text)
	}
	return p.ends(id)
}

// All goes along by this way too: work that is not committed, a copy, a conversation, and all back.
func TestAPhoneRenamesAFolder(t *testing.T) {
	x := newRenaming(t)
	p := x.byPhone()
	w := p.renames(x.from, wire.Renaming{Name: "job"})
	if w.Phase != wire.WishDone || w.By != "phone" {
		t.Fatalf("%+v", w)
	}
	x.is(x.to, x.from)
	x.goesOnIn(x.to, 1)

	// Twice the same press is one new name, also if the command comes twice.
	was := len(x.app.Config().Went)
	if code, text := p.presses(w.ID, x.from, wire.Renaming{Name: "job"}); code != 200 {
		t.Errorf("the same press: %d %s", code, text)
	}
	x.app.do(t.Context(), wire.Command{Type: wire.Rename, ID: w.ID, Folder: x.to, Rename: &wire.Renaming{Name: "third"}})
	time.Sleep(200 * time.Millisecond)
	if p.wish(w.ID).Phase != wire.WishDone || len(x.app.Config().Went) != was || !there(x.to) {
		t.Error("it did something again")
	}

	back := offered(t, x.app)
	if len(back) != 1 || back[0].ID != w.ID {
		t.Fatalf("to put back are %+v", back)
	}
	if w := p.renames(x.to, wire.Renaming{Back: back[0].ID}); w.Phase != wire.WishDone || w.Name != "work" {
		t.Fatalf("%+v", w)
	}
	x.is(x.from, x.to)
	x.goesOnIn(x.from, 2)

	// Leaving a name in the window is known on the phone too.
	w = p.renames(x.from, wire.Renaming{Name: "job"})
	ok(t, x.app.LeaveName(w.ID))
	eventually(t, "the phone hears that somebody left it", func() bool {
		return slices.ContainsFunc(liveState(t, x.phone).Moves, func(m wire.Move) bool { return m.ID == w.ID && m.Over })
	})
	if code, _, text := p.looks(x.to, wire.Renaming{Back: w.ID}); code != 400 {
		t.Errorf("a look at one that somebody left: %d %s", code, text)
	}
	x.is(x.to, x.from)
}

// Who leaves a name while there is no connection leaves it for the phones too: the server hears it with
// the next one, also of an app that starts again.
func TestANameIsLeftWithoutAConnection(t *testing.T) {
	x := newRenaming(t)
	code, out := x.moves()
	if code != 200 || !out.Done {
		t.Fatalf("%d %+v", code, out)
	}
	x.is(x.to, x.from)
	f := &flaky{next: x.app.opt.Client.Transport}
	var tries atomic.Int32
	x.by(f, func(do string, came bool) error {
		if do == wire.MoveLeft && !came {
			tries.Add(1)
			return errors.New("no connection")
		}
		return nil
	})
	ok(t, x.app.LeaveName(out.ID))
	eventually(t, "it tries it again", func() bool { return tries.Load() > 1 })
	left := func() bool {
		return slices.ContainsFunc(x.state().Moves, func(m wire.Move) bool { return m.ID == out.ID && m.Over })
	}
	if left() || len(offered(t, x.app)) > 0 {
		t.Fatal("the test proves nothing")
	}
	x.stopApp()
	f.hook.Store(nil)
	x.boot()
	eventually(t, "the server hears it", left)
	eventually(t, "it is said once", func() bool {
		return !slices.ContainsFunc(x.app.Config().Went, func(w Went) bool { return w.Tell })
	})
}

// Whenever the app stops, the phone hears in the end what became of it, and that is true.
func TestAPhoneWhileTheAppStops(t *testing.T) {
	x := newRenaming(t)
	p := x.byPhone()
	for _, s := range moveSteps {
		p.waits()
		x.cuts(s.name)
		_, look, _ := p.looks(x.from, wire.Renaming{Name: filepath.Base(x.to)})
		id := store.NewID()
		if code, text := p.presses(id, x.from, wire.Renaming{Name: filepath.Base(x.to), Saw: look.Look}); code != 200 {
			t.Fatal(s.name, code, text)
		}
		eventually(t, "it stops after "+s.name, x.app.moves.isCut)
		told := slices.Index([]string{"server", "known begun", "mark gone", "forgotten"}, s.name) >= 0
		if w := p.wish(id); (w.Phase == wire.WishDone) != told || !told && w.Phase != wire.WishHeld {
			t.Errorf("while it stands still after %q: %+v", s.name, w)
		} else if held := slices.ContainsFunc(x.state().Moves, func(m wire.Move) bool { return m.ID == id && m.Held }); held == told {
			t.Errorf("after %q the state says of the hold: %v", s.name, held)
		}
		x.again()
		w := p.ends(id)
		if s.there {
			x.turnsRound()
		}
		if x.is(x.from, x.to); s.there != (w.Phase == wire.WishDone) || !s.there && w.Why != x.app.Config().Name+" stopped before it began." {
			t.Errorf("after %q: %+v", s.name, w)
		}
		if t.Failed() {
			t.FailNow()
		}
	}
}

// refuses checks that a phone hears before the press and after it why only the window can do this,
// also if it presses without a look, and that nothing changed.
func (p onPhone) refuses(what string, a *App, folder string, q wire.Renaming, why string) {
	p.t.Helper()
	want := "Do this in the Workmate window on " + a.Config().Name + ", because " + why
	was := asJSON(p.t, a.Config())
	code, look, text := p.looks(folder, q)
	if code != 200 || len(look.InWay) == 0 || look.InWay[0].What != wayWindow || !strings.HasPrefix(look.InWay[0].Text, want) {
		p.t.Errorf("%s, the look: %d %s", what, code, text)
	}
	for _, saw := range []string{look.Look, ""} {
		id := store.NewID()
		q.Saw = saw
		if code, text := p.presses(id, folder, q); code != 200 {
			p.t.Fatalf("%s: %d %s", what, code, text)
		}
		if w := p.ends(id); w.Phase != wire.WishNot || !strings.HasPrefix(w.Why, want) {
			p.t.Errorf("%s: %+v", what, w)
		}
	}
	if !there(folder) || q.Name != "" && there(filepath.Join(filepath.Dir(folder), q.Name)) || asJSON(p.t, a.Config()) != was {
		p.t.Errorf("%s: something changed", what)
	}
}

// Where a new name could change any rule, a phone cannot give it.
func TestWhatAPhoneCannotRename(t *testing.T) {
	quickShifts(t)
	x := newTwoApps(t)
	p := x.person(x.phone, x.pc)
	shop := filepath.Join(x.home, "shop")
	inner, deeper := folder(t, shop, "inner"), folder(t, shop, "inner", "deep", "er")
	name := wire.Renaming{Name: "store"}

	// The folder, one in it, and one deeper that is open for one repository: that would close.
	rules := x.pc.Config().Folders
	for _, at := range []string{shop, inner, deeper} {
		ok(t, x.pc.keep(func(c *Config) {
			c.Folders = rights.Clone(rules)
			if rights.Find(c.Folders, at) == nil {
				c.Folders = append(c.Folders, wire.Folder{Path: at})
			}
			rights.Find(c.Folders, at).OnlyFor = "me/shop"
		}))
		p.refuses("open: "+filepath.Base(at), x.pc, shop, name, filepath.Base(at)+" is open for one repository on GitHub")
	}
	ok(t, x.pc.keep(func(c *Config) { c.Folders = rights.Clone(rules) }))

	if w := p.renames(shop, name); w.Phase != wire.WishDone {
		t.Errorf("without those: %+v", w)
	}
}

// A change that nobody knows of today is made up here, for the folder and for one in it.
func TestAPhoneChangesNoRule(t *testing.T) {
	quickShifts(t)
	x := newTwoApps(t)
	p := x.person(x.phone, x.pc)
	shop := filepath.Join(x.home, "shop")
	t.Cleanup(func() { renameRules = rights.Rename })
	for what, change := range map[string]func(*wire.Folder){
		"more":              func(f *wire.Folder) { f.Direct = !f.Direct },
		"less":              func(f *wire.Folder) { f.Local = !f.Local },
		"a repository":      func(f *wire.Folder) { f.Repos = append(f.Repos, "me/other") },
		"who unlinked it":   func(f *wire.Folder) { f.LocalAround = !f.LocalAround },
		"a yes for good":    func(f *wire.Folder) { f.Always = map[string][]string{"c": {"git push"}} },
		"auto mode":         func(f *wire.Folder) { f.Off = map[string]wire.Off{"c": {By: "phone", At: 1}} },
		"the folder itself": func(f *wire.Folder) { f.Path += "2" },
	} {
		renameRules = func(list []wire.Folder, from, to string) []wire.Folder {
			out := rights.Rename(list, from, to)
			for i := range out {
				if rights.Within(to, out[i].Path) {
					change(&out[i])
				}
			}
			return out
		}
		p.refuses(what, x.pc, shop, wire.Renaming{Name: "store"}, "it would change what may be done in this folder")
	}

	// It shows only once nothing else can change any more: then all is let go again.
	n := 0
	renameRules = func(list []wire.Folder, from, to string) []wire.Folder {
		out := rights.Rename(list, from, to)
		if n++; n > 3 { // of the look, of the look of the press, and after the hold
			out[0].Direct = !out[0].Direct
		}
		return out
	}
	if w := p.renames(shop, wire.Renaming{Name: "store"}); w.Phase != wire.WishNot || !strings.Contains(w.Why, "it would change what may be done") || !there(shop) || n < 4 {
		t.Errorf("after the hold: %+v, %d", w, n)
	}
	renameRules = rights.Rename
	if w := p.renames(shop, wire.Renaming{Name: "store"}); w.Phase != wire.WishDone {
		t.Errorf("without a change: %+v", w)
	}
}

// A field that comes later has to be in the comparison too, or a new name could change it unseen.
func TestTheRulesAreComparedWhole(t *testing.T) {
	top := t.TempDir()
	list := []wire.Folder{{Path: top}, {Path: filepath.Join(top, "shop")}}
	t.Cleanup(func() { renameRules = rights.Rename })
	from, to := list[1].Path, filepath.Join(top, "store")
	if !sameRules(list, from, to) {
		t.Fatal("it is not the same without a change")
	}
	for f := range reflect.TypeFor[wire.Folder]().Fields() {
		renameRules = func(list []wire.Folder, from, to string) []wire.Folder {
			out := rights.Rename(list, from, to)
			x := reflect.ValueOf(&out[1]).Elem().FieldByIndex(f.Index)
			switch x.Kind() {
			case reflect.Bool:
				x.SetBool(!x.Bool())
			case reflect.String:
				x.SetString(x.String() + "2")
			case reflect.Slice:
				x.Set(reflect.MakeSlice(x.Type(), 1, 1))
			case reflect.Map:
				x.Set(reflect.MakeMap(x.Type()))
				v := reflect.New(x.Type().Elem()).Elem()
				if v.Kind() == reflect.Map { // of an account, one thing in it
					v.Set(reflect.MakeMap(v.Type()))
					v.SetMapIndex(reflect.ValueOf("x"), reflect.Zero(v.Type().Elem()))
				} else if v.Kind() == reflect.Slice {
					v.Set(reflect.MakeSlice(v.Type(), 1, 1))
				}
				x.SetMapIndex(reflect.ValueOf("c"), v)
			default:
				t.Fatalf("%s is a %s, which this test does not know", f.Name, x.Kind())
			}
			return out
		}
		if sameRules(list, from, to) {
			t.Errorf("%s can change unseen", f.Name)
		}
	}
}

// Another computer has the name: what is kept for that would count here too. But a folder that gets
// its old name back gives back what the other one lost.
func TestAPhoneAndTheNamesOfAnotherComputer(t *testing.T) {
	quickShifts(t)
	x := newTwoApps(t)
	p := x.person(x.phone, x.pc)
	shop, now := filepath.Join(x.home, "shop"), filepath.Join(x.home, "store")
	theirs := x.files(x.there)
	ok(t, x.laptop.LinkFolder(folder(t, x.there, "taken")))
	eventually(t, "the server knows it", func() bool { return len(x.pc.LookAtMove(t.Context(), shop, "", "taken", false).Joined) > 0 })
	p.refuses("a folder elsewhere", x.pc, shop, wire.Renaming{Name: "taken"}, "there is a folder with the name taken already")
	x.writes(wire.Note{Kind: wire.MemoryNote, Folder: "work/left", Name: "size", About: "the size", Text: "small"})
	p.refuses("a note from before", x.pc, shop, wire.Renaming{Name: "left"}, "there is a folder with the name left already")

	// The phone said by name what the laptop loses. Without that it is asked first.
	id := store.NewID()
	if code, text := p.presses(id, shop, wire.Renaming{Name: "store"}); code != 200 {
		t.Fatal(code, text)
	}
	if w := p.ends(id); w.Phase != wire.WishNot || !w.More || !there(shop) {
		t.Errorf("without a look: %+v", w)
	}
	w := p.renames(shop, wire.Renaming{Name: "store"})
	if w.Phase != wire.WishDone || !there(now) || there(shop) {
		t.Fatalf("%+v", w)
	}
	x.drafts(x.laptop, 0)
	x.same("on the other computer", filepath.Join(x.there, "shop"), sub(theirs, filepath.Join(x.there, "shop")))

	// Something new under the old name would count here.
	x.writes(wire.Note{Kind: wire.MemoryNote, Folder: "work/shop", Name: "smell", About: "the smell", Text: "of bread"})
	p.refuses("putting back over a new note", x.pc, now, wire.Renaming{Back: w.ID}, "there is a folder with the name shop already")
	for _, n := range x.all() {
		if n.Name == "smell" {
			was := n.N
			n.Gone, n.Text = true, ""
			if code, text := x.do(x.phone, "POST", "/api/notes", wire.NoteChange{Note: n, Was: was}, nil); code != 200 {
				t.Fatal(code, text)
			}
		}
	}
	if w := p.renames(now, wire.Renaming{Back: w.ID}); w.Phase != wire.WishDone || !there(shop) || there(now) {
		t.Errorf("%+v", w)
	}
	x.drafts(x.laptop, 0)
	x.same("on the other computer, after it was put back", filepath.Join(x.there, "shop"), sub(theirs, filepath.Join(x.there, "shop")))

	// A name for which a tool is on is no reason to refuse: that tool waits in the folder, as all do that
	// a phone gave a name.
	tools, tooled := filepath.Join(x.dir, "tools"), filepath.Join(x.home, "tooled")
	ok(t, os.MkdirAll(tools, 0o700))
	ok(t, os.WriteFile(filepath.Join(tools, "rules.json"), []byte(`{"version": 2, "tools": [{"id": "atool", "name": "Notes", "short": "notes", "address": "https://notes.example/mcp", "folders": ["work/tooled"]}]}`), 0o600))
	x.open()
	p.waits()
	if look := x.pc.LookAtMove(t.Context(), shop, "", "tooled", false); len(look.Tools) != 1 || look.Tools[0].Name != "Notes" {
		t.Errorf("the look: %+v", look.Tools)
	}
	if w := p.renames(shop, wire.Renaming{Name: "tooled"}); w.Phase != wire.WishDone || !there(tooled) {
		t.Fatalf("a name with a tool: %+v", w)
	}
	if ids := x.pc.Config().ByPhone[tooled]; ids["atool"] != -1 {
		t.Errorf("the tool does not wait: %+v", ids)
	}
	if ids, is := x.pc.toolHalf().Made["work/tooled"]; !is || ids["atool"] != -1 {
		t.Errorf("no session there has to wait for it: %+v", ids)
	}
}

// sub keeps the files in one folder.
func sub(all map[string]string, top string) map[string]string {
	out := map[string]string{}
	for p, s := range all {
		if within(top, p) {
			out[p] = s
		}
	}
	return out
}

// The press goes by the look that the phone had, and not by an older one.
func TestAPhoneWithAnOldLook(t *testing.T) {
	quickShifts(t)
	x := newTwoApps(t)
	p := x.person(x.phone, x.pc)
	shop := filepath.Join(x.home, "shop")
	for _, f := range x.laptop.Config().Folders {
		ok(t, x.laptop.ChangeHere(wire.Change{Folder: f.Path, What: wire.Link, To: wire.No}))
	}
	name := wire.Renaming{Name: "store"}
	eventually(t, "nobody else has it", func() bool { _, look, _ := p.looks(shop, name); return len(look.Others) == 0 })
	_, old, _ := p.looks(shop, name)
	_, other, _ := p.looks(filepath.Join(x.home, "shopping"), name)
	ok(t, x.laptop.LinkFolder(x.there)) // the name goes by the outer one
	ok(t, x.laptop.LinkFolder(filepath.Join(x.there, "shop")))
	eventually(t, "the other one has it", func() bool { _, look, _ := p.looks(shop, name); return len(look.Others) > 0 })
	for what, saw := range map[string]string{"an old look": old.Look, "a look at another folder": other.Look, "a look that nobody had": "unknown"} {
		id := store.NewID()
		if code, text := p.presses(id, shop, wire.Renaming{Name: "store", Saw: saw}); code != 200 {
			t.Fatal(code, text)
		}
		if w := p.ends(id); w.Phase != wire.WishNot || !w.More || !there(shop) {
			t.Errorf("%s: %+v", what, w)
		}
	}
	if w := p.renames(shop, name); w.Phase != wire.WishDone {
		t.Errorf("after a new look: %+v", w)
	}
}

// A command that the server took back, or that nobody asked, changes nothing. Neither does one with a
// path in the name, whoever sends it.
func TestARenameThatNobodyAsked(t *testing.T) {
	x := newRenaming(t)
	was := asJSON(t, x.app.Config())
	for _, q := range []wire.Renaming{{Name: "job"}, {Name: "../job"}, {Name: ".."}, {Name: filepath.Join(x.dir, "job")}, {Name: `part\job`}, {Back: "unknown"}, {}, {Name: "job", Back: "unknown"}} {
		x.app.renamesForPhone(t.Context(), wire.Command{Type: wire.Rename, ID: store.NewID(), Folder: x.from, Rename: &q})
		x.app.renamesForPhone(t.Context(), wire.Command{Type: wire.Rename, Folder: x.from, Rename: &q})
	}
	if x.is(x.from, x.to); asJSON(t, x.app.Config()) != was {
		t.Error("the setup is another one")
	}
	// One that gave a folder another place is a move, and those are only put back in the window.
	ok(t, x.app.keep(func(c *Config) {
		c.Went = append(c.Went, Went{ID: "moved", From: filepath.Join(x.dir, "other", "place"), To: x.from, At: 5})
	}))
	if look, err := x.app.LookAtBack(t.Context(), "moved"); err != nil || len(x.app.onlyHere(look, "moved")) == 0 {
		t.Errorf("%+v %v", look, err)
	}
	x.app.renamesForPhone(t.Context(), wire.Command{Type: wire.Rename, ID: store.NewID(), Folder: x.from, Rename: &wire.Renaming{Back: "moved"}})
	if !there(x.from) || there(filepath.Join(x.dir, "place")) {
		t.Error("it went")
	}
}

// Something is in the way: a session at work, a name that is taken, and a file that another program
// has open. The phone hears it before the press and after it.
func TestWhatKeepsAFolderFromAPhone(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	quickShifts(t)
	at := filepath.Join(u.keeper.dir, "work")
	p := u.person(u.phone, u.app)
	id := u.starts("run slow a")
	u.until("ran", "slow a")
	_, look, _ := p.looks(at, wire.Renaming{Name: "job"})
	if got := rows(look.ToMove); !slices.Equal(got, []string{"session " + id}) {
		t.Errorf("at work: %q", got)
	}
	press := func(name, want string) {
		t.Helper()
		id := store.NewID()
		if code, text := p.presses(id, at, wire.Renaming{Name: name, Saw: look.Look}); code != 200 {
			t.Fatal(code, text)
		}
		if w := p.ends(id); w.Phase != wire.WishNot || w.More || !strings.Contains(w.Why, want) || !there(at) {
			t.Errorf("%s: %+v", want, w)
		}
	}
	press("job", "This session is at work in it")
	u.lets("a")
	u.idle(id)
	eventually(t, "nothing is in the way", func() bool { _, look, _ = p.looks(at, wire.Renaming{Name: "job"}); return len(look.InWay) == 0 })

	taken := folder(t, u.keeper.dir, "taken")
	write(t, "of another one", taken, "a.txt")
	press("taken", errTaken.Error())
	if b, err := os.ReadFile(filepath.Join(taken, "a.txt")); err != nil || string(b) != "of another one" {
		t.Errorf("%q %v", b, err)
	}
	if runtime.GOOS == "windows" {
		write(t, "x", at, "open.txt")
		f, err := os.Open(filepath.Join(at, "open.txt"))
		ok(t, err)
		press("job", "Another program on "+u.app.Config().Name+" has a file open in it. Nothing changed. Close it there, and try again.")
		f.Close()
	}
	if w := p.renames(at, wire.Renaming{Name: "job"}); w.Phase != wire.WishDone {
		t.Errorf("after that: %+v", w)
	}
}

// A phone and the window press at the same moment, each for another name. One of them gets it, and
// the other one hears that nothing changed by its press.
func TestAPhoneAndTheWindowAtOnce(t *testing.T) {
	quickShifts(t)
	x := newTwoApps(t)
	p := x.person(x.phone, x.pc)
	at := filepath.Join(x.home, "shop")
	for i, first := range []string{"phone", "window", "both"} {
		phoneName, windowName := "p"+string(rune('0'+i)), "w"+string(rune('0'+i))
		_, look, _ := p.looks(at, wire.Renaming{Name: phoneName})
		saw := x.pc.LookAtMove(t.Context(), at, "", windowName, false)
		if first == "phone" { // the window comes while the server holds the folder for the phone
			x.pc.moves.step = func(step string) error {
				if step == "held" {
					var out Moved
					if code, text := inWindow(x.pc, "POST", "/app/folder/move", map[string]any{"path": at, "name": windowName, "saw": saw}, &out); code != 409 || out.Done {
						t.Errorf("the window, second: %d %s", code, text)
					}
				}
				return nil
			}
		}
		id, code := store.NewID(), 0
		press := func() {
			code, text := p.presses(id, at, wire.Renaming{Name: phoneName, Saw: look.Look})
			if code != 200 && code != 409 {
				t.Errorf("the phone: %d %s", code, text)
			}
		}
		if first == "window" {
			x.pc.moves.step = func(step string) error {
				if step == "held" { // the server knows it already
					press()
				}
				return nil
			}
		}
		if first == "phone" {
			press()
		} else {
			if first == "both" {
				go press()
			}
			code, _ = inWindow(x.pc, "POST", "/app/folder/move", map[string]any{"path": at, "name": windowName, "saw": saw}, nil)
		}
		won := 0
		eventually(t, "one of them has it", func() bool {
			w := p.wish(id)
			return w.Phase != wire.WishAsked && w.Phase != wire.WishHeld && (w.Phase != "" || code == 200)
		})
		x.pc.moves.step = nil
		for name, mine := range map[string]bool{phoneName: p.wish(id).Phase == wire.WishDone, windowName: code == 200} {
			if is := there(filepath.Join(x.home, name)); is != mine {
				t.Errorf("%s first: %s is there: %v, and it was said: %v", first, name, is, mine)
			} else if is {
				won++
				at = filepath.Join(x.home, name)
			}
		}
		if won != 1 {
			t.Fatalf("%s first: %d of them have it", first, won)
		}
	}
}

// No tool of an agent leads to it, and the app takes the word only from the server.
func TestNoAgentAsksAnotherName(t *testing.T) {
	x := newTwoApps(t)
	p := x.person(x.phone, x.pc)
	shop := filepath.Join(x.home, "shop")
	for _, who := range []string{"pc", "laptop", "stranger"} { // the key of the app is with the app alone
		q := onPhone{x.network, &http.Client{Transport: peer{who, x.url}}, p.pc}
		if code, text := q.presses(store.NewID(), shop, wire.Renaming{Name: "store"}); code != 403 {
			t.Errorf("%s: %d %s", who, code, text)
		}
		if code, _, text := q.looks(shop, wire.Renaming{Name: "store"}); code != 403 {
			t.Errorf("%s looks: %d %s", who, code, text)
		}
	}
	// By the window of another computer, and that of this one: it signs as its app.
	for _, a := range []*App{x.pc, x.laptop} {
		if code, text := inWindow(a, "POST", "/api/folders/rename", map[string]string{"id": store.NewID(), "computer": p.pc, "folder": shop, "name": "store"}, nil); code != 403 {
			t.Errorf("a window: %d %s", code, text)
		}
	}
	if !there(shop) || len(liveState(t, x.phone).Wishes) > 0 {
		t.Error("something changed")
	}
}
