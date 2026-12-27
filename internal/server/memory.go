package server

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// What a coordinator keeps outside its conversation: where it is, and what the user
// decided. A model writes the first one itself. Of a decision the server takes the
// words from the message of the user, so that no model can change what they said.

const (
	maxState     = 6000 // characters
	maxStateSize = 8 << 10
	maxWords     = 1200 // characters, of one decision
	maxAbout     = 300  // characters, also of a reason
	maxDecisions = 60
	maxDecided   = 16 << 10 // of all decisions together, as they are told
)

var (
	errNotKept  = errors.New("the server could not store this, so it is not kept; what was kept before is still there")
	errNotWords = errors.New("these are not the words of the user; copy them exactly from a message of the user in this conversation")
)

// leadState keeps where a coordinator is. It needs leads.
func (s *Server) leadState(me wire.Session, q wire.Lead) (wire.Led, error) {
	text := strings.TrimSpace(q.Text)
	n := utf8.RuneCountInString(text)
	switch {
	case me.Role != wire.Coordinator:
		return wire.Led{}, errors.New("only a coordinator keeps its state")
	case text == "":
		return wire.Led{}, errors.New("give the whole state; nothing changed")
	case n > maxState || len(text) > maxStateSize:
		return wire.Led{}, fmt.Errorf("this has %d characters (%d bytes), and at most %d (%d bytes) fit, so it is not kept; the one before is still there. Make it shorter", n, len(text), maxState, maxStateSize)
	}
	return s.keep(me, wire.Event{Kind: wire.KeptState, Text: text}, "Kept.")
}

func (s *Server) keep(me wire.Session, ev wire.Event, says string) (wire.Led, error) {
	evs, err := s.store.Append(me.ID, ev)
	if err != nil {
		return wire.Led{}, errNotKept
	}
	s.pushEvents(me.ID, evs)
	return wire.Led{Text: says}, nil
}

// leadDecide keeps a decision of the user, or puts one away. It needs leads.
func (s *Server) leadDecide(me wire.Session, q wire.Lead) (wire.Led, error) {
	no := func(text string, x ...any) (wire.Led, error) { return wire.Led{}, fmt.Errorf(text, x...) }
	about, words, why, done := oneLine(q.About), strings.TrimSpace(q.Words), oneLine(q.Why), strings.TrimSpace(q.Done)
	if me.Role != wire.Coordinator {
		return no("only a coordinator keeps decisions")
	}
	all := s.store.Kept(me.ID).Decisions
	if done != "" {
		return s.putAway(me, all, words, done, why)
	}
	switch {
	case words == "":
		return no("give the words of the user, or with done the name of a decision to put away")
	case about == "":
		return no("say in about which question these words answer, or what they are about; without that nobody knows later what they mean")
	case utf8.RuneCountInString(about) > maxAbout:
		return no("about can have at most %d characters; nothing is kept yet", maxAbout)
	case utf8.RuneCountInString(words) > maxWords:
		return no("words can have at most %d characters; keep the part that decides something, or keep it in parts. Nothing is kept yet", maxWords)
	}
	d, err := s.saidBy(me, words)
	if err != nil {
		return wire.Led{}, err
	}
	d.About = about
	open, size := []wire.Decision{}, 0
	for _, x := range all {
		if x.Done != 0 {
			continue
		}
		if x.Seq == d.Seq && x.Words == d.Words && x.About == d.About {
			return wire.Led{Text: "This is kept already, as " + x.ID + "."}, nil
		}
		open, size = append(open, x), size+len(decision(x))
	}
	d.ID = fmt.Sprintf("d%d", len(all)+1)
	if len(open) >= maxDecisions || size+len(decision(d)) > maxDecided {
		names := []string{}
		for _, x := range open[:min(5, len(open))] {
			names = append(names, fmt.Sprintf("%s (%s)", x.ID, clip(x.About, 60)))
		}
		return no("there is no room for one more decision, so this one is not kept: at most %d, and %d KB together. Put away what is carried out or replaced, with done and why, and then keep this one again. The oldest ones are %s", maxDecisions, maxDecided>>10, strings.Join(names, ", "))
	}
	return s.keep(me, wire.Event{Kind: wire.Decided, Decision: &d}, "Kept as "+d.ID+", in these words of the user:\n"+d.Words)
}

func (s *Server) putAway(me wire.Session, all []wire.Decision, words, done, why string) (wire.Led, error) {
	no := func(text string) (wire.Led, error) { return wire.Led{}, errors.New(text) }
	i := slices.IndexFunc(all, func(x wire.Decision) bool { return x.ID == done })
	switch {
	case words != "":
		return no("one at a time: keep the new decision with about and words, and put the old one away with done and why. Nothing changed")
	case i < 0:
		return no("there is no decision " + clip(done, 40) + "; look_back without find and from gives their names")
	case all[i].Done != 0:
		return wire.Led{Text: done + " was put away already."}, nil
	case why == "":
		return no("say in why it can go: it is carried out, or which decision replaced it")
	case utf8.RuneCountInString(why) > maxAbout:
		return no(fmt.Sprintf("why can have at most %d characters; nothing changed", maxAbout))
	}
	d := all[i]
	d.Done, d.Why = time.Now().UnixMilli(), why
	return s.keep(me, wire.Event{Kind: wire.Decided, Decision: &d}, "Put away "+d.ID+". look_back still finds it.")
}

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

// decision tells about one, with the words exactly as they are.
func decision(d wire.Decision) string {
	return fmt.Sprintf("%s, #%d, %s, about %s:\n%s\n\n", d.ID, d.Seq, day(d.At), d.About, d.Words)
}

func day(at int64) string { return time.UnixMilli(at).UTC().Format("2006-01-02 15:04") }

// saidBy finds words in the newest message of a person that has them, and gives them
// in whole sentences. A message that the agent did not get yet does not count: it
// cannot mean that one.
func (s *Server) saidBy(me wire.Session, words string) (d wire.Decision, err error) {
	parts := strings.Fields(words)
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	find, err := regexp.Compile(strings.Join(parts, `[\s\p{Z}\x{85}]+`))
	if err != nil {
		return d, errNotWords
	}
	waits := s.waits(me.ID)
	twice := false
	err = s.store.Walk(me.ID, func(ev wire.Event) {
		text, is := byPerson(ev)
		if !is || waits[ev.Seq] {
			return
		}
		if from, to, more := placeOf(find, text); to > 0 {
			d.Seq, d.At, d.Words, twice = ev.Seq, ev.At, text[from:to], more
		}
	})
	switch {
	case err != nil:
		return d, errNotRead
	case d.Seq == 0:
		return d, errNotWords
	case twice:
		return d, errors.New("these words stand in more than one sentence of that message; copy more of them, so that it is clear which one you mean. Nothing is kept yet")
	}
	return d, nil
}

// waits says which messages the agent did not get yet.
func (s *Server) waits(id string) map[int64]bool {
	out := map[int64]bool{}
	for _, ev := range s.store.Pending(id) {
		if store.ForAgent(ev.Kind) {
			out[ev.Seq] = true
		}
	}
	return out
}

// placeOf says where words stand in a text, made as long as the sentences that they are
// in. If those would be too long, it is only the words. With more they stand in
// another sentence too. To is 0 if they are not there as whole words.
func placeOf(find *regexp.Regexp, text string) (from, to int, more bool) {
	var all [][2]int
	for at := 0; at < len(text); {
		m := find.FindStringIndex(text[at:])
		if m == nil {
			break
		}
		a, b := at+m[0], at+m[1]
		_, size := utf8.DecodeRuneInString(text[a:])
		at = a + size
		if inWord(text, a) || inWord(text, b) || to > 0 && a >= from && b <= to {
			continue
		}
		if all == nil {
			all = sentences(text)
		}
		if x, y := whole(all, a, b); utf8.RuneCountInString(text[x:y]) <= maxWords {
			a, b = x, y
		}
		if to > 0 && text[a:b] != text[from:to] {
			return from, to, true
		}
		if to == 0 {
			from, to = a, b
		}
	}
	return from, to, false
}

// inWord says whether a place is in the middle of a word or a number.
func inWord(text string, at int) bool {
	is := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }
	before, _ := utf8.DecodeLastRuneInString(text[:at])
	after, _ := utf8.DecodeRuneInString(text[at:])
	return at > 0 && at < len(text) && is(before) && is(after)
}

// whole makes a piece as long as the sentences that it is in.
func whole(all [][2]int, from, to int) (int, int) {
	a, b := from, to
	for _, x := range all {
		if x[1] > from && x[0] < to {
			a, b = min(a, x[0]), max(b, x[1])
		}
	}
	return a, b
}

var (
	// aMark is the mark of a list that ends as a sentence does, such as "2.".
	aMark = regexp.MustCompile(`^(?:[-*+•>]\s*)*\(?(?:\d{1,3}[A-Za-z]?|[A-Za-z])\.$`)
	// newItem is a line that begins with such a mark.
	newItem = regexp.MustCompile(`^\(?(?:\d{1,3}[A-Za-z]?|[A-Za-z])[.)]\s`)
)

// sentences cuts a text into sentences: up to a mark with white space behind it, and up
// to the end of a line. The mark of a list belongs to what follows. A line that ends
// halfway a sentence goes on in the next one, because the "not" can stand in the first.
// In doubt a sentence is longer: then more words are kept, and none are lost.
func sentences(text string) (all [][2]int) {
	from, last := -1, 0
	for i, r := range text {
		if !unicode.IsSpace(r) {
			if from < 0 {
				from = i
			}
			last = i + utf8.RuneLen(r)
			if r == utf8.RuneError {
				_, size := utf8.DecodeRuneInString(text[i:])
				last = i + size
			}
			continue
		}
		if from < 0 {
			continue
		}
		part := text[from:last]
		if ends := strings.ContainsAny(part[len(part)-1:], ".!?") && !(len(part) < 20 && aMark.MatchString(part)); ends || r == '\n' && !runsOn(part, text[i+1:]) {
			all, from = append(all, [2]int{from, last}), -1
		}
	}
	if from >= 0 {
		all = append(all, [2]int{from, last})
	}
	return all
}

// runsOn says whether a line without the end of a sentence goes on in the next one.
func runsOn(line, next string) bool {
	next = strings.TrimLeft(next, " \t\r")
	first, _ := utf8.DecodeRuneInString(next)
	if next == "" || first == '\n' || newItem.MatchString(next) {
		return false
	}
	return unicode.IsLower(first) || strings.HasSuffix(line, ",") || aMark.MatchString(line)
}

const decidedHead = "Decisions of the user, in their own words, the oldest first. Where two differ, the newest counts, and so does what the user wrote after them:\n\n"

// openOnes are the decisions that were not put away, in the order in which the user
// made them, which can be another one than that in which they were kept.
func openOnes(all []wire.Decision) []wire.Decision {
	list := slices.DeleteFunc(slices.Clone(all), func(d wire.Decision) bool { return d.Done != 0 })
	slices.SortStableFunc(list, func(a, b wire.Decision) int { return int(a.Seq - b.Seq) })
	return list
}

func stateOf(text string, at int64) string {
	if at == 0 {
		return "You did not keep a state yet.\n\n"
	}
	return "Your state, as you kept it on " + day(at) + ". What came after that counts more:\n\n" + text + "\n\n"
}

// ---- What comes along without the model ----
//
// A model can forget to keep a decision. So the server finds what the user wrote that no
// decision covers, and gives that too, as much as fits, and says how much does not.

const (
	heldWords  = 400      // messages of which the text is held
	aLong      = 2000     // bytes, of a message that comes along whole
	longHead   = 1500     // of a longer one
	longTail   = 400      // the same
	aShort     = 200      // bytes: a shorter message says little without what came before it
	beforeSize = 300      // of what came before it
	beginSize  = 160      // of an older message
	beginAfter = 100      // of what came before that one
	maxWhole   = 8 << 10  // of the newest ones, whole
	maxOpen    = 14 << 10 // with the begin of older ones
	maxThreads = 6 << 10
	maxSpoken  = 16 << 10 // the last messages
	maxTools   = 2 << 10  // of those, the tools of the last turn
	oneSpoken  = 4000     // bytes, of one of those that comes along whole
	leastRoom  = 4 << 10  // what has to be left besides decisions and state
	maxKept    = 32 << 10 // of an answer of look_back about what is kept
	maxRow     = 8 << 10  // of the row on the page
)

// unkept is something of the user that no decision covers: a message, or a no to a
// question of Workmate.
type unkept struct {
	seq, at int64
	text    string // empty if it is too old to be held
	before  string // the end of what the coordinator said last
	refused bool
	title   string // of what was refused
	asked   string // all of that question, to know it again; it is told to nobody
}

func (x unkept) told(mark string, most int) told {
	t := told{seq: x.seq, at: x.at, who: "the user" + mark, text: x.text}
	if x.refused {
		t.who, t.text, t.line = "refused by the user", x.title, true
		return t
	}
	if x.before != "" {
		t.text = "(just before this you said: " + strings.TrimSpace(endOf(x.before, min(most, len(x.before)))) + ")\n" + t.text
	}
	return t
}

// usedTool is a tool that the last turn used.
type usedTool struct {
	id, text string
	ended    bool
	bad      bool
}

// remembered goes through a conversation once, and holds what can come along of it.
type remembered struct {
	me      wire.Session // with the account and model that get this
	decided map[int64][]wire.Decision
	waits   map[int64]bool // messages that still come by themselves
	stops   map[int64]bool
	before  int64 // the message for which this is
	along   int64 // a message of which the text comes with that one
	full    int64 // hold whole texts from this number on, for reading; or 0
	who     func(me wire.Session, ev wire.Event) (who, text string)

	list   []unkept
	held   int             // bytes of whole texts that are still to be read
	part   map[string]bool // decisions of which the words are only a part of a sentence
	spoken []told
	size   int // of those
	tools  []usedTool
	talk   string // the last that the coordinator said
	asks   map[string]wire.Event
	own    bool // the model was an own one at this step

	names  map[string]int64 // messages, by the name with which a computer confirms them
	turn   int64            // the message that the agent works on
	anew   bool             // that turn did nothing yet, and the one before it ended well
	well   bool             // the last turn ended well
	broken map[int64]bool   // messages of which the turn ended with an error
}

func (s *Server) remember(me wire.Session, before, along, full int64, skip int) (*remembered, error) {
	r := &remembered{me: me, decided: map[int64][]wire.Decision{}, waits: s.waits(me.ID), stops: s.store.Stops(me.ID), before: before, along: along, full: full, held: -skip, who: s.backMessage,
		part: map[string]bool{}, asks: map[string]wire.Event{}, names: map[string]int64{}, broken: map[int64]bool{}}
	for _, d := range s.store.Kept(me.ID).Decisions {
		r.decided[d.Seq] = append(r.decided[d.Seq], d)
	}
	return r, s.store.Walk(me.ID, r.add)
}

func (r *remembered) add(ev wire.Event) {
	if ev.Seq >= r.before {
		return
	}
	if store.ForAgent(ev.Kind) {
		r.names[store.CommandID(ev)] = ev.Seq
		if ev.Cut != "" { // the turn before goes on with this one
			r.names[store.CommandID(ev)] = r.turn
		}
	}
	if ev.Kind == wire.User {
		r.own = ev.Own
	}
	if r.waits[ev.Seq] || r.along != 0 && ev.Seq == r.along {
		return
	}
	switch ev.Kind {
	case wire.User, wire.Compact:
		r.message(ev)
	case wire.Text:
		if ev.Parent != "" || ev.Tool == wire.Self {
			return
		}
		r.does()
		r.talk = ev.Text
		r.speak(told{seq: ev.Seq, at: ev.At, who: "you", text: ev.Text})
	case wire.Tool:
		name := strings.TrimPrefix(ev.Tool, "mcp__workmate__")
		if ev.Parent != "" || ev.Tool == wire.Self {
			return
		}
		r.does()
		if !ownUse(name) {
			r.tools = append(r.tools, usedTool{id: ev.ID, text: clip(name, 80) + ": " + usedFor(r.me, ev, r.own, maxUsed/2)})
		}
	case wire.Result:
		for i := range r.tools {
			if r.tools[i].id == ev.ID {
				r.tools[i].ended, r.tools[i].bad = true, !ev.OK
			}
		}
	case wire.Ask:
		r.asks[ev.ID] = ev
	case wire.Answer:
		ask, open := r.asks[ev.ID]
		if delete(r.asks, ev.ID); open {
			r.answer(ask, ev)
		}
	case wire.Got:
		if seq, is := r.names[ev.ID]; is {
			r.turn, r.anew = seq, r.well
			delete(r.broken, seq)
		}
	case wire.Done, wire.Stopped:
		if r.well = ev.Kind == wire.Done && ev.Text == ""; !r.well && r.turn != 0 {
			r.broken[r.turn] = true
		} else if r.well {
			r.turn = 0
		}
	}
}

// does marks that the agent does something. The tools of the turn before are only
// forgotten then, and only if that one ended well: else they can be done once more.
func (r *remembered) does() {
	if r.anew {
		r.tools, r.anew = nil, false
	}
}

func (r *remembered) message(ev wire.Event) {
	text, is := byPerson(ev)
	if !is {
		if ev.Kind == wire.User && ev.Cut == "" {
			who, text := r.who(r.me, ev)
			r.speak(told{seq: ev.Seq, at: ev.At, who: who, text: text})
		}
		return
	}
	files := ""
	for _, f := range ev.Files {
		files += "\n[added file: " + f.Name + "]"
	}
	r.speak(told{seq: ev.Seq, at: ev.At, who: "the user", text: text + files})
	left, covered := r.cover(text, r.decided[ev.Seq])
	if covered && files == "" {
		return
	}
	x := unkept{seq: ev.Seq, at: ev.At, text: left + files}
	if len(text) < aShort {
		x.before = endOf(r.talk, min(beforeSize, len(r.talk)))
	}
	r.hold(x)
}

// hold keeps what no decision covers. Of older ones it only keeps that they are there.
func (r *remembered) hold(x unkept) {
	switch {
	case r.full == 0:
		x.text = short(x.text, x.seq, aLong, longHead, longTail)
		if n := len(r.list) - heldWords; n >= 0 && !r.list[n].refused {
			r.list[n].text, r.list[n].before = "", ""
		}
	case x.seq < r.full || r.held > 3*maxRead:
		x.text, x.before = "", ""
	default:
		r.held += len(x.text)
	}
	r.list = append(r.list, x)
}

func (r *remembered) answer(ask, ev wire.Event) {
	// Which question it is about. It can name what is private, but of a merge it is only
	// the pull request.
	title := strings.TrimSpace(ask.Tool + " " + clip(ask.Text, maxUsed))
	if r.own && !r.me.Own && ask.Tool != "Merge" {
		title = ask.Tool + " (for what stays private, because it was with an own model)"
	}
	if _, _, is := backAnswer(ask, ev); !is {
		return
	}
	asked := allAsked(ask)
	switch {
	case ev.OK: // what they approve later counts, and not the no before it
		r.list = slices.DeleteFunc(r.list, func(x unkept) bool { return x.refused && x.asked != "" && x.asked == asked })
	case ev.By != "cancelled" && ev.By != "the user":
		r.hold(unkept{seq: ev.Seq, at: ev.At, refused: true, title: title, asked: asked})
	}
}

// allAsked is all that a question asks, without what belongs to that one time. Two
// questions with one name can be about something else, and then a yes to the one says
// nothing about the other. It is empty if the question does not say what it is about.
func allAsked(ask wire.Event) string {
	if ask.Text == "" && ask.Detail == "" {
		return ""
	}
	ask.ID, ask.Seq, ask.At, ask.Src, ask.N, ask.Parent = "", 0, 0, "", 0, ""
	b, err := json.Marshal(ask)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return string(sum[:])
}

// speak holds one of the last messages, and lets the first ones go.
func (r *remembered) speak(t told) {
	t.text = short(t.text, t.seq, oneSpoken, oneSpoken*3/4, oneSpoken/4)
	r.spoken, r.size = append(r.spoken, t), r.size+len(t.text)
	for r.size-len(r.spoken[0].text) > maxSpoken {
		r.size -= len(r.spoken[0].text)
		r.spoken = r.spoken[1:]
	}
}

// short gives a text whole, or if it is longer its begin and its end.
func short(text string, seq int64, most, head, tail int) string {
	if len(text) <= most {
		return text
	}
	return beginOf(text, head) + fmt.Sprintf("\n\n(A part is left out here: look_back with from %d gives all of it.)\n\n", seq) + endOf(text, tail)
}

// cover puts the names of decisions in the place of their sentences. If nothing is left
// that says something, the message is covered. Words that are only a part of a sentence
// cover nothing: what is left of it would read as something else.
func (r *remembered) cover(text string, list []wire.Decision) (left string, covered bool) {
	if len(list) == 0 {
		return text, false
	}
	type place struct {
		from, to int
		name     string
	}
	all, found := sentences(text), []place{}
	for _, d := range list {
		name, is := "["+d.ID+"]", false
		if d.Done != 0 {
			name = "[" + d.ID + ", put away]"
		}
		for at := 0; at < len(text) && d.Words != "" && !is; {
			i := strings.Index(text[at:], d.Words)
			if i < 0 {
				break
			}
			a, b := at+i, at+i+len(d.Words)
			if x, y := whole(all, a, b); x == a && y == b {
				found, is = append(found, place{a, b, name}), true
			}
			_, size := utf8.DecodeRuneInString(text[a:])
			at = a + size
		}
		if !is {
			r.part[d.ID] = true
		}
	}
	if len(found) == 0 {
		return text, false
	}
	slices.SortStableFunc(found, func(a, b place) int { return a.from - b.from })
	at, covered := 0, true
	for _, p := range found {
		if p.from > at {
			covered = covered && !says(text[at:p.from])
			left += text[at:p.from]
		}
		left += p.name
		at = max(at, p.to)
	}
	return left + text[at:], covered && !says(text[at:])
}

// says reports whether something in a text can mean something: a letter, a number, or a
// sign such as a thumb.
func says(text string) bool {
	return strings.ContainsFunc(text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.Is(unicode.So, r) })
}

// mark says what became of a message of which the work did not simply end.
func (r *remembered) mark(seq int64) string {
	if halt := stopNote(r.stops, seq); halt != "" {
		return halt
	}
	if r.broken[seq] {
		return " (your turn on this ended with an error, so it may not be finished)"
	}
	return ""
}

const unkeptHead = "Nothing was kept from these messages of the user, the oldest first. If one of them decides something that still counts, follow it, and keep it with keep_decision. The name of a decision in brackets stands in the place of its words. Of one that ends with … only the begin stands here: look_back with its number gives all of it.\n\n"

// choose gives what no decision covers, the oldest first, at most so many bytes as it is
// told: the newest ones whole, the begin of older ones, and how many messages and noes
// there are besides. Those in there stand somewhere else already.
func (r *remembered) choose(most int, there map[int64]bool) (out []unkept, left, noes int) {
	const note = 400 // for the lines about what is left out
	list := slices.DeleteFunc(slices.Clone(r.list), func(x unkept) bool { return there[x.seq] })
	whole := min(maxWhole, most-len(unkeptHead)-note)
	begins := most - whole - len(unkeptHead) - note
	i := len(list) - 1
	for ; i >= 0 && (list[i].text != "" || list[i].refused); i-- {
		if whole -= len(r.line(list[i])); whole < 0 {
			break
		}
		out = append(out, list[i])
	}
	for ; i >= 0 && (list[i].text != "" || list[i].refused); i-- {
		x := list[i]
		if len(x.text) > beginSize {
			x.text = beginOf(x.text, beginSize) + "…"
		}
		x.before = endOf(x.before, min(beginAfter, len(x.before)))
		if begins -= len(r.line(x)); begins < 0 {
			break
		}
		out = append(out, x)
	}
	for _, x := range list[:i+1] {
		if x.refused {
			noes++
		} else {
			left++
		}
	}
	slices.Reverse(out)
	return out, left, noes
}

func (r *remembered) line(x unkept) string {
	t := x.told(r.mark(x.seq), beforeSize)
	return t.head("") + t.text + "\n\n"
}

// unkeptText tells what choose gives, and which messages are in it.
func (r *remembered) unkeptText(most int, there map[int64]bool) (text string, along []int64, left int) {
	list, left, noes := r.choose(most, there)
	if len(list) > 0 {
		text = unkeptHead
	}
	for _, x := range list {
		text, along = text+r.line(x), append(along, x.seq)
	}
	if left > 0 {
		text += fmt.Sprintf("%d older messages of the user from which nothing was kept are not here. look_back with open gives them.\n\n", left)
	}
	if noes > 0 {
		text += fmt.Sprintf("%d older times that the user refused something are not here. look_back with open gives them.\n\n", noes)
	}
	return text, along, left
}

// spokenText gives the last messages, the tools of the last turn in front, at most so
// many bytes. What does not fit goes from the oldest on.
func (r *remembered) spokenText(most int) (text string, there map[int64]bool, along []int64) {
	there = map[int64]bool{}
	if len(r.tools) > 0 {
		head := "What your last turn used, so do not do that again:\n"
		out, room, n := []string{}, min(maxTools, most/3)-len(head)-80, len(r.tools)
		for ; n > 0; n-- {
			x := r.tools[n-1]
			line := "- " + x.text
			if !x.ended {
				line += " (no result came, so look first how far it got)"
			} else if x.bad {
				line += " (it went wrong)"
			}
			if room -= len(line) + 1; room < 0 {
				break
			}
			out = append(out, line+"\n")
		}
		slices.Reverse(out)
		if n > 0 {
			out = slices.Insert(out, 0, fmt.Sprintf("- %d before these: look_back gives them\n", n))
		}
		text = head + strings.Join(out, "") + "\n"
	}
	const head = "The last messages, the oldest first:\n\n"
	out, room := []string{}, most-len(text)-len(head)
	for _, t := range slices.Backward(r.spoken) {
		mine := strings.HasPrefix(t.who, "the user")
		if t.who != "you" {
			t.who += r.mark(t.seq)
		}
		line := t.head("") + t.text + "\n\n"
		if len(line) > room {
			// Of the very last one there is always something.
			if rest := room - len(t.head("")) - 120; len(out) == 0 && rest > 100 {
				t.text = short(t.text, t.seq, rest, rest*3/4, rest/4)
				line = t.head("") + t.text + "\n\n"
			} else {
				break
			}
		}
		out, room = append(out, line), room-len(line)
		if there[t.seq] = true; mine {
			along = append(along, t.seq)
		}
	}
	if len(out) > 0 {
		slices.Reverse(out)
		text += head + strings.Join(out, "")
	}
	return text, there, along
}

// decidedText gives the decisions that count, at most so many bytes. If not all fit, the
// newest ones go first.
func decidedText(all []wire.Decision, part map[string]bool, most int) string {
	list := openOnes(all)
	if len(list) == 0 {
		return "No decision of the user was kept.\n\n"
	}
	out, room, n := []string{}, most-len(decidedHead)-120, len(list)
	for ; n > 0; n-- {
		d := list[n-1]
		if part[d.ID] {
			d.About += fmt.Sprintf(" (only a part of a longer sentence: look_back with from %d gives all of it)", d.Seq)
		}
		line := decision(d)
		if room -= len(line); room < 0 {
			break
		}
		out = append(out, line)
	}
	slices.Reverse(out)
	text := decidedHead + strings.Join(out, "")
	if n > 0 {
		text += fmt.Sprintf("%d older decisions did not fit here, and they count too: look_back without find and from gives them.\n\n", n)
	}
	return text
}

func stateText(kept store.Kept, most int) string {
	text := stateOf(kept.State, kept.At)
	if len(text) <= most {
		return text
	}
	n := max(0, most-(len(text)-len(kept.State))-120)
	return stateOf(fmt.Sprintf("%s…\n\n(%d of its %d bytes did not fit here: look_back without find and from gives all of it.)", beginOf(kept.State, n), len(kept.State)-n, len(kept.State)), kept.At)
}

// threadsText tells how the sessions of a coordinator are now, whatever its state says,
// at most so many bytes. It may not go by s.row, because deliver can run while reports is
// locked.
func (s *Server) threadsText(me wire.Session, l *link, most int) string {
	mine := func(x wire.Session) bool { return x.Parent == me.ID && !x.Archived }
	list := slices.DeleteFunc(s.reached(me, l), func(x wire.Session) bool { return !mine(x) })
	unseen := -len(list)
	for _, x := range s.store.List() {
		if mine(x) {
			unseen++
		}
	}
	if len(list)+unseen == 0 {
		return ""
	}
	slices.SortStableFunc(list, func(a, b wire.Session) int { return count(busy(b)) - count(busy(a)) })
	text, n := "The sessions that you started and that are not archived, as they are now. Do not start again what one of them has:\n", 0
	most -= 200
	for _, x := range list {
		if x.Role == wire.Manager && !busy(x) && slices.ContainsFunc(s.workOf(x.ID), busy) {
			x.State = waiting
		}
		line := "- " + row(me, x) + "\n"
		if len(text)+len(line) > most {
			break
		}
		text += line
		n++
	}
	if left := len(list) - n; left > 0 {
		text += fmt.Sprintf("%d more did not fit here: show_sessions gives them.\n", left)
	}
	if unseen > 0 {
		text += fmt.Sprintf("%d more are where this account may not look.\n", unseen)
	}
	return text + "\n"
}

// recalled is what a new conversation begins with.
type recalled struct {
	text        string
	along, left int // messages of the user that are in it, and those of which nothing was kept and that are not
}

const recallHead = "This comes from Workmate. look_back gives everything from before. What stands here has happened: do not do it again, and do not answer it again. Only the new message is new. If it says that your turn on a message ended with an error, look first how far that got. Times are in UTC.\n\n"

// recall is what a coordinator gets at the start of a new conversation, with the message
// that begins it: what is kept, how its sessions are, what the user wrote that no
// decision covers, and the last messages. What the coordinator still gets by itself is
// not in it. It takes no lock but those of the store, because deliver can hold others.
func (s *Server) recall(l *link, me wire.Session, ev wire.Event) recalled {
	me.Account, me.Model, me.Own = ev.Account, ev.Model, ev.Own
	kind := ""
	s.mu.Lock()
	for _, a := range l.hello.Accounts {
		if a.ID == ev.Account {
			kind = a.Kind
		}
	}
	s.mu.Unlock()
	skill, _ := s.skill(l, wire.Coordinator, me.Folder, kind, ev.Model) // the app puts it before this
	size := s.historyFor(l, ev.Account, ev.Model, len(skill))

	// If a turn goes on that was cut off before it did anything, its message comes along
	// with this one.
	along := int64(0)
	if at := s.store.CutAt(me.ID); ev.Cut != "" && at > 0 && strings.Contains(ev.Text, store.AskedText) {
		along = at
	}
	r, err := s.remember(me, ev.Seq, along, 0, 0)
	kept := s.store.Kept(me.ID)
	if err != nil {
		return recalled{text: "This comes from Workmate. This conversation went on before, but what was said could not be read now. Tell the user, and use look_back before you do anything."}
	}
	if len(r.list)+len(r.spoken)+len(r.tools)+len(kept.Decisions) == 0 && kept.At == 0 {
		return recalled{} // it is the first message
	}
	room := size - len(recallHead)
	decided, state := decidedText(kept.Decisions, r.part, math.MaxInt), stateText(kept, math.MaxInt)
	if room-len(decided)-len(state) < leastRoom {
		decided, state = decidedText(kept.Decisions, r.part, room/2), stateText(kept, room/4)
	}
	room -= len(decided) + len(state)
	threads := s.threadsText(me, l, min(maxThreads, room/4))
	room -= len(threads)
	most := min(maxOpen, (room+len(threads))/2)
	spoken, there, last := r.spokenText(min(maxSpoken, room-most))
	open, older, left := r.unkeptText(most, there)
	return recalled{text: strings.TrimSpace(recallHead + decided + state + threads + open + spoken), along: len(last) + len(older), left: left}
}

// anewRow is the row on the page about a conversation that begins anew: what was kept.
// The step agent begins it, and is one of these.
func (s *Server) anewRow(me wire.Session, evs []wire.Event, agent wire.Event) wire.Event {
	msg := s.store.Begun(me.ID)
	for _, p := range s.store.Pending(me.ID) {
		if store.ForAgent(p.Kind) && slices.ContainsFunc(evs, func(ev wire.Event) bool { return ev.Kind == wire.Got && ev.ID == store.CommandID(p) }) {
			msg = p
		}
	}
	if msg.Seq == 0 {
		msg = wire.Event{Seq: me.Last + 1, Account: agent.Account, Model: me.Model, Own: me.Own}
	}
	l := s.linkOf(me.Computer)
	if l == nil { // it is gone just now
		l = &link{id: me.Computer}
	}
	got := s.recall(l, me, msg)
	return wire.Event{Kind: wire.Compacted, OK: true, Auto: true, By: "Workmate", Text: rowText(s.store.Kept(me.ID), got), Src: store.RowOf(agent.Src), N: agent.N, At: agent.At}
}

func rowText(kept store.Kept, got recalled) string {
	list, text, all := openOnes(kept.Decisions), "", true
	if len(list) == 0 && kept.At == 0 {
		text = "No decision and no state was kept.\n\n"
	}
	if len(list) > 0 {
		out, room, n := []string{}, maxRow*5/8, len(list)
		for ; n > 0; n-- {
			line := "- " + list[n-1].About + ": “" + oneLine(list[n-1].Words) + "”\n"
			if room -= len(line); room < 0 {
				all = false
				break
			}
			out = append(out, line)
		}
		slices.Reverse(out)
		text += "**What you decided**\n\n" + strings.Join(out, "")
		if n > 0 {
			text += fmt.Sprintf("- and %d older ones\n", n)
		}
		text += "\n"
	}
	if kept.At > 0 {
		state := kept.State
		if most := maxRow / 4; len(state) > most {
			state, all = beginOf(state, most)+"…", false
		}
		text += "**Where it was**, on " + day(kept.At) + " UTC\n\n" + state + "\n\n"
	}
	text += fmt.Sprintf("%d of your messages came along", got.along)
	if got.left > 0 {
		text += fmt.Sprintf(", and %d older ones from which nothing was kept did not fit", got.left)
	}
	if text += "."; !all {
		text += " All of it is under What it remembers."
	}
	return text
}

// backKept gives a coordinator what is kept: decisions, state, and what the user wrote
// that no decision covers.
func (s *Server) backKept(me wire.Session) (wire.Led, error) {
	r, err := s.remember(me, me.Last+1, 0, 0, 0)
	if err != nil {
		return wire.Led{}, errNotRead
	}
	kept := s.store.Kept(me.ID)
	text := "Times are in UTC.\n\n" + decidedText(kept.Decisions, r.part, math.MaxInt) + stateOf(kept.State, kept.At)
	open, _, _ := r.unkeptText(min(maxOpen, maxKept-len(text)), nil)
	return wire.Led{Text: text + open}, nil
}

// backOpen gives all that the user wrote and that no decision covers, from the oldest on.
func (s *Server) backOpen(me wire.Session, from int64, skip int) (wire.Led, error) {
	from = max(from, 1)
	r, err := s.remember(me, me.Last+1, 0, from, skip)
	if err != nil {
		return wire.Led{}, errNotRead
	}
	if len(r.list) == 0 {
		return wire.Led{Text: "There is nothing of the user from which nothing was kept."}, nil
	}
	return backPage("open and ", from, skip, func(each func(told)) error {
		for _, x := range r.list {
			each(x.told(r.mark(x.seq), beforeSize))
		}
		return nil
	})
}

// remembers shows a person what a coordinator keeps, and what they wrote from which
// nothing was kept, as a new conversation would get it.
func (s *Server) remembers(w http.ResponseWriter, r *http.Request, _ caller) {
	me, err := s.store.Session(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	if me.Role != wire.Coordinator {
		http.Error(w, "only a coordinator keeps something", http.StatusNotFound)
		return
	}
	me.Own = true // this goes to no model, so what was refused has its whole name
	all, err := s.remember(me, me.Last+1, 0, 0, 0)
	if err != nil {
		fail(w, err)
		return
	}
	kept := s.store.Kept(me.ID)
	out := wire.Remembered{Decisions: openOnes(kept.Decisions), State: kept.State, At: kept.At, Open: []wire.Unkept{}}
	list, left, noes := all.choose(maxOpen, nil)
	for _, x := range list {
		if x.refused {
			x.text = x.title
		}
		out.Open = append(out.Open, wire.Unkept{Seq: x.seq, At: x.at, Text: strings.TrimSpace(x.text), Before: strings.TrimSpace(x.before), Refused: x.refused})
	}
	out.Left, out.Noes = left, noes
	reply(w, out)
}
