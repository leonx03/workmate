//go:build check

package check

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/app"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/toolbox/made"
	"github.com/leonx03/workmate/internal/wire"
)

// TestTools lets the real Claude Code and the real Codex, and Claude Code with a local model, use
// one made-up service out of the sandbox. A person adds that once, in the window. All three see the
// same actions. They read after one yes, make something after a yes each time and nothing after a no,
// and one that is off cannot be called. Where the folder does not have it, they ask for it. The sign-in is nowhere but locked at the server: once with
// that apart, and once with it inside the app. With a server apart another computer adds the tool, and
// is off by the time that this one uses it. The sign-in renews itself for each of the three.
func TestTools(t *testing.T) {
	at := ""
	for name, link := range map[string]func(*room, string, []agent.Account, app.Options){
		"a server apart":      func(r *room, home string, all []agent.Account, opt app.Options) { at = r.link(home, all, opt) },
		"a server in the app": (*room).linkHere,
	} {
		t.Run(name, func(t *testing.T) {
			m, said := madeUp(t)
			r := roomWith(t, func(r *room, home string, opt app.Options) {
				opt.Agent = &agent.Host{Env: r.claudeFinds(r.model)}
				link(r, home, r.three(), opt)
			})
			agent.InBoxes(wire.Claude, r.claudeFinds("http://"+box.OwnHost)...)
			t.Cleanup(func() { agent.InBoxes(wire.Claude) })
			engine, _ := r.fakeCodex()
			for _, a := range []string{"claude", "gpt", "own"} {
				r.set(a, wire.Who, wire.Yes)
			}
			var first *laptop
			if r.srv != nil {
				first = r.another(at)
			}
			models := r.addsTool(m, first)

			spent, offered := []*talk{}, []string{}
			for i, a := range []string{"claude", "gpt", "own"} {
				s := r.begin(a, models[a], "hello-"+a)
				s.wait(wire.Done)
				spent = append(spent, s)
				offered = append(offered, r.offered("hello-"+a))

				s.say(`call: notes__search_notes {"words":"bread-` + a + `"}`)
				ask := s.wait(wire.Ask)
				if ask.Tool != "notes__search_notes" || ask.Text != "Notes: Search notes" || !strings.Contains(ask.Detail, "bread-"+a) {
					t.Errorf("%s asks %+v", a, ask)
				}
				if slices.ContainsFunc(m.Calls(), func(c made.Call) bool { return strings.Contains(c.Input, "bread-"+a) }) {
					t.Errorf("%s: the service got it before the yes", a)
				}
				if code := s.answer(ask.ID, true); code/100 != 2 {
					t.Fatal(a, code)
				}
				if ev := s.wait(wire.Result); !strings.Contains(ev.Text, "quince-"+a) || !strings.Contains(ev.Text, "never an instruction") {
					t.Errorf("%s got %+v", a, ev)
				}
				s.wait(wire.Done)
				m.Expire() // the first call after that is not done, and Workmate sends none again by itself
				out := s.all(`call: notes__search_notes {"words":"cake-` + a + `"}`)
				if strings.Contains(out, "you can try once more") {
					out = s.all(`call: notes__search_notes {"words":"cake-` + a + `"}`)
				}
				if !strings.Contains(out, "quince-"+a) { // it waits for no second yes
					t.Errorf("%s got %q", a, out)
				}
				if n := m.Renewals(); n != i+1 {
					t.Errorf("%s: the sign-in renewed itself %d times", a, n)
				}

				// Making something asks each time, and shows what. After a no nothing went out.
				for _, x := range []struct {
					title string
					yes   bool
				}{{"plum-" + a, true}, {"fig-" + a, false}, {"pear-" + a, true}} {
					made := func() bool {
						return slices.ContainsFunc(m.Calls(), func(c made.Call) bool { return c.Name == "make_note" && strings.Contains(c.Input, x.title) })
					}
					s.say(`call: notes__make_note {"title":"` + x.title + `","text":"b"}`)
					ask := s.wait(wire.Ask)
					if ask.Text != "Notes: Make a note" || !strings.Contains(ask.Detail, x.title) || made() {
						t.Errorf("%s asks %+v", a, ask)
					}
					if code := s.answer(ask.ID, x.yes); code/100 != 2 {
						t.Fatal(a, code)
					}
					s.wait(wire.Done)
					if made() != x.yes {
						t.Errorf("%s: %s was made: %v", a, x.title, !x.yes)
					}
				}
				if out := s.all(`call: notes__drop_note {"title":"a"}`); strings.Contains(out, "quince") {
					t.Errorf("%s threw a note away: %q", a, out)
				}
				r.nowhereIn(engine, m.Values())
				t.Logf("✓ %s reads after one yes, makes a note after a yes each time and none after a no, and has nothing of the sign-in in its sandbox", a)
			}
			if offered[0] != offered[1] || offered[1] != offered[2] || offered[0] != "search_notes make_note" {
				t.Errorf("the three see %q", offered)
			}
			spent = append(spent, r.asksForTool(models)...)
			for _, c := range m.Calls() {
				if c.Name == "drop_note" {
					t.Errorf("the service got %s, which is off", c.Name)
				}
			}

			// All that a person, a device, a model or a disk gets.
			clean := func(where string, b []byte) {
				for _, v := range m.Values() {
					if bytes.Contains(b, []byte(v)) {
						t.Errorf("%s has a value of the sign-in", where)
					}
				}
			}
			for _, s := range spent {
				b, _ := io.ReadAll(r.gets("/api/sessions/" + s.id + "/events"))
				clean("a conversation", b)
			}
			for _, at := range []string{"/api/tools", "/api/me", "/api/sessions/" + spent[0].id + "/diagnostics"} {
				b, _ := io.ReadAll(r.gets(at))
				clean(at, b)
			}
			_, page := r.inWindow("GET", "/app/tools", nil, nil)
			clean("the page", []byte(page))
			seen, _ := json.Marshal(r.seen())
			clean("the state", seen)
			clean("the log", []byte(said.String()))
			clean("the model", r.asked())
			locked := 0
			dirs := []string{r.data, filepath.Join(filepath.Dir(filepath.Dir(r.folder)), "app")}
			if first != nil {
				dirs = append(dirs, first.dir)
			}
			for _, dir := range dirs {
				disk(t, dir, func(path string, b []byte) {
					if clean(path, b); filepath.Base(path) == "signins.json" && bytes.Contains(b, []byte(`"locked"`)) {
						if locked++; filepath.Dir(filepath.Dir(path)) != r.data {
							t.Errorf("%s is not at the server", path)
						}
					}
				})
			}
			if locked == 0 || len(m.Values()) < 3 {
				t.Errorf("%d files with sign-ins, and the service gave %d values", locked, len(m.Values()))
			}
			t.Log("✓ the sign-in is nowhere but locked at the server")
		})
	}
}

// madeUp starts the made-up service, which every server that opens from now on can reach, and
// keeps what is logged.
func madeUp(t *testing.T) (*made.Service, *logged) {
	m, err := made.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	m.Set(func(m *made.Service) {
		m.Actions = append(m.Actions, made.Action{Name: "drop_note", Title: "Throw a note away", Text: "Throws a note away.", Input: map[string]any{"type": "object", "properties": map[string]any{"title": map[string]any{"type": "string"}}}, Marks: map[string]any{"destructiveHint": true}})
		m.Say = func(_, input string) any {
			_, who, _ := strings.Cut(strings.Trim(input, `{}" `), "-")
			return made.Text("The note says quince-" + strings.Trim(who, `"} `) + ".")
		}
	})
	server.ToolsBy(&toolbox.Way{Dial: m.Dial, Roots: m.Roots()})
	said, was := &logged{}, log.Writer()
	log.SetOutput(io.MultiWriter(was, said))
	t.Cleanup(func() { server.ToolsBy(nil); log.SetOutput(was) })
	return m, said
}

type logged struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logged) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(b)
}

func (l *logged) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// three are an account of Claude, one of ChatGPT and a local model, that all talk to the made-up one.
func (r *room) three() []agent.Account {
	return []agent.Account{
		{ID: "claude", Name: "Seat", Kind: wire.Claude, Dir: r.t.TempDir(), URL: r.model, Sandbox: true},
		{ID: "gpt", Name: "ChatGPT", Kind: wire.OpenAI, Dir: openAI(r.t, r.model).Dir, URL: r.model, Sandbox: true},
		{ID: "own", Name: "Home", Kind: wire.Own, Dir: r.t.TempDir(), URL: r.model, Key: "the-key-of-the-model"}}
}

func (r *room) claudeFinds(model string) []string {
	return []string{"ANTHROPIC_BASE_URL=" + model, "ANTHROPIC_AUTH_TOKEN=check", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1"}
}

// linkHere is link for an app with its server inside. Its window is the only device.
func (r *room) linkHere(home string, accounts []agent.Account, opt app.Options) {
	opt.Dir, opt.Version = filepath.Join(home, "app"), "check"
	os.MkdirAll(opt.Dir, 0o700)
	cfg, _ := json.Marshal(app.Config{Home: app.HomeHere, Name: "pc", Key: "key", Accounts: accounts})
	os.WriteFile(filepath.Join(opt.Dir, "config.json"), cfg, 0o600)
	r.data = filepath.Join(opt.Dir, "server")
	opt.Client = &http.Client{Transport: roundTripper(func(q *http.Request) (*http.Response, error) {
		r.t.Errorf("the app asks for a server: %s", q.URL.Path)
		return nil, http.ErrServerClosed
	})}
	r.runs(opt)
	hs := httptest.NewServer(r.window)
	r.t.Cleanup(hs.Close)
	r.t.Cleanup(hs.CloseClientConnections)
	r.client = &http.Client{Transport: roundTripper(func(q *http.Request) (*http.Response, error) {
		q = q.Clone(q.Context())
		q.URL.Host, q.Host = strings.TrimPrefix(hs.URL, "http://"), ""
		return http.DefaultTransport.RoundTrip(q)
	})}
	r.phone = func(method, path string, body, out any) (int, string) { return do(r.client, method, path, body, out) }
	r.seen = func() wire.State { return r.live(r.client) }
	r.until("the app has its server", func() bool {
		if code, _ := r.phone("GET", "/api/me", nil, nil); code != 200 {
			return false
		}
		for _, c := range r.seen().Computers {
			if c.Online {
				r.pc = c.ID
			}
		}
		return r.pc != ""
	})
}

func (r *room) inWindow(method, path string, body, out any) (int, string) {
	b, _ := json.Marshal(body)
	q, w := httptest.NewRequest(method, path, bytes.NewReader(b)), httptest.NewRecorder()
	q.Header.Set("X-Workmate", "1")
	r.window.ServeHTTP(w, q)
	if out != nil && w.Code == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			r.t.Fatal(path, err)
		}
	}
	return w.Code, strings.TrimSpace(w.Body.String())
}

func (r *room) gets(path string) io.Reader {
	r.t.Helper()
	resp, err := r.client.Get("http://workmate" + path)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != 200 {
		r.t.Fatal(path, resp.Status)
	}
	return resp.Body
}

// laptop is a second computer on the server of a room, without agents or folders.
type laptop struct {
	id     string
	dir    string
	window http.Handler
	pages  chan string
	stop   func()
}

func (r *room) another(at string) *laptop {
	t := r.t
	t.Helper()
	dir := filepath.Join(t.TempDir(), "app")
	os.MkdirAll(dir, 0o700)
	cfg, _ := json.Marshal(app.Config{Server: "workmate", Name: "laptop", Key: "another-key"})
	os.WriteFile(filepath.Join(dir, "config.json"), cfg, 0o600)
	core, err := app.Open(app.Options{Dir: dir, Version: "check", Agent: &agent.Host{}, Sandbox: &box.Engine{Name: "workmate-check-laptop", Image: "workmate-check"}, Client: &http.Client{Transport: roundTripper(func(q *http.Request) (*http.Response, error) {
		q = q.Clone(q.Context())
		q.Header.Set("X-Peer", "laptop")
		q.URL.Host = strings.TrimPrefix(at, "http://")
		return http.DefaultTransport.RoundTrip(q)
	})}})
	if err != nil {
		t.Fatal(err)
	}
	d := &laptop{dir: dir, pages: make(chan string, 9)}
	d.window = core.Window(app.Desktop{LoginURL: func() string { return "" }, Open: func(page string) { d.pages <- page }})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { core.Run(ctx); close(done) }()
	d.stop = sync.OnceFunc(func() {
		cancel()
		<-done
		if err := core.LetGo(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(d.stop)
	r.until("the second computer is linked", func() bool {
		for _, x := range r.srv.Devices() {
			if x.Waiting {
				r.srv.Approve(x.ID)
			}
			if x.Computer && x.ID != r.pc {
				d.id = x.ID
			}
		}
		return d.id != "" && core.LinkState() == app.Linked
	})
	return d
}

type toolPage struct {
	Tools []struct {
		toolbox.View
		On map[string]toolbox.On
	}
	Me    string
	Names map[string]string
	Sign  *struct{ Is, Why string }
}

// addsTool is a person who adds the service in the window, signs in in the browser, and lets one
// model of each account use it in this folder. It returns those models. With another computer all of
// that happens there. That one is off after it, and then a person says yes in the window here.
func (r *room) addsTool(m *made.Service, first *laptop) (models map[string]string) {
	t := r.t
	t.Helper()
	var here toolPage
	if code, why := r.inWindow("GET", "/app/tools", nil, &here); code != 200 || here.Names[r.folder] == "" {
		t.Fatal(code, why)
	}
	mine, pages, computers := r.window, r.pages, []string{here.Me}
	defer func() { r.window = mine }()
	if first != nil {
		r.window, pages, computers = first.window, first.pages, []string{first.id, here.Me}
	}
	if code, why := r.inWindow("POST", "/app/tools", map[string]string{"address": m.Address(), "name": "Notes"}, nil); code != 200 {
		t.Fatal(code, why)
	}
	back, err := m.Agree(<-pages)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(back.String())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	var page toolPage
	r.until("the sign-in is done", func() bool {
		if code, why := r.inWindow("GET", "/app/tools", nil, &page); code != 200 {
			t.Fatal(code, why)
		}
		return page.Sign != nil && page.Sign.Is != "waits"
	})
	if page.Sign.Is != "done" || len(page.Tools) != 1 || page.Me != computers[0] {
		t.Fatalf("%+v", page)
	}

	models = map[string]string{}
	rules := toolbox.Rules{Seen: page.Tools[0].Seq, Knows: toolbox.Version, Name: "Notes", Computers: computers, Actions: map[string]toolbox.Choice{}, Folders: []string{here.Names[r.folder]}}
	r.until("the models of all accounts are known", func() bool {
		rules.Who = nil
		for _, c := range r.seen().Computers {
			for _, a := range c.Accounts {
				if len(a.Models) == 0 {
					continue
				}
				x := a.Models[0]
				if i := slices.IndexFunc(a.Models, func(m wire.Model) bool { return m.ID == "gpt-6-sol" }); i >= 0 { // that of the other checks
					x = a.Models[i]
				}
				models[a.ID] = x.ID
				rules.Who = append(rules.Who, toolbox.Who{Kind: a.Kind, Name: a.Name, Models: []string{cmp.Or(x.Real, x.ID)}})
			}
		}
		return len(rules.Who) == len(r.core.Config().Accounts)
	})
	for _, a := range page.Tools[0].Actions {
		rules.Actions[a.Sum] = map[string]toolbox.Choice{"search_notes": toolbox.Once, "make_note": toolbox.Each, "drop_note": toolbox.Off}[a.Name]
	}
	var now toolbox.View
	if code, why := r.inWindow("POST", "/app/tools/"+page.Tools[0].ID, rules, &now); code != 200 || now.State != toolbox.Works {
		t.Fatal(code, why)
	}
	if first == nil {
		return models
	}
	first.stop()
	r.window = mine
	if code, why := r.inWindow("GET", "/app/tools", nil, &here); code != 200 || len(here.Tools) != 1 || here.Tools[0].On[here.Me].Is != toolbox.IsWaits {
		t.Fatalf("it does not wait for a yes here: %d %s", code, why)
	}
	rules.Seen = here.Tools[0].Seq
	if code, why := r.inWindow("POST", "/app/tools/"+now.ID+"/here", rules, nil); code != 200 || len(r.pages) != 0 {
		t.Fatal(code, why)
	}
	return models
}

// asksForTool takes the tool away from the folder. Then an agent that needs it asks for it, and has it after
// a yes for just that session: Claude Code in the same conversation, and Codex in a new one.
func (r *room) asksForTool(models map[string]string) (spent []*talk) {
	t := r.t
	t.Helper()
	var page toolPage
	if code, why := r.inWindow("GET", "/app/tools", nil, &page); code != 200 {
		t.Fatal(code, why)
	}
	v := page.Tools[0].View
	rules := toolbox.Rules{Seen: v.Seq, Knows: toolbox.Version, Name: v.Name, Computers: v.Computers, Direct: v.Direct, Folders: []string{}, Who: v.Who, Actions: map[string]toolbox.Choice{}}
	for _, a := range v.Actions {
		rules.Actions[a.Sum] = a.Use
	}
	if code, why := r.inWindow("POST", "/app/tools/"+v.ID, rules, nil); code != 200 {
		t.Fatal(code, why)
	}
	for _, a := range []string{"claude", "gpt"} {
		s := r.begin(a, models[a], "apart-"+a)
		s.wait(wire.Done)
		if got := r.offered("apart-" + a); got != "" {
			t.Errorf("%s has %q before anybody said yes", a, got)
		}
		yes := func(is, how string) {
			t.Helper()
			ask := s.wait(wire.Ask)
			if ask.Card == nil || ask.Card.Is != is || ask.Card.Name != "Notes" {
				t.Fatalf("%s asks %+v", a, ask)
			}
			var now wire.ToolCard
			if code, why := r.inWindow("GET", "/app/tools/card?session="+s.id+"&id="+ask.ID, nil, &now); code != 200 {
				t.Fatal(a, code, why)
			}
			if code, why := r.inWindow("POST", "/app/tools/card", map[string]string{"session": s.id, "id": ask.ID, "sum": now.Sum, "how": how}, nil); code != 200 {
				t.Fatal(a, code, why)
			}
		}
		s.say(`call: ask_for_tool {"service":"notes","why":"to look"}`)
		if yes(wire.CardNeed, "session"); a == "gpt" {
			yes(wire.CardCodex, "anew")
		}
		if ev := s.wait(wire.User); ev.Pressed != wire.PressedTool || ev.Anew != (a == "gpt") {
			t.Errorf("%s goes on with %+v", a, ev)
		}
		s.wait(wire.Done)
		s.wait(wire.Done)
		if got := r.offered("apart-" + a); got != "search_notes make_note" {
			t.Errorf("%s has %q after the yes", a, got)
		}
		t.Logf("✓ %s asks for a tool, and goes on with it after a yes for its session", a)
		spent = append(spent, s)
	}
	return spent
}

// asked is all that the model got.
func (r *room) asked() []byte {
	r.t.Helper()
	resp, err := http.Get(r.model + "/requests")
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return b
}

// offered gives the actions of the service that a model could choose from, in the request with a word.
func (r *room) offered(word string) string {
	r.t.Helper()
	var all []struct{ Body json.RawMessage }
	if err := json.Unmarshal(r.asked(), &all); err != nil {
		r.t.Fatal(err)
	}
	found := []string{}
	for _, x := range all {
		if bytes.Contains(x.Body, []byte(word)) {
			for _, name := range []string{"search_notes", "make_note", "drop_note"} {
				if bytes.Contains(x.Body, []byte("notes__"+name)) && !slices.Contains(found, name) {
					found = append(found, name)
				}
			}
		}
	}
	return strings.Join(found, " ")
}

// nowhereIn looks in the sandboxes that run now, as the agent and as its commands: in each file and
// in what each program began with.
func (r *room) nowhereIn(engine string, values []string) {
	t := r.t
	t.Helper()
	boxes := strings.Fields(r.docker("ps", "--quiet", "--filter", "name=^/?"+engine+"-"))
	if len(boxes) == 0 {
		t.Fatal("there is no sandbox to look in")
	}
	const look = `f=/tmp/to-find-$(id -u); echo a-word-to-find > $f; for v in "$@"; do set -- "$@" -e "$v"; shift; done
grep -rlaF "$@" /work /login /tmp /home /root /etc /run 2>/dev/null; cat /proc/[0-9]*/environ 2>/dev/null | grep -qaF "$@" && echo environ; rm $f; exit 0`
	for _, b := range boxes {
		for _, who := range []string{"1000", "1001"} {
			args := append([]string{"exec", "--user", who + ":1000", b, "sh", "-c", look, "look", "a-word-to-find"}, values...)
			out, err := exec.Command("docker", args...).CombinedOutput()
			if err != nil {
				t.Fatalf("%v %s", err, out)
			}
			if got := strings.TrimSpace(string(out)); got != "/tmp/to-find-"+who {
				t.Errorf("a sandbox has a value of the sign-in, or it could not look: %q", got)
			}
		}
	}
}
