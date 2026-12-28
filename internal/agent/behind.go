package agent

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/leonx03/workmate/internal/kinds"
)

// What an agent leaves running in the background keeps a turn from going on by
// itself after a restart. Claude Code says in several ways that something still
// runs, and those change. A command therefore only counts as finished if it is
// certain that it is.

// finished reports whether nothing of a tool still runs, after its result. Raw
// is what Claude Code tells besides the text, and why says why a tool did not
// run at all.
func finished(shell, failed bool, text string, raw, why json.RawMessage) bool {
	var out map[string]json.RawMessage
	known := json.Unmarshal(raw, &out) == nil && out != nil
	for k, v := range out {
		k = strings.ToLower(k)
		if strings.HasPrefix(k, "background") || strings.HasPrefix(k, "async") || strings.HasPrefix(k, "timedout") {
			switch string(v) {
			case "false", "null", `""`, "0":
			default:
				return false
			}
		}
	}
	if string(out["status"]) == `"async_launched"` {
		return false
	}
	if !shell {
		return known || !strings.Contains(text, "background")
	}
	var kept []struct {
		Kind string `json:"non_execution_kind"`
	}
	if json.Unmarshal(why, &kept) == nil && len(kept) == 1 && kept[0].Kind != "" {
		return true
	}
	if failed {
		return strings.HasPrefix(text, "Exit code ")
	}
	return known && string(out["interrupted"]) == "false" && out["stdout"] != nil
}

var (
	joins    = regexp.MustCompile(`&&|[<>]&|&>`)
	detaches = regexp.MustCompile(`(?i)&|\b(nohup|setsid|disown|daemonize|systemd-run|tmux|start-process|start-job)\b|\bstart\s+/b\b|\bscreen\s+-|\bdocker\b.*\s(-d|--detach)\b`)
)

// lingers reports whether a command may leave something running after its end. A
// text that it surely only writes to a file is no part of that.
func lingers(command string, power bool) bool {
	return detaches.MatchString(joins.ReplaceAllString(command, " ")) && !kinds.OnlyWrites(command, power)
}
