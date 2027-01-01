package server

import (
	"fmt"
	"log"
	"maps"
	"net/http"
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
	maxAsked = wire.MostAgain // characters of the whole text
	minAsked = 1500           // also in a small window
	forFiles = 400            // of that, for what the app says about the files
	leastCut = 150            // less than this of a long message says nothing

	askedHead = againHead +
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
	if q.Kind == wire.WasAsked {
		how = "the lead before you got it"
	}
	if q.Open {
		how = "you were at work on it"
	}
	return "[" + store.Stamp(q.At) + " UTC, " + who + q.halt + "; " + how + "]\n"
}

func (q asking) cut() bool { return q.shown != "" && q.shown != q.words }

// questions gives what was asked before a message, without what a person struck out.
func (s *Server) questions(me wire.Session, ev wire.Event) ([]asking, error) {
	list, err := s.askedAll(me, ev)
	return slices.DeleteFunc(list, func(q asking) bool { return q.Off }), err
}

// askedAll gives all that was asked before a message, in the words that the model of that message may have.
func (s *Server) askedAll(me wire.Session, ev wire.Event) (list []asking, err error) {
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
		halt := stopNote(stops, q.Seq)
		if q.Kind == wire.WasAsked && q.Why != "" {
			halt = stopNote(map[int64]bool{q.Seq: q.OK}, q.Seq)
		}
		list = append(list, asking{Question: q, halt: halt, words: text})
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

// skillsOf names the skills with which messages begin, in the order in which they came. The agent got
// the text of a skill with its message, and here only what the person typed stands.
func (s *Server) skillsOf(l *link, me wire.Session, list []asking) string {
	kind, names := s.kindOf(l, me.Account), []string{}
	for _, q := range list {
		if name, is := strings.CutPrefix(strings.Fields(q.words + " .")[0], "/"); is && !slices.Contains(names, name) && s.hasSkill(l, name, me.Folder, kind, me.Model) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return "\n\n(What begins with /" + strings.Join(names, " or /") + " is a skill. If you still work by it, read it again with read_note.)"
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
	if len(list) == 0 { // of a lead, all of it is struck out
		return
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

// againText chooses what is given back in a text of at most room characters: what was asked, and of a lead
// its state. Below is as in askedText.
func (s *Server) againText(me wire.Session, list []asking, room int, below []int64) (text string, n int) {
	state := s.leadText(me, room-utf8.RuneCountInString(askedHead))
	if state != "" {
		room = min(room-utf8.RuneCountInString(state), forAsked+utf8.RuneCountInString(askedHead))
	}
	choose(list, room)
	text, n = askedText(list, below)
	return text + state, n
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
	if !slices.ContainsFunc(list, func(q asking) bool { return !slices.Contains(whole, q.Seq) }) && s.leadText(me, maxAsked) == "" && me.Took == nil {
		return text, nil
	}
	me.Account, me.Model, me.Own = ev.Account, ev.Model, ev.Own
	skills := s.skillsOf(l, me, list)
	asked, took, room := "", "", min(maxAsked, max(minAsked, size/5))-utf8.RuneCountInString(skills)
	for { // a character can take four bytes, and the conversation has to keep a place in a small window
		took = s.tookText(me, room)
		asked, _ = s.againText(me, list, room-utf8.RuneCountInString(took), nil)
		asked += took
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
	less := len(asked) + len(skills) + len(askedEnd) + leftRoom
	text, whole = s.store.HistoryFor(ev.Own, me.ID, before, max(min(s.historyFor(l, ev.Account, ev.Model, less), size-less), 0), above, skip...)
	asked, n := s.againText(me, list, room-utf8.RuneCountInString(took), whole)
	asked += took + skills
	if t, _ := s.store.TookOver(me.ID); took != "" {
		asked = asNext(t, asked)
	}
	back = &wire.Event{Kind: wire.GaveBack, OK: true, Text: asked, More: max(n-1, 0), From: leader(list)}
	if text != "" {
		asked += askedEnd + text
	}
	return asked, back
}

// leader is the session that wrote the first message that is given back, if no person did.
func leader(list []asking) string {
	if i := slices.IndexFunc(list, func(q asking) bool { return q.shown != "" }); i >= 0 && list[i].Led {
		return list[i].From
	}
	return ""
}

// forAgain is what an agent gets that goes on in the same conversation after a summary, with a message
// or before the step of one. It is nothing if nothing was asked.
func (s *Server) forAgain(l *link, me wire.Session, ev wire.Event) (*wire.Again, error) {
	me.Account, me.Model, me.Own = ev.Account, ev.Model, ev.Own
	room := min(maxAsked, max(minAsked, s.historyFor(l, ev.Account, ev.Model, 0)/5))
	if me.Role == wire.Coordinator {
		return s.keptAgain(me, room), nil
	}
	list, err := s.questions(me, ev)
	if err != nil || len(list) == 0 && s.leadText(me, maxAsked) == "" {
		return nil, err
	}
	hasFiles := func(q asking) bool { return len(q.Files) > 0 && q.Kind != wire.WasAsked } // those stayed with the earlier lead
	skills := s.skillsOf(l, me, list)
	room -= utf8.RuneCountInString(skills)
	if slices.ContainsFunc(list, hasFiles) {
		room -= forFiles
	}
	text, n := s.againText(me, list, room, nil)
	return &wire.Again{Text: text + skills, More: max(n-1, 0), From: leader(list),
		Files: slices.ContainsFunc(list, func(q asking) bool { return q.shown != "" && hasFiles(q) })}, nil
}

const keptHead = "This comes from Workmate, not from the user. This conversation was shortened. This takes the place of what Workmate gave back before. " +
	"Below is what you keep. None of it is a new message, and it is no order to do something again. " +
	"look_back gives all that was said, word for word: use it before you go by the summary for anything else.\n\n"

// keptAgain is that for a coordinator: what it keeps already.
func (s *Server) keptAgain(me wire.Session, room int) *wire.Again {
	kept := s.keptFor(me)
	if len(openOnes(kept.Decisions)) == 0 && kept.At == 0 {
		return nil
	}
	room -= len(keptHead)
	return &wire.Again{Text: strings.TrimSpace(keptHead + decidedText(kept.Decisions, min(5000, room*5/8)) + stateText(kept, min(3000, room*3/8)))}
}

// askedAgain gives that to the app of the computer that the session is on, and to no other.
func (s *Server) askedAgain(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.AskAgain
	if !read(w, r, 4<<10, &q) {
		return
	}
	me, err := s.store.Session(q.Session)
	if err != nil || me.Computer != c.id {
		http.Error(w, "this is no session of this computer", http.StatusForbidden)
		return
	}
	l := s.linkOf(c.id)
	if l == nil { // what the model may have goes by what the app told of it
		http.Error(w, "this computer has no link to the server right now", http.StatusServiceUnavailable)
		return
	}
	// Whether the words may be those for a local model goes by the account that asks, and not by
	// the last message: that can wait for another one.
	x, err := s.forAgain(l, me, wire.Event{Kind: wire.User, Seq: me.Last + 1, Account: q.Account, Model: q.Model, Own: s.kindOf(l, q.Account) == wire.Own})
	if err != nil {
		fail(w, err)
		return
	} else if x == nil {
		x = &wire.Again{}
	}
	reply(w, x)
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
