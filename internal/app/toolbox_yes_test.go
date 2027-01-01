package app

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

// part is one thing of a tool that a person can allow or not, apart from the rest.
type part struct {
	set  func(r *toolbox.Rules, pc string, on bool)
	asks func(w *work) // makes a session one that needs it
	name string        // of the action that it wants
}

const readsNotes, makesNote = "search_notes", "make_note"

// parts are all of them, but for the address: see TestTheYesOfAComputer in internal/toolbox.
func parts(v toolbox.View, photos string) map[string]part {
	sum := func(name string) string {
		return v.Actions[slices.IndexFunc(v.Actions, func(a toolbox.Rule) bool { return a.Name == name })].Sum
	}
	in := func(list []string, x string, on bool) []string {
		if list = slices.DeleteFunc(slices.Clone(list), func(y string) bool { return y == x }); on {
			list = append(list, x)
		}
		return list
	}
	use := func(name string, on, off toolbox.Choice) func(*toolbox.Rules, string, bool) {
		return func(r *toolbox.Rules, _ string, is bool) {
			if r.Actions[sum(name)] = off; is {
				r.Actions[sum(name)] = on
			}
		}
	}
	return map[string]part{
		"computer": {func(r *toolbox.Rules, pc string, on bool) { r.Computers = in(r.Computers, pc, on) }, unchanged, readsNotes},
		"folder":   {func(r *toolbox.Rules, _ string, on bool) { r.Folders = in(r.Folders, "photos", on) }, func(w *work) { w.Folder = photos }, readsNotes},
		"account": {func(r *toolbox.Rules, _ string, on bool) {
			if r.Who = slices.DeleteFunc(slices.Clone(r.Who), func(w toolbox.Who) bool { return w.Name == "Second" }); on {
				r.Who = append(r.Who, toolbox.Who{Kind: wire.Claude, Name: "Second", Models: []string{"big-1"}})
			}
		}, func(w *work) { w.Account = "d" }, readsNotes},
		"model": {func(r *toolbox.Rules, _ string, on bool) {
			r.Who = slices.Clone(r.Who)
			i := slices.IndexFunc(r.Who, func(w toolbox.Who) bool { return w.Name == "Seat" })
			r.Who[i].Models = in(r.Who[i].Models, "big-2", on)
		}, func(w *work) { w.Real = "big-2" }, readsNotes},
		"action":          {use(makesNote, toolbox.Each, toolbox.Off), unchanged, makesNote},
		"a looser choice": {use(readsNotes, toolbox.Itself, toolbox.Each), unchanged, readsNotes},
		"place":           {func(r *toolbox.Rules, pc string, on bool) { r.Direct = in(r.Direct, pc, on) }, unchanged, readsNotes},
	}
}

// What a yes of this computer covers, with a second computer that changes the same tool: each part of
// it, for each way to change that, with and without something else that waits, and with the switch on
// and off. Directly on this computer the switch never counts, so there the yes itself shows.
func TestWhatAYesCovers(t *testing.T) {
	p := newPresses(t)
	v, _ := p.adds("Notes")
	photos := newFolder(t, "photos")
	ok(t, p.app.LinkFolder(photos))
	for _, f := range []string{p.work, photos} {
		ok(t, p.app.Change("me", true, false, wire.Change{Folder: f, What: wire.Direct, To: wire.Yes}, wire.Change{Folder: f, What: wire.Sandbox, To: wire.Yes}, wire.Change{Folder: f, Account: "c", What: wire.Who, To: wire.Yes}, wire.Change{Folder: f, Account: "d", What: wire.Who, To: wire.Yes}))
	}
	(&memoryTest{App: p.app}).names("c", "huge", "big-2")
	for _, f := range []string{p.work, photos} {
		ok(t, p.app.Change("me", true, false, wire.Change{Folder: f, Account: "c", Model: "big-2", What: wire.Who, To: wire.Yes}))
	}
	o, pc := p.laptop(), p.app.ownID()
	all := parts(v, photos)
	now := func() toolbox.View { return p.page().Tools[0].View }
	here := func(change func(*toolbox.Rules)) int {
		t.Helper()
		v := now()
		r := shownAs(v)
		if r.Direct = nil; p.isHere().Direct { // as the page has it
			r.Direct = []string{pc}
		}
		change(&r)
		code, _ := p.does("POST", "/app/tools/"+v.ID, r, nil)
		return code
	}
	// works gives how an action may be used here now, by what both halves say.
	works := func(x part, place string) toolbox.Choice {
		v, w := now(), work{Folder: p.work, Account: "c", Real: "big-1"}
		x.asks(&w)
		w.Place = place
		a := v.Actions[slices.IndexFunc(v.Actions, func(a toolbox.Rule) bool { return a.Name == x.name })]
		s, can := p.app.toolAsker(w)
		if !can {
			t.Fatalf("a session cannot have a tool there: %+v: %v", w, may(p.app.rules(w), w))
		}
		if !slices.Contains(v.Computers, pc) || place == wire.Direct && !slices.Contains(v.Direct, pc) || !toolbox.Has(v.Who, s.Kind, s.Account, s.Model) {
			return toolbox.Off
		}
		return p.app.mayHere(w, toolbox.Offer{Tool: v.ID, At: v.At, Round: v.Round, Since: v.Since, Folder: v.Folders, Not: v.Not, Use: a.Use, Action: a.Action})
	}
	for kind, x := range all {
		rest := "folder" // what else waits
		if kind == rest {
			rest = "action"
		}
		on, off := toolbox.Once, toolbox.Off
		switch kind {
		case "action":
			on = toolbox.Each
		case "a looser choice":
			on, off = toolbox.Itself, toolbox.Each
		}
		for _, way := range []string{"wider here", "narrower here", "wider elsewhere", "narrower here and then wider elsewhere"} {
			for _, waits := range []bool{false, true} {
				for _, switched := range []bool{false, true} {
					name := fmt.Sprintf("%s, %s, something else waits %v, the switch %v", kind, way, waits, switched)
					starts := strings.HasPrefix(way, "narrower")
					// From nothing to a yes for this, said here.
					p.says200("/app/tools/all", map[string]bool{"on": false})
					here(func(r *toolbox.Rules) { r.Computers = []string{o.id} })
					if code := here(func(r *toolbox.Rules) {
						r.Computers, r.Direct, r.Folders, r.Not = []string{o.id, pc}, []string{pc}, []string{"work"}, nil
						r.Who = []toolbox.Who{{Kind: wire.Claude, Name: "Seat", Models: []string{"big-1"}}}
						r.Actions[v.Actions[slices.IndexFunc(v.Actions, func(a toolbox.Rule) bool { return a.Name == readsNotes })].Sum] = toolbox.Once
						all["action"].set(r, pc, false)
						if x.set(r, pc, starts); !slices.Contains(r.Computers, pc) {
							r.Direct = nil
						}
					}); code != 200 {
						t.Fatal(name, code)
					}
					if switched {
						p.says200("/app/tools/all", map[string]bool{"on": true})
					}
					if waits {
						o.sets(func(r *toolbox.Rules) { all[rest].set(r, pc, true) })
					}
					wantDirect, wantBox, wantCode := off, off, 200
					switch way {
					case "wider here":
						code := here(func(r *toolbox.Rules) {
							if x.set(r, pc, true); kind == "computer" {
								r.Direct = []string{pc}
							}
						})
						if wantDirect, wantBox = on, on; kind == "place" && waits && !switched {
							wantDirect, wantCode = off, 409 // all that works directly has a yes of its own first
						}
						if code != wantCode {
							t.Errorf("%s: %d", name, code)
						}
					case "narrower here", "narrower here and then wider elsewhere":
						if code := here(func(r *toolbox.Rules) { x.set(r, pc, false) }); code != 200 {
							t.Errorf("%s: %d", name, code)
						}
					}
					if strings.HasSuffix(way, "wider elsewhere") {
						if kind == "place" { // nobody else can
							r := shownAs(now())
							x.set(&r, pc, true)
							if code, _ := o.does("POST", "/api/tools/"+v.ID, r, nil); code != 403 {
								t.Errorf("%s: %d", name, code)
							}
						} else {
							o.sets(func(r *toolbox.Rules) { x.set(r, pc, true) })
							if switched {
								wantBox = on
							}
							if kind == "a looser choice" && way == "wider elsewhere" {
								wantDirect = toolbox.Each
							}
						}
					}
					if kind == "place" {
						wantBox = on
					}
					if got := works(x, wire.Direct); got != wantDirect {
						t.Errorf("%s: directly %s, not %s", name, got, wantDirect)
					}
					if got := works(x, wire.Sandbox); got != wantBox {
						t.Errorf("%s: in the sandbox %s, not %s", name, got, wantBox)
					}
					// What waits goes on waiting. Only the tick of this computer itself is a yes to the whole page.
					if waits {
						want := toolbox.Off
						if switched && (kind != "computer" || way != "narrower here") || kind == "computer" && way == "wider here" {
							if want = toolbox.Each; rest == "folder" {
								i := slices.IndexFunc(v.Actions, func(a toolbox.Rule) bool { return a.Name == readsNotes })
								want = now().Actions[i].Use
							}
						}
						if got := works(all[rest], wire.Sandbox); got != want {
							t.Errorf("%s: what else waits is %s, not %s", name, got, want)
						}
						if got := works(all[rest], wire.Direct); got != toolbox.Off && (kind != "computer" || way != "wider here") {
							t.Errorf("%s: what else waits works directly: %s", name, got)
						}
					}
				}
			}
		}
	}
}

// A change of one folder is no yes to another one in the same list that is not on this computer.
func TestAYesForAFolderIsNoneForOneThatIsNotHere(t *testing.T) {
	for _, first := range []bool{false, true} { // also if it was the person here who chose it
		p := newPresses(t)
		v, _ := p.adds("Notes")
		photos, music := newFolder(t, "photos"), newFolder(t, "music")
		ok(t, p.app.LinkFolder(photos))
		if !first {
			p.laptop().sets(func(r *toolbox.Rules) { r.Folders = append(r.Folders, "music") })
		}
		r := shownAs(p.page().Tools[0].View)
		if r.Folders = append(r.Folders, "photos"); first {
			r.Folders = append(r.Folders, "music")
		}
		p.says200("/app/tools/"+v.ID, r)
		if got := p.isHere(); got.Is != toolbox.IsOn {
			t.Errorf("%+v", got)
		}
		ok(t, p.app.LinkFolder(music))
		if got := p.isHere(); got.Is != toolbox.IsMore || !slices.Equal(got.Folders, []string{"music"}) {
			t.Errorf("chosen here %v: %+v", first, got)
		}
	}
}

// A folder that is unlinked and an account that is removed go out of the yes at once, also without a
// server. Another one that gets that name later waits, though the tool still has a choice for it.
func TestAYesEndsWithItsFolderAndAccount(t *testing.T) {
	p := newPresses(t)
	p.adds("Notes")
	photos := newFolder(t, "photos")
	ok(t, p.app.LinkFolder(photos))
	ok(t, p.app.Change("me", true, false, wire.Change{Folder: photos, What: wire.Sandbox, To: wire.Yes}, wire.Change{Folder: photos, Account: "d", What: wire.Who, To: wire.Yes}))
	sets := func(change func(*toolbox.Rules)) {
		t.Helper()
		v := p.page().Tools[0].View
		r := shownAs(v)
		change(&r)
		p.says200("/app/tools/"+v.ID, r)
	}
	sets(func(r *toolbox.Rules) {
		r.Folders = append(r.Folders, "photos")
		r.Who = append(r.Who, toolbox.Who{Kind: wire.Claude, Name: "Second", Models: []string{"big-1"}})
	})
	here := func(account string) toolbox.Choice {
		v := p.page().Tools[0].View
		a := v.Actions[slices.IndexFunc(v.Actions, func(a toolbox.Rule) bool { return a.Name == readsNotes })]
		return p.app.mayHere(work{Folder: photos, Account: account, Real: "big-1", Place: wire.Sandbox}, toolbox.Offer{Tool: v.ID, At: v.At, Round: v.Round, Since: v.Since, Folder: v.Folders, Use: a.Use, Action: a.Action})
	}
	if here("d") != toolbox.Once {
		t.Fatal("it does not work there to begin with")
	}
	// The link of this moment is not known without a server.
	p.app.comes.mu.Lock()
	own := p.app.comes.own
	p.app.comes.own = ""
	p.app.comes.mu.Unlock()
	ok(t, p.app.Change("me", true, false, wire.Change{Folder: photos, What: wire.Link, To: wire.No}))
	p.app.comes.mu.Lock()
	p.app.comes.own = own
	p.app.comes.mu.Unlock()
	ok(t, p.app.LinkFolder(photos))
	ok(t, p.app.Change("me", true, false, wire.Change{Folder: photos, What: wire.Sandbox, To: wire.Yes}, wire.Change{Folder: photos, Account: "d", What: wire.Who, To: wire.Yes}))
	if on := p.isHere(); here("d") != toolbox.Off || !slices.Equal(on.Folders, []string{"photos"}) {
		t.Errorf("linked once more: %s, %+v", here("d"), on)
	}
	sets(func(r *toolbox.Rules) { r.Folders = []string{"work"} })
	sets(func(r *toolbox.Rules) { r.Folders = []string{"work", "photos"} })
	if here("d") != toolbox.Once {
		t.Fatal("it does not work after a yes")
	}
	ok(t, p.app.RemoveAccount("d"))
	p.app.keep(func(c *Config) {
		c.Accounts = append(c.Accounts, agent.Account{ID: "e", Name: "Second", Kind: wire.Claude, Sandbox: true})
	})
	(&memoryTest{App: p.app}).names("e", "big", "big-1")
	ok(t, p.app.Change("me", true, false, wire.Change{Folder: photos, Account: "e", What: wire.Who, To: wire.Yes}))
	if on := p.isHere(); here("e") != toolbox.Off || len(on.Who) != 1 || on.Who[0].Name != "Second" {
		t.Errorf("another account with that name: %s, %+v", here("e"), on)
	}
}
