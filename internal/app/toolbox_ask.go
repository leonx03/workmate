package app

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

// What a person hears before an action of a tool goes out. The choice for that action decides, and
// neither auto mode nor a yes for something else changes that.

// sessionTool is a yes of a person for one session: for the actions of one kind of one tool, as they
// were then, and for the account and model that asked.
type sessionTool struct {
	Tool    string   `json:"tool"`
	Group   string   `json:"group"`
	Round   int      `json:"round"`
	Account string   `json:"account"`
	Real    string   `json:"real"`
	Sums    []string `json:"sums"`
}

func (w work) saidYes(o toolbox.Offer) bool {
	return slices.ContainsFunc(w.Tools, func(x sessionTool) bool {
		return x.Tool == o.Tool && x.Group == string(o.Group) && x.Round == o.Round && x.Account == w.Account && x.Real == w.Real && slices.Contains(x.Sums, o.Action.Sum)
	})
}

// useTool carries out an action of a tool for a session.
func (a *App) useTool(session string, was work, name string, input json.RawMessage) agent.Reply {
	ctx, done := a.during(session)
	defer done()
	if len(input) == 0 {
		input = json.RawMessage("{}")
	}
	var o toolbox.Offer
	var res toolbox.Result
	for again := false; ; again = true {
		x, most, ok := a.offer(ctx, session, was, name)
		if !ok || again && (x.Action.Sum != o.Action.Sum || x.Use == o.Use && x.Round == o.Round && slices.Equal(x.By, o.By)) {
			return agent.Reply{Text: toolOff}
		}
		o = x
		if len(input) > maxToolInput && a.mayHere(was, o) != toolbox.Off {
			return agent.Reply{Text: "This is more than 32 KB, so a person could not look at it. Nothing was sent. Ask for less at once."}
		}
		use, why := a.asksForTool(session, was, o, input)
		if why != "" {
			return agent.Reply{Text: why}
		}
		q := wire.ToolCall{Session: session, Tool: o.Tool, Action: o.Action.Name, Sum: o.Action.Sum, Use: string(use), Round: o.Round, Input: input, Most: most, By: o.By}
		var code int
		res, code = a.sendTool(ctx, o.Name, q)
		if code == http.StatusPreconditionRequired {
			ev := asksTool(o, input, "This session asked "+o.Name+" for exactly this before, and nobody knows how that ended. It may have been done already. This yes is for one more time.")
			if why := a.asksOnce(session, was, o, use, ev); why != "" {
				return agent.Reply{Text: why}
			}
			q.Again = true
			res, code = a.sendTool(ctx, o.Name, q)
		}
		if code != http.StatusForbidden || again {
			break
		}
		// It was not sent. If its choice got stricter since this list, the new one counts from here. And if
		// somebody signed in again, every yes of before that is over, so the next round asks once more. It is
		// the same if another lead took over, because this computer looks at that one too.
		a.toolLists.drop(session)
	}
	out := agent.Reply{Text: res.Text, OK: res.OK}
	if len(res.Picture) > 0 {
		if err := errors.New("this model does not read pictures"); !a.seesTool(was) {
			out.Text += "\n[There was a picture too, but " + err.Error() + ".]"
		} else if out.Image, err = smaller(res.Picture); err != nil {
			out.Text += "\n[There was a picture too, but Workmate cannot read it.]"
		}
	}
	return out
}

// asksForTool asks a person if the choice for an action wants that. It gives the choice by which the
// call goes, or what the agent hears instead.
func (a *App) asksForTool(session string, was work, o toolbox.Offer, input json.RawMessage) (use toolbox.Choice, why string) {
	does := map[toolbox.Group]string{toolbox.Reads: "read", toolbox.Changes: "change", toolbox.Deletes: "delete"}[o.Group]
	switch use = a.mayHere(was, o); use {
	case toolbox.Itself:
		return use, ""
	case toolbox.Each:
		out := map[toolbox.Group]string{toolbox.Reads: "This reads something there.", toolbox.Changes: "This changes something there.", toolbox.Deletes: "This can delete something there."}[o.Group]
		ev := asksTool(o, input, o.Name+" is a service outside Workmate. "+cmp.Or(out, "Others can see what this does.")+" A yes is for this one time.")
		return use, a.asksOnce(session, was, o, use, ev)
	case toolbox.Once:
		if was.saidYes(o) {
			return use, ""
		}
		sums, names := a.together(session, was, o)
		ev := asksTool(o, input, o.Name+" is a service outside Workmate. A yes counts in this session for all that may "+cmp.Or(does, "send something")+" there: "+strings.Join(names, ", ")+".")
		if why := a.asksOnce(session, was, o, use, ev); why != "" {
			return use, why
		}
		err := a.works.surely(session, func(w *work) {
			w.Tools = append(slices.DeleteFunc(slices.Clone(w.Tools), func(x sessionTool) bool { return x.Tool == o.Tool && x.Group == string(o.Group) }),
				sessionTool{o.Tool, string(o.Group), o.Round, was.Account, was.Real, sums})
		})
		if err != nil {
			return use, "This computer cannot write down that the user allowed this, so nothing was sent."
		}
		return use, ""
	}
	return toolbox.Off, toolOff
}

// asksTool is a question about one action, with all of its input. It never offers more than a yes
// or a no.
func asksTool(o toolbox.Offer, input json.RawMessage, why string) wire.Event {
	return wire.Event{Tool: o.As, Text: o.Name + ": " + cmp.Or(line(o.Action.Title), o.Action.Name), Detail: shownInput(input), Of: o.Tool + ":" + o.Action.Sum, Why: why, At: time.Now().UnixMilli()}
}

// asksOnce puts a question, and gives what the agent hears if the step does not go on. It can wait long
// for a person, so after a yes all is looked at again: what changed or got stricter does not go.
func (a *App) asksOnce(session string, was work, o toolbox.Offer, use toolbox.Choice, ev wire.Event) string {
	if _, why := a.asksOr(session, was.use, ev, toolNo); why != "" {
		return why
	}
	w := a.works.get(session)
	if w.Account != was.Account || w.Real != was.Real || w.Folder != was.Folder || w.Place != was.Place || a.mayHere(w, o).Stricter(use) {
		return toolOff
	}
	return ""
}

// together gives the actions that one yes for the session covers, by sum and by name: those of the same
// kind of the same tool that ask once.
func (a *App) together(session string, w work, o toolbox.Offer) (sums, names []string) {
	l, _ := a.toolLists.get(session)
	for _, x := range l.offers {
		if x.Tool == o.Tool && x.Round == o.Round && x.Group == o.Group && a.mayHere(w, x) == toolbox.Once {
			sums, names = append(sums, x.Action.Sum), append(names, cmp.Or(line(x.Action.Title), x.Action.Name))
		}
	}
	return sums, names
}

// shownInput is all of an input as a person sees it, in lines: what the service gets, and not how the
// agent wrote it down, or letters written as numbers would hide what it says. What hides text or turns
// it around is made visible.
func shownInput(input json.RawMessage) string {
	var v any
	var b bytes.Buffer
	in, out := json.NewDecoder(bytes.NewReader(input)), json.NewEncoder(&b)
	in.UseNumber()
	out.SetEscapeHTML(false)
	out.SetIndent("", "  ")
	if in.Decode(&v) != nil || out.Encode(v) != nil {
		return toolbox.Visible(string(input))
	}
	return toolbox.Visible(strings.TrimSpace(b.String()))
}
