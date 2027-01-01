package toolbox

import (
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Choice is what happens before an action.
type Choice string

const (
	Off    Choice = "off"
	Each   Choice = "each"   // it asks each time
	Once   Choice = "once"   // it asks once per session, for the actions of its group
	Itself Choice = "itself" // it asks nothing
)

// strict says how strict a choice is. What it does not know is the strictest.
func (c Choice) strict() int {
	if i := slices.Index([]Choice{Itself, Once, Each}, c); i >= 0 {
		return i
	}
	return 9
}

func (c Choice) known() bool { return c == Off || c.strict() < 9 }

// Stricter says whether a choice allows less than another.
func (c Choice) Stricter(than Choice) bool { return c.strict() > than.strict() }

// Strictest is the one of two that allows the least.
func Strictest(a, b Choice) Choice {
	if a.Stricter(b) {
		return a
	}
	return b
}

// Group is the kind of an action. One yes for a session counts for one group of one tool.
type Group string

const (
	Reads   Group = "reads"
	Changes Group = "changes"
	Sends   Group = "sends"
	Deletes Group = "deletes"
)

// kindOf proposes a group by what the service says of an action itself. A person confirms that.
// Without a clue it counts as sending, because then somebody else can see it.
func kindOf(m *mcp.ToolAnnotations) Group {
	says := func(b *bool, is bool) bool { return b != nil && *b == is }
	switch {
	case m == nil:
		return Sends
	case m.ReadOnlyHint:
		return Reads
	case says(m.DestructiveHint, true):
		return Deletes
	case says(m.OpenWorldHint, true):
		return Sends
	case says(m.DestructiveHint, false), says(m.OpenWorldHint, false):
		return Changes
	}
	return Sends
}

// merge takes over what a service says now, and reports whether that is anything new. An action
// that is not exactly what the person saw goes off, and keeps what the person saw last.
func (t *Tool) merge(now []Action) (news bool) {
	out := []Rule{}
	for _, a := range now {
		r := Rule{Action: a, Group: a.Kind, Use: Off, Fresh: true}
		switch was := t.rule(a.Name); {
		case was == nil:
			news = true
		case was.Sum == a.Sum:
			if r = *was; r.Kind != a.Kind { // an earlier version did not keep it
				r.Kind, news = a.Kind, true
				if r.Use == Off {
					r.Group = a.Kind
				}
			}
		default:
			if news = true; !was.Fresh {
				r.Was = &was.Action
			} else if was.Was != nil && was.Was.Sum != a.Sum {
				r.Was = was.Was
			}
		}
		out = append(out, r)
	}
	news = news || len(out) != len(t.Actions)
	t.Actions = out
	return news
}

// upgrade makes of a tool as version 1 wrote it one of now, that allows exactly the same. There a
// person marked what only reads, and all else was off. A yes of a computer was for one sign-in.
func (t *Tool) upgrade() {
	t.Since, t.Not, t.Direct = t.Round, nil, nil
	for i := range t.Actions {
		r := &t.Actions[i]
		if r.Kind = Sends; r.Reads {
			r.Kind = Reads
		}
		if r.Group = r.Kind; r.Use == Once {
			r.Group = Reads
		} else {
			r.Use = Off
		}
	}
}

// needs is the number of the rules that somebody has to know to go by those of this tool.
func (t *Tool) needs() int {
	if len(t.Not) > 0 || len(t.Direct) > 0 || slices.ContainsFunc(t.Actions, func(r Rule) bool { return r.Use != Off && (r.Use != Once || r.Group != Reads) }) {
		return 2
	}
	return 1
}

// Nearest gives the choice for a folder: that of the nearest one around it, or of itself. At the
// same place no is stricter than yes. Without any choice it is no.
func Nearest(name string, on, not []string) (at string, yes bool) {
	for f := name; f != ""; {
		if slices.Contains(not, f) {
			return f, false
		} else if slices.Contains(on, f) {
			return f, true
		}
		f = f[:max(strings.LastIndexByte(f, '/'), 0)]
	}
	return "", false
}

// Has says whether an account with a model is in a list.
func Has(list []Who, kind, name, model string) bool {
	return kind != "" && name != "" && model != "" && slices.ContainsFunc(list, func(w Who) bool {
		return w.Kind == kind && w.Name == name && slices.Contains(w.Models, model)
	})
}
