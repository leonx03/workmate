package server

import (
	"cmp"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/inorder"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// What waits under a coordinator: the open questions of the sessions that it leads, at
// every depth. That is for the page of a person. It goes to no model, and it gives no
// right: who may answer is up to answer, for each session, as it always was.
//
// A mark in the conversation of the coordinator says that something was asked, and how it
// ended, so that this stays there. It holds no words of that session. A message that a person
// wrote to such a session from there has marks in the same way.

// waitingAsk is one of them. Way goes from the session right under the coordinator to the
// one that asks. Of a session on a local model there is only that it waits.
type waitingAsk struct {
	Session string     `json:"session"`
	Way     []string   `json:"way"`
	Until   int64      `json:"until,omitempty"` // when it is left out, in Unix milliseconds
	Private bool       `json:"private,omitempty"`
	Event   wire.Event `json:"event"`
}

type threadAt struct {
	wire.Session
	way []string
}

// threadsUnder gives the sessions that one started, and those that these started, without
// what is out of sight and what is under that.
func threadsUnder(list []wire.Session, id string, inSight func(wire.Session) bool) (out []threadAt) {
	kids := map[string][]wire.Session{}
	for _, x := range list {
		kids[x.Parent] = append(kids[x.Parent], x)
	}
	seen := map[string]bool{id: true}
	var walk func(id string, way []string)
	walk = func(id string, way []string) {
		for _, x := range kids[id] {
			if seen[x.ID] || !inSight(x) {
				continue
			}
			seen[x.ID] = true
			at := threadAt{x, append(slices.Clone(way), x.ID)}
			out = append(out, at)
			walk(x.ID, at.way)
		}
	}
	walk(id, nil)
	return out
}

// askUnder is an open question, and the session that asks it.
type askUnder struct {
	threadAt
	ask wire.Event
}

// asksUnder gives the open questions under a coordinator, the oldest first.
func (s *Server) asksUnder(id string) (all []askUnder) {
	for _, x := range threadsUnder(s.store.List(), id, s.inSight) {
		for _, ask := range s.store.Asks(x.ID) {
			all = append(all, askUnder{x, ask})
		}
	}
	inorder.SortStable(all, func(a, b askUnder) int { return cmp.Compare(a.ask.At, b.ask.At) })
	return all
}

// coordinatorOver gives the coordinator that a session is under, at whatever depth, or nothing.
func (s *Server) coordinatorOver(id string) string {
	x, err := s.store.Session(id)
	for seen := map[string]bool{}; err == nil && x.Parent != "" && !seen[x.ID]; {
		seen[x.ID] = true
		if x, err = s.store.Session(x.Parent); err == nil && x.Role == wire.Coordinator {
			return x.ID
		}
	}
	return ""
}

// mayReply says why a person cannot write to a session from the conversation of a coordinator,
// or nothing. It comes on top of every rule for a message in that session itself, so it can
// only refuse more. That the session itself was put away does not matter: this brings it back.
func (s *Server) mayReply(via, id string) error {
	if via == "" {
		return nil
	}
	me, err := s.store.Session(via)
	if err != nil || me.Role != wire.Coordinator {
		return refusal{http.StatusConflict, "this is no coordinator any more, so write in the session itself"}
	}
	if me.Archived {
		return refusal{http.StatusConflict, "this coordinator was put away, so write in the session itself"}
	}
	list := threadsUnder(s.store.List(), via, func(x wire.Session) bool { return x.ID == id || s.inSight(x) })
	i := slices.IndexFunc(list, func(x threadAt) bool { return x.ID == id })
	if i < 0 {
		return refusal{http.StatusConflict, "this session is not under that coordinator any more, so write in the session itself"}
	}
	if private(me, list[i].Session) {
		return refusal{http.StatusConflict, "this session is on a local model, so write in the session itself"}
	}
	return nil
}

// inSight reports whether a session under a coordinator shows. What was put away does not, as in
// the column, unless it is at work.
func (s *Server) inSight(x wire.Session) bool {
	return !x.Archived || busy(x) && s.linkOf(x.Computer) != nil
}

// asksMove are the steps after which another question can be open or in sight, or a reply sent
// or ended.
var asksMove = []string{wire.Ask, wire.Answer, wire.Done, wire.Stopped, wire.Archive, wire.User, wire.TakeBack}

// asksMoved looks at new steps of a session for the marks of its coordinator.
func (s *Server) asksMoved(id string, evs []wire.Event) {
	if slices.ContainsFunc(evs, func(ev wire.Event) bool { return slices.Contains(asksMove, ev.Kind) }) {
		s.markAsks(s.coordinatorOver(id))
	}
}

// markAsks writes in the conversation of a coordinator what began to wait under it since the
// last time, and how the rest ended. It does the same for the replies sent from there. It compares what is so with what stands there, so it
// does not matter how often it runs, or what a crash left out.
func (s *Server) markAsks(id string) {
	s.marking.Lock()
	evs, err := s.newMarks(id)
	if err == nil && len(evs) > 0 {
		evs, err = s.store.Append(id, evs...)
	}
	s.marking.Unlock()
	if err != nil {
		log.Printf("storage: %v", err)
		return
	}
	s.pushEvents(id, evs)
}

// newMarks needs marking.
func (s *Server) newMarks(id string) (evs []wire.Event, err error) {
	if id == "" {
		return nil, nil
	}
	me, err := s.store.Session(id)
	if err != nil { // it was deleted just now
		return nil, nil
	}
	marks := s.store.Marks(id)
	var open, fresh []wire.AskMark
	for _, x := range s.asksUnder(id) {
		m := wire.AskMark{Session: x.ID, ID: x.ask.ID, Seq: x.ask.Seq, Private: private(me, x.Session)}
		if open = append(open, m); !slices.ContainsFunc(marks, m.Same) {
			fresh = append(fresh, m)
		}
	}
	mark := func(m wire.AskMark) { evs = append(evs, wire.Event{Kind: wire.Asked, Asked: &m}) }
	for _, m := range marks {
		if m.How == wire.AskLeft {
			if s.store.WasLeft(m.Session, m.ID) {
				continue
			}
			if m.How, m.By = s.store.EndOfAsk(m); m.How == wire.AskApproved { // it ran after all
				mark(m)
			}
		} else if !slices.ContainsFunc(open, m.Same) {
			m.How, m.By = s.store.EndOfAsk(m)
			mark(m)
		}
	}
	for _, m := range s.store.MarksDone(id) {
		if slices.Contains(slices.Collect(maps.Values(s.store.Withdrawn(m.Session))), m.Seq) { // that answer came too late
			m.How, m.By = wire.AskGone, ""
			mark(m)
		}
	}
	for _, m := range fresh {
		mark(m)
	}
	for _, m := range s.store.NewTells(id) {
		evs = append(evs, wire.Event{Kind: wire.Told, Told: &m})
	}
	return evs, nil
}

// forPage is what a page gets of the steps of a session. A mark gets the words of its
// question or its message, or only that it was on a local model. How such a one ended is not
// told either. The mark that ends a reply gets the answer. It
// also gets with which message a turn begins, and no more of that than the ID: a message that
// waited has its place there, and not where it was sent. That none begins, because somebody stopped
// it, a page gets as the step back if a choice waits again since then.
// With the message that made a list of steps one line comes that list, as it was then.
func (s *Server) forPage(id string, evs []wire.Event) []wire.Event {
	ofMessage := func(ev wire.Event) bool {
		return ev.Kind == wire.Got && strings.HasPrefix(ev.ID, wire.User+":")
	}
	if !slices.ContainsFunc(evs, func(ev wire.Event) bool {
		return ev.Kind == wire.Asked || ev.Kind == wire.Told || ev.Kind == wire.LeftChoice || ev.Kind == wire.User || ev.Kind == wire.Read || ev.Kind == wire.TakeBack || ofMessage(ev)
	}) {
		return visible(evs)
	}
	me, err := s.store.Session(id)
	if err != nil {
		return visible(evs)
	}
	out, closed := make([]wire.Event, 0, len(evs)), map[int64]bool{}
	for _, ev := range evs {
		if ev.Kind == wire.User || ev.Kind == wire.Read || ofMessage(ev) {
			if c, err := s.store.Closes(id, ev.Seq); err != nil {
				log.Printf("storage: %v", err)
			} else if c != nil && !closed[c.ID] { // once is enough, with the message if that is here
				ev.Closes, closed[c.ID] = c, true
			}
		}
		if ofMessage(ev) && !ev.OK {
			if c := s.openedBy(me, ev.Seq); c != nil {
				out = append(out, wire.Event{Seq: ev.Seq, At: ev.At, Kind: wire.TakeBack, ID: strings.TrimPrefix(ev.ID, wire.User+":"), OK: true, Why: wire.OrderStopped, Choice: c})
			}
		} else if ofMessage(ev) {
			out = append(out, wire.Event{Seq: ev.Seq, Kind: wire.Got, ID: strings.TrimPrefix(ev.ID, wire.User+":"), OK: true, Closes: ev.Closes})
		} else if ev.Kind == wire.LeftChoice || ev.Kind == wire.User {
			ev.Counts = false // also with an answer, that visible does not get
			out = append(out, s.choiceStep(me, ev)...)
		} else {
			if ev.Kind == wire.TakeBack {
				ev.Choice = s.openedBy(me, ev.Seq)
			}
			out = append(out, visible([]wire.Event{ev})...)
		}
	}
	for i := range out {
		if m := out[i].Told; out[i].Kind == wire.Told && m != nil {
			x, err := s.store.Session(m.Session)
			text, name, own := s.store.ReplyText(*m)
			if err == nil && private(me, x) || own && !me.Own {
				less := wire.ReplyMark{Session: m.Session, Seq: m.Seq, Private: true}
				if m.How != "" {
					less.How = wire.ReplyDone
				}
				out[i].Told = &less
			} else if m.How == "" {
				more := *m
				more.ID = name
				if out[i].Told = &more; m.Pressed == "" {
					out[i].Text = clip(text, 200)
				}
			} else if err == nil {
				out[i].Told, out[i].Text, _ = s.answerTold(me, x, *m)
			}
			continue
		}
		m := out[i].Asked
		if out[i].Kind != wire.Asked || m == nil {
			continue
		}
		x, err := s.store.Session(m.Session)
		if m.Private || err == nil && private(me, x) {
			less := wire.AskMark{Session: m.Session, ID: m.ID, Seq: m.Seq, Private: true}
			if m.How != "" {
				less.How = wire.AskGone
			}
			out[i].Asked = &less
		} else if m.How == "" { // the one that has a place in the conversation
			out[i].Text = s.store.AskText(*m)
		}
	}
	return out
}

// maxAnswer is how much of an answer to a reply a page gets. The thread has the rest.
const maxAnswer, maxProblem = 8 << 10, 500

// answerTold gives the mark that ends a reply as a page gets it, with the answer. Nothing is added if the
// thread is not surely under this coordinator any more, and nothing of it is ever stored here. With it
// comes the whole turn, for who compares it.
func (s *Server) answerTold(me, x wire.Session, m wire.ReplyMark) (*wire.ReplyMark, string, turnSaid) {
	if m.How == wire.ReplyUndone || s.coordinatorOver(x.ID) != me.ID || x.Asker != "" && x.Asker != me.ID && x.Asker != x.Parent {
		return &m, "", turnSaid{}
	}
	t, sure := s.answered(me, x, m)
	switch {
	case t.own && !me.Own:
		return &wire.ReplyMark{Session: m.Session, Seq: m.Seq, How: wire.ReplyDone, Private: true}, "", t
	case !sure:
		m.Says = wire.SaysUnsure
		return &m, "", t
	}
	m.Says, m.Why = wire.SaysAll, clip(t.wrong, maxProblem)
	switch {
	case t.said == "":
		m.Says = wire.SaysNothing
	case len(t.said) > maxAnswer:
		m.Says = wire.SaysPart
		return &m, beginOf(t.said, maxAnswer), t
	}
	return &m, t.said, t
}

// seen reports whether the user sees the answer to each reply that a report tells of in the conversation
// that gets the report: the same words, and no other turn of that reply since. A page from before that
// was possible does not say with a reply that it shows the answer.
func (s *Server) seen(me wire.Session, r ending) bool {
	x, err := s.store.Session(r.work.ID)
	if err != nil || me.Role != wire.Coordinator || private(me, x) {
		return false
	}
	n := 0
	for _, t := range r.turns {
		if !t.reply {
			continue
		}
		m := s.store.TellOf(me.ID, x.ID, t.first.Seq)
		if t.again || t.via != me.ID || !t.first.Shows || m.How == "" {
			return false
		}
		n++
		if is, _, got := s.answerTold(me, x, m); is.Private || is.Says == "" || is.Says == wire.SaysUnsure || got.said != t.said || got.wrong != t.wrong {
			return false
		}
	}
	return n > 0
}

// heldThread is a session under a coordinator, or that one itself, in which a person missed
// questions, or that is locked: at rest, and Workmate lets it do nothing, or not all, before a
// person says something there. Of one on a local model there is only that it waits.
type heldThread struct {
	Session string       `json:"session"`
	Way     []string     `json:"way"`              // as of a question; empty for the coordinator itself
	Since   int64        `json:"since,omitempty"`  // it is locked, or else the first of these ran out, in Unix milliseconds
	Locked  bool         `json:"locked,omitempty"` // because of what was missed, or with Alone
	Alone   bool         `json:"alone,omitempty"`  // locked because of too many messages in a row without a person
	Missed  []wire.Event `json:"missed,omitempty"` // the questions, the oldest first, at most maxMissed
	More    int          `json:"more,omitempty"`   // so many more, also those from when it was on a local model
	Said    string       `json:"said,omitempty"`   // the end of what it said last
	Mark    string       `json:"mark,omitempty"`   // what a press says of what it saw
	Busy    bool         `json:"busy,omitempty"`   // it is at work, so it reads a message when its turn ends
	Private bool         `json:"private,omitempty"`
}

const maxMissed, maxLastSaid = 3, 600

// heldUnder gives them: first what is locked without a missed question, then what was missed,
// the oldest first, and then the private ones.
func (s *Server) heldUnder(me wire.Session) []heldThread {
	out := []heldThread{}
	for _, x := range append([]threadAt{{me, []string{}}}, threadsUnder(s.store.List(), me.ID, s.inSight)...) {
		m, err := s.store.Missed(x.ID)
		if err != nil {
			continue
		}
		h := holdsOf(m)
		if h.locked = h.locked && s.linkOf(x.Computer) != nil; !h.locked && len(m.Left) == 0 {
			continue
		}
		if private(me, m.Session) {
			out = append(out, heldThread{Session: x.ID, Way: x.way, Private: true})
			continue
		}
		t := heldThread{Session: x.ID, Way: x.way, Locked: h.locked, Alone: h.locked && h.alone, Said: s.lastSaid(m.Session), Mark: h.mark, Busy: busy(m.Session)}
		if t.Since = m.Session.At; !h.locked {
			t.Since = m.Left[0].At
		}
		for _, z := range m.Left {
			if z.Own && !m.Session.Own || len(t.Missed) == maxMissed {
				t.More++
			} else if evs, err := s.store.Events(x.ID, z.Ask-1, z.Ask+1, 1); err == nil {
				t.Missed = append(t.Missed, visible(evs)...)
			}
		}
		out = append(out, t)
	}
	kind := func(t heldThread) int {
		switch {
		case t.Private:
			return 2
		case len(t.Missed)+t.More > 0:
			return 1
		}
		return 0
	}
	inorder.SortStable(out, func(a, b heldThread) int { return cmp.Or(cmp.Compare(kind(a), kind(b)), cmp.Compare(a.Since, b.Since)) })
	return out
}

// holds is what holds a session back until a person says something there.
type holds struct {
	locked bool   // it is at rest, and does nothing or not all
	alone  bool   // too many messages in a row did not come from a person, so one that leads starts and hears nothing
	mark   string // equal as long as a press would do the same
}

// holdsOf looks at the session alone, and not at its computer. What has a button of its own, such as a
// stop or a usage limit, is no lock.
func holdsOf(m store.Missed) (h holds) {
	x := m.Session
	h.alone = x.Role != "" && x.Alone >= maxAlone
	done := x.Role == wire.Lead && len(x.Tasks) > 0 && !slices.ContainsFunc(x.Tasks, func(t wire.Task) bool { return t.State != "done" })
	rests := !busy(x) && !x.Archived && x.Halter == "" && x.Limit == nil && !x.Cut
	h.locked = rests && !done && (h.alone || m.Vain && len(m.Left) > 0)
	h.mark = fmt.Sprintf("%d-%t-%t", m.Since, h.alone, x.Own)
	for _, z := range m.Left {
		h.mark += fmt.Sprintf("-%d", z.Ask)
	}
	return h
}

// goOnText is what a session hears of a press, on the model that gets it. What was asked on a local model
// goes to an outside one only as a number.
func goOnText(m store.Missed, own bool) string {
	const comes = "What could not reach you comes after this message."
	if len(m.Left) == 0 {
		return "The user lets you go on. " + comes
	}
	steps, hidden := []string{}, 0
	for _, x := range m.Left {
		if x.Own && !own {
			hidden++
		} else {
			steps = append(steps, "- "+x.Step+"\n")
		}
	}
	list := strings.Join(steps[:min(len(steps), maxLeft)], "")
	if more := len(steps) - maxLeft; more > 0 {
		list += fmt.Sprintf("- %d more\n", more)
	}
	if hidden > 0 {
		list += fmt.Sprintf("- %d more, from when this session was on a local model, so what that was is not told here\n", hidden)
	}
	text := "This comes from a button in Workmate that the user pressed; they wrote nothing with it. These questions ran out because nobody answered:\n" + list +
		"That was no approval, and this is none either. If a step still has to happen, ask for it again now, in the same way as before. Leave out what is not needed any more."
	if holdsOf(m).alone {
		text += " " + comes
	}
	return text
}

// ofPress makes the message of a press, if what waits there is still what the person saw.
func ofPress(m store.Missed, ev *wire.Event, mark string) error {
	h := holdsOf(m)
	if !h.locked && len(m.Left) == 0 || h.mark != mark {
		return refusal{http.StatusConflict, "Something changed here meanwhile, so nothing was sent."}
	}
	if ev.Pressed = wire.PressedOn; len(m.Left) > 0 {
		ev.Pressed = wire.PressedAsk
	}
	ev.Text = goOnText(m, ev.Own)
	return nil
}

// pressAgain makes the words of a press that is sent again anew, of what waits there now: some of it can
// have been answered since. If an agent had them and nothing waits any more, they stay as they were.
func pressAgain(m store.Missed, ev *wire.Event) error {
	had := slices.ContainsFunc(m.Session.Undone, func(x wire.Undone) bool { return x.Seq == ev.Again && x.Sent })
	if had && len(m.Left) == 0 {
		return nil
	}
	return ofPress(m, ev, holdsOf(m).mark)
}

// lastSaid is the end of what an agent said last. If that was on a local model and it is on an outside
// one now, or it is not certain, there is nothing.
func (s *Server) lastSaid(x wire.Session) string {
	said, turn := "", ""
	for before, n := int64(0), 0; n < 8; n++ {
		evs, err := s.store.Events(x.ID, 0, before, 500)
		if err != nil || len(evs) == 0 {
			break
		}
		for _, ev := range slices.Backward(evs) {
			switch {
			case said == "":
				if ev.Kind != wire.Text || ev.Parent != "" || ev.Tool == wire.Self || ev.Alone || strings.TrimSpace(ev.Text) == "" {
					continue
				}
				if said = strings.TrimSpace(ev.Text); utf8.RuneCountInString(said) > maxLastSaid {
					all := []rune(said)
					said = "…" + string(all[len(all)-maxLastSaid+1:])
				}
				if x.Own {
					return said
				}
			case turn == "":
				if ev.Kind == wire.Got && ev.OK && strings.HasPrefix(ev.ID, wire.User+":") {
					turn = ev.ID
				}
			case ev.Kind == wire.User && store.CommandID(ev) == turn:
				if ev.Own {
					return ""
				}
				return said
			}
		}
		before = evs[0].Seq
	}
	return ""
}

// fitsUnder says whether what a person says to a coordinator can mean something for the count or the lock
// of this session, as it is now: a lead right under it. What was stopped, put away or taken over stays as
// it is, and so does what is on a local model.
func fitsUnder(boss string, x wire.Session) bool {
	return x.Role == wire.Lead && x.Parent == boss && x.Halter == "" && !x.Archived && x.Next == "" && !x.Own
}

// countsIn says whether a message of a person to a coordinator counts in this session too: it is not
// locked, and has something to count.
func countsIn(boss string, x wire.Session) bool {
	return fitsUnder(boss, x) && x.Alone > 0 && x.Alone < maxAlone
}

// countUnder lets a message of a person to a coordinator count in its leads, and gives those. It starts
// nothing there, and lifts no lock.
func (s *Server) countUnder(boss, message string) (leads []string) {
	may := func(x wire.Session) bool { return countsIn(boss, x) }
	for _, x := range s.store.List() {
		if !may(x) {
			continue
		}
		if evs, err := s.store.Count(x.ID, message, may); err != nil {
			log.Printf("storage: %v", err)
		} else if len(evs) > 0 {
			leads = append(leads, x.ID)
		}
	}
	s.countsBack(boss) // a person can have taken it back meanwhile
	return leads
}

// countsBack makes the counts in the leads of a coordinator again what they would be without the messages
// that a person took back from it. It compares, so it does not matter how often it runs.
func (s *Server) countsBack(boss string) {
	gone := s.store.Uncounted(boss)
	if len(gone) == 0 {
		return
	}
	for _, x := range s.store.List() {
		if x.Role != wire.Lead || x.Parent != boss {
			continue
		}
		if evs, err := s.store.Uncount(x.ID, gone); err != nil {
			log.Printf("storage: %v", err)
		} else if len(evs) > 0 {
			s.pushRow(x.ID)
		}
	}
}

const showWaiting = "show_waiting"

// superviseWaiting shows the user what waits for them, in the conversation of the coordinator that they
// ask. All that its model hears is whether they wrote something in this turn. It never hears whether
// something waits: the answer does not hang on that, so this may not look at it.
func (s *Server) superviseWaiting(me wire.Session) (wire.SupervisorAnswer, error) {
	if me.Role != wire.Coordinator {
		return wire.SupervisorAnswer{}, errors.New("only a coordinator shows what waits for the user")
	}
	evs, is, err := s.store.Show(me.ID)
	if err != nil {
		return wire.SupervisorAnswer{}, errStorage
	}
	if !is {
		return wire.SupervisorAnswer{Text: "Workmate shows nothing now, because the user wrote nothing in this turn. They see it once they ask."}, nil
	}
	s.pushEvents(me.ID, evs)
	return wire.SupervisorAnswer{Text: "Workmate shows the user here all that waits for them, with buttons. Do not repeat it, and do not guess what is in it. Say only how the rest is."}, nil
}

// waitsUnder tells a page what waits under a coordinator, the oldest first.
func (s *Server) waitsUnder(w http.ResponseWriter, r *http.Request, _ caller) {
	me, err := s.store.Session(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	if me.Role != wire.Coordinator {
		http.Error(w, "this session is no coordinator", http.StatusNotFound)
		return
	}
	out, until := []waitingAsk{}, map[string]map[string]int64{}
	for _, x := range s.asksUnder(me.ID) {
		if private(me, x.Session) {
			out = append(out, waitingAsk{Session: x.ID, Way: x.way, Private: true, Event: wire.Event{Kind: x.ask.Kind, ID: x.ask.ID}})
			continue
		}
		if until[x.ID] == nil {
			until[x.ID] = s.until(x.Session)
		}
		out = append(out, waitingAsk{Session: x.ID, Way: x.way, Until: until[x.ID][x.ask.ID], Event: visible([]wire.Event{x.ask})[0]})
	}
	all := map[string]any{"asks": out, "held": s.heldUnder(me), "replies": true} // an older server takes a reply for a message in the session itself
	if list := s.openChoices(me, r.URL.Query().Get("of")); len(list) > 0 {
		all["choices"] = list
	}
	reply(w, all)
}
