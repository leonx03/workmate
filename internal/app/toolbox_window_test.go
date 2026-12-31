package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

// presses is what a person does in the window, with a browser that keeps the pages it opens.
type presses struct {
	*tooled
	pages chan string
	w     http.Handler
}

func newPresses(t *testing.T) *presses {
	p := &presses{tooled: newTooled(t), pages: make(chan string, 9)}
	p.w = p.app.Window(Desktop{LoginURL: func() string { return "" }, Open: func(page string) { p.pages <- page }})
	return p
}

func (p *presses) does(method, path string, body, out any) (int, string) {
	p.t.Helper()
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, strings.NewReader(string(b)))
	r.Header.Set("X-Workmate", "1")
	w := httptest.NewRecorder()
	p.w.ServeHTTP(w, r)
	p.leaks(method+" "+path, w.Body.String())
	if out != nil && w.Code == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			p.t.Fatal(path, w.Body)
		}
	}
	return w.Code, strings.TrimSpace(w.Body.String())
}

func (p *presses) page() (out toolPage) {
	p.t.Helper()
	if code, text := p.does("GET", "/app/tools", nil, &out); code != 200 {
		p.t.Fatal(code, text)
	}
	return out
}

// visits is a browser that goes to an address, and gives what it shows.
func (p *presses) visits(at, host string) (int, string) {
	p.t.Helper()
	r, _ := http.NewRequest("GET", at, nil)
	if r.Host = host; host == "" {
		r.Host = r.URL.Host
	}
	resp, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(r)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// begins adds a tool, and gives the address to which the browser comes back.
func (p *presses) begins(name string) (back *url.URL) {
	p.t.Helper()
	if code, text := p.does("POST", "/app/tools", map[string]string{"address": p.made.Address(), "name": name}, nil); code != 200 {
		p.t.Fatal(code, text)
	}
	back, err := p.made.Agree(<-p.pages)
	if err != nil {
		p.t.Fatal(err)
	}
	return back
}

func (p *presses) signs(want string) *toolSign {
	p.t.Helper()
	var s *toolSign
	eventually(p.t, "the sign-in is "+want, func() bool { s = p.page().Sign; return s != nil && s.Is == want || s == nil && want == "" })
	return s
}

func TestAddingAToolInTheWindow(t *testing.T) {
	p := newPresses(t)
	if got := p.page(); len(got.Tools) != 0 || got.Sign != nil || got.Names[p.work] != "work" || got.Me == "" {
		t.Errorf("%+v", got)
	}
	back := p.begins("Notes")
	if s := p.page().Sign; s == nil || s.Is != "waits" || !s.New || s.Name != "Notes" {
		t.Errorf("%+v", s)
	}
	if code, text := p.does("POST", "/app/tools", map[string]string{"address": p.made.Address(), "name": "More"}, nil); code != 409 || text != errToolBusy.Error() {
		t.Errorf("a second one beside it: %d %s", code, text)
	}
	if code, text := p.visits(back.String(), ""); code != 200 || !strings.Contains(text, "close this page") {
		t.Error(code, text)
	}
	p.signs("done")
	got := p.page()
	if len(got.Tools) != 1 || got.Tools[0].State != toolbox.Look || got.Tools[0].Here || !slices.Equal(got.Tools[0].Computers, []string{got.Me}) {
		t.Fatalf("%+v", got.Tools)
	}
	v := got.Tools[0].View
	r := toolbox.Rules{Seen: v.Seq, Name: v.Name, Folders: []string{"work"}, Who: []toolbox.Who{{Kind: wire.Claude, Name: "Seat", Models: []string{"big-1"}}}, Reads: []string{v.Actions[0].Sum}}
	if code, text := p.does("POST", "/app/tools/"+v.ID, r, &v); code != 200 || v.State != toolbox.Works {
		t.Fatal(code, text)
	}
	if got := p.page().Tools[0]; !got.Here {
		t.Error("there is no yes of this computer")
	}
	// The page has the name of the computer, and never the whole address.
	if _, text := p.does("GET", "/app/tools", nil, nil); strings.Contains(text, p.made.Address()) {
		t.Error("the page has the whole address")
	}
	// Signing in again keeps the port, asks whether it is the same account, and the tool waits.
	p.does("POST", "/app/tools/stop", nil, nil) // the page read how it went
	p.signs("")
	if code, text := p.does("POST", "/app/tools/"+v.ID+"/sign", nil, nil); code != 204 {
		t.Fatal(code, text)
	}
	again, err := p.made.Agree(<-p.pages)
	if err != nil || again.Host != back.Host {
		t.Error(err, again, back)
	}
	p.visits(again.String(), "")
	p.signs("done")
	if v = p.page().Tools[0].View; v.State != toolbox.Same {
		t.Errorf("%+v", v)
	}
	if code, text := p.does("POST", "/app/tools/"+v.ID+"/same", map[string]any{"seen": v.Seq, "same": true}, nil); code != 200 {
		t.Error(code, text)
	}
	if got := p.page().Tools[0]; got.State != toolbox.Works || !got.Here {
		t.Errorf("%+v", got)
	}
	if code, text := p.does("POST", "/app/tools/"+v.ID+"/try", nil, nil); code != 200 {
		t.Error(code, text)
	}
	good := p.made.Good()
	var gone struct{ Gone string }
	if code, _ := p.does("DELETE", "/app/tools/"+v.ID, nil, &gone); code != 200 || gone.Gone != string(toolbox.GoneThere) || p.made.Good() != good-1 {
		t.Error(code, gone, p.made.Good())
	}
	p.page()
	if _, ok := p.app.yesHere.get(p.app.toolLink(), v.ID); ok {
		t.Error("the yes stays after the tool")
	}
}

// What comes to the listener and is not the answer of this try changes nothing.
func TestAWrongAnswerInTheBrowser(t *testing.T) {
	p := newPresses(t)
	back := p.begins("Notes")
	with := func(change func(url.Values)) string {
		u := *back
		q := u.Query()
		change(q)
		u.RawQuery = q.Encode()
		return u.String()
	}
	at := "http://" + back.Host
	for name, x := range map[string]struct {
		to, host string
		code     int
	}{
		"another state":        {with(func(q url.Values) { q.Set("state", "x") }), "", 400},
		"no state":             {with(func(q url.Values) { q.Del("state") }), "", 400},
		"two states":           {with(func(q url.Values) { q.Add("state", "x") }), "", 400},
		"two codes":            {with(func(q url.Values) { q.Add("code", "x") }), "", 400},
		"another page":         {at + "/", "", 404},
		"another path":         {at + "/tools/backs?" + back.RawQuery, "", 404},
		"by another name":      {back.String(), "rebound.example", 404},
		"by the name of local": {back.String(), strings.Replace(back.Host, "127.0.0.1", "localhost", 1), 404},
	} {
		if code, text := p.visits(x.to, x.host); code != x.code || strings.Contains(text, back.Query().Get("code")) {
			t.Errorf("%s: %d %s", name, code, text)
		}
	}
	resp, err := http.Post(back.String(), "text/plain", nil)
	if err != nil || resp.StatusCode != 404 {
		t.Error("sent as a form", err)
	} else {
		resp.Body.Close()
	}
	if s := p.page().Sign; s == nil || s.Is != "waits" {
		t.Fatalf("%+v", s)
	}
	// The good one counts once. After that nobody listens there.
	if code, _ := p.visits(back.String(), ""); code != 200 {
		t.Error(code)
	}
	if code, text := p.visits(back.String(), ""); code == 200 {
		t.Error("the same once more:", text)
	}
	p.signs("done")
	eventually(t, "nobody listens any more", func() bool { code, _ := p.visits(back.String(), ""); return code == 0 })
	if len(p.page().Tools) != 1 {
		t.Error("it is not there once")
	}
}

// A sign-in that fails, takes too long or is stopped leaves nothing of a tool that was new.
func TestASignInThatEnds(t *testing.T) {
	p := newPresses(t)
	none := func(what string) {
		t.Helper()
		eventually(t, what+": the tool goes", func() bool { return len(p.page().Tools) == 0 })
	}
	back := p.begins("Notes")
	q := back.Query()
	q.Del("code")
	q.Set("error", "access_denied")
	back.RawQuery = q.Encode()
	p.visits(back.String(), "")
	if s := p.signs("failed"); s.Why != toolbox.ErrNotYou.Error() {
		t.Errorf("%+v", s)
	}
	none("refused")
	p.does("POST", "/app/tools/stop", nil, nil)

	back = p.begins("Notes")
	p.does("POST", "/app/tools/stop", nil, nil)
	p.signs("")
	none("stopped")
	if code, _ := p.visits(back.String(), ""); code == 200 {
		t.Error("it still listens after Stop")
	}

	wait := toolSignTime
	toolSignTime = 50 * time.Millisecond
	p.begins("Notes")
	if s := p.signs("failed"); s.Why != errToolTime.Error() {
		t.Errorf("%+v", s)
	}
	toolSignTime = wait
	none("too late")

	// A session that uses the desktop could press in the browser.
	p.does("POST", "/app/tools/stop", nil, nil)
	back = p.begins("Notes")
	p.app.guard(1)
	p.visits(back.String(), "")
	if s := p.signs("failed"); !strings.Contains(s.Why, "a session uses this computer now") {
		t.Errorf("%+v", s)
	}
	for _, x := range [][2]string{{"POST", "/app/tools"}, {"POST", "/app/tools/x"}, {"POST", "/app/tools/x/sign"}, {"POST", "/app/tools/x/same"}, {"POST", "/app/tools/x/try"}, {"DELETE", "/app/tools/x"}} {
		if code, _ := p.does(x[0], x[1], map[string]string{}, nil); code != 403 {
			t.Errorf("%s %s while a session has the mouse: %d", x[0], x[1], code)
		}
	}
	p.app.guard(-1)
}

// A page that is not on HTTPS is never opened, whatever the server says.
func TestAPageThatIsNotSafe(t *testing.T) {
	for _, page := range []string{"http://made.example/authorize?state=s", "file:///c:/windows/system32/calc.exe?state=s", "https://me:word@made.example/?state=s", "javascript:alert(1)?state=s", "https:///x?state=s", "https://made.example/authorize", "", "ms-settings:x?state=s"} {
		a, _ := newApp(t)
		a.toolsThere.Store(true)
		gone := false
		a.opt.Client = &http.Client{Transport: trip(func(r *http.Request) (*http.Response, error) {
			out := any(toolbox.View{ID: "one", Name: "Notes", State: toolbox.SignedOut})
			if strings.HasSuffix(r.URL.Path, "/begin") {
				out = map[string]string{"page": page}
			}
			gone = gone || r.Method == "DELETE"
			b, _ := json.Marshal(out)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b))), Request: r}, nil
		})}
		opened := ""
		w := httptest.NewRecorder()
		a.Window(Desktop{LoginURL: func() string { return "" }, Open: func(page string) { opened = page }}).ServeHTTP(w, httptest.NewRequest("POST", "/app/tools", strings.NewReader(`{"address":"https://made.example/mcp","name":"Notes"}`)))
		if w.Code != 400 || strings.TrimSpace(w.Body.String()) != errToolPage.Error() || opened != "" || !gone || !a.toolSigns.free() {
			t.Errorf("%q: %d %s, opened %q, gone %v", page, w.Code, w.Body, opened, gone)
		}
	}
}

// With the server inside the app only the window gets in. What an agent can reach does not, and
// neither does the window while a session has the mouse.
func TestOnlyTheWindowSetsToolsInside(t *testing.T) {
	a := aloneIn(t, filepath.Join(t.TempDir(), "app"), Options{})
	if err := a.keep(func(c *Config) { c.Home = HomeHere }); err != nil {
		t.Fatal(err)
	}
	if err := a.openHome(); err != nil {
		t.Fatal(err)
	}
	a.toolsThere.Store(true)
	add := map[string]string{"address": "http://made.example/mcp", "name": "Notes"}
	if code, text := inWindow(a, "POST", "/app/tools", add, nil); code != 400 || !strings.Contains(text, "begins with https://") {
		t.Errorf("the window: %d %s", code, text)
	}
	b, _ := json.Marshal(add)
	if _, code, err := a.fetch(t.Context(), "POST", "/api/tools", strings.NewReader(string(b))); code != 403 {
		t.Errorf("what an agent can reach: %d %v", code, err)
	}
	a.guard(1)
	if code, _ := inWindow(a, "POST", "/app/tools", add, nil); code != 403 {
		t.Errorf("while a session has the mouse: %d", code)
	}
	if code, err := a.toolAsk(t.Context(), "POST", "/api/tools", add, nil); code != 403 {
		t.Errorf("the same past the page: %d %v", code, err)
	}
	a.guard(-1)
}

// A yes in this window is for what the person chose here, whatever the server makes of it.
func TestAYesIsForWhatWasChosenHere(t *testing.T) {
	p := newPresses(t)
	v, _ := p.adds("Notes")
	path := filepath.Join(p.app.opt.Dir, "toolbox.json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if p.page().Tools[0].Here {
		t.Error("a yes without the file")
	}
	wide := v
	wide.Folders, wide.Who = []string{"work", "everything"}, append(slices.Clone(v.Who), toolbox.Who{Kind: wire.Claude, Name: "Second", Models: []string{"big-1"}})
	if err := p.app.sayYes(wide, toolbox.Rules{Folders: v.Folders, Who: v.Who, Reads: []string{v.Actions[0].Sum}}); err != nil {
		t.Fatal(err)
	}
	link := p.app.toolLink()
	if !p.app.saidHere(link, v) || p.app.saidHere(link, wide) {
		t.Error("the yes covers more than what was chosen")
	}
}
