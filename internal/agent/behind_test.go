package agent

import (
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// What Claude Code 2.1.357 says of commands, and what of that may still run.
func TestWhatStillRuns(t *testing.T) {
	call := func(command string) string {
		return `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t","name":"Bash","input":{"command":"` + command + `"}}]}}`
	}
	result := func(text, more string) string {
		return `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t","content":"` + text + `"` + more
	}
	const moved = "out\\nCommand did not complete within its 3s timeout and was moved to the background (ID: b)."
	for name, x := range map[string]struct {
		lines []string
		runs  bool
	}{
		"finished":    {lines: []string{call("echo a && echo b 2>&1"), result("the background is blue", `}]},"tool_use_result":{"stdout":"hi","stderr":"","interrupted":false}}`)}},
		"failed":      {lines: []string{call("exit 3"), result("Exit code 3", `,"is_error":true}]},"tool_use_result":"Error: Exit code 3"}`)}},
		"refused":     {lines: []string{call("rm x"), result("No.", `,"is_error":true}]},"tool_use_result":"Error: No.","tool_result_meta":[{"id":"t","non_execution_kind":"user-rejected"}]}`)}},
		"moved":       {runs: true, lines: []string{call("make"), result(moved, `}]},"tool_use_result":{"stdout":"out","interrupted":false,"backgroundTaskId":"b","timedOutAfterMs":3000}}`)}},
		"other words": {runs: true, lines: []string{call("make"), result("It takes long.", `}]}}`)}},
		"only a notice": {runs: true, lines: []string{call("make"), `{"type":"system","subtype":"task_started","tool_use_id":"t","is_backgrounded":true}`,
			result("ok", `}]},"tool_use_result":{"stdout":"","interrupted":false}}`)}},
		"by the command itself": {runs: true, lines: []string{call("npm run dev > log &"), result("", `}]},"tool_use_result":{"stdout":"","interrupted":false}}`)}},
		"interrupted":           {runs: true, lines: []string{call("make"), result("", `}]},"tool_use_result":{"stdout":"","interrupted":true}}`)}},
	} {
		var evs []wire.Event
		r := &run{host: &Host{}, session: "s", asks: map[string]question{}}
		c := &claude{r: r}
		c.asked = r.gauge.clock()
		for _, l := range x.lines {
			c.handle([]byte(l), func(ev wire.Event) { evs = append(evs, ev) })
		}
		if len(evs) != 2 || slices.ContainsFunc(evs, func(ev wire.Event) bool { return ev.Behind }) != x.runs {
			t.Errorf("%s: %+v", name, evs)
		}
	}
}

// A text that is only written to a file is no command, so nothing of it still runs.
func TestATextInAFileDoesNotLinger(t *testing.T) {
	script := "#!/bin/sh\nserve & x=$!\nnohup watch <a >b &\ndocker run -d redis\n"
	for _, c := range []string{
		"cat > run.sh <<'EOF'\n" + script + "EOF",
		"mkdir -p sub && cat > sub/page.html <<'EOF'\n<b>a & b</b>\nEOF\nls sub",
		"echo 'serve &' > run.sh",
	} {
		if lingers(c, false) {
			t.Error(c)
		}
	}
	if c := "@'\nStart-Process serve\n'@ | Set-Content notes.txt"; lingers(c, true) || !lingers(c, false) {
		t.Error(c)
	}
	for _, c := range []string{ // it is not sure that this is all
		"cat > run.sh <<'EOF'\n" + script + "EOF\nsh run.sh",
		"cat > run.sh <<'EOF' &\n" + script + "EOF",
		"cat > run.sh <<EOF\n$(serve &)\nEOF",
		"cat > ls <<'EOF'\n" + script + "EOF\nls",
		"serve & echo x > a",
	} {
		if !lingers(c, false) {
			t.Error(c)
		}
	}
}

func TestLingers(t *testing.T) {
	for _, c := range []string{"sleep 9 &", "a & b", "nohup x", "(x &)", "Start-Process x", "docker run -d redis"} {
		if !lingers(c, false) {
			t.Error(c)
		}
	}
	if c := "a && b >&2 2>&1 &> c; npm start"; lingers(c, false) || lingers(strings.Repeat("x", 9), false) {
		t.Error(c)
	}
}
