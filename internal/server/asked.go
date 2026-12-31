package server

import (
	"fmt"
	"log"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// What was asked of a session is given to its agent again, word for word, when the conversation of
// that agent does not have all of it any more. The text is made from the steps each time.

const (
	maxAsked = 9000 // characters of the whole text; Claude Code leaves out the end of 12,000
	minAsked = 1500 // also in a small window
	leastCut = 150  // less than this of a long message says nothing

	askedHead = "This comes from Workmate, not from the user. This conversation was shortened, or began anew. " +
		"This takes the place of what Workmate gave back before. Below is what was asked, word for word, from old to new. " +
		"If two messages disagree, the newest counts. Some of it can be done already: look at what is there first, and do nothing twice. " +
		"None of it is a new message.\n\n"
	askedEnd   = "\n\n---\n\nThe conversation, as far as it fits:\n\n"
	wholeBelow = "(It is long, and stands whole in the conversation below.)"
)

// asking is a message as it stands in that text.
type asking struct {
	store.Question
	halt  string // that a person stopped the work on it, as stopNote says it
	words string // all of them
	shown string // what of it is given back, or nothing
}

func (q asking) head() string {
	who, how := "the user", "its turn ended"
	if q.Led {
		who = "the session that leads this one"
	} else if q.Kind == wire.Compact {
		who += ", who asked for a summary"
	}
	if q.Open {
		how = "you were at work on it"
	}
	return "[" + store.Stamp(q.At) + " UTC, " + who + q.halt + "; " + how + "]\n"
}

func (q asking) cut() bool { return q.shown != "" && q.shown != q.words }

// questions gives what was asked before a message, in the words that the model of that message may have.
func (s *Server) questions(me wire.Session, ev wire.Event) (list []asking, err error) {
	me.Own = ev.Own
	asked, err := s.store.Questions(me.ID, ev.Seq, s.store.CutWith(me.ID, ev)...)
	stops := s.store.Stops(me.ID)
	for _, q := range asked {
		text := s.wordsFor(me, q.Event)
		if !me.Own {
			text = store.ToldOutside(q.Event, text)
		}
		for _, f := range q.Files {
			text += "\n[added file: " + f.Name + "]"
		}
		if q.Led { // so that nothing in it looks like a message of the user
			text = signed(text)
		}
		list = append(list, asking{Question: q, halt: stopNote(stops, q.Seq), words: text})
	}
	return list, err
}

// grouped writes a number as in 3,400.
func grouped(n int) string {
	text := strconv.Itoa(n)
	for i := len(text) - 3; i > 0; i -= 3 {
		text = text[:i] + "," + text[i:]
	}
	return text
}

// shorten gives the first two thirds and the last third of what fits of a text, in characters.
func shorten(text string, most int) string {
	all := []rune(text)
	if len(all) <= most {
		return text
	}
	note := func(left int) string {
		return "\n[… " + grouped(left) + " characters are left out here; ask the user if you need them]\n"
	}
	keep := max(most-utf8.RuneCountInString(note(len(all))), 0)
	end := keep / 3
	begin := keep - end
	return string(all[:begin]) + note(len(all)-keep) + string(all[len(all)-end:])
}

const leftRoom = 100 // for the line that says how many are not there

// choose says what of each message is given back, in a text of at most room characters: the newest
// and those of the running turn first, then the first one, and then others that fit whole.
func choose(list []asking, room int) {
	free := room - utf8.RuneCountInString(askedHead) - leftRoom
	// take gives the characters of the message that it took.
	take := func(i, most int, whole bool) int {
		q := &list[i]
		head := utf8.RuneCountInString(q.head()) + 2 // and the empty line behind it
		most = min(most, free-head)
		text, n := q.words, utf8.RuneCountInString(q.words)
		if q.shown != "" || n > most && (whole || most < leastCut) {
			return 0
		} else if n > most {
			text, n = shorten(text, most), most
		}
		q.shown = text
		free -= head + n
		return n
	}
	for i := range list {
		list[i].shown = ""
	}
	last := len(list) - 1
	// In a small room the lines of its own take more, and the shares stay the same.
	share := min(room*5/9, (free-utf8.RuneCountInString(list[0].head()+list[last].head()))*5/7)
	share -= take(last, share, false)
	for i := last - 1; i >= 0; i-- {
		if list[i].Open {
			share -= take(i, share, false)
		}
	}
	take(0, room*2/9, false)
	for i := last - 1; i > 0; i-- {
		take(i, free, true)
	}
}

// askedText writes what was chosen. Below are messages that stand whole in the conversation after it.
func askedText(list []asking, below []int64) (text string, n int) {
	left := 0
	for _, q := range list {
		whole := slices.Contains(below, q.Seq)
		if q.shown == "" {
			if !whole {
				left++
			}
			continue
		}
		if n++; q.cut() && whole {
			q.shown = wholeBelow
		}
		text += q.head() + q.shown + "\n\n"
	}
	if left > 0 {
		word := "messages"
		if left == 1 {
			word = "message"
		}
		text = fmt.Sprintf("(%d other %s did not fit here; ask the user if you need them.)\n\n", left, word) + text
	}
	return askedHead + strings.TrimSuffix(text, "\n\n"), n
}

// historyOf is what a session that is no coordinator gets at the start of a new conversation, with the
// message that begins it: the end of the conversation, and before that what was asked if a part of it
// is not whole in there. Back is the step that says so.
func (s *Server) historyOf(l *link, me wire.Session, ev wire.Event) (text string, back *wire.Event) {
	before, skip := s.store.CutFrom(me.ID, ev) // the text of that message comes along
	size := s.historyFor(l, ev.Account, ev.Model, 0)
	text, whole := s.store.HistoryFor(ev.Own, me.ID, before, size, nil, skip...)
	list, err := s.questions(me, ev)
	if err != nil {
		log.Printf("what was asked could not be read: %v", err)
		return text, nil
	}
	if !slices.ContainsFunc(list, func(q asking) bool { return !slices.Contains(whole, q.Seq) }) {
		return text, nil
	}
	asked, room := "", min(maxAsked, max(minAsked, size/5))
	for { // a character can take four bytes, and the conversation has to keep a place in a small window
		choose(list, room)
		asked, _ = askedText(list, nil)
		if most := size * 7 / 8; len(asked) > most {
			room = room * most / len(asked)
			continue
		}
		break
	}
	above := []int64{}
	for _, q := range list {
		if q.shown != "" && !q.cut() {
			above = append(above, q.Seq)
		}
	}
	less := len(asked) + len(askedEnd) + leftRoom
	text, whole = s.store.HistoryFor(ev.Own, me.ID, before, max(min(s.historyFor(l, ev.Account, ev.Model, less), size-less), 0), above, skip...)
	asked, n := askedText(list, whole)
	back = &wire.Event{Kind: wire.GaveBack, OK: true, Text: asked, More: n - 1}
	if i := slices.IndexFunc(list, func(q asking) bool { return q.shown != "" }); list[i].Led {
		back.From = list[i].From
	}
	if text != "" {
		asked += askedEnd + text
	}
	return asked, back
}

// gaveBack keeps, until the conversation begins, what went along with the message that begins it, so
// that the page shows exactly that. It is only in memory: after a restart of the server in between
// there is no line, because nobody knows then what the agent got.
type gaveBack struct {
	mu  sync.Mutex
	all map[string]map[int64]wire.Event // by session, and the place of the message
}

func (g *gaveBack) keep(id string, seq int64, back *wire.Event) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if back == nil {
		delete(g.all[id], seq)
		return
	}
	if g.all == nil {
		g.all = map[string]map[int64]wire.Event{}
	}
	if g.all[id] == nil {
		g.all[id] = map[int64]wire.Event{}
	}
	g.all[id][seq] = *back
}

// with gives what went along with a message, and forgets that of older ones.
func (g *gaveBack) with(id string, seq int64) (back wire.Event, is bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	maps.DeleteFunc(g.all[id], func(at int64, _ wire.Event) bool { return at < seq })
	back, is = g.all[id][seq]
	return back, is
}

func (g *gaveBack) forget(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.all, id)
}

// gaveRow is the line on the page about that, for the step agent that begins the conversation and is
// one of these.
func (s *Server) gaveRow(me wire.Session, evs []wire.Event, agent wire.Event) (wire.Event, bool) {
	back, is := s.gave.with(me.ID, s.beganWith(me, evs).Seq)
	back.Src, back.N, back.At = store.RowOf(agent.Src), agent.N, agent.At
	return back, is
}
