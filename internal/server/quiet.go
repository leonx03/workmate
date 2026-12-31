package server

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// Whether a turn of a coordinator brought nothing for the user, so that a page leaves it out of sight.
// The coordinator proposes that with a tool, and the server decides here. All that has to be so for that
// is in this file, as short lists of what is allowed:
//
//  1. The session is a coordinator, and used the tool in this turn (superviseNothing).
//  2. The message that began the turn is fine: a report on work that went well (reportFine), or on merges
//     that all happened (landsFine). The server marks it when it writes it.
//  3. No message of a person is part of the turn, and it goes on with nothing (store.Ended).
//  4. It ended well, and nobody stopped it (store.Ended).
//  5. It has only the kinds of steps in turnQuiet: so no question, choice, shared file or failed step.
//  6. It used only the tools in calmTools. So a turn with the list of what waits in it (showWaiting) shows.
//  7. No text in it has a question mark.
//
// Whatever is not in one of these lists, or is not known, shows. Who adds something new that can happen
// in a turn has nothing to do here: it shows until it is in a list.

const (
	nothingForUser = "nothing_for_user"
	maxNothing     = 200 // characters of why
	questionMarks  = "?？؟"
)

// calmTools are those of Workmate that change nothing for the user, and seeTools those of the agent
// itself that only read files.
var (
	calmTools = []string{"show_sessions", "show_folders", "read_session", "message_session", "tell_step", lookBack, "keep_state", nothingForUser}
	seeTools  = []string{"Read", "Grep", "Glob"}
)

func asks(text string) bool { return strings.ContainsAny(text, questionMarks) }

// proposal is what a coordinator said of the turn that goes on. It is only in memory: after a new start
// of the server that turn shows.
type proposal struct {
	turn int64 // the step with which that began
	asks bool
}

// superviseNothing takes that a coordinator finds that this turn has nothing for the user. The answer
// never says what comes of that, so a model cannot tell a turn that shows from one that does not.
func (s *Server) superviseNothing(me wire.Session, q wire.SupervisorAsk) (wire.SupervisorAnswer, error) {
	why := plain(q.Why)
	switch {
	case me.Role != wire.Coordinator:
		return wire.SupervisorAnswer{}, errors.New("only a coordinator says that")
	case why == "":
		return wire.SupervisorAnswer{}, errors.New("say in why this turn has nothing for the user")
	case utf8.RuneCountInString(why) > maxNothing:
		return wire.SupervisorAnswer{}, fmt.Errorf("why can have at most %d characters", maxNothing)
	}
	turn := s.store.TurnOf(me.ID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nothing == nil {
		s.nothing = map[string]proposal{}
	}
	s.nothing[me.ID] = proposal{turn, asks(why)}
	return wire.SupervisorAnswer{Text: "Noted. Workmate decides whether this turn shows. End it now, unless there is more to do."}, nil
}

// hides gives the rule for the turn of a coordinator that ends next. The store asks it while nobody else
// can see that end, so all that it needs of other sessions is read before.
func (s *Server) hides(me wire.Session) func(store.Ended) *wire.Event {
	s.mu.Lock()
	said, is := s.nothing[me.ID]
	s.mu.Unlock()
	if me.Role != wire.Coordinator || !is {
		return func(store.Ended) *wire.Event { return nil }
	}
	open := map[string]bool{} // the sessions of which this one may know all
	for _, x := range s.store.List() {
		open[x.ID] = !private(me, x)
	}
	return func(t store.Ended) *wire.Event {
		if said.turn == 0 || len(t.Steps) == 0 || said.turn != t.Steps[0].Seq || said.asks || !turnQuiet(t) {
			return nil
		}
		for _, id := range append([]string{t.Msg.From}, t.Msg.Threads...) {
			if !open[id] {
				return nil
			}
		}
		return &wire.Event{Kind: wire.Quiet, Threads: t.Msg.Threads, Quiet: &wire.QuietTurn{First: t.Steps[0].Seq, Last: t.Steps[len(t.Steps)-1].Seq}}
	}
}

// decided forgets what a coordinator said of a turn, once that has ended.
func (s *Server) decided(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.nothing, id)
}

// turnQuiet looks at the message and the steps of a turn that ended well.
func turnQuiet(t store.Ended) bool {
	m := t.Msg
	if !m.Fine || m.Kind != wire.User || m.From == "" || m.Cut != "" || m.Via != "" || m.Answers != nil || m.Again != 0 ||
		m.About == 0 && len(m.Lands) == 0 || m.Waits != 0 || len(m.Faults)+len(m.Under)+len(m.Files) > 0 {
		return false
	}
	open, said := map[string]string{}, false // the tools at work
	for i, ev := range t.Steps {
		last := i == len(t.Steps)-1
		if ev.Raw != nil || ev.Parent != "" || ev.Alone || ev.Behind || (i == 0) != (ev.Kind == wire.Got && !strings.HasPrefix(ev.ID, wire.Has)) || last != (ev.Kind == wire.Done) {
			return false
		}
		switch ev.Kind {
		case wire.Got: // the one that began it, or that another message waits on the computer
		case wire.Text:
			if ev.Tool != "" || asks(ev.Text) {
				return false
			}
		case wire.Tool:
			name := calmTool(ev)
			if _, twice := open[ev.ID]; name == "" || ev.ID == "" || twice {
				return false
			}
			open[ev.ID] = name
		case wire.Result:
			name, is := open[ev.ID]
			if !is || !ev.OK {
				return false
			}
			delete(open, ev.ID)
			said = said || name == nothingForUser
		case wire.User: // of Workmate or another session: it waits for a turn of its own
			if ev.From == "" || ev.Cut != "" {
				return false
			}
		case wire.Turned:
			if ev.Turn == nil || ev.Turn.Halted || ev.Turn.Own || len(ev.Turn.Others) > 0 {
				return false
			}
		case wire.KeptState, wire.Measured, wire.Agent, wire.Branch: // nobody sees these
		case wire.Done:
			if ev.Text != "" || ev.Cut != "" {
				return false
			}
		default:
			return false
		}
	}
	return said && len(open) == 0
}

// calmTool gives the name of a tool that may be used in such a turn, or nothing. Codex says the name
// of a tool of Workmate apart from who has it.
func calmTool(ev wire.Event) string {
	name, own := strings.CutPrefix(ev.Tool, "mcp__workmate__")
	if ev.Tool == "workmate" {
		name, own = ev.Text, true
	}
	if own && slices.Contains(calmTools, name) || !own && slices.Contains(seeTools, name) {
		return name
	}
	return ""
}

// reportFine says whether all that a report tells went well, and nothing is left out of it. Ev is the
// report as it is written now. With a reply in it, the user has to see the answer to that anyway. A report
// of a lead never is: what happened in the sessions under that one is not in its own steps.
func (s *Server) reportFine(me wire.Session, r ending, ev wire.Event) bool {
	if !saysFine(me, r, ev) {
		return false
	}
	x, err := s.store.Session(r.work.ID)
	if err != nil || x.Ended != r.work.Ended || !threadFine(me, x) {
		return false
	}
	if end, is := s.store.EndedWell(x.ID, wire.Event{Seq: x.Ended}); !is || end.Seq != r.about {
		return false
	}
	// All since the last report counts, also what that report does not say.
	since := s.store.HeardUpto(me.ID, x.ID)
	if since == 0 {
		since = s.store.Heard(me.ID, x.ID)
	}
	evs, err := s.store.Events(x.ID, since, 0, maxFineSteps)
	if err != nil || len(evs) == 0 || evs[0].Seq != since+1 || evs[len(evs)-1].Seq < x.Last {
		return false
	}
	return stepsFine(me, evs)
}

const maxFineSteps = 2000

// saysFine looks at the report itself.
func saysFine(me wire.Session, r ending, ev wire.Event) bool {
	return me.Role == wire.Coordinator && r.work.Role == "" && r.work.Ended != 0 && r.wait == 0 && r.about != 0 && !r.gone && r.why == "" && repliesFine(r) && len(r.left)+len(ev.Under)+len(ev.Faults) == 0
}

// repliesFine looks at the turns of a report on work in which the user replied.
func repliesFine(r ending) bool {
	return r.turns == nil || len(r.turns) > 0 && !slices.ContainsFunc(r.turns, func(t turnSaid) bool {
		return t.reply && !r.seen || t.again || t.own || t.undone || t.hid || t.wrong != "" || t.with != nil
	})
}

// threadFine looks at how the work stands that it is about.
func threadFine(me, x wire.Session) bool {
	if private(me, x) || x.Role != "" || x.Archived || x.State != wire.Idle || x.Ended == 0 || x.Asker != me.ID || x.Aside || x.Wrote ||
		x.Limit != nil || x.Cut || x.Parked || x.Compacting || x.Halter != "" || len(x.Undone) > 0 {
		return false
	}
	for _, t := range x.Tasks {
		if !slices.Contains([]string{"todo", "busy", "done"}, t.State) {
			return false
		}
	}
	return prsFine(x.PRs)
}

func prsFine(list []wire.PR) bool {
	return !slices.ContainsFunc(list, func(p wire.PR) bool {
		return !slices.Contains([]string{wire.Draft, wire.Review, wire.Approved, wire.Merged}, p.State) || !slices.Contains([]string{"", wire.ChecksRunning, wire.ChecksPassed}, p.Checks) || !slices.Contains([]string{"", wire.MergeReady}, p.Merge)
	})
}

// stepsFine looks at all steps of work that a report tells of. Each question in it got a yes, and each
// tool of Workmate did what it was asked: that one also fails if a person or a rule refuses it. A command
// that failed is ordinary work, but not one that a rule refused.
func stepsFine(me wire.Session, evs []wire.Event) bool {
	asked, ours := map[string]bool{}, map[string]bool{}
	for _, ev := range evs {
		if !stepFine(me, ev) {
			return false
		}
		switch ev.Kind {
		case wire.Ask:
			asked[ev.ID] = true
		case wire.Answer:
			delete(asked, ev.ID)
		case wire.Tool:
			if ev.Tool == "workmate" || strings.HasPrefix(ev.Tool, "mcp__workmate__") {
				ours[ev.ID] = true
			}
		case wire.Result:
			if !ev.OK && (ours[ev.ID] || ruledOut(ev)) {
				return false
			}
		}
	}
	return len(asked) == 0
}

// ruledOut says whether a rule refused this command. Codex says that with one word.
func ruledOut(ev wire.Event) bool {
	return ev.Text == "declined" || strings.Contains(ev.Text, wire.NotAllowed) || strings.Contains(ev.Text, wire.NotReadable)
}

// stepFine looks at one of them.
func stepFine(me wire.Session, ev wire.Event) bool {
	switch ev.Kind {
	case wire.User:
		return (ev.From == me.ID && ev.Via == "" || ev.Reply() && ev.Via == me.ID) && ev.Cut == "" && ev.Answers == nil && (me.Own || !ev.Own)
	case wire.Got:
		return ev.OK || strings.HasPrefix(ev.ID, wire.Has) || !strings.HasPrefix(ev.ID, wire.User+":")
	case wire.Text:
		return !asks(ev.Text)
	case wire.Answer:
		return ev.OK
	case wire.Done:
		return ev.Text == "" && ev.Cut == ""
	case wire.Turned:
		return ev.Turn != nil && !ev.Turn.Halted && len(ev.Turn.Others) == 0
	case wire.Compacted:
		return ev.OK
	case wire.Landing:
		x := ev.Landing
		return x != nil && !x.Unsure && !x.Fault && (x.State == wire.LandAsked || x.State == wire.LandWaits || x.State == wire.LandMerged && x.Why == "")
	case wire.PRs: // also if it is repaired by now, or not in the list any more
		return ev.Raw == nil && prsFine(ev.PRs)
	case wire.Created, wire.Tool, wire.Result, wire.Ask, wire.Agent, wire.Branch, wire.Measured, wire.Compacting, wire.Tasks, wire.Stands:
		return ev.Raw == nil
	}
	return false
}

// landsFine says whether each pull request that a message is about was surely merged, as was asked.
// Have are the sessions that have one of them.
func landsFine(me wire.Session, ended []wire.Land, have []wire.Session, ev wire.Event) bool {
	return me.Role == wire.Coordinator && len(ended) > 0 && len(ev.Faults) == 0 &&
		!slices.ContainsFunc(ended, func(x wire.Land) bool {
			return x.State != wire.LandMerged || x.Why != "" || x.Unsure || x.Fault || len(x.Failed) > 0
		}) && !slices.ContainsFunc(have, func(x wire.Session) bool { return private(me, x) })
}
