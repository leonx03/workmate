package server

import (
	"math"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// What a report on work with a reply in it tells. It goes to who leads the thread. What a person
// typed in the thread itself, or another session gave it, is not for that one, and neither is what
// the agent said because of it. So a turn is only told if it is certain whose it is:
//
//  1. The app said that the turn of a message began, with OK, and no other turn went on then. What the
//     agent began by itself just before it had that message is no part of it; see Alone of an event.
//  2. That message is work of who leads the thread, or a reply that this one may hear. If the turn
//     finishes more messages, or goes on after a cut, that is so for each message that it began with,
//     and nothing that is not certain went on since the cut.
//  3. A message of Workmate itself, and what the agent begins by itself, can go on with anything that
//     was asked there before. So a turn of that kind is only certain if nobody else ever gave work there
//     before it, also not with a message that was refused.
//  4. No message of a person joined it; see Read of an event. What the agent says after that can be about
//     either of the two. What it said before it is told.
//
// Nothing else is told, and the report says that something is left out. Who adds a way in which a
// turn can begin or go on has nothing to do here: it is left out until it is in this list.

// turnSaid is one turn since the last report, for work in which the user replied. What it holds of
// what was said is certain.
type turnSaid struct {
	reply  bool   // the user began it, from the conversation of the coordinator Via
	via    string // that coordinator
	wrote  string // what the user wrote; empty with never
	never  bool   // it was stopped before an agent got it, so no model gets its words
	again  bool   // it began before the last report, so that has those words
	self   bool   // no message of somebody began it, but one of Workmate, or the agent did it by itself
	alone  bool   // the last of those
	own    bool   // on a local model: what an outside one may not read
	undone bool   // no agent did anything with it

	said, before string    // its last text, and the one before that
	more         bool      // it said more than that
	wrong        string    // how it went wrong
	with         *turnSaid // it ended on a usage limit, and this one finished it too
	shares       bool      // it finished more messages than the one that it began with
	hid          bool      // a part of it is not certain, and left out

	first wire.Event // the message that it began with
	mixed bool       // the agent did something in it that is not certain, and can go on with that
	joins bool       // its message joined another turn
	in    bool       // it is in the list
	at    int64      // its last step so far
	spoke int64      // the step of its last text
}

// goingOn is a part of a turn, from where it began or went on until it ended or was cut off.
type goingOn struct {
	*turnSaid
	sure bool // rules 1, 2 and 3
	news bool // the last report does not have it
}

// turnsOf gives what came of each turn since the last report of which it is certain that it belongs
// to who hears this. A turn that was cut off and went on is one, and if the report about it came in
// between, it is here with what it said after that. The list is nil if there is no reply that this one
// may hear. Asked says of a question that it is certain too, and is nil if nobody ever replied. Left
// says what is left out.
func (s *Server) turnsOf(x wire.Session) (list []turnSaid, asked func(leftStep) bool, left string) {
	return s.turnsIn(x, span{since: s.store.Heard(x.Asker, x.ID), upto: s.store.HeardUpto(x.Asker, x.ID), last: x.Last})
}

// span is a part of a conversation: from behind the message that the last report was about, and behind
// the last step that this can have in it, up to a last step. What began at from, before all that, can
// still go on in it.
type span struct{ since, upto, last, from int64 }

// turnsIn does it for another part than what came since the last report.
func (s *Server) turnsIn(x wire.Session, part span) (list []turnSaid, asked func(leftStep) bool, left string) {
	since, upto, onward, wrote := part.since, part.upto, s.store.Onward(x.ID), s.store.Wrote(x.ID)
	undone, never, replied, replies := map[int64]bool{}, s.store.Never(x.ID), false, s.store.Replies(x.ID)
	leads := map[string]bool{x.Asker: true, x.Parent: true}
	for _, id := range append(s.store.Earlier(x.Asker), s.store.Earlier(x.Parent)...) { // the lead before this one gave that work
		leads[id] = true
	}
	// The words of a reply are for who is between this session and the coordinator where they were typed.
	hears := func(via string) bool { return x.Asker == via || x.Asker == x.Parent }
	for _, r := range replies {
		leads[r.Via] = true
		undone[r.Seq] = r.How == wire.ReplyUndone
		replied = replied || hears(r.Via)
	}
	if len(replies) == 0 {
		return nil, nil, ""
	}
	belongs := func(from, via string) bool {
		if from != "" {
			return leads[from]
		}
		return via != "" && hears(via)
	}
	typed, other, hid := false, false, false // what is left out
	// alone reports whether nobody else gave work there before this step.
	alone := func(seq int64) bool {
		return !slices.ContainsFunc(wrote, func(w store.Writer) bool { return w.First < seq && !belongs(w.From, w.Via) })
	}
	leaves := func(now goingOn, seq int64) {
		now.hid, hid = true, true
		for _, w := range wrote {
			if w.First < seq && !belongs(w.From, w.Via) {
				typed, other = typed || w.From == "", other || w.From != ""
			}
		}
	}

	turns := map[int64]*turnSaid{} // by the message that it began with
	unsure := int64(0)             // where the last part that is not certain ended
	begins, took := map[string]wire.Event{}, map[string]bool{}
	var now goingOn
	turned, refused := false, []*turnSaid{} // messages that no turn began with, before their end came
	open := 0                               // turns that a message began, before their end came: more than one with an older app
	var doubt *turnSaid                     // a turn of which the end can be the next one, or the one before that
	sent, news, own, questions := []*turnSaid{}, since == 0 || upto > 0, false, map[string]bool{}
	begin := func(ev wire.Event) *turnSaid {
		t := &turnSaid{first: ev, reply: ev.Reply() && hears(ev.Via), via: ev.Via, self: ev.ByWorkmate() || ev.Cut != "", own: ev.Own, undone: undone[ev.Seq], never: never[ev.Seq], again: ev.Seq <= since}
		if t.reply && !t.never {
			t.wrote = ev.Text
		}
		turns[ev.Seq] = t
		return t
	}
	var all []*turnSaid // in the order in which they began: what goes on after an update is before a message that waits
	joins := func(t *turnSaid) {
		if !t.in {
			t.in, all = true, append(all, t)
		}
	}
	// later takes that the last report can have come while it was at this, and does not have the rest.
	later := func(seq int64) {
		if !now.news && upto > 0 && seq > upto {
			now.news = true
			joins(now.turnSaid)
		}
	}
	// What goes on since the last report can have begun long before it.
	from := since
	if part.from > 0 {
		from = min(from, part.from)
	}
	for seq, of := range onward {
		for _, first := range of {
			if seq > since && first > 0 {
				from = min(from, first)
			}
		}
	}
	for after := max(from-1, 0); after < part.last; {
		evs, err := s.store.Events(x.ID, after, after+501, 500)
		if err != nil || len(evs) == 0 {
			break
		}
		for _, ev := range evs {
			if ev.Seq > part.last { // the next report has that
				break
			}
			switch ev.Kind {
			case wire.User:
				begins[store.CommandID(ev)] = ev
				news = news || ev.Seq > since
				of := onward[ev.Seq]
				if len(of) > 0 && of[0] > 0 {
					if t := turns[of[0]]; t != nil {
						t.own = t.own || ev.Own
					}
					break
				}
				t := begin(ev)
				if ev.Seq > since && !t.self {
					sent = append(sent, t)
					if ev.From == "" && !t.reply {
						typed = true
					} else if ev.From != "" && !leads[ev.From] {
						other = true
					}
				}
			case wire.Got:
				msg, known := begins[ev.ID]
				if !known && !strings.HasPrefix(ev.ID, wire.User+":") && !strings.HasPrefix(ev.ID, wire.Compact+":") {
					break // it only has it, or it is about something else
				}
				took[ev.ID] = true
				if !ev.OK { // no turn begins with it, and what went on goes on
					t := turns[msg.Seq]
					if refused = append(refused, t); t != nil && !t.self && msg.Seq > since {
						joins(t)
					}
					break
				}
				on := now.turnSaid != nil // rule 1
				if on && !now.self {
					now.hid = true // its end did not come, so it can say more
				}
				if known || strings.HasPrefix(ev.ID, wire.User+":") {
					open++
				}
				if !known {
					now = goingOn{turnSaid: &turnSaid{self: true}, news: news && ev.Seq > upto}
					break
				}
				of := slices.Clone(onward[msg.Seq])
				if len(of) == 0 {
					of = []int64{0}
				}
				if of[0] == 0 {
					of[0] = msg.Seq
				}
				t := turns[of[0]]
				if t == nil { // the store does not know it either
					t = begin(msg)
				}
				t.shares = t.shares || len(of) > 1
				now = goingOn{turnSaid: t, sure: ev.OK && !on, news: msg.Seq > since && ev.Seq > upto}
				own = msg.Own
				for i, seq := range of {
					p := turns[seq]
					if p == nil || p.self || p.mixed {
						now.sure = now.sure && alone(ev.Seq) // rule 3
					} else {
						now.sure = now.sure && belongs(p.first.From, p.first.Via) // rule 2
					}
					if p != nil && p.at > 0 && p.at < unsure { // go on can be with that
						now.sure = false
					}
					if i > 0 && p != nil && now.news && !p.joins {
						p.wrong, p.with = "", t
					}
				}
				if now.news {
					t.wrong = "" // it goes on, so that was no end
					joins(t)
					if !now.sure && ev.OK {
						leaves(now, ev.Seq)
					}
				}
			case wire.Read: // rule 4
				if took[ev.ID] {
					break // a turn began with it, or it joined one already
				}
				took[ev.ID] = true
				if now.turnSaid == nil {
					now = goingOn{turnSaid: &turnSaid{self: true, alone: true, own: own}, news: ev.Seq > max(since, upto)}
					if now.news {
						joins(now.turnSaid)
					}
				}
				later(ev.Seq)
				now.sure, now.mixed, now.at = false, true, ev.Seq
				if now.news {
					leaves(now, ev.Seq)
				}
				if msg, known := begins[ev.ID]; known && turns[msg.Seq] != nil {
					t := turns[msg.Seq]
					if t.hid, t.mixed, t.joins, t.at = true, true, true, ev.Seq; !t.self && now.news {
						joins(t)
					}
				}
			case wire.Text, wire.Tool, wire.Ask:
				if ev.Tool == wire.Self {
					break
				}
				if now.turnSaid == nil {
					now = goingOn{turnSaid: &turnSaid{self: true, alone: true, own: own}, sure: news && alone(ev.Seq), news: ev.Seq > max(since, upto)}
					if now.news {
						joins(now.turnSaid)
					}
				}
				later(ev.Seq)
				now.at = ev.Seq
				sure := now.sure && !ev.Alone
				if !sure { // Alone: the agent began this before it had the message
					now.mixed = true
				}
				if ev.Kind == wire.Ask {
					questions[ev.ID] = sure && !now.mixed
				}
				if ev.Kind != wire.Text || !now.news {
					break
				}
				if !sure {
					leaves(now, ev.Seq)
					break
				}
				now.more = now.more || now.said != ""
				now.before, now.said, now.spoke = now.said, ev.Text, ev.Seq
			case wire.Turned:
				turned = ev.Turn != nil && !ev.Turn.Own
			case wire.Done, wire.Stopped:
				// The end of a turn has what that took before it, and that of a refused message has not.
				if len(refused) > 0 && !turned && ev.Kind == wire.Done {
					if t := refused[0]; t != nil {
						t.wrong = ev.Text
					}
					if doubt != nil && ev.Text != "" {
						doubt.hid, hid = true, true
					}
					if refused = refused[1:]; len(refused) == 0 {
						doubt = nil
					}
					now.sure = now.sure && ev.Text != "" // else it can be the end of that turn too
					break
				}
				// With both, nobody knows which of the ends that come now is of which: no text goes to any of them.
				both := len(refused) > 0 && turned && ev.Kind == wire.Done
				if both {
					clear(refused)
					doubt = now.turnSaid
					if ev.Text != "" && now.turnSaid != nil {
						now.hid, hid = true, true
					}
				}
				if turned = false; now.turnSaid != nil {
					later(ev.Seq)
					if now.at = ev.Seq; !now.sure || now.mixed {
						unsure = ev.Seq
					}
				}
				if open = max(open-1, 0); ev.Kind == wire.Stopped {
					open = 0
					if now.turnSaid == nil && len(refused) > 0 && refused[0] != nil {
						refused[0].wrong = ev.Text
					}
					refused, doubt = nil, nil
				}
				if !both && now.turnSaid != nil && now.news && (ev.Text != "" || ev.Cut != "") {
					if !now.sure || now.mixed {
						if ev.Text != "" {
							leaves(now, ev.Seq)
						}
					} else if now.wrong = ev.Text; store.SameError(now.said, ev.Text) { // it said the error as a text too
						now.said = now.before
					}
				}
				if !both && now.turnSaid == nil && ev.Kind == wire.Done && ev.Text != "" && ev.Seq > max(since, upto) {
					hid = true // of a turn that began before all this
				}
				if now = (goingOn{}); open > 0 { // the turn of another message goes on, and nobody knows which
					now = goingOn{turnSaid: &turnSaid{self: true, own: own, mixed: true, hid: true}, news: news && ev.Seq > upto}
				}
			}
		}
		after = evs[len(evs)-1].Seq
	}

	asked = func(z leftStep) bool {
		if z.of != "" { // of a session that this lead started, for whoever that was
			return alone(math.MaxInt64)
		}
		return questions[z.ID]
	}
	if !replied { // another one, that gave work here later: for that one it is as if there was no reply
		return nil, asked, ""
	}
	list = []turnSaid{} // also if all of it is left out: who asks may not take the last text then
	for _, t := range append(all, slices.DeleteFunc(sent, func(t *turnSaid) bool { return t.in })...) {
		if t.self && t.said == "" && t.wrong == "" || !t.self && !belongs(t.first.From, t.first.Via) {
			continue
		}
		// What the reports of its own sessions brought goes on with the same work.
		if n := len(list); t.self && n > 0 && !list[n-1].reply && !list[n-1].hid && list[n-1].with == nil {
			was := list[n-1]
			if was.at > t.at { // that one went on after this
				was, *t = *t, was
			}
			if was.spoke > t.spoke {
				t.said, t.spoke = was.said, was.spoke
			}
			t.more = true
			t.own = t.own || was.own
			list[n-1] = *t
			continue
		}
		list = append(list, *t)
	}
	if typed {
		left = userWrote
	}
	if other {
		left += " Another session gave work here in the meantime, and what came of that is left out."
	}
	if hid && !typed && !other {
		left = " A part of what it said is left out, because it is not certain that it belongs to this work."
	}
	return list, asked, left
}

// answered gives what a thread answered to a reply, for the page of the coordinator from where that
// was sent. That is the last text of the turn of that reply, if it is certain that this is about nothing
// else: so not if the turn finished another message too, also one that this coordinator may hear.
func (s *Server) answered(me, x wire.Session, m wire.ReplyMark) (t turnSaid, sure bool) {
	if m.End == 0 {
		return t, false
	}
	part := span{since: m.Seq - 1, last: m.End}
	for _, r := range s.store.Replies(x.ID) {
		if r.Seq == m.Seq {
			part.from = r.From
		}
	}
	x.Asker = me.ID // who hears it, whoever that is by now
	list, _, _ := s.turnsIn(x, part)
	i := slices.IndexFunc(list, func(t turnSaid) bool { return t.first.Seq == m.Seq && t.reply })
	if i < 0 {
		return t, false
	}
	t = list[i]
	return t, !t.hid && !t.mixed && !t.joins && !t.shares && !t.undone && t.with == nil
}

const userWrote = " The user wrote in this session in the meantime, and what it said to that is left out."
