package app

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

// A coordinator or lead gives tools along to a session that it starts. It can only name those that it has
// itself, on this computer too, and of all else it hears the same.

// toolAlong is one of them, as an agent writes it. Some models give only the name.
type toolAlong struct {
	Name  string `json:"name"`
	Reads bool   `json:"only_reading"`
}

func (t *toolAlong) UnmarshalJSON(b []byte) error {
	if json.Unmarshal(b, &t.Name) == nil {
		return nil
	}
	type plain toolAlong
	return json.Unmarshal(b, (*plain)(t))
}

// toolsAlong finds them among the actions that a session has now. The server looks at each once more, and says
// what came of it.
func (a *App) toolsAlong(session string, want []toolAlong) (out []wire.ToolGive) {
	if len(want) == 0 {
		return nil
	}
	w := a.works.get(session)
	l, had := a.toolLists.get(session)
	if !had { // after a start of the app, as in offer
		ctx, done := a.during(session)
		defer done()
		l = a.toolsOffered(ctx, session, w, 0)
	}
	me, is := a.toolAsker(w)
	half := a.toolHalf()
	for _, x := range want {
		g := wire.ToolGive{Name: line(x.Name), Reads: x.Reads}
		name, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(x.Name), "mcp__workmate__"), "__")
		for _, o := range l.offers {
			short, _, _ := strings.Cut(o.As, "__")
			if name != "" && (strings.EqualFold(name, short) || strings.EqualFold(name, o.Name)) && is &&
				a.mayHere(w, o) != toolbox.Off && half.LetsGive(o, me) != toolbox.Off { // and not only in this session
				g.Tool = o.Tool
				break
			}
		}
		out = append(out, g)
	}
	// What the agent calls the same is one thing.
	return slices.CompactFunc(out, func(a, b wire.ToolGive) bool { return a == b })
}
