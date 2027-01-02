package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/memory"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

func TestAFolderBeginsAsTheOneAroundIt(t *testing.T) {
	a, home := newApp(t)
	a.keep(func(c *Config) { c.Direct = false }) // from before Ask first gave direct work
	outer := folder(t, home, "work")
	a.LinkFolder(outer)
	if err := a.Change("me", true, false, wire.Change{Folder: outer, Account: "c", What: wire.Who, To: wire.Yes}, wire.Change{Folder: outer, Account: "c", What: wire.Net, To: wire.No},
		wire.Change{Folder: outer, Account: "o", What: wire.Who, To: wire.No}); err != nil {
		t.Fatal(err)
	}
	inner := folder(t, outer, "shop", "site")
	if err := a.LinkFolder(inner); err != nil {
		t.Fatal(err)
	}
	f := rights.Find(a.Config().Folders, inner)
	if f.Who["o"].Use != wire.No || f.Who["c"].Net != wire.No || f.Direct {
		t.Errorf("%+v", f)
	}
	// From then on it has rights of its own.
	a.Change("me", true, false, wire.Change{Folder: inner, Account: "c", What: wire.Net, To: wire.Yes})
	if r := rights.Find(a.Config().Folders, outer).Who["c"]; r.Net != wire.No {
		t.Errorf("the outer one changed too: %+v", r)
	}
}

// server hands out notes and remembers what is written.
func notesServer(t *testing.T, a *App, list []wire.Note) *[]wire.NoteChange {
	wrote := &[]wire.NoteChange{}
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			var c wire.NoteChange
			json.NewDecoder(r.Body).Decode(&c)
			*wrote = append(*wrote, c)
		}
		b, _ := json.Marshal(list)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(b)), Request: r}, nil
	})
	a.keep(func(c *Config) { c.Server = "server" })
	return wrote
}

func TestNotesOfASession(t *testing.T) {
	a, home := newApp(t)
	outer := folder(t, home, "work")
	inner := folder(t, outer, "shop")
	a.LinkFolder(outer)
	a.LinkFolder(inner)
	wrote := notesServer(t, a, []wire.Note{
		{Kind: wire.Instructions, Text: "house rules", N: 1},
		{Kind: wire.Skill, Name: "local", About: "for qwen", Text: "secret way", Models: []string{"qwen"}, N: 2},
		{Kind: wire.MemoryNote, Name: "colour", Folder: "work/shop", About: "the colour", Text: "it is blue", N: 3},
	})
	a.works.change("s", func(w *work) { w.Folder, w.Account, w.Place, w.Model = inner, "c", wire.Sandbox, "claude-opus-5-6" })
	ask := func(tool, input string) (string, bool) {
		w := a.works.get("s")
		if tool == "read_note" {
			return a.readNote("s", w, json.RawMessage(input))
		}
		return a.proposeNote("s", w, json.RawMessage(input))
	}
	if text, ok := ask("read_note", `{"kind":"memory","name":"colour"}`); !ok || text != "it is blue" {
		t.Errorf("%q", text)
	}
	if text, ok := ask("read_note", `{"kind":"skill","name":"local"}`); ok {
		t.Errorf("a model read a skill that is not for it: %q", text)
	}
	for what, input := range map[string]string{
		"a folder beside this one":          `{"kind":"memory","name":"x","about":"y","text":"z","folder":"work/site"}`,
		"a folder in this one":              `{"kind":"memory","name":"x","about":"y","text":"z","folder":"work/shop/deep"}`,
		"over a skill it may not see":       `{"kind":"skill","name":"local","about":"y","text":"z","folder":"*"}`,
		"over an outer one it does not see": `{"kind":"memory","name":"colour","about":"y","text":"z","folder":"work"}`,
		"without anyone to approve":         `{"kind":"memory","name":"x","about":"y","text":"z"}`,
	} {
		if text, ok := ask("propose_note", input); ok || len(*wrote) > 0 {
			t.Errorf("%s: %q", what, text)
		}
	}

	// What the agent gets at its start, and halfway after a change.
	c := wire.Command{Session: "s", Folder: inner, Account: "c", Model: "claude-opus-5-6", Text: "go"}
	job := agent.Job{Account: a.Config().Accounts[0]}
	text, news, err := a.withNotes(t.Context(), c, &job)
	if err != nil || text != "go" || !strings.Contains(job.Notes, "house rules") || !strings.Contains(job.Notes, "colour") || strings.Contains(job.Notes, "for qwen") {
		t.Fatalf("%q %v\n%s", text, err, job.Notes)
	}
	if text := news(&job.Notes); text != "" {
		t.Errorf("at the start: %q", text)
	}
	c.Agent = "talk"
	next := func() string {
		text, news, _ := a.withNotes(t.Context(), c, &job)
		return news(nil) + text
	}
	kept := a.works.get("s").Told["c"]
	if text := next(); text != "go" {
		t.Errorf("nothing changed: %q", text)
	}
	notesServer(t, a, []wire.Note{{Kind: wire.Instructions, Text: "new rules", N: 4}})
	if text := next(); !strings.HasSuffix(text, "go") || !strings.Contains(text, "- house rules\n") || !strings.Contains(text, "+ new rules\n") || strings.Contains(text, "propose_note") {
		t.Errorf("it gets more than what changed: %q", text)
	}
	// Somebody changed what the app kept, or it is gone: all of it again.
	for _, what := range []string{"changed", "gone"} {
		a.works.change("s", func(w *work) { w.Told = map[string]string{"c": kept} })
		err := os.WriteFile(filepath.Join(a.toldDir(), kept), []byte("new rules"), 0o600)
		if what == "gone" {
			err = os.RemoveAll(a.toldDir())
		}
		if err != nil {
			t.Fatal(err)
		}
		if text := next(); !strings.Contains(text, "new rules") || !strings.Contains(text, "propose_note") {
			t.Errorf("%s: %q", what, text)
		}
	}
	// Notes that no session has any more do not stay on the disk.
	for range 2 {
		next()
		a.keepsNews("s", wire.Event{Kind: wire.Done})
		notesServer(t, a, []wire.Note{{Kind: wire.Instructions, Text: "newer rules", N: 5}})
	}
	if list, _ := os.ReadDir(a.toldDir()); len(list) != 1 || list[0].Name() != a.works.get("s").Told["c"] {
		t.Errorf("kept: %v", list)
	}
	a.opt.Client.Transport = trip(func(*http.Request) (*http.Response, error) { return nil, errors.New("away") })
	if _, _, err := a.withNotes(t.Context(), c, &job); err == nil {
		t.Error("it starts without the instructions, and does not tell")
	}
}

// A coordinator knows from Workmate itself what it is, also in a folder where
// the user wrote nothing.
func TestACoordinatorKnowsItsRole(t *testing.T) {
	a, home := newApp(t)
	in := folder(t, home, "work")
	a.LinkFolder(in)
	notesServer(t, a, []wire.Note{})
	give := func(c wire.Command) (text, brief string) {
		t.Helper()
		c.Folder, c.Account, c.Model, c.Place = in, "c", "claude-opus-5-6", wire.Direct
		job := agent.Job{Account: a.Config().Accounts[0]}
		text, news, err := a.withNotes(t.Context(), c, &job)
		if err != nil {
			t.Fatal(err)
		}
		if c.Agent != "" {
			text = news(nil) + text
		}
		return text, job.Notes
	}
	const role = "You are the coordinator of this folder"
	text, brief := give(wire.Command{Session: "s", Role: wire.Coordinator, Text: "go"})
	if text != "go" || !strings.HasPrefix(brief, role) || strings.Count(brief, role) != 1 {
		t.Errorf("without notes: %q\n%s", text, brief)
	}
	for x, says := range map[string]string{"": "", wire.Lead: "You are a lead in Workmate"} {
		if text, brief := give(wire.Command{Session: "x" + x, Role: x, Text: "go"}); text != "go" || !strings.HasPrefix(brief, says) || strings.Contains(brief, role) || (x == "") != !strings.Contains(brief, "lead") {
			t.Errorf("a session with the role %q: %q\n%s", x, text, brief)
		}
	}

	// One that exists already, from before the text was there.
	a.works.change("old", func(w *work) { w.Told = map[string]string{"c": "something else"} })
	old := wire.Command{Session: "old", Role: wire.Coordinator, Agent: "talk", Text: "go"}
	text, _ = give(old)
	if strings.Count(text, role) != 1 || !strings.HasSuffix(text, "go") {
		t.Errorf("one that exists already: %q", text)
	}
	a.keepsNews("old", wire.Event{Kind: wire.Done})
	if text, _ := give(old); text != "go" {
		t.Errorf("it gets it twice: %q", text)
	}

	// What the user wrote comes on top.
	notesServer(t, a, []wire.Note{{Kind: wire.Instructions, Text: "house rules", N: 1}, {Kind: wire.Skill, Name: wire.Coordinator, About: "leads", Text: "my own way", N: 2}})
	text, brief = give(wire.Command{Session: "s", Role: wire.Coordinator, Text: "/coordinator go"})
	if strings.Count(text, "my own way") != 1 || strings.Contains(text, role) || strings.Count(brief, role) != 1 || strings.Count(brief, "house rules") != 1 || strings.Index(brief, role) > strings.Index(brief, "house rules") {
		t.Errorf("with a skill and instructions: %q\n%s", text, brief)
	}
}

// A new conversation has the text on the role, what was kept, and the skill of the user if
// there is one, each once.
func TestANewConversationOfACoordinator(t *testing.T) {
	a, home := newApp(t)
	in := folder(t, home, "work")
	a.LinkFolder(in)
	a.keep(func(c *Config) { c.Server = "server" })
	list := []wire.Note{}
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		b, _ := json.Marshal(list)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(b)), Request: r}, nil
	})
	const kept, role = "This comes from Workmate. KEPT", "You are the coordinator of this folder"
	skill := wire.Note{Kind: wire.Skill, Name: wire.Coordinator, About: "leads", Text: "my own way", N: 2}
	only := skill
	only.Models = []string{"qwen"}
	for _, x := range []struct {
		what, role, text, talk string
		list                   []wire.Note
		skill, bare            int // how often the skill is there, and whether what was kept is as the server gave it
	}{
		{"without notes", wire.Coordinator, "go", "", nil, 0, 1},
		{"with a skill", wire.Coordinator, "go", "", []wire.Note{skill}, 1, 0},
		{"the message begins with it", wire.Coordinator, "/coordinator go", "", []wire.Note{skill}, 1, 1},
		{"a skill for another model", wire.Coordinator, "go", "", []wire.Note{only}, 0, 1},
		{"it goes on", wire.Coordinator, "go", "talk", []wire.Note{skill}, 0, 1},
		{"a lead", wire.Lead, "go", "", []wire.Note{skill}, 0, 1},
	} {
		list = append([]wire.Note{}, x.list...)
		job := agent.Job{Account: a.Config().Accounts[0], History: kept}
		text, _, err := a.withNotes(t.Context(), wire.Command{Session: "s", Folder: in, Account: "c", Model: "claude-opus-5-6", Place: wire.Direct, Role: x.role, Agent: x.talk, Text: x.text}, &job)
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(text+job.History, "my own way"); n != x.skill || strings.Count(job.History, kept) != 1 || (job.History == kept) != (x.bare == 1) || strings.Contains(job.History, role) || strings.Contains(job.History, "/coordinator") {
			t.Errorf("%s: %q before %q", x.what, job.History, text)
		}
		if x.role == wire.Coordinator && strings.Count(job.Notes, role) != 1 {
			t.Errorf("%s: the role is not there once", x.what)
		}
	}
}

// The text on a role names only tools that come with it. The model of a coordinator
// sees what each of those is for from the start, and that of a lead its list.
func TestTheToolsOfACoordinatorAlwaysShow(t *testing.T) {
	has := map[string]bool{}
	for _, x := range roleTools(wire.Coordinator) {
		if has[x.Name] = true; !x.Always {
			t.Errorf("%s does not always show", x.Name)
		}
	}
	names := func(note string) {
		t.Helper()
		for _, name := range regexp.MustCompile(`[a-z]+_[a-z_]+`).FindAllString(note, -1) {
			if !has[name] {
				t.Errorf("the text on the role names %s, which is not there", name)
			}
		}
	}
	names(roleNote(wire.Coordinator))
	if !has["tell_step"] || !strings.Contains(roleNote(wire.Coordinator), "tell_step") {
		t.Error("a coordinator cannot say where work stands, or does not hear of it")
	}
	clear(has)
	for _, x := range append(roleTools(wire.Lead), tools...) {
		if has[x.Name] = true; x.Always != (x.Name == keeping.Name) {
			t.Errorf("%s of a lead always shows: %v", x.Name, x.Always)
		}
	}
	names(roleNote(wire.Lead))
	if has["tell_step"] {
		t.Error("a lead has the tool for where work stands")
	}
}

// Only a coordinator can start a lead, and its tool says what does not make one:
// a model that only names one in the task gets an ordinary session.
func TestOnlyACoordinatorHasTheRole(t *testing.T) {
	for role, want := range map[string]bool{wire.Coordinator: true, wire.Lead: false} {
		for _, x := range roleTools(role) {
			if x.Name != "start_session" {
				continue
			}
			field, has := x.Input["properties"].(map[string]any)["role"].(map[string]any)
			if has != want || strings.Contains(x.Description, "Only role makes a lead") != want {
				t.Errorf("%s: %+v", role, x)
			}
			if want && !slices.Equal(field["enum"].([]string), []string{"lead"}) {
				t.Errorf("the choices: %v", field)
			}
		}
	}
}

func TestTheQuestionShowsAll(t *testing.T) {
	was := wire.Note{Kind: wire.Skill, Name: "x", Folder: "", About: "old use", Text: "a\nb", Models: []string{"qwen"}, N: 1}
	n := was
	n.About, n.Text, n.Models = "new use", "a\nc", nil
	title, detail := noteQuestion(was, n)
	if title != "Change skill x, for every folder" {
		t.Error(title)
	}
	for _, want := range []string{"qwen → every model", "- old use", "+ new use", "  a\n- b\n+ c", "Every session"} {
		if !strings.Contains(detail, want) {
			t.Errorf("without %q:\n%s", want, detail)
		}
	}
}

func TestSayingWhereWorkStands(t *testing.T) {
	a, _ := newApp(t)
	a.keep(func(c *Config) { c.Server = "server" })
	var asked wire.SupervisorAsk
	code, says := http.StatusOK, `{"text":"Kept."}`
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		asked = wire.SupervisorAsk{}
		json.NewDecoder(r.Body).Decode(&asked)
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(says)), Request: r}, nil
	})
	const in = `{"session":"x","step":"review","with":["y"]}`
	if text, ok := a.supervise("s", "tell_step", json.RawMessage(in)); !ok || text != "Kept." || asked.Do != "step" || asked.To != "x" || asked.Step != wire.WorkReview || !slices.Equal(asked.With, []string{"y"}) {
		t.Errorf("%v %q %+v", ok, text, asked)
	}
	// An older server knows nothing of it, and the work goes on without.
	code, says = http.StatusBadRequest, "unknown request\n"
	if text, ok := a.supervise("s", "tell_step", json.RawMessage(in)); ok || !strings.Contains(text, "server is older") {
		t.Errorf("%v %q", ok, text)
	}
}

// What a coordinator keeps goes to the server as it is, and an older one says so plainly.
func TestACoordinatorKeeps(t *testing.T) {
	a, _ := newApp(t)
	a.keep(func(c *Config) { c.Server = "server" })
	var asked wire.SupervisorAsk
	code, says := http.StatusOK, `{"text":"Kept."}`
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		asked = wire.SupervisorAsk{}
		json.NewDecoder(r.Body).Decode(&asked)
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(says)), Request: r}, nil
	})
	for _, x := range []struct {
		tool, in string
		want     wire.SupervisorAsk
	}{
		{"keep_state", `{"state":" at work:\n- the shop"}`, wire.SupervisorAsk{Do: "state", Text: " at work:\n- the shop"}},
		{"keep_decision", `{"about":"the colour","words":"call it \"plum\"\n"}`, wire.SupervisorAsk{Do: "decide", About: "the colour", Words: "call it \"plum\"\n"}},
		{"keep_decision", `{"done":"d3","why":"it is merged"}`, wire.SupervisorAsk{Do: "decide", Done: "d3", Why: "it is merged"}},
	} {
		x.want.Session = "s"
		code, says = http.StatusOK, `{"text":"Kept."}`
		if text, ok := a.supervise("s", x.tool, json.RawMessage(x.in)); !ok || text != "Kept." || !reflect.DeepEqual(asked, x.want) {
			t.Errorf("%s: %v %q %+v", x.tool, ok, text, asked)
		}
		code, says = http.StatusBadRequest, "there is no such session under this one\n"
		if text, ok := a.supervise("s", x.tool, json.RawMessage(x.in)); ok || text != "The server is older than Workmate on this computer and does not keep this yet. Go on without it." {
			t.Errorf("%s: %v %q", x.tool, ok, text)
		}
		for role, want := range map[string]bool{wire.Coordinator: true, wire.Lead: false} {
			has := slices.ContainsFunc(roleTools(role), func(y agent.Tool) bool { return y.Name == x.tool })
			if has != want || strings.Contains(roleNote(role), x.tool) != want {
				t.Errorf("%s with the role %s: %v", x.tool, role, has)
			}
		}
	}
}

func TestACoordinatorLeavesAChoice(t *testing.T) {
	a, _ := newApp(t)
	a.keep(func(c *Config) { c.Server = "server" })
	var asked wire.SupervisorAsk
	code, says := http.StatusOK, ""
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		asked = wire.SupervisorAsk{}
		json.NewDecoder(r.Body).Decode(&asked)
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(says)), Request: r}, nil
	})
	for in, want := range map[string]wire.SupervisorAsk{
		`{"question":"Merge it now?","options":["Yes","No"],"advice":2,"why":"it is Friday","session":"shop","file":"page.html"}`: {Question: "Merge it now?", Options: []string{"Yes", "No"}, Advice: 2, Why: "it is Friday", To: "shop", File: "page.html"},
		`{"question":"Go on?","options":["Yes","No"]}`: {Question: "Go on?", Options: []string{"Yes", "No"}},
		`{"done":"c3","why":"it is merged"}`:           {Done: "c3", Why: "it is merged"},
	} {
		want.Session, want.Do = "s", "choice"
		code, says = http.StatusOK, `{"text":"Left as c3."}`
		if text, ok := a.supervise("s", "leave_choice", json.RawMessage(in)); !ok || text != "Left as c3." || !reflect.DeepEqual(asked, want) {
			t.Errorf("%s: %v %q %+v", in, ok, text, asked)
		}
		// An older server looks for a session with that name. If the choice is about one, it
		// finds that, and then it does not know what to do with it.
		code = http.StatusBadRequest
		for _, says = range []string{"there is no such session under this one\n", "unknown request\n"} {
			if text, ok := a.supervise("s", "leave_choice", json.RawMessage(in)); ok || text != "The server is older than Workmate on this computer and does not keep this yet. Go on without it." {
				t.Errorf("%q: %v %q", says, ok, text)
			}
		}
		// What a server that knows it says, goes to the model as it is.
		says = "you lead no session with that ID; show_sessions gives them. Nothing changed\n"
		if text, ok := a.supervise("s", "leave_choice", json.RawMessage(in)); ok || text != strings.TrimSpace(says) {
			t.Errorf("%v %q", ok, text)
		}
	}
	for role, want := range map[string]bool{wire.Coordinator: true, wire.Lead: false, "": false} {
		has := slices.ContainsFunc(append(roleTools(role), tools...), func(x agent.Tool) bool { return x.Name == "leave_choice" })
		if has != want || strings.Contains(roleNote(role), "leave_choice") != want {
			t.Errorf("with the role %q: %v", role, has)
		}
	}
}

// A coordinator can say that a turn has nothing for the user. It hears only what the server says of that.
func TestACoordinatorSaysThatThereIsNothing(t *testing.T) {
	a, _ := newApp(t)
	a.keep(func(c *Config) { c.Server = "server" })
	var asked wire.SupervisorAsk
	code, says := http.StatusOK, `{"text":"Noted."}`
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		asked = wire.SupervisorAsk{}
		json.NewDecoder(r.Body).Decode(&asked)
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(says)), Request: r}, nil
	})
	in := json.RawMessage(`{"why":"its checks run"}`)
	if text, ok := a.supervise("s", "nothing_for_user", in); !ok || text != "Noted." || !reflect.DeepEqual(asked, wire.SupervisorAsk{Session: "s", Do: "nothing", Why: "its checks run"}) {
		t.Errorf("%v %q %+v", ok, text, asked)
	}
	// An older server looks for a session first, or does not know what is asked.
	code = http.StatusBadRequest
	for _, says = range []string{"there is no such session under this one\n", "unknown request\n"} {
		if text, ok := a.supervise("s", "nothing_for_user", in); ok || text != "The server is older than Workmate on this computer and does not keep this yet. Go on without it." {
			t.Errorf("%q: %v %q", says, ok, text)
		}
	}
	says = "why can have at most 200 characters\n"
	if text, ok := a.supervise("s", "nothing_for_user", in); ok || text != strings.TrimSpace(says) {
		t.Errorf("%v %q", ok, text)
	}
	for role, want := range map[string]bool{wire.Coordinator: true, wire.Lead: false, "": false} {
		has := slices.ContainsFunc(append(roleTools(role), tools...), func(x agent.Tool) bool { return x.Name == "nothing_for_user" })
		if has != want || strings.Contains(roleNote(role), "nothing_for_user") != want {
			t.Errorf("with the role %q: %v", role, has)
		}
	}
}

// The list of what waits shows with a tool without input, and its answer is what the server says. An older
// server does not know it, and then the coordinator tells it in its own words.
func TestACoordinatorShowsWhatWaits(t *testing.T) {
	a, _ := newApp(t)
	a.keep(func(c *Config) { c.Server = "server" })
	var asked wire.SupervisorAsk
	code, says := http.StatusOK, `{"text":"Workmate shows it."}`
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		asked = wire.SupervisorAsk{}
		json.NewDecoder(r.Body).Decode(&asked)
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(says)), Request: r}, nil
	})
	if text, ok := a.supervise("s", "show_waiting", json.RawMessage(`{}`)); !ok || text != "Workmate shows it." || !reflect.DeepEqual(asked, wire.SupervisorAsk{Session: "s", Do: "waiting"}) {
		t.Errorf("%v %q %+v", ok, text, asked)
	}
	code = http.StatusBadRequest
	for _, says = range []string{"there is no such session under this one\n", "unknown request\n"} {
		if text, ok := a.supervise("s", "show_waiting", json.RawMessage(`{}`)); ok || text != "The server is older than Workmate on this computer and cannot show this list yet. Go on without it, and say yourself what waits for the user." {
			t.Errorf("%q: %v %q", says, ok, text)
		}
	}
	for role, want := range map[string]bool{wire.Coordinator: true, wire.Lead: false, "": false} {
		all := append(roleTools(role), tools...)
		i := slices.IndexFunc(all, func(x agent.Tool) bool { return x.Name == "show_waiting" })
		if i >= 0 != want || strings.Contains(roleNote(role), "show_waiting") != want {
			t.Errorf("with the role %q: %d", role, i)
		} else if want && (len(all[i].Input["properties"].(map[string]any)) != 0 || !strings.Contains(all[i].Description, "call this first")) {
			t.Errorf("%+v", all[i])
		}
	}
}

func TestACoordinatorLooksBack(t *testing.T) {
	a, _ := newApp(t)
	a.keep(func(c *Config) { c.Server = "server" })
	var asked wire.SupervisorAsk
	code, says := http.StatusOK, `{"text":"#7, the user: plum"}`
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		asked = wire.SupervisorAsk{}
		json.NewDecoder(r.Body).Decode(&asked)
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(says)), Request: r}, nil
	})
	if a.supervise("s", "look_back", json.RawMessage(`{"open":true,"from":3}`)); !asked.Open || asked.From != 3 || asked.Find != "" {
		t.Errorf("%+v", asked)
	}
	const in = `{"find":"plum","from":7,"skip":12}`
	if text, ok := a.supervise("s", "look_back", json.RawMessage(in)); !ok || text != "#7, the user: plum" || asked.Session != "s" || asked.Do != "back" || asked.Find != "plum" || asked.From != 7 || asked.Skip != 12 {
		t.Errorf("%v %q %+v", ok, text, asked)
	}
	// An older server looks for a session, and the work goes on without.
	code, says = http.StatusBadRequest, "there is no such session under this one\n"
	if text, ok := a.supervise("s", "look_back", json.RawMessage(in)); ok || text != "The server is older than Workmate on this computer and cannot look back yet. Go on without it." {
		t.Errorf("%v %q", ok, text)
	}
	has := func(role string) bool {
		return slices.ContainsFunc(roleTools(role), func(x agent.Tool) bool { return x.Name == "look_back" })
	}
	if !has(wire.Coordinator) || has(wire.Lead) || !strings.Contains(roleNote(wire.Coordinator), "look_back") || strings.Contains(roleNote(wire.Lead), "look_back") {
		t.Error("the tool, or the line about it, is not only with a coordinator")
	}
}

// noted is an app with one session, whose agent writes down what it hears, and with
// notes that change. It opens no port.
type noted struct {
	t    *testing.T
	a    *App
	dir  string
	kind string // of the account c; the other one is o
	who  string // the account that gets the messages
	talk string // as the server knows the conversation
	name string // of the session; "s" unless a test needs a real one
	room *wire.Room
	mu   sync.Mutex
	list []wire.Note
	away bool // the notes cannot be read

	others map[string][]wire.Note // by the name of another server, what that has
	late   chan struct{}          // the next answer is made at once, and arrives when this closes
	wrote  []string               // the servers that got a change
}

// answers is every server.
func (n *noted) answers(r *http.Request) (*http.Response, error) {
	n.mu.Lock()
	if n.away {
		n.mu.Unlock()
		return nil, errors.New("away")
	}
	if r.Method == http.MethodPost && r.URL.Path == "/api/notes" {
		n.wrote = append(n.wrote, r.URL.Host)
	}
	list, is := n.others[r.URL.Host]
	if !is {
		list = n.list
	}
	var says any = slices.DeleteFunc(slices.Clone(list), func(x wire.Note) bool { return x.Gone })
	if q := r.URL.Query(); q.Has("since") {
		all := wire.AllNotes{}
		for _, x := range list {
			all.N = max(all.N, x.N)
		}
		if all.New = q.Get("since") != fmt.Sprint(all.N); all.New {
			all.Notes = list
		}
		says = all
	}
	b, _ := json.Marshal(says)
	late := n.late
	n.late = nil
	n.mu.Unlock()
	if late != nil {
		<-late
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(b)), Request: r}, nil
}

func newNoted(t *testing.T, kind string) *noted {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	n := &noted{t: t, dir: dir, kind: kind, who: "c", name: "s"}
	n.rules("one")
	n.boot()
	t.Cleanup(func() { n.stop() })
	work := folder(t, dir, "work")
	linkDirect(t, n.a, work)
	if err := n.a.Change("me", true, false, wire.Change{Folder: work, Account: "o", What: wire.Who, To: wire.Yes}); err != nil {
		t.Fatal(err)
	}
	return n
}

func (n *noted) boot() {
	n.t.Helper()
	self, err := os.Executable()
	if err != nil {
		n.t.Fatal(err)
	}
	n.a, err = Open(Options{Dir: filepath.Join(n.dir, "app"), Client: &http.Client{Transport: trip(n.answers)}, Agent: &agent.Host{Claude: self, Codex: self, Env: []string{actsAsAgent + "=" + n.file()}},
		Memory: func() (memory.Room, error) { return memory.Room{Free: 15 << 30, Total: 16 << 30}, nil }})
	if err != nil {
		n.t.Fatal(err)
	}
	n.a.boxes.ready = true // no Docker
	stopsItself(n.t, n.a)
	n.a.relink = func() {}
	other := wire.OpenAI
	if n.kind == other {
		other = wire.Claude
	}
	n.a.keep(func(c *Config) {
		c.Server, c.Accounts = "server", []agent.Account{{ID: "c", Name: "Seat", Kind: n.kind, Dir: folder(n.t, n.dir, "seat")}, {ID: "o", Name: "Other", Kind: other, Dir: folder(n.t, n.dir, "other")}}
	})
}

func (n *noted) stop() {
	n.a.works.pending.Wait()
	n.a.opt.Agent.Close()
	eventually(n.t, "the agents are gone", func() bool { return noAgents(n.a) })
	n.a.outbox.file.Close()
}

func (n *noted) file() string { return filepath.Join(n.dir, "heard") }

// rules changes the instructions: one line, among one that stays.
func (n *noted) rules(is string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.list = []wire.Note{{Kind: wire.Instructions, Text: "be kind\nrule " + is, N: 1}}
}

func (n *noted) heard() (list []string) {
	b, _ := os.ReadFile(n.file())
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if s, err := strconv.Unquote(l); err == nil {
			list = append(list, s)
		}
	}
	return list
}

func (n *noted) command(kind, id, text string) wire.Command {
	return wire.Command{Type: kind, Session: n.name, ID: id, Folder: filepath.Join(n.dir, "work"), Place: wire.Direct, Account: n.who, Agent: n.talk, Room: n.room, Text: text}
}

// gives hands a message to the app, until the agent has it or it waits in line.
func (n *noted) gives(kind, text string) (id string) {
	n.t.Helper()
	id = strings.Fields(text + " x")[0]
	n.a.do(n.t.Context(), n.command(kind, id, text))
	eventually(n.t, text+" is on its way", func() bool { return len(n.a.preparing()) == 0 })
	return kind + ":" + id
}

// rests waits until the agent has nothing to do.
func (n *noted) rests() {
	n.t.Helper()
	eventually(n.t, "the turns are over", func() bool { return !n.a.opt.Agent.Working(n.name) })
	n.talk = "talk"
}

func (n *noted) goes() {
	n.t.Helper()
	n.does(".goes")
}

// says gives a message and waits for its end.
func (n *noted) says(text string) {
	n.t.Helper()
	n.gives(wire.User, text)
	n.rests()
}

func (n *noted) summary() {
	n.t.Helper()
	n.gives(wire.Compact, "")
	n.rests()
	n.a.mu.Lock()
	clear(n.a.taken) // so that the next one can have the same name
	n.a.mu.Unlock()
}

const (
	noNews  = "nothing"
	allNews = "all of it"
)

// got checks what news came with the only message that begins with this: from one rule to
// another as "one>two", all of the notes, or nothing.
func (n *noted) got(text, want string) {
	n.t.Helper()
	var all []string
	eventually(n.t, "the agent hears "+text, func() bool {
		all = slices.DeleteFunc(n.heard(), func(s string) bool { return !strings.Contains(s, text+" (") })
		return len(all) > 0
	})
	if len(all) > 1 {
		n.t.Errorf("%s came %d times", text, len(all))
	}
	news, _, is := strings.Cut(all[0], text+" (")
	ok := news == ""
	if from, to, one := strings.Cut(want, ">"); one {
		ok = strings.Contains(news, "- rule "+from+"\n+ rule "+to+"\n") && strings.Count(news, "rule ") == 2 && !strings.Contains(news, "propose_note")
	} else if want == allNews {
		ok = strings.Contains(news, "instead of what you got before") && strings.Contains(news, "propose_note") && strings.Count(news, "The user changed") == 1
	}
	if !is || !ok {
		n.t.Errorf("%s: want %s, got %q", text, want, news)
	}
}

// A session under way hears of each change in its notes, also when a message or a part
// of the conversation gets lost, and not with every message.
func TestNoNewsOfNotesGetsLost(t *testing.T) {
	for what, does := range map[string]func(n *noted){
		"a summary": func(n *noted) {
			n.says("a (ends)")
			n.summary()
			n.says("b (ends)")
			n.got("b", noNews)
			n.rules("two")
			n.says("c (ends)")
			n.got("c", "one>two")
			n.says("d (ends)")
			n.got("d", noNews)
			for _, next := range []string{"e", "f"} { // each summary takes it away
				n.summary()
				n.says(next + " (ends)")
				n.got(next, "one>two")
				n.says(next + next + " (ends)")
				n.got(next+next, noNews)
			}
		},
		"a summary in the turn with the news": func(n *noted) {
			n.says("a (ends)")
			n.rules("two")
			n.says("b (packs)")
			n.got("b", "one>two")
			n.says("c (ends)")
			n.got("c", "one>two")
			n.says("d (ends)")
			n.got("d", noNews)
		},
		"a summary that failed": func(n *noted) {
			n.says("a (ends)")
			n.rules("two")
			n.says("b (ends)")
			os.WriteFile(n.file()+".fails", nil, 0o600)
			n.summary()
			n.says("c (ends)")
			n.got("c", "one>two") // once more, because nobody knows what is left of it
			n.says("d (ends)")
			n.got("d", noNews)
		},
		"a summary whose agent ends before it tells of it": func(n *noted) {
			n.says("a (ends)")
			n.rules("two")
			os.WriteFile(n.file()+".ends", nil, 0o600)
			n.room = &wire.Room{Limit: 1000} // so Workmate itself wants one after this turn
			n.says("b (fills)")
			host := n.a.opt.Agent
			eventually(n.t, "the agent is gone", func() bool { return host.Busy()+host.Idle() == 0 && len(host.Memory()) == 0 })
			n.says("c (ends)")
			n.got("c", "one>two")
			n.says("d (ends)")
			n.got("d", noNews)
		},
		"a change after a summary": func(n *noted) { // the summary can still tell of the rule that went
			n.says("a (ends)")
			n.rules("two")
			n.says("b (ends)")
			n.summary()
			n.rules("one")
			n.says("c (ends)")
			n.got("c", allNews)
			n.says("d (ends)")
			n.got("d", noNews)
		},
		"news waits while a summary is asked for": func(n *noted) {
			n.says("a (ends)")
			n.rules("two")
			n.summary()
			if list := n.heard(); list[len(list)-1] != "/compact" {
				n.t.Errorf("the summary was asked for with %q", list[len(list)-1])
			}
			n.says("b (ends)")
			n.got("b", "one>two")
		},
		"taken back behind a turn": func(n *noted) {
			n.gives(wire.User, "a (waits)")
			n.got("a", noNews)
			n.talk = "talk"
			n.rules("two")
			n.a.halt("s", n.gives(wire.User, "b (ends)"))
			n.goes()
			n.rests()
			n.says("c (ends)")
			n.got("c", "one>two")
		},
		"taken back during an update": func(n *noted) {
			n.says("a (ends)")
			n.a.opt.Agent.Pause()
			n.rules("two")
			n.gives(wire.User, "b (ends)")
			n.a.halt("s")
			n.a.opt.Agent.Lift()
			n.says("c (ends)")
			n.got("c", "one>two")
		},
		"refused at its turn": func(n *noted) {
			n.gives(wire.User, "a (waits)")
			n.got("a", noNews)
			n.talk = "talk"
			n.rules("two")
			n.gives(wire.User, "b (ends)")
			may := n.a.Config().Folders
			n.a.keep(func(c *Config) {
				c.Folders = rights.Clone(c.Folders)
				c.Folders[0].Who["c"] = wire.Rule{Use: wire.No}
			})
			n.goes()
			eventually(n.t, "it does not begin", func() bool { return len(n.a.opt.Agent.Live()) == 0 })
			n.a.keep(func(c *Config) { c.Folders = may })
			n.says("c (ends)")
			n.got("c", "one>two")
		},
		"a wake": func(n *noted) {
			n.says("a (ends)")
			n.rules("two")
			if err := n.a.wake(n.t.Context(), n.command(wire.User, "", "about it")); err != nil {
				n.t.Fatal(err)
			}
			n.says("b (ends)")
			n.got("b", "one>two")
		},
		"the app closes": func(n *noted) {
			n.gives(wire.User, "a (waits)")
			n.got("a", noNews)
			n.talk = "talk"
			n.rules("two")
			n.gives(wire.User, "b (ends)")
			n.stop()
			n.boot()
			n.says("b (ends)") // the server sends it again
			n.got("b", "one>two")
		},
		"the app closes in the turn with the news": func(n *noted) {
			n.says("a (ends)")
			n.rules("two")
			n.gives(wire.User, "b (waits)")
			n.got("b", "one>two")
			n.stop()
			n.boot()
			n.says("c (ends)")
			n.got("c", allNews)
		},
		"two behind a turn": func(n *noted) {
			n.gives(wire.User, "a (waits)")
			n.got("a", noNews)
			n.talk = "talk"
			n.rules("two")
			n.gives(wire.User, "b (ends)")
			n.rules("three")
			n.gives(wire.User, "c (ends)")
			n.gives(wire.User, "d (ends)")
			n.rules("one")
			n.gives(wire.User, "e (ends)")
			n.goes()
			n.rests()
			n.got("b", "one>two")
			n.got("c", "two>three")
			n.got("d", noNews)
			n.got("e", "three>one")
		},
		"a conversation without its name yet": func(n *noted) {
			n.gives(wire.User, "a (waits)")
			n.got("a", noNews)
			n.rules("two")
			n.gives(wire.User, "b (ends)")
			n.goes()
			n.rests()
			n.got("b", "one>two")
		},
		"a turn that broke": func(n *noted) {
			n.says("a (ends)")
			n.rules("two")
			n.says("b (breaks)")
			n.says("c (dies)")
			n.says("d (ends)")
			for _, next := range []string{"c", "d"} {
				n.got(next, allNews)
			}
			n.says("e (ends)")
			n.got("e", noNews)
		},
	} {
		for _, kind := range []string{wire.Claude, wire.OpenAI} {
			t.Run(what+", "+kind, func(t *testing.T) { does(newNoted(t, kind)) })
		}
	}
}

// A session from before the app kept what a conversation began with goes on as it did, and
// gets all of its notes after a summary, once.
func TestNotesOfASessionFromBefore(t *testing.T) {
	n := newNoted(t, wire.Claude)
	n.says("a (ends)")
	n.a.works.change("s", func(w *work) { w.First = nil })
	n.says("b (ends)")
	n.got("b", noNews)
	n.summary()
	n.says("c (ends)")
	n.got("c", allNews)
	n.says("d (ends)")
	n.got("d", noNews)
	n.rules("two")
	n.says("e (packs)")
	n.got("e", "one>two")
	n.says("f (ends)")
	n.got("f", allNews)
}

// Each account of a session has a conversation of its own. News for it only goes by what
// that one got, whatever another account got meanwhile, and names no note that is not for it.
func TestNotesOfTwoAccounts(t *testing.T) {
	for _, kind := range []string{wire.Claude, wire.OpenAI} {
		t.Run(kind, func(t *testing.T) {
			n := newNoted(t, kind)
			rules := func(is string) {
				n.rules(is)
				n.mu.Lock()
				defer n.mu.Unlock()
				for _, only := range []string{"claude", "chatgpt"} {
					n.list = append(n.list, wire.Note{Kind: wire.Skill, Name: "for-" + only, About: only + " does it " + is, Text: "how", Models: []string{only}, N: 2})
				}
			}
			says := func(text, want string) {
				t.Helper()
				n.says(text + " (ends)")
				n.got(text, want)
				for _, s := range n.heard() {
					if strings.Contains(s, text+" (") && strings.Contains(s, map[bool]string{true: "chatgpt", false: "claude"}[(n.who == "c") == (kind == wire.Claude)]) {
						t.Errorf("%s names what is not for its account: %q", text, s)
					}
				}
			}
			rules("one")
			says("a1", noNews)
			rules("two")
			says("a2", "one>two")

			// The other one ends before it has a conversation, so the first goes on in its own.
			flag := n.file() + ".unnamed"
			if err := os.WriteFile(flag, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			n.who, n.talk = "o", ""
			n.says("o1 (ends)")
			if !gone(flag) {
				t.Fatal("the flag is not there")
			}
			n.who = "c"
			says("a3", noNews)
			n.summary()
			says("a4", "one>two")
			says("a5", noNews)

			// Now it does begin one.
			n.who, n.talk = "o", ""
			says("o2", noNews)
			rules("three")
			says("o3", "two>three")
			n.summary()
			says("o4", "two>three")

			// And then the first one begins another.
			n.who, n.talk = "c", ""
			says("a6", noNews)
			n.summary()
			says("a7", noNews)
			rules("four")
			says("a8", "three>four")
			n.summary()
			says("a9", "three>four")
			says("a10", noNews)
		})
	}
}

// A new conversation of the same account has nothing of the one before it.
func TestNotesOfANewConversation(t *testing.T) {
	n := newNoted(t, wire.Claude)
	n.says("a (ends)")
	n.rules("two")
	n.says("b (ends)")
	n.summary()
	n.stop()
	n.boot() // else its agent is known to have one
	n.talk = ""
	n.says("c (ends)")
	n.got("c", noNews)
	n.summary()
	n.says("d (ends)")
	n.got("d", noNews)
	n.rules("three")
	n.says("e (ends)")
	n.got("e", "two>three")
	n.summary()
	n.says("f (ends)")
	n.got("f", "two>three")
}

// The folder of this session went to another name on another computer, with its notes. The
// session goes on, and hears at its next turn what does not count here any more.
func TestASessionHearsThatItsNotesWentAlong(t *testing.T) {
	n := newNoted(t, wire.Claude)
	has := func(list ...wire.Note) {
		n.mu.Lock()
		defer n.mu.Unlock()
		n.list = append([]wire.Note{{Kind: wire.Instructions, Text: "for everybody", N: 1}}, list...)
	}
	own, colour := wire.Note{Kind: wire.Instructions, Folder: "work", Text: "only in this one", N: 2}, wire.Note{Kind: wire.MemoryNote, Folder: "work", Name: "colour", About: "the colour", Text: "blue", N: 3}
	has(own, colour)
	n.says("a (ends)")
	n.got("a", noNews)
	went := func(x wire.Note, at int64) wire.Note {
		return wire.Note{Kind: x.Kind, Folder: x.Folder, Name: x.Name, N: at, Gone: true, Moved: "store"}
	}
	has(went(own, 4), went(colour, 5))
	n.says("b (ends)")
	heard := n.heard()
	news, _, _ := strings.Cut(heard[len(heard)-1], "b (ends)")
	if !strings.Contains(news, "- only in this one") || !strings.Contains(news, "the colour") || strings.Contains(news, "for everybody\n+") || strings.Contains(news, "- for everybody") {
		t.Errorf("it heard %q", news)
	}
	n.says("c (ends)")
	n.got("c", noNews)
	// Back again, before its next turn: what it had counts once more.
	own.N, colour.N = 6, 7
	has(own, colour)
	n.says("d (ends)")
	heard = n.heard()
	if news, _, _ = strings.Cut(heard[len(heard)-1], "d (ends)"); !strings.Contains(news, "+ only in this one") {
		t.Errorf("it heard %q", news)
	}
}
