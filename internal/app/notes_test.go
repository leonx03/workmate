package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

func TestAFolderBeginsAsTheOneAroundIt(t *testing.T) {
	a, home := newApp(t)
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
		{Kind: wire.Subagent, Name: "explorer", About: "search", Text: "look", Effort: "low", N: 4},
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
	if len(job.Subagents) != 1 || job.Subagents[0] != (agent.Subagent{Name: "explorer", About: "search", Text: "look", Effort: "low"}) {
		t.Errorf("%+v", job.Subagents)
	}
	other := agent.Job{Account: agent.Account{ID: "o", Kind: wire.OpenAI}}
	if a.withNotes(t.Context(), c, &other); len(other.Subagents) > 0 || strings.Contains(other.Notes, "explorer") {
		t.Error("another model got a subagent of Claude")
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
	a.keep(func(c *Config) { c.Server = "127.0.0.1:1" })
	if _, _, err := a.withNotes(t.Context(), c, &job); err == nil {
		t.Error("it starts without the instructions, and does not tell")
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

func TestTheQuestionShowsTheEffort(t *testing.T) {
	was := wire.Note{Kind: wire.Subagent, Name: "x", About: "use", Text: "a", Effort: "low", N: 1}
	n := was
	n.Effort = "max"
	if _, detail := noteQuestion(was, n); !strings.Contains(detail, "Effort: low → max") {
		t.Error(detail)
	}
	if _, detail := noteQuestion(wire.Note{}, was); !strings.Contains(detail, "Effort: low\n") {
		t.Error(detail)
	}
}
