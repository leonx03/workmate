package server

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// leadNet has a computer with a folder, one in it for everyone, one in it for
// the second account only, and one next to it.
func leadNet(t *testing.T) (n *net, pc string) {
	n = newNet(t)
	pc = n.join("pc", "key")
	n.join("phone", "")
	all := wire.Rule{Write: wire.Yes, Run: wire.Yes, Net: wire.Asks, Push: wire.Asks}
	who := func(ids ...string) map[string]wire.Rule {
		m := map[string]wire.Rule{"c": {Use: wire.No}, "d": {Use: wire.No}, "o": {Use: wire.No}}
		for _, id := range ids {
			m[id] = all
		}
		return m
	}
	models := []wire.Model{{ID: "big", Efforts: []string{"low", "high"}}, {ID: "small"}}
	n.connect("pc", "key", wire.Hello{Live: []string{}, Looks: true, Addrs: []string{"addr-of-browser"},
		Folders: []string{"/w", "/w/a", "/w/secret", "/other"},
		Accounts: []wire.Account{{ID: "c", Name: "Seat", Kind: wire.Claude, SignedIn: true, Models: models}, {ID: "d", Name: "Second", Kind: wire.Claude, SignedIn: true, Models: models},
			{ID: "o", Name: "Home", Kind: wire.Own, SignedIn: true, Models: []wire.Model{{ID: "qwen"}}}},
		Rights: []wire.Folder{{Path: "/w", Sandbox: true, Direct: true, Who: who("c", "o")}, {Path: "/w/a", Sandbox: true, Direct: true, Who: who("c", "d", "o")},
			{Path: "/w/secret", Sandbox: true, Who: who("d")}, {Path: "/other", Sandbox: true, Who: who("c")}}})
	return n, pc
}

func (n *net) begin(pc, folder, account, model, role string) string {
	n.t.Helper()
	resp := n.request(n.t.Context(), "phone", "", "POST", "/api/sessions", map[string]string{"computer": pc, "folder": folder, "account": account, "model": model, "role": role, "text": "begin in " + folder})
	defer resp.Body.Close()
	var r struct{ ID string }
	if b, _ := io.ReadAll(resp.Body); resp.StatusCode != 200 || json.Unmarshal(b, &r) != nil {
		n.t.Fatalf("%s %s", resp.Status, b)
	}
	return r.ID
}

func (n *net) ask(q wire.Lead) (wire.Led, string) {
	n.t.Helper()
	resp := n.request(n.t.Context(), "pc", "key", "POST", "/api/app/lead", q)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return wire.Led{}, strings.TrimSpace(string(b))
	}
	var r wire.Led
	json.Unmarshal(b, &r)
	return r, ""
}

var sent int64

// happen is what the app tells of a session.
func (n *net) happen(id string, evs ...wire.Event) {
	n.t.Helper()
	list := []wire.Posted{}
	for _, ev := range evs {
		sent++
		ev.Src, ev.N = "run", sent
		list = append(list, wire.Posted{Session: id, Event: ev})
	}
	if got := n.do("pc", "key", "POST", "/api/app/events", list); got != 204 {
		n.t.Fatal(got)
	}
}

func (n *net) session(id string) wire.Session {
	n.t.Helper()
	x, err := n.srv.store.Session(id)
	if err != nil {
		n.t.Fatal(err)
	}
	return x
}

func (n *net) finish(id, said string) {
	n.t.Helper()
	for _, p := range n.srv.store.Pending(id) {
		n.happen(id, wire.Event{Kind: wire.Got, ID: p.Kind + ":" + p.ID})
	}
	n.happen(id, wire.Event{Kind: wire.Text, Text: said}, wire.Event{Kind: wire.Done})
}

func (n *net) last(id string) wire.Event {
	n.t.Helper()
	evs, err := n.srv.store.Events(id, 0, 0, 1)
	if err != nil || len(evs) != 1 {
		n.t.Fatal(evs, err)
	}
	return evs[0]
}

func TestALeadStaysInItsFolder(t *testing.T) {
	n, pc := leadNet(t)
	plain := n.begin(pc, "/w", "c", "big", "")
	if _, err := n.ask(wire.Lead{Session: plain, Do: "look"}); err == "" {
		t.Error("an ordinary session leads others")
	}
	secret := n.begin(pc, "/w/secret", "d", "big", "")
	beside := n.begin(pc, "/other", "c", "big", "")
	below := n.begin(pc, "/w/a", "d", "small", "")
	boss := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	look, err := n.ask(wire.Lead{Session: boss, Do: "look"})
	if err != "" || !strings.Contains(look.Text, below) || !strings.Contains(look.Text, plain) {
		t.Errorf("%s %s", look.Text, err)
	}
	for _, s := range []string{secret, beside, "/w/secret", "/other"} {
		if strings.Contains(look.Text, s) {
			t.Errorf("it sees %s:\n%s", s, look.Text)
		}
	}
	for _, id := range []string{secret, beside, boss} {
		for _, do := range []string{"read", "send", "stop", "archive"} {
			if _, err := n.ask(wire.Lead{Session: boss, Do: do, To: id, Text: "x"}); err == "" {
				t.Errorf("it reaches %s with %s", id, do)
			}
		}
	}
	for _, f := range []string{"/w/secret", "/w/secret/deep", "/other", "/", "/w/a/../../other"} {
		if got, err := n.ask(wire.Lead{Session: boss, Do: "folders", Folder: f}); err == "" {
			t.Errorf("it looks in %s: %+v", f, got)
		}
	}
	if got, err := n.ask(wire.Lead{Session: boss, Do: "folders", Folder: "/w/new/deep"}); err != "" || got.Folder != "/w/new/deep" {
		t.Errorf("%+v %s", got, err)
	}
	for what, q := range map[string]wire.Lead{
		"in a folder that follows a closed one": {Folder: "/w/secret/deep"},
		"next to it":                            {Folder: "/other"},
		"where its account may not":             {Folder: "/w/secret", Account: "Second", Model: "big"},
		"up and down again":                     {Folder: "/w/../other"},
		"an account that may not there":         {Account: "Second", Model: "big"},
		"a made-up account":                     {Account: "Nobody", Model: "big"},
		"a made-up model":                       {Model: "huge"},
		"a made-up effort":                      {Model: "big", Effort: "max"},
		"a made-up skill":                       {Skill: "nothing"},
		"a made-up place":                       {Place: "elsewhere"},
	} {
		q.Session, q.Do, q.Text = boss, "start", "x"
		if got, err := n.ask(q); err == "" {
			t.Errorf("%s: %+v", what, got)
		}
	}
	if got := n.do("phone", "", "POST", "/api/app/lead", wire.Lead{Session: boss, Do: "look"}); got != 403 {
		t.Errorf("without the app: %d", got)
	}
	n.join("pc2", "key2")
	if got := n.do("pc2", "key2", "POST", "/api/app/lead", wire.Lead{Session: boss, Do: "look"}); got != 403 {
		t.Errorf("from another computer: %d", got)
	}
	n.finish(boss, "done")
	if _, err := n.ask(wire.Lead{Session: boss, Do: "look"}); err == "" {
		t.Error("a session without work goes on")
	}
}

// A folder without rules of its own follows the one around it.
func TestALeadInAFolderThatFollows(t *testing.T) {
	n, pc := leadNet(t)
	boss := n.begin(pc, "/w/new", "c", "big", wire.Coordinator)
	look, err := n.ask(wire.Lead{Session: boss, Do: "look"})
	if err != "" || !strings.Contains(look.Text, "- /w/new (sandbox, direct): Seat, Home") || strings.Contains(look.Text, "/w/a") {
		t.Errorf("%s %s", look.Text, err)
	}
	if _, err := n.ask(wire.Lead{Session: boss, Do: "start", Folder: "/w/new/deep", Text: "x"}); err != "" {
		t.Error(err)
	}
	if got, err := n.ask(wire.Lead{Session: boss, Do: "start", Folder: "/w", Text: "x"}); err == "" {
		t.Errorf("it works above its folder: %+v", got)
	}
}

func TestALeadGivesWorkAndHearsBack(t *testing.T) {
	n, pc := leadNet(t)
	n.do("phone", "", "POST", "/api/notes", wire.NoteChange{Note: wire.Note{Kind: wire.Skill, Name: "tidy", Folder: "w/a", About: "a", Text: "b", Models: []string{"small"}}})
	n.do("phone", "", "POST", "/api/notes", wire.NoteChange{Note: wire.Note{Kind: wire.Skill, Name: wire.Coordinator, About: "a", Text: "b"}})
	boss := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	if evs, _ := n.srv.store.Events(boss, 0, 0, 9); evs[1].Text != "/coordinator begin in /w" || n.session(boss).Title != "Coordinator of w" {
		t.Errorf("%+v", evs)
	}
	if _, err := n.ask(wire.Lead{Session: boss, Do: "start", Folder: "/w/a", Model: "big", Skill: "tidy", Text: "x"}); err == "" {
		t.Error("a skill went to a model that it is not for")
	}
	got, err := n.ask(wire.Lead{Session: boss, Do: "start", Folder: "/w/a", Account: "second", Model: "small", Skill: "tidy", Text: "the hall", Title: "Hall"})
	if err != "" || got.Ask != "" {
		t.Fatal(got, err)
	}
	var kid wire.Session
	for _, x := range n.srv.store.List() {
		if x.Parent == boss {
			kid = x
		}
	}
	if kid.Title != "Hall" || kid.Account != "d" || kid.Model != "small" || kid.Role != "" || kid.Place != wire.Sandbox || n.last(kid.ID).Text != "/tidy the hall" {
		t.Errorf("%+v", kid)
	}
	if _, err := n.ask(wire.Lead{Session: boss, Do: "archive", To: kid.ID}); err == "" {
		t.Error("a session at work was closed")
	}
	n.finish(boss, "I wait")
	n.finish(kid.ID, "the hall is clean")
	if ev := n.last(boss); ev.Kind != wire.User || ev.From != kid.ID || !strings.Contains(ev.Text, "the hall is clean") || n.session(boss).State != wire.Running {
		t.Errorf("%+v", ev)
	}
	// A summary that a person asked for afterwards is no news.
	seq := n.last(boss).Seq
	if _, err := n.srv.store.Append(kid.ID, wire.Event{Kind: wire.Compact, ID: "sum"}); err != nil {
		t.Fatal(err)
	}
	n.happen(kid.ID, wire.Event{Kind: wire.Got, ID: "compact:sum"}, wire.Event{Kind: wire.Compacted, OK: true}, wire.Event{Kind: wire.Done})
	if ev := n.last(boss); ev.Seq != seq {
		t.Errorf("told twice: %+v", ev)
	}

	// What a person starts in that session is between them.
	n.do("phone", "", "POST", "/api/sessions/"+kid.ID+"/messages", map[string]string{"text": "and me?"})
	before := n.session(boss).Last
	n.finish(kid.ID, "for the person only")
	if n.session(boss).Last != before {
		t.Errorf("it heard %+v", n.last(boss))
	}
	if _, err := n.ask(wire.Lead{Session: boss, Do: "send", To: kid.ID, Text: "again"}); err != "" {
		t.Error(err)
	}
	n.finish(kid.ID, "again")
	if _, err := n.ask(wire.Lead{Session: boss, Do: "archive", To: kid.ID}); err != "" || !n.session(kid.ID).Archived {
		t.Error("not archived: ", err)
	}

	// Sessions do not keep each other going for ever.
	for range maxAlone + 5 {
		n.finish(boss, "go on")
		n.happen(boss, wire.Event{Kind: wire.Text, Text: "x"})
		if _, err := n.ask(wire.Lead{Session: boss, Do: "send", To: kid.ID, Text: "again"}); err != "" {
			break
		}
		n.finish(kid.ID, "again")
	}
	if _, err := n.ask(wire.Lead{Session: boss, Do: "start", Text: "more"}); n.session(boss).Alone != maxAlone || !strings.Contains(err, "without the user") {
		t.Errorf("%d in a row: %s", n.session(boss).Alone, err)
	}
	n.do("phone", "", "POST", "/api/sessions/"+boss+"/messages", map[string]string{"text": "go on"})
	for i := range maxLed + 1 {
		if _, err := n.ask(wire.Lead{Session: boss, Do: "start", Text: "more"}); (err == "") != (i < maxLed) {
			t.Errorf("number %d: %q", i+1, err)
		}
	}
}

func TestALeadAsksBeforeItGoesOverAWall(t *testing.T) {
	n, pc := leadNet(t)
	boss := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	count := func() int { return len(n.srv.store.List()) }
	was := count()
	q := wire.Lead{Session: boss, Do: "start", Folder: "/w/a", Place: wire.Direct, Text: "all of it"}
	if got, err := n.ask(q); err != "" || !strings.Contains(got.Ask, "all of it") || !got.Leaves || got.Tells || count() != was {
		t.Errorf("out of the sandbox: %+v %s", got, err)
	}
	q.OK = true
	if got, err := n.ask(q); err != "" || got.Ask != "" || count() != was+1 {
		t.Errorf("after approval: %+v %s", got, err)
	}

	// What an own model saw stays with own models.
	private := n.begin(pc, "/w/a", "o", "qwen", "")
	n.finish(private, "the secret")
	look, _ := n.ask(wire.Lead{Session: boss, Do: "look"})
	if !strings.Contains(look.Text, private+` "(private)"`) {
		t.Errorf("%s", look.Text)
	}
	if got, err := n.ask(wire.Lead{Session: boss, Do: "read", To: private}); err == "" {
		t.Errorf("an outside model read %+v", got)
	}
	n.ask(wire.Lead{Session: boss, Do: "send", To: private, Text: "more"})
	n.finish(private, "another secret")
	if ev := n.last(boss); ev.From != private || strings.Contains(ev.Text, "secret") {
		t.Errorf("%+v", ev)
	}
	own := n.begin(pc, "/w", "o", "qwen", wire.Coordinator)
	if got, _ := n.ask(wire.Lead{Session: own, Do: "start", Account: "Seat", Model: "big", Text: "x"}); !strings.Contains(got.Ask, "private") || !got.Tells || got.Leaves {
		t.Errorf("from an own model to an outside one: %+v", got)
	}
	if got, err := n.ask(wire.Lead{Session: own, Do: "read", To: private}); !strings.Contains(got.Text, "another secret") {
		t.Errorf("%+v %s", got, err)
	}
}

// A place that is named counts. Without one a session works where the one that
// leads it does, and in the usual place if that folder does not have it.
func TestALeadStartsWhereItWorks(t *testing.T) {
	const box, direct = wire.Sandbox, wire.Direct
	for _, role := range []string{wire.Manager, wire.Coordinator} {
		for _, x := range []struct {
			from, folder, place, want string // no want: refused
			asks                      bool
		}{
			{direct, "/w/a", "", direct, false},
			{direct, "/w/a", direct, direct, false},
			{direct, "/w/a", box, box, false},
			{direct, "/w/boxed", "", box, false},
			{direct, "/w/boxed", direct, "", false},
			{box, "/w/a", "", box, false},
			{box, "/w/a", box, box, false},
			{box, "/w/a", direct, direct, true},
			{box, "/w/open", "", direct, true},
			{box, "/w/open", box, "", false},
		} {
			t.Run(strings.Join([]string{role, x.from, x.folder, x.place}, " "), func(t *testing.T) {
				n, pc := leadNet(t)
				who := map[string]wire.Rule{"c": {Use: wire.Yes, Write: wire.Yes, Run: wire.Yes}}
				n.connect("pc", "key", wire.Hello{Live: []string{}, Looks: true, Folders: []string{"/w", "/w/a", "/w/boxed", "/w/open"},
					Accounts: []wire.Account{{ID: "c", Name: "Seat", Kind: wire.Claude, SignedIn: true, Models: []wire.Model{{ID: "big"}}}},
					Rights: []wire.Folder{{Path: "/w", Sandbox: true, Direct: true, Who: who}, {Path: "/w/a", Sandbox: true, Direct: true, Who: who},
						{Path: "/w/boxed", Sandbox: true, Who: who}, {Path: "/w/open", Direct: true, Who: who}}})
				resp := n.request(t.Context(), "phone", "", "POST", "/api/sessions", map[string]string{"computer": pc, "folder": "/w", "account": "c", "model": "big", "place": x.from, "role": role, "text": "begin"})
				defer resp.Body.Close()
				var boss struct{ ID string }
				if err := json.NewDecoder(resp.Body).Decode(&boss); err != nil || n.session(boss.ID).Place != x.from {
					t.Fatal(resp.Status, err)
				}
				q := wire.Lead{Session: boss.ID, Do: "start", Folder: x.folder, Place: x.place, Text: "x"}
				got, err := n.ask(q)
				if x.want == "" {
					if err == "" {
						t.Errorf("it is not refused: %+v", got)
					}
					return
				}
				if err != "" || got.Leaves != x.asks || (got.Ask != "") != x.asks {
					t.Fatalf("%+v %s", got, err)
				}
				if x.asks {
					if len(n.srv.store.List()) != 1 {
						t.Error("it started before the answer")
					}
					q.OK = true
					if got, err = n.ask(q); err != "" {
						t.Fatal(err)
					}
				}
				id, _, _ := strings.Cut(strings.TrimPrefix(got.Text, "Started as "), ".")
				if at := n.session(id).Place; at != x.want {
					t.Errorf("it works in %q, not %q", at, x.want)
				}
			})
		}
	}
}

func TestAManagerKeepsItsTasks(t *testing.T) {
	n, pc := leadNet(t)
	boss := n.begin(pc, "/w", "o", "qwen", wire.Manager)
	list := []wire.Task{{Text: "one", Done: "it works", State: "busy"}, {Text: "two", State: "todo"}}
	if _, err := n.ask(wire.Lead{Session: boss, Do: "tasks", Tasks: list}); err != "" {
		t.Fatal(err)
	}
	if _, err := n.ask(wire.Lead{Session: boss, Do: "tasks", Tasks: []wire.Task{{Text: "x", State: "maybe"}}}); err == "" {
		t.Error("a made-up state")
	}
	if got := n.session(boss).Tasks; len(got) != 2 || got[0].Done != "it works" {
		t.Errorf("%+v", got)
	}
	if _, err := n.ask(wire.Lead{Session: boss, Do: "start", Text: "one"}); err != "" {
		t.Fatal(err)
	}
	if _, err := n.ask(wire.Lead{Session: boss, Do: "start", Text: "two"}); err == "" {
		t.Error("two at a time")
	}
	for _, x := range n.srv.store.List() {
		if x.Parent == boss {
			n.finish(x.ID, "one is there")
		}
	}
	if ev := n.last(boss); !strings.Contains(ev.Text, "one is there") || !strings.Contains(ev.Text, "2. [todo] two") {
		t.Errorf("%+v", ev)
	}
	if _, err := n.ask(wire.Lead{Session: boss, Do: "pr", Repo: "a/b", Number: 1}); err == "" {
		t.Error("a manager gets to pull requests")
	}
	chief := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	if _, err := n.ask(wire.Lead{Session: chief, Do: "tasks", Tasks: list}); err == "" {
		t.Error("a coordinator keeps tasks")
	}
	if _, err := n.ask(wire.Lead{Session: chief, Do: "send", To: boss, Text: "x"}); err == "" {
		t.Error("one lead gives work to another")
	}
}

func TestALeadDoesNotPassAQuestion(t *testing.T) {
	n, pc := leadNet(t)
	l := n.srv.linkOf(pc)
	me := wire.Session{Folder: "/w", Computer: pc, Account: "c", Model: "big"}
	set := func(folder, model, level string) {
		n.srv.mu.Lock()
		rights.Find(l.hello.Rights, folder).Models = map[string]map[string]string{"c": {model: level}}
		n.srv.mu.Unlock()
	}
	if !n.srv.mayLead(me, l, "/w/a") {
		t.Fatal("it cannot lead where it may work")
	}
	set("/w/a", "big", wire.Asks)
	set("/w", "big", wire.Asks)
	if n.srv.mayLead(me, l, "/w/a") || !n.srv.mayLead(me, l, "/w/new") {
		t.Error("it leads in a folder that asks first, or not in its own")
	}
	set("/w", "big", wire.No)
	if n.srv.mayLead(me, l, "/w") {
		t.Error("it leads with a model that never may")
	}
}

// A turn that goes on after a cut is one turn for who gave the work.
func TestALeadHearsOnceOfACutTurn(t *testing.T) {
	n, pc := leadNet(t)
	me := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	n.finish(me, "ready")
	n.do("phone", "", "POST", "/api/sessions/"+me+"/messages", map[string]string{"text": "go"})
	made, why := n.ask(wire.Lead{Session: me, Do: "start", Folder: "/w/a", Text: "do it"})
	if why != "" {
		t.Fatal(why)
	}
	kid := strings.Trim(strings.Fields(made.Text)[2], ".")
	n.happen(kid, wire.Event{Kind: wire.Got, ID: wire.User + ":" + n.srv.store.Pending(kid)[0].ID, OK: true}, wire.Event{Kind: wire.Text, Text: "The first half."})
	if evs, err := n.srv.store.CutOff(kid, "restarted"); err != nil || len(evs) != 2 {
		t.Fatal(evs, err)
	}
	if x := n.session(kid); x.Asker != me || x.State != wire.Running {
		t.Fatalf("%+v", x)
	}
	n.finish(kid, "The second half.")
	got := n.last(me)
	if got.From != kid || !strings.HasSuffix(got.Text, "\n\nThe second half.\n\nread_session gives the rest.") || strings.Contains(got.Text, "restarted") {
		t.Errorf("%+v", got)
	}
	if all, why := n.ask(wire.Lead{Session: me, Do: "read", To: kid}); why != "" || !strings.HasSuffix(all.Text, "The first half.\n\nThe second half.") {
		t.Errorf("%q %s", all.Text, why)
	}
}

// A coordinator hears of a turn only how it ended, and a manager hears more.
func TestAReportToACoordinatorIsShort(t *testing.T) {
	n, pc := leadNet(t)
	const rest = "read_session gives the rest."
	hear := func(role, account, model string, evs ...wire.Event) string {
		t.Helper()
		me := n.begin(pc, "/w", "c", "big", role)
		if _, err := n.ask(wire.Lead{Session: me, Do: "start", Account: account, Model: model, Text: "do it"}); err != "" {
			t.Fatal(err)
		}
		n.finish(me, "I wait")
		for _, x := range n.srv.store.List() {
			if x.Parent == me {
				n.happen(x.ID, append([]wire.Event{{Kind: wire.Got, ID: wire.User + ":" + n.srv.store.Pending(x.ID)[0].ID}}, evs...)...)
			}
		}
		ev := n.last(me)
		if ev.From == "" || strings.Contains(ev.Text, "The user does not see this message.") != (role == wire.Coordinator) {
			t.Errorf("%+v", ev)
		}
		return ev.Text
	}
	says := func(text string) wire.Event { return wire.Event{Kind: wire.Text, Text: text} }
	end := wire.Event{Kind: wire.Done}

	whole := strings.Repeat("w", 1998) + "é" // 2,000 bytes
	if got := hear(wire.Coordinator, "", "", says(whole), end); !strings.HasSuffix(got, "\n\n"+whole) {
		t.Errorf("a short one: %q", got)
	}
	// The cuts fall in the middle of a character.
	long := "a" + strings.Repeat("é", 900) + strings.Repeat("m", 3000) + strings.Repeat("é", 250) + "z"
	want := "\n\na" + strings.Repeat("é", 749) + "\n\n(A part is left out here.)\n\n" + strings.Repeat("é", 199) + "z\n\n" + rest
	if got := hear(wire.Coordinator, "", "", says(long), end); !strings.HasSuffix(got, want) || !utf8.ValidString(got) {
		t.Errorf("a long one: %q", got)
	}
	if got := hear(wire.Coordinator, "", "", says("first I look"), says("it works"), end); strings.Contains(got, "first I look") || !strings.HasSuffix(got, "\n\nit works\n\n"+rest) {
		t.Errorf("one of more texts: %q", got)
	}
	if got := hear(wire.Coordinator, "", "", says(long), wire.Event{Kind: wire.Done, Text: "the limit is reached"}); !strings.Contains(got, "é\n\n(A part") || !strings.HasSuffix(got, "z\n\nIt stopped: the limit is reached\n\n"+rest) {
		t.Errorf("one that went wrong: %q", got)
	}
	if got := hear(wire.Coordinator, "", "", wire.Event{Kind: wire.Stopped, Text: "no agent"}); !strings.HasSuffix(got, "\n\nIt stopped: no agent") {
		t.Errorf("one that never began: %q", got)
	}
	if got := hear(wire.Coordinator, "", "", end); !strings.HasSuffix(got, "\n\n(It said nothing.)") {
		t.Errorf("one without a word: %q", got)
	}
	if got := hear(wire.Coordinator, "home", "qwen", says("a secret"), says("another"), end); strings.Contains(got, "secret") || strings.Contains(got, "another") || strings.Contains(got, rest) || !strings.Contains(got, "stays private") {
		t.Errorf("a private one: %q", got)
	}
	big := strings.Repeat("b", 5000)
	if got := hear(wire.Manager, "", "", says("first I look"), says(big), end); !strings.Contains(got, "\n\n(The beginning is left out.) "+big[:maxReport]+"\n\nYour list of tasks") || strings.Contains(got, rest) {
		t.Errorf("to a manager: %q", got)
	}
	if got := hear(wire.Manager, "", "", says("first I look"), says("it works"), end); !strings.Contains(got, "\n\nfirst I look\n\nit works\n\nYour list") {
		t.Errorf("a short one to a manager: %q", got)
	}
}

// A report is not lost when the server stops just before it, or when the
// computer tells the end while it is not linked yet.
func TestALeadHearsOfWorkThatEndedUnseen(t *testing.T) {
	n, pc := leadNet(t)
	me := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	made, why := n.ask(wire.Lead{Session: me, Do: "start", Folder: "/w/a", Text: "do it"})
	if why != "" {
		t.Fatal(why)
	}
	kid := strings.Trim(strings.Fields(made.Text)[2], ".")
	n.finish(me, "ready")
	// The end is on disk, and nothing more happened.
	n.srv.store.Append(kid, wire.Event{Kind: wire.Got, ID: wire.User + ":" + n.srv.store.Pending(kid)[0].ID, OK: true}, wire.Event{Kind: wire.Text, Text: "All done."}, wire.Event{Kind: wire.Done})
	hello := n.srv.linkOf(pc).hello
	reports := func() (count int) {
		evs, _ := n.srv.store.Events(me, 0, 0, 100)
		for _, ev := range evs {
			if ev.From == kid && strings.Contains(ev.Text, "All done.") {
				count++
			}
		}
		return count
	}
	for range 3 { // each time it is linked again
		_, cut := n.connect("pc", "key", hello)
		n.until("it hears", func() bool { return reports() > 0 })
		cut()
	}
	if got := reports(); got != 1 {
		t.Errorf("%d reports", got)
	}
}

// After an update a lead hears nothing of work that ended before it, and never
// of work that was put away.
func TestALeadHearsNothingOld(t *testing.T) {
	n, pc := leadNet(t)
	me := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	start := func() string {
		made, why := n.ask(wire.Lead{Session: me, Do: "start", Folder: "/w/a", Text: "do it"})
		if why != "" {
			t.Fatal(why)
		}
		return strings.Trim(strings.Fields(made.Text)[2], ".")
	}
	before, away, after := start(), start(), start()
	n.finish(me, "ready")
	end := func(st *store.Store, kid string) {
		st.Append(kid, wire.Event{Kind: wire.Got, ID: wire.User + ":" + st.Pending(kid)[0].ID, OK: true}, wire.Event{Kind: wire.Done})
	}
	hello := n.srv.linkOf(pc).hello
	end(n.srv.store, before)
	dir := filepath.Join(n.srv.opt.Dir, "sessions")
	os.Remove(filepath.Join(dir, "reports.json")) // as the version before this one leaves it
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	n.srv.store = st
	end(st, away)
	st.Append(away, wire.Event{Kind: wire.Archive, OK: true})
	end(st, after)
	_, cut := n.connect("pc", "key", hello)
	defer cut()
	heard := func(kid string) bool {
		evs, _ := st.Events(me, 0, 0, 100)
		return slices.ContainsFunc(evs, func(ev wire.Event) bool { return ev.From == kid })
	}
	n.until("it hears of the last", func() bool { return heard(after) })
	if heard(before) || heard(away) {
		t.Errorf("before: %v, away: %v", heard(before), heard(away))
	}
}
