//go:build check

package check

import (
	"bytes"
	"cmp"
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

// TestTools lets the real Claude Code and the real Codex, and Claude Code with a local model, read
// from one made-up service out of the sandbox. A person adds that once, in the window. All three
// see the same actions, one that is off cannot be called, and the sign-in is nowhere but locked at
// the server: once with that apart, and once with it inside the app.
func TestTools(t *testing.T) {
	for name, link := range map[string]func(*room, string, []agent.Account, app.Options){
		"a server apart":      func(r *room, home string, all []agent.Account, opt app.Options) { r.link(home, all, opt) },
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
			models := r.addsTool(m)

			spent, offered := []*talk{}, []string{}
			for _, a := range []string{"claude", "gpt", "own"} {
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
				if out := s.all(`call: notes__search_notes {"words":"cake-` + a + `"}`); !strings.Contains(out, "quince-"+a) { // it waits for no second yes
					t.Errorf("%s got %q", a, out)
				}
				if out := s.all(`call: notes__make_note {"title":"a","text":"b"}`); strings.Contains(out, "quince") {
					t.Errorf("%s made a note: %q", a, out)
				}
				r.nowhereIn(engine, m.Values())
				t.Logf("✓ %s reads from the tool after one yes, and has nothing of the sign-in in its sandbox", a)
			}
			if offered[0] != offered[1] || offered[1] != offered[2] || offered[0] != "search_notes" {
				t.Errorf("the three see %q", offered)
			}
			for _, c := range m.Calls() {
				if c.Name != "search_notes" {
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
			for _, dir := range []string{r.data, filepath.Join(filepath.Dir(filepath.Dir(r.folder)), "app")} {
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

// addsTool is a person who adds the service in the window, signs in in the browser, and lets one
// model of each account read from it in this folder. It returns those models.
func (r *room) addsTool(m *made.Service) (models map[string]string) {
	t := r.t
	t.Helper()
	if code, why := r.inWindow("POST", "/app/tools", map[string]string{"address": m.Address(), "name": "Notes"}, nil); code != 200 {
		t.Fatal(code, why)
	}
	back, err := m.Agree(<-r.pages)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(back.String())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	var page struct {
		Tools []toolbox.View
		Me    string
		Names map[string]string
		Sign  *struct{ Is, Why string }
	}
	r.until("the sign-in is done", func() bool {
		if code, why := r.inWindow("GET", "/app/tools", nil, &page); code != 200 {
			t.Fatal(code, why)
		}
		return page.Sign != nil && page.Sign.Is != "waits"
	})
	if page.Sign.Is != "done" || len(page.Tools) != 1 || page.Names[r.folder] == "" {
		t.Fatalf("%+v", page)
	}

	models = map[string]string{}
	rules := toolbox.Rules{Seen: page.Tools[0].Seq, Knows: toolbox.Version, Name: "Notes", Computers: []string{page.Me}, Actions: map[string]toolbox.Choice{}, Folders: []string{page.Names[r.folder]}}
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
		return len(rules.Who) == 3
	})
	for _, a := range page.Tools[0].Actions {
		if rules.Actions[a.Sum] = toolbox.Off; a.Reads {
			rules.Actions[a.Sum] = toolbox.Once
		}
	}
	var now toolbox.View
	if code, why := r.inWindow("POST", "/app/tools/"+page.Tools[0].ID, rules, &now); code != 200 || now.State != toolbox.Works {
		t.Fatal(code, why)
	}
	return models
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
			for _, name := range []string{"search_notes", "make_note"} {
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
