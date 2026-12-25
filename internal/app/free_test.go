package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// levels sets the rights of the account of the session in a folder.
func levels(t *testing.T, a *App, dir string, to map[string]string) {
	t.Helper()
	for what, level := range to {
		if err := a.Change("me", true, false, wire.Change{Folder: dir, Account: "o", What: what, To: level}); err != nil {
			t.Fatal(err)
		}
	}
}

// With all commands directly on the computer let go, nothing asks but what
// makes rights wider or sends work out without a yes.
func TestAllCommandsMeansAll(t *testing.T) {
	a, dir, _ := direct(t)
	home := filepath.Dir(dir)
	levels(t, a, dir, map[string]string{wire.Write: wire.Yes, wire.Run: wire.Yes, wire.Net: wire.Yes, wire.Push: wire.Yes})
	gitIn(t, dir, "init", "-q", "-b", "x")
	key := put1(t, filepath.Join(home, ".ssh", "id"), "x")
	outside := put1(t, filepath.Join(home, "elsewhere", "x.txt"), "x")
	shutOut := put1(t, filepath.Join(home, "shut", "x.txt"), "x")
	careful := put1(t, filepath.Join(home, "careful", "x.txt"), "x")
	deeper := put1(t, filepath.Join(dir, "deeper", "x.txt"), "x")
	for path, use := range map[string]string{shutOut: wire.No, careful: wire.Asks, deeper: wire.Asks} {
		at := filepath.Dir(filepath.FromSlash(path))
		a.LinkFolder(at)
		levels(t, a, at, map[string]string{wire.Who: use})
	}
	run := func(c string) agent.Action { return agent.Action{What: wire.Run, Command: c} }
	power := func(c string) agent.Action { return agent.Action{What: wire.Run, Command: c, Power: true} }
	file := func(what, path string) agent.Action {
		return agent.Action{What: what, Paths: []string{filepath.FromSlash(path)}}
	}
	for _, x := range []struct {
		what    string
		act     agent.Action
		off, on string
	}{
		{"a command", run("./anything $(x)"), wire.Asks, wire.Yes},
		{"a merge", run("gh pr merge 3"), wire.Asks, wire.Asks},
		{"a merge in PowerShell", power("gh pr merge 3 --squash"), wire.Asks, wire.Asks},
		{"a closed place", run("cat ~/.ssh/id"), wire.Asks, wire.Yes},
		{"a closed place by its path", run("cat " + key), wire.Asks, wire.Yes},
		{"a push", run("git push"), wire.Asks, wire.Yes},
		{"a push by force", run("git push --force"), wire.Asks, wire.Yes},
		{"deleting", run("rm -rf " + slash(home, "elsewhere")), wire.Asks, wire.Yes},
		{"the network, for a command of Codex", agent.Action{What: "network"}, wire.Asks, wire.Yes},
		{"writing outside", file(wire.Write, outside), wire.Asks, wire.Yes},
		{"a new file outside", file(wire.Write, slash(home, "elsewhere", "new", "x")), wire.Asks, wire.Yes},
		{"reading outside", file("Read", outside), wire.No, wire.Yes},
		{"searching outside", file("Grep", slash(home, "elsewhere")), wire.No, wire.Yes},
		{"a pattern that goes elsewhere", agent.Action{What: "Glob", Far: filepath.Join(home, "elsewhere")}, wire.Asks, wire.Yes},
		{"a pattern that goes to a closed place", agent.Action{What: "Glob", Far: filepath.Join(home, ".ssh")}, wire.Asks, wire.No},
		{"writing a sign-in", file(wire.Write, key), wire.No, wire.No},
		{"reading a sign-in", file("Read", key), wire.No, wire.No},
		{"searching where sign-ins are", file("Grep", home), wire.No, wire.No},
		{"writing in a folder that refuses it", file(wire.Write, shutOut), wire.No, wire.No},
		{"reading in a folder that refuses it", file("Read", shutOut), wire.No, wire.No},
		{"writing in a folder that asks", file(wire.Write, careful), wire.Asks, wire.Asks},
		{"reading in a folder that asks", file("Read", careful), wire.No, wire.No},
		{"writing in a deeper folder that asks", file(wire.Write, deeper), wire.Asks, wire.Asks},
		{"reading in a deeper folder that asks", file("Read", deeper), wire.No, wire.No},
		{"a tool of a service", agent.Action{What: "mcp__chat__send"}, wire.Asks, wire.Asks},
	} {
		for _, on := range []bool{false, true} {
			to, want := wire.No, x.off
			if on {
				to, want = wire.Yes, x.on
			}
			if err := a.Change("me", true, false, always(dir, kinds.Any, to)); err != nil {
				t.Fatal(err)
			}
			if got := a.decide("s", x.act); got != want {
				t.Errorf("%s, with the switch %v: %s, want %s", x.what, on, got, want)
			}
		}
	}
	// It is on now. The tool of Workmate to read goes by the same.
	reads := func(path string) (string, bool) {
		in, _ := json.Marshal(map[string]string{"path": filepath.FromSlash(path), "reason": "x"})
		got := a.call("s", "read_outside", in)
		return got.Text, got.OK
	}
	if text, ok := reads(outside); !ok || text != "x" {
		t.Errorf("read_outside: %s", text)
	}
	if len(a.works.get("s").Reads) > 0 {
		t.Error("it may still read there when the switch is off again")
	}
	for _, p := range []string{key, shutOut, careful} { // for the last one there is nobody to ask
		if text, ok := reads(p); ok {
			t.Errorf("read_outside %s: %s", p, text)
		}
	}
	a.Change("me", true, false, always(dir, kinds.Any, wire.No))
	if text, ok := reads(outside); ok {
		t.Errorf("read_outside without the switch: %s", text)
	}
}

// Nothing got wider than that: not what is on no, not a folder that is only on
// this computer, not another place, and not the rights themselves.
func TestAllCommandsGivesNoOtherRights(t *testing.T) {
	a, dir, run := direct(t)
	if err := a.Change("phone", false, false, always(dir, kinds.Any, wire.Yes)); err != errWider {
		t.Errorf("the switch from a phone: %v", err)
	}
	if err := a.Change("me", true, false, append(onward(dir), always(dir, kinds.Any, wire.Yes))...); err != nil {
		t.Fatal(err)
	}
	expect := func(what string, want map[string]string) {
		t.Helper()
		for c, want := range want {
			if got := run(c); got != want {
				t.Errorf("%s: %s: %s, want %s", what, c, got, want)
			}
		}
	}
	levels(t, a, dir, map[string]string{wire.Push: wire.Asks})
	expect("pushing on ask", map[string]string{"git push": wire.Asks, "gh pr merge 3": wire.Asks, "git status": wire.Asks})
	levels(t, a, dir, map[string]string{wire.Push: wire.No})
	expect("pushing on no", map[string]string{"git push": wire.No, "gh pr merge 3": wire.No, "git status": wire.Yes, "git status; echo push": wire.Yes})
	levels(t, a, dir, map[string]string{wire.Push: wire.Yes})
	outside := filepath.Join(filepath.Dir(dir), "x")
	writes := agent.Action{What: wire.Write, Paths: []string{outside}}
	for _, what := range []string{wire.Run, wire.Write} {
		for _, level := range []string{wire.Asks, wire.No} {
			levels(t, a, dir, map[string]string{what: level})
			expect(what+" on "+level, map[string]string{"ls $x": level})
			if got := a.decide("s", writes); got == wire.Yes {
				t.Errorf("%s on %s: it writes outside", what, level)
			}
		}
		levels(t, a, dir, map[string]string{what: wire.Yes})
	}
	a.Change("me", true, false, wire.Change{Folder: dir, What: wire.Local, To: wire.Yes})
	expect("only on this computer", map[string]string{"git push": wire.No, "gh pr merge 3": wire.No, "gh pr view 3": wire.No, "ls $x": wire.Yes})
	a.Change("me", true, false, wire.Change{Folder: dir, What: wire.Local, To: wire.No})

	// A deeper folder with rules of its own does not have the switch.
	inner := folder(t, dir, "inner")
	a.LinkFolder(inner)
	if err := a.Change("me", true, false, always(inner, kinds.Any, wire.No)); err != nil {
		t.Fatal(err)
	}
	a.works.change("in", func(w *work) { *w = work{Folder: inner, Account: "o", Place: wire.Direct} })
	if got := a.decide("in", agent.Action{What: wire.Run, Command: "ls $x"}); got == wire.Yes {
		t.Error("the switch counts in a deeper folder with rules of its own")
	}
	// A session from when there was a sandbox has no such thing.
	a.works.change("box", func(w *work) { *w = work{Folder: dir, Account: "o", Place: wire.Sandbox} })
	if a.free(a.works.get("box")) {
		t.Error("the switch counts for a session from the sandbox")
	}
	// No agent is there to pass a question on, so what asks is refused.
	wrote := notesServer(t, a, nil)
	before, _ := json.Marshal(a.Config().Folders)
	for tool, in := range map[string]string{
		"propose_setup": `{"reason":"x","changes":[{"what":"push","to":"no"}]}`,
		"propose_note":  `{"kind":"instructions","text":"x","reason":"x"}`,
	} {
		if got := a.call("s", tool, json.RawMessage(in)); got.OK || !strings.Contains(got.Text, "Nobody could be asked") {
			t.Errorf("%s: %s", tool, got.Text)
		}
	}
	for _, kind := range []string{wire.Skill, wire.MemoryNote} {
		if got := a.call("s", "propose_note", json.RawMessage(`{"kind":"`+kind+`","name":"x","about":"x","text":"x","reason":"x"}`)); got.OK || !strings.Contains(got.Text, "Nobody could be asked") {
			t.Errorf("a %s: %s", kind, got.Text)
		}
	}
	if len(*wrote) > 0 {
		t.Errorf("notes were written: %+v", *wrote)
	}
	if after, _ := json.Marshal(a.Config().Folders); string(after) != string(before) {
		t.Errorf("the rights changed: %s", after)
	}
	if got := a.decide("s", agent.Action{What: wire.Write, Paths: []string{filepath.Join(a.opt.Dir, "config.json")}}); got != wire.No {
		t.Errorf("it writes the rights itself: %s", got)
	}
}

// The merge tool goes on without a question where pushing is on yes, for the
// session and in the folder of the pull request.
func TestMergingWithAllCommands(t *testing.T) {
	a, dir, _ := direct(t)
	inner := folder(t, dir, "inner")
	a.LinkFolder(inner)
	merged, where := 0, dir
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/app/lead":
			json.NewEncoder(w).Encode(wire.Led{Folder: where})
		case r.Method == http.MethodPut && r.URL.Path == "/repos/me/shop/pulls/7/merge":
			merged++
			io.WriteString(w, `{"merged":true}`)
		case r.URL.Path == "/repos/me/shop/pulls/7":
			io.WriteString(w, `{"title":"x","state":"open","head":{"ref":"x","sha":"abc"},"base":{"ref":"main"}}`)
		default:
			io.WriteString(w, `{}`)
		}
	}))
	defer hs.Close()
	a.opt.Client = hs.Client()
	a.keep(func(c *Config) { c.Server = strings.TrimPrefix(hs.URL, "http://") })
	a.opt.GitHub = &github.Client{URL: hs.URL, Token: func(context.Context) (string, error) { return "x", nil }}
	let(t, a, wire.Change{Folder: dir, What: wire.Always, Allow: "land me/shop", To: wire.Yes})
	levels(t, a, dir, map[string]string{wire.Net: wire.Yes})
	for _, x := range []struct {
		what, folder        string
		on, onInner         bool
		push, pushIn, place string
		goes                bool
	}{
		{"off", dir, false, false, wire.Yes, wire.Yes, wire.Direct, false},
		{"on", dir, true, false, wire.Yes, wire.Yes, wire.Direct, true},
		{"pushing asks", dir, true, true, wire.Asks, wire.Yes, wire.Direct, false},
		{"pushing never", dir, true, true, wire.No, wire.Yes, wire.Direct, false},
		{"a session from the sandbox", dir, true, true, wire.Yes, wire.Yes, wire.Sandbox, false},
		{"a deeper folder without the switch", inner, true, false, wire.Yes, wire.Yes, wire.Direct, false},
		{"a deeper folder where pushing asks", inner, true, true, wire.Yes, wire.Asks, wire.Direct, false},
		{"a deeper folder with both", inner, true, true, wire.Yes, wire.Yes, wire.Direct, true},
	} {
		where, merged = x.folder, 0
		for at, on := range map[string]bool{dir: x.on, inner: x.onInner} {
			to := wire.No
			if on {
				to = wire.Yes
			}
			if err := a.Change("me", true, false, always(at, kinds.Any, to)); err != nil {
				t.Fatal(err)
			}
		}
		levels(t, a, dir, map[string]string{wire.Push: x.push})
		levels(t, a, inner, map[string]string{wire.Push: x.pushIn, wire.Who: wire.Yes})
		a.works.change("s", func(w *work) { w.Place = x.place })
		text, ok := a.merge("s", json.RawMessage(`{"repo":"me/shop","number":7}`))
		if ok != x.goes || (merged == 1) != x.goes { // a question has nobody to answer it
			t.Errorf("%s: %s, merged %d", x.what, text, merged)
		}
	}
	// Workmate itself says what is there, whatever was let go.
	if _, err := os.Stat(filepath.Join(a.opt.Dir, "config.json")); err != nil {
		t.Fatal(err)
	}
}
