package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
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
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var c wire.NoteChange
			json.NewDecoder(r.Body).Decode(&c)
			*wrote = append(*wrote, c)
		}
		json.NewEncoder(w).Encode(list)
	}))
	t.Cleanup(s.Close)
	a.keep(func(c *Config) { c.Server = strings.TrimPrefix(s.URL, "http://") })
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
	text, told, err := a.withNotes(t.Context(), c, &job)
	if err != nil || text != "go" || !strings.Contains(job.Notes, "house rules") || !strings.Contains(job.Notes, "colour") || strings.Contains(job.Notes, "for qwen") {
		t.Fatalf("%q %v\n%s", text, err, job.Notes)
	}
	told()
	c.Agent = "talk"
	if text, _, _ := a.withNotes(t.Context(), c, &job); text != "go" {
		t.Errorf("nothing changed: %q", text)
	}
	notesServer(t, a, []wire.Note{{Kind: wire.Instructions, Text: "new rules", N: 4}})
	if text, _, _ := a.withNotes(t.Context(), c, &job); !strings.Contains(text, "new rules") || !strings.HasSuffix(text, "go") {
		t.Errorf("after a change: %q", text)
	}
	if text, _, _ := a.withNotes(t.Context(), c, &job); !strings.Contains(text, "- house rules\n") || !strings.Contains(text, "+ new rules\n") || strings.Contains(text, "propose_note") {
		t.Errorf("it gets more than what changed: %q", text)
	}
	// Somebody changed what the app kept, or it is gone: all of it again.
	kept := filepath.Join(a.toldDir(), a.works.get("s").Told["c"])
	for _, what := range []string{"changed", "gone"} {
		err := os.WriteFile(kept, []byte("new rules"), 0o600)
		if what == "gone" {
			err = os.RemoveAll(a.toldDir())
		}
		if err != nil {
			t.Fatal(err)
		}
		if text, _, _ := a.withNotes(t.Context(), c, &job); !strings.Contains(text, "new rules") || !strings.Contains(text, "propose_note") {
			t.Errorf("%s: %q", what, text)
		}
	}
	// Notes that no session has any more do not stay on the disk.
	for range 2 {
		_, told, _ = a.withNotes(t.Context(), c, &job)
		told()
		notesServer(t, a, []wire.Note{{Kind: wire.Instructions, Text: "newer rules", N: 5}})
	}
	if list, _ := os.ReadDir(a.toldDir()); len(list) != 1 || list[0].Name() != a.works.get("s").Told["c"] {
		t.Errorf("kept: %v", list)
	}
	a.keep(func(c *Config) { c.Server = "127.0.0.1:1" })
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
	give := func(c wire.Command) (text, brief string, told func()) {
		t.Helper()
		c.Folder, c.Account, c.Model, c.Place = in, "c", "claude-opus-5-6", wire.Direct
		job := agent.Job{Account: a.Config().Accounts[0]}
		text, told, err := a.withNotes(t.Context(), c, &job)
		if err != nil {
			t.Fatal(err)
		}
		return text, job.Notes, told
	}
	const role = "You are the coordinator of this folder"
	text, brief, _ := give(wire.Command{Session: "s", Role: wire.Coordinator, Text: "go"})
	if text != "go" || !strings.HasPrefix(brief, role) || strings.Count(brief, role) != 1 {
		t.Errorf("without notes: %q\n%s", text, brief)
	}
	for x, says := range map[string]string{"": "", wire.Manager: "You are a manager in Workmate"} {
		if text, brief, _ := give(wire.Command{Session: "x" + x, Role: x, Text: "go"}); text != "go" || !strings.HasPrefix(brief, says) || strings.Contains(brief, role) || (x == "") != !strings.Contains(brief, "manager") {
			t.Errorf("a session with the role %q: %q\n%s", x, text, brief)
		}
	}

	// One that exists already, from before the text was there.
	a.works.change("old", func(w *work) { w.Told = map[string]string{"c": "something else"} })
	old := wire.Command{Session: "old", Role: wire.Coordinator, Agent: "talk", Text: "go"}
	text, _, told := give(old)
	if strings.Count(text, role) != 1 || !strings.HasSuffix(text, "go") {
		t.Errorf("one that exists already: %q", text)
	}
	told()
	if text, _, _ := give(old); text != "go" {
		t.Errorf("it gets it twice: %q", text)
	}

	// What the user wrote comes on top.
	notesServer(t, a, []wire.Note{{Kind: wire.Instructions, Text: "house rules", N: 1}, {Kind: wire.Skill, Name: wire.Coordinator, About: "leads", Text: "my own way", N: 2}})
	text, brief, _ = give(wire.Command{Session: "s", Role: wire.Coordinator, Text: "/coordinator go"})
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
		{"a manager", wire.Manager, "go", "", []wire.Note{skill}, 0, 1},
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
// sees what each of those is for from the start, and that of a manager its list.
func TestTheToolsOfACoordinatorAlwaysShow(t *testing.T) {
	has := map[string]bool{}
	for _, x := range leadTools(wire.Coordinator) {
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
	for _, x := range append(leadTools(wire.Manager), tools...) {
		if has[x.Name] = true; x.Always != (x.Name == keeping.Name) {
			t.Errorf("%s of a manager always shows: %v", x.Name, x.Always)
		}
	}
	names(roleNote(wire.Manager))
	if has["tell_step"] {
		t.Error("a manager has the tool for where work stands")
	}
}

// Only a coordinator can start a manager, and its tool says what does not make one:
// a model that only names one in the task gets an ordinary session.
func TestOnlyACoordinatorHasTheRole(t *testing.T) {
	for role, want := range map[string]bool{wire.Coordinator: true, wire.Manager: false} {
		for _, x := range leadTools(role) {
			if x.Name != "start_session" {
				continue
			}
			field, has := x.Input["properties"].(map[string]any)["role"].(map[string]any)
			if has != want || strings.Contains(x.Description, "Only role makes a manager") != want {
				t.Errorf("%s: %+v", role, x)
			}
			if want && !slices.Equal(field["enum"].([]string), []string{wire.Manager}) {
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
	var asked wire.Lead
	code, says := http.StatusOK, `{"text":"Kept."}`
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		asked = wire.Lead{}
		json.NewDecoder(r.Body).Decode(&asked)
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(says)), Request: r}, nil
	})
	const in = `{"session":"x","step":"review","with":["y"]}`
	if text, ok := a.lead("s", "tell_step", json.RawMessage(in)); !ok || text != "Kept." || asked.Do != "step" || asked.To != "x" || asked.Step != wire.WorkReview || !slices.Equal(asked.With, []string{"y"}) {
		t.Errorf("%v %q %+v", ok, text, asked)
	}
	// An older server knows nothing of it, and the work goes on without.
	code, says = http.StatusBadRequest, "unknown request\n"
	if text, ok := a.lead("s", "tell_step", json.RawMessage(in)); ok || !strings.Contains(text, "server is older") {
		t.Errorf("%v %q", ok, text)
	}
}

// What a coordinator keeps goes to the server as it is, and an older one says so plainly.
func TestACoordinatorKeeps(t *testing.T) {
	a, _ := newApp(t)
	a.keep(func(c *Config) { c.Server = "server" })
	var asked wire.Lead
	code, says := http.StatusOK, `{"text":"Kept."}`
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		asked = wire.Lead{}
		json.NewDecoder(r.Body).Decode(&asked)
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(says)), Request: r}, nil
	})
	for _, x := range []struct {
		tool, in string
		want     wire.Lead
	}{
		{"keep_state", `{"state":" at work:\n- the shop"}`, wire.Lead{Do: "state", Text: " at work:\n- the shop"}},
		{"keep_decision", `{"about":"the colour","words":"call it \"plum\"\n"}`, wire.Lead{Do: "decide", About: "the colour", Words: "call it \"plum\"\n"}},
		{"keep_decision", `{"done":"d3","why":"it is merged"}`, wire.Lead{Do: "decide", Done: "d3", Why: "it is merged"}},
	} {
		x.want.Session = "s"
		code, says = http.StatusOK, `{"text":"Kept."}`
		if text, ok := a.lead("s", x.tool, json.RawMessage(x.in)); !ok || text != "Kept." || !reflect.DeepEqual(asked, x.want) {
			t.Errorf("%s: %v %q %+v", x.tool, ok, text, asked)
		}
		code, says = http.StatusBadRequest, "there is no such session under this one\n"
		if text, ok := a.lead("s", x.tool, json.RawMessage(x.in)); ok || text != "The server is older than Workmate on this computer and does not keep this yet. Go on without it." {
			t.Errorf("%s: %v %q", x.tool, ok, text)
		}
		for role, want := range map[string]bool{wire.Coordinator: true, wire.Manager: false} {
			has := slices.ContainsFunc(leadTools(role), func(y agent.Tool) bool { return y.Name == x.tool })
			if has != want || strings.Contains(roleNote(role), x.tool) != want {
				t.Errorf("%s with the role %s: %v", x.tool, role, has)
			}
		}
	}
}

func TestACoordinatorLooksBack(t *testing.T) {
	a, _ := newApp(t)
	a.keep(func(c *Config) { c.Server = "server" })
	var asked wire.Lead
	code, says := http.StatusOK, `{"text":"#7, the user: plum"}`
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		asked = wire.Lead{}
		json.NewDecoder(r.Body).Decode(&asked)
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(says)), Request: r}, nil
	})
	if a.lead("s", "look_back", json.RawMessage(`{"open":true,"from":3}`)); !asked.Open || asked.From != 3 || asked.Find != "" {
		t.Errorf("%+v", asked)
	}
	const in = `{"find":"plum","from":7,"skip":12}`
	if text, ok := a.lead("s", "look_back", json.RawMessage(in)); !ok || text != "#7, the user: plum" || asked.Session != "s" || asked.Do != "back" || asked.Find != "plum" || asked.From != 7 || asked.Skip != 12 {
		t.Errorf("%v %q %+v", ok, text, asked)
	}
	// An older server looks for a session, and the work goes on without.
	code, says = http.StatusBadRequest, "there is no such session under this one\n"
	if text, ok := a.lead("s", "look_back", json.RawMessage(in)); ok || text != "The server is older than Workmate on this computer and cannot look back yet. Go on without it." {
		t.Errorf("%v %q", ok, text)
	}
	has := func(role string) bool {
		return slices.ContainsFunc(leadTools(role), func(x agent.Tool) bool { return x.Name == "look_back" })
	}
	if !has(wire.Coordinator) || has(wire.Manager) || !strings.Contains(roleNote(wire.Coordinator), "look_back") || strings.Contains(roleNote(wire.Manager), "look_back") {
		t.Error("the tool, or the line about it, is not only with a coordinator")
	}
}
