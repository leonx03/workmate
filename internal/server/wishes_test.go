package server

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// asksName is what a person on a phone sends for another name of the shop.
type asksName struct {
	ID       string `json:"id"`
	Computer string `json:"computer"`
	Folder   string `json:"folder"`
	wire.Renaming
}

const wish1, wish2 = "thewishofatest1", "thewishofatest2"

// phoned is moving with an app that knows what a phone can ask, and what the server sends to it.
func phoned(t *testing.T) (*moving, *bufio.Reader) {
	m := newMoving(t)
	m.hello.Renames = true
	cmds, _ := m.connect("pc", "key", m.hello)
	return m, cmds
}

func (m *moving) asks(id string) asksName {
	return asksName{ID: id, Computer: m.pc, Folder: shop, Renaming: wire.Renaming{Name: "store"}}
}

func (m *moving) wishes(by, key string, q asksName) (int, string) {
	m.t.Helper()
	resp := m.request(m.t.Context(), by, key, "POST", "/api/folders/rename", q)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, strings.TrimSpace(string(b))
}

func (m *moving) wish(id string) wire.Wish {
	m.t.Helper()
	for _, w := range m.srv.moves.wished() {
		if w.ID == id {
			return w
		}
	}
	return wire.Wish{}
}

// asked gives the next command about another name.
func asked(t *testing.T, r *bufio.Reader) wire.Command {
	t.Helper()
	for {
		if c := command(t, r); c.Type == wire.Rename {
			return c
		}
	}
}

func quickWishes(t *testing.T, d time.Duration) {
	was := wishTime
	wishTime = d
	t.Cleanup(func() { wishTime = was }) // before the server closes, so nothing begins with it any more
}

// Only a person on a device that may approve can ask it. Whoever else tries gets nothing sent.
func TestWhoMayAskAnotherName(t *testing.T) {
	m, cmds := phoned(t)
	m.connect("laptop", "kl", wire.Hello{Renames: true, Rights: []wire.Folder{{Path: `D:\W`}}, Folders: []string{`D:\W`}})
	look := "/api/folders?about=rename&name=store&computer=" + m.pc + "&folder=" + url.QueryEscape(shop)
	for who, x := range map[string][2]string{"a browser beside an agent": {"browser", ""}, "the app": {"pc", "key"}, "an agent on that computer, without the key": {"pc", ""},
		"another computer": {"laptop", "kl"}, "the key from elsewhere": {"phone", "key"}, "somebody else": {"stranger", ""}} {
		if code, text := m.wishes(x[0], x[1], m.asks(wish1)); code != 403 {
			t.Errorf("%s: %d %s", who, code, text)
		}
		if code := m.do(x[0], x[1], "GET", look, nil); code != 403 {
			t.Errorf("%s looks: %d", who, code)
		}
	}
	for what, x := range map[string]struct {
		code int
		is   func(*asksName)
	}{
		"no name":                {400, func(q *asksName) { q.Name = "" }},
		"up":                     {400, func(q *asksName) { q.Name = ".." }},
		"itself":                 {400, func(q *asksName) { q.Name = "." }},
		"a path":                 {400, func(q *asksName) { q.Name = "other/store" }},
		"a path up":              {400, func(q *asksName) { q.Name = "../store" }},
		"a path of Windows":      {400, func(q *asksName) { q.Name = `..\store` }},
		"a whole path":           {400, func(q *asksName) { q.Name = "/w/other/store" }},
		"a disk":                 {400, func(q *asksName) { q.Name = "C:store" }},
		"two lines":              {400, func(q *asksName) { q.Name = "a\nb" }},
		"nothing to see":         {400, func(q *asksName) { q.Name = "\u200b" }},
		"a filler":               {400, func(q *asksName) { q.Name = "\u3164" }},
		"turned round":           {400, func(q *asksName) { q.Name = "a\u202eb" }},
		"too long":               {400, func(q *asksName) { q.Name = strings.Repeat("a", 101) }},
		"a name and a way back":  {400, func(q *asksName) { q.Back = id1 }},
		"no ID":                  {400, func(q *asksName) { q.ID = "" }},
		"a bad ID":               {400, func(q *asksName) { q.ID = "../x" }},
		"a folder elsewhere":     {400, func(q *asksName) { q.Folder = "/other" }},
		"a folder up":            {400, func(q *asksName) { q.Folder = "/w/../other" }},
		"back to an unknown one": {409, func(q *asksName) { q.Name, q.Back = "", "unknown" }},
		"a computer that is off": {409, func(q *asksName) { q.Computer = m.old }},
	} {
		q := m.asks(wish1)
		x.is(&q)
		if code, text := m.wishes("phone", "", q); code != x.code {
			t.Errorf("%s: %d %s, not %d", what, code, text, x.code)
		}
	}
	// Putting back a folder that got another place is moving it.
	for _, x := range []wire.Move{{ID: id1, Computer: m.pc, From: "/w/old/shop", To: shop}, {ID: id2, Computer: m.laptop, From: "/w/old", To: shop}} {
		if err := m.srv.moves.put(move{Move: x}); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]string{id1: "You move a folder in the Workmate window on pc", id2: "cannot be put back"} {
		q := m.asks(wish1)
		q.Name, q.Back = "", id
		if code, text := m.wishes("phone", "", q); code != 409 || !strings.Contains(text, want) {
			t.Errorf("%s: %d %s", want, code, text)
		}
	}
	if x := m.srv.moves.wished(); len(x) > 0 {
		t.Errorf("there are wishes: %+v", x)
	}

	// An older app would not know the word.
	m.hello.Renames = false
	m.link()
	if code, text := m.wishes("phone", "", m.asks(wish1)); code != 409 || text != "Update Workmate on pc first." {
		t.Errorf("an older app: %d %s", code, text)
	}
	if code := m.do("phone", "", "GET", look, nil); code != 409 {
		t.Errorf("a look by an older app: %d", code)
	}
	m.hello.Renames = true
	cmds, _ = m.connect("pc", "key", m.hello)
	if code, text := m.wishes("phone", "", m.asks(wish1)); code != 200 {
		t.Fatal(code, text)
	}
	c := asked(t, cmds) // the first one that was sent at all
	if b, _ := json.Marshal(c.Rename); c.ID != wish1 || c.Folder != shop || c.By != "phone" || string(b) != `{"name":"store"}` {
		t.Errorf("the app got %+v %s", c, b)
	}
}

// From the press to the end, with a second phone, and with an app that asks for more than the wish says.
func TestAWishOfAPhone(t *testing.T) {
	m, _ := phoned(t)
	m.join("tablet", "")
	var both sync.WaitGroup
	for range 3 { // the same press, of which the answer got lost
		both.Go(func() {
			if code, text := m.wishes("phone", "", m.asks(wish1)); code != 200 {
				t.Errorf("%d %s", code, text)
			}
		})
	}
	both.Wait()
	if w := m.wish(wish1); len(m.srv.moves.wished()) != 1 || w.Phase != wire.WishAsked || w.By != "phone" || w.Name != "store" || w.Folder != shop {
		t.Fatalf("%+v", m.srv.moves.wished())
	}
	other := m.asks(wish1)
	other.Name = "other"
	if code, _ := m.wishes("phone", "", other); code != 409 {
		t.Errorf("the same ID for another name: %d", code)
	}
	if code, text := m.wishes("tablet", "", m.asks(wish2)); code != 409 || !strings.Contains(text, "asked that on phone") {
		t.Errorf("another device: %d %s", code, text)
	}

	hold := wire.MoveAsk{Do: wire.MoveHold, ID: wish1, From: shop, To: shopNow, Knows: true, Wish: true}
	for what, is := range map[string]func(*wire.MoveAsk){
		"another name":       func(q *wire.MoveAsk) { q.To = "/w/other" },
		"another place":      func(q *wire.MoveAsk) { q.To = "/w/deep/store" },
		"another folder":     func(q *wire.MoveAsk) { q.From = "/w/shopping" },
		"putting back":       func(q *wire.MoveAsk) { q.Back = id1 },
		"without such a one": func(q *wire.MoveAsk) { q.ID = wish2 },
	} {
		q := hold
		is(&q)
		if code, x, _ := m.says("pc", "key", q); code < 400 || x.Held {
			t.Errorf("%s: %d %+v", what, code, x)
		}
	}
	if err := m.srv.moves.at(m.pc, shop); err != nil {
		t.Fatal(err)
	}
	if x := m.must(hold); !x.Held || m.wish(wish1).Phase != wire.WishHeld {
		t.Fatalf("%+v %+v", x, m.wish(wish1))
	}
	m.must(hold) // the answer got lost
	if code, _ := m.wishes("tablet", "", m.asks(wish2)); code != 409 {
		t.Errorf("while it is held: %d", code)
	}
	m.must(done(wish1, shopNow))
	if w, x := m.wish(wish1), m.srv.moves.shown(); w.Phase != wire.WishDone || len(x) != 1 || x[0].ID != wish1 || x[0].Held {
		t.Fatalf("%+v %+v", w, x)
	}
	// The press comes once more, and nothing happens.
	if code, _ := m.wishes("phone", "", m.asks(wish1)); code != 200 || m.wish(wish1).Phase != wire.WishDone {
		t.Errorf("%d %+v", code, m.wish(wish1))
	}

	// Its old name back. The app says for whom it was, and nobody else can.
	if code, _, _ := m.says("laptop", "kl", wire.MoveAsk{Do: wire.MoveLeft, ID: wish1}); code != 403 {
		t.Errorf("another computer leaves it: %d", code)
	}
	look := m.must(wire.MoveAsk{Do: wire.MoveLook, From: shopNow, To: shop, Back: wish1})
	if len(look.Before) != 2 || !sameOthers(look.JoinedBy, look.Before) || look.Joins != (wire.Along{}) {
		t.Errorf("who had it before: %+v, and who has it: %+v %+v", look.Before, look.JoinedBy, look.Joins)
	}
	back := asksName{ID: wish2, Computer: m.pc, Folder: shopNow, Renaming: wire.Renaming{Back: wish1}}
	if code, text := m.wishes("tablet", "", back); code != 200 || m.wish(wish2).Name != "shop" {
		t.Fatalf("%d %s %+v", code, text, m.wish(wish2))
	}
	m.must(wire.MoveAsk{Do: wire.MoveLetGo, ID: wish2, Not: &wire.NotRenamed{Why: "a session is at work"}})
	if w := m.wish(wish2); w.Phase != wire.WishNot || w.Why != "a session is at work" {
		t.Errorf("%+v", w)
	}
	m.must(wire.MoveAsk{Do: wire.MoveLeft, ID: wish1})
	back.ID = "thewishofatest3"
	if code, _ := m.wishes("tablet", "", back); code != 409 || !m.srv.moves.shown()[0].Over {
		t.Errorf("after somebody left it: %d", code)
	}
}

// A phone that is unlinked right after the press asks nothing any more. What the app began with, and what
// another phone asks, goes on.
func TestAWishOfAPhoneThatIsUnlinked(t *testing.T) {
	m, _ := phoned(t)
	tablet := m.join("tablet", "")
	hold := func(id string) wire.MoveAsk {
		return wire.MoveAsk{Do: wire.MoveHold, ID: id, From: shop, To: shopNow, Knows: true, Wish: true}
	}
	if code, text := m.wishes("tablet", "", m.asks(wish1)); code != 200 {
		t.Fatal(code, text)
	}
	if err := m.srv.Remove(tablet); err != nil {
		t.Fatal(err)
	}
	if w := m.wish(wish1); w.Phase != wire.WishNot || w.Why != "tablet is not linked any more. Nothing was renamed." {
		t.Errorf("%+v", w)
	}
	for _, q := range []wire.MoveAsk{{Do: wire.MoveBusy, ID: wish1}, hold(wish1)} {
		if code, x, _ := m.says("pc", "key", q); code != 409 || x.Held {
			t.Errorf("%s after that: %d %+v", q.Do, code, x)
		}
	}
	if len(m.srv.moves.shown()) > 0 {
		t.Errorf("it is held: %+v", m.srv.moves.shown())
	}

	// And if that happens while the server looks at what it asks.
	c := caller{id: tablet, name: "tablet", mayApprove: true}
	if _, err := m.srv.wish(c, wire.Wish{ID: wish2, Computer: m.pc, Folder: shop, Name: "store"}, ""); err == nil || err.Error() != notRenamedHere || m.wish(wish2).ID != "" {
		t.Errorf("a device that is not linked any more: %v, %+v", err, m.wish(wish2))
	}

	tablet = m.join("tablet", "")
	if code, text := m.wishes("phone", "", m.asks(wish2)); code != 200 {
		t.Fatal(code, text)
	}
	if err := m.srv.Remove(tablet); err != nil {
		t.Fatal(err)
	}
	if w := m.wish(wish2); w.Phase != wire.WishAsked {
		t.Errorf("that of another phone: %+v", w)
	}
	if x := m.must(hold(wish2)); !x.Held {
		t.Fatalf("%+v", x)
	}
	if err := m.srv.Remove(m.wish(wish2).Device); err != nil {
		t.Fatal(err)
	}
	m.must(done(wish2, shopNow))
	if w := m.wish(wish2); w.Phase != wire.WishDone {
		t.Errorf("the app was at work on it: %+v", w)
	}
}

// An app that does not begin in time gets nothing any more, and one that is at work gets more time.
func TestAWishIsTakenBack(t *testing.T) {
	quickWishes(t, 300*time.Millisecond)
	m, _ := phoned(t)
	before := m.all()
	if code, text := m.wishes("phone", "", m.asks(wish1)); code != 200 {
		t.Fatal(code, text)
	}
	for range 8 {
		time.Sleep(100 * time.Millisecond)
		m.must(wire.MoveAsk{Do: wire.MoveBusy, ID: wish1})
	}
	for began := time.Now(); m.wish(wish1).Phase == wire.WishAsked; time.Sleep(20 * time.Millisecond) {
		if time.Since(began) > 10*time.Second {
			t.Fatal("it is not taken back")
		}
	}
	if w := m.wish(wish1); w.Phase != wire.WishNot || w.Why != "pc does not answer. Nothing was renamed." {
		t.Errorf("%+v", w)
	}
	for _, q := range []wire.MoveAsk{{Do: wire.MoveBusy, ID: wish1}, {Do: wire.MoveHold, ID: wish1, From: shop, To: shopNow, Knows: true, Wish: true}, done(wish1, shopNow)} {
		if code, x, text := m.says("pc", "key", q); code != 409 || x.Held || x.Done {
			t.Errorf("%s, too late: %d %s", q.Do, code, text)
		}
	}
	if m.must(wire.MoveAsk{Do: wire.MoveLetGo, ID: wish1, Not: &wire.NotRenamed{Why: "too late"}}); m.wish(wish1).Why == "too late" {
		t.Error("the end is another one now")
	}
	if m.srv.moves.at(m.pc, shop) != nil || m.all() != before {
		t.Error("something changed")
	}
	if code, text := m.wishes("phone", "", m.asks(wish2)); code != 200 {
		t.Errorf("after that: %d %s", code, text)
	}
}

// The server, the app or the computer stops while a phone waits, and the phone hears how it ended.
func TestAWishThatStops(t *testing.T) {
	m, _ := phoned(t)
	hold := func(id string) {
		t.Helper()
		if code, text := m.wishes("phone", "", m.asks(id)); code != 200 {
			t.Fatal(code, text)
		}
		m.must(wire.MoveAsk{Do: wire.MoveHold, ID: id, From: shop, To: shopNow, Knows: true, Wish: true})
	}
	if code, text := m.wishes("phone", "", m.asks(wish1)); code != 200 {
		t.Fatal(code, text)
	}
	m.restart()
	if w := m.wish(wish1); w.Phase != wire.WishNot || !strings.Contains(w.Why, "The server stopped before pc began") {
		t.Errorf("%+v", w)
	}
	m.link()
	if code, _, _ := m.says("pc", "key", wire.MoveAsk{Do: wire.MoveHold, ID: wish1, From: shop, To: shopNow, Knows: true, Wish: true}); code != 409 {
		t.Errorf("after the server began again: %d", code)
	}

	hold(wish2)
	m.restart()
	if w := m.wish(wish2); w.Phase != wire.WishHeld {
		t.Errorf("%+v", w)
	}
	m.link()
	m.must(wire.MoveAsk{Do: wire.MoveLetGo}) // an app that began again, and only knows that nothing goes on
	if w := m.wish(wish2); w.Phase != wire.WishNot || w.Why != "pc stopped before it began." {
		t.Errorf("%+v", w)
	}

	hold("thewishofatest3")
	m.srv.moves.step = func(string) error { return errors.New("stopped") }
	if code, _, _ := m.says("pc", "key", done("thewishofatest3", shopNow)); code == 200 {
		t.Fatal("it did not stop")
	}
	m.restart()
	if w := m.wish("thewishofatest3"); w.Phase != wire.WishDone {
		t.Errorf("the server finished it: %+v", w)
	}
	m.link()
	m.hello.Folders, m.hello.Rights = []string{"/w"}, []wire.Folder{{Path: "/w"}}
	m.link()
	if code, text := m.wishes("phone", "", asksName{ID: "thewishofatest4", Computer: m.pc, Folder: shopNow, Renaming: wire.Renaming{Name: "x"}}); code != 200 {
		t.Fatal(code, text)
	}
	if err := m.srv.Remove(m.pc); err != nil {
		t.Fatal(err)
	}
	if x := m.srv.moves.wished(); len(x) > 0 {
		t.Errorf("of a computer that was removed: %+v", x)
	}
}

// What ended does not pile up, and what goes on is never dropped.
func TestTheLastWishes(t *testing.T) {
	m, _ := phoned(t)
	m.srv.moves.changeWishes(func(all []wire.Wish) []wire.Wish {
		all = append(all, wire.Wish{ID: "goes on", Phase: wire.WishHeld})
		for range mostWishes + 5 {
			all = append(all, wire.Wish{ID: "over", Phase: wire.WishNot})
		}
		return append(all, wire.Wish{ID: "last", Phase: wire.WishDone})
	})
	x := m.srv.moves.wished()
	if len(x) != mostWishes+1 || x[0].ID != "goes on" || x[len(x)-1].ID != "last" || slices.ContainsFunc(x, func(w wire.Wish) bool { return w.ID == "" }) {
		t.Errorf("%+v", x)
	}
}

// heard is all that a device gets over one open page.
type heard struct {
	mu   sync.Mutex
	text strings.Builder
}

func (h *heard) all() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.text.String()
}

// last is the newest state in it.
func (h *heard) last() (s wire.State) {
	text := h.all()
	if i := strings.LastIndex(text, "event: state\ndata: "); i >= 0 {
		line, _, whole := strings.Cut(text[i+len("event: state\ndata: "):], "\n\n")
		if whole {
			json.Unmarshal([]byte(line), &s)
		}
	}
	return s
}

func (m *moving) hears(by, key string) *heard {
	m.t.Helper()
	resp := m.request(m.t.Context(), by, key, "GET", "/api/live", nil)
	if resp.StatusCode != 200 {
		m.t.Fatal(by, resp.Status)
	}
	h := &heard{}
	go func() {
		defer resp.Body.Close()
		for b := make([]byte, 32<<10); ; {
			n, err := resp.Body.Read(b)
			h.mu.Lock()
			h.text.Write(b[:n])
			h.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return h
}

// Every linked device reads why a folder kept its name, with the name that was asked and those of other
// folders in the reason, also one that may not approve. Asking for another name, or looking what is in
// the way of one, stays for who may.
func TestWhoReadsWhyAFolderKeptItsName(t *testing.T) {
	const asked, named = "secret-shop", "secret-other"
	m, cmds := phoned(t)
	m.join("tablet", "")
	m.connect("laptop", "kl", wire.Hello{Renames: true})
	reads := map[string]*heard{"the phone": m.hears("phone", ""), "the computer itself": m.hears("pc", "key"), "a browser beside an agent": m.hears("browser", ""), "another computer": m.hears("laptop", "kl")}
	ended := func(h *heard, id string) (w wire.Wish) {
		t.Helper()
		m.until("it hears how it ended", func() bool {
			for _, x := range h.last().Wishes {
				if x.ID == id && x.Phase == wire.WishNot {
					w = x
				}
			}
			return w.ID != ""
		})
		return w
	}
	why := "Do this in the Workmate window on pc, because " + named + " is open for one repository on GitHub, and a new name closes that."
	ask := m.asks(wish1)
	ask.Name = asked
	if code, text := m.wishes("phone", "", ask); code != 200 || !strings.Contains(text, asked) {
		t.Fatal(code, text)
	}
	m.must(wire.MoveAsk{Do: wire.MoveLetGo, ID: wish1, Not: &wire.NotRenamed{Why: why}})
	all := func(who string, w wire.Wish) {
		t.Helper()
		if w.Why != why || w.Name != asked || w.Folder != shop {
			t.Errorf("%s: %+v", who, w)
		}
	}
	for who, h := range reads {
		all(who, ended(h, wish1))
	}

	// That more is lost than somebody saw is a reason too.
	ask.ID = wish2
	if code, text := m.wishes("phone", "", ask); code != 200 {
		t.Fatal(code, text)
	}
	m.must(wire.MoveAsk{Do: wire.MoveLetGo, ID: wish2, Not: &wire.NotRenamed{More: true}})
	for who, h := range reads {
		if w := ended(h, wish2); !w.More || w.Name != asked {
			t.Errorf("%s: %+v", who, w)
		}
	}

	// A page that opens later, also after a new start of the server, and the other ways to ask.
	look := "/api/folders?about=rename&computer=" + m.pc + "&folder=" + url.QueryEscape(shop)
	later := func(who, by, key string) {
		t.Helper()
		all(who+" later", ended(m.hears(by, key), wish1))
		if code, text := m.wishes(by, key, ask); code != 403 || strings.Contains(text, "secret") {
			t.Errorf("%s asks: %d %s", who, code, text)
		}
		resp := m.request(t.Context(), by, key, "GET", look, nil)
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 403 || strings.Contains(string(b), "secret") {
			t.Errorf("%s looks: %d %s", who, resp.StatusCode, b)
		}
	}
	later("a browser beside an agent", "browser", "")
	m.restart()
	cmds, _ = m.connect("pc", "key", m.hello)
	later("the browser after a new start", "browser", "")
	later("another computer after a new start", "laptop", "kl")

	// The tablet turns out to be a browser beside an agent while its page is open and a look goes on.
	tablet := m.hears("tablet", "")
	all("the tablet", ended(tablet, wish1))
	type answer struct {
		code int
		text string
	}
	looks := func() (string, chan answer) {
		looked := make(chan answer, 1)
		go func() {
			resp := m.request(t.Context(), "tablet", "", "GET", look+"&name=store", nil)
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			looked <- answer{resp.StatusCode, string(b)}
		}()
		c := command(t, cmds)
		for c.Type != wire.Look {
			c = command(t, cmds)
		}
		return c.ID, looked
	}
	fine, looked := looks()
	wrong, failed := looks()
	addrs := func(list ...string) {
		t.Helper()
		if err := m.srv.devices.addrs(m.pc, list); err != nil {
			t.Fatal(err)
		}
		m.srv.pushState()
	}
	was := len(tablet.all())
	addrs("addr-of-browser", "addr-of-tablet")
	m.until("the tablet hears that it may not approve", func() bool {
		text := tablet.all()[was:]
		return strings.Contains(text, "event: me\n") && strings.Contains(text, named)
	})
	all("the tablet that may not approve", ended(tablet, wish1))
	m.do("pc", "key", "POST", "/api/app/looked", wire.Looked{ID: fine, Rename: json.RawMessage(`{"inWay":[{"what":"window","text":"` + named + `"}]}`)})
	m.do("pc", "key", "POST", "/api/app/looked", wire.Looked{ID: wrong, Problem: named + " cannot be looked at"})
	for what, got := range map[string]chan answer{"a look": looked, "one that ends with a problem": failed} {
		if x := <-got; x.code != 403 || strings.Contains(x.text, "secret") {
			t.Errorf("%s that was going on: %d %s", what, x.code, x.text)
		}
	}
	was = len(tablet.all())
	addrs("addr-of-browser")
	m.until("the tablet hears that it may again", func() bool { return strings.Contains(tablet.all()[was:], "event: me\n") })
}
