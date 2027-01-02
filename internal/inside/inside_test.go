package inside

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
	"tailscale.com/portlist"
)

const key = "a-made-up-key"

type home struct {
	*Home
	t   *testing.T
	dir string
	n   int64
}

func open(t *testing.T) *home {
	t.Helper()
	h := &home{t: t, dir: filepath.Join(t.TempDir(), "server")}
	h.again()
	return h
}

func (h *home) again() {
	h.t.Helper()
	x, err := Open(h.dir, key, "pc")
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(x.Close)
	h.Home = x
}

// ask sends a request through one of the two ends, signed as the app does.
func (h *home) ask(ctx context.Context, by http.RoundTripper, method, path, body string, more ...string) (*http.Response, error) {
	h.t.Helper()
	r, err := http.NewRequestWithContext(ctx, method, "http://"+Host+path, strings.NewReader(body))
	if err != nil {
		h.t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("X-Workmate", "1")
	r.Header.Set("X-Workmate-Name", "pc")
	for i := 0; i < len(more); i += 2 {
		if r.Header.Set(more[i], more[i+1]); more[i] == "Host" {
			r.Host = more[i+1]
		}
	}
	return by.RoundTrip(r)
}

func (h *home) do(by http.RoundTripper, method, path, body string, more ...string) (int, string) {
	h.t.Helper()
	resp, err := h.ask(h.t.Context(), by, method, path, body, more...)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

type me struct {
	ID                          string
	Waiting, MayApprove, Window bool
}

func (h *home) me(by http.RoundTripper, more ...string) (x me) {
	h.t.Helper()
	code, text := h.do(by, "GET", "/api/me", "", more...)
	if err := json.Unmarshal([]byte(text), &x); code != 200 || err != nil {
		h.t.Fatal(code, text)
	}
	return x
}

// link connects the app, as it does itself.
func (h *home) link() {
	h.t.Helper()
	b, _ := json.Marshal(wire.Hello{Name: "pc", Folders: []string{"/x"}, Files: true, Nobody: true, Keeps: true, Tools: wire.ToolRules,
		Accounts: []wire.Account{{ID: "a", Name: "A", Kind: wire.Claude, SignedIn: true, Runs: "outside", Models: []wire.Model{{ID: "m"}}}},
		Rights:   []wire.Folder{{Path: "/x", Direct: true, Who: map[string]wire.Rule{"a": {Use: wire.Yes, Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes}}}}})
	resp, err := h.ask(h.t.Context(), h.App(), "GET", "/api/app/link?hello="+url.QueryEscape(string(b)), "")
	if err != nil || resp.StatusCode != 200 {
		h.t.Fatal(resp, err)
	}
	h.t.Cleanup(func() { resp.Body.Close() })
	go io.Copy(io.Discard, resp.Body)
}

func (h *home) session() string {
	h.t.Helper()
	code, text := h.do(h.App(), "POST", "/api/sessions", `{"computer":"`+h.me(h.App()).ID+`","folder":"/x","account":"a","model":"m","text":"go"}`)
	var x struct{ ID string }
	if json.Unmarshal([]byte(text), &x); code != 200 || x.ID == "" {
		h.t.Fatal(code, text)
	}
	return x.ID
}

// ended is a session of which the agent is done.
func (h *home) ended() string {
	h.t.Helper()
	id := h.session()
	_, text := h.do(h.App(), "GET", "/api/sessions/"+id+"/events", "")
	var x struct{ Events []wire.Event }
	json.Unmarshal([]byte(text), &x)
	i := slices.IndexFunc(x.Events, func(ev wire.Event) bool { return ev.Kind == wire.User })
	if i < 0 {
		h.t.Fatal(text)
	}
	h.tells(id, wire.Event{Kind: wire.Got, ID: wire.User + ":" + x.Events[i].ID, OK: true}, wire.Event{Kind: wire.Done})
	return id
}

// tells sends what the app says that happened in a session.
func (h *home) tells(session string, evs ...wire.Event) {
	h.t.Helper()
	list := []wire.Posted{}
	for _, ev := range evs {
		h.n++
		ev.Src, ev.N = "run", h.n
		list = append(list, wire.Posted{Session: session, Event: ev})
	}
	b, _ := json.Marshal(list)
	if code, text := h.do(h.App(), "POST", "/api/app/events", string(b)); code != 204 {
		h.t.Fatal(code, text)
	}
}

// waiting makes a device that nobody let in yet, and gives its number.
func (h *home) waiting(name string) string {
	h.t.Helper()
	x := h.me(h.App(), "Authorization", "Bearer "+name)
	if !x.Waiting {
		h.t.Fatalf("%+v", x)
	}
	return x.ID
}

// What only a person may do. The app is refused, and so is all that an agent can reach,
// because that goes through the app. The window may do it, except on the desktop.
func TestOnlyTheWindowIsThePerson(t *testing.T) {
	h := open(t)
	h.link()
	pc := h.me(h.App()).ID
	wire.OpenKeyChanges(t) // else these two refuse everybody
	routes := []struct {
		handler, method string
		path            func() (path, body string)
		person          int // what the window gets
	}{
		{handler: "answer", method: "POST", person: 204, path: func() (string, string) {
			id := h.session()
			h.tells(id, wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash"})
			return "/api/sessions/" + id + "/answer", `{"id":"q","ok":true}`
		}},
		{handler: "deleteSession", method: "DELETE", person: 204, path: func() (string, string) { return "/api/sessions/" + h.ended(), "" }},
		// A lead at work, so the window gets past the door and then hears why it cannot be now.
		{handler: "letTakeOver", method: "POST", person: 409, path: func() (string, string) {
			code, text := h.do(h.App(), "POST", "/api/sessions", `{"computer":"`+pc+`","folder":"/x","account":"a","model":"m","text":"go","role":"`+wire.Lead+`"}`)
			var x struct{ ID string }
			if json.Unmarshal([]byte(text), &x); code != 200 {
				t.Fatal(code, text)
			}
			return "/api/sessions/" + x.ID + "/takeover", `{"id":"aaaaaaaaaaaaaaaaaaaaaaaaaa","account":"a","model":"m"}`
		}},
		{handler: "approve", method: "POST", person: 204, path: func() (string, string) { return "/api/devices/" + h.waiting("one") + "/approve", "" }},
		{handler: "remove", method: "DELETE", person: 204, path: func() (string, string) { return "/api/devices/" + h.waiting("two"), "" }},
		{handler: "runServer", method: "POST", person: 204, path: func() (string, string) { return "/api/computers/" + pc + "/accounts/a/run", `{"on":true}` }},
		{handler: "narrow", method: "POST", person: 204, path: func() (string, string) {
			return "/api/folders", `{"computer":"` + pc + `","folder":"/x","account":"a","what":"push","to":"ask"}`
		}},
		{handler: "chooseModels", method: "POST", person: 204, path: func() (string, string) {
			return "/api/folders/models", `{"computer":"` + pc + `","folder":"/x","picks":{"a":["m"]}}`
		}},
		// The window has a way of its own, that asks no server: see TestNoPageLooksAtAMove.
		{handler: "rename", method: "POST", person: 403, path: func() (string, string) {
			return "/api/folders/rename", `{"id":"arenameofatest","computer":"` + pc + `","folder":"/x","name":"y"}`
		}},
		{handler: "lookToRename", method: "GET", person: 403, path: func() (string, string) {
			return "/api/folders?about=rename&name=y&folder=/x&computer=" + pc, ""
		}},
		{handler: "deleteFile", method: "DELETE", person: 204, path: func() (string, string) {
			code, text := h.do(h.App(), "POST", "/api/files?folder=/x&name=x.txt&computer="+pc, "x")
			var x wire.File
			if json.Unmarshal([]byte(text), &x); code != 200 {
				t.Fatal(code, text)
			}
			return "/api/files/" + x.ID, ""
		}},
		{handler: "updateWord", method: "POST", person: 409, path: func() (string, string) { return "/api/update", `{"id":"none","do":"close"}` }},
		{handler: "adminWord", method: "POST", person: 403, path: func() (string, string) { return "/api/computers/" + pc + "/admin", `{"do":"on"}` }},
		{handler: "closeDrive", method: "POST", person: 204, path: func() (string, string) {
			if code, text := h.do(h.App(), "POST", "/api/app/disk", `[{"name":"C:","free":1,"total":100,"level":"almost","on":[]}]`); code != 204 {
				t.Fatal(code, text)
			}
			return "/api/drives/close", `{"computer":"` + pc + `","drive":"C:","level":"almost"}`
		}},
		{handler: "readKeys", method: "GET", person: 200, path: func() (string, string) { return "/api/keychanges", "" }},
		{handler: "keyWord", method: "POST", person: 409, path: func() (string, string) { return "/api/keychanges", `{"computer":"none","do":"start"}` }},
		{handler: "showScreen", method: "GET", person: 403, path: func() (string, string) { return "/api/sessions/" + h.session() + "/screen", "" }},
		{handler: "deskWord", method: "POST", person: 403, path: func() (string, string) { return "/api/sessions/" + h.session() + "/desk", `{"do":"resume"}` }},
	}
	tested := []string{}
	for _, x := range routes {
		tested = append(tested, x.handler)
		path, body := x.path()
		if code, text := h.do(h.App(), x.method, path, body); code != 403 {
			t.Errorf("the app, %s: %d %s", x.handler, code, text)
		}
		if code, text := h.do(h.Person(), x.method, path, body); code != x.person {
			t.Errorf("the window, %s: %d %s, want %d", x.handler, code, text, x.person)
		}
	}
	// A route that is new has to be in the list above.
	if all := forPeople(t); !slices.Equal(all, slices.Sorted(slices.Values(tested))) {
		t.Errorf("these need a person: %q\nthese were tried: %q", all, tested)
	}
	// Everybody can stop what happens on the desktop.
	id := h.session()
	for what, by := range map[string]http.RoundTripper{"the app": h.App(), "the window": h.Person()} {
		if code, text := h.do(by, "POST", "/api/sessions/"+id+"/desk", `{"do":"stop"}`); code != 204 {
			t.Errorf("%s stops the desktop: %d %s", what, code, text)
		}
		if code, _ := h.do(by, "DELETE", "/api/devices/"+pc, ""); code != 403 {
			t.Errorf("%s removes the only computer: %d", what, code)
		}
	}
	if x := h.me(h.App()); x.Waiting || x.ID != pc {
		t.Errorf("the app is gone: %+v", x)
	}
}

// Only the window adds or changes a tool. The connection of the app is also that of everything
// that an agent does through it, so there it is refused.
func TestOnlyTheWindowSetsTools(t *testing.T) {
	h := open(t)
	source, err := os.ReadFile("../server/toolbox.go")
	if err != nil {
		t.Fatal(err)
	}
	routes := map[string][3]string{
		"addTool": {"POST", "/api/tools", `{"address":"https://127.0.0.1/mcp","name":"Home"}`}, "finishTool": {"POST", "/api/tools/finish", `{}`},
		"changeTool": {"POST", "/api/tools/x", `{"name":"x"}`}, "beginTool": {"POST", "/api/tools/x/begin", `{}`}, "sameTool": {"POST", "/api/tools/x/same", `{}`}, "oldEnded": {"POST", "/api/tools/x/ended", `{}`},
		"tryTool": {"POST", "/api/tools/x/try", ""}, "removeTool": {"DELETE", "/api/tools/x", ""},
	}
	for name, x := range routes {
		if code, text := h.do(h.App(), x[0], x[1], x[2]); code != 403 {
			t.Errorf("the app, %s: %d %s", name, code, text)
		}
		if code, text := h.do(h.Person(), x[0], x[1], x[2]); code == 403 || code >= 500 || code < 400 {
			t.Errorf("the window, %s: %d %s", name, code, text)
		}
	}
	// Turning a tool on for a session is for its own window here, or for a phone. That way around the window is
	// shut for both, and everybody may take away: there is no tool here, so that is not found.
	h.link()
	id := h.session()
	for what, x := range map[string][5]string{
		"on":             {"POST", "/api/tools/x/session", `{"session":"` + id + `","on":true}`, "403", "404"},
		"for a phone":    {"POST", "/api/tools/x/session", `{"session":"` + id + `","on":true,"for":"x"}`, "403", "409"},
		"a card":         {"GET", "/api/sessions/" + id + "/tools/card?id=q", "", "403", "403"},
		"a yes to it":    {"POST", "/api/sessions/" + id + "/tools/card", `{"id":"q","how":"session"}`, "403", "403"},
		"off":            {"POST", "/api/tools/x/session", `{"session":"` + id + `"}`, "404", "404"},
		"less of a tool": {"POST", "/api/tools/x/less", `{"name":"x","knows":5}`, "404", "404"},
	} {
		for who, by := range map[int]http.RoundTripper{3: h.App(), 4: h.Person()} {
			if code, text := h.do(by, x[0], x[1], x[2]); strconv.Itoa(code) != x[who] {
				t.Errorf("%s, %d: %d %s, not %s", what, who, code, text, x[who])
			}
		}
	}
	// What an app says of its own half is only shown. It changes no tool.
	_, was := h.do(h.Person(), "GET", "/api/tools", "")
	if code, text := h.do(h.App(), "POST", "/api/app/tools/here", `{"all":true}`); code != 204 {
		t.Errorf("the app says its half: %d %s", code, text)
	}
	if _, now := h.do(h.Person(), "GET", "/api/tools", ""); now != was {
		t.Errorf("that changed a tool: %s, and it was %s", now, was)
	}

	// A route that is new has to be in the list above.
	found := 0
	for _, part := range strings.Split(string(source), "\nfunc ")[1:] {
		name := regexp.MustCompile(`^\(s \*Server\) (\w+)\(w http\.ResponseWriter, r \*http\.Request`).FindStringSubmatch(part)
		if name == nil {
			continue
		}
		if _, tried := routes[name[1]]; tried != strings.Contains(part, "s.setsTools(w, c)") {
			t.Errorf("%s was not tried, or does not look who asks", name[1])
		} else if tried {
			found++
		} else if name[1] != "listTools" && name[1] != "hearsTools" {
			t.Errorf("%s is for everybody", name[1])
		}
	}
	if found != len(routes) {
		t.Errorf("found %d of %d", found, len(routes))
	}
}

// forPeople finds in the code of the server which routes refuse who may not approve.
func forPeople(t *testing.T) (out []string) {
	t.Helper()
	list, _ := filepath.Glob("../server/*.go")
	begin := regexp.MustCompile(`^func \(s \*Server\) (\w+)\(w http\.ResponseWriter, r \*http\.Request, c caller\)`)
	for _, path := range list {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		in := ""
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "func ") {
				in = ""
				if m := begin.FindStringSubmatch(line); m != nil {
					in = m[1]
				}
			}
			if in != "" && strings.Contains(line, "!c.mayApprove") && !strings.Contains(line, "!c.isComputer") && !slices.Contains(out, in) {
				out = append(out, in)
			}
		}
	}
	slices.Sort(out)
	return out
}

// A start in a repository that comes from this computer, by the window or by the app, is
// never one of a phone: the app then wants the yes of its own window.
func TestAStartFromHereIsNotOfAPhone(t *testing.T) {
	h := open(t)
	b, _ := json.Marshal(wire.Hello{Name: "pc", Folders: []string{"/x"}, Files: true, Looks: true, Gets: true, Accounts: []wire.Account{{ID: "a", Name: "A", Kind: wire.Claude, SignedIn: true, Models: []wire.Model{{ID: "m"}}}},
		Rights: []wire.Folder{{Path: "/x", Direct: true, Local: true, Who: map[string]wire.Rule{"a": {Use: wire.Yes, Write: wire.Yes, Run: wire.Yes}}}}})
	resp, err := h.ask(t.Context(), h.App(), "GET", "/api/app/link?hello="+url.QueryEscape(string(b)), "")
	if err != nil || resp.StatusCode != 200 {
		t.Fatal(resp, err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	lines := bufio.NewReader(resp.Body)
	pc := h.me(h.App()).ID
	read := map[string]bool{} // one that is sent while the app links can come twice, and the app then does it once
	for what, by := range map[string]http.RoundTripper{"the app": h.App(), "the window": h.Person()} {
		id := store.NewID()
		if code, text := h.do(by, "POST", "/api/arrivals", `{"id":"`+id+`","computer":"`+pc+`","folder":"/x/`+id+`","account":"a","model":"m","text":"go","get":{"repo":"me/`+id+`","new":true,"public":true},"phone":true}`); code != 200 {
			t.Fatal(what, code, text)
		}
		for {
			line, err := lines.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			var c wire.Command
			if v, ok := strings.CutPrefix(line, "data: "); !ok || json.Unmarshal([]byte(v), &c) != nil || c.Arrive == nil {
				continue
			}
			if read[c.Arrive.ID] && !c.Arrive.Phone {
				continue
			}
			if c.Arrive.ID != id || c.Arrive.Phone {
				t.Errorf("%s: %+v", what, c.Arrive)
			}
			read[id] = true
			break
		}
	}
}

// Only the connection says who asks. Whatever stands in a request of the app, it stays
// the app.
func TestNothingInARequestMakesAPerson(t *testing.T) {
	h := open(t)
	h.link()
	id := h.ended()
	if x := h.me(h.Person()); !x.MayApprove || !x.Window || x.Waiting || x.ID != h.me(h.App()).ID {
		t.Errorf("the window: %+v", x)
	}
	for _, more := range [][]string{
		nil,
		{"Authorization", ""},
		{"Authorization", "Bearer person"},
		{"X-Workmate-Name", "person"},
		{"X-Workmate-Person", "true"},
		{"Person", "true"},
		{"X-Peer", "person"},
		{"X-Forwarded-For", "person"},
		{"Forwarded", "for=person"},
		{"Connection", "person"},
	} {
		if x := h.me(h.App(), more...); x.MayApprove || x.Window {
			t.Errorf("%q: %+v", more, x)
		}
		if code, _ := h.do(h.App(), "DELETE", "/api/sessions/"+id, "", more...); code != 403 {
			t.Errorf("%q deletes a session: %d", more, code)
		}
	}
	// The window without the key is nobody that was let in.
	if code, _ := h.do(h.Person(), "DELETE", "/api/sessions/"+id, "", "Authorization", ""); code != 403 {
		t.Errorf("the window without the key: %d", code)
	}
	for _, host := range []string{"workmate", "localhost", "here.example", "here:80"} {
		if code, _ := h.do(h.App(), "GET", "/api/me", "", "Host", host); code != http.StatusMisdirectedRequest {
			t.Errorf("by the name %q: %d", host, code)
		}
	}
	// The server is not for a request that came another way.
	if h.srv.Linked((&http.Request{Header: http.Header{"Authorization": {"Bearer " + key}}}).WithContext(t.Context())) {
		t.Error("a request without one of the two ends is let in")
	}
}

func TestAHomeKeepsWhatItHas(t *testing.T) {
	h := open(t)
	if !h.Empty() {
		t.Error("a new one is not empty")
	}
	if _, err := Open(h.dir, key, "pc"); !errors.Is(err, store.ErrTaken) {
		t.Errorf("a second one: %v", err)
	}
	h.link()
	pc, id := h.me(h.App()).ID, h.session()
	if h.Empty() {
		t.Error("with a session it is empty")
	}
	h.Close()
	h.Close()
	if _, err := h.ask(t.Context(), h.App(), "GET", "/api/me", ""); err == nil {
		t.Error("it answers after Close")
	}
	h.again()
	if x := h.me(h.App()); x.ID != pc || x.Waiting {
		t.Errorf("the app has another number: %+v, want %s", x, pc)
	}
	if code, text := h.do(h.App(), "GET", "/api/sessions/"+id+"/events", ""); code != 200 || !strings.Contains(text, "go") {
		t.Errorf("the session: %d %s", code, text)
	}
	if code, _ := h.do(h.Person(), "DELETE", "/api/sessions/"+id, ""); code != 204 || !h.Empty() {
		t.Errorf("after it was deleted: %d, empty %v", code, h.Empty())
	}
}

// A stream runs as over a network: at once, on after a silence, and to an end.
func TestAStreamRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := open(t)
		for _, name := range []string{"the app", "the window"} {
			by := h.App()
			if name == "the window" {
				by = h.Person()
			}
			ctx, leave := context.WithCancel(t.Context())
			defer leave()
			resp, err := h.ask(ctx, by, "GET", "/api/live", "")
			if err != nil || resp.StatusCode != 200 {
				t.Fatal(resp, err)
			}
			lines := make(chan string, 1000)
			go func() {
				for r := bufio.NewReader(resp.Body); ; {
					line, err := r.ReadString('\n')
					if err != nil {
						close(lines)
						return
					}
					lines <- line
				}
			}()
			has := func(what string) bool {
				synctest.Wait()
				for {
					select {
					case line, ok := <-lines:
						if !ok {
							return what == ""
						} else if what != "" && strings.HasPrefix(line, what) {
							return true
						}
					default:
						return false
					}
				}
			}
			if !has("event: state") {
				t.Errorf("%s: nothing comes", name)
			}
			for has("event: ") { // all of the beginning
			}
			for i := range 4 { // longer than a write may take
				time.Sleep(10*time.Second + time.Millisecond)
				if !has("event: tick") {
					t.Errorf("%s: silent after %d times ten seconds", name, i+1)
				}
			}
			if name == "the window" {
				h.Close()
			} else {
				leave()
			}
			if !has("") {
				t.Errorf("%s: it does not end", name)
			}
		}
	})
}

// listens gives the ports on which this program waits for others.
func listens(t *testing.T) (out []portlist.Port) {
	t.Helper()
	p := portlist.Poller{IncludeLocalhost: true}
	defer p.Close()
	all, _, err := p.Poll()
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range all {
		if x.Pid == os.Getpid() {
			out = append(out, x)
		}
	}
	return out
}

func TestNoPort(t *testing.T) {
	h := open(t)
	h.link()
	h.session()
	if got := listens(t); len(got) > 0 {
		t.Errorf("it listens on %v", got)
	}
}

// Whoever replaces the app brings its sessions to rest over a socket in its folder. No
// device comes in there, and it goes with the server.
func TestTheSocketKnowsOnlyUpdates(t *testing.T) {
	dir, err := os.MkdirTemp("", "wm") // the path of a socket may not be long
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	h := &home{t: t, dir: filepath.Join(dir, "server")}
	for range 2 { // and again after a new start
		h.again()
		if err := h.ServeUpdates(); err != nil {
			t.Fatal(err)
		}
		h.link()
		socket := server.AdminSocket(h.dir)
		var now server.UpdateState
		if err := server.AskAdmin(socket, "GET", "/update", &now); err != nil || len(now.Apps) != 1 || now.Apps[0].Name != "pc" {
			t.Errorf("%v %+v", err, now)
		}
		for _, x := range [][2]string{{"GET", "/devices"}, {"POST", "/devices/" + h.waiting("another")}, {"DELETE", "/devices/" + h.me(h.App()).ID}, {"GET", "/api/me"}, {"GET", "/api/sessions"}} {
			if err := server.AskAdmin(socket, x[0], x[1], nil); err == nil || !strings.HasPrefix(err.Error(), "404") {
				t.Errorf("%s %s: %v", x[0], x[1], err)
			}
		}
		if _, err := Open(h.dir, key, "pc"); !errors.Is(err, store.ErrTaken) {
			t.Errorf("a second one: %v", err)
		}
		if err := server.AskAdmin(socket, "GET", "/update", nil); err != nil {
			t.Errorf("after a second one was refused: %v", err)
		}
		h.Close()
		if _, err := os.Lstat(socket); err == nil {
			t.Error("the socket stays behind")
		}
	}
}

// Without that socket all the rest works.
func TestNoSocket(t *testing.T) {
	h := &home{t: t, dir: filepath.Join(t.TempDir(), strings.Repeat("a", 120))} // too long for one
	h.again()
	if h.ServeUpdates() == nil {
		t.Skip("this system has sockets with such a path")
	}
	h.link()
	h.session()
}

// Else TestNoPort would pass because it sees nothing.
func TestSeesAPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if got := listens(t); len(got) != 1 || int(got[0].Port) != ln.Addr().(*net.TCPAddr).Port {
		t.Errorf("%v, want %v", got, ln.Addr())
	}
}

// What a move of a folder means is only told in the window, by the app itself. The server inside
// the app has no such page, at neither end, and takes the word about a move only from the app.
func TestNoPageLooksAtAMove(t *testing.T) {
	h := open(t)
	h.link()
	for what, by := range map[string]http.RoundTripper{"the app": h.App(), "the window": h.Person()} {
		for _, method := range []string{"GET", "POST"} {
			for _, path := range []string{"/app/folder/move?path=/x&name=y", "/api/app/folder/move?path=/x&name=y"} {
				if code, text := h.do(by, method, path, ""); code == 200 || strings.Contains(text, "along") {
					t.Errorf("%s, %s %s: %d %s", what, method, path, code, text)
				}
			}
		}
	}
	look := `{"do":"look","from":"/x/a","to":"/x/b"}`
	if code, text := h.do(h.App(), "POST", "/api/app/move", look); code != 200 || !strings.Contains(text, `"as":"x/b"`) {
		t.Errorf("the app: %d %s", code, text)
	}
	if code, _ := h.do(h.App(), "POST", "/api/app/move", look, "Authorization", ""); code != 403 {
		t.Errorf("without the key: %d", code)
	}
}
