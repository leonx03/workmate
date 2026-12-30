package app

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// offered is what the window has to put back.
func offered(t *testing.T, a *App) []CanGoBack {
	t.Helper()
	var st struct{ Renamed []CanGoBack }
	if code, text := inWindow(a, "GET", "/app/status", nil, &st); code != 200 {
		t.Fatal(code, text)
	}
	return st.Renamed
}

// goesBack looks at it and does it, as the page will, and gives the outcome of the second.
func goesBack(t *testing.T, a *App, id string) (code int, out Moved, text string) {
	t.Helper()
	var look ToMove
	seen, why := inWindow(a, "GET", "/app/folder/move?back="+id, nil, &look)
	code, text = inWindow(a, "POST", "/app/folder/move", map[string]any{"back": id, "saw": look}, &out)
	if seen == 200 && !slices.Equal(rows(look), rows(out.ToMove)) || seen != 200 && (seen != code || why != text) {
		t.Errorf("the look says %d %q, and then it is %d %q", seen, rows(look), code, rows(out.ToMove))
	}
	return code, out, text
}

// back puts the last one back.
func (x *renaming) back() (int, Moved) {
	x.t.Helper()
	list := offered(x.t, x.app)
	if len(list) != 1 || list[0].Path != x.to || list[0].Name != filepath.Base(x.from) || list[0].At == 0 {
		x.t.Fatalf("to put back are %+v", list)
	}
	code, out, _ := goesBack(x.t, x.app, list[0].ID)
	return code, out
}

// Twice there and back, with rules that a person changed in between: those stay.
func TestAFolderGetsItsOldNameBack(t *testing.T) {
	x := newRenaming(t)
	x.less = true
	for i, what := range []string{wire.Net, wire.Push} {
		if code, out := x.moves(); code != 200 || !out.Done {
			t.Fatalf("%d %+v", code, out)
		}
		x.is(x.to, x.from)
		x.goesOnIn(x.to, 2*i+1)
		for _, folder := range []string{x.to, filepath.Join(x.to, "part", "deep")} {
			ok(t, x.app.ChangeHere(wire.Change{Folder: folder, Account: "c", What: what, To: wire.No}))
		}
		was := rights.Rename(x.app.Config().Folders, x.to, x.from)
		if code, out := x.back(); code != 200 || !out.Done || out.To != x.from || out.Waits != "" || len(out.Mends) > 0 {
			t.Fatalf("back: %d %+v", code, out)
		}
		x.is(x.from, x.to)
		now := x.app.Config().Folders
		for i := range now { // what it kept there was written in it, and that goes away again
			if x.keep {
				was[i].Set, now[i].Set = nil, nil
			}
		}
		if !rights.Same(was, now) || rights.Find(now, x.from).Who["c"].Net != wire.No {
			t.Errorf("the rules are %s\nand were %s", asText(now, ""), asText(was, ""))
		}
		x.goesOnIn(x.from, 2*i+2)
		if list := offered(t, x.app); len(list) > 0 {
			t.Errorf("what was put back can be put back: %+v", list)
		}
	}
	x.again()
	x.is(x.from, x.to)
	if list := offered(t, x.app); len(list) > 0 {
		t.Errorf("after a new start: %+v", list)
	}

	// A person can also leave it.
	x.moves()
	id := offered(t, x.app)[0].ID
	if code, text := inWindow(x.app, "POST", "/app/folder/move/leave", map[string]string{"id": id}, nil); code != 204 {
		t.Fatal(code, text)
	}
	if list := offered(t, x.app); len(list) > 0 {
		t.Errorf("a person left it, and still there is %+v", list)
	}
	if code, _, text := goesBack(t, x.app, id); code != 409 || !strings.Contains(text, "cannot be put back any more") || !there(x.to) {
		t.Errorf("after that: %d %s", code, text)
	}
}

// Whenever the app stops while it puts one back, all is together at one place after the next start.
func TestPuttingBackThatStops(t *testing.T) {
	x := newRenaming(t)
	if code, _ := x.moves(); code != 200 {
		t.Fatal(code)
	}
	for _, s := range moveSteps {
		if x.outer && !slices.Contains([]string{"rules", "renamed", "works", "setup", "there", "server"}, s.name) {
			continue // the others are the same with a folder around it
		}
		x.cuts(s.name)
		if code, _ := x.back(); code == 200 {
			t.Fatalf("after %q it did not stop", s.name)
		}
		if there(x.from) != s.there || there(x.to) == s.there {
			t.Fatalf("after %q the folder is at another place than it should be", s.name)
		}
		x.again()
		at, not := x.to, x.from
		if s.there {
			at, not = not, at
		}
		if x.is(at, not); t.Failed() {
			t.Fatalf("after %q", s.name)
		}
		if n := len(offered(t, x.app)); n != map[bool]int{false: 1, true: 0}[s.there] {
			t.Fatalf("after %q there are %d to put back", s.name, n)
		}
		if s.there { // once more there
			if code, out := x.moves(); code != 200 || !out.Done {
				t.Fatalf("%d %+v", code, out)
			}
		}
	}
	x.goesOnIn(x.to, 1)
}

// What can be in the way of it, each with what to do. Nothing changes then.
func TestWhatIsInTheWayOfPuttingBack(t *testing.T) {
	x := newRenaming(t)
	x.moves()
	x.is(x.to, x.from)
	stays := func(when, row, says string) {
		t.Helper()
		id := offered(t, x.app)[0].ID
		code, out, _ := goesBack(t, x.app, id)
		if code != 409 || out.Done || !slices.Equal(rows(out.ToMove), []string{row}) || !strings.Contains(out.InWay[0].Text, says) || !there(filepath.Join(x.to, "a.txt")) {
			t.Errorf("%s: %d %q", when, code, out.InWay)
		}
	}
	folder(t, x.from)
	stays("the old place is taken", "new "+x.from, "something else at its old place now: "+x.from)
	ok(t, os.Remove(x.from))

	// Somebody wrote another text under the old name meanwhile. Nothing is written over.
	x.writes(wire.Note{Kind: wire.Instructions, Folder: x.called(x.from), Text: "be strict"})
	stays("another text", "note", "There are other instructions for "+x.called(x.from)+" already")
	texts := map[string]string{}
	for _, n := range x.notes() {
		if n.Kind == wire.Instructions && !n.Gone {
			texts[n.Folder] = n.Text
		}
	}
	if texts[x.called(x.from)] != "be strict" || texts[x.called(x.to)] != "be kind" {
		t.Errorf("the texts are %q", texts)
	}
	for _, n := range x.notes() {
		if n.Folder == x.called(x.from) && !n.Gone {
			if code, text := x.do(x.phone, "POST", "/api/notes", wire.NoteChange{Note: wire.Note{Kind: n.Kind, Folder: n.Folder, Gone: true}, Was: n.N}, nil); code != 200 {
				t.Fatal(code, text)
			}
		}
	}

	// A session at work keeps it.
	x.say("a command")
	eventually(t, "it asks", func() bool { return x.count(wire.Ask) == 1 })
	stays("a session at work", "session "+x.id, "at work")
	x.app.halt(x.id)
	x.app.opt.Agent.End(x.id, "a person stopped it")
	eventually(t, "nothing is in the way", func() bool {
		look, err := x.app.LookAtBack(t.Context(), offered(t, x.app)[0].ID)
		return err == nil && len(look.InWay) == 0
	})

	// The folder was deleted. Once it is back it can still get its name.
	id := offered(t, x.app)[0].ID
	ok(t, x.app.DeleteFolder(t.Context(), x.to, nil))
	if list := offered(t, x.app); len(list) > 0 {
		t.Errorf("deleted: %+v", list)
	}
	if code, _, text := goesBack(t, x.app, id); code != 409 || !strings.Contains(text, "was deleted") {
		t.Errorf("deleted: %d %s", code, text)
	}
	bin := x.app.Config().Deleted
	_, err := x.app.PutBack(bin[len(bin)-1].ID)
	ok(t, err)
	x.seenWork = x.seen(x.to)
	if code, out := x.back(); code != 200 || !out.Done {
		t.Fatalf("%d %+v", code, out)
	}
	if there(x.to) || !there(filepath.Join(x.from, "a.txt")) {
		t.Error("it is not back")
	}
	x.sameWork(x.from)
}

// The folder around it can have another name by then, or be gone.
func TestPuttingBackInAFolderThatMoved(t *testing.T) {
	x := newTwoApps(t)
	a := x.pc
	moves := func(path, name string) string {
		t.Helper()
		x.drafts(a, 0) // it follows what was written
		var out Moved
		if code, text := looksAndMoves(t, a, path, name, &out); code != 200 || !out.Done {
			t.Fatal(code, text)
		}
		return out.ID
	}
	outer := filepath.Join(filepath.Dir(x.home), "Jobs")
	inner := moves(filepath.Join(x.home, "shop"), "store")
	moves(x.home, "Jobs")
	list := offered(t, a)
	if len(list) != 2 || list[0].ID != inner || list[0].Path != filepath.Join(outer, "store") || list[0].Name != "shop" {
		t.Fatalf("%+v", list)
	}
	parked := outer + "-parked"
	ok(t, os.Rename(outer, parked))
	if code, out, _ := goesBack(t, a, inner); code != 409 || len(out.InWay) != 1 || !strings.Contains(out.InWay[0].Text, "The folder that it is in was not found on this computer: "+outer) {
		t.Errorf("the folder around it is gone: %d %+v", code, out)
	}
	ok(t, os.Rename(parked, outer))
	if code, out, text := goesBack(t, a, inner); code != 200 || !out.Done || !there(filepath.Join(outer, "shop")) || there(filepath.Join(outer, "store")) {
		t.Fatal(code, text)
	}
	// With another name again, the first one is over.
	first := moves(filepath.Join(outer, "shop"), "store")
	moves(filepath.Join(outer, "store"), "depot")
	if code, _, text := goesBack(t, a, first); code != 409 || !strings.Contains(text, "another name again") {
		t.Errorf("%d %s", code, text)
	}
	// And so it is once the folder was removed for good, also if a new one comes there.
	for _, c := range offered(t, a) {
		if c.Name == "store" {
			first = c.ID
		}
	}
	ok(t, a.DeleteFolder(t.Context(), filepath.Join(outer, "depot"), nil))
	ok(t, a.RemoveDeleted(a.DeletedFolders()[0].ID))
	folder(t, outer, "depot")
	if code, _, text := goesBack(t, a, first); code != 409 || !strings.Contains(text, "cannot be put back any more") {
		t.Errorf("a new folder in its place: %d %s", code, text)
	}
}

// After it the other computer has all of it again, and in between it lost no file. It can be away
// the whole time. What it had under the new name already stays there.
func TestTheOtherComputerHasItAgain(t *testing.T) {
	for _, c := range []struct {
		name      string
		off, both bool
	}{{"on", false, false}, {"off meanwhile", true, false}, {"with the new name too", false, true}} {
		t.Run(c.name, func(t *testing.T) {
			x := newTwoApps(t)
			shop, store, theirs := filepath.Join(x.home, "shop"), x.storeOf(x.home), x.storeOf(x.there)
			name := map[bool]string{false: "work/store", true: "work/shopping/shop"}[movesElsewhere]
			if c.both {
				ok(t, x.laptop.LinkFolder(folder(t, theirs)))
				x.writes(wire.Note{Kind: wire.Instructions, Folder: name, Text: "be kind"}) // the same as in shop
				x.writes(wire.Note{Kind: wire.MemoryNote, Folder: name, Name: "size", About: "the size", Text: "large"})
			}
			x.drafts(x.pc, 0)
			x.drafts(x.laptop, 0)
			mine, before := x.files(shop), x.files(x.there)
			notes := func() (out []string) {
				for _, n := range x.all() {
					if !n.Gone {
						out = append(out, strings.Join([]string{n.Folder, n.Kind, n.Name, n.About, n.Text}, "|"))
					}
				}
				slices.Sort(out)
				return out
			}
			was := notes()
			if c.off {
				x.stop()
			}
			var out Moved
			if code, text := looksAndGoes(t, x.pc, shop, store, &out); code != 200 || !out.Done {
				t.Fatal(code, text)
			}
			x.drafts(x.pc, 0)
			if !c.off {
				x.drafts(x.laptop, 0)
				if !c.both { // else its store has the files of both now
					x.same("in between", x.there, before)
				}
			}
			var look ToMove
			if code, text := inWindow(x.pc, "GET", "/app/folder/move?back="+out.ID, nil, &look); code != 200 {
				t.Fatal(code, text)
			}
			if stays := []wire.Stays{{Kind: wire.MemoryNote, Name: "size", Folder: name}}; c.both != slices.Equal(look.Stays, stays) || !c.both && len(look.Stays) > 0 {
				t.Errorf("the look says that %+v stays", look.Stays)
			}
			if code, out, text := goesBack(t, x.pc, out.ID); code != 200 || !out.Done || out.Along.Instructions != map[bool]int{false: 1, true: 0}[c.both] {
				t.Fatal(code, text)
			}
			if c.off {
				x.again()
			}
			// What stayed under the other name was a file here too. No file goes without a person, so it asks.
			x.drafts(x.pc, map[bool]int{false: 0, true: 1}[c.both])
			x.drafts(x.laptop, 0)
			if c.both { // its store keeps the files of both
				now := x.files(x.there)
				for p, is := range before {
					if now[p] != is && !strings.HasSuffix(is, "a folder") {
						t.Errorf("%s is %q, was %q", p, now[p], is)
					}
				}
			} else {
				x.same("after it", x.there, before)
			}
			if now := notes(); !slices.Equal(now, was) {
				t.Errorf("the notes are\n%s\nand were\n%s", strings.Join(now, "\n"), strings.Join(was, "\n"))
			}
			if now := x.files(shop); !c.both && len(now) != len(mine) || there(store) {
				t.Errorf("here are %v, and there were %v", now, mine)
			}
		})
	}
}

// The rules of an earlier setup come on the folder as it is called now, after one new name and after
// two, and those of something that had the new name before do not.
func TestAnEarlierSetupFollowsTheNames(t *testing.T) {
	x := newTwoApps(t)
	a := x.pc
	at := func(parts ...string) string { return filepath.Join(append([]string{x.home}, parts...)...) }
	who := a.Config().Accounts[0].ID
	set := func(folder, what, to string) int64 {
		t.Helper()
		ok(t, a.ChangeHere(wire.Change{Folder: folder, Account: who, What: what, To: to}))
		return a.History(1)[0].At
	}
	moves := func(path, name string) {
		t.Helper()
		time.Sleep(2 * time.Millisecond) // no two changes at the same moment
		x.drafts(a, 0)
		var out Moved
		if code, text := looksAndMoves(t, a, path, name, &out); code != 200 || !out.Done {
			t.Fatal(code, text)
		}
	}
	push := func(path string) string {
		f := rights.Find(a.Config().Folders, path)
		if f == nil {
			return "none"
		}
		return f.Who[who].Push
	}
	// An old folder has the name that shop gets later, with more rights than that ever had.
	ok(t, a.LinkFolder(folder(t, at("store"))))
	set(at("store"), wire.Push, wire.Yes)
	set(at("shop"), wire.Push, wire.No)
	first := set(at("shop"), wire.Net, wire.No) // before this one shop has no push, and store has it
	ok(t, a.ChangeHere(wire.Change{Folder: at("store"), What: wire.Link, To: wire.No}))
	ok(t, os.RemoveAll(at("store")))
	moves(at("shop"), "store")
	set(at("store"), wire.Push, wire.Yes)
	second := set(at("store"), wire.Net, wire.Yes) // before this one store has push, and no net
	moves(at("store"), "depot")
	last := set(at("depot"), wire.Push, wire.Asks)

	for _, c := range []struct {
		when      string
		at        int64
		push, net string
	}{{"before both", first, wire.No, wire.Asks}, {"between them", second, wire.Yes, wire.No}, {"after both", last, wire.Yes, wire.Yes}} {
		ok(t, a.Restore(c.at))
		if got := push(at("depot")); got != c.push || rights.Find(a.Config().Folders, at("depot")).Who[who].Net != c.net {
			t.Errorf("%s: push is %s, not %s: %+v", c.when, got, c.push, rights.Find(a.Config().Folders, at("depot")).Who[who])
		}
		if push(at("shop")) != "none" || push(at("store")) != "none" || push(at("shopping")) == "none" {
			t.Errorf("%s: the folders are %s", c.when, asText(a.Config().Folders, ""))
		}
	}
	// If the list was lost, nobody knows on which folder the rules belong. Then nothing changes.
	was := a.Config().Folders
	a.keep(func(c *Config) { c.Went = nil })
	for _, at := range []int64{first, second} {
		if err := a.Restore(at); err == nil || !strings.Contains(err.Error(), "does not know any more") || !rights.Same(was, a.Config().Folders) {
			t.Errorf("%v", err)
		}
	}
}

// A setup that was written while a folder was on its way has it once, and follows it too.
func TestAnEarlierSetupFromTheMiddleOfAMove(t *testing.T) {
	x := newRenaming(t)
	x.less = true
	x.cuts("renamed")
	x.moves()
	x.stopApp()
	parked := filepath.Join(x.dir, "parked")
	ok(t, os.Rename(x.to, parked))
	x.boot()
	ok(t, x.app.ChangeHere(wire.Change{Folder: x.to, Account: "c", What: wire.Net, To: wire.No}))
	h := x.app.History(1)[0]
	for _, f := range h.Before {
		if rights.Within(x.to, f.Path) {
			t.Errorf("the setup has the folder twice: %s", f.Path)
		}
	}
	ok(t, os.Rename(parked, x.to))
	x.is(x.to, x.from)
	ok(t, x.app.Restore(h.At))
	if f := rights.Find(x.app.Config().Folders, x.to); f == nil || f.Who["c"].Net != wire.Asks || rights.Find(x.app.Config().Folders, x.from) != nil {
		t.Errorf("the rules are %s", asText(x.app.Config().Folders, ""))
	}
}

// What was open for one repository closes with a new name, and stays closed: when that is put back,
// with an earlier setup from when it was open, and for a deleted folder in it.
func TestPuttingBackOpensNothing(t *testing.T) {
	for _, how := range []string{"put back", "an earlier setup", "both", "a deleted folder", "a deleted folder in it"} {
		t.Run(strings.ReplaceAll(how, " ", "-"), func(t *testing.T) {
			x := newLone(t)
			a := x.a
			x.a.works.change("other", func(w *work) { w.Active = 1 })
			ok(t, a.ChangeHere(wire.Change{Folder: x.shop, Account: "o", What: wire.Net, To: wire.No}))
			open := a.History(1)[0] // it was open before this one
			if f := rights.Find(open.Before, x.shop); f == nil || !rights.IsOnly(f) {
				t.Fatalf("the test proves nothing: %+v", f)
			}
			from := x.shop
			if how == "a deleted folder in it" {
				from = x.root
			}
			if strings.HasPrefix(how, "a deleted") {
				ok(t, a.DeleteFolder(t.Context(), x.shop, nil))
			}
			to := from + "-new"
			// Only what the app does with its own part: this one has no server.
			at := int64(1000)
			goes := func(from, to, back string) {
				t.Helper()
				at++
				if from != x.shop && from != x.shop+"-new" || !strings.HasPrefix(how, "a deleted") {
					ok(t, os.Rename(from, to))
				}
				s := shift{ID: "one" + back, From: from, To: to, At: at, Back: back}
				ok(t, a.keep(func(c *Config) { *c = rebaseConfig(from, to, *c); c.Went = s.wentIn(c.Went) }))
				x.shop = rights.Rebase(from, to, x.shop)
				x.root = rights.Rebase(from, to, x.root)
				x.other, x.beside, x.was = rights.Rebase(from, to, x.other), rights.Rebase(from, to, x.beside), rights.Rename(x.was, from, to)
				x.sessions()
			}
			goes(from, to, "")
			closed := func(when string) {
				t.Helper()
				if f := x.rules(); f == nil || !f.Local || f.OnlyFor != "me/shop" {
					t.Errorf("%s: %+v", when, f)
				}
				x.refuses(when, false)
			}
			if strings.HasPrefix(how, "a deleted") {
				if how == "a deleted folder in it" {
					d := a.DeletedFolders()[0]
					if d.Path != filepath.Join(to, "shop") || !within(to, d.Dir) {
						t.Fatalf("it is at %+v", d)
					}
				}
				if how == "a deleted folder in it" {
					goes(to, from, "one")
					goes(from, to, "")
				} else {
					goes(to, from, "one")
				}
				_, err := a.PutBack(a.DeletedFolders()[0].ID)
				ok(t, err)
				if !there(filepath.Join(x.shop, ".git")) {
					t.Fatalf("it is not at %s", x.shop)
				}
				closed(how)
				return
			}
			closed("with its new name")
			if how != "put back" {
				ok(t, a.Restore(open.At))
				closed("with the setup of when it was open")
			}
			if how != "an earlier setup" {
				goes(to, from, "one")
				closed("with its old name again")
			}
		})
	}
}

// A deleted folder comes back in the folder that got another name since, with its rules, and also after
// that name was put back.
func TestADeletedFolderComesBackInOneThatGotAnotherName(t *testing.T) {
	x := newRenaming(t)
	x.moves()
	x.is(x.to, x.from)
	d := x.app.DeletedFolders()[0]
	got, err := x.app.PutBack(d.ID)
	if ok(t, err); got.Path != filepath.Join(x.to, "part", "old") || !there(filepath.Join(got.Path, "d.txt")) || there(x.from) {
		t.Fatalf("%+v", got)
	}
	if s := gitIn(t, got.Path, "status", "--porcelain=v1"); !strings.Contains(s, "AM c.txt") && !strings.Contains(s, "MM c.txt") {
		t.Errorf("its work is %q", s)
	}
	ok(t, x.app.DeleteFolder(t.Context(), got.Path, nil))
	if code, out := x.back(); code != 200 || !out.Done {
		t.Fatalf("%d %+v", code, out)
	}
	got, err = x.app.PutBack(x.app.DeletedFolders()[0].ID)
	if ok(t, err); got.Path != filepath.Join(x.from, "part", "old") || !there(filepath.Join(got.Path, "d.txt")) || there(x.to) {
		t.Errorf("%+v", got)
	}
}

// Only the window of this computer can ask it, and not while a session has the mouse.
func TestWhoMayPutBack(t *testing.T) {
	x := newTwoApps(t)
	var out Moved
	looksAndMoves(t, x.pc, filepath.Join(x.home, "shop"), "store", &out)
	if !out.Done {
		t.Fatalf("%+v", out)
	}
	asks := []struct {
		method, path string
		body         any
	}{{"GET", "/app/folder/move?back=" + out.ID, nil}, {"POST", "/app/folder/move", map[string]string{"back": out.ID}}, {"POST", "/app/folder/move/leave", map[string]string{"id": out.ID}}}
	for _, name := range []string{"phone", "pc", "laptop", "stranger"} {
		for _, q := range asks {
			for _, before := range []string{"", "/api"} {
				var x2 any
				code, text := x.do(&http.Client{Transport: peer{name, x.url}}, q.method, before+q.path, q.body, &x2)
				if x2 != nil && code < 300 {
					t.Errorf("%s, %s %s: %d %s", name, q.method, before+q.path, code, text)
				}
			}
		}
	}
	x.pc.guard(1)
	for _, q := range asks {
		if code, text := inWindow(x.pc, q.method, q.path, q.body, nil); code != 403 {
			t.Errorf("while a session has the mouse, %s %s: %d %s", q.method, q.path, code, text)
		}
	}
	x.pc.guard(-1)
	for _, q := range []map[string]string{{"back": "unknown"}, {"back": out.ID, "name": "other"}, {"back": out.ID, "path": x.home, "name": "other"}, {}} {
		if code, text := inWindow(x.pc, "POST", "/app/folder/move", q, nil); code < 400 {
			t.Errorf("%v: %d %s", q, code, text)
		}
	}
	if !there(filepath.Join(x.home, "store")) || len(offered(t, x.pc)) != 1 {
		t.Error("something changed")
	}
}

// ---- Small points of a rename ----

// A disk can do it and still say that it did not. The mark tells where the folder is.
func TestARenameThatSaysItFailed(t *testing.T) {
	x := newRenaming(t)
	x.app.moves.step = func(at string) error {
		if at == "rules" {
			return os.Rename(x.from, x.to)
		}
		return nil
	}
	if code, out := x.moves(); code != 200 || !out.Done || len(out.InWay) > 0 {
		t.Fatalf("%d %+v", code, out)
	}
	x.is(x.to, x.from)
	x.goesOnIn(x.to, 1)
}

// While a disk is silent there is one look at it at a time, and nothing is locked for that.
func TestADiskThatStaysSilent(t *testing.T) {
	x := newRenaming(t)
	x.cuts("renamed")
	x.moves()
	x.stopApp()
	was, wait := lookWhere, shiftWait
	quiet, looks := make(chan struct{}), atomic.Int32{}
	lookWhere = func(s shift) (bool, error) {
		looks.Add(1)
		<-quiet
		return was(s)
	}
	shiftWait = 300 * time.Millisecond
	t.Cleanup(func() { lookWhere, shiftWait = was, wait })
	x.boot()
	for range 20 {
		time.Sleep(40 * time.Millisecond)
		if !x.app.setup.TryLock() {
			t.Error("the setup is locked while the disk is silent")
		} else {
			x.app.setup.Unlock()
		}
	}
	if n := looks.Load(); n != 1 {
		t.Errorf("%d looks hang", n)
	}
	if err := x.app.moves.heldAt(x.to); err == nil || !strings.Contains(err.Error(), "does not answer") {
		t.Errorf("it says %v", err)
	}
	shiftWait = wait
	close(quiet)
	x.is(x.to, x.from)
	x.goesOnIn(x.to, 1)
}

// The mark only goes once the disk has the move.json that does not count on it any more: the folder can
// be on another disk than the settings. That holds for one that is done and for one that is taken back.
func TestTheMarkGoesAfterWhatIsWritten(t *testing.T) {
	for _, back := range []bool{false, true} {
		x := newRenaming(t)
		full := filepath.Join(x.app.opt.Dir, moveSure)
		x.app.moves.step = func(at string) error {
			if at == "rules" {
				write(t, "in the way", folder(t, full), "x.txt") // so that it cannot be sure
				if back {
					folder(t, x.to)
				}
			}
			return nil
		}
		x.moves()
		at, not := x.to, x.from
		if back {
			ok(t, os.Remove(x.to))
			at, not = not, at
		}
		time.Sleep(3 * shiftAgain)
		if _, is := x.app.moves.get(); !is || !there(filepath.Join(at, git.Dir, moveMark)) {
			t.Errorf("back %v: the mark went before the disk was sure", back)
		}
		// The app tries it again all the time. Once the folder is empty it takes that away itself, and
		// makes its file there.
		x.app.moves.turn.Lock()
		err := os.RemoveAll(full)
		x.app.moves.turn.Unlock()
		ok(t, err)
		x.is(at, not)
	}
}

// With a move.json that nobody can read the app says which file that is and what to do.
func TestAMoveFileThatCannotBeRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "move.json")
	for _, text := range []string{"", `{"id":"x","from":`, `{"id":"x"}`} {
		ok(t, os.WriteFile(path, []byte(text), 0o600))
		var m shifts
		err := m.open(path)
		if err == nil {
			t.Fatalf("%q is fine", text)
		}
		for _, says := range []string{path, "file named move in the folder .workmate", "earlier copy", "somewhere else"} {
			if !strings.Contains(err.Error(), says) {
				t.Errorf("%q: %v", text, err)
			}
		}
	}
}

// Each account has a conversation of its own, and each hears once where the folder is now.
func TestEachConversationHearsOfTheNewPlace(t *testing.T) {
	a, home := newApp(t)
	old, now := filepath.Join(home, "work"), filepath.Join(home, "job")
	a.works.change("s", func(w *work) {
		*w = work{Folder: old, Account: "c", Place: wire.Direct, Told: map[string]string{"c": hashOf(""), "o": hashOf("")}}
	})
	still := func(*string) error { return nil }
	hears := func(account string) bool {
		t.Helper()
		text := a.news(telling{"s", "m", account, func() string { return "" }, still}, nil)
		a.keepsNews("s", wire.Event{Kind: wire.Done})
		return strings.Contains(text, "It was "+old+" and it is "+now)
	}
	goes := func(from, to string) {
		ok(t, a.works.rebase(func(p string) string { return rights.Rebase(from, to, p) }, func(_ string, w *work) *work { return w }))
	}
	goes(old, now)
	for _, c := range []struct {
		account string
		want    bool
	}{{"c", true}, {"c", false}, {"o", true}, {"o", false}, {"c", false}} {
		if got := hears(c.account); got != c.want {
			t.Errorf("%s hears it: %v", c.account, got)
		}
	}
	if w := a.works.get("s"); w.Been != nil {
		t.Errorf("all know it, and still there is %q", w.Been)
	}
	// One of them knows the new place when it goes back, and the other one never heard of it.
	goes(now, old)
	a.works.change("s", func(w *work) { w.Been = nil })
	goes(old, now)
	hears("c")
	goes(now, old)
	if w := a.works.get("s"); w.been("c") != now || w.been("o") != "" {
		t.Errorf("%q", w.Been)
	}
	// What an app from before this wrote down counts for each of them.
	ok(t, os.WriteFile(a.works.path, []byte(`{"s":{"folder":"x","account":"c","was":"y"}}`), 0o600))
	var w works
	if ok(t, w.open(a.works.path)); w.get("s").been("c") != "y" || w.get("s").been("o") != "y" || w.get("s").Was != "" {
		t.Errorf("%+v", w.get("s"))
	}
}

// An empty .git around the folder is no repository. Anything in it is.
func TestAnEmptyGitAroundIt(t *testing.T) {
	a, home := newApp(t)
	outer := folder(t, home, "outer")
	shop := folder(t, outer, "in", "shop")
	ok(t, a.LinkFolder(shop))
	at := filepath.Join(outer, ".git")
	for _, c := range []struct {
		name  string
		makes func()
		stops bool
	}{
		{"an empty folder", func() { folder(t, at) }, false},
		{"an empty file", func() { write(t, "", at) }, false},
		{"a folder with something in it", func() { write(t, "x", folder(t, at), "HEAD") }, true},
		{"a folder with an empty folder in it", func() { folder(t, at, "refs") }, true},
		{"a file with something in it", func() { write(t, "gitdir: elsewhere", at) }, true},
	} {
		ok(t, os.RemoveAll(at))
		c.makes()
		got := slices.ContainsFunc(a.staysPut(shop), func(h Hurdle) bool { return h.What == wayRepo && h.Path == outer })
		if got != c.stops {
			t.Errorf("%s: it stops a rename: %v", c.name, got)
		}
	}
	// And one further out still counts behind an empty one.
	ok(t, os.RemoveAll(at))
	folder(t, outer, "in", ".git")
	gitIn(t, outer, "init", "-q")
	if !slices.ContainsFunc(a.staysPut(shop), func(h Hurdle) bool { return h.What == wayRepo && h.Path == outer }) {
		t.Error("the repository behind it does not count")
	}
}

// A right that a phone takes away counts before anything begins in the folder again, also if this app
// is slow to hear of it.
func TestWhatAPhoneTookAwayCountsFirst(t *testing.T) {
	wait := shiftWait
	t.Cleanup(func() { shiftWait = wait })
	for _, lets := range []bool{false, true} {
		x := newRenaming(t)
		x.less = true
		pc, f := x.state().Computers[0].ID, &flaky{}
		var once atomic.Bool
		x.by(f, func(do string, came bool) error {
			if came || do != map[bool]string{false: wire.MoveDone, true: wire.MoveLetGo}[lets] || once.Swap(true) {
				return nil
			}
			if lets { // the steps are over, and the folder is not on its way any more
				a, w := x.app, x.app.works.get(x.id)
				go a.do(t.Context(), wire.Command{Type: wire.User, ID: "came-late", Session: x.id, Folder: w.Folder, Dir: w.Dir, Branch: w.Branch, Account: "c", Place: wire.Direct, Agent: "talk", Text: "answer late (ends)"})
				time.Sleep(200 * time.Millisecond)
			}
			x.app.setup.Lock() // so that it does not get to it yet
			if lets {
				shiftWait = time.Second // it takes longer than one wait of the app; the message waits as long as usual
			}
			if code, text := x.do(x.phone, "POST", "/api/folders", map[string]string{"computer": pc, "folder": x.from, "account": "c", "what": wire.Net, "to": wire.No}, nil); code != 204 {
				t.Errorf("the phone hears %d %s", code, text)
			}
			if !lets {
				time.AfterFunc(400*time.Millisecond, x.app.setup.Unlock)
			}
			return nil
		})
		if lets {
			x.app.moves.step = func(at string) error {
				if at == "rules" {
					folder(t, x.to)
				}
				return nil
			}
		}
		at := x.to
		if x.moves(); lets {
			at = x.from
		}
		if !once.Load() {
			t.Fatal("the test proves nothing")
		}
		if lets { // the app gave up waiting, and only now it gets to what was taken away
			held := x.app.moves.heldAt(at)
			time.Sleep(300 * time.Millisecond)
			if held == nil || x.times("answer late") > 0 {
				t.Errorf("work began before what was taken away counts, or it did not take longer than one wait: %v", held)
			}
			x.app.setup.Unlock()
		}
		if f := rights.Find(x.app.Config().Folders, at); x.app.moves.heldAt(at) == nil && (f == nil || f.Who["c"].Net != wire.No) {
			t.Errorf("let go %v: work can begin with what was taken away: %+v", lets, f)
		}
		if lets {
			eventually(t, "it counts", func() bool { return rights.Find(x.app.Config().Folders, at).Who["c"].Net == wire.No })
			eventually(t, "the message that waited goes on", func() bool { return x.times("answer late") == 1 })
			x.app.works.pending.Wait()
		}
	}
}

// The list with the times of the new names cannot be read. That shows before anything is held, and not
// once the folder has its new name.
func TestAListOfNamesThatCannotBeRead(t *testing.T) {
	x := newRenaming(t)
	x.app.moves.step = func(at string) error { t.Errorf("it came to %q", at); return nil }
	for _, bad := range []string{"\x00\x00\x00\x00", "", `[1,`} {
		ok(t, os.WriteFile(x.app.namesFile(), []byte(bad), 0o600))
		var look ToMove
		if code, text := inWindow(x.app, "GET", "/app/folder/move?"+x.query(), nil, &look); code != 200 {
			t.Fatal(code, text)
		}
		code, out := x.moves()
		if code != 409 || out.Done || out.Waits != "" || !there(x.from) || there(x.to) || x.app.Config().Hold != nil {
			t.Fatalf("%q: %d %+v", bad, code, out)
		}
		for _, list := range [][]Hurdle{look.InWay, out.InWay} {
			if len(list) != 1 || list[0].Path != x.app.namesFile() || !strings.Contains(list[0].Text, "earlier copy of that file in its place") || !strings.Contains(list[0].Text, "somewhere else") {
				t.Errorf("%q: it says %+v", bad, list)
			}
		}
	}
	x.app.moves.step = nil
	ok(t, os.Remove(x.app.namesFile()))
	if code, out := x.moves(); code != 200 || !out.Done {
		t.Fatalf("%d %+v", code, out)
	}
	x.is(x.to, x.from)
}
