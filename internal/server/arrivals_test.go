package server

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
	"github.com/leonx03/workmate/internal/wordtest"
)

// yard is a computer with a work folder and one in it that is unlinked, with its window,
// a browser beside its agents, two phones and another computer.
type yard struct {
	*net
	pc, far string
	hello   wire.Hello
	heard   chan wire.Command
	cut     func()
}

func newYard(t *testing.T) *yard {
	n := newNet(t)
	y := &yard{net: n, pc: n.join("pc", "key"), far: n.join("other", "key2")}
	for _, who := range []string{"phone", "tablet", "browser"} {
		n.join(who, "")
	}
	who := map[string]wire.Rule{"a": rights.Default, "b": {Use: wire.No}, "o": rights.Default}
	models := []wire.Model{{ID: "m", Name: "M"}, {ID: "blind", Name: "Blind", Images: wire.No}}
	y.hello = wire.Hello{Files: true, Looks: true, Gets: true, Live: []string{}, Addrs: []string{"addr-of-browser"}, Folders: []string{"/w", "/w/shut", "/other"},
		Accounts: []wire.Account{{ID: "a", Name: "A", Kind: wire.Claude, SignedIn: true, Models: models}, {ID: "b", Name: "B", Kind: wire.Claude, SignedIn: true, Models: models}},
		Rights:   []wire.Folder{{Path: "/w", Root: true, Direct: true, Who: who}, {Path: "/w/shut", Direct: true, Local: true, Who: who}, {Path: "/other", Direct: true, Who: who}}}
	y.on()
	return y
}

// on links the computer, and reads the list of arrivals that it hears first.
func (y *yard) on() (known []string) {
	y.t.Helper()
	r, cut := y.connect("pc", "key", y.hello)
	heard := make(chan wire.Command, 100)
	y.heard, y.cut = heard, cut
	go func() {
		defer close(heard)
		for {
			l, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if v, ok := strings.CutPrefix(l, "data: "); ok {
				var c wire.Command
				json.Unmarshal([]byte(v), &c)
				if c.Type != wire.Narrow {
					heard <- c
				}
			}
		}
	}()
	c := y.hears()
	if c.Type != wire.Arrivals {
		y.t.Fatalf("it first hears %+v", c)
	}
	return c.Only
}

func (y *yard) off() {
	y.t.Helper()
	y.cut()
	y.until("it is off", func() bool { return y.srv.linkOf(y.pc) == nil })
}

func (y *yard) hears() wire.Command {
	y.t.Helper()
	select {
	case c, open := <-y.heard:
		if !open {
			y.t.Fatal("the connection ended")
		}
		return c
	case <-time.After(inTime):
		y.t.Fatal("the computer hears nothing")
	}
	return wire.Command{}
}

// job is the next thing that the app has to do with an arrival.
func (y *yard) job() wire.Arriving {
	y.t.Helper()
	c := y.hears()
	if c.Type != wire.Arrive || c.Arrive == nil {
		y.t.Fatalf("%+v", c)
	}
	return *c.Arrive
}

// quiet says so if the computer heard something that it should not.
func (y *yard) quiet(when string) {
	y.t.Helper()
	y.srv.linkOf(y.pc).send(wire.Command{Type: "here"})
	if c := y.hears(); c.Type != "here" {
		y.t.Errorf("%s: it hears %+v %+v", when, c, c.Arrive)
	}
}

type fields map[string]any

func (y *yard) form(more fields) fields {
	f := fields{"id": store.NewID(), "computer": y.pc, "folder": "/w/shop", "account": "a", "model": "m", "text": "build a shop\nwith a secret door", "get": wire.Get{Repo: "me/shop"}}
	maps.Copy(f, more)
	return f
}

func (y *yard) press(who, key string, f fields) (code int, head http.Header, text string) {
	y.t.Helper()
	resp := y.request(y.t.Context(), who, key, "POST", "/api/arrivals", f)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, strings.TrimSpace(string(b))
}

// begins presses on a phone, and gives the ID.
func (y *yard) begins(more fields) string {
	y.t.Helper()
	f := y.form(more)
	if code, _, why := y.press("phone", "", f); code != 200 {
		y.t.Fatal(code, why)
	}
	return f["id"].(string)
}

func (y *yard) word(who, key, id string, n int64, do string, form fields) (int, string) {
	y.t.Helper()
	q := fields{"n": n, "do": do}
	if form != nil {
		q["start"] = form
	}
	resp := y.request(y.t.Context(), who, key, "POST", "/api/arrivals/"+id, q)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, strings.TrimSpace(string(b))
}

func (y *yard) tells(x wire.Arrived) {
	y.t.Helper()
	if code := y.do("pc", "key", "POST", "/api/app/arrival", x); code != 204 {
		y.t.Fatal(code)
	}
}

func (y *yard) fails(id string, n int64, kind string) {
	y.t.Helper()
	x := wire.Arrived{ID: id, N: n, Problem: &wire.Trouble{Kind: kind, Text: "it did not work"}}
	if kind == wire.TroubleHere {
		x.Problem.At = "/w/elsewhere"
	}
	y.tells(x)
}

func (y *yard) sees(who, id string) (x wire.Waiting, session bool, code int) {
	y.t.Helper()
	resp := y.request(y.t.Context(), who, "", "GET", "/api/arrivals/"+id, nil)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var s struct{ Session bool }
	json.Unmarshal(b, &x)
	json.Unmarshal(b, &s)
	return x, s.Session, resp.StatusCode
}

// begun takes what the app hears once the session is there.
func (y *yard) begun(id, text string) wire.Command {
	y.t.Helper()
	c := y.hears()
	if c.Type != wire.User || c.Session != id || c.Text != text {
		y.t.Fatalf("%+v", c)
	}
	if over := y.job(); over.ID != id || over.Do != wire.ArriveOver {
		y.t.Errorf("%+v", over)
	}
	if left := y.srv.arrivals.list(); slices.ContainsFunc(left, func(x arrival) bool { return x.ID == id }) {
		y.t.Error("the arrival is still there")
	}
	return c
}

// again is a new start of the server.
func (y *yard) again(meanwhile func(dir string)) {
	y.t.Helper()
	y.cut()
	opt := y.srv.opt
	y.srv.Close()
	if meanwhile != nil {
		meanwhile(opt.Dir)
	}
	srv, err := New(opt)
	if err != nil {
		y.t.Fatal(err)
	}
	hs := httptest.NewServer(srv)
	y.t.Cleanup(srv.Close)
	y.t.Cleanup(hs.Close)
	y.t.Cleanup(hs.CloseClientConnections)
	y.srv, y.url = srv, hs.URL
}

func TestAStartWaitsForItsFolder(t *testing.T) {
	y := newYard(t)
	_, file := y.bring("phone", "", "i.png", strings.NewReader(png))
	f := y.form(fields{"files": []string{file.ID}, "effort": "high", "role": wire.Lead})
	id := f["id"].(string)
	if code, _, why := y.press("phone", "", f); code != 200 {
		t.Fatal(code, why)
	}
	if got, want := y.job(), (wire.Arriving{ID: id, N: 1, Do: wire.ArriveGet, Folder: "/w/shop", Get: wire.Get{Repo: "me/shop"}, Phone: true}); got != want {
		t.Errorf("%+v", got)
	}
	if len(y.srv.store.List()) > 0 {
		t.Error("there is a session before its folder is there")
	}
	if y.srv.Empty() {
		t.Error("a server with a task in it counts as empty")
	}
	// All pages see what it is, and only one that shows it gets the task.
	list, _ := json.Marshal(y.srv.state().Arrivals)
	if s := string(list); !strings.Contains(s, "build a shop") || !strings.Contains(s, "me/shop") || wordtest.In(s, "secret") || strings.Contains(s, "i.png") {
		t.Errorf("%s", s)
	}
	for _, who := range []string{"phone", "tablet", "browser"} {
		x, _, code := y.sees(who, id)
		if code != 200 || x.Text != "build a shop\nwith a secret door" || len(x.Files) != 1 || x.Files[0] != file || x.Account != "a" || x.Model != "m" || x.Effort != "high" || x.Role != wire.Lead || x.Place != wire.Direct || x.By != "phone" || x.At == 0 || !slices.Equal(x.Ways, []string{wire.WayStop}) {
			t.Errorf("%s: %d %+v", who, code, x)
		}
		if code, text := y.text(who, "GET", "/api/sessions/"+id+"/files/"+file.ID, nil); code != 200 || text != png {
			t.Errorf("%s gets the file: %d", who, code)
		}
	}
	resp := y.request(t.Context(), "phone", "", "GET", "/api/diagnostics", nil)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.Header.Get("X-Workmate-Arrivals") != "1" || strings.Contains(string(b), "shop") {
		t.Errorf("the diagnosis: %v %s", resp.Header, b)
	}

	y.tells(wire.Arrived{ID: id, N: 1, Step: wire.StepGet})
	if x, _, _ := y.sees("phone", id); x.Step != wire.StepGet {
		t.Errorf("%+v", x)
	}
	// Nobody else says how it goes, and not of another number.
	y.do("other", "key2", "POST", "/api/app/arrival", wire.Arrived{ID: id, N: 1, There: true})
	y.tells(wire.Arrived{ID: id, N: 2, There: true})
	y.tells(wire.Arrived{ID: id, N: 0, Problem: &wire.Trouble{Kind: wire.TroubleFull}})
	if x, ok := y.srv.arrivals.get(id); !ok || x.Ready || x.Problem != nil || len(y.srv.store.List()) > 0 {
		t.Errorf("%+v", x)
	}

	y.tells(wire.Arrived{ID: id, N: 1, Made: wire.Made{Folder: true, Linked: true}, There: true})
	c := y.begun(id, "build a shop\nwith a secret door")
	if c.Folder != "/w/shop" || c.Account != "a" || c.Model != "m" || c.Effort != "high" || c.Role != wire.Lead || len(c.Files) != 1 || c.Files[0] != file {
		t.Errorf("%+v", c)
	}
	if got, _ := y.srv.added.get(file.ID); got.Session != id {
		t.Errorf("the file: %+v", got)
	}
	// The same press once more, and the address of the arrival, lead to the session.
	if code, _, text := y.press("phone", "", f); code != 200 || !strings.Contains(text, `"session":true`) || !strings.Contains(text, id) {
		t.Errorf("%d %s", code, text)
	}
	if _, session, code := y.sees("tablet", id); code != 200 || !session {
		t.Errorf("%d %v", code, session)
	}
	if code, text := y.word("phone", "", id, 1, wire.WayStop, nil); code != 200 || !strings.Contains(text, `"session":true`) {
		t.Errorf("a word that comes late: %d %s", code, text)
	}
	y.tells(wire.Arrived{ID: id, N: 1, There: true})
	y.quiet("told twice")
	if n := len(y.srv.store.List()); n != 1 {
		t.Errorf("%d sessions", n)
	}
	if b, _ := os.ReadFile(y.srv.arrivals.path); strings.Contains(string(b), "shop") {
		t.Errorf("something of it stays: %s", b)
	}
}

func TestTheSamePressTwice(t *testing.T) {
	y := newYard(t)
	_, file := y.bring("phone", "", "i.png", strings.NewReader(png))
	f := y.form(fields{"files": []string{file.ID}})
	var all sync.WaitGroup
	for range 12 {
		all.Go(func() {
			if code, _, text := y.press("phone", "", f); code != 200 || !strings.Contains(text, f["id"].(string)) {
				t.Errorf("%d %s", code, text)
			}
		})
	}
	all.Wait()
	y.job()
	y.quiet("the same press")
	if n := len(y.srv.arrivals.list()); n != 1 {
		t.Fatalf("%d arrivals", n)
	}
	// Another start for the same place or the same repository gets the way to this one.
	for what, more := range map[string]fields{
		"the folder":                  {"get": wire.Get{Repo: "me/other"}},
		"the folder in other letters": {"folder": "/w/SHOP", "get": wire.Get{Repo: "me/other"}},
		"the repository":              {"folder": "/w/shop-2"},
		"it in other letters":         {"folder": "/w/shop-2", "get": wire.Get{Repo: "Me/SHOP", New: true}},
	} {
		if code, head, _ := y.press("tablet", "", y.form(more)); code != 409 || head.Get("X-Workmate-Arrival") != f["id"] {
			t.Errorf("%s: %d %v", what, code, head)
		}
	}
	for _, bad := range []fields{{"id": "x"}, {"id": ""}, {"text": " "}, {"role": wire.Coordinator}, {"role": "king"}, {"folder": "/w"}, {"folder": "/elsewhere/x"}, {"folder": "/w/../x"}, {"get": wire.Get{Repo: "shop"}},
		{"get": wire.Get{Repo: "me/a/b"}}, {"get": wire.Get{Repo: "me/there", Public: true}}, {"account": "b"}, {"account": "none"}, {"place": wire.Sandbox}, {"files": []string{"gone"}}} {
		more := fields{"folder": "/w/new", "get": wire.Get{Repo: "me/new"}}
		maps.Copy(more, bad)
		if code, _, why := y.press("phone", "", y.form(more)); code != 400 {
			t.Errorf("%v: %d %s", bad, code, why)
		}
	}
	for i := len(y.srv.arrivals.list()); i < wire.MostArrivals; i++ {
		name := string(rune('a' + i))
		y.begins(fields{"folder": "/w/" + name, "get": wire.Get{Repo: "me/" + name}})
	}
	if code, _, why := y.press("phone", "", y.form(fields{"folder": "/w/more", "get": wire.Get{Repo: "me/more"}})); code != 409 || !strings.HasPrefix(why, "20 starts wait") {
		t.Errorf("one too many: %d %s", code, why)
	}
}

// Each row of who may do it, as far as the server refuses it.
func TestWhoMayBeginInARepository(t *testing.T) {
	y := newYard(t)
	private, public := wire.Get{Repo: "me/shop", New: true}, wire.Get{Repo: "me/shop", New: true, Public: true}
	for _, x := range []struct {
		what, who, key string
		more           fields
		code           int
		says           string
	}{
		{"a phone, one that is there", "phone", "", nil, 200, ""},
		{"a phone, a new private one", "phone", "", fields{"get": private}, 200, ""},
		{"a phone, a public one", "phone", "", fields{"get": public}, 403, "can only be made in the Workmate window on pc"},
		{"a phone, in an unlinked folder", "phone", "", fields{"folder": "/w/shut/in/shop"}, 403, "shut is not linked to GitHub, and what is in it stays on pc. A linked folder in it can only be made in the Workmate window on pc. You can choose another folder."},
		{"the window", "pc", "key", nil, 200, ""},
		{"the window, a public one", "pc", "key", fields{"get": public}, 200, ""},
		{"the window, in an unlinked folder", "pc", "key", fields{"folder": "/w/shut/shop"}, 200, ""},
		{"the window of another computer", "other", "key2", nil, 403, "only the window of that computer"},
		{"a browser beside agents", "browser", "", nil, 403, "use the Workmate window"},
		{"a stranger", "stranger", "", nil, 403, ""},
	} {
		f := y.form(x.more)
		code, _, why := y.press(x.who, x.key, f)
		if code != x.code || !strings.Contains(why, x.says) {
			t.Errorf("%s: %d %s", x.what, code, why)
		}
		if code != 200 {
			if len(y.srv.arrivals.list()) > 0 {
				t.Fatalf("%s: it is kept", x.what)
			}
			y.quiet(x.what)
			continue
		}
		if got := y.job(); got.Phone != (x.who == "phone") {
			t.Errorf("%s: %+v", x.what, got)
		}
		y.fails(f["id"].(string), 1, wire.TroubleBroke)
		// Who may not begin one may not go on with it either.
		for _, do := range []string{wire.WayAgain, wire.WayOther, wire.WayLeave} {
			for who, key := range map[string]string{"browser": "", "other": "key2", "stranger": ""} {
				if code, _ := y.word(who, key, f["id"].(string), 1, do, y.form(nil)); code != 403 {
					t.Errorf("%s: %s may %s it: %d", x.what, who, do, code)
				}
			}
		}
		if code, why := y.word("phone", "", f["id"].(string), 1, wire.WayLeave, nil); code != 200 {
			t.Fatal(code, why)
		}
		y.job()
	}

	// What needs the window: a phone may do all but try it again.
	for what, more := range map[string]fields{"public": {"get": public}, "in an unlinked folder": {"get": private, "folder": "/w/shut/shop"}} {
		f := y.form(more)
		id := f["id"].(string)
		if code, _, why := y.press("pc", "key", f); code != 200 {
			t.Fatal(code, why)
		}
		y.job()
		y.fails(id, 1, wire.TroubleWindow)
		if x, _, _ := y.sees("phone", id); !x.Window {
			t.Errorf("%s: the page does not hear that it needs the window", what)
		}
		if code, why := y.word("phone", "", id, 1, wire.WayAgain, nil); code != 403 || why != "Do this in the Workmate window on pc." {
			t.Errorf("%s, again: %d %s", what, code, why)
		}
		if code, _ := y.word("phone", "", id, 1, wire.WayOther, y.form(more)); code != 403 {
			t.Errorf("%s, the same as another choice: %d", what, code)
		}
		y.quiet(what)
		if code, why := y.word("pc", "key", id, 1, wire.WayAgain, nil); code != 200 {
			t.Errorf("%s, the window: %d %s", what, code, why)
		}
		if got := y.job(); got.N != 2 || got.Phone || got.Do != wire.ArriveGet {
			t.Errorf("%+v", got)
		}
		if code, why := y.word("phone", "", id, 2, wire.WayStop, nil); code != 200 {
			t.Errorf("%s, stop: %d %s", what, code, why)
		}
		y.job()
		y.fails(id, 3, wire.TroubleStopped)
		if code, why := y.word("phone", "", id, 3, wire.WayBare, nil); code != 200 {
			t.Errorf("%s, without GitHub: %d %s", what, code, why)
		}
		if got := y.job(); got.Do != wire.ArriveBare || !got.Phone {
			t.Errorf("%+v", got)
		}
		y.fails(id, 4, wire.TroubleOther)
		if code, why := y.word("phone", "", id, 4, wire.WayAgain, nil); code != 200 { // still without GitHub
			t.Errorf("%s, that again: %d %s", what, code, why)
		}
		if got := y.job(); got.Do != wire.ArriveBare {
			t.Errorf("%+v", got)
		}
		y.fails(id, 5, wire.TroubleOther)
		if code, why := y.word("phone", "", id, 5, wire.WayOther, y.form(fields{"folder": "/w/shop"})); code != 200 {
			t.Errorf("%s, another one: %d %s", what, code, why)
		}
		if got := y.job(); got.Do != wire.ArriveGet || got.Folder != "/w/shop" || got.Get != (wire.Get{Repo: "me/shop"}) {
			t.Errorf("%+v", got)
		}
		y.fails(id, 6, wire.TroubleBroke)
		if code, why := y.word("phone", "", id, 6, wire.WayLeave, nil); code != 200 {
			t.Errorf("%s, throw away: %d %s", what, code, why)
		}
		y.job()
	}

	y.off()
	if code, _, _ := y.press("phone", "", y.form(nil)); code != 409 {
		t.Errorf("a computer that is off: %d", code)
	}
	y.hello.Gets = false
	r, cut := y.connect("pc", "key", y.hello)
	defer cut()
	go io.Copy(io.Discard, r)
	if code, _, why := y.press("phone", "", y.form(nil)); code != 409 || why != "Update Workmate on pc first." {
		t.Errorf("an older app: %d %s", code, why)
	}
}

// Of two devices the first one counts, and the other hears that something changed.
// Rules that a folder left behind would count for the new one, on Windows in any capitals.
func TestAPlaceThatHasRulesAlready(t *testing.T) {
	y := newYard(t)
	y.off()
	who := y.hello.Rights[0].Who
	was := slices.Clone(y.hello.Rights)
	y.hello.Rights = append(slices.Clone(was), wire.Folder{Path: `C:\w`, Root: true, Direct: true, Who: who}, wire.Folder{Path: `C:\w\shut`, Direct: true, Local: true, Who: who},
		wire.Folder{Path: `C:\w\shut\Old`, Direct: true, Who: who}, wire.Folder{Path: "/w/Old", Direct: true, Who: who})
	y.on()
	for _, folder := range []string{`C:\w\shut\old`, `C:\w\shut\Old`, `C:\W\SHUT\OLD`, "/w/Old", "/w/old"} {
		for who, key := range map[string]string{"phone": "", "pc": "key"} {
			for _, get := range []wire.Get{{Repo: "me/shop"}, {Repo: "me/shop", New: true}} {
				if code, _, why := y.press(who, key, y.form(fields{"folder": folder, "get": get})); code != 400 || !strings.Contains(why, "There are rules for ") {
					t.Errorf("%s, %s: %d %s", who, folder, code, why)
				}
			}
		}
	}
	y.quiet("a place with rules")
	// The one around it still counts.
	if code, _, why := y.press("phone", "", y.form(fields{"folder": `C:\w\shut\new`})); code != 403 {
		t.Errorf("a phone, in an unlinked folder: %d %s", code, why)
	}

	// Rules of exactly this name can be its own, once it began. Others are not.
	id := y.begins(nil)
	y.job()
	y.fails(id, 1, wire.TroubleBroke)
	news := func(path string) {
		t.Helper()
		if code := y.do("pc", "key", "POST", "/api/app/folders", append(slices.Clone(was), wire.Folder{Path: path, Direct: true, Who: who})); code != 204 {
			t.Fatal(code)
		}
	}
	news("/w/SHOP")
	if code, why := y.word("phone", "", id, 1, wire.WayAgain, nil); code != 400 || !strings.Contains(why, "/w/SHOP") {
		t.Errorf("again: %d %s", code, why)
	}
	news("/w/shop")
	if code, why := y.word("phone", "", id, 1, wire.WayOther, y.form(nil)); code != 200 {
		t.Errorf("the same place: %d %s", code, why)
	}
	y.job()
	y.fails(id, 2, wire.TroubleBroke)
	if code, why := y.word("phone", "", id, 2, wire.WayAgain, nil); code != 200 {
		t.Errorf("again: %d %s", code, why)
	}
}

func TestTwoDevicesAndOneStart(t *testing.T) {
	y := newYard(t)
	id := y.begins(nil)
	y.job()
	y.fails(id, 1, wire.TroubleBroke)
	codes := map[int]int{}
	var mu sync.Mutex
	var all sync.WaitGroup
	for i := range 10 {
		all.Go(func() {
			who, do := "phone", wire.WayAgain
			if i%2 == 0 {
				who, do = "tablet", wire.WayLeave
			}
			code, _ := y.word(who, "", id, 1, do, nil)
			mu.Lock()
			codes[code]++
			mu.Unlock()
		})
	}
	all.Wait()
	if codes[200] != 1 || codes[409]+codes[404] != 9 {
		t.Errorf("%v", codes)
	}
	y.job()
	y.quiet("only one counts")

	// Also if the same word would count again by now.
	id = y.begins(fields{"folder": "/w/next", "get": wire.Get{Repo: "me/next"}})
	y.job()
	y.fails(id, 1, wire.TroubleBroke)
	if code, why := y.word("phone", "", id, 1, wire.WayAgain, nil); code != 200 {
		t.Fatal(code, why)
	}
	y.job()
	y.fails(id, 2, wire.TroubleBroke)
	for _, do := range []string{wire.WayAgain, wire.WayLeave} {
		if code, _ := y.word("tablet", "", id, 1, do, nil); code != 409 {
			t.Errorf("%s, after what this page saw: %d", do, code)
		}
	}
	y.quiet("an old page")
}

// After each kind of problem these ways count, and nothing is tried by itself.
func TestTheWaysOnAfterAProblem(t *testing.T) {
	again, other, bare, leave, there := wire.WayAgain, wire.WayOther, wire.WayBare, wire.WayLeave, wire.WayThere
	for kind, want := range map[string][]string{
		wire.TroubleSignIn: {again, other, bare, leave}, wire.TroubleSignOn: {again, other, bare, leave}, wire.TroubleOffline: {again, other, bare, leave}, wire.TroubleLimit: {again, other, bare, leave},
		wire.TroubleMissing: {again, other, bare, leave}, wire.TroubleBroke: {again, other, bare, leave}, wire.TroubleFull: {again, other, bare, leave}, wire.TroubleSend: {again, other, bare, leave},
		wire.TroubleShut: {again, other, bare, leave}, wire.TroubleWindow: {again, other, bare, leave}, wire.TroubleStopped: {again, other, bare, leave}, wire.TroubleOther: {again, other, bare, leave},
		wire.TroubleName: {other, bare, leave}, wire.TroubleExists: {other, bare, leave}, wire.TroubleRefused: {other, bare, leave},
		wire.TroubleTaken: {again, other, leave}, wire.TroublePlace: {again, other, leave}, wire.TroubleHere: {there, again, other, leave},
	} {
		for _, isNew := range []bool{true, false} {
			y := newYard(t)
			want := slices.Clone(want)
			if !isNew { // nothing was made that a session can go on in
				want = slices.DeleteFunc(want, func(w string) bool { return w == bare })
			}
			id := y.begins(fields{"get": wire.Get{Repo: "me/shop", New: isNew}})
			y.job()
			made := wire.Made{Folder: isNew}
			p := &wire.Trouble{Kind: kind, Text: "it did not work", Until: 5, At: map[bool]string{true: "/w/elsewhere"}[kind == wire.TroubleHere]}
			y.tells(wire.Arrived{ID: id, N: 1, Made: made, Problem: p})
			x, _, _ := y.sees("phone", id)
			if !slices.Equal(x.Ways, want) || x.Problem == nil || *x.Problem != *p || x.Made != made || x.Text == "" {
				t.Errorf("%s: %+v", kind, x)
			}
			// It stays as it is, whatever the app says after it, and also when that links anew.
			y.tells(wire.Arrived{ID: id, N: 1, There: true})
			y.off()
			if known := y.on(); !slices.Equal(known, []string{id}) {
				t.Errorf("%s: %v", kind, known)
			}
			y.quiet(kind)
			for _, do := range []string{again, other, bare, there} {
				if slices.Contains(want, do) {
					continue
				}
				form := y.form(nil)
				if do == there {
					form = nil // with one it is about another choice
				}
				if code, _ := y.word("phone", "", id, 1, do, form); code != 409 {
					t.Errorf("%s: %s counts: %d", kind, do, code)
				}
			}
			if code, _ := y.word("phone", "", id, 1, wire.WayStop, nil); code != 409 {
				t.Errorf("%s: stop: %d", kind, code)
			}
			if !slices.Contains(want, there) {
				continue
			}
			if code, why := y.word("phone", "", id, 1, there, nil); code != 200 {
				t.Fatal(code, why)
			}
			if c := y.begun(id, "build a shop\nwith a secret door"); c.Folder != "/w/elsewhere" {
				t.Errorf("%+v", c)
			}
		}
	}
}

// looks answers the next question of the server about a repository, as the app does.
func (y *yard) looks(repo string, hub wire.GitHub, first func()) (done chan struct{}) {
	done = make(chan struct{})
	go func() {
		defer close(done)
		c, open := <-y.heard
		if !open || c.Type != wire.Repos || c.Folder != "/w" || c.Text != repo {
			y.t.Errorf("it asks %+v", c)
			return
		}
		if first != nil {
			first()
		}
		hub.Signed = true
		y.do("pc", "key", "POST", "/api/app/looked", wire.Looked{ID: c.ID, Folders: []wire.Entry{}, GitHub: &hub})
	}()
	return done
}

// After a problem somebody chooses another repository, and that is in Workmate already. The
// app says in which folder. The session starts there, and the old choice is left.
func TestGoThereWithAnotherChoice(t *testing.T) {
	const site = "me/Site"
	is := func(at string) wire.GitHub { return wire.GitHub{Here: map[string]string{"me/site": at}} }
	y := newYard(t)
	_, file := y.bring("phone", "", "i.png", strings.NewReader(png))
	stuck := func(more fields) string {
		t.Helper()
		id := y.begins(more)
		y.job()
		y.tells(wire.Arrived{ID: id, N: 1, Made: wire.Made{Folder: true}, Problem: &wire.Trouble{Kind: wire.TroubleRefused, Text: "no"}})
		return id
	}
	id := stuck(fields{"files": []string{file.ID}, "get": wire.Get{Repo: "me/shop", New: true}})
	form := func(more fields) fields { // the page has no say in the folder
		return y.form(fields{"folder": "/other/of-the-page", "text": "look at it", "files": []string{file.ID}, "get": wire.Get{Repo: site}}).with(more)
	}
	same := func(what string) {
		t.Helper()
		y.quiet(what)
		x, _, _ := y.sees("phone", id)
		if x.N != 1 || x.Problem == nil || x.Get.Repo != "me/shop" || x.Folder != "/w/shop" || !x.Made.Folder || len(x.Files) != 1 || x.Text != "build a shop\nwith a secret door" || len(y.srv.store.List()) > 0 {
			t.Errorf("%s: it changed: %+v", what, x)
		}
	}
	// Refused before the app is asked anything.
	for what, c := range map[string]struct {
		who, key string
		n        int64
		form     fields
		code     int
	}{
		"a browser beside agents": {"browser", "", 1, form(nil), 403},
		"another computer":        {"other", "key2", 1, form(nil), 403},
		"an older number":         {"tablet", "", 0, form(nil), 409},
		"no repository":           {"phone", "", 1, form(fields{"get": wire.Get{Repo: "me/a/site"}}), 400},
		"no choice":               {"phone", "", 1, nil, 409},
	} {
		if code, why := y.word(c.who, c.key, id, c.n, wire.WayThere, c.form); code != c.code {
			t.Errorf("%s: %d %s", what, code, why)
		}
		same(what)
	}
	// And after it: by what the app says, or by the checks of a new session there.
	for what, c := range map[string]struct {
		hub  wire.GitHub
		form fields
		code int
		why  string
	}{
		"it is not there":       {wire.GitHub{}, form(nil), 409, site + " is not in Workmate there any more"},
		"nobody could look":     {wire.GitHub{Problem: "GitHub cannot be reached now"}, form(nil), 409, "GitHub cannot be reached now"},
		"on its way":            {wire.GitHub{Here: map[string]string{"me/site": "/w/site"}, Coming: []string{"me/site"}}, form(nil), 409, site + " is on its way already"},
		"the folder of itself":  {is("/w/Shop"), form(nil), 409, "that is the folder of this start itself"},
		"no folder of Workmate": {is("/elsewhere/site"), form(nil), 400, "this folder is not in one that Workmate may work in"},
		"not this account":      {is("/w/site"), form(fields{"account": "b"}), 400, "no account that may work here can use this model"},
		"not in the sandbox":    {is("/w/site"), form(fields{"place": wire.Sandbox}), 400, errNoSandbox.Error()},
		"blind":                 {is("/w/site"), form(fields{"model": "blind"}), 400, ""},
		"an empty task":         {is("/w/site"), form(fields{"text": " ", "files": []string{}}), 400, "the message is empty"},
	} {
		done := y.looks(site, c.hub, nil)
		code, why := y.word("phone", "", id, 1, wire.WayThere, c.form)
		if <-done; code != c.code || c.why != "" && why != c.why {
			t.Errorf("%s: %d %s", what, code, why)
		}
		same(what)
	}

	// Pressed twice at the same time, and once more after that: one session.
	codes, hub := make(chan int, 2), is("/w/site")
	for range 2 {
		go func() {
			code, _ := y.word("phone", "", id, 1, wire.WayThere, form(nil))
			codes <- code
		}()
	}
	hub.Signed = true
	for _, c := range []wire.Command{y.hears(), y.hears()} { // both ask before one has an answer
		y.do("pc", "key", "POST", "/api/app/looked", wire.Looked{ID: c.ID, Folders: []wire.Entry{}, GitHub: &hub})
	}
	if one, two := <-codes, <-codes; one != 200 || two != 200 {
		t.Fatal(one, two)
	}
	if got := y.job(); got.ID != id || got.Do != wire.ArriveLeave {
		t.Errorf("the old choice: %+v", got)
	}
	if c := y.hears(); c.Type != wire.User || c.Session != id || c.Folder != "/w/site" || c.Text != "look at it" || len(c.Files) != 1 {
		t.Errorf("%+v", c)
	}
	if got := y.job(); got.ID != id || got.Do != wire.ArriveLeave {
		t.Errorf("the old choice, until it is left: %+v", got)
	}
	if code, why := y.word("phone", "", id, 1, wire.WayThere, form(nil)); code != 200 || !strings.Contains(why, `"session":true`) {
		t.Errorf("the same press again: %d %s", code, why)
	}
	y.quiet("the same press again")
	if len(y.srv.store.List()) != 1 || len(y.srv.arrivals.list()) > 0 {
		t.Errorf("%+v", y.srv.store.List())
	}
	// The app hears it again until it says that it left the old choice.
	y.off()
	y.on()
	if got := y.job(); got.ID != id || got.Do != wire.ArriveLeave {
		t.Errorf("%+v", got)
	}
	y.tells(wire.Arrived{ID: id, Left: true})
	y.off()
	if known := y.on(); len(known) > 0 {
		t.Errorf("%v", known)
	}
	if c := y.hears(); c.Type != wire.User || c.Session != id { // it did not say that it has the message
		t.Errorf("%+v", c)
	}

	// Another device was first while the app looked. And one on its way goes nowhere.
	id = stuck(fields{"folder": "/w/next", "get": wire.Get{Repo: "me/next", New: true}})
	done := y.looks(site, is("/w/site"), func() {
		if code, why := y.word("tablet", "", id, 1, wire.WayBare, nil); code != 200 {
			t.Error(code, why)
		}
	})
	code, why := y.word("phone", "", id, 1, wire.WayThere, form(fields{"files": []string{}}))
	if <-done; code != 409 || why != "this start changed in the meantime" {
		t.Errorf("%d %s", code, why)
	}
	y.job()
	if code, _ := y.word("phone", "", id, 2, wire.WayThere, form(fields{"files": []string{}})); code != 409 {
		t.Errorf("on its way: %d", code)
	}
	y.quiet("on its way")
}

func (f fields) with(more fields) fields {
	maps.Copy(f, more)
	return f
}

// What is in the form below a problem counts for the next try, with the files that stay,
// go and come.
func TestTheFormAfterAProblem(t *testing.T) {
	y := newYard(t)
	_, one := y.bring("phone", "", "one.png", strings.NewReader(png))
	_, two := y.bring("phone", "", "two.txt", strings.NewReader("two"))
	id := y.begins(fields{"files": []string{one.ID, two.ID}})
	y.job()
	y.fails(id, 1, wire.TroubleBroke)
	_, three := y.bring("tablet", "", "three.txt", strings.NewReader("three"))
	_, foreign := y.bring("phone", "", "foreign.txt", strings.NewReader("x"))
	form := y.form(fields{"text": "a better text", "files": []string{three.ID, one.ID}, "model": "blind"})
	if code, why := y.word("tablet", "", id, 1, wire.WayAgain, form); code != 400 || !strings.Contains(why, "cannot see images") {
		t.Errorf("a model that sees no images: %d %s", code, why)
	}
	form["model"], form["files"] = "m", []string{foreign.ID}
	if code, _ := y.word("tablet", "", id, 1, wire.WayAgain, form); code != 400 {
		t.Errorf("a file that another device brought: %d", code)
	}
	if x, _, _ := y.sees("phone", id); x.N != 1 || x.Problem == nil || !slices.Equal(x.Files, []wire.File{one, two}) || x.Text != "build a shop\nwith a secret door" {
		t.Errorf("a refused word changed something: %+v", x)
	}
	form["files"] = []string{three.ID, one.ID}
	if code, why := y.word("tablet", "", id, 1, wire.WayAgain, form); code != 200 {
		t.Fatal(code, why)
	}
	y.job()
	if x, _, _ := y.sees("phone", id); x.Text != "a better text" || !slices.Equal(x.Files, []wire.File{three, one}) || x.By != "tablet" || x.Title != "a better text" {
		t.Errorf("%+v", x)
	}
	if _, ok := y.srv.added.get(two.ID); ok {
		t.Error("the file that was taken off is still there")
	}
	y.tells(wire.Arrived{ID: id, N: 2, There: true})
	if c := y.begun(id, "a better text"); !slices.Equal(c.Files, []wire.File{three, one}) {
		t.Errorf("%+v", c.Files)
	}
}

func TestAStartOutlivesTheServer(t *testing.T) {
	y := newYard(t)
	_, file := y.bring("phone", "", "i.png", strings.NewReader(png))
	goes := y.begins(fields{"files": []string{file.ID}})
	stops := y.begins(fields{"folder": "/w/stops", "get": wire.Get{Repo: "me/stops"}})
	failed := y.begins(fields{"folder": "/w/failed", "get": wire.Get{Repo: "me/failed"}})
	for range 3 {
		y.job()
	}
	if code, _ := y.word("phone", "", stops, 1, wire.WayStop, nil); code != 200 {
		t.Fatal(code)
	}
	y.fails(failed, 1, wire.TroubleOffline)

	// The files stay, however long it takes.
	y.srv.added.mu.Lock()
	for i := range y.srv.added.list {
		y.srv.added.list[i].At -= (100 * time.Hour).Milliseconds()
	}
	y.srv.added.save(y.srv.added.list)
	y.srv.added.mu.Unlock()
	y.srv.added.old()
	y.bring("phone", "", "next.txt", strings.NewReader("x"))
	y.again(nil)
	if known := slices.Sorted(slices.Values(y.on())); !slices.Equal(known, slices.Sorted(slices.Values([]string{goes, stops, failed}))) {
		t.Errorf("%v", known)
	}
	did := map[string]wire.Arriving{}
	for range 2 {
		x := y.job()
		did[x.ID] = x
	}
	y.quiet("after a restart")
	if x := did[goes]; x.Do != wire.ArriveGet || x.N != 1 || x.Folder != "/w/shop" || !x.Phone {
		t.Errorf("%+v", x)
	}
	if x := did[stops]; x.Do != wire.ArriveStop || x.N != 2 {
		t.Errorf("%+v", x)
	}
	if x, _, _ := y.sees("tablet", failed); x.Problem == nil || x.Problem.Kind != wire.TroubleOffline || x.Text == "" {
		t.Errorf("%+v", x)
	}
	if b, err := os.ReadFile(filepath.Join(y.srv.added.dir, file.ID)); err != nil || string(b) != png {
		t.Errorf("the file: %q %v", b, err)
	}
	y.tells(wire.Arrived{ID: goes, N: 1, There: true})
	if c := y.begun(goes, "build a shop\nwith a secret door"); len(c.Files) != 1 || c.Files[0] != file {
		t.Errorf("%+v", c)
	}
}

// An app that just started links before it knows who is signed in. A start goes on by itself
// then, in whatever order the folder and the accounts come.
func TestAStartOutlivesTheApp(t *testing.T) {
	begins := func(account string) (y *yard, id string, news func(change func(a *wire.Account))) {
		t.Helper()
		y = newYard(t)
		id = y.begins(fields{"account": account})
		y.job()
		y.off()
		seen := slices.Clone(y.hello.Accounts)
		for i, a := range seen {
			y.hello.Accounts[i] = wire.Account{ID: a.ID, Name: a.Name, Kind: a.Kind, Models: []wire.Model{}, Unseen: true}
		}
		y.on()
		if got := y.job(); got.ID != id || got.Do != wire.ArriveGet {
			t.Fatalf("%+v", got)
		}
		return y, id, func(change func(a *wire.Account)) {
			t.Helper()
			list := slices.Clone(seen)
			for i := range list {
				if change != nil {
					change(&list[i])
				}
			}
			if code := y.do("pc", "key", "POST", "/api/app/accounts", list); code != 204 {
				t.Fatal(code)
			}
		}
	}
	const text = "build a shop\nwith a secret door"
	there := func(id string) wire.Arrived {
		return wire.Arrived{ID: id, N: 1, Made: wire.Made{Folder: true, Linked: true}, There: true}
	}
	waits := func(y *yard, id, when string) {
		t.Helper()
		y.quiet(when)
		if x, _, _ := y.sees("phone", id); x.Problem != nil || x.Step != wire.StepStart || x.Text != text || len(y.srv.store.List()) > 0 {
			t.Errorf("%s: %+v, problem %+v", when, x, x.Problem)
		}
	}

	y, id, news := begins(auto + wire.Claude)
	news(nil)
	y.tells(there(id))
	if c := y.begun(id, text); c.Account != "a" {
		t.Errorf("the accounts first: %+v", c)
	}

	y, id, news = begins(auto + wire.Claude)
	y.tells(there(id))
	waits(y, id, "the folder first")
	y.off()
	y.on()
	waits(y, id, "the folder first, and linked anew")
	news(func(a *wire.Account) { // of the one that may work there nobody knows yet
		if a.ID == "a" {
			*a = wire.Account{ID: "a", Kind: wire.Claude, Unseen: true}
		}
	})
	waits(y, id, "news of another one")
	news(nil)
	if c := y.begun(id, text); c.Account != "a" {
		t.Errorf("the folder first: %+v", c)
	}
	news(nil)
	if y.quiet("news again"); len(y.srv.store.List()) != 1 {
		t.Error("there is not one session")
	}

	// If there is really no account, a person hears so.
	fails := func(y *yard, id, when string) {
		t.Helper()
		y.quiet(when)
		if x, _, _ := y.sees("phone", id); x.Problem == nil || x.Problem.Kind != wire.TroubleSession || !slices.Contains(x.Ways, wire.WayAgain) || len(y.srv.store.List()) > 0 {
			t.Errorf("%s: %+v", when, x)
		}
	}
	out := func(a *wire.Account) { a.SignedIn, a.Problem = false, "Not signed in." }
	y, id, news = begins(auto + wire.Claude)
	news(out)
	y.tells(there(id))
	fails(y, id, "nobody is signed in, and then the folder")
	y, id, news = begins(auto + wire.Claude)
	y.tells(there(id))
	news(out)
	fails(y, id, "the folder, and then nobody is signed in")
	news(nil)
	fails(y, id, "nothing is tried by itself after a problem")
	// One of another kind says nothing about it.
	y, id, news = begins(auto + wire.Claude)
	news(func(a *wire.Account) {
		if out(a); a.ID == "b" {
			*a = wire.Account{ID: "b", Kind: wire.OpenAI, Unseen: true}
		}
	})
	y.tells(there(id))
	fails(y, id, "only one of another kind is not looked at yet")
}

// The server stops between the parts of its last step. One session comes of it.
func TestABreakAroundTheSession(t *testing.T) {
	// The folder was there, and the session not yet.
	y := newYard(t)
	id := y.begins(nil)
	y.job()
	x, _ := y.srv.arrivals.get(id)
	x.Ready, x.Step = true, wire.StepStart
	if err := y.srv.arrivals.put(x); err != nil {
		t.Fatal(err)
	}
	y.again(nil)
	y.on()
	y.begun(id, "build a shop\nwith a secret door")

	// The session was there, and the arrival too.
	y = newYard(t)
	_, file := y.bring("phone", "", "i.png", strings.NewReader(png))
	id = y.begins(fields{"files": []string{file.ID}})
	y.job()
	var kept []byte
	b, err := os.ReadFile(y.srv.arrivals.path)
	if err != nil {
		t.Fatal(err)
	}
	kept = b
	y.tells(wire.Arrived{ID: id, N: 1, There: true})
	y.begun(id, "build a shop\nwith a secret door")
	y.again(func(dir string) { os.WriteFile(filepath.Join(dir, "arrivals.json"), kept, 0o600) })
	if list := y.srv.arrivals.list(); len(list) > 0 {
		t.Errorf("%+v", list)
	}
	if known := y.on(); len(known) > 0 {
		t.Errorf("%v", known)
	}
	if _, ok := y.srv.added.get(file.ID); !ok || len(y.srv.store.List()) != 1 {
		t.Error("the session lost its file, or there is another one")
	}
	if b, _ := os.ReadFile(y.srv.arrivals.path); strings.Contains(string(b), "shop") {
		t.Errorf("it stays on disk: %s", b)
	}

	// The computer was away when the folder came to be, and the session starts once.
	y = newYard(t)
	id = y.begins(nil)
	y.job()
	y.off()
	if x, _, _ := y.sees("phone", id); x.Problem != nil || !slices.Equal(x.Ways, []string{wire.WayStop, wire.WayLeave}) {
		t.Errorf("a computer that is off: %+v", x)
	}
	y.on()
	if got := y.job(); got.ID != id || got.N != 1 {
		t.Errorf("%+v", got)
	}
	y.tells(wire.Arrived{ID: id, N: 1, There: true})
	y.begun(id, "build a shop\nwith a secret door")
	y.off()
	y.on()
	if n := len(y.srv.store.List()); n != 1 {
		t.Errorf("%d sessions", n)
	}
}

// The session is stored, and then the arrival cannot be cleared. Who throws that away still sees
// it, but it is the session by now, and that keeps its file.
func TestAnArrivalThatStayedBesideItsSession(t *testing.T) {
	y := newYard(t)
	_, file := y.bring("phone", "", "i.png", strings.NewReader(png))
	id := y.begins(fields{"files": []string{file.ID}})
	y.job()
	moves := func(to string) (was string) {
		y.srv.arrivals.mu.Lock()
		defer y.srv.arrivals.mu.Unlock()
		was, y.srv.arrivals.path = y.srv.arrivals.path, to
		return was
	}
	y.srv.choosing.Lock() // the session waits for this, after the arrival was stored
	told := make(chan int, 1)
	go func() {
		told <- y.do("pc", "key", "POST", "/api/app/arrival", wire.Arrived{ID: id, N: 1, There: true})
	}()
	for end := time.Now().Add(inTime); ; time.Sleep(time.Millisecond) {
		if x, _ := y.srv.arrivals.get(id); x.Ready {
			break
		} else if time.Now().After(end) {
			y.srv.choosing.Unlock()
			t.Fatal("the folder is not there")
		}
	}
	path := moves(filepath.Join(y.srv.opt.Dir, "not", "there"))
	y.srv.choosing.Unlock()
	if code := <-told; code != 204 {
		t.Fatal(code)
	}
	moves(path)
	if _, ok := y.srv.arrivals.get(id); !ok || len(y.srv.store.List()) != 1 {
		t.Fatal("the test proves nothing")
	}
	y.off()
	if code, got := y.word("phone", "", id, 1, wire.WayLeave, nil); code != 200 || !strings.Contains(got, `"session":true`) {
		t.Errorf("%d %s", code, got)
	}
	if x, ok := y.srv.added.get(file.ID); !ok || x.Session != id {
		t.Errorf("the message lost its file: %+v", x)
	}
	y.on()
	if left := y.srv.arrivals.list(); len(left) > 0 {
		t.Errorf("it stays: %+v", left)
	}
}

// The account may not work there any more at the end. The task waits, and with another
// account the session starts, without a new folder.
func TestTheSessionCannotStart(t *testing.T) {
	y := newYard(t)
	_, file := y.bring("phone", "", "i.png", strings.NewReader(png))
	id := y.begins(fields{"files": []string{file.ID}})
	y.job()
	rules := rights.Clone(y.hello.Rights)
	rules[0].Who["a"], rules[0].Who["b"] = wire.Rule{Use: wire.No}, rights.Default
	if code := y.do("pc", "key", "POST", "/api/app/folders", rules); code != 204 {
		t.Fatal(code)
	}
	made := wire.Made{Folder: true, Linked: true}
	y.tells(wire.Arrived{ID: id, N: 1, Made: made, There: true})
	y.quiet("no account")
	x, _, _ := y.sees("phone", id)
	if len(y.srv.store.List()) > 0 || x.Problem == nil || x.Problem.Kind != wire.TroubleSession || x.Problem.Text == "" || x.Made != made || !slices.Equal(x.Ways, []string{wire.WayAgain, wire.WayLeave}) || len(x.Files) != 1 {
		t.Fatalf("%+v", x)
	}
	y.again(nil)
	y.on() // it could now
	y.quiet("nothing is tried by itself")
	if code := y.do("pc", "key", "POST", "/api/app/folders", rules); code != 204 {
		t.Fatal(code)
	}
	if code, _ := y.word("tablet", "", id, 1, wire.WayAgain, nil); code != 400 {
		t.Errorf("with the same account: %d", code)
	}
	if code, why := y.word("tablet", "", id, 1, wire.WayAgain, y.form(fields{"account": "b", "files": []string{file.ID}})); code != 200 {
		t.Fatal(code, why)
	}
	if c := y.begun(id, "build a shop\nwith a secret door"); c.Account != "b" || len(c.Files) != 1 {
		t.Errorf("%+v", c)
	}
}

func TestThrowAStartAway(t *testing.T) {
	y := newYard(t)
	_, file := y.bring("phone", "", "i.png", strings.NewReader(png))
	f := y.form(fields{"files": []string{file.ID}})
	id := f["id"].(string)
	if code, _, why := y.press("phone", "", f); code != 200 {
		t.Fatal(code, why)
	}
	y.job()
	if code, _ := y.word("phone", "", id, 1, wire.WayLeave, nil); code != 409 {
		t.Errorf("while it is on its way: %d", code)
	}
	gone := func(when string, left int) {
		t.Helper()
		b, _ := os.ReadFile(y.srv.arrivals.path)
		if wordtest.In(string(b), "shop") || y.stored() > 0 || len(y.srv.arrivals.list()) > 0 || len(y.srv.arrivals.toClean(y.pc)) != left {
			t.Errorf("%s: something is left, or the bare name is not: %s, %d files", when, b, y.stored())
		}
	}
	// With the computer off it goes at once here, and the bare name waits.
	y.off()
	if code, why := y.word("phone", "", id, 1, wire.WayLeave, nil); code != 200 {
		t.Fatal(code, why)
	}
	gone("off", 1)
	if code, _, _ := y.press("phone", "", f); code != 409 {
		t.Errorf("the press once more: %d", code)
	}
	if _, _, code := y.sees("phone", id); code != 404 {
		t.Errorf("%d", code)
	}
	y.again(nil)
	gone("after a restart", 1)
	for range 2 { // until it says so
		if known := y.on(); !slices.Equal(known, []string{id}) {
			t.Errorf("%v", known)
		}
		if got := y.job(); got.Do != wire.ArriveLeave || got.ID != id {
			t.Errorf("%+v", got)
		}
		y.do("other", "key2", "POST", "/api/app/arrival", wire.Arrived{ID: id, Left: true})
		y.off()
	}
	y.on()
	y.job()
	if code, _, why := y.press("phone", "", f); code != 409 || why != "this start was thrown away" {
		t.Errorf("the press once more, with the computer on: %d %s", code, why)
	}
	y.tells(wire.Arrived{ID: id, Left: true})
	gone("cleaned up", 0)
	y.off()
	if known := y.on(); len(known) > 0 {
		t.Errorf("%v", known)
	}

	// Stopping one of a computer that is off counts here at once, and there later.
	id = y.begins(nil)
	y.job()
	y.off()
	if code, why := y.word("phone", "", id, 1, wire.WayStop, nil); code != 200 {
		t.Fatal(code, why)
	}
	if x, _, _ := y.sees("phone", id); x.Problem == nil || x.Problem.Kind != wire.TroubleStopped {
		t.Errorf("%+v", x)
	}
	y.on()
	if got := y.job(); got.Do != wire.ArriveStop || got.N != 2 {
		t.Errorf("%+v", got)
	}
	y.tells(wire.Arrived{ID: id, N: 1, There: true}) // it was just ready
	y.tells(wire.Arrived{ID: id, N: 2, There: true}) // and whoever stopped it wants no session now
	y.tells(wire.Arrived{ID: id, N: 2, Made: wire.Made{Folder: true, Linked: true}, Problem: &wire.Trouble{Kind: wire.TroubleStopped, Text: "It was stopped."}})
	if x, _, _ := y.sees("phone", id); !x.Made.Linked || x.Problem == nil || len(y.srv.store.List()) > 0 {
		t.Errorf("%+v", x)
	}

	// A computer that is removed: the task stays until somebody throws it away.
	if code := y.do("phone", "", "DELETE", "/api/devices/"+y.pc, nil); code != 204 {
		t.Fatal(code)
	}
	y.until("it is off", func() bool { return y.srv.linkOf(y.pc) == nil })
	if x, _, code := y.sees("phone", id); code != 200 || x.Text == "" || !slices.Contains(x.Ways, wire.WayLeave) {
		t.Errorf("%d %+v", code, x)
	}
	if code, why := y.word("phone", "", id, 2, wire.WayLeave, nil); code != 200 {
		t.Fatal(code, why)
	}
	gone("removed", 0)
}

// Nothing waits for good: a start whose computer is off, removed or gets an older app back
// can be thrown away, also when only its session was still to come, and Stop ends it.
func TestAStartWhoseComputerIsAway(t *testing.T) {
	older := func(y *yard) {
		t.Helper()
		hello := y.hello
		hello.Gets = false
		r, cut := y.connect("pc", "key", hello)
		go io.Copy(io.Discard, r)
		y.cut = cut
		y.until("the older app is there", func() bool { l := y.srv.linkOf(y.pc); return l != nil && !y.srv.gets(l) })
	}
	for what, away := range map[string]func(y *yard){
		"off":          func(y *yard) { y.off() },
		"removed":      func(y *yard) { y.do("phone", "", "DELETE", "/api/devices/"+y.pc, nil); y.off() },
		"an older app": func(y *yard) { y.off(); older(y) },
	} {
		for _, ready := range []bool{true, false} {
			y := newYard(t)
			y.hello.Accounts[0].Unseen, y.hello.Accounts[0].SignedIn = true, false // so that it waits
			y.off()
			y.hello.Accounts = y.hello.Accounts[:1]
			y.on()
			_, file := y.bring("phone", "", "i.png", strings.NewReader(png))
			id := y.begins(fields{"files": []string{file.ID}})
			y.job()
			if ready {
				x, _ := y.srv.arrivals.get(id)
				x.Account = auto + wire.Claude
				y.srv.arrivals.put(x)
				y.tells(wire.Arrived{ID: id, N: 1, There: true})
				if x, _, _ := y.sees("phone", id); x.Step != wire.StepStart || len(x.Ways) > 0 {
					t.Errorf("before it is away: %+v", x)
				}
			}
			away(y)
			want := []string{wire.WayLeave}
			if !ready {
				want = []string{wire.WayStop, wire.WayLeave}
			}
			x, _, _ := y.sees("phone", id)
			if x.Problem != nil || x.Text == "" || len(x.Files) != 1 || !slices.Equal(x.Ways, want) {
				t.Errorf("%s, ready %v: %+v", what, ready, x)
			}
			n := int64(1)
			if !ready {
				if code, why := y.word("phone", "", id, 1, wire.WayStop, nil); code != 200 {
					t.Errorf("%s, stop: %d %s", what, code, why)
				}
				if x, _, _ = y.sees("phone", id); x.Step != "" || x.Problem == nil || x.Problem.Kind != wire.TroubleStopped || !slices.Contains(x.Ways, wire.WayLeave) || !slices.Contains(x.Ways, wire.WayOther) {
					t.Errorf("%s, stopped: %+v", what, x)
				}
				n = 2
			}
			if code, why := y.word("phone", "", id, n, wire.WayLeave, nil); code != 200 {
				t.Errorf("%s, ready %v: %d %s", what, ready, code, why)
			}
			names := y.srv.arrivals.toClean(y.pc)
			if y.stored() > 0 || len(y.srv.arrivals.list()) > 0 || len(names) != map[bool]int{true: 0, false: 1}[what == "removed"] || len(y.srv.store.List()) > 0 {
				t.Errorf("%s, ready %v: there is left %v, %d files", what, ready, names, y.stored())
			}
			if what == "removed" {
				continue
			}
			y.off()
			y.on()
			if got := y.job(); got.ID != id || got.Do != wire.ArriveLeave {
				t.Errorf("%s: it hears %+v", what, got)
			}
		}
	}

	// The older app came back before the answer to Stop.
	y := newYard(t)
	stops, goes := y.begins(nil), y.begins(fields{"folder": "/w/goes", "get": wire.Get{Repo: "me/goes"}})
	y.word("phone", "", stops, 1, wire.WayStop, nil)
	if x, _, _ := y.sees("phone", stops); x.Step != wire.StepStop || x.Problem != nil {
		t.Fatalf("the test proves nothing: %+v", x)
	}
	y.off()
	older(y)
	y.until("it is stopped", func() bool { x, _ := y.srv.arrivals.get(stops); return x.Problem != nil })
	if x, _, _ := y.sees("phone", stops); x.Problem.Kind != wire.TroubleStopped || x.Step != "" || !slices.Contains(x.Ways, wire.WayAgain) {
		t.Errorf("%+v", x)
	}
	if x, _, _ := y.sees("phone", goes); x.Problem != nil {
		t.Errorf("nobody stopped this one: %+v", x)
	}
	y.off()
	y.on()
	for range 2 { // the app has to hear it once more
		if got := y.job(); got.ID == stops && (got.Do != wire.ArriveStop || got.N != 2) || got.ID == goes && got.Do != wire.ArriveGet {
			t.Errorf("%+v", got)
		}
	}
}

// The bare name of one that was thrown away goes with its computer.
func TestTheNameGoesWithTheComputer(t *testing.T) {
	y := newYard(t)
	id := y.begins(nil)
	y.off()
	if code, _ := y.word("phone", "", id, 1, wire.WayLeave, nil); code != 200 || len(y.srv.arrivals.toClean(y.pc)) != 1 {
		t.Fatal(code)
	}
	y.do("phone", "", "DELETE", "/api/devices/"+y.pc, nil)
	if left := y.srv.arrivals.toClean(y.pc); len(left) > 0 {
		t.Errorf("%v", left)
	}
}

// If the server cannot store a press, the device still has its files for the next one.
func TestAPressThatCannotBeStored(t *testing.T) {
	y := newYard(t)
	_, file := y.bring("phone", "", "i.png", strings.NewReader(png))
	f := y.form(fields{"files": []string{file.ID}})
	path := y.srv.arrivals.path
	y.srv.arrivals.path = filepath.Join(y.srv.opt.Dir, "not", "there")
	if code, _, _ := y.press("phone", "", f); code != 500 || len(y.srv.arrivals.list()) > 0 {
		t.Fatalf("%d", code)
	}
	y.quiet("not stored")
	y.srv.arrivals.path = path
	f["id"] = store.NewID() // of a page that was loaded again
	if code, _, why := y.press("phone", "", f); code != 200 {
		t.Fatal(code, why)
	}
	y.job()
	// The same for a word: all stays as it was.
	y.fails(f["id"].(string), 1, wire.TroubleBroke)
	y.srv.arrivals.path = filepath.Join(y.srv.opt.Dir, "not", "there")
	for _, do := range []string{wire.WayAgain, wire.WayLeave} {
		if code, _ := y.word("phone", "", f["id"].(string), 1, do, nil); code != 500 {
			t.Errorf("%s: %d", do, code)
		}
	}
	y.quiet("not stored")
	if x, _, _ := y.sees("phone", f["id"].(string)); x.N != 1 || x.Problem == nil || len(x.Files) != 1 || y.stored() != 1 {
		t.Errorf("%+v", x)
	}
}
