package server

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	maxPlaces  = 20
	placeSize  = 300 // characters around what was found
	placeAfter = 200 // of those, from what was found on
	maxUsed    = 300 // characters about the use of one tool
	backRoom   = 300 // bytes of maxRead, for the lines around what was said
)

const lookBack = "look_back"

// ownUse is the use of a tool that is not told: it is a search in the conversation, or
// what came of it is a step of its own.
func ownUse(name string) bool {
	return name == lookBack || name == "keep_state" || name == "keep_decision" || name == leaveChoice || name == nothingForUser || name == showWaiting
}

var errNotRead = errors.New("this conversation could not be read now; try it again later, and tell the user if it stays so")

// told is one step of a conversation, as the one that looks back reads it.
type told struct {
	seq, at int64
	who     string
	text    string
	line    bool // it stands on the line of its number
	before  spokenTo
}

func (t told) head(more string) string {
	end := ":\n"
	if t.line {
		end = ": "
	}
	return fmt.Sprintf("#%d, %s, %s%s%s", t.seq, time.UnixMilli(t.at).UTC().Format("2006-01-02 15:04"), t.who, more, end)
}

// superviseBack lets a coordinator read its own conversation, and no other one. It goes
// by the steps on disk, so it does not matter what its agent still has of them.
func (s *Server) superviseBack(me wire.Session, q wire.SupervisorAsk) (wire.SupervisorAnswer, error) {
	words := strings.Fields(strings.ToLower(q.Find))
	switch {
	case me.Role == wire.Coordinator && q.Open && q.Find == "" && q.From >= 0 && q.Skip >= 0 && (q.From > 0 || q.Skip == 0):
		return s.backOpen(me, q.From, q.Skip)
	case me.Role == wire.Coordinator && q.Open:
		return wire.SupervisorAnswer{}, errors.New("open goes alone, or with from and skip to read on; without open, find searches all of the conversation")
	case me.Role != wire.Coordinator:
		return wire.SupervisorAnswer{}, errors.New("only a coordinator looks back this way")
	case q.From < 0 || q.Skip < 0 || q.From == 0 && (q.Skip > 0 || q.Find != "" && len(words) == 0):
		return wire.SupervisorAnswer{}, errors.New("give words to find, or from: the number to read on from, where 1 is the beginning; or nothing at all, for what is kept")
	case len(words) > 0:
		return s.backFind(me, words, q.From)
	case q.From == 0:
		return s.backKept(me)
	}
	return s.backRead(me, q.From, q.Skip)
}

// backFind gives the last places with all of these words, before a number if there
// is one.
func (s *Server) backFind(me wire.Session, words []string, before int64) (wire.SupervisorAnswer, error) {
	list, older := []string{}, 0
	seqs := []int64{}
	err := s.back(me, func(t told) {
		if before > 0 && t.seq >= before {
			return
		}
		at := found(t.text, words)
		if at < 0 {
			return
		}
		place, from := around(t.text, at)
		more := ""
		if len(t.text) > maxRead-backRoom && from > 0 {
			more = fmt.Sprintf(" (a long one: skip %d reads from here)", from)
		}
		t.line = true
		list, seqs = append(list, t.head(more)+place), append(seqs, t.seq)
		if len(list) > maxPlaces {
			list, seqs, older = list[1:], seqs[1:], older+1
		}
	})
	if err != nil {
		return wire.SupervisorAnswer{}, errNotRead
	}
	if len(list) == 0 {
		where := "in this conversation"
		if before > 0 {
			where = fmt.Sprintf("before number %d", before)
		}
		return wire.SupervisorAnswer{Text: "Nothing " + where + " has all of these words. Try fewer or other words, or read it with from."}, nil
	}
	var b strings.Builder
	b.WriteString("The newest first, with times in UTC. With from and one of these numbers you read all of it.\n\n")
	for i := len(list) - 1; i >= 0; i-- {
		b.WriteString(list[i] + "\n\n")
	}
	if older > 0 {
		fmt.Fprintf(&b, "There are %d more before these: give the same words with from %d.", older, seqs[0])
	} else {
		b.WriteString("There are no more before these.")
	}
	return wire.SupervisorAnswer{Text: b.String()}, nil
}

// backRead gives what was said from a number on, as much as fits. What does not fit
// comes next, whole. Only what is too long for any answer is cut: skip says how many
// bytes of the first one were given already.
func (s *Server) backRead(me wire.Session, from int64, skip int) (wire.SupervisorAnswer, error) {
	return backPage("", from, skip, func(each func(told)) error { return s.back(me, each) })
}

// backPage gives a page of steps. With is what to give besides the number, to go on.
func backPage(with string, from int64, skip int, steps func(each func(told)) error) (wire.SupervisorAnswer, error) {
	var b strings.Builder
	last, end := int64(0), ""
	err := steps(func(t told) {
		last = t.seq
		if t.seq < from || end != "" {
			return
		}
		text, more, at := t.text, "", 0
		if t.seq == from && skip > 0 {
			at = min(skip, len(text))
			for at < len(text) && !utf8.RuneStart(text[at]) {
				at--
			}
			text, more = text[at:], fmt.Sprintf(" (from byte %d on)", at)
		}
		head := t.head(more)
		if room := maxRead - backRoom - b.Len() - len(head); len(text) > room {
			if b.Len() > 0 {
				end = fmt.Sprintf("Go on with %sfrom %d.", with, t.seq)
				return
			}
			text = beginOf(text, room)
			end = fmt.Sprintf("Number %d is longer, %d bytes in all: go on with %sfrom %d and skip %d.", t.seq, len(t.text), with, t.seq, at+len(text))
		}
		b.WriteString(head + text + "\n\n")
	})
	if err != nil {
		return wire.SupervisorAnswer{}, errNotRead
	}
	if b.Len() == 0 {
		return wire.SupervisorAnswer{Text: fmt.Sprintf("There is nothing from number %d on. The last one is %d.", from, last)}, nil
	}
	if end == "" {
		end = "That is the end."
	}
	return wire.SupervisorAnswer{Text: "Times are in UTC.\n\n" + b.String() + end}, nil
}

// back goes through a conversation from its first step: messages, answers, reports,
// and which tools were used. Not what those gave back, not what a subagent did, and
// no summary, which only repeats what stands here already. The uses of look_back stay
// out too, or a search would find the searches before it, and so do those of what is
// kept, which stands here itself. What was stored after me was
// read is left out: whether that still comes by itself is not known here. Neither is the
// error of a usage limit in it, that an agent can give as an ordinary text just before the
// end of its turn: those are no words of it.
func (s *Server) back(me wire.Session, every func(told)) error {
	var last []told // the same text, perhaps more than once, until it is known what it was
	flush := func() {
		for _, t := range last {
			every(t)
		}
		last = nil
	}
	each := func(t told) { flush(); every(t) }
	defer flush()
	var end wire.Event
	waits, stops, never, void := s.waits(me.ID), s.store.Stops(me.ID), s.store.Never(me.ID), s.store.Withdrawn(me.ID)
	asks, own := map[string]wire.Event{}, false // own: the model was an own one at that step
	return s.store.Walk(me.ID, func(ev wire.Event) {
		if ev.Seq > me.Last {
			return
		}
		t := told{seq: ev.Seq, at: ev.At}
		switch ev.Kind {
		case wire.Done:
			end = ev
			return
		case wire.Limited:
			if n := len(last); n > 0 && ev.Seq == end.Seq+1 && ev.Limited != nil && !ev.Limited.Held && store.SameError(last[n-1].text, end.Text) {
				last = nil
			}
			return
		case wire.User:
			own = ev.Own
			if t.who, t.text = s.backMessage(me, ev); never[ev.Seq] {
				t.text = neverTold
			}
		case wire.Compact: // what has to stay, in the words of a person
			if t.who, t.text = "the user, who asked for a summary", ev.Text; ev.Text == "" {
				return
			} else if never[ev.Seq] {
				t.text = neverTold
			}
		case wire.Text:
			if ev.Parent != "" {
				return
			}
			if t.who, t.text = "you", ev.Text; ev.Tool == wire.Self {
				t.who = "Workmate"
			}
		case wire.Tool:
			name := strings.TrimPrefix(ev.Tool, "mcp__workmate__")
			if ev.Parent != "" || ownUse(name) {
				return
			}
			t.line, t.who, t.text = true, "you used "+clip(name, 80), usedFor(me, ev, own, maxUsed)
			if ev.Tool == wire.Self {
				t.who = "Workmate"
			}
		case wire.KeptState:
			t.who, t.text = "you kept your state", signed(ev.Text)
		case wire.Decided:
			if ev.Decision == nil {
				return
			}
			d := s.decisionFor(me, *ev.Decision)
			if t.who, t.text = "you kept the decision "+d.ID+" of the user, about "+d.About+partOf(d), d.Words; d.Done != 0 {
				t.who, t.text = "you put away the decision "+d.ID+" of the user, about "+d.About+partOf(d), d.Words+"\n\nThe reason: "+d.Why
			}
			t.text = signed(t.text)
		case wire.Ask:
			asks[ev.ID] = heardAs(me, ev, own)
			return
		case wire.Answer:
			ask, open := asks[ev.ID]
			if delete(asks, ev.ID); !open { // the computer can repeat what a phone said
				return
			}
			var is bool
			if void[ev.Seq] != 0 { // you never heard it, and it counts for nothing
				ev = wire.Event{By: "cancelled"}
			}
			if t.who, t.text, is = backAnswer(ask, ev); !is {
				return
			}
			t.line = true
		default:
			return
		}
		if halt := stopNote(stops, ev.Seq); halt != "" {
			t.who += halt
		} else if waits[ev.Seq] {
			t.who += " (if you did not get this yet, it still comes to you by itself, so do nothing with it now)"
		}
		if ev.Kind == wire.Text && t.who == "you" {
			if n := len(last); n > 0 && last[n-1].text != t.text {
				flush()
			}
			last = append(last, t)
			return
		}
		each(t)
	})
}

// usedFor says for what a tool was used. Own says that the model was an own one then.
func usedFor(me wire.Session, ev wire.Event, own bool, most int) string {
	what := ev.Text
	if what == "" && (me.Own || !own) { // it can name what does not go to an outside model
		what = ev.Detail
	}
	return clip(what, most)
}

// neverTold stands for the words of a message that was stopped before a model got them.
const neverTold = "(You never got this, so its words are not here.)"

// stopNote says of a message that a person stopped the work on it, so that it does not
// read as an order that is still open.
func stopNote(stops map[int64]bool, seq int64) string {
	before, is := stops[seq]
	switch {
	case !is:
		return ""
	case before:
		return " (the user stopped this before you began with it, so it is no order any more)"
	}
	return " (the user stopped your turn on this)"
}

// backMessage says who wrote a message, and what. Only what comes from no session, and
// does not go on with a turn, is of a person. The rest stands behind a sign on each
// line, so that nothing in it looks like a step of its own.
func (s *Server) backMessage(me wire.Session, ev wire.Event) (who, text string) {
	if said, before, is := s.saidFor(me, ev); is && ev.Answers != nil {
		text = before.tell() + said
	} else {
		text = s.wordsFor(me, ev)
	}
	if !me.Own {
		text = store.ToldOutside(ev, text)
	}
	for _, f := range ev.Files {
		text += "\n[added file: " + f.Name + "]"
	}
	if ev.From == "" && ev.Cut == "" && ev.Pressed == "" {
		return "the user", text
	}
	who = "Workmate"
	if ev.From != "" && ev.From != me.ID && (ev.About > 0 || len(ev.Faults)+len(ev.Lands)+len(ev.Checks) == 0) {
		who = s.threadName(me, ev.From)
	}
	if ev.Own && !me.Own {
		text = "This was written for a local model, so it does not go to an outside model."
	}
	return who, signed(text)
}

func signed(text string) string { return "> " + strings.ReplaceAll(text, "\n", "\n> ") }

// byPerson gives the words of a person in a step, if it has any. What Workmate put
// before the first message, to begin with a skill, is not theirs, and neither is what it says for a press.
func byPerson(ev wire.Event) (string, bool) {
	switch {
	case ev.Pressed != "": // they wrote nothing with it
	case ev.Kind == wire.User && ev.From == "" && ev.Cut == "":
		return strings.TrimPrefix(ev.Text, "/"+wire.Coordinator+" "), true
	case ev.Kind == wire.Compact && ev.Text != "": // what has to stay
		return ev.Text, true
	}
	return "", false
}

func (s *Server) threadName(me wire.Session, id string) string {
	x, err := s.store.Session(id)
	if err != nil {
		return "a session that is gone"
	}
	if private(me, x) {
		return "the session " + x.ID + " (on a local model)"
	}
	return fmt.Sprintf("the session %s %q", x.ID, clip(x.Title, 80))
}

// nobody reports whether a question ended without an answer of a person.
func nobody(ev wire.Event) bool { return ev.Unanswered() }

// heardAs gives a question as the model of a coordinator may hear it, or a person if me.Own
// is set for that. Own says that it had a local model then. What it was about can name what does
// not go to an outside one; of a merge it is only the pull request.
func heardAs(me wire.Session, ask wire.Event, own bool) wire.Event {
	switch {
	case me.Own && ask.Tool == wire.PrivateFile:
		first, _, _ := strings.Cut(ask.Detail, "\n")
		if name, is := strings.CutPrefix(first, "file: "); is {
			ask.Text = name
		}
	case me.Own || ask.Tool == mergeTool:
	case own:
		ask.Tool, ask.Text = ask.Tool+" (not told for what, because that was on a local model)", ""
	default:
		return ask.Unnamed()
	}
	return ask
}

// backAnswer tells what a person said to a question. One that ended without them is no
// refusal, and of a subagent it is not told.
func backAnswer(ask, ev wire.Event) (who, text string, is bool) {
	what := ask.Tool
	if ask.Text != "" {
		what += ": " + clip(ask.Text, maxUsed)
	}
	if ask.Parent != "" {
		what = "a subagent, " + what
	}
	if nobody(ev) {
		return "Workmate", "nobody answered the question about " + what, ask.Parent == ""
	}
	switch {
	case !ev.OK:
		return "the user", "no to " + what, true
	case ev.Keep == wire.ThisSession:
		return "the user", "yes, for this whole session, to " + what, true
	case ev.Keep == wire.ThisComputer:
		return "the user", "yes, for every program on the computer until the session ends, to " + what, true
	case ev.Keep == wire.Always:
		return "the user", "yes, always, to " + what, true
	}
	return "the user", "yes to " + what, true
}

// found says where the words stand in a text that has them all, or -1: where they
// stand together, or else the first of them. Capitals do not count.
func found(text string, words []string) int {
	low := strings.ToLower(text)
	for _, w := range words {
		if !strings.Contains(low, w) {
			return -1
		}
	}
	at := strings.Index(low, strings.Join(words, " "))
	if at < 0 {
		at = strings.Index(low, words[0])
	}
	// A small letter can take more or fewer bytes, but it stays one character.
	n := utf8.RuneCountInString(low[:at])
	for i := range text {
		if n == 0 {
			return i
		}
		n--
	}
	return len(text)
}

// around gives the characters around a place on one line, and where they begin.
func around(text string, at int) (place string, from int) {
	from, to, n := at, at, 0
	ahead := func(most int) {
		for ; n < most && to < len(text); n++ {
			_, size := utf8.DecodeRuneInString(text[to:])
			to += size
		}
	}
	ahead(placeAfter)
	for ; n < placeSize && from > 0; n++ {
		_, size := utf8.DecodeLastRuneInString(text[:from])
		from -= size
	}
	ahead(placeSize)
	place = strings.Join(strings.Fields(text[from:to]), " ")
	if from > 0 {
		place = "…" + place
	}
	if to < len(text) {
		place += "…"
	}
	return place, from
}
