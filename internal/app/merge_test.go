package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/wire"
)

// A manager merges with the limits of a coordinator, and one that a coordinator
// started also with those of that one. Nobody is there to answer a question here.
func TestAManagerMergesWithTheLimitsOfACoordinator(t *testing.T) {
	a, dir := hasAll(t)
	inner := folder(t, dir, "inner")
	a.LinkFolder(inner)
	land := func(to string) wire.Change {
		return wire.Change{Folder: dir, What: wire.Always, Allow: "land me/shop", To: to}
	}
	push := func(in, account, to string) wire.Change {
		return wire.Change{Folder: in, Account: account, What: wire.Push, To: to}
	}
	let(t, a, slices.Concat(all(dir, "c"), all(inner, "o"), all(inner, "c"), []wire.Change{land(wire.Yes)})...)
	whole, _ := json.Marshal(a.Config().Folders)
	a.works.change("s", func(w *work) { *w = work{Folder: dir, Account: "o", Place: wire.Direct} })
	a.works.change("boss", func(w *work) { *w = work{Folder: dir, Account: "c", Place: wire.Direct, Role: wire.Coordinator} })

	var asked []wire.SupervisorAsk
	var found wire.SupervisorAnswer
	refuses, merged := "", 0
	answer := trip(func(r *http.Request) (*http.Response, error) {
		code, says := http.StatusOK, `{}`
		switch {
		case r.URL.Path == "/api/app/lead":
			var q wire.SupervisorAsk
			json.NewDecoder(r.Body).Decode(&q)
			asked = append(asked, q)
			b, _ := json.Marshal(found)
			if says = string(b); refuses != "" {
				code, says = http.StatusBadRequest, refuses+"\n"
			}
		case r.Method == http.MethodPut && r.URL.Path == "/repos/me/shop/pulls/7/merge":
			merged++
			says = `{"merged":true}`
		case r.URL.Path == "/repos/me/shop/pulls/7":
			says = `{"title":"x","state":"open","head":{"ref":"x","sha":"abc"},"base":{"ref":"main"}}`
		}
		return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(says)), Request: r}, nil
	})
	was := http.DefaultClient.Transport
	http.DefaultClient.Transport = answer // the way to GitHub
	t.Cleanup(func() { http.DefaultClient.Transport = was })
	a.opt.Client.Transport = answer
	a.keep(func(c *Config) { c.Server = "server" })
	a.opt.GitHub = &github.Client{URL: "http://github.test", Token: func(context.Context) (string, error) { return "x", nil }}

	const asks, never = "did not approve", "this account may not push"
	both, manager := []string{wire.Coordinator, wire.Manager}, []string{wire.Manager}
	for _, x := range []struct {
		what    string
		roles   []string
		change  []wire.Change
		over    string
		in      string // dir if empty
		refuses string
		says    string
	}{
		{what: "with all rights", roles: both, says: "Merged"},
		{what: "without always for the project", roles: both, change: []wire.Change{land(wire.No)}, says: asks},
		{what: "where pushing asks", roles: both, change: []wire.Change{push(dir, "o", wire.Asks)}, says: asks},
		{what: "where pushing is never", roles: both, change: []wire.Change{push(dir, "o", wire.No)}, says: never},
		{what: "a deeper folder that asks", roles: both, change: []wire.Change{push(inner, "o", wire.Asks)}, in: inner, says: asks},
		{what: "a deeper folder with never", roles: both, change: []wire.Change{push(inner, "o", wire.No)}, in: inner, says: never},
		{what: "a folder that stays on this computer", roles: both, change: []wire.Change{{Folder: dir, What: wire.Local, To: wire.Yes}}, says: never},
		{what: "what the server refuses", roles: both, refuses: "no session under this one has that pull request", says: "no session under this one"},

		{what: "under a coordinator", roles: manager, over: "boss", says: "Merged"},
		{what: "its coordinator has to ask", roles: manager, change: []wire.Change{push(dir, "c", wire.Asks)}, over: "boss", says: asks},
		{what: "its coordinator may never", roles: manager, change: []wire.Change{push(dir, "c", wire.No)}, over: "boss", says: "the coordinator that started this session may not push"},
		{what: "its coordinator has to ask in a deeper folder", roles: manager, change: []wire.Change{push(inner, "c", wire.Asks)}, over: "boss", in: inner, says: asks},
		{what: "a coordinator that this computer does not know", roles: manager, over: "nobody", says: "the coordinator that started this session may not push"},
		{what: "an older server", roles: manager, refuses: "there is no such session under this one", says: "server is older"},
		{what: "an ordinary session", roles: []string{""}, says: "only a coordinator or a manager"},
	} {
		for _, role := range x.roles {
			a.keep(func(c *Config) {
				c.Folders = nil
				json.Unmarshal(whole, &c.Folders)
			})
			if len(x.change) > 0 {
				let(t, a, x.change...)
			}
			a.works.change("s", func(w *work) { w.Role = role })
			asked, merged, refuses, found = nil, 0, x.refuses, wire.SupervisorAnswer{Folder: dir, Over: x.over}
			if x.in != "" {
				found.Folder = x.in
			}
			text, ok := a.supervise("s", "merge_pull_request", json.RawMessage(`{"repo":"me/shop","number":7}`))
			if goes := x.says == "Merged"; !strings.Contains(text, x.says) || ok != goes || (merged == 1) != goes {
				t.Errorf("%s, a session with the role %q: %s, merged %d", x.what, role, text, merged)
			}
			want := map[string]string{wire.Coordinator: "pr", wire.Manager: "merge"}[role]
			if (len(asked) == 0) != (want == "") || slices.ContainsFunc(asked, func(q wire.SupervisorAsk) bool { return q.Do != want || q.Session != "s" || q.Commit != "abc" }) {
				t.Errorf("%s, a session with the role %q asked the server %+v", x.what, role, asked)
			}
		}
	}
}

// Without the word of the user in its task a manager merges nothing, and it hears that.
func TestAManagerHearsWhenItMayMerge(t *testing.T) {
	for role, says := range map[string]string{wire.Coordinator: "when the user asks for it", wire.Manager: "when your task, or the user, says that you may merge"} {
		list := roleTools(role)
		i := slices.IndexFunc(list, func(x agent.Tool) bool { return x.Name == "merge_pull_request" })
		if i < 0 {
			t.Errorf("a %s has no tool to merge", role)
		} else if !strings.Contains(list[i].Description, says) {
			t.Errorf("the tool of a %s: %s", role, list[i].Description)
		}
	}
	if !strings.Contains(roleNote(wire.Manager), "only when your task says that you may merge") {
		t.Error("the text on the role does not say it")
	}
	if !strings.Contains(roleNote(wire.Coordinator), "Say in its task that it may merge only if the user said so") {
		t.Error("a coordinator does not hear when it may pass that on")
	}
}

// A model that waits for checks itself is woken for each of them, so it hears when to let
// Workmate wait, and that it hears the end.
func TestTheToolSaysWhenToLetItWait(t *testing.T) {
	for _, role := range []string{wire.Coordinator, wire.Manager} {
		list := roleTools(role)
		x := list[slices.IndexFunc(list, func(x agent.Tool) bool { return x.Name == "merge_pull_request" })]
		for _, says := range []string{"While its checks still run, use when green and then end your turn", "you get a message", "If they passed already, use now"} {
			if !strings.Contains(x.Description, says) {
				t.Errorf("the tool of a %s does not say %q: %s", role, says, x.Description)
			}
		}
		when, _ := x.Input["properties"].(map[string]any)["when"].(map[string]any)
		if got, _ := when["enum"].([]string); !slices.Equal(got, []string{"now", "green", "cancel"}) {
			t.Errorf("when of a %s: %+v", role, when)
		}
		if slices.Contains(x.Input["required"].([]string), "when") {
			t.Errorf("a %s has to say when", role)
		}
	}
	if !strings.Contains(roleNote(wire.Manager), "While its checks still run, merge with when green and end your turn: you get a message when it was merged, or why not.") {
		t.Error("the text on the role of a manager does not say it")
	}
}

// The role comes with a message, because the tool to merge goes by it.
func TestTheRoleStaysWithTheSession(t *testing.T) {
	a, home := newApp(t)
	a.opt.Agent.Claude = filepath.Join(home, "there-is-none")
	dir := folder(t, home, "work")
	a.LinkFolder(dir)
	let(t, a, wire.Change{Folder: dir, Account: "c", What: wire.Who, To: wire.Yes}) // or it waits for a person
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	for _, role := range []string{wire.Manager, wire.Coordinator, ""} {
		c := wire.Command{Session: "s" + role, Role: role, Folder: dir, Account: "c", Place: wire.Direct}
		a.prepare(ctx, c, agent.Job{Session: c.Session})
		a.works.pending.Wait()
		if w := a.works.get(c.Session); w.Role != role || w.Folder != dir {
			t.Errorf("a session with the role %q has %+v", role, w)
		}
	}
}
