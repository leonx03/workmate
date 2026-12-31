package agent

import (
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// TestCodexTrustsNoFolder: a name that is in its settings twice makes Codex stop.
func TestCodexTrustsNoFolder(t *testing.T) {
	const untrusted = `={trust_level="untrusted"}`
	for name, x := range map[string]struct {
		j    Job
		want string
	}{
		"a folder without git":      {Job{Folder: "/home/me/shop"}, `projects={"/home/me/shop"` + untrusted + `}`},
		"linked to itself":          {Job{Folder: "/home/me/shop", Linked: "/home/me/shop"}, `projects={"/home/me/shop"` + untrusted + `}`},
		"a copy of a linked folder": {Job{Folder: "/copies/1", Linked: "/home/me/shop"}, `projects={"/copies/1"` + untrusted + `,"/home/me/shop"` + untrusted + `}`},
		"on Windows":                {Job{Folder: `C:\my "shop"`, Linked: `C:\my "shop"`}, `projects={"C:\\my \"shop\""` + untrusted + `}`},
		"no folder":                 {Job{}, `projects={}`},
	} {
		args := codexArgs(x.j)
		i := slices.IndexFunc(args, func(s string) bool { return strings.HasPrefix(s, "projects=") })
		if i < 1 || args[i-1] != "-c" || args[i] != x.want {
			t.Errorf("%s: %q, want %s", name, args, x.want)
		}
	}
}

// A new conversation gets the tools of Workmate. One that goes on keeps those it began with, so it only
// hears when to use the list if it has that.
func TestCodexGetsTheToolForTheList(t *testing.T) {
	for _, talk := range []string{"", "t"} {
		x := newHeld(t, wire.OpenAI, wire.Yes)
		x.r.tools = []Tool{{Name: "keep_tasks", Description: "Keeps it.", Brief: "If you have the tool keep_tasks, use it."}}
		c := x.r.p.(*codex)
		c.thread, c.job = "", Job{Folder: x.r.folder, Conversation: talk}
		if err := c.begin(turn{text: "go"}); err != nil {
			t.Fatal(err)
		}
		x.answered()
		x.says(`{"id":1,"result":{"userAgent":"codex/0.180.0"}}`)
		got := x.answered()
		if !strings.Contains(got, `"developerInstructions":"If you have the tool keep_tasks, use it."`) || strings.Contains(got, `"dynamicTools":[{"description":"Keeps it."`) != (talk == "") {
			t.Errorf("with the conversation %q: %s", talk, got)
		}
	}
}
