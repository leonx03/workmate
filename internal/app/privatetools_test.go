package app

import (
	"bufio"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/toolbox"
	outside "github.com/leonx03/workmate/internal/toolbox/made"
	"github.com/leonx03/workmate/internal/wire"
)

// callsTools is the made-up agent that asks which tools it has, and then calls each of these, the way
// Claude Code does. What Workmate answers goes to a file.
func callsTools(in *bufio.Scanner, file, names string) {
	names, _, _ = strings.Cut(names, "\n")
	ask := func(id, method, params string) {
		fmt.Printf(`{"type":"control_request","request_id":%q,"request":{"subtype":"mcp_message","server_name":"workmate","message":{"jsonrpc":"2.0","id":1,"method":%q,"params":%s}}}`+"\n", id, method, params)
	}
	waits := map[string]bool{"list": true}
	ask("list", "tools/list", "{}")
	for _, name := range strings.Fields(names) {
		waits[name] = true
		ask(name, "tools/call", fmt.Sprintf(`{"name":%q,"arguments":{"words":"tea","title":"tea","text":"tea","service":"Notes","why":"tea","task":"tea","tools":["Notes"]}}`, name))
	}
	got := map[string]json.RawMessage{}
	for len(waits) > 0 && in.Scan() {
		var m struct {
			Response struct {
				ID       string `json:"request_id"`
				Response struct {
					MCP struct{ Result json.RawMessage } `json:"mcp_response"`
				}
			}
		}
		if json.Unmarshal(in.Bytes(), &m) == nil && waits[m.Response.ID] {
			delete(waits, m.Response.ID)
			got[m.Response.ID] = m.Response.Response.MCP.Result
		}
	}
	b, _ := json.Marshal(got)
	os.WriteFile(file+".new", b, 0o600)
	os.Rename(file+".new", file+".outside")
}

// heardTools is what the agent in a sandbox got when it did that: the names that it has, and each answer.
func (x *tooled) heardTools(file string) (has []string, said map[string]agent.Reply) {
	x.t.Helper()
	var got map[string]struct {
		Tools   []struct{ Name string }
		Error   bool `json:"isError"`
		Content []struct{ Text string }
	}
	eventually(x.t, "its agent called its tools", func() bool {
		b, err := os.ReadFile(file + ".outside")
		return err == nil && json.Unmarshal(b, &got) == nil && os.Remove(file+".outside") == nil
	})
	for _, y := range got["list"].Tools {
		has = append(has, y.Name)
	}
	delete(got, "list")
	said = map[string]agent.Reply{}
	for name, y := range got {
		said[name] = agent.Reply{OK: !y.Error, Text: y.Content[0].Text}
	}
	return has, said
}

// startsAgain is a new start of the app on all that it kept. Unlike boot it leaves the accounts
// alone: a private thread ends with the account of its model.
func (x *tooled) startsAgain() {
	x.t.Helper()
	x.stopApp()
	opt := x.app.opt
	opt.Agent, opt.Sandbox = &agent.Host{Claude: opt.Agent.Claude, Env: opt.Agent.Env}, &box.Engine{}
	a, err := Open(opt)
	ok(x.t, err)
	stopsItself(x.t, a)
	opened(a)
	hasModels(a, local)
	x.t.Cleanup(func() { // once it stopped, as newTooled does for the first one
		eventually(x.t, "the last call of the made-up Docker", func() bool {
			s := a.sandboxState()
			b, _ := os.ReadFile(filepath.Join(x.here, "calls"))
			return s["busy"] == false && len(a.boxNames()) == 0 && (s["ready"] == false || strings.Count(string(b), "docker builder prune") >= 4)
		})
	})
	x.app = a
	x.stopApp = x.run(a)
}

// A private thread of each kind tries to get a tool of outside, while all that a person can switch on
// for one is on: for its computer, its folder, its account and model, each action without a question, and
// even by its own ID. An ordinary session beside it with the same model has the tool.
func TestNoPrivateThreadGetsAnOutsideTool(t *testing.T) {
	wire.OpenPrivates(t)
	home := newFolder(t, "home")
	var came *atomic.Int32 // what the server of the model was asked
	x := newTooled(t, func(a *App) {
		ok(t, a.keep(func(c *Config) {
			c.Accounts = append(c.Accounts, agent.Account{ID: "o", Name: "Home", Kind: wire.Own, Dir: folder(t, home, "own"), Key: madeUpKey})
		}))
		came, _ = withLocal(t, a, home)
		mustTick(t, a, local, false)
	})
	file := filepath.Join(home, "hears")
	ok(t, os.WriteFile(filepath.Join(x.here, "agent"), []byte(file), 0o600))
	ok(t, x.app.Change("me", true, false, wire.Change{Folder: x.work, Account: "o", What: wire.Who, To: wire.Yes}))

	v, r := x.adds("Notes")
	r.Seen = v.Seq
	r.Who = append(r.Who, toolbox.Who{Kind: wire.Own, Name: "Home", Models: []string{local}})
	for sum := range r.Actions {
		r.Actions[sum] = toolbox.Itself
	}
	x.window("POST", "/api/tools/"+v.ID, r, &v)
	x.yes(v, r)
	_, err := x.app.allTools(t.Context(), true)
	ok(t, err)
	pc := x.app.ownID()

	begins := func(account, model, role, text string) (id string) {
		t.Helper()
		var made struct{ ID string }
		eventually(t, "a session begins", func() bool {
			code, _ := x.do(x.phone, "POST", "/api/sessions", map[string]string{"computer": pc, "folder": x.work, "account": account, "model": model, "role": role, "place": wire.Sandbox, "text": text}, &made)
			return code == http.StatusOK
		})
		return made.ID
	}
	// The tool is there for an ordinary session on the same model, so what follows is no broken test.
	x.id = begins("o", local, "", "calls: "+seeks)
	if has, said := x.heardTools(file); !slices.Contains(has, seeks) || !slices.Contains(has, askTool.Name) || !said[seeks].OK {
		t.Fatalf("an ordinary session has %q and hears %+v", has, said)
	}
	x.calls(1)

	const tries = "calls: " + seeks + " notes__make_note " + "ask_for_tool start_session show_setup"
	refused := func(when string, want ...string) {
		t.Helper()
		has, said := x.heardTools(file)
		if !slices.Equal(has, want) {
			t.Errorf("%s: its agent has %q, and not only %q", when, has, want)
		}
		if len(said) != len(strings.Fields(tries))-1 {
			t.Errorf("%s: it heard %d answers", when, len(said))
		}
		for name, y := range said {
			if y.OK || y.Text != noTool(name) {
				t.Errorf("%s: %s gives %+v", when, name, y)
			}
		}
		x.calls(1)
	}

	// One that reads, for a coordinator that has the tool itself and wants it to go along.
	boss := begins("c", "big", wire.Coordinator, "think")
	eventually(t, "the coordinator has the tool, and works", func() bool {
		l, _ := x.app.toolLists.get(boss)
		b, _ := os.ReadFile(file)
		return len(l.offers) > 0 && strings.Contains(string(b), `"think"`) // before that it waits for memory, and then no private thread begins
	})
	ask, _ := json.Marshal(map[string]any{"do": "ask", "task": tries, "tools": []string{"Notes"}, "questions": []map[string]any{{"name": "kind", "choices": []string{"invoice", "letter"}}}})
	if y := x.hears(x.useIn(boss, privateTool.Name, string(ask))); !y.OK {
		t.Fatalf("%+v", y)
	}
	var seen struct {
		Asks []struct {
			ID, Task string
			Form     json.RawMessage
		}
		Words map[string]string
	}
	eventually(t, "a person sees the ask", func() bool {
		x.do(x.phone, "GET", "/api/privates", nil, &seen)
		return len(seen.Asks) == 1 && seen.Words[pc] != ""
	})
	var made struct{ Threads []string }
	if code, why := x.do(x.phone, "POST", "/api/privates", map[string]any{"do": "start", "once": store.NewID(), "ask": seen.Asks[0].ID, "computer": pc, "account": "o", "model": local, "task": seen.Asks[0].Task, "form": seen.Asks[0].Form, "word": seen.Words[pc]}, &made); code != http.StatusOK || len(made.Threads) != 1 {
		t.Fatal(code, why)
	}
	refused("one that reads", wire.AnswerTool)
	id := made.Threads[0]
	reads, _ := store.ReadPrivateID(id)

	// One that chooses a key, which a release has too.
	key, err := x.srv.NewPrivate(store.PrivateAbout{Title: "t", Computer: pc, Account: "o", Model: local, Key: "a-key-change"})
	ok(t, err)
	chooses, err := x.app.StartPrivate(t.Context(), PrivateStart{ID: key.ID, Account: "o", Model: local, Key: true, Tools: keyHelpTools,
		Call: func(tool string, in json.RawMessage) agent.Reply { return x.app.helpCall("a-key-change", tool, in) }})
	ok(t, err)
	names := []string{}
	for _, y := range keyHelpTools {
		names = append(names, y.Name)
	}
	ok(t, chooses.Say(t.Context(), tries))
	refused("one that chooses a key", names...)

	// A yes by the ID of the thread itself: a person in the window and on a phone, and the server.
	says := func(when string) {
		t.Helper()
		ok(t, os.RemoveAll(file+".outside"))
		eventually(t, "it takes a message", func() bool {
			code, _ := x.do(x.phone, "POST", "/api/privates", map[string]string{"do": "say", "once": store.NewID(), "thread": id, "text": tries}, nil)
			return code == http.StatusOK
		})
		refused(when, wire.AnswerTool)
	}
	tried := func(when string) {
		t.Helper()
		for _, s := range []string{id, key.ID.String()} {
			if code, err := x.app.switchTool(t.Context(), toolInSession{Session: s, Tool: v.ID, On: true, Seen: v.Seq}, nil); err == nil {
				t.Errorf("%s: the window turns it on: %d", when, code)
			}
			if code, err := x.app.switchTool(t.Context(), toolInSession{Session: s, Tool: v.ID, On: true, Seen: v.Seq}, &byPhone{"x", "phone"}); err == nil {
				t.Errorf("%s: a phone turns it on: %d", when, code)
			}
			if code, err := x.app.answerCard(t.Context(), cardAnswer{Session: s, ID: "x", How: cardJust}, nil); err == nil {
				t.Errorf("%s: a card counts: %d", when, code)
			}
			if code, why := x.do(x.phone, "POST", "/api/tools/"+v.ID+"/session", map[string]any{"session": s, "on": true, "seen": v.Seq}, nil); code != http.StatusNotFound {
				t.Errorf("%s: the server turns it on for a phone: %d %s", when, code, why)
			}
			x.app.do(t.Context(), wire.Command{Type: wire.UseTool, ID: "x", Session: s, Tool: &wire.ToolWord{Do: wire.ToolOn, Tool: v.ID, Seen: v.Seq}})
		}
		if f := x.app.yesHere.of(x.app.toolLink()); when == "as it is" && len(f.Sessions) > 0 {
			t.Errorf("%s: it is written down for %q", when, slices.Collect(maps.Keys(f.Sessions)))
		}
	}
	tried("as it is")

	// Now this computer has a yes for just these threads, and knows them as if they were sessions in the
	// folder. No way of a person leads there. Then the walls for private threads are all that is left.
	offer, _, is := x.app.offer(t.Context(), x.id, x.app.works.get(x.id), seeks)
	if !is {
		t.Fatal("an ordinary session has no offer")
	}
	half := x.app.yesHere.of(x.app.toolLink()).Tools[v.ID]
	asSessions := func() {
		for _, s := range []string{id, key.ID.String()} {
			as := x.app.works.get(x.id)
			x.app.works.change(s, func(w *work) { *w = as; w.id = s })
			ok(t, x.app.yesHere.change(x.app.toolLink(), func(f *toolFile) bool {
				if f.Sessions == nil {
					f.Sessions = map[string]map[string]toolbox.Only{}
				}
				f.Sessions[s] = map[string]toolbox.Only{v.ID: {At: half.At, Round: half.Round, For: toolbox.Whom{Kind: wire.Own, Account: "Home", Model: local, Folder: "work", Sandbox: true}, Uses: r.Actions}}
				return true
			}))
			if x.app.mayHere(x.app.works.get(s), offer) == toolbox.Off {
				t.Fatal("the yes of this computer does not count, so this tests too little")
			}
		}
	}
	asSessions()
	// byID is a call by the ID of a thread. The app refuses it for one that is open, and for one that is
	// not the server does.
	byID := func(when string) {
		t.Helper()
		for _, s := range []string{id, key.ID.String()} {
			if got := x.app.toolsFor(t.Context(), s, x.app.works.get(s), 0); len(got) > 0 {
				t.Errorf("%s: it gets %d tools", when, len(got))
			}
			for name, in := range map[string]string{seeks: `{"words":"tea"}`, askTool.Name: `{"service":"Notes"}`} {
				x.app.toolLists.put(s, toolList{offers: []toolbox.Offer{offer}})
				if y := x.hears(x.useIn(s, name, in)); y.OK || x.app.threads.has(s) && y.Text != noTool(name) {
					t.Errorf("%s: %s by its ID: %+v", when, name, y)
				}
			}
			if _, code := x.app.sendTool(t.Context(), "Notes", wire.ToolCall{Session: s, Tool: offer.Tool, Action: offer.Action.Name, Sum: offer.Action.Sum, Use: string(offer.Use), Round: offer.Round, Input: []byte(`{"words":"tea"}`)}); code != http.StatusForbidden {
				t.Errorf("%s: the server takes its call: %d", when, code)
			}
			x.app.toolLists.drop(s)
		}
		x.calls(1)
	}
	all := func(when string) {
		t.Helper()
		byID(when)
		tried(when)
		says(when)
	}
	all("with a yes of its own")
	ok(t, chooses.Say(t.Context(), tries))
	refused("one that chooses a key, with a yes of its own", names...)

	// Its gate lets no question through that brings a service along, and nothing to that site.
	before := x.made.Came(outside.Host)
	for when, y := range map[string]*PrivateThread{"one that reads": x.app.threads.get(id), "one that chooses a key": chooses} {
		if y == nil {
			t.Fatalf("%s is not open", when)
		}
		asked := came.Load()
		gateWithoutTools(t, when, y)
		if n := came.Load() - asked; n != 1 { // the one that is good
			t.Errorf("%s: its model got %d questions", when, n)
		}
	}
	if x.made.Came(outside.Host) != before {
		t.Error("the service got something")
	}

	// The thread goes on after a start of the app. All of the yes above is still there.
	// One that is at work at that moment would be over, and the server asks a few times for its answer.
	eventually(t, "it rests, and nobody asks it for its answer any more", func() bool {
		var now struct {
			Busy bool
			Ask  struct{ Done bool }
		}
		x.do(x.phone, "GET", "/api/privates?thread="+id, nil, &now)
		return now.Ask.Done && !now.Busy && x.app.ends.book.Is(reads) == privateRests
	})
	x.startsAgain()
	eventually(t, "the app knows its server", func() bool { return x.app.toolRules.Load() > 0 && x.app.orders.knows.Load() })
	x.id = begins("o", local, "", "calls: show_setup")
	x.heardTools(file)
	asSessions()
	if x.app.threads.has(id) {
		t.Error("it is open before anybody said something")
	}
	byID("at rest after a start")
	says("after a start")
	all("open after a start")
}

// gateWithoutTools asks the gate of a thread for a service, for the server of Workmate, and for a model
// that brings a service along, as its agent and as a command.
func gateWithoutTools(t *testing.T, when string, x *PrivateThread) {
	t.Helper()
	g := x.gate()
	g.Secret = "a-made-up-secret"
	s := httptest.NewServer(g)
	defer s.Close()
	model := "http://" + box.OwnHost + x.path + "/v1/messages"
	question := func(more string) string { return `{"model":"` + local + `","messages":[]` + more + `}` }
	for _, agent := range []bool{true, false} {
		by, _ := url.Parse(s.URL)
		if agent {
			by.User = url.UserPassword("agent", g.Secret)
		}
		via := &http.Transport{Proxy: http.ProxyURL(by)}
		if agent { // the same question without that goes through, so this is the right place to ask
			r, err := http.NewRequest("POST", model, strings.NewReader(question("")))
			ok(t, err)
			resp, err := via.RoundTrip(r)
			ok(t, err)
			if resp.Body.Close(); resp.StatusCode != http.StatusOK {
				t.Errorf("%s: a question for its model: %d", when, resp.StatusCode)
			}
		}
		for _, q := range [][3]string{
			{"POST", model, question(`,"mcp_servers":[{"type":"url","name":"Notes","url":"https://` + outside.Host + `/mcp"}]`)},
			{"GET", "http://" + box.OwnHost + "/api/app/tools?session=" + x.id, ""},
			{"POST", "http://" + box.OwnHost + "/api/app/tools/calls", `{"session":"` + x.id + `"}`},
			{"POST", "http://workmate/api/app/tools/calls", `{"session":"` + x.id + `"}`},
			{"POST", "http://" + outside.Host + "/mcp", "{}"},
			{"POST", "https://" + outside.Host + "/mcp", "{}"},
		} {
			r, err := http.NewRequest(q[0], q[1], strings.NewReader(q[2]))
			ok(t, err)
			resp, err := via.RoundTrip(r)
			if err != nil { // the proxy refused to connect
				continue
			}
			if resp.Body.Close(); resp.StatusCode < 400 {
				t.Errorf("%s: %s %s, its agent %v: %d", when, q[0], q[1], agent, resp.StatusCode)
			}
		}
		via.CloseIdleConnections()
	}
}
