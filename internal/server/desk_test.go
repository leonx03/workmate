package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

func TestTheScreenOfASession(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("laptop", "key2")
	n.join("phone", "")
	zero := int64(0)
	cmds, cut := n.connect("pc", "key", withFolder(&zero))
	n.connect("laptop", "key2", withFolder(&zero))
	n.do("stranger", "", "GET", "/api/me", nil)
	id, _, _ := n.srv.store.Create(wire.Session{Title: "t", Computer: pc, Folder: "/home/me/Shop"}, "hi", "me")
	app, web := "/api/app/sessions/"+id, "/api/sessions/"+id
	send := func(peer, key string, picture []byte) int {
		r, _ := http.NewRequest("POST", n.url+app+"/screen", bytes.NewReader(picture))
		r.Host = "workmate"
		r.Header.Set("X-Peer", peer)
		r.Header.Set("X-Workmate", "1")
		r.Header.Set("Authorization", "Bearer "+key)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	get := func(peer string) (int, string) {
		resp := n.request(t.Context(), peer, "", "GET", web+"/screen", nil)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode == 200 && (resp.Header.Get("Content-Type") != "image/jpeg" || resp.Header.Get("Cache-Control") != "no-store") {
			t.Errorf("%v", resp.Header)
		}
		return resp.StatusCode, string(b)
	}
	const secret = "what was on the screen"
	picture := []byte("\xff\xd8\xff" + secret)

	if got := send("pc", "key", picture); got != 409 {
		t.Errorf("a picture without a task: %d", got)
	}
	live := wire.Desktop{State: wire.DeskLive, Program: "Notepad"}
	for _, c := range []struct {
		name, peer, key string
		body            any
		want            int
	}{{"another computer", "laptop", "key2", live, 403}, {"a phone", "phone", "", live, 403}, {"an unknown state", "pc", "key", wire.Desktop{State: "all"}, 400}, {"its own", "pc", "key", live, 200}} {
		if got := n.do(c.peer, c.key, "POST", app+"/desk", c.body); got != c.want {
			t.Errorf("%s tells what happens: %d, want %d", c.name, got, c.want)
		}
	}
	if got := send("laptop", "key2", picture); got != 403 {
		t.Errorf("a picture from another computer: %d", got)
	}
	if got := send("pc", "key", []byte("<html>")); got != 400 {
		t.Errorf("something else than a picture: %d", got)
	}
	if got := send("pc", "key", append(picture, make([]byte, maxScreen)...)); got != 400 {
		t.Errorf("a picture that is too large: %d", got)
	}
	if got, _ := get("phone"); got != 404 {
		t.Errorf("a picture before there is one: %d", got)
	}
	if got := send("pc", "key", picture); got != 200 {
		t.Fatalf("a picture: %d", got)
	}
	if got, body := get("phone"); got != 200 || body != string(picture) {
		t.Errorf("%d %q", got, body)
	}
	if got, _ := get("stranger"); got != 403 {
		t.Errorf("a device that waits: %d", got)
	}
	for _, peer := range []string{"laptop", "pc"} { // whichever way it asks
		if got, body := get(peer); got != 403 || strings.Contains(body, secret) {
			t.Errorf("a computer that runs agents sees the screen: %d", got)
		}
	}
	shot := n.srv.state().Desktops[id].Shot
	send("pc", "key", picture)
	if now := n.srv.state().Desktops[id].Shot; shot == 0 || now <= shot {
		t.Errorf("the number of the picture: %d, then %d", shot, now)
	}

	// Who may do what with it.
	for _, c := range []struct {
		name, peer, key, do string
		want                int
	}{{"go on, on a computer", "laptop", "key2", wire.DeskResume, 403}, {"take over, on a computer", "laptop", "key2", wire.DeskTake, 403}, {"skip, on a computer", "laptop", "key2", wire.DeskSkip, 403},
		{"go on, on a device that waits", "stranger", "", wire.DeskResume, 403}, {"something else", "phone", "", "click", 400},
		{"stop, on a computer", "laptop", "key2", wire.DeskStop, 204}, {"go on, on a phone", "phone", "", wire.DeskResume, 204}} {
		if got := n.do(c.peer, c.key, "POST", web+"/desk", map[string]string{"do": c.do}); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
	news := func() (c wire.Command) { // passes over what comes when a computer connects
		for c = command(t, cmds); c.Type != wire.UseDesk; c = command(t, cmds) {
		}
		return c
	}
	for _, want := range []string{wire.DeskStop, wire.DeskResume} {
		if c := news(); c.Session != id || c.Text != want {
			t.Errorf("%+v, want %s", c, want)
		}
	}

	// A time belongs to a question about the desktop, and to nothing else.
	n.do("pc", "key", "POST", "/api/app/events", []wire.Posted{
		{Session: id, Event: wire.Event{Kind: wire.Ask, ID: "run", Tool: "Bash", Src: "r", N: 1}},
		{Session: id, Event: wire.Event{Kind: wire.Ask, ID: "desk", Tool: wire.DeskTool, Src: "r", N: 2}}})
	for _, c := range []struct {
		id            string
		ok            bool
		minutes, want int
	}{{"run", true, 10, 400}, {"desk", true, 600, 400}, {"desk", false, 10, 400}, {"desk", true, 30, 204}} {
		if got := n.do("phone", "", "POST", web+"/answer", map[string]any{"id": c.id, "ok": c.ok, "minutes": c.minutes}); got != c.want {
			t.Errorf("%+v: %d", c, got)
		}
	}

	// It is gone with the task, and with the computer.
	n.do("pc", "key", "POST", app+"/desk", wire.Desktop{State: wire.DeskEnded})
	if got, _ := get("phone"); got != 404 {
		t.Errorf("a picture after the end: %d", got)
	}
	n.do("pc", "key", "POST", app+"/desk", live)
	if got, _ := get("phone"); got != 404 {
		t.Errorf("the next task begins with the picture of the last one: %d", got)
	}
	send("pc", "key", picture)
	filepath.WalkDir(n.srv.opt.Dir, func(path string, d fs.DirEntry, _ error) error {
		if b, _ := os.ReadFile(path); strings.Contains(string(b), secret) {
			t.Errorf("a picture is in %s", path)
		}
		return nil
	})
	cut()
	for i := 0; len(n.srv.desks.list()) > 0; i++ {
		if i > 100 {
			t.Fatal("the screen of a computer that is off is still there")
		}
		n.do("phone", "", "GET", "/api/me", nil)
	}

	// What comes too late stays out: nobody would take it away again.
	if got := n.do("pc", "key", "POST", app+"/desk", live); got != 409 {
		t.Errorf("a late word of a computer without a connection: %d", got)
	}
	if got := send("pc", "key", picture); got != 409 {
		t.Errorf("a late picture of it: %d", got)
	}
	if got := n.srv.desks.list(); len(got) > 0 {
		t.Errorf("%+v", got)
	}

	// An app that was killed connects again before its old connection is seen to
	// be gone. It knows nothing of what it did.
	n.connect("pc", "key", withFolder(&zero))
	if got := n.do("pc", "key", "POST", app+"/desk", live); got != 200 {
		t.Fatalf("after it is back: %d", got)
	}
	send("pc", "key", picture)
	n.connect("pc", "key", withFolder(&zero))
	if got := n.srv.desks.list(); len(got) > 0 {
		t.Errorf("the screen of before still shows: %+v", got)
	}
}

// As long as a session uses the desktop of a computer, a browser there can only read and stop.
// That holds for each route, so also for one that comes later: it goes in stopsThere, or it is shut.
func TestInUseTakesOnlyStop(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	for _, x := range []string{"browser-on-pc", "phone"} {
		n.join(x, "")
	}
	zero := int64(0)
	hello := withFolder(&zero)
	hello.Addrs = []string{"addr-of-browser-on-pc"}
	n.connect("pc", "key", hello)
	id, _, _ := n.srv.store.Create(wire.Session{Title: "t", Computer: pc, Folder: "/home/me/Shop", Account: "a"}, "hi", "me")
	source, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	routes := regexp.MustCompile(`HandleFunc\("([A-Z]+) (/api/[^"]*)", s\.(\w+)\(`).FindAllStringSubmatch(string(source), -1)
	if len(routes) < 80 {
		t.Fatalf("only %d routes", len(routes))
	}
	shut := func(peer, key, method, path string, body any) bool {
		t.Helper()
		resp := n.request(t.Context(), peer, key, method, path, body)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode == 403 && strings.TrimSpace(string(b)) == errInUse
	}
	open, reads := []string{}, map[string]int{}
	at := func(used bool) {
		for _, r := range routes {
			route, path := r[1]+" "+r[2], strings.NewReplacer("{id}", "x", "{account}", "x", "{file}", "x").Replace(r[2])
			switch {
			case r[3] == "computer":
				continue // only for an app, which has the key
			case r[1] == "GET":
				ctx, end := context.WithCancel(t.Context()) // a line stays open
				got := n.request(ctx, "browser-on-pc", "", r[1], path, nil).StatusCode
				end()
				if used && got != reads[route] {
					t.Errorf("%s there: %d, and %d while nothing uses the desktop", route, got, reads[route])
				}
				reads[route] = got
				continue
			}
			got := shut("browser-on-pc", "", r[1], path, nil)
			if used && !got {
				open = append(open, route)
			} else if !used && got {
				t.Errorf("%s is shut while nothing uses the desktop", route)
			}
			if shut("phone", "", r[1], path, nil) {
				t.Errorf("%s is shut for a phone", route)
			}
		}
	}
	at(false)
	n.do("pc", "key", "POST", "/api/app/sessions/"+id+"/desk", wire.Desktop{State: wire.DeskLive, Program: "Notes"})
	at(true)
	slices.Sort(open)
	if want := []string{"POST /api/computers/{id}/admin", "POST /api/landings/stop", "POST /api/sessions/{id}/desk", "POST /api/sessions/{id}/stop", "POST /api/tools/{id}/less", "POST /api/tools/{id}/session"}; !slices.Equal(open, want) {
		t.Errorf("open there: %q, want %q", open, want)
	}
	// Of those, only what stops something.
	web := "/api/sessions/" + id
	for _, c := range []struct {
		path string
		body any
		want int
	}{{web + "/desk", map[string]string{"do": wire.DeskResume}, 403}, {web + "/desk", map[string]string{"do": wire.DeskTake}, 403},
		{web + "/desk", map[string]any{"do": wire.DeskApprove, "wait": 1}, 403},
		{"/api/computers/" + pc + "/admin", wire.AdminWord{Do: wire.AdminTurnOn, Minutes: 60}, 403},
		{"/api/tools/x/session", map[string]any{"session": id, "on": true}, 403}, {"/api/tools/x/session", map[string]any{"session": id, "on": false}, 404},
		{web + "/desk", map[string]string{"do": wire.DeskStop}, 204}, {web + "/stop", nil, 204}} {
		if got := n.do("browser-on-pc", "", "POST", c.path, c.body); got != c.want {
			t.Errorf("%s %v there: %d, want %d", c.path, c.body, got, c.want)
		}
	}
	// What the person does elsewhere, or in the window of that computer, goes on.
	for _, x := range [][2]string{{"phone", ""}, {"pc", "key"}} {
		if got := n.do(x[0], x[1], "POST", web+"/messages", map[string]string{"text": "more"}); got >= 300 {
			t.Errorf("a message from %s: %d", x[0], got)
		}
	}
	n.do("pc", "key", "POST", "/api/app/sessions/"+id+"/desk", wire.Desktop{State: wire.DeskEnded})
	if got := n.do("browser-on-pc", "", "POST", web+"/messages", map[string]string{"text": "again"}); got >= 300 {
		t.Errorf("a message there once it is over: %d", got)
	}
}

// The desktop counts as used until the app says that it is not: also over a connection that
// broke, for a session that is deleted, and not for good when the app does not come back.
func TestInUseUntilTheAppSaysSo(t *testing.T) {
	was := deskLeft
	defer func() { deskLeft = was }()
	deskLeft = time.Hour
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("browser-on-pc", "")
	n.join("phone", "")
	zero := int64(0)
	hello := withFolder(&zero)
	hello.Addrs = []string{"addr-of-browser-on-pc"}
	id, _, _ := n.srv.store.Create(wire.Session{Title: "t", Computer: pc, Folder: "/home/me/Shop", Account: "a"}, "hi", "me")
	free := func() bool { return n.do("browser-on-pc", "", "POST", "/api/rooms", nil) != 403 }
	say := func(state string) {
		n.do("pc", "key", "POST", "/api/app/sessions/"+id+"/desk", wire.Desktop{State: state})
	}
	off := func(cut func()) {
		cut()
		n.until("the computer is off", func() bool { return n.srv.linkOf(pc) == nil })
	}
	_, cut := n.connect("pc", "key", hello)
	say(wire.DeskPaused)
	off(cut)
	if free() {
		t.Error("the connection broke, and nobody said that it is over")
	}
	hello.Uses = []string{id}
	n.connect("pc", "key", hello)
	if free() {
		t.Error("the app says that it goes on")
	}
	hello.Uses = nil
	_, cut = n.connect("pc", "key", hello)
	if !free() {
		t.Error("the app says that there is nothing")
	}
	say(wire.DeskLive)
	told := []wire.Posted{}
	for _, ev := range n.srv.store.Pending(id) {
		told = append(told, wire.Posted{Session: id, Event: wire.Event{Kind: wire.Got, ID: store.CommandID(ev), OK: true, Src: "r", N: int64(len(told) + 1)}})
	}
	n.do("pc", "key", "POST", "/api/app/events", append(told, wire.Posted{Session: id, Event: wire.Event{Kind: wire.Done, Src: "r", N: int64(len(told) + 1)}}))
	if got := n.do("phone", "", "DELETE", "/api/sessions/"+id, nil); got != 204 {
		t.Fatal(got)
	}
	if free() {
		t.Error("the session is deleted, but the app did not end it yet")
	}
	say(wire.DeskEnded)
	if !free() {
		t.Error("the app ended it")
	}
	n.srv.desks.uses(pc, []string{"other"})
	deskLeft = time.Millisecond
	off(cut)
	n.until("the app stays away", free)
}

// What a session may use of a computer that stays away can still be taken back, also once
// its desktop does not count as used any more. The app hears it when it is there again.
func TestTakeBackAfterALongTime(t *testing.T) {
	was := deskLeft
	defer func() { deskLeft = was }()
	deskLeft = time.Millisecond
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	zero := int64(0)
	hello := withFolder(&zero)
	hello.Presses, hello.Wide, hello.Live = true, true, []string{}
	id, _, _ := n.srv.store.Create(wire.Session{Title: "t", Computer: pc, Folder: "/home/me/Shop", Account: "a"}, "hi", "me")
	cmds, cut := n.connect("pc", "key", hello)
	for i, x := range []struct {
		name, path string
		body       any
		wide       bool
	}{
		{"Stop for one program", "/desk", map[string]string{"do": wire.DeskStop}, false},
		{"Take back", "/desk", map[string]string{"do": wire.DeskStop}, true},
		{"putting it away", "/archive", map[string]bool{"ok": true}, true},
	} {
		run := int64(5 + i)
		n.do("pc", "key", "POST", "/api/app/sessions/"+id+"/desk", wire.Desktop{State: wire.DeskLive, Run: run, Wide: x.wide})
		if i == 0 {
			told := []wire.Posted{}
			for _, ev := range n.srv.store.Pending(id) {
				told = append(told, wire.Posted{Session: id, Event: wire.Event{Kind: wire.Got, ID: store.CommandID(ev), OK: true, Src: "r", N: int64(len(told) + 1)}})
			}
			n.do("pc", "key", "POST", "/api/app/events", append(told, wire.Posted{Session: id, Event: wire.Event{Kind: wire.Done, Src: "r", N: int64(len(told) + 1)}}))
		}
		cut()
		n.until("the desktop does not count as used any more", func() bool { return n.srv.linkOf(pc) == nil && !n.srv.desks.usedOn(pc) })
		if d := n.srv.desks.list()[id]; x.wide != (d.State == wire.DeskRest) || d.Wide != x.wide {
			t.Errorf("%s: the page has %+v", x.name, d)
		}
		if got := n.do("phone", "", "POST", "/api/sessions/"+id+x.path, x.body); got != 204 {
			t.Errorf("%s: %d", x.name, got)
		}
		n.srv.desks.mu.Lock()
		kept := n.srv.desks.pressed[id]
		n.srv.desks.mu.Unlock()
		if kept.Text != wire.DeskStop || kept.About != run {
			t.Fatalf("%s: no Stop waits for the computer: %+v", x.name, kept)
		}
		cmds, cut = n.connect("pc", "key", hello)
		c := command(t, cmds)
		for ; c.Type != wire.UseDesk; c = command(t, cmds) {
		}
		if c.Text != wire.DeskStop || c.About != run {
			t.Errorf("%s: the app hears %+v", x.name, c)
		}
		n.srv.pressIs(id, c.ID, false) // the app has it
	}
}

// An address that a computer gets later counts at once, and one that it had until its next hello.
func TestAddressesThatChange(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("browser-on-pc", "")
	zero := int64(0)
	hello := withFolder(&zero)
	hello.Addrs = []string{"old"}
	n.connect("pc", "key", hello)
	may := func() bool {
		resp := n.request(t.Context(), "browser-on-pc", "", "GET", "/api/me", nil)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return strings.Contains(string(b), `"mayApprove":true`)
	}
	if !may() {
		t.Fatal("it is no browser of that computer yet")
	}
	if got := n.do("pc", "key", "POST", "/api/app/ping", wire.Ping{Addrs: []string{"addr-of-browser-on-pc"}}); got != 204 || may() {
		t.Errorf("the new address does not count: %d", got)
	}
	if got := n.srv.devices.at("old"); !slices.Equal(got, []string{pc}) {
		t.Errorf("the address of before: %q", got)
	}
	n.do("pc", "key", "POST", "/api/app/ping", nil)
	if may() {
		t.Error("a ping that says nothing of it took it away")
	}
	many := []string{}
	for i := range 3 * mostAddrs {
		many = append(many, string(rune('a'+i%26))+strings.Repeat("x", i))
	}
	n.do("pc", "key", "POST", "/api/app/ping", wire.Ping{Addrs: many[:2]})
	for i := range many {
		n.do("pc", "key", "POST", "/api/app/ping", wire.Ping{Addrs: many[i : i+1]})
	}
	if got := n.srv.devices.all[pc].Addrs; len(got) != mostAddrs || got[0] != many[len(many)-1] {
		t.Errorf("%d addresses, and the newest is not the first", len(got))
	}
	hello.Addrs = []string{"new"}
	n.connect("pc", "key", hello)
	if got := n.srv.devices.all[pc].Addrs; !slices.Equal(got, hello.Addrs) || !may() {
		t.Errorf("after the next hello: %q", got)
	}
}

// stopsKept is what is on disk of what a person pressed. That may only be a Stop, and the file
// does not say what it was, so look at what is in it and not for a word.
func (n *net) stopsKept() (kept map[string]keptStop) {
	n.t.Helper()
	b, err := os.ReadFile(filepath.Join(n.srv.opt.Dir, "stops.json"))
	if err == nil {
		err = json.Unmarshal(b, &kept)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		n.t.Fatal(err)
	}
	return kept
}

// TestWhoGivesTheWideYes: only a device that may approve, away from the computer in use, and only
// what that computer can take at that moment. It goes out once, and is never sent again.
func TestWhoGivesTheWideYes(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("laptop", "key2")
	for _, x := range []string{"browser-on-pc", "phone"} {
		n.join(x, "")
	}
	zero := int64(0)
	hello := withFolder(&zero)
	hello.Addrs, hello.Presses, hello.Wide = []string{"addr-of-browser-on-pc"}, true, true
	cmds, cut := n.connect("pc", "key", hello)
	n.do("stranger", "", "GET", "/api/me", nil)
	id, _, _ := n.srv.store.Create(wire.Session{Title: "t", Computer: pc, Folder: "/home/me/Shop", Account: "a"}, "hi", "me")
	app, web := "/api/app/sessions/"+id, "/api/sessions/"+id
	next := func(kinds ...string) (c wire.Command) { // passes over all else
		t.Helper()
		for c = command(t, cmds); !slices.Contains(kinds, c.Type); c = command(t, cmds) {
		}
		return c
	}
	all := map[string]string{"do": wire.DeskAll}
	number := int64(1)
	ask := func(name string, wide bool) string {
		number++
		n.do("pc", "key", "POST", "/api/app/events", []wire.Posted{{Session: id, Event: wire.Event{Kind: wire.Ask, ID: name, Tool: wire.DeskTool, Wide: wide, Src: "r", N: number}}})
		return name
	}
	give := func(id string) map[string]any {
		return map[string]any{"id": id, "ok": true, "keep": wire.ThisComputer}
	}
	who := func(when string, inUse int) {
		t.Helper()
		q := ask("asked "+when, true)
		for _, c := range []struct {
			name, peer, key string
			want            int
		}{{"another computer", "laptop", "key2", 403}, {"the computer itself", "pc", "key", 403}, {"a device that waits", "stranger", "", 403}, {"a browser on the computer", "browser-on-pc", "", inUse}} {
			if c.want == 204 {
				continue
			}
			if got := n.do(c.peer, c.key, "POST", web+"/desk", all); got != c.want {
				t.Errorf("%s, the menu from %s: %d, want %d", when, c.name, got, c.want)
			}
			if got := n.do(c.peer, c.key, "POST", web+"/answer", give(q)); got != c.want {
				t.Errorf("%s, the answer from %s: %d, want %d", when, c.name, got, c.want)
			}
		}
		if got := n.do("phone", "", "POST", web+"/desk", all); got != 204 {
			t.Errorf("%s, the menu on a phone: %d", when, got)
		}
		if c := next(wire.UseDesk); c.Text != wire.DeskAll || c.Session != id || c.ID != "" {
			t.Errorf("%s: %+v", when, c)
		}
		if got := n.do("phone", "", "POST", web+"/answer", give(q)); got != 204 {
			t.Errorf("%s, the answer on a phone: %d", when, got)
		}
		if got := n.stopsKept(); len(got) != 0 {
			t.Errorf("%s, it is on disk: %+v", when, got)
		}
		if c := next(wire.Answer); c.Keep != wire.ThisComputer || !c.OK || c.ID != q {
			t.Errorf("%s: %+v", when, c)
		}
	}
	who("at first", 204)
	n.do("pc", "key", "POST", app+"/desk", wire.Desktop{State: wire.DeskPaused, Program: "Notes", Run: 5, Wait: 3}) // a word about a wait can be kept
	who("in use", 403)
	if code, text := n.text("browser-on-pc", "POST", web+"/desk", all); code != 403 || strings.TrimSpace(text) != errInUse {
		t.Errorf("what a browser there hears: %d %s", code, text)
	}

	// Only a question that offers it, only as a yes, and without a time.
	plain, open := ask("plain", false), ask("open", true)
	for _, c := range []struct {
		name string
		body map[string]any
	}{{"a question that does not offer it", give(plain)},
		{"a no", map[string]any{"id": open, "ok": false, "keep": wire.ThisComputer}},
		{"with a time", map[string]any{"id": open, "ok": true, "keep": wire.ThisComputer, "minutes": 60}}} {
		if got := n.do("phone", "", "POST", web+"/answer", c.body); got != 400 {
			t.Errorf("%s: %d", c.name, got)
		}
	}

	// At rest it does not count as in use, and the page knows it.
	rest := wire.Desktop{State: wire.DeskRest, Run: 7, Wide: true}
	if got := n.do("pc", "key", "POST", app+"/desk", rest); got != 200 {
		t.Fatalf("at rest: %d", got)
	}
	if d := n.srv.desks.list()[id]; d.State != wire.DeskRest || !d.Wide || n.srv.desks.usedOn(pc) {
		t.Errorf("at rest: %+v", d)
	}
	if got := n.do("browser-on-pc", "", "POST", web+"/desk", map[string]string{"do": wire.DeskStop}); got != 204 {
		t.Errorf("taking it back there: %d", got)
	}
	if c := next(wire.UseDesk); c.Text != wire.DeskStop || c.About != 7 {
		t.Errorf("taking it back: %+v", c)
	}

	// Nothing of it waits for a new connection. The app did not confirm any of it.
	n.srv.desks.mu.Lock()
	for _, x := range n.srv.desks.pressed {
		if x.Text == wire.DeskAll {
			t.Error("it is kept to be sent again")
		}
	}
	n.srv.desks.mu.Unlock()
	if got := n.stopsKept(); len(got) != 1 || got[id].About != 7 {
		t.Errorf("on disk is not only the Stop: %+v", got)
	}
	cut()
	for i := 0; n.srv.linkOf(pc) != nil; i++ {
		if i > 200 {
			t.Fatal("the computer stays")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := n.do("phone", "", "POST", web+"/desk", all); got != 409 {
		t.Errorf("while the computer is away: %d", got)
	}
	n.srv.desks.mu.Lock() // the Stop of before is out of the way
	delete(n.srv.desks.pressed, id)
	n.srv.desks.mu.Unlock()
	if d := n.srv.desks.list()[id]; d.State != wire.DeskRest || !d.Wide {
		t.Errorf("the page forgets it while the computer is away: %+v", d)
	}
	if got := n.do("phone", "", "POST", web+"/desk", map[string]string{"do": wire.DeskStop}); got != 204 {
		t.Errorf("taking it back while the computer is away: %d", got)
	}
	if got := n.do("phone", "", "POST", web+"/answer", give(open)); got != 409 {
		t.Errorf("an answer while the computer is away: %d", got)
	}
	hello.Live = []string{id}
	cmds, cut = n.connect("pc", "key", hello)
	n.do("phone", "", "POST", web+"/desk", map[string]string{"do": wire.DeskTake}) // the last of what comes
	back := false
	for answers, last := 0, false; answers < 2 || !last; { // the answers of before come as a yes for one program
		c := next(wire.UseDesk, wire.Answer)
		if c.Text == wire.DeskAll || c.Keep == wire.ThisComputer {
			t.Errorf("sent again: %+v", c)
		}
		if last = last || c.Text == wire.DeskTake; c.Type == wire.Answer {
			answers++
		}
		back = back || c.Text == wire.DeskStop && c.About == 7
	}
	if !back {
		t.Error("what was taken back while it was away did not arrive")
	}
	if d, there := n.srv.desks.list()[id]; there {
		t.Errorf("the page still has what the app did not say again: %+v", d)
	}

	// Putting it away takes it back, also from a computer that is away.
	n.do("pc", "key", "POST", app+"/desk", wire.Desktop{State: wire.DeskRest, Run: 9, Wide: true})
	n.do("pc", "key", "POST", "/api/app/events", []wire.Posted{{Session: id, Event: wire.Event{Kind: wire.Done, Src: "r", N: number + 1}}})
	cut()
	for i := 0; n.srv.linkOf(pc) != nil; i++ {
		if i > 200 {
			t.Fatal("the computer stays")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := n.do("phone", "", "POST", web+"/archive", map[string]any{"ok": true}); got != 204 {
		t.Fatalf("putting it away: %d", got)
	}
	hello.Live = []string{}
	cmds, _ = n.connect("pc", "key", hello)
	if c := next(wire.UseDesk); c.Text != wire.DeskStop || c.About != 9 {
		t.Errorf("after it was put away: %+v", c)
	}
	if got := n.do("phone", "", "POST", web+"/desk", all); got != 409 {
		t.Errorf("a session that is put away: %d", got)
	}

	// An app that does not know it, or cannot, is not asked.
	n.do("phone", "", "POST", web+"/archive", map[string]any{"ok": false})
	hello.Wide = false
	n.connect("pc", "key", hello)
	if got := n.do("phone", "", "POST", web+"/desk", all); got != 409 {
		t.Errorf("an app that does not know it: %d", got)
	}
}

// TestWhoApprovesACard: a yes for a step that waits comes only from a device that may approve, away
// from the computer in use, and names the wait that it is for. It goes out once, and is never kept.
func TestWhoApprovesACard(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("laptop", "key2")
	for _, x := range []string{"browser-on-pc", "phone"} {
		n.join(x, "")
	}
	zero := int64(0)
	hello := withFolder(&zero)
	hello.Addrs, hello.Presses, hello.Wide = []string{"addr-of-browser-on-pc"}, true, true
	cmds, cut := n.connect("pc", "key", hello)
	n.do("stranger", "", "GET", "/api/me", nil)
	id, _, _ := n.srv.store.Create(wire.Session{Title: "t", Computer: pc, Folder: "/home/me/Shop", Account: "a"}, "hi", "me")
	app, web := "/api/app/sessions/"+id+"/desk", "/api/sessions/"+id+"/desk"
	yes := func(wait int64) map[string]any { return map[string]any{"do": wire.DeskApprove, "wait": wait} }
	text := strings.Repeat("<", 1499) + "\n" // the longest that a step can have, and each of these takes six bytes on the way
	card := wire.Desktop{State: wire.DeskReview, Program: "Notes", Run: 5, Wait: 9, Type: text}
	if got := n.do("pc", "key", "POST", app, card); got != 200 {
		t.Fatalf("the card: %d", got)
	}
	if d := n.srv.desks.list()[id]; d.Type != text || n.srv.desks.waits()[id].seq == 0 {
		t.Errorf("the page has %+v", d)
	}
	for _, c := range []struct{ name, peer, key string }{{"another computer", "laptop", "key2"}, {"the computer itself", "pc", "key"}, {"a device that waits", "stranger", ""}, {"a browser on the computer", "browser-on-pc", ""}} {
		if got := n.do(c.peer, c.key, "POST", web, yes(9)); got != 403 {
			t.Errorf("from %s: %d", c.name, got)
		}
	}
	if code, why := n.text("browser-on-pc", "POST", web, yes(9)); code != 403 || strings.TrimSpace(why) != errInUse {
		t.Errorf("what a browser there hears: %d %s", code, why)
	}
	for _, wait := range []int64{0, 8, 10} {
		if got := n.do("phone", "", "POST", web, yes(wait)); got != 409 {
			t.Errorf("wait %d: %d", wait, got)
		}
	}
	if got := n.do("phone", "", "POST", web, yes(9)); got != 204 {
		t.Errorf("a phone: %d", got)
	}
	if got := n.stopsKept(); len(got) != 0 { // before the Stop, which stays there whatever comes after it
		t.Errorf("it is on disk: %+v", got)
	}
	n.do("phone", "", "POST", web, map[string]string{"do": wire.DeskStop})
	next := func() (c wire.Command) {
		t.Helper()
		for c = command(t, cmds); c.Type != wire.UseDesk; c = command(t, cmds) {
		}
		return c
	}
	if c := next(); c.Text != wire.DeskApprove || c.About != 9 || c.Session != id || c.ID != "" {
		t.Errorf("the computer gets %+v", c)
	}
	if c := next(); c.Text != wire.DeskStop {
		t.Errorf("one that was refused goes there too: %+v", c)
	}
	skip := func(wait int64) map[string]any { return map[string]any{"do": wire.DeskSkip, "wait": wait} }
	for _, wait := range []int64{0, 8, 10} { // one that was meant for another step
		if got := n.do("phone", "", "POST", web, skip(wait)); got != 409 {
			t.Errorf("a Skip of wait %d: %d", wait, got)
		}
	}
	if got := n.do("phone", "", "POST", web, skip(9)); got != 204 {
		t.Errorf("a Skip: %d", got)
	}
	if c := next(); c.Text != wire.DeskSkip || c.About != 9 {
		t.Errorf("after a Skip the computer gets %+v", c)
	}
	n.do("pc", "key", "POST", app, wire.Desktop{State: wire.DeskReview, Program: "Notes", Run: 5, Wait: 9}) // the card of DeskDive
	for wait, want := range map[int64]int{0: 204, 8: 409, 9: 204} {                                         // a page of before names none there
		if got := n.do("phone", "", "POST", web, skip(wait)); got != want {
			t.Errorf("a Skip of the card of DeskDive, wait %d: %d", wait, got)
		} else if got != 204 {
			continue
		}
		if c := next(); c.Text != wire.DeskSkip || c.About != 9 {
			t.Errorf("after a Skip of that card the computer gets %+v", c)
		}
	}
	for name, now := range map[string]wire.Desktop{
		"at work":                 {State: wire.DeskLive, Wait: 9, Type: text},
		"a pause":                 {State: wire.DeskPaused, Wait: 9, Press: "Enter"},
		"a card of an older app":  {State: wire.DeskReview, Wait: 9},
		"a step without a number": {State: wire.DeskReview, Press: "Enter"},
	} {
		now.Program, now.Run = "Notes", 5
		n.do("pc", "key", "POST", app, now)
		if got := n.do("phone", "", "POST", web, yes(now.Wait)); got != 409 {
			t.Errorf("%s: %d", name, got)
		}
		if d := n.srv.desks.list()[id]; now.State != wire.DeskReview && d.Press+d.Type != "" {
			t.Errorf("%s: the page still has the step", name)
		}
	}
	n.do("pc", "key", "POST", app, card)
	n.do("phone", "", "POST", web, yes(9))
	n.srv.desks.mu.Lock()
	for _, x := range n.srv.desks.pressed {
		if x.Text == wire.DeskApprove {
			t.Error("it is kept to be sent again")
		}
	}
	n.srv.desks.mu.Unlock()
	if got := n.stopsKept(); len(got) != 1 || got[id].About != 5 {
		t.Errorf("on disk is not only the Stop: %+v", got)
	}
	cut()
	for i := 0; n.srv.linkOf(pc) != nil; i++ {
		if i > 200 {
			t.Fatal("the computer stays")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := n.do("phone", "", "POST", web, yes(9)); got != 409 {
		t.Errorf("while the computer is away: %d", got)
	}
	if d := n.srv.desks.list()[id]; d.Press+d.Type != "" {
		t.Errorf("the step stays without its computer: %+v", d)
	}
}
