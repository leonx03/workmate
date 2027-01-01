package server

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// The state of a lead: what it decided, what not to do again and what comes after its list. It gives
// the lines in the same call as that list, and gets them back when its conversation was shortened or
// began anew. A person reads it above the conversation, and can strike something out. No other session
// gets a word of it.

const (
	maxLine = 300 // characters, also of why

	forAsked = 4000 // characters of what is given back, in a text of wire.MostAgain; less in a smaller one
	forSteps = 1500

	maxAskedLine = 4000 // characters of a message, for the page
	maxStruck    = 60   // the same, in the line about striking out
	retryState   = 30 * time.Second
)

// ofPart is one part of the state: how many lines count at the same time, and how much of it is given back.
type ofPart struct {
	most, back int
	head, name string
	why        bool // a line needs a reason
}

var partsOfState = map[string]ofPart{
	wire.LineDecided: {40, 2000, "Decided", "decided", true},
	wire.LineAvoid:   {20, 1000, "Do not do again", "not to do again", true},
	wire.LineAfter:   {5, 500, "After your list", "after the list", false},
}

// keptStates holds what the server could not store. It is only in memory.
type keptStates struct {
	writing sync.Mutex // held from the look at a state until the change is stored; taken after supervising
	mu      sync.Mutex // taken last
	held    map[string]heldState
}

// heldState is what is not stored yet of a session: the lines, and the last list if that is not either.
type heldState struct {
	lines []wire.Line
	list  bool
	tasks []wire.Task
}

func (x heldState) count() int {
	if x.list {
		return len(x.lines) + 1
	}
	return len(x.lines)
}

func (k *keptStates) get(id string) (heldState, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	x, is := k.held[id]
	return x, is
}

// hold reports whether nothing was held yet.
func (k *keptStates) hold(id string, x heldState) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	_, was := k.held[id]
	if k.held == nil {
		k.held = map[string]heldState{}
	}
	k.held[id] = x
	return !was
}

func (k *keptStates) forget(id string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.held, id)
}

// keepsFor is what the row of a session says of its state, for a page.
func (s *Server) keepsFor(x wire.Session) *wire.Keeps {
	held, is := s.states.get(x.ID)
	if !is || x.Keeps == nil {
		return x.Keeps
	}
	k := *x.Keeps
	k.Held = held.count()
	return &k
}

const notHeld = "this is not kept yet, because the server could not store it. It holds it and tries again by itself, so go on with the work and do not give the same lines again"

// keepLead keeps the list of a lead with new lines for its state: all of it, or nothing.
func (s *Server) keepLead(me wire.Session, tasks []wire.Task, lines []wire.Line) (wire.SupervisorAnswer, error) {
	s.states.writing.Lock()
	defer s.states.writing.Unlock()
	if err := s.leadsNot(me.ID); err != nil { // that can have happened while this waited
		return wire.SupervisorAnswer{}, err
	}
	state := s.store.LeadState(me.ID)
	x, _ := s.states.get(me.ID)
	fresh, err := checkLines(state, x.lines, lines)
	if err != nil {
		return wire.SupervisorAnswer{}, err
	}
	x.lines = append(slices.Clone(x.lines), fresh...)
	if len(tasks) > 0 || len(lines) == 0 { // a lead that only gives lines did not empty its list
		x.list, x.tasks = true, tasks
	}
	if x.count() == 0 {
		return wire.SupervisorAnswer{Text: "Kept already.", Lines: true}, nil
	}
	names, err := s.storeState(me.ID, state, x)
	if err != nil {
		log.Printf("storage: %v", err)
		if s.states.hold(me.ID, x) {
			s.later(retryState, func() { s.retryState(me.ID) })
		}
		s.pushRow(me.ID)
		return wire.SupervisorAnswer{Lines: true}, errors.New(notHeld)
	}
	text := "Kept."
	if len(names) > 0 {
		text += " The new lines are " + strings.Join(names, ", ") + "."
	}
	return wire.SupervisorAnswer{Text: text, Lines: true}, nil
}

// checkLines gives the new lines as they are kept, without those that are there already, or says why
// they are not. Held are lines that wait to be stored.
func checkLines(state store.LeadState, held, lines []wire.Line) (fresh []wire.Line, err error) {
	replaced, count := map[string]bool{}, map[string]int{}
	add := func(l wire.Line) {
		count[l.Part]++
		if i := slices.IndexFunc(state.Lines, func(x wire.StateLine) bool { return x.ID == l.Replaces && l.Replaces != "" }); i >= 0 {
			replaced[l.Replaces] = true
			if state.Live(state.Lines[i]) {
				count[state.Lines[i].Part]--
			}
		}
	}
	for _, l := range state.Lines {
		if state.Live(l) {
			count[l.Part]++
		}
	}
	for _, l := range held {
		add(l)
	}
	for _, l := range lines {
		p, is := partsOfState[l.Part]
		l = wire.Line{Part: l.Part, Text: oneLine(l.Text), Why: oneLine(l.Why), Replaces: strings.TrimSpace(l.Replaces)}
		begin := "\"" + clip(l.Text, 60) + "\""
		same := func(x wire.Line) bool { return x.Part == l.Part && strings.EqualFold(x.Text, l.Text) }
		switch {
		case !is:
			return nil, fmt.Errorf("the part of a line is one of %s; nothing is kept", strings.Join(wire.LineParts, ", "))
		case l.Text == "":
			return nil, errors.New("a line needs a text; nothing is kept")
		case p.why && l.Why == "":
			return nil, fmt.Errorf("say in why the reason of %s; nothing is kept", begin)
		case utf8.RuneCountInString(l.Text) > maxLine || utf8.RuneCountInString(l.Why) > maxLine:
			return nil, fmt.Errorf("a line has at most %d characters, and its why too, so nothing is kept; make %s shorter", maxLine, begin)
		case slices.ContainsFunc(state.Lines, func(x wire.StateLine) bool { return same(x.Line) && x.Off != "" }):
			return nil, fmt.Errorf("the user struck out %s, so it does not count and nothing is kept; leave that line out", begin)
		case slices.ContainsFunc(state.Lines, func(x wire.StateLine) bool { return same(x.Line) && state.Live(x) && !replaced[x.ID] }), slices.ContainsFunc(held, same), slices.ContainsFunc(fresh, same):
			continue // the answer to it got lost, or it is there twice
		case l.Replaces != "" && (replaced[l.Replaces] || !slices.ContainsFunc(state.Lines, func(x wire.StateLine) bool { return x.ID == l.Replaces && !x.Over })):
			return nil, fmt.Errorf("there is no line %s that counts, so %s cannot take its place; nothing is kept", clip(l.Replaces, 40), begin)
		}
		add(l)
		fresh = append(fresh, l)
	}
	for _, part := range wire.LineParts {
		p := partsOfState[part]
		if count[part] <= p.most || !slices.ContainsFunc(fresh, func(l wire.Line) bool { return l.Part == part }) {
			continue
		}
		oldest := []string{}
		for _, l := range state.Lines {
			if l.Part == part && state.Live(l) && !replaced[l.ID] && len(oldest) < 5 {
				oldest = append(oldest, l.ID+" ("+clip(l.Text, 60)+")")
			}
		}
		return nil, fmt.Errorf("at most %d lines of the part %s fit, so nothing is kept. Let a new line take the place of one that is old, with replaces. The oldest ones are %s", p.most, part, strings.Join(oldest, ", "))
	}
	return fresh, nil
}

// storeState writes that, and gives the names of the new lines. It needs writing.
func (s *Server) storeState(id string, state store.LeadState, x heldState) (names []string, err error) {
	evs := []wire.Event{}
	if x.list {
		evs = append(evs, wire.Event{Kind: wire.Tasks, Tasks: x.tasks})
	}
	for i, l := range x.lines {
		l.ID = state.NextLine(i)
		names = append(names, l.ID)
		evs = append(evs, wire.Event{Kind: wire.KeptLine, Line: &l})
	}
	if evs, err = s.store.Append(id, evs...); err != nil {
		return nil, err
	}
	s.states.forget(id)
	s.pushEvents(id, evs)
	return names, nil
}

// saveState tries once more to store what is held of a session.
func (s *Server) saveState(id string) error {
	s.states.writing.Lock()
	defer s.states.writing.Unlock()
	x, is := s.states.get(id)
	if !is {
		return nil
	}
	_, err := s.storeState(id, s.store.LeadState(id), x)
	if errors.Is(err, store.ErrUnknown) { // it was deleted, and its state with it
		s.states.forget(id)
	}
	return err
}

func (s *Server) retryState(id string) {
	if err := s.saveState(id); err != nil && !errors.Is(err, store.ErrUnknown) {
		log.Printf("storage: %v", err)
		s.later(retryState, func() { s.retryState(id) })
	}
}

// ---- What the lead gets back ----

// leadText is the state as the lead gets it back, in a text of room characters with what was asked. It is
// empty if there is nothing in it.
func (s *Server) leadText(me wire.Session, room int) string {
	if me.Role != wire.Lead {
		return ""
	}
	state := s.store.LeadState(me.ID)
	steps, lines := stepsText(me.Tasks, shareOf(forSteps, room)), linesText(state, room)
	if steps+lines == "" && len(state.Struck) == 0 {
		return ""
	}
	text := "\n\nYour state, as you kept it"
	if state.Keeps.At > 0 {
		text += " last at " + store.Stamp(state.Keeps.At) + " UTC"
	}
	text += ". What you did after that is not in it.\n"
	if len(state.Struck) > 0 {
		text += "The user struck something out. That is left out here, and where a summary still tells of it, it does not count.\n"
	}
	return strings.TrimRight(text+steps+lines, "\n")
}

// shareOf is the part of a room that something gets which has most characters of wire.MostAgain.
func shareOf(most, room int) int { return min(most, most*max(room, 0)/wire.MostAgain) }

// stepsText tells which steps are busy, stuck or to do, and how many are done, in at most so many characters.
func stepsText(list []wire.Task, most int) string {
	if len(list) == 0 {
		return ""
	}
	done, lines := 0, []string{}
	for _, state := range []string{"busy", "stuck", "todo"} {
		for _, t := range list {
			if t.State != state {
				continue
			}
			line := "- [" + t.State + "] " + t.Text
			if t.Done != "" {
				line += " | done when: " + t.Done
			}
			if t.Note != "" {
				line += " | " + t.Note
			}
			lines = append(lines, line)
		}
	}
	for _, t := range list {
		if t.State == "done" {
			done++
		}
	}
	return fitting(fmt.Sprintf("Steps, %d of %d done", done, len(list)), lines, most)
}

// linesText tells the lines that count, the newest first.
func linesText(state store.LeadState, room int) (text string) {
	for _, part := range wire.LineParts {
		p, lines := partsOfState[part], []string{}
		for _, l := range slices.Backward(state.Lines) {
			if l.Part != part || !state.Live(l) {
				continue
			}
			line := "- " + l.ID + ", " + store.Stamp(l.At) + ": " + l.Text
			if l.Why != "" {
				line += " | why: " + l.Why
			}
			lines = append(lines, line)
		}
		text += fitting(p.head, lines, shareOf(p.back, room))
	}
	return text
}

const leftLines = 40 // characters, for how many are not there

// fitting gives a head with the first lines that fit whole. Of the very first one there is always the begin.
func fitting(head string, lines []string, most int) string {
	if len(lines) == 0 {
		if strings.HasPrefix(head, "Steps") {
			return clip(head, max(most-2, 1)) + ".\n"
		}
		return ""
	}
	text := head + ":\n"
	free, n := most-utf8.RuneCountInString(text)-leftLines, 0
	for i, line := range lines {
		if i == 0 && free > 2 { // with a sign that it is cut, and the end of the line
			line = clip(line, free-2)
		}
		size := utf8.RuneCountInString(line) + 1
		if size > free {
			break
		}
		text, free, n = text+line+"\n", free-size, n+1
	}
	if n == 0 {
		return ""
	}
	if left := len(lines) - n; left > 0 {
		text += fmt.Sprintf("(%d more did not fit here.)\n", left)
	}
	return text
}

// struckText comes before a message of a lead that is the first since a person struck something out.
func (s *Server) struckText(me wire.Session, ev wire.Event) string {
	list := s.store.StruckBefore(me.ID, ev)
	if len(list) == 0 {
		return ""
	}
	out, back := "", ""
	state := s.store.LeadState(me.ID)
	for _, x := range list {
		what := "- " + x.ID
		if i := slices.IndexFunc(state.Lines, func(l wire.StateLine) bool { return l.ID == x.ID }); i >= 0 {
			what += ", " + partsOfState[state.Lines[i].Part].name + ": " + state.Lines[i].Text
		} else if q, is := s.askedOne(me, x.ID, ev.Own); is {
			what = "- their message of " + store.Stamp(q.At) + " UTC: " + clip(q.words, maxLine)
		}
		if x.Off {
			out += what + "\n"
		} else {
			back += what + "\n"
		}
	}
	text := "This comes from Workmate, not from the user.\n"
	if out != "" {
		text += "The user struck this out in your state. It does not count any more, also where this conversation still tells of it:\n" + out
	}
	if back != "" {
		text += "The user took it back that this was struck out, so it counts again:\n" + back
	}
	return text + "\nThe message:\n\n"
}

// askedOne is a message that was asked, by its name in the state, in the words for such a model.
func (s *Server) askedOne(me wire.Session, id string, own bool) (asking, bool) {
	list, err := s.askedAll(me, wire.Event{Seq: me.Last + 1, Own: own})
	if err != nil {
		return asking{}, false
	}
	i := slices.IndexFunc(list, func(q asking) bool { return store.OfMessage(q.Seq) == id || q.Copy(id) })
	if i < 0 {
		return asking{}, false
	}
	return list[i], true
}

// ---- What a person does with it ----

// leadOf gives the lead that a page asks about.
func (s *Server) leadOf(w http.ResponseWriter, r *http.Request) (me wire.Session, ok bool) {
	me, err := s.store.Session(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return me, false
	}
	if me.Role != wire.Lead {
		http.Error(w, "only a lead keeps this", http.StatusNotFound)
		return me, false
	}
	return me, true
}

// readState gives the state to a page that may read the conversation.
func (s *Server) readState(w http.ResponseWriter, r *http.Request, _ caller) {
	me, ok := s.leadOf(w, r)
	if !ok {
		return
	}
	state := s.store.LeadState(me.ID)
	asked, err := s.askedAll(me, wire.Event{Seq: me.Last + 1, Own: true}) // this goes to no model
	if err != nil {
		fail(w, err)
		return
	}
	held, _ := s.states.get(me.ID)
	out := wire.LeadState{N: state.Keeps.N, Asked: []wire.AskedLine{}, Lines: []wire.StateLine{}, Held: held.lines, List: held.list}
	for _, q := range asked {
		id := store.OfMessage(q.Seq)
		x := wire.AskedLine{ID: id, Seq: q.Seq, At: q.At, Text: s.wordsFor(me, q.Event), Led: q.Led, Before: q.Kind == wire.WasAsked, Off: state.Struck[id].By}
		if all := []rune(x.Text); len(all) > maxAskedLine {
			x.Text, x.Cut = string(all[:maxAskedLine]), true
		}
		for _, f := range q.Files {
			x.Files = append(x.Files, f.Name)
		}
		out.Asked = append(out.Asked, x)
	}
	for _, l := range slices.Backward(state.Lines) {
		if l.Off != "" || !l.Over {
			out.Lines = append(out.Lines, l)
		}
	}
	reply(w, out)
}

// mayChange lets through who may send a message to that lead.
func (s *Server) mayChange(w http.ResponseWriter, r *http.Request, c caller) (me wire.Session, ok bool) {
	if me, ok = s.leadOf(w, r); !ok || s.apartStops(w, c, me) {
		return me, false
	}
	if me.Next != "" {
		http.Error(w, "another lead took over from this one, so change it there", http.StatusConflict)
		return me, false
	}
	if err := s.moves.at(me.Computer, me.Folder); err != nil {
		refuse(w, err)
		return me, false
	}
	return me, true
}

// pressIn is the message of a button in the state of a lead at work, on the model that it is on.
func pressIn(c caller, what, text string) func(wire.Session) wire.Event {
	return func(x wire.Session) wire.Event {
		return wire.Event{Kind: wire.User, ID: store.NewID(), By: c.name, Pressed: what, Text: text, Account: x.Account, Model: x.Model, Effort: x.Effort, Auto: x.Auto, Own: x.Own}
	}
}

const (
	struckPress = "This comes from a button in Workmate that the user pressed; they wrote nothing with it. They changed what counts in your state. Go on with your work, and go by that from now on. If you were at work on something that does not count any more, stop with that part."
	keepPress   = "This comes from a button in Workmate that the user pressed; they wrote nothing with it. Bring your state up to date now with keep_tasks: the whole list, and as lines what was decided, what did not work and what comes after the list, if that is not in it yet. Then go on with your work."
)

func (s *Server) strikeOut(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.StrikeOut
	if !read(w, r, 1<<10, &q) {
		return
	}
	me, ok := s.mayChange(w, r, c)
	if !ok {
		return
	}
	ev := wire.Event{Kind: wire.Struck, ID: q.ID, OK: q.Off, By: c.name}
	is := false
	if seq, yes := strings.CutPrefix(q.ID, "m"); yes {
		if _, err := strconv.ParseInt(seq, 10, 64); err == nil {
			var x asking
			x, is = s.askedOne(me, q.ID, true)
			ev.Text = clip(x.words, maxStruck)
		}
	}
	for _, l := range s.store.LeadState(me.ID).Lines {
		if l.ID == q.ID {
			ev.Text = clip(l.Text, maxStruck)
		}
	}
	s.states.writing.Lock()
	evs, err := s.store.Strike(me.ID, ev, is, pressIn(c, wire.PressedStruck, struckPress))
	s.states.writing.Unlock()
	s.tellPress(w, me.ID, evs, err)
}

// askToKeep asks a lead that is at work to bring its state up to date.
func (s *Server) askToKeep(w http.ResponseWriter, r *http.Request, c caller) {
	me, ok := s.mayChange(w, r, c)
	if !ok {
		return
	}
	evs, err := s.store.PressKeep(me.ID, pressIn(c, wire.PressedKeep, keepPress))
	s.tellPress(w, me.ID, evs, err)
}

func (s *Server) tellPress(w http.ResponseWriter, id string, evs []wire.Event, err error) {
	switch {
	case errors.Is(err, store.ErrNoLine), errors.Is(err, store.ErrReplaced), errors.Is(err, store.ErrRests):
		http.Error(w, err.Error(), http.StatusConflict)
		return
	case err != nil:
		fail(w, err)
		return
	}
	s.pushEvents(id, evs)
	s.deliver(id, evs)
	w.WriteHeader(http.StatusNoContent)
}

// saveAgain tries to store what is held, because a person asks for it.
func (s *Server) saveAgain(w http.ResponseWriter, r *http.Request, c caller) {
	me, ok := s.mayChange(w, r, c)
	if !ok {
		return
	}
	if err := s.saveState(me.ID); err != nil {
		fail(w, err)
		return
	}
	s.pushRow(me.ID)
	w.WriteHeader(http.StatusNoContent)
}
