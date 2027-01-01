package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

// A folder that comes to a name for which a tool was set already. The name itself has the tool, and in this
// folder it waits until a person presses Use here in the window of this computer.

// row is a tool as the window of this computer shows it.
func (p *presses) row(id string) (v toolbox.View, on toolbox.On) {
	p.t.Helper()
	got := p.page()
	i := slices.IndexFunc(got.Tools, func(t toolRow) bool { return t.ID == id })
	if i < 0 {
		p.t.Fatal("the tool is not there")
	}
	return got.Tools[i].View, got.Tools[i].On[got.Me]
}

// has reports whether a session gets an action of a tool.
func (p *presses) has(name string, change func(*work)) bool {
	p.t.Helper()
	w := p.app.works.get(p.id)
	change(&w)
	return slices.ContainsFunc(p.app.toolsFor(p.t.Context(), p.id, w, 0), func(t agent.Tool) bool { return strings.HasPrefix(t.Name, name+"__") })
}

func deeper(name string) func(*work) {
	return func(w *work) { w.Folder = filepath.Join(w.Folder, name) }
}

func TestAToolWaitsInAFolderWithItsName(t *testing.T) {
	quickShifts(t)
	p := newCards(t)
	v, _ := p.adds("Notes")
	r := shownAs(v)
	r.Direct = []string{p.app.ownID()}
	p.says200("/app/tools/"+v.ID, r)
	o := p.laptop()
	ok(t, o.app.LinkFolder(newFolder(t, "job")))
	v = o.sets(func(r *toolbox.Rules) {
		r.Computers, r.Folders, r.Not = append(r.Computers, o.id), append(r.Folders, "job"), append(r.Not, "job/shut")
	})
	ok(t, o.app.saysYes(o.app.toolLink(), toolbox.Act{Computer: o.id, Tool: v, UseHere: true}))
	more, _ := p.adds("More") // it has nothing for that name
	r = shownAs(more)
	r.Direct = []string{p.app.ownID()}
	p.says200("/app/tools/"+more.ID, r)
	if code, text := p.does("POST", "/app/tools/all", map[string]bool{"on": true}, nil); code != 200 {
		t.Fatal(code, text)
	}
	p.says200("/app/tools/all", map[string]bool{"on": false})

	p.starts("c", "look in Notes (waits)")
	p.goes()
	s, _ := p.app.toolAsker(p.app.works.get(p.id))
	ok(t, p.app.saysYes(p.app.toolLink(), toolbox.Act{Tool: v, Asker: &s, Only: toolbox.OnHere})) // "Only this session"
	kinds := map[string]func(*work){
		"in the sandbox": unchanged, "directly": directly, "in a folder inside it": deeper("deep"),
		"in one inside it, directly": func(w *work) { deeper("deep")(w); directly(w) },
	}
	for name, change := range kinds {
		if !p.has("notes", change) || !p.has("more", change) {
			t.Fatal("it does not even have it before that,", name)
		}
	}
	there, hisHalf := func() toolbox.On { h := o.app.toolHalf(); v, _ := p.row(v.ID); return h.On(v, o.id) }, o.app.toolHalf().Tools[v.ID]
	was := there()

	// While a session is at work with a call under way the folder keeps its name.
	call := p.uses(seeks, `{"words":"x"}`)
	ask := p.asked(1)
	var out Moved
	if _, _ = looksAndMoves(t, p.app, p.work, "job", &out); out.Done || !slices.ContainsFunc(out.InWay, func(h Hurdle) bool { return h.What == wire.WaySession }) {
		t.Fatalf("with a call under way: %+v", out)
	}
	p.says(ask, true)
	if r := p.hears(call); !r.OK {
		t.Fatalf("%+v", r)
	}
	p.calls(1)
	p.ends()
	p.rests()
	eventually(t, "the server knows that it rests too", func() bool { return len(p.app.LookAtMove(t.Context(), p.work, "", "job", false).InWay) == 0 })
	open := p.id

	var look ToMove
	out = Moved{}
	if code, text := inWindow(p.app, "POST", "/app/folder/move", map[string]any{"path": p.work, "name": "job"}, &out); code != 409 || out.Done || !out.More {
		t.Fatalf("it did not say that a tool waits: %d %s", code, text)
	}
	look = out.ToMove
	if want := []wire.ToolThere{{ID: v.ID, Name: "Notes"}}; !slices.Equal(look.Tools, want) || len(look.InWay) != 0 {
		t.Fatalf("%+v", look)
	}
	out = Moved{}
	if code, text := inWindow(p.app, "POST", "/app/folder/move", map[string]any{"path": p.work, "name": "job", "saw": look}, &out); code != 200 || !out.Done || out.Waits != "" {
		t.Fatalf("%d %s", code, text)
	}
	p.work = filepath.Join(filepath.Dir(p.work), "job")

	none := func(when string) {
		t.Helper()
		for name, change := range kinds {
			if p.has("notes", change) {
				t.Errorf("%s it has the tool %s", when, name)
			}
			if !p.has("more", change) {
				t.Errorf("%s the other tool is gone %s", when, name)
			}
		}
		if r := p.hears(p.uses(seeks, `{"words":"x"}`)); r.OK {
			t.Errorf("%s a call goes out: %+v", when, r)
		}
		p.calls(1)
	}
	all := func(on bool) { p.says200("/app/tools/all", map[string]bool{"on": on}) }
	if code, text := p.do(p.phone, "POST", "/api/sessions/"+open+"/messages", map[string]string{"text": "go on (waits)"}, nil); code != 200 && code != 204 {
		t.Fatal(code, text)
	}
	p.goes()
	none("open before it,")
	if _, is := p.app.yesHere.of(p.app.toolLink()).Sessions[open][v.ID]; is {
		t.Error("the yes for that session is still there")
	}
	all(true)
	none("with the switch,")
	all(false)
	if _, on := p.row(v.ID); on.Is != toolbox.IsMore || !slices.Equal(on.Named, []string{"job"}) {
		t.Errorf("the page does not say it: %+v", on)
	}
	if got := there(); got.Is != was.Is || len(got.Named) != 0 || !slices.Equal(o.app.toolHalf().Tools[v.ID].Folders, hisHalf.Folders) {
		t.Errorf("the other computer notices it: %+v, and it was %+v", got, was)
	}
	if now, _ := p.row(v.ID); !slices.Contains(now.Folders, "job") || !slices.Contains(now.Not, "job/shut") {
		t.Errorf("what stood under the name changed: %q %q", now.Folders, now.Not)
	}

	// A new session in it has nothing either, and its card gives no yes.
	p.starts("c", "look there too (waits)")
	p.goes()
	none("a new one,")
	got := p.wants("Notes", "")
	card := p.asked(1)
	if c := p.card(card); c.Just || c.More || !slices.Contains(c.Stops, string(toolbox.HereName)) {
		t.Errorf("%+v", c)
	}
	for _, how := range []string{cardJust, cardFolder} {
		if code, _ := p.answers(card, how); code != 409 {
			t.Errorf("a card gives it, with %q: %d", how, code)
		}
	}
	p.refuses(card)
	p.hears(got)
	now, _ := p.row(v.ID)
	if code, _ := p.does("POST", "/app/tools/session", toolInSession{Session: p.id, Tool: v.ID, On: true, Seen: now.Seq, Stops: []toolbox.Reason{toolbox.HereName}}, nil); code != 409 {
		t.Error("the line above the conversation gives it:", code)
	}
	none("after that,")

	// Only a person in the window of this computer ends it, once they read that it waits.
	here, press := "/app/tools/"+v.ID+"/here", toolUse{Seen: now.Seq, Named: []string{"job"}}
	if code, _ := p.does("POST", here, toolUse{Seen: now.Seq}, nil); code != 409 {
		t.Error("a page that did not say it:", code)
	}
	for who, c := range map[string]*http.Client{"a phone": p.phone, "the other computer": o.app.opt.Client} {
		for _, path := range []string{here, "/api/tools/" + v.ID + "/here", "/api/app/tools/here"} {
			if code, _ := p.do(c, "POST", path, press, nil); code == 200 || code == 204 {
				t.Errorf("%s can press it by %s: %d", who, path, code)
			}
		}
	}
	p.app.guard(1)
	if code, _ := p.does("POST", here, press, nil); code != 403 {
		t.Error("while a session uses the desktop:", code)
	}
	p.app.guard(-1)
	ok(t, p.app.LinkFolder(p.work)) // what a proposal of an agent can lead to
	r = shownAs(now)
	r.Name = "My notes"
	p.says200("/app/tools/"+v.ID, r)
	none("after all that,")
	now, _ = p.row(v.ID)
	press.Seen = now.Seq
	p.says200(here, press)
	for name, change := range kinds {
		if !p.has("notes", change) {
			t.Error("after the press it does not have it", name)
		}
	}
	if p.has("notes", deeper("shut")) {
		t.Error("the press turned on what is off there")
	}
	if len(p.app.Config().ByPhone) != 0 {
		t.Errorf("%+v", p.app.Config().ByPhone)
	}
	if _, on := p.row(v.ID); on.Is != toolbox.IsOn {
		t.Errorf("%+v", on)
	}
	p.ends()
}

// Two computers with the same folder give it the same name, one after the other. The first one takes the
// choice along, and on the second one it stood there already.
func TestTheSameFolderRenamedOnTwoComputers(t *testing.T) {
	quickShifts(t)
	p := newPresses(t)
	v, _ := p.adds("Notes")
	o := p.laptop()
	his := newFolder(t, "work")
	ok(t, o.app.LinkFolder(his))
	o.app.keep(func(c *Config) {
		c.Accounts = append(c.Accounts, agent.Account{ID: "c", Name: "Seat", Kind: wire.Claude, Dir: folder(t, t.TempDir(), "seat")})
	})
	v = o.sets(func(r *toolbox.Rules) { r.Computers = append(r.Computers, o.id) })
	ok(t, o.app.saysYes(o.app.toolLink(), toolbox.Act{Computer: o.id, Tool: v, UseHere: true}))
	lets := func(a *App, folder string) bool {
		v, _ := p.row(v.ID)
		i := slices.IndexFunc(v.Actions, func(r toolbox.Rule) bool { return r.Reads })
		return a.toolHalf().Lets(toolbox.Offer{Tool: v.ID, At: v.At, Round: v.Round, Since: v.Since, Folder: v.Folders, Not: v.Not, Group: toolbox.Reads, Use: v.Actions[i].Use, Action: v.Actions[i].Action},
			toolbox.Session{ID: "s", Folder: folder, Kind: wire.Claude, Account: "Seat", Model: "big-1", Sandbox: true}) != toolbox.Off
	}
	if !lets(p.app, "work") || !lets(o.app, "work") {
		t.Fatal("not even as it should be")
	}
	var out Moved
	if code, text := looksAndMoves(t, p.app, p.work, "job", &out); code != 200 || !out.Done || len(out.Tools) != 0 {
		t.Fatalf("%d %s", code, text)
	}
	if !lets(p.app, "job") || lets(o.app, "work") { // the choice went along, as all that goes by the name
		t.Error("after the first one")
	}
	out = Moved{}
	if code, text := looksAndMoves(t, o.app, his, "job", &out); code != 200 || !out.Done || len(out.Tools) != 1 {
		t.Fatalf("%d %s", code, text)
	}
	if !lets(p.app, "job") || lets(o.app, "job") {
		t.Error("after the second one")
	}
	v, _ = p.row(v.ID)
	if code, text := inWindow(o.app, "POST", "/app/tools/"+v.ID+"/here", toolUse{Seen: v.Seq, Named: []string{"job"}}, nil); code != 200 || !lets(o.app, "job") || !lets(p.app, "job") {
		t.Errorf("after the press: %d %s", code, text)
	}
}

// namedTwice is a folder that gets a name with a choice for a tool, without a service behind it.
type namedTwice struct{ *renaming }

func newWaiting(t *testing.T) namedTwice { return namedTwice{newRenaming(t)} }

// begins has the tool on for these names at the server, and a yes here for the folder as it is.
func (x namedTwice) begins(folders ...string) {
	x.t.Helper()
	x.server(folders...)
	ok(x.t, x.app.keep(func(c *Config) { c.ByPhone, c.Went = nil, nil }))
	keepYes(x.t, x.app, "a", &toolbox.Yes{At: "x", Round: 1, Folders: []string{filepath.Base(x.from)}, Who: seat, Uses: map[string]toolbox.Choice{"s": toolbox.Once}})
	if !x.lets() {
		x.t.Fatal("the tool is not on before it")
	}
}

var seat = []toolbox.Who{{Kind: wire.Claude, Name: "Seat", Models: []string{"big"}}}

// server writes that as a server keeps it, and begins one on it.
func (x namedTwice) server(folders ...string) {
	x.t.Helper()
	b, _ := json.Marshal(map[string]any{"version": toolbox.Version, "tools": []toolbox.Tool{{ID: "a", Name: "Notes", Short: "notes", Address: "https://notes.example/mcp", Computers: []string{x.app.ownID()}, Folders: folders, Who: seat, Round: 1, Since: 1}}})
	ok(x.t, os.MkdirAll(filepath.Join(x.network.dir, "tools"), 0o700))
	ok(x.t, os.WriteFile(filepath.Join(x.network.dir, "tools", "rules.json"), b, 0o600))
	x.open()
	eventually(x.t, "the app is linked with the new one", func() bool {
		look := x.app.LookAtMove(x.t.Context(), x.from, "", "job", false)
		return x.app.LinkState() == Linked && !slices.Contains(look.Unseen, seenServer) && !slices.Contains(rows(look), wayServer)
	})
}

// lets reports whether a session in the folder, where it is now, gets the tool from this computer, as far as
// the server lets it. With the switch or a yes for one session that is no different if the tool waits.
func (x namedTwice) lets() bool {
	x.t.Helper()
	at := x.from
	if !there(at) {
		at = x.to
	}
	name, h := filepath.Base(at), x.app.toolHalf()
	o := toolbox.Offer{Tool: "a", At: "x", Round: 1, Since: 1, Folder: []string{filepath.Base(x.from), filepath.Base(x.to)}, Group: toolbox.Reads, Use: toolbox.Once, Action: toolbox.Action{Sum: "s"}}
	s := toolbox.Session{ID: "one", Folder: name, Kind: wire.Claude, Account: "Seat", Model: "big", Sandbox: true}
	now := h.Lets(o, s) != toolbox.Off
	h.All = true
	if all := h.Lets(o, s) != toolbox.Off; all != now {
		x.t.Errorf("in %s: %v, and %v with the switch", name, now, all)
	}
	return now
}

// The app stops after each of its steps, on the way there and on the way back. The tool is never on in the
// folder while it has the name where it waits, and is on again at the name that it had.
func TestAToolWaitsAlsoIfAMoveStops(t *testing.T) {
	for _, back := range []bool{false, true} {
		name := map[bool]string{false: "there", true: "back"}[back]
		sideBySide(t, name, func(t *testing.T) {
			x := newWaiting(t)
			for _, s := range moveSteps {
				x.begins("work", "job")
				var out Moved
				if back {
					if code, text := looksAndMoves(t, x.app, x.from, "job", &out); code != 200 || !out.Done || len(out.Tools) != 1 || x.lets() {
						t.Fatalf("%d %s", code, text)
					}
				}
				x.cuts(s.name)
				if back {
					look, err := x.app.LookAtBack(t.Context(), out.ID)
					ok(t, err)
					x.app.PutNameBack(t.Context(), out.ID, look)
				} else {
					looksAndMoves(t, x.app, x.from, "job", &out)
				}
				x.again()
				x.named()
				at := there(x.to) // where it waits
				if at == (s.there == back) {
					t.Fatalf("a stop after %q: the folder is at the wrong place", s.name)
				}
				if x.lets() == at {
					t.Errorf("a stop after %q: the tool is on %v", s.name, !at)
				}
				if at {
					i := slices.IndexFunc(x.app.Config().Went, func(w Went) bool { return !w.Over })
					look, err := x.app.LookAtBack(t.Context(), x.app.Config().Went[i].ID)
					ok(t, err)
					if got, err := x.app.PutNameBack(t.Context(), x.app.Config().Went[i].ID, look); err != nil || !got.Done || !x.lets() {
						t.Fatalf("a stop after %q, put back: %+v %v", s.name, got, err)
					}
				}
			}
		})
	}
}

// named waits until nothing of a move is left.
func (x namedTwice) named() {
	x.t.Helper()
	eventually(x.t, "nothing waits any more", func() bool {
		_, is := x.app.moves.get()
		return !is && x.app.LinkState() == Linked
	})
}

// A rename that does not come through changes nothing for the tool.
func TestARenameThatFailsAndATool(t *testing.T) {
	x := newWaiting(t)
	x.begins("work", "job")
	was := x.app.yesHere.of(x.app.toolLink())
	x.app.moves.step = func(at string) error {
		if at == "rules" { // somebody makes a folder with that name just before it
			folder(t, x.to)
			write(t, "x", x.to, "x.txt")
		}
		return nil
	}
	var out Moved
	if looksAndMoves(t, x.app, x.from, "job", &out); out.Done || len(out.InWay) == 0 {
		t.Fatalf("%+v", out)
	}
	if now := x.app.yesHere.of(x.app.toolLink()); !slices.Equal(now.Tools["a"].Folders, was.Tools["a"].Folders) || len(x.app.Config().ByPhone) != 0 {
		t.Errorf("%+v, %+v", now, x.app.Config().ByPhone)
	}
	h := x.app.toolHalf()
	if h.On(toolbox.View{ID: "a", At: "x", Since: 1, Computers: []string{"pc"}}, "pc").Is != toolbox.IsOn {
		t.Error("the tool is not on any more")
	}
}

// A name from a phone makes each tool wait, also one that had a choice for it, and that is no reason any more
// to do it in the window.
func TestANameFromAPhoneThatHasATool(t *testing.T) {
	x := newWaiting(t)
	x.begins("work", "job")
	if w := x.byPhone().renames(x.from, wire.Renaming{Name: "job"}); w.Phase != wire.WishDone {
		t.Fatalf("%+v", w)
	}
	if x.named(); x.lets() {
		t.Error("the phone gave it")
	}
	if ids := x.app.Config().ByPhone[x.to]; len(ids) != 1 || ids["a"] != -1 {
		t.Errorf("%+v", ids)
	}
	v := toolbox.View{ID: "a", At: "x", Round: 1, Since: 1, Looked: true, Computers: []string{"pc"}, Folders: []string{"job"}, Who: seat, Actions: []toolbox.Rule{{Action: toolbox.Action{Name: "find", Sum: "s"}, Use: toolbox.Once}}}
	ok(t, x.app.saysYes(x.app.toolLink(), toolbox.Act{Computer: "pc", Tool: v, UseHere: true, Named: []string{"job"}}))
	if !x.lets() {
		t.Error("the press does not count")
	}
}

// The server forgot the move, and by the copy that it goes by now the new name has a choice for a tool.
func TestAServerThatForgotAMoveAndATool(t *testing.T) {
	x := newWaiting(t)
	x.begins("work")
	x.cuts("there")
	var out Moved
	looksAndMoves(t, x.app, x.from, "job", &out)
	x.stopApp()
	ok(t, os.WriteFile(filepath.Join(x.network.dir, "moves.json"), []byte("[]"), 0o600))
	b, err := os.ReadFile(filepath.Join(x.network.dir, "tools", "rules.json"))
	ok(t, err)
	ok(t, os.WriteFile(filepath.Join(x.network.dir, "tools", "rules.json"), []byte(strings.Replace(string(b), `["work"]`, `["work","job"]`, 1)), 0o600))
	x.open()
	x.boot()
	if x.named(); x.lets() {
		t.Error("it is on")
	}
	if w := x.app.Config().Went; len(w) != 1 || !slices.Equal(w[0].Tools, []string{"a"}) {
		t.Errorf("%+v", w)
	}
}

// A yes that is written while a folder comes to such a name does not end what waits in it since.
func TestAYesBesideANewName(t *testing.T) {
	x := newWaiting(t)
	x.begins("work")
	ok(t, x.app.keep(func(c *Config) { c.waitsIn(x.from, false, []string{"b"}, nil) }))
	was, mail := x.app.Config(), toolbox.View{ID: "b", At: "y", Round: 1, Since: 1, Looked: true, Computers: []string{"pc"}}
	ok(t, x.app.keep(func(c *Config) { c.waitsIn(x.from, false, []string{"a"}, nil) }))
	ok(t, x.app.saysYesIn(was, x.app.toolLink(), toolbox.Act{Computer: "pc", Tool: mail, UseHere: true, Named: []string{"work"}}))
	if x.lets() {
		t.Errorf("%+v", x.app.Config().ByPhone)
	}
	ok(t, x.app.keep(func(c *Config) { c.madeByPhone(x.from, true); c.madeByPhone(x.from, false) })) // linked once more
	if x.lets() {
		t.Error("linking the folder ends it")
	}
}
