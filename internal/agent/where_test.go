package agent

import (
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

type sink struct{ strings.Builder }

func (*sink) Close() error { return nil }

var _ io.WriteCloser = (*sink)(nil)

// A cd stays for the next command, so Claude Code has to say where each one
// runs. The lines are as the program writes them.
func TestWhereACommandRuns(t *testing.T) {
	dir := t.TempDir()
	sub, _ := json.Marshal(dir + "/sub")
	var got []Action
	out := &sink{}
	r := &run{stdin: out, folder: dir, asks: map[string]question{}, host: &Host{Decide: func(_ string, a Action) string {
		got = append(got, a)
		return wire.Yes
	}}}
	c := &claude{r: r}
	r.p = c
	if err := c.begin(turn{text: "x"}); err != nil || !strings.Contains(out.String(), `"PreToolUse"`) {
		t.Fatalf("it is not asked where commands run: %v %s", err, out)
	}
	for _, tool := range []string{"Bash", "PowerShell", "Monitor"} {
		// without a matcher it is asked before every tool
		if m := regexp.MustCompile(`"matcher":"([^"]*)"`).FindStringSubmatch(out.String()); m == nil || m[1] != "" && !regexp.MustCompile("^(?:"+m[1]+")$").MatchString(tool) {
			t.Errorf("it is not asked where %s runs: %s", tool, out)
		}
	}
	ask := func(tool, id string) string {
		return `{"type":"control_request","request_id":"a","request":{"subtype":"can_use_tool","tool_name":"` + tool + `","tool_use_id":"` + id + `","input":{"command":"ls"}}}`
	}
	hook := func(name, id, cwd string) string {
		return `{"type":"control_request","request_id":"h` + id + `","request":{"subtype":"hook_callback","callback_id":"` + name + `","tool_use_id":"` + id + `","input":{"cwd":` + cwd + `,"tool_name":"Bash"}}}`
	}
	for _, x := range []struct{ line, want string }{
		{hook("where", "1", string(sub)), ""}, {ask("Bash", "1"), dir + "/sub"},
		{ask("Bash", "1"), ""}, // it counts once
		{ask("Bash", "2"), ""},
		{hook("other", "3", string(sub)), ""}, {ask("Bash", "3"), ""},
		{hook("where", "4", `"sub"`), ""}, {ask("Bash", "4"), ""},
		{hook("where", "5", `7`), ""}, {ask("Bash", "5"), ""},
		{hook("where", "6", string(sub)), ""}, {ask("PowerShell", "6"), dir + "/sub"},
	} {
		got = nil
		out.Reset()
		c.handle([]byte(x.line), func(wire.Event) {})
		if strings.Contains(x.line, "hook_callback") {
			if len(got) > 0 || !strings.Contains(out.String(), `"subtype":"success"`) {
				t.Errorf("%s: %+v, answered %s", x.line, got, out)
			}
		} else if len(got) != 1 || got[0].Now != x.want {
			t.Errorf("%s: %+v, want %q", x.line, got, x.want)
		}
	}
}

// A command that is never allowed says why, so the agent does not look for
// another way.
func TestARefusedCommandSaysWhy(t *testing.T) {
	out := &sink{}
	r := &run{stdin: out, folder: t.TempDir(), asks: map[string]question{}, host: &Host{Decide: func(string, Action) string { return wire.No }, Why: func(_ string, a Action) string { return "Pushing is never allowed there" }}}
	c := &claude{r: r}
	c.handle([]byte(`{"type":"control_request","request_id":"a","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"git push"}}}`), func(e wire.Event) { t.Errorf("it asks: %+v", e) })
	if !strings.Contains(out.String(), "This is not allowed in this folder. Pushing is never allowed there.") {
		t.Errorf("it says %s", out)
	}
}
