package server

import (
	"bufio"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
	"github.com/leonx03/workmate/internal/wordtest"
)

// phoneNet is a toolNet with a tool, of which the computer pc said what it allows.
type phoneNet struct {
	*toolNet
	v     toolbox.View
	lines *bufio.Reader
	cut   func() // the computer goes off
}

func newPhoneNet(t *testing.T) *phoneNet {
	t.Helper()
	n := &phoneNet{toolNet: newToolNet(t)}
	n.v, _ = n.srv.tools.View(n.tool("Notes").ID)
	n.links(toolHello())
	n.half(n.yes())
	return n
}

// links lets the computer pc come back.
func (n *phoneNet) links(h wire.Hello) {
	n.t.Helper()
	for _, s := range n.srv.store.List() {
		h.Live = append(h.Live, s.ID)
	}
	n.lines, n.cut = n.connect("pc", "key", h)
}

// yes is what pc allows after Use here.
func (n *phoneNet) yes() toolbox.Half {
	h := toolbox.Half{Names: []string{"shop", "other"}, Accounts: []toolbox.Who{{Kind: wire.Claude, Name: "Work"}}}
	return h.Next(toolbox.Act{Computer: n.pc, Tool: n.v, UseHere: true})
}

func (n *phoneNet) half(h toolbox.Half) {
	n.t.Helper()
	if code, text := n.says("pc", "key", "POST", "/api/app/tools/here", h, nil); code != 204 {
		n.t.Fatal(code, text)
	}
}

type phoneHears struct {
	code int
	text string
}

// wantsOn is a device that turns the tool on for a session. What it hears comes once the app answered.
func (n *phoneNet) wantsOn(peer, key, id string, stops ...toolbox.Reason) chan phoneHears {
	out := make(chan phoneHears, 1)
	v, _ := n.srv.tools.View(n.v.ID)
	go func() {
		code, text := n.says(peer, key, "POST", "/api/tools/"+n.v.ID+"/session", map[string]any{"session": id, "on": true, "seen": v.Seq, "stops": stops}, nil)
		out <- phoneHears{code, text}
	}()
	return out
}

func (n *phoneNet) asked() wire.Command {
	n.t.Helper()
	return n.next(n.lines, func(c wire.Command) bool { return c.Type == wire.UseTool })
}

func (n *phoneNet) said(x wire.ToolSaid) {
	n.t.Helper()
	if code, text := n.says("pc", "key", "POST", "/api/app/tools/said", x, nil); code != 204 {
		n.t.Fatal(code, text)
	}
}

// does is the app that switches it on for a phone.
func (n *phoneNet) does(peer, key, id, request string, over ...toolbox.Reason) int {
	n.t.Helper()
	code, _ := n.says(peer, key, "POST", "/api/tools/"+n.v.ID+"/session", map[string]any{"session": id, "on": true, "over": over, "for": request}, nil)
	return code
}

func (n *phoneNet) line(id string) (x toolHere, away bool) {
	n.t.Helper()
	var out struct {
		Tools []toolHere
		Away  bool
	}
	if code, text := n.says("phone", "", "GET", "/api/sessions/"+id+"/tools", nil, &out); code != 200 || len(out.Tools) != 1 {
		n.t.Fatal(code, text)
	}
	return out.Tools[0], out.Away
}

var everybody = [][2]string{{"phone", ""}, {"browser-on-pc", ""}, {"laptop", "key2"}, {"pc", "key"}}

// Everybody may take away, whatever computer is there, and each of them only that.
func TestEverybodyTakesAway(t *testing.T) {
	n := newPhoneNet(t)
	path := "/api/tools/" + n.v.ID
	rules := func() toolbox.Rules {
		v, err := n.srv.tools.View(n.v.ID)
		if err != nil {
			t.Fatal(err)
		}
		r := n.rules(v, "shop")
		for _, a := range v.Actions {
			r.Actions[a.Sum] = a.Use
		}
		r.Not = slices.Clone(v.Not)
		return r
	}
	for _, who := range everybody {
		for name, wider := range map[string]func(*toolbox.Rules){
			"a computer": func(r *toolbox.Rules) { r.Computers = append(slices.Clone(r.Computers), n.laptop) },
			"a folder":   func(r *toolbox.Rules) { r.Folders = append(r.Folders, "other") },
			"a model":    func(r *toolbox.Rules) { r.Who[0].Models = append(r.Who[0].Models, "small-1") },
			"an action": func(r *toolbox.Rules) {
				for sum := range r.Actions {
					r.Actions[sum] = toolbox.Itself
				}
			},
		} {
			r, was := rules(), rules()
			wider(&r)
			r.Not = append(r.Not, "shop/"+who[0]) // and something that is narrower
			if code, text := n.says(who[0], who[1], "POST", path+"/less", r, nil); code != 403 || text != toolbox.ErrWider.Error() {
				t.Errorf("%s gives %s: %d %s", who[0], name, code, text)
			}
			if now := rules(); now.Seen != was.Seen {
				t.Errorf("%s: something changed", name)
			}
		}
		r := rules()
		r.Not = append(r.Not, "shop/"+who[0])
		var v toolbox.View
		if code, text := n.says(who[0], who[1], "POST", path+"/less", r, &v); code != 200 || !slices.Contains(v.Not, "shop/"+who[0]) || v.Last[0].Name != who[0] {
			t.Errorf("%s takes away: %d %s", who[0], code, text)
		}
		if code, _ := n.says(who[0], who[1], "POST", path+"/less", r, nil); code != 409 {
			t.Errorf("%s does so twice from the same page: %d", who[0], code)
		}
	}
	if code, _ := n.says("stranger", "", "POST", path+"/less", rules(), nil); code != 403 {
		t.Error("somebody that is not let in:", code)
	}
	for _, who := range everybody[:2] { // and nothing else of the page is for them
		for _, x := range [][2]string{{"POST", path}, {"DELETE", path}, {"POST", path + "/begin"}, {"POST", path + "/same"}, {"POST", path + "/ended"}, {"POST", path + "/try"}, {"POST", "/api/tools"}} {
			if code, _ := n.says(who[0], who[1], x[0], x[1], rules(), nil); code != 403 {
				t.Errorf("%s: %s %s: %d", who[0], x[0], x[1], code)
			}
		}
	}
}

// Two pages that take something away at the same moment: one of them has to look again.
func TestTwoPhonesAtOnce(t *testing.T) {
	n := newPhoneNet(t)
	r, out := n.rules(n.v, "shop"), make(chan int, 2)
	for _, x := range []string{"shop/a", "shop/b"} {
		q := r
		q.Not = []string{x}
		go func() {
			code, _ := n.says("phone", "", "POST", "/api/tools/"+n.v.ID+"/less", q, nil)
			out <- code
		}()
	}
	if a, b := <-out, <-out; a+b != 200+409 {
		t.Error(a, b)
	}
	if v, _ := n.srv.tools.View(n.v.ID); len(v.Not) != 1 {
		t.Errorf("%+v", v.Not)
	}
}

// What is taken away while a computer is off counts when it is back, also if it still has its yes.
func TestTakenAwayWhileItIsOff(t *testing.T) {
	n := newPhoneNet(t)
	id, other := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox), n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	if len(n.offers(id).Offers) != 1 {
		t.Fatal("it has nothing to take away")
	}
	n.cut()
	n.until("the computer is off", func() bool { return n.srv.linkOf(n.pc) == nil })
	if code, text := n.says("phone", "", "POST", "/api/tools/"+n.v.ID+"/session", map[string]any{"session": id, "on": false}, nil); code != 200 {
		t.Fatal(code, text)
	}
	if x, away := n.line(id); !away || x.On || x.Phone || !slices.Equal(x.Stops, []toolbox.Reason{toolbox.NotNow}) {
		t.Errorf("%+v", x)
	}
	if x, away := n.line(other); !away || x.On || len(x.Stops) != 0 {
		t.Errorf("another session: %+v", x)
	}
	if got := <-n.wantsOn("phone", "", id, toolbox.NotNow); got.code != 409 {
		t.Errorf("on while it is off: %+v", got)
	}
	n.links(toolHello())
	n.half(n.yes()) // as it was
	if len(n.offers(id).Offers) != 0 || len(n.offers(other).Offers) != 1 {
		t.Error("the computer is back, and the session has it still, or another one does not")
	}
	n.cut()
	n.until("the computer is off", func() bool { return n.srv.linkOf(n.pc) == nil })
	r := n.rules(n.v, "shop")
	r.Computers = nil
	if code, text := n.says("phone", "", "POST", "/api/tools/"+n.v.ID+"/less", r, nil); code != 200 {
		t.Fatal(code, text)
	}
	n.links(toolHello())
	n.half(n.yes())
	if len(n.offers(other).Offers) != 0 {
		t.Error("the computer is back, and has the tool still")
	}
}

// Everybody can turn a tool off in a session, and nobody that runs agents on.
func TestWhoTurnsAToolOn(t *testing.T) {
	n := newPhoneNet(t)
	id := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	for _, who := range everybody {
		if code, text := n.says(who[0], who[1], "POST", "/api/tools/"+n.v.ID+"/session", map[string]any{"session": id, "on": false}, nil); code != 200 || len(n.offers(id).Offers) != 0 {
			t.Errorf("%s turns it off: %d %s", who[0], code, text)
		}
		if err := n.srv.tools.Forget(id); err != nil || len(n.offers(id).Offers) != 1 {
			t.Fatal(err)
		}
	}
	if code, _ := n.says("phone", "", "POST", "/api/tools/"+n.v.ID+"/session", map[string]any{"session": id, "on": false}, nil); code != 200 {
		t.Fatal(code)
	}
	for _, who := range [][2]string{{"browser-on-pc", ""}, {"laptop", "key2"}, {"stranger", ""}} {
		if got := <-n.wantsOn(who[0], who[1], id, toolbox.NotNow); got.code != 403 || len(n.offers(id).Offers) != 0 {
			t.Errorf("%s: %+v", who[0], got)
		}
		for _, method := range []string{"GET", "POST"} {
			if code, _ := n.says(who[0], who[1], method, "/api/sessions/"+id+"/tools/card?id=q", map[string]string{"id": "q"}, nil); code != 403 {
				t.Errorf("%s, a card: %d", who[0], code)
			}
		}
	}
}

// A phone turns it on: the app does it for that phone, for exactly that, once.
func TestAPhoneTurnsAToolOn(t *testing.T) {
	n := newPhoneNet(t)
	id, other := n.working(n.pc, "/home/me/Other", "a", "big", wire.Sandbox), n.working(n.pc, "/home/me/Other", "a", "big", wire.Sandbox)
	if x, _ := n.line(id); x.On || !x.Phone || !slices.Equal(x.Stops, []toolbox.Reason{toolbox.NotFolder}) {
		t.Errorf("%+v", x)
	}
	got := n.wantsOn("phone", "", id, toolbox.NotFolder)
	c := n.asked()
	if c.Session != id || c.By != "phone" || c.ID == "" || c.Tool == nil || c.Tool.Do != wire.ToolOn || c.Tool.Tool != n.v.ID || !slices.Equal(c.Tool.Stops, []string{"folder"}) {
		t.Fatalf("%+v %+v", c, c.Tool)
	}
	for what, code := range map[string]int{
		"another session": n.does("pc", "key", other, c.ID, toolbox.NotFolder),
		"no such request": n.does("pc", "key", id, "x", toolbox.NotFolder),
	} {
		if code != 409 {
			t.Errorf("%s: %d", what, code)
		}
	}
	for _, who := range everybody[:3] {
		if who[0] != "phone" && n.does(who[0], who[1], id, c.ID, toolbox.NotFolder) != 403 {
			t.Errorf("%s does it in the place of the app", who[0])
		}
	}
	if len(n.offers(id).Offers)+len(n.offers(other).Offers) != 0 {
		t.Fatal("it is on already")
	}
	if code := n.does("pc", "key", id, c.ID, toolbox.NotFolder); code != 200 || len(n.offers(id).Offers) != 1 || len(n.offers(other).Offers) != 0 {
		t.Errorf("%d", code)
	}
	if code := n.does("pc", "key", id, c.ID, toolbox.NotFolder); code != 409 {
		t.Error("the same request twice:", code)
	}
	n.said(wire.ToolSaid{ID: c.ID, Code: 200})
	if x := <-got; x.code != 200 {
		t.Errorf("%+v", x)
	}
	if v, _ := n.srv.tools.View(n.v.ID); v.Last[0].Name != "phone" || !v.Same(n.rules(n.v, "shop")) {
		t.Errorf("who did it, or the tool itself changed: %+v", v)
	}
	// What the app says of it comes to the phone, and nothing but a refusal.
	got = n.wantsOn("phone", "", other, toolbox.NotFolder)
	c = n.asked()
	n.said(wire.ToolSaid{ID: c.ID, Code: 200, Problem: toolbox.ErrOther.Error()})
	if x := <-got; x.code != 409 || x.text != toolbox.ErrOther.Error() {
		t.Errorf("%+v", x)
	}
}

// A turn that a session without the tool began has none, and neither has a session that was given none. A
// phone can turn it on there, and the page says why it was off.
func TestAPhoneAndTheWorkOfAnotherSession(t *testing.T) {
	n := newPhoneNet(t)
	lead := n.working(n.pc, "/home/me/Shop", "a", "small", wire.Sandbox) // which has none itself
	id := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	n.posts(id, wire.Event{Kind: wire.Got, ID: n.first(id), OK: true, Src: "r", N: 1}, wire.Event{Kind: wire.Done, Src: "r", N: 2})
	evs, err := n.srv.store.Append(id, wire.Event{Kind: wire.User, ID: store.NewID(), Text: "look in Notes", By: "Lead", From: lead, Account: "a", Model: "big"})
	if err != nil {
		t.Fatal(err)
	}
	n.posts(id, wire.Event{Kind: wire.Got, ID: store.CommandID(evs[0]), OK: true, Src: "r", N: 3})
	under, _, err := n.srv.store.Create(wire.Session{Title: "t", Computer: n.pc, Folder: "/home/me/Shop", Account: "a", Model: "big", Place: wire.Sandbox, Parent: lead}, "go", "me")
	if err != nil {
		t.Fatal(err)
	}
	for what, x := range map[string]string{"a turn of another session": id, "a session under a coordinator": under} {
		if line, _ := n.line(x); line.On || !line.Phone || !slices.Equal(line.Stops, []toolbox.Reason{toolbox.NotGiven}) {
			t.Errorf("%s: %+v", what, line)
			continue
		}
		got := n.wantsOn("phone", "", x, toolbox.NotGiven)
		c := n.asked()
		if code := n.does("pc", "key", x, c.ID, toolbox.NotGiven); code != 200 || len(n.offers(x).Offers) != 1 {
			t.Errorf("%s: %d", what, code)
		}
		n.said(wire.ToolSaid{ID: c.ID, Code: 200})
		<-got
	}
	if line, _ := n.line(lead); line.Just {
		t.Errorf("the other session got it: %+v", line)
	}
}

// What the server refuses a phone before any app hears of it.
func TestAPhoneGivesNoMore(t *testing.T) {
	folder, direct := "/home/me/Other", "/home/me/Shop"
	for name, x := range map[string]struct {
		does  func(n *phoneNet) string // gives the session
		stops []toolbox.Reason
		code  int
	}{
		"a tool that is only for the sandbox, in a direct session": {func(n *phoneNet) string { return n.working(n.pc, direct, "a", "big", wire.Direct) }, []toolbox.Reason{toolbox.NotPlace}, 403},
		"a computer without a yes": {func(n *phoneNet) string {
			n.half(toolbox.Half{})
			return n.working(n.pc, folder, "a", "big", wire.Sandbox)
		}, []toolbox.Reason{toolbox.NotFolder, toolbox.HereAll}, 403},
		"a computer that did not say it": {func(n *phoneNet) string {
			n.srv.toolHalves.put(n.pc, nil)
			return n.working(n.pc, folder, "a", "big", wire.Sandbox)
		}, []toolbox.Reason{toolbox.NotFolder}, 403},
		"a computer where it is off": {func(n *phoneNet) string {
			r := n.rules(n.v, "shop")
			r.Computers = []string{n.laptop}
			if code, text := n.says("pc", "key", "POST", "/api/tools/"+n.v.ID, r, nil); code != 200 {
				n.t.Fatal(code, text)
			}
			return n.working(n.pc, direct, "a", "big", wire.Sandbox)
		}, []toolbox.Reason{toolbox.NotComputer}, 403},
		"a name that waits for Use here": {func(n *phoneNet) string {
			h := n.yes()
			h.Made = map[string]map[string]int{"shop": toolbox.Named(nil, false, []string{n.v.ID}, nil)}
			n.half(h)
			return n.working(n.pc, direct, "a", "big", wire.Sandbox)
		}, []toolbox.Reason{toolbox.HereName}, 403},
		"an account that may not work there": {func(n *phoneNet) string { return n.working(n.pc, folder, "none", "big", wire.Sandbox) }, []toolbox.Reason{toolbox.NotFolder, toolbox.NotWho, toolbox.NotLet}, 403},
		"an archived session": {func(n *phoneNet) string {
			id := n.working(n.pc, folder, "a", "big", wire.Sandbox)
			n.finish(id, "done")
			if code, text := n.says("phone", "", "POST", "/api/sessions/"+id+"/archive", map[string]bool{"ok": true}, nil); code != 204 {
				n.t.Fatal(code, text)
			}
			return id
		}, []toolbox.Reason{toolbox.NotFolder}, 409},
		"a private session": {func(n *phoneNet) string { return "aprivatethreadoftheapp" }, []toolbox.Reason{toolbox.NotFolder}, 404}, // the server knows none
		"an app of part 3": {func(n *phoneNet) string {
			id := n.working(n.pc, folder, "a", "big", wire.Sandbox)
			h := toolHello()
			h.Tools = 4
			n.links(h)
			n.half(n.yes())
			return id
		}, []toolbox.Reason{toolbox.NotFolder}, 409},
	} {
		t.Run(name, func(t *testing.T) {
			n := newPhoneNet(t)
			id := x.does(n)
			if got := <-n.wantsOn("phone", "", id, x.stops...); got.code != x.code {
				t.Errorf("%+v, not %d", got, x.code)
			}
			if x.code == 404 {
				return
			}
			if line, _ := n.line(id); line.Phone || line.On {
				t.Errorf("the page shows it: %+v", line)
			}
		})
	}
}

// An app that answers too late, or for a phone that is gone, changes nothing.
func TestAPhoneThatIsGone(t *testing.T) {
	was := toolTime
	over := make(chan context.CancelFunc, 1)
	toolTime = func(ctx context.Context) (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(ctx)
		over <- cancel
		return ctx, cancel
	}
	defer func() { toolTime = was }()
	n := newPhoneNet(t)
	id := n.working(n.pc, "/home/me/Other", "a", "big", wire.Sandbox)
	got := n.wantsOn("phone", "", id, toolbox.NotFolder)
	c := n.asked()
	(<-over)() // its time is over
	if x := <-got; x.code != 504 {
		t.Errorf("%+v", x)
	}
	if code := n.does("pc", "key", id, c.ID, toolbox.NotFolder); code != 409 {
		t.Error("too late:", code)
	}
	n.said(wire.ToolSaid{ID: c.ID, Code: 200})
	toolTime = was
	got = n.wantsOn("phone", "", id, toolbox.NotFolder)
	c = n.asked()
	var phone string
	for _, d := range n.srv.devices.list() {
		if d.Name == "phone" {
			phone = d.ID
		}
	}
	if code, text := n.says("browser", "", "DELETE", "/api/devices/"+phone, nil, nil); code == 204 {
		t.Fatal(code, text)
	}
	if err := n.srv.devices.remove(phone); err != nil {
		t.Fatal(err)
	}
	if code := n.does("pc", "key", id, c.ID, toolbox.NotFolder); code != 409 || len(n.offers(id).Offers) != 0 {
		t.Error("a phone that was removed:", code)
	}
	n.said(wire.ToolSaid{ID: c.ID, Code: 409, Problem: errToolLate})
	<-got
}

// A card on a phone goes through the app, and a plain yes to it never counts.
func TestACardOnAPhone(t *testing.T) {
	n := newPhoneNet(t)
	id := n.working(n.pc, "/home/me/Other", "a", "big", wire.Sandbox)
	n.posts(id, wire.Event{Kind: wire.Got, ID: n.first(id), OK: true, Src: "r", N: 1})
	ask := askedFor("q", 2)
	ask.Card.Phone, ask.Card.Sum = true, "old"
	n.posts(id, ask)
	for _, body := range []map[string]any{{"id": "q", "ok": true}, {"id": "q", "ok": true, "keep": wire.ThisSession}} {
		if code, _ := n.says("phone", "", "POST", "/api/sessions/"+id+"/answer", body, nil); code != 403 {
			t.Errorf("a yes that does not say to what: %d", code)
		}
	}
	path, out := "/api/sessions/"+id+"/tools/card", make(chan phoneHears, 1)
	go func() {
		code, text := n.says("phone", "", "GET", path+"?id=q", nil, nil)
		out <- phoneHears{code, text}
	}()
	c := n.asked()
	if c.Tool.Do != wire.ToolLook || c.Tool.Ask != "q" {
		t.Errorf("%+v", c.Tool)
	}
	if code := n.does("pc", "key", id, c.ID, toolbox.NotFolder); code != 409 {
		t.Error("the app switches it on for a phone that only looks:", code)
	}
	n.said(wire.ToolSaid{ID: c.ID, Code: 200, Card: &wire.ToolCard{Is: wire.CardNeed, Name: "Notes", Phone: true, Sum: "new"}})
	var card wire.ToolCard
	if x := <-out; x.code != 200 || json.Unmarshal([]byte(x.text), &card) != nil || card.Sum != "new" || !card.Phone {
		t.Errorf("%+v", x)
	}
	go func() {
		code, text := n.says("phone", "", "POST", path, map[string]string{"id": "q", "sum": "new", "how": "session"}, nil)
		out <- phoneHears{code, text}
	}()
	c = n.asked()
	if c.Tool.Do != wire.ToolYes || c.Tool.Sum != "new" || c.Tool.How != "session" || c.By != "phone" {
		t.Errorf("%+v", c.Tool)
	}
	if code := n.does("pc", "key", id, c.ID, toolbox.NotFolder); code != 200 {
		t.Error(code)
	}
	yes := saysYes("q", 3)
	yes.By = "phone"
	n.posts(id, yes)
	n.said(wire.ToolSaid{ID: c.ID, Code: 200})
	if x := <-out; x.code != 200 || len(n.offers(id).Offers) != 1 || len(n.goes(id)) != 1 {
		t.Errorf("%+v", x)
	}
	if code, _ := n.says("phone", "", "POST", path, map[string]string{"id": "none", "sum": "new", "how": "session"}, nil); code != 409 {
		t.Error("a question that is not there:", code)
	}
}

// No address, sign-in, token or ID of an app comes to a phone by these routes, or to an app by what a phone
// asks. Each answer in these tests is looked through for the sign-in, and here for the rest.
func TestWhatAPhoneGets(t *testing.T) {
	n := newPhoneNet(t)
	id := n.working(n.pc, "/home/me/Other", "a", "big", wire.Sandbox)
	texts := []string{}
	get := func(method, path string, body any) {
		t.Helper()
		_, text := n.says("phone", "", method, path, body, nil)
		texts = append(texts, text)
	}
	r := n.rules(n.v, "shop")
	get("POST", "/api/tools/"+n.v.ID+"/less", r)
	r.Folders = append(r.Folders, "other")
	get("POST", "/api/tools/"+n.v.ID+"/less", r)
	get("GET", "/api/sessions/"+id+"/tools", nil)
	get("GET", "/api/tools", nil)
	got := n.wantsOn("phone", "", id, toolbox.NotFolder)
	c := n.asked()
	word, _ := json.Marshal(c)
	n.said(wire.ToolSaid{ID: c.ID, Code: 500, Problem: "this cannot be"})
	texts = append(texts, (<-got).text, string(word))
	get("POST", "/api/tools/"+n.v.ID+"/session", map[string]any{"session": id, "on": false})
	n.leaks("what the app hears", string(word))
	for _, text := range texts {
		if strings.Contains(text, n.made.Address()) || strings.Contains(text, "/mcp") || wordtest.In(text, "client") {
			t.Errorf("it has an address or an ID of an app: %s", text)
		}
	}
}
