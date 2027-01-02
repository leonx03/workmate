package server

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A choice that a coordinator leaves for the user: a question with a few answers, that waits
// beside the conversation and holds up no turn. It gives no right to anything.
//
// The answer is an ordinary message of a person. What is stored of it as text names only the
// choice and the number of the option. The words are added on the way to whoever gets them, by
// one rule: mayTell. So a thread that goes to a local model later takes its words along out of
// all that was said about it, and a place that was forgotten here has none of them either.

const (
	leaveChoice = "leave_choice"

	maxChoices     = 8 // open at the same time
	maxQuestion    = 300
	maxOption      = 80
	minOptions     = 2
	maxOptions     = 4
	maxWhy         = 300
	maxChoicesSize = 6 << 10 // of all open ones together, as a new conversation gets them
)

// mayTell says who may have the words of a choice: whoever is on a local model, and else only
// if it is certain that they are not of one. All that is not in this list stays out.
func (s *Server) mayTell(me wire.Session, c wire.Choice) bool {
	if me.Own {
		return true
	}
	if c.ID == "" || c.Own {
		return false
	}
	if c.Session == "" {
		return true
	}
	x, err := s.store.Session(c.Session)
	if err != nil {
		return errors.Is(err, store.ErrUnknown) && c.Left
	}
	return !x.Own
}

func (s *Server) unseen(me wire.Session, a *wire.AnswerTo) bool {
	return a != nil && !s.mayTell(me, s.store.Choice(me.ID, a.ID).Choice)
}

// superviseChoice leaves a choice, or takes one back. It needs supervising.
func (s *Server) superviseChoice(me wire.Session, l *link, q wire.SupervisorAsk) (wire.SupervisorAnswer, error) {
	no := func(text string, x ...any) (wire.SupervisorAnswer, error) {
		return wire.SupervisorAnswer{}, fmt.Errorf(text+". Nothing changed", x...)
	}
	if me.Role != wire.Coordinator {
		return wire.SupervisorAnswer{}, errors.New("only a coordinator leaves choices")
	}
	c := wire.Choice{Question: plain(q.Question), Advice: q.Advice, Why: plain(q.Why), Own: me.Own}
	if q.Done != "" {
		if c.Question != "" || len(q.Options) > 0 || q.Advice != 0 || q.To != "" || q.File != "" {
			return no("one at a time: done goes only with why, and takes a choice back")
		}
		return s.takeChoiceBack(me, strings.TrimSpace(q.Done), c.Why)
	}
	switch {
	case c.Question == "":
		return no("give the question, or with done the name of a choice to take back")
	case utf8.RuneCountInString(c.Question) > maxQuestion:
		return no("question can have at most %d characters", maxQuestion)
	case len(q.Options) < minOptions || len(q.Options) > maxOptions:
		return no("give %d to %d options", minOptions, maxOptions)
	case q.Advice < 0 || q.Advice > len(q.Options):
		return no("advice is the number of one of the options, where 1 is the first")
	case c.Why != "" && q.Advice == 0:
		return no("why says why you advise that option, so it goes with advice")
	case utf8.RuneCountInString(c.Why) > maxWhy:
		return no("why can have at most %d characters", maxWhy)
	}
	same := map[string]bool{bare("something else"): true}
	for _, x := range q.Options {
		x = plain(x)
		switch {
		case x == "" || bare(x) == "":
			return no("an option is empty")
		case utf8.RuneCountInString(x) > maxOption:
			return no("an option can have at most %d characters", maxOption)
		case bare(x) == bare("something else"):
			return no("the user can always answer in their own words, so leave that option out")
		case same[bare(x)]:
			return no("two options are the same")
		}
		same[bare(x)], c.Options = true, append(c.Options, x)
	}
	if q.To != "" {
		list := s.reached(me, l)
		i := slices.IndexFunc(list, func(x wire.Session) bool { return x.ID == q.To })
		if i < 0 || s.coordinatorOver(q.To) != me.ID {
			return no("you lead no session with that ID; show_sessions gives them")
		} else if private(me, list[i]) {
			return no("that session is on a local model, so you cannot leave a choice about it; the user looks at it there")
		}
		c.Session = q.To
	}
	if name := strings.TrimSpace(q.File); name != "" {
		f := s.sharedAs(me, l, name)
		if f.ID == "" {
			return no("your folder has no shared file with that name; shared_files gives them")
		}
		c.File, c.Name, c.Folder = f.ID, f.Name, f.Folder
	}
	all := s.store.Choices(me.ID)
	c.ID = fmt.Sprintf("c%d", len(all)+1)
	names, size := []string{}, len(s.choiceText(me, c))
	for _, x := range all {
		if x.How != "" {
			continue
		}
		if x.Question == c.Question && x.Session == c.Session && slices.Equal(x.Options, c.Options) && x.File == c.File {
			return wire.SupervisorAnswer{Text: "This waits for the user already, as " + x.ID + "."}, nil
		}
		names, size = append(names, x.ID), size+len(s.choiceText(me, x.Choice))
	}
	if len(names) >= maxChoices {
		return no("%d choices wait already, and no more fit: %s. Take back what does not count any more, with done and why, or wait for an answer", len(names), strings.Join(names, ", "))
	} else if size > maxChoicesSize && len(names) > 0 {
		return no("the open choices are too long together: %s. Make this one shorter, or take one back with done and why", strings.Join(names, ", "))
	}
	return s.keep(me, wire.Event{Kind: wire.LeftChoice, Choice: &c}, "Left as "+c.ID+". It waits beside the conversation, and the answer comes to you as a message of the user. Go on with what does not need it, or end your turn. If the user answers it in their own words in another message, or it does not count any more, take it back: done "+c.ID+", with why.")
}

func (s *Server) takeChoiceBack(me wire.Session, id, why string) (wire.SupervisorAnswer, error) {
	switch {
	case why == "":
		return wire.SupervisorAnswer{}, errors.New("say in why you take it back. Nothing changed")
	case utf8.RuneCountInString(why) > maxWhy:
		return wire.SupervisorAnswer{}, fmt.Errorf("why can have at most %d characters. Nothing changed", maxWhy)
	}
	evs, err := s.store.EndChoice(me.ID, wire.Choice{ID: id, How: wire.ChoiceTaken, Why: why})
	switch {
	case errors.Is(err, store.ErrNoChoice):
		return wire.SupervisorAnswer{}, errors.New("there is no choice " + clip(id, 40) + "; look_back without find and from gives those that wait")
	case errors.Is(err, store.ErrTakenBack):
		return wire.SupervisorAnswer{Text: id + " does not wait any more already."}, nil
	case errors.Is(err, store.ErrAnswered):
		return wire.SupervisorAnswer{}, errors.New("the user answered " + id + " already, so it stays. If you did not get that message yet, it still comes")
	case err != nil:
		return wire.SupervisorAnswer{}, errNotKept
	}
	s.pushEvents(me.ID, evs)
	return wire.SupervisorAnswer{Text: "Took back " + id + ". Nobody can answer it any more."}, nil
}

// sharedAs gives the newest shared file with a name in the folder of a session, or nothing.
func (s *Server) sharedAs(me wire.Session, l *link, name string) (f wire.File) {
	_, may := s.reach(me, l)
	for _, x := range s.files.all() {
		if x.Name == name && may(x.Folder) && s.nameFor(me, l, x) == x.Name && x.At >= f.At {
			f = x
		}
	}
	return f
}

// fileOf gives the shared file that belongs to a choice, if me may have it. Shared again it is
// the new one, which is what the user should look at.
func (s *Server) fileOf(me wire.Session, c wire.Choice) (wire.File, bool) {
	f, is := s.files.get(c.File)
	if !is && c.Folder != "" {
		f, is = s.files.named(c.Folder, c.Name)
	}
	if !is || f.Own && !me.Own {
		return wire.File{}, false
	}
	return f, true
}

// plain gives the words of a model on one line, without what a person cannot see. That can
// turn the order of words around, or make two that differ look the same.
func plain(text string) string {
	return oneLine(strings.Map(func(r rune) rune {
		switch {
		case r == '\u200d': // holds the parts of one picture together
			return r
		case unicode.IsSpace(r) || unicode.Is(unicode.Cc, r):
			return ' '
		case unicode.Is(unicode.C, r) || r == utf8.RuneError:
			return -1
		}
		return r
	}, text))
}

// bare is a text to compare with another one.
func bare(text string) string {
	return strings.ToLower(strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsSymbol(r) {
			return r
		}
		return -1
	}, text))
}

// mayPress says why somebody cannot answer a choice or let a session go on: a browser beside agents, and
// the window of such a computer while a session has its desktop. An agent could do it there.
func (s *Server) mayPress(c caller, what string) error {
	if !c.mayApprove && !c.isComputer {
		return refusal{http.StatusForbidden, "a computer that runs agents cannot " + what + " this in a browser; use a phone or that computer's Workmate window"}
	}
	if c.isComputer && s.desks.usedOn(c.id) {
		return refusal{http.StatusForbidden, "a session uses this computer now and could press this itself; " + what + " it on another device"}
	}
	return nil
}

// answerTo makes the answer to a choice out of a message, and what is stored as its text. Only
// a person gives one, from where they can also say yes to something.
func (s *Server) answerTo(c caller, me wire.Session, id, words string) (string, *wire.AnswerTo, error) {
	if id == "" {
		return words, nil, nil
	}
	if err := s.mayPress(c, "answer"); err != nil {
		return "", nil, err
	}
	x := s.store.Choice(me.ID, id)
	if x.ID == "" {
		return "", nil, closedChoice(store.ErrNoChoice)
	} else if x.How == wire.ChoiceAnswered {
		return "", nil, closedChoice(store.ErrAnswered)
	} else if x.How != "" {
		return "", nil, closedChoice(store.ErrTakenBack)
	}
	a := &wire.AnswerTo{ID: id, Option: slices.Index(x.Options, words) + 1}
	if a.Option == 0 {
		// That this message goes to an outside model is settled already, but not that a session
		// on a local one is quoted there.
		if x.Own = false; !s.mayTell(me, x.Choice) {
			return "", nil, refusal{http.StatusConflict, "this is about a session on a local model, so answer it with a button in that session"}
		}
		a.Words = words
	}
	for _, y := range s.store.Choices(me.ID) {
		if y.How == "" && y.ID != id && x.Session != "" && y.Session != "" && (y.Session == x.Session || s.titleOf(y.Session) == s.titleOf(x.Session)) {
			a.With = true
		}
	}
	return neutral(*a), a, nil
}

// liftsIn says whether an answer to a choice about this session can lift its lock, as it is now.
func liftsIn(boss string, x wire.Session) bool {
	return fitsUnder(boss, x) && x.Alone >= maxAlone
}

// letsOf is the mark of the lock that an answer to a choice about a thread lifts, or nothing.
func (s *Server) letsOf(boss, thread string) string {
	if x, mark, err := s.store.Lock(thread); err == nil && liftsIn(boss, x) {
		return mark
	}
	return ""
}

// sayAnswer stores an answer to a choice. Only if it counts for the leads, and has the mark of the lock that
// the card showed, it also lifts that; lead is the one that may go on then. That starts nothing there.
func (s *Server) sayAnswer(boss string, ev wire.Event) (evs []wire.Event, lead string, err error) {
	evs, lifted, err := s.store.SayAnswer(boss, ev, func(x wire.Session) bool { return ev.Counts && liftsIn(boss, x) })
	if len(lifted) > 0 {
		lead = s.store.Choice(boss, ev.Answers.ID).Session
	}
	return evs, lead, err
}

// liftsBack makes the locks of the leads of a coordinator again what its answers say: one that no model got
// lifts nothing any more. It compares, so it does not matter how often it runs.
func (s *Server) liftsBack(boss string) {
	gone := s.store.Unlifted(boss)
	if len(gone) == 0 {
		return
	}
	for _, x := range s.store.List() {
		if x.Role != wire.Lead || x.Parent != boss {
			continue
		}
		if evs, err := s.store.Unlift(x.ID, gone); err != nil {
			log.Printf("storage: %v", err)
		} else if len(evs) > 0 {
			s.pushRow(x.ID)
		}
	}
}

// liftsLeft is for a new start: the server can have stopped between an answer and the lock that it lifted.
func (s *Server) liftsLeft(boss string) {
	for _, c := range s.store.Choices(boss) {
		if c.Lifter == "" {
			continue
		}
		if _, err := s.store.Lift(c, func(x wire.Session) bool { return liftsIn(boss, x) }); err != nil && !errors.Is(err, store.ErrUnknown) {
			log.Printf("storage: %v", err)
		}
	}
}

// mayGoOn is what a coordinator hears from Workmate behind an answer that lifted the lock of a lead. It is
// made on the way and never stored, so nothing that reads the words of the user has it. That the answer says
// so is not enough: the lead itself has to have that step, and to wait for a message still. A turn that was
// cut off before it did anything brings its message once more, and this with it.
func (s *Server) mayGoOn(me wire.Session, ev wire.Event) (text string) {
	if me.Role != wire.Coordinator || ev.Kind != wire.User || ev.From != "" {
		return ""
	}
	again := map[string]bool{}
	if ev.Cut != "" {
		for _, found := range inCut.FindAllStringSubmatch(ev.Text, -1) {
			again[found[1]] = true
		}
	}
	for _, c := range s.store.Choices(me.ID) {
		if c.Lifter == "" || c.Lifter != ev.ID && !again[c.ID] {
			continue
		}
		x, err := s.store.Session(c.Session)
		if err != nil || !fitsUnder(me.ID, x) || !x.Awaits || !s.hasLift(x.ID, c.Lifter) {
			continue
		}
		text += fmt.Sprintf("\n\nThis comes from Workmate, not from the user: with this answer the lead %s %s may go on. It does nothing before you send it a message, and what it missed comes right after that. If the answer means that it should not go on, send it nothing. This approves nothing.", x.ID, quoted(x.Title))
	}
	return text
}

// hasLift reports whether a lead has the step of this answer that lifted its lock. The disk can have
// refused it, and another answer can have lifted the lock since.
func (s *Server) hasLift(lead, answer string) (has bool) {
	err := s.store.Walk(lead, func(ev wire.Event) {
		if ev.Kind == wire.Counted && ev.ID == answer {
			has = ev.OK && ev.Lifted
		}
	})
	return has && err == nil
}

// quoted is a title within a sentence of Workmate. A model can have given it, so nothing in it ends the
// quote.
func quoted(title string) string {
	return `"` + strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Quotation_Mark, r) || strings.ContainsRune("\\`´ʺˮ″‶", r) {
			return '\''
		}
		return r
	}, clip(plain(title), 80)) + `"`
}

func closedChoice(err error) error {
	switch {
	case errors.Is(err, store.ErrAnswered):
		return refusal{http.StatusConflict, "This was answered already."}
	case errors.Is(err, store.ErrTakenBack):
		return refusal{http.StatusConflict, "This was taken back, so nothing was sent."}
	case errors.Is(err, store.ErrNoChoice):
		return refusal{http.StatusConflict, "This choice is not there any more, so nothing was sent."}
	}
	return err
}

// neutral is an answer without a word of what it is about.
func neutral(a wire.AnswerTo) string {
	if a.Option > 0 {
		return fmt.Sprintf("The choice %s: option %d", a.ID, a.Option)
	}
	return fmt.Sprintf("The choice %s: own words", a.ID)
}

// inCut finds an answer in a message with which a turn goes on that did not begin yet.
var inCut = regexp.MustCompile(regexp.QuoteMeta(store.AskedText) + `The choice (c\d+): (?:option \d+|own words)`)

// wordsFor is the text of a message as me may have it. All that shows or sends one asks this.
func (s *Server) wordsFor(me wire.Session, ev wire.Event) string {
	switch {
	case ev.Kind != wire.User || ev.From != "":
	case ev.Cut != "":
		return inCut.ReplaceAllStringFunc(ev.Text, func(found string) string {
			c := s.store.Choice(me.ID, inCut.FindStringSubmatch(found)[1])
			if c.How != wire.ChoiceAnswered {
				return found
			}
			return store.AskedText + s.answerFor(me, wire.AnswerTo{ID: c.ID, Option: c.Option, Words: c.Words, With: c.With})
		})
	case ev.Answers != nil:
		return s.answerFor(me, *ev.Answers)
	}
	return ev.Text
}

const notTold = " (this is about a session on a local model, so its words are only there)"

func (s *Server) answerFor(me wire.Session, a wire.AnswerTo) string {
	c := s.store.Choice(me.ID, a.ID).Choice
	if !s.mayTell(me, c) {
		return neutral(a) + notTold
	}
	head := s.titleOf(c.Session)
	if head == "" {
		head = c.Question
	} else if head += ":"; a.With {
		head += " " + c.Question
	}
	text := head + " " + chosen(c, a)
	if r, _ := utf8.DecodeRuneInString(text); !unicode.IsLetter(r) && !unicode.IsNumber(r) {
		text = "Answer: " + text // a model wrote that begin, so it may not read as a command to the agent
	}
	return text
}

func chosen(c wire.Choice, a wire.AnswerTo) string {
	if a.Option > 0 && a.Option <= len(c.Options) {
		return c.Options[a.Option-1]
	}
	return a.Words
}

// titleOf is empty for no session, and for one that is gone.
func (s *Server) titleOf(id string) string {
	if x, err := s.store.Session(id); id != "" && err == nil {
		return clip(plain(x.Title), 80)
	}
	return ""
}

// saidFor gives what a person said in a step, and for an answer to which choice. Decisions
// have places in that text, so it holds nothing that can change, such as the title.
func (s *Server) saidFor(me wire.Session, ev wire.Event) (text string, before spokenTo, is bool) {
	if text, is = byPerson(ev); !is || ev.Kind != wire.User || ev.Answers == nil {
		return text, before, is
	}
	c := s.store.Choice(me.ID, ev.Answers.ID).Choice
	if !s.mayTell(me, c) {
		return neutral(*ev.Answers) + notTold, before, true
	}
	about := "your choice " + c.ID
	if c.Session != "" {
		about += ", about " + s.threadName(me, c.Session)
	}
	return chosen(c, *ev.Answers), spokenTo{text: about + ": " + c.Question, left: true}, true
}

// choiceIn finds the choice that a message answered.
func choiceIn(all []store.Choice, seq int64) wire.Choice {
	for _, c := range all {
		if slices.Contains(c.In, seq) {
			return c.Choice
		}
	}
	return wire.Choice{}
}

// withoutWords is a decision in an answer, without what it was about.
func withoutWords(d wire.Decision, c wire.Choice) wire.Decision {
	d.About, d.Words, d.Part, d.More = "the choice "+c.ID+notTold, neutral(wire.AnswerTo{ID: c.ID, Option: c.Option}), false, false
	if d.Why != "" {
		d.Why = "not told here"
	}
	return d
}

func (s *Server) decisionFor(me wire.Session, d wire.Decision) wire.Decision {
	if c := choiceIn(s.store.Choices(me.ID), d.Seq); c.ID != "" && !s.mayTell(me, c) {
		return withoutWords(d, c)
	}
	return d
}

// keptFor is what a coordinator kept, as me may have it.
func (s *Server) keptFor(me wire.Session) store.Kept {
	kept := s.store.Kept(me.ID)
	kept.Decisions = slices.Clone(kept.Decisions)
	for i, d := range kept.Decisions {
		kept.Decisions[i] = s.decisionFor(me, d)
	}
	return kept
}

// keptForRow is that for a row on the page, which is stored as it is. So it never has the
// words of a choice about a thread, that can go to a local model after it.
func (s *Server) keptForRow(id string) store.Kept {
	kept, all := s.store.Kept(id), s.store.Choices(id)
	kept.Decisions = slices.Clone(kept.Decisions)
	for i, d := range kept.Decisions {
		if c := choiceIn(all, d.Seq); c.ID != "" && (c.Session != "" || c.Own) {
			kept.Decisions[i] = withoutWords(d, c)
			kept.Decisions[i].About = "the choice " + c.ID
		}
	}
	return kept
}

// choiceText tells about an open one.
func (s *Server) choiceText(me wire.Session, c wire.Choice) string {
	if !s.mayTell(me, c) {
		return c.ID + notTold + "\n\n"
	}
	text := c.ID + ", left on " + day(c.At)
	if c.Session != "" {
		text += ", about " + s.threadName(me, c.Session)
	}
	text += ": " + c.Question + "\n"
	for i, x := range c.Options {
		text += fmt.Sprintf("%d. %s", i+1, x)
		if c.Advice == i+1 {
			text += " (your advice)"
		}
		text += "\n"
	}
	if c.Why != "" {
		text += "Why: " + c.Why + "\n"
	}
	if f, is := s.fileOf(me, c); is {
		text += "File: " + f.Name + "\n"
	}
	return text + "\n"
}

const choicesHead = "Choices that you left and that still wait for the user. Do not ask them again. Take one back with leave_choice, done and why, if it does not count any more or the user answered it in other words:\n\n"

// choicesText gives all open ones whole, the oldest first, or nothing. If that is more than
// fits with a small model, it gives only what they ask.
func (s *Server) choicesText(me wire.Session, most int) string {
	whole, begins := "", ""
	for _, c := range s.store.Choices(me.ID) {
		if c.How != "" {
			continue
		}
		whole += s.choiceText(me, c.Choice)
		if begins += c.ID; s.mayTell(me, c.Choice) {
			begins += ": " + clip(c.Question, 100)
		}
		begins += "\n"
	}
	if whole == "" {
		return ""
	} else if len(choicesHead+whole) <= most {
		return choicesHead + whole
	}
	return choicesHead + begins + "look_back without find and from gives all of them.\n\n"
}

// choiceFor is one as a page gets it. Of what is private it hears that something waits, or
// does not any more.
func (s *Server) choiceFor(me wire.Session, c wire.Choice) wire.Choice {
	if s.mayTell(me, c) {
		c.Own, c.Left = false, false
		f, _ := s.fileOf(me, c)
		c.File, c.Name, c.Folder = f.ID, f.Name, f.Folder
		return c
	}
	less := wire.Choice{ID: c.ID, Session: c.Session, Seq: c.Seq, At: c.At, Private: true}
	if c.How != "" {
		less.How = wire.ChoiceGone
	}
	return less
}

// openChoices gives those that wait. With of only those about that thread, for the page of the
// thread itself: whoever reads that can read all that is said about it. If the thread is a lead that is
// locked, and an answer lifts that, it has the mark of the lock. That comes from what the server knows of
// the thread, and never from the words of the choice.
func (s *Server) openChoices(me wire.Session, of string) (out []wire.Choice) {
	me.Own = me.Own || of != ""
	for _, c := range s.store.Choices(me.ID) {
		if c.How == "" && (of == "" || c.Session == of) {
			x := s.choiceFor(me, c.Choice)
			if !x.Private {
				x.Lets = s.letsOf(me.ID, c.Session)
			}
			out = append(out, x)
		}
	}
	return out
}

// choiceStep is a message, or a step about a choice, for a page. Each has the choice as it is
// now, so a page needs no other step to show how it is.
func (s *Server) choiceStep(me wire.Session, ev wire.Event) []wire.Event {
	id := ""
	if ev.Kind == wire.LeftChoice {
		if ev.Choice == nil {
			return nil
		}
		id, ev.Choice = ev.Choice.ID, nil
	} else {
		if ev.Text = s.wordsFor(me, ev); ev.Answers == nil {
			return visible([]wire.Event{ev})
		}
		id, ev.Answers = ev.Answers.ID, &wire.AnswerTo{ID: ev.Answers.ID}
	}
	if c := s.store.Choice(me.ID, id).Choice; c.ID != "" {
		c = s.choiceFor(me, c)
		if ev.Choice = &c; ev.Kind == wire.User && c.Session != "" && s.titleOf(c.Session) != "" {
			ev.Threads = []string{c.Session}
		}
	}
	return []wire.Event{ev}
}

// openedBy gives the choice that waits again since this step, as it is now: a person took their
// answer back, or stopped it before a model got it.
func (s *Server) openedBy(me wire.Session, step int64) *wire.Choice {
	for _, c := range s.store.Choices(me.ID) {
		if slices.Contains(c.Anew, step) {
			x := s.choiceFor(me, c.Choice)
			return &x
		}
	}
	return nil
}

// choicesLeft is for a session that is deleted next: only now it is known that it was on an
// outside model, so that what was decided about it can still be told.
func (s *Server) choicesLeft(x wire.Session) {
	if x.Own {
		return
	}
	for _, me := range s.store.List() {
		if me.Role != wire.Coordinator {
			continue
		}
		var evs []wire.Event
		for _, c := range s.store.Choices(me.ID) {
			if c.Session == x.ID && !c.Left {
				evs = append(evs, wire.Event{Kind: wire.LeftChoice, Choice: &wire.Choice{ID: c.ID, Left: true}})
			}
		}
		if len(evs) == 0 {
			continue
		}
		evs, err := s.store.Append(me.ID, evs...)
		if err != nil {
			log.Printf("storage: %v", err)
			continue
		}
		s.pushEvents(me.ID, evs)
	}
}

// choicesGone closes the open choices about a session that is deleted, if nobody may see any
// more what they were about.
func (s *Server) choicesGone() {
	for _, me := range s.store.List() {
		if me.Role != wire.Coordinator {
			continue
		}
		for _, c := range s.store.Choices(me.ID) {
			if c.How != "" || c.Session == "" || c.Left {
				continue
			}
			if _, err := s.store.Session(c.Session); !errors.Is(err, store.ErrUnknown) {
				continue
			}
			evs, err := s.store.EndChoice(me.ID, wire.Choice{ID: c.ID, How: wire.ChoiceGone})
			if err != nil {
				log.Printf("a choice about a deleted session: %v", err)
				continue
			}
			s.pushEvents(me.ID, evs)
		}
	}
}
