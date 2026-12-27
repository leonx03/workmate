package server

import (
	"errors"
	"fmt"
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

// backKept gives a coordinator what is kept.
func (s *Server) backKept(me wire.Session) (wire.Led, error) {
	kept := s.store.Kept(me.ID)
	var b strings.Builder
	b.WriteString("Times are in UTC.\n\n")
	list := openOnes(kept.Decisions)
	if len(list) == 0 {
		b.WriteString("No decision of the user is kept.\n\n")
	} else {
		b.WriteString(decidedHead)
		for _, d := range list {
			b.WriteString(decision(d))
		}
	}
	b.WriteString(stateOf(kept.State, kept.At))
	return wire.Led{Text: b.String()}, nil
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
