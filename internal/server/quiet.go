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
//  6. It used only the tools in calmTools.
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

// readyAt is whether a coordinator at rest needed a person to look at the end of a turn.
type readyAt struct {
	end   int64
	ready bool // once it did, that stays so for this end
}

// sawReady keeps that of a row that goes to a page. It needs mu.
func (s *Server) sawReady(x wire.Session) {
	if x.Role != wire.Coordinator || x.State != wire.Idle {
		return
	}
	now := readyAt{end: x.Ended}
	if x.Shown > 0 {
		now.end = x.Shown
	}
	was := s.ready[x.ID]
	now.ready = x.Need != nil && x.Need.Kind == wire.NeedReady && x.Need.Seq == now.end || was.end == now.end && was.ready
	if s.ready == nil {
		s.ready = map[string]readyAt{}
	}
	s.ready[x.ID] = now
}

// hides gives the rule for the turn of a coordinator that ends next. The store asks it while nobody else
// can see that end, so all that it needs of other sessions is read before.
func (s *Server) hides(me wire.Session) func(store.Ended) *wire.Event {
	s.mu.Lock()
	said, is := s.nothing[me.ID]
	seen := s.ready[me.ID]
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
		// The end before it still needs a person if it did just now, or if nobody could see it yet. After a
		// new start of the server it is only known if the turn before this one says that it did not.
		if t.Rested && seen.end != t.Shown && (!t.Hidden || t.Ready) {
			return nil
		}
		ready := !t.Rested || seen.end == t.Shown && seen.ready
		return &wire.Event{Kind: wire.Quiet, Threads: t.Msg.Threads, Quiet: &wire.QuietTurn{First: t.Steps[0].Seq, Last: t.Steps[len(t.Steps)-1].Seq, Ready: ready}}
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
// report as it is written now. A report on work with a reply in it never is.
func (s *Server) reportFine(me wire.Session, r ending, ev wire.Event) bool {
	if !saysFine(me, r, ev) {
		return false
	}
	x, err := s.store.Session(r.work.ID)
	if err != nil || x.Ended != r.work.Ended || !threadFine(me, x) || len(s.store.Replies(x.ID)) > 0 {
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
	return !slices.ContainsFunc(evs, func(ev wire.Event) bool { return !stepFine(me, x, ev) })
}

const maxFineSteps = 2000

// saysFine looks at the report itself.
func saysFine(me wire.Session, r ending, ev wire.Event) bool {
	return me.Role == wire.Coordinator && r.work.Ended != 0 && r.wait == 0 && r.about != 0 && !r.gone && r.why == "" && r.turns == nil && len(r.left)+len(ev.Under)+len(ev.Faults) == 0
}

// threadFine looks at how the work stands that it is about.
func threadFine(me, x wire.Session) bool {
	if private(me, x) || x.State != wire.Idle || x.Ended == 0 || x.Asker != me.ID || x.Aside || x.Wrote ||
		x.Limit != nil || x.Cut || x.Parked || x.Compacting || x.Halter != "" || len(x.Undone) > 0 {
		return false
	}
	for _, t := range x.Tasks {
		if !slices.Contains([]string{"todo", "busy", "done"}, t.State) {
			return false
		}
	}
	for _, p := range x.PRs {
		if !slices.Contains([]string{wire.Draft, wire.Review, wire.Approved, wire.Merged}, p.State) || !slices.Contains([]string{"", wire.ChecksRunning, wire.ChecksPassed}, p.Checks) || !slices.Contains([]string{"", wire.MergeReady}, p.Merge) {
			return false
		}
	}
	return true
}

// stepFine looks at one step of work that a report tells of.
func stepFine(me, x wire.Session, ev wire.Event) bool {
	switch ev.Kind {
	case wire.User:
		ours := ev.From == me.ID || x.Role == wire.Lead && ev.From != "" && ev.ByWorkmate() // a lead hears of its own sessions
		return ours && ev.Cut == "" && ev.Via == "" && ev.Answers == nil && (me.Own || !ev.Own)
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
	case wire.Created, wire.Tool, wire.Result, wire.Ask, wire.Agent, wire.Branch, wire.PRs, wire.Measured, wire.Compacting, wire.Tasks, wire.Stands:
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
