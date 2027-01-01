//go:build !windows

package app

import (
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// supervisor starts a coordinator that stays at work.
func (n *network) supervisor(phone *http.Client, a *App, dir, account string) string {
	n.t.Helper()
	id := ""
	for _, d := range n.srv.Devices() {
		if d.Name == a.Config().Name {
			id = d.ID
		}
	}
	var made struct{ ID string }
	eventually(n.t, "the server knows the folder", func() bool {
		code, _ := n.do(phone, "POST", "/api/sessions", map[string]string{"computer": id, "folder": dir, "account": account, "model": "m", "place": wire.Direct, "role": wire.Coordinator, "text": "hello"}, &made)
		return code == 200
	})
	eventually(n.t, "at work", func() bool { return a.works.get(made.ID).Folder != "" && a.opt.Agent.Ready(made.ID, account, "", nil) })
	return made.ID
}

// asks counts the questions in a session until now.
func (n *network) asks(phone *http.Client, id string) (count int) {
	for _, ev := range n.events(phone, id) {
		if ev.Kind == wire.Ask {
			count++
		}
	}
	return count
}

// Where agents go on by themselves a lead asks nothing of its own. Else there is
// one question, with all the reasons in it.
func TestTheQuestionAboutALead(t *testing.T) {
	const box, direct = wire.Sandbox, wire.Direct
	type given struct {
		what    string
		got     wire.SupervisorAnswer
		want    []string
		refused bool
	}
	leads := wire.SupervisorAnswer{StartsLead: true}
	out, tells, all := wire.SupervisorAnswer{StartsLead: true, Leaves: true}, wire.SupervisorAnswer{StartsLead: true, Tells: true}, wire.SupervisorAnswer{StartsLead: true, Leaves: true, Tells: true}
	for _, set := range []struct {
		mode, place string
		push        string // on ask in the folder
		cases       []given
	}{
		{mode: wire.ModeAuto, place: box, cases: []given{
			{"a lead", leads, nil, false},
			{"a private session", tells, []string{"Sessions: " + whyPrivate}, false},
			{"all reasons", all, []string{"Sessions: " + whyPrivate}, false},
			{"out of the sandbox", out, []string{"Leave: " + whyLeave}, false},
			{"out of the sandbox once more", out, nil, false},
		}},
		{mode: wire.ModeAuto, place: direct, cases: []given{
			{"a lead", leads, nil, false},
			{"a private session", tells, []string{"Sessions: " + whyPrivate}, false},
		}},
		{mode: wire.ModeAuto, place: box, push: wire.Asks, cases: []given{
			{"a lead", leads, []string{"Sessions: rule"}, false},
			{"all reasons", all, []string{"Sessions: " + whyPrivate}, false},
			{"out of the sandbox", out, []string{"Sessions: rule"}, false},
		}},
		{mode: wire.ModeAsk, place: box, cases: []given{
			{"a lead", leads, []string{"Sessions: " + whyFirst}, false},
			{"out of the sandbox", out, []string{"Sessions: " + whyFirst}, false},
			{"all reasons", all, []string{"Sessions: " + whyPrivate}, false},
		}},
		{mode: wire.ModeSandbox, place: box, cases: []given{
			{"a lead", leads, []string{"Sessions: " + whyBoxed}, false},
			{"out of the sandbox", out, nil, true},
		}},
	} {
		n, phone, here, _, s, work := two(t, set.mode, set.place)
		if set.push != "" {
			let(t, here, wire.Change{Folder: work, Account: "c", What: wire.Push, To: set.push})
		}
		for _, x := range set.cases {
			t.Run(strings.Join([]string{set.mode, set.place, set.push, x.what}, ", "), func(t *testing.T) {
				before, c := n.asks(phone, s), make(chan result, 1)
				got := x.got
				got.Ask = "Start a lead in x\nand all about it"
				go func() { err := here.letGive(s, "manage", got); c <- result{"", err == nil} }()
				r, asked := n.told(phone, s, true, c)
				for i, a := range asked {
					asked[i] = strings.Replace(a, whyRule(work), "rule", 1)
				}
				if r.ok == x.refused || !slices.Equal(asked, x.want) || n.asks(phone, s)-before != len(x.want) {
					t.Errorf("%+v, it asked %q in %d questions, not %q", r, asked, n.asks(phone, s)-before, x.want)
				}
			})
		}
		if set.mode != wire.ModeAuto || set.push != "" {
			continue
		}
		// What went on by itself stands in the conversation, and is true there.
		eventually(t, "it is written down", func() bool {
			evs := n.events(phone, s)
			i := slices.IndexFunc(evs, func(ev wire.Event) bool {
				return ev.Tool == wire.Self && strings.HasSuffix(ev.Text, "start a lead") && strings.Contains(ev.Detail, "all about it")
			})
			if i < 0 {
				return false
			}
			j := slices.IndexFunc(evs, func(ev wire.Event) bool { return ev.Kind == wire.Result && ev.ID == evs[i].ID })
			return j >= 0 && strings.Contains(evs[j].Text, "go on by themselves") && !strings.Contains(evs[j].Text, "leave the sandbox")
		})
	}
}

// A no to leaving the sandbox counts here too.
func TestALeadAfterANo(t *testing.T) {
	n, phone, here, _, s, _ := two(t, wire.ModeAuto, wire.Sandbox)
	give := func(got wire.SupervisorAnswer) (result, []string) {
		c := make(chan result, 1)
		go func() { err := here.letGive(s, "manage", got); c <- result{"", err == nil} }()
		return n.told(phone, s, false, c)
	}
	if r, asked := give(wire.SupervisorAnswer{Ask: "x", StartsLead: true, Leaves: true}); r.ok || len(asked) != 1 {
		t.Errorf("%+v %q", r, asked)
	}
	before := n.asks(phone, s)
	if r, _ := give(wire.SupervisorAnswer{Ask: "x", StartsLead: true, Leaves: true, Tells: true}); r.ok || n.asks(phone, s) != before {
		t.Errorf("it asks again: %+v", r)
	}
}

// The whole way, with the tool of a coordinator and a real server.
func TestStartALead(t *testing.T) {
	n, phone := newNetwork(t)
	a := n.computer("pc")
	work := folder(t, filepath.Dir(a.opt.Dir), "work")
	linkDirect(t, a, work)
	if err := a.SetMode(wire.ModeAsk, seen(a, wire.ModeAsk)); err != nil {
		t.Fatal(err)
	}
	// The agent of the test does not say which models there are.
	know := func() {
		a.mu.Lock()
		a.usage["c"] = wire.Account{ID: "c", SignedIn: true, Models: []wire.Model{{ID: "m"}}}
		a.mu.Unlock()
		a.tellAccounts(t.Context())
	}
	know()
	boss := n.supervisor(phone, a, work, "c")
	eventually(t, "the server knows the model", func() bool {
		know()
		return strings.Contains(get(t, use(a, boss, "show_sessions", map[string]any{})).text, "  - m")
	})
	in := map[string]any{"task": "the whole hall", "title": "The hall", "role": "lead", "place": wire.Direct}
	has := func() (leads, others int) {
		text := get(t, use(a, boss, "show_sessions", map[string]any{})).text
		_, text, _ = strings.Cut(text, "\nSessions")
		return strings.Count(text, "started by you, lead"), strings.Count(text, "started by you") - strings.Count(text, "started by you, lead")
	}
	if r, asked := n.told(phone, boss, false, use(a, boss, "start_session", in)); r.ok || !slices.Equal(asked, []string{"Sessions: " + whyFirst}) {
		t.Errorf("a no: %+v %q", r, asked)
	}
	for _, role := range []string{"coordinator", "Lead", "x"} {
		bad := map[string]any{"task": "x", "title": "x", "role": role}
		if r := get(t, use(a, boss, "start_session", bad)); r.ok || !strings.Contains(r.text, "Nothing started") {
			t.Errorf("the role %s: %+v", role, r)
		}
	}
	if m, o := has(); m+o != 0 {
		t.Fatalf("%d leads and %d others after a no", m, o)
	}
	if r, _ := n.told(phone, boss, true, use(a, boss, "start_session", in)); !r.ok || !strings.HasPrefix(r.text, "Started as ") {
		t.Fatalf("a yes: %+v", r)
	}
	ev := n.ask(phone, boss, 2)
	for _, x := range []string{"Start a lead in " + work, "with Seat m", "directly on the computer", "list of tasks", "The message:\nthe whole hall"} {
		if !strings.Contains(ev.Detail, x) {
			t.Errorf("the question is without %q: %s", x, ev.Detail)
		}
	}
	if m, o := has(); m != 1 || o != 0 {
		t.Errorf("%d leads and %d others", m, o)
	}
	// Far is on already then, as with goOn of the desk: the app links anew when that
	// changes, and before it does the old link still answers, so nobody can wait for it.
	a.keep(func(c *Config) { c.Far = true })
	if err := a.SetMode(wire.ModeAuto, nil); err != nil {
		t.Fatal(err)
	}
	before := n.asks(phone, boss)
	if r, _ := n.told(phone, boss, false, use(a, boss, "start_session", in)); !r.ok || n.asks(phone, boss) != before {
		t.Errorf("by itself: %+v, with %d questions", r, n.asks(phone, boss)-before)
	}
}

// The role was called manager before, and a long conversation can still say so. Both words
// ask the same of the server, in the word of before, and any other one starts nothing.
func TestBothWordsStartALead(t *testing.T) {
	a, _ := newApp(t)
	var asked []string
	a.keep(func(c *Config) { c.Server = "server" })
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		asked = append(asked, string(b))
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"text":"Started as x."}`)), Request: r}, nil
	})
	for _, role := range []string{"lead", "manager"} {
		if text, ok := a.supervise("s", "start_session", json.RawMessage(`{"task":"x","title":"y","role":"`+role+`"}`)); !ok || text != "Started as x." {
			t.Errorf("%s: %v %q", role, ok, text)
		}
	}
	if len(asked) != 2 || asked[0] != asked[1] || !strings.Contains(asked[0], `"do":"manage"`) {
		t.Fatalf("it asked %q", asked)
	}
	for _, role := range []string{"Lead", "leader", "coordinator", "supervisor", "x"} {
		if text, ok := a.supervise("s", "start_session", json.RawMessage(`{"task":"x","title":"y","role":"`+role+`"}`)); ok || text != "role can only be lead; leave it out for an ordinary session. Nothing started." || len(asked) != 2 {
			t.Errorf("%s: %v %q, it asked %q", role, ok, text, asked)
		}
	}
}

// An older server does not know a lead. It never starts another session for it.
func TestAnOlderServerStartsNoLead(t *testing.T) {
	a, _ := newApp(t)
	var asked []string
	a.keep(func(c *Config) { c.Server = "server" })
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		var q wire.SupervisorAsk
		json.NewDecoder(r.Body).Decode(&q)
		asked = append(asked, q.Do)
		return &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader("there is no such session under this one\n")), Request: r}, nil
	})
	text, ok := a.supervise("s", "start_session", json.RawMessage(`{"task":"x","title":"x","role":"lead"}`))
	if ok || !strings.Contains(text, "server is older") || !slices.Equal(asked, []string{"manage"}) {
		t.Errorf("%v %q, it asked %q", ok, text, asked)
	}
}

// What a model asks of the archived sessions, and what an older server makes of it.
// That one never passes off its ordinary list as the archived one.
func TestAskingForArchivedSessions(t *testing.T) {
	a, _ := newApp(t)
	var asked wire.SupervisorAsk
	code, says := http.StatusOK, ""
	a.keep(func(c *Config) { c.Server = "server" })
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		asked = wire.SupervisorAsk{}
		json.NewDecoder(r.Body).Decode(&asked)
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(says)), Request: r}, nil
	})
	for in, want := range map[string]wire.SupervisorAsk{
		`{}`:                                 {Do: "look"},
		`{"archived":false,"search":" "}`:    {Do: "look"},
		`{"archived":true}`:                  {Do: "archived"},
		`{"search":"cart"}`:                  {Do: "archived", Text: "cart"},
		`{"archived":false,"search":"cart"}`: {Do: "archived", Text: "cart"},
		`{"archived":true,"search":"cart","text":"x"}`: {Do: "archived", Text: "cart"},
	} {
		want.Session = "s"
		code, says = http.StatusOK, `{"text":"the list"}`
		if text, ok := a.supervise("s", "show_sessions", json.RawMessage(in)); !ok || text != "the list" || !reflect.DeepEqual(asked, want) {
			t.Errorf("%s: %v %q, it asked %+v", in, ok, text, asked)
		}
		if want.Do != "archived" {
			continue
		}
		code, says = http.StatusBadRequest, "there is no such session under this one\n"
		if text, ok := a.supervise("s", "show_sessions", json.RawMessage(in)); ok || !strings.HasPrefix(text, "The server is older than Workmate on this computer and cannot show archived sessions yet.") {
			t.Errorf("%s at an older server: %v %q", in, ok, text)
		}
	}
	// The word is only of this tool, so it gets into no task.
	code, says = http.StatusOK, `{"text":"Started as x."}`
	if a.supervise("s", "start_session", json.RawMessage(`{"task":"x","title":"x","search":"cart","archived":true}`)); asked.Do != "start" || asked.Text != "x" {
		t.Errorf("a new session: %+v", asked)
	}
	for _, role := range []string{wire.Coordinator, wire.Lead} {
		i := slices.IndexFunc(roleTools(role), func(x agent.Tool) bool { return x.Name == "show_sessions" })
		x := roleTools(role)[i]
		fields := x.Input["properties"].(map[string]any)
		if fields["archived"] == nil || fields["search"] == nil || !strings.Contains(x.Description, "Archived sessions are not in that list") {
			t.Errorf("a %s does not hear of it: %+v", role, x)
		}
	}
}

// A supervisor names a place only for the user, never by its own idea.
func TestTheToolDoesNotInviteAPlace(t *testing.T) {
	for _, role := range []string{wire.Coordinator, wire.Lead} {
		for _, x := range roleTools(role) {
			if x.Name != "start_session" {
				continue
			}
			p := x.Input["properties"].(map[string]any)["place"].(map[string]any)
			says := p["description"].(string)
			if !strings.Contains(says, "Leave it out unless the user asked for a place") || strings.Contains(says, "If the task needs") || p["enum"].([]string)[0] != wire.Direct {
				t.Errorf("%s of a %s: %v", x.Name, role, p)
			}
		}
	}
}

// Workmate chooses the account, so no tool has it. What a model names anyway goes
// to the server, which says in its answer that it chose itself.
func TestNoToolHasAnAccount(t *testing.T) {
	for _, role := range []string{wire.Coordinator, wire.Lead} {
		for _, x := range roleTools(role) {
			fields := x.Input["properties"].(map[string]any)
			if _, ok := fields["account"]; ok {
				t.Errorf("%s of a %s has one", x.Name, role)
			}
			if x.Name == "start_session" && !strings.Contains(x.Description, "Workmate chooses the account") {
				t.Errorf("it does not say who chooses: %s", x.Description)
			}
		}
	}
	a, _ := newApp(t)
	var asked []wire.SupervisorAsk
	answer, code := `{"text":"Started as x. Workmate chose the account."}`, http.StatusOK
	a.keep(func(c *Config) { c.Server = "server" })
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		var q wire.SupervisorAsk
		json.NewDecoder(r.Body).Decode(&q)
		asked = append(asked, q)
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(answer)), Request: r}, nil
	})
	in := json.RawMessage(`{"task":"x","title":"x","account":"Seat 2","model":"m"}`)
	if text, ok := a.supervise("s", "start_session", in); !ok || !strings.HasSuffix(text, "Workmate chose the account.") || len(asked) != 1 || asked[0].Account != "Seat 2" {
		t.Errorf("%v %q, it asked %+v", ok, text, asked)
	}
	// An older server only starts sessions with the account of this one.
	answer, code = "Seat does not have this model; show_sessions gives the names\n", http.StatusBadRequest
	if text, ok := a.supervise("s", "start_session", json.RawMessage(`{"task":"x","title":"x","model":"m"}`)); ok || !strings.Contains(text, "server is older") {
		t.Errorf("%v %q", ok, text)
	}
}

// The tool of a lead has the lines of its state, and no other session has them.
func TestLeadHasTheLinesOfItsState(t *testing.T) {
	has := func(role string) bool {
		for _, x := range roleTools(role) {
			if x.Name == "keep_tasks" {
				_, is := x.Input["properties"].(map[string]any)["lines"]
				return is
			}
		}
		return false
	}
	if !has(wire.Lead) || has("") || has(wire.Coordinator) {
		t.Errorf("lead %v, ordinary %v, coordinator %v", has(wire.Lead), has(""), has(wire.Coordinator))
	}
	if !strings.Contains(leadNote, "as lines") || strings.Contains(listing().Description, "state") {
		t.Error("the texts do not say who keeps lines")
	}
}

func TestLeadGivesItsLinesWithTheList(t *testing.T) {
	a, _ := newApp(t)
	a.keep(func(c *Config) { c.Server = "server" })
	var asked wire.SupervisorAsk
	code, says := http.StatusOK, ""
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		asked = wire.SupervisorAsk{}
		json.NewDecoder(r.Body).Decode(&asked)
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(says)), Request: r}, nil
	})
	const lines = `{"tasks":[{"text":"one","state":"busy"}],"lines":[{"part":"decided","text":"blue","why":"it fits","replaces":"k1"}]}`
	for _, x := range []struct {
		what, in string
		code     int
		says     string
		want     string
		ok       bool
	}{
		{"kept", lines, 200, `{"text":"Kept. The new lines are k2.","lines":true}`, "Kept. The new lines are k2.", true},
		{"an older server", lines, 200, `{"text":"Kept."}`, "The list is kept, but the lines are not", true},
		{"an older server, and only a list", `{"tasks":[]}`, 200, `{"text":"Kept."}`, "Kept.", true},
		{"not stored", lines, 400, "this is not kept yet, because x\n", "this is not kept yet, because x", false},
	} {
		code, says = x.code, x.says
		text, ok := a.supervise("s", "keep_tasks", json.RawMessage(x.in))
		if ok != x.ok || !strings.HasPrefix(text, x.want) {
			t.Errorf("%s: %v %q", x.what, ok, text)
		}
		if want := strings.Count(x.in, "blue"); len(asked.Lines) != want || want > 0 && asked.Lines[0] != (wire.Line{Part: wire.LineDecided, Text: "blue", Why: "it fits", Replaces: "k1"}) {
			t.Errorf("%s: the server hears %+v", x.what, asked.Lines)
		}
	}
}
