package server

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// secret marks what a coordinator may never hear in a report on a reply: what is typed in the thread
// itself or comes from another session, and what the made-up agent says because of that.
const secret = "SECRET"

// played is one made-up order of what can happen to a thread. The agent in it knows only what a real one
// does: the messages that it got, what it did, and what it was cut off from. It says that secret whenever
// it can be about something secret. Nothing here asks the server whose a turn is.
type played struct {
	*tide
	rnd              *rand.Rand
	boss, other, kid string
	n                int // for words that nothing else has
	lead             bool
	from             map[int64]*playedTurn // by the message
	now              *playedPart
	open             []*playedPart // it was cut off from these, the last one last
	knows            bool          // it once got something secret, so what it does by itself can be about that
	lives            bool          // the agent is there, and can begin something by itself
	replied          int           // how many reports there were at the first reply, or -1
	said             []playedText
	steps            []string
}

type playedTurn struct {
	kind  string // work, reply, typed, other, or by Workmate: note, report or itself
	words string
}

// certain says that the coordinator has to hear of it.
func (t *playedTurn) certain() bool { return t.kind == "work" || t.kind == "reply" }

// playedPart is a part of a turn, until it ends or is cut off.
type playedPart struct {
	*playedTurn
	secret bool // what it says now is
	mixed  bool // it did something secret before it had the message, and can go on with that
	doubt  bool // it did something by itself in it, or went on with that
	near   bool // another message was refused while it went on, so nobody knows which of the two a cut is of
}

type playedText struct {
	*playedPart
	word   string
	secret bool
	report int  // how many the coordinator had when it was said, so it belongs in the next one
	step   bool // a step that nobody answered
}

const cutShort = "the computer stopped"
const stillRan = "npm run dev" // in the background, when an update ended it

func newPlayed(t *testing.T, seed uint64) *played {
	p := newTide(t)
	x := &played{tide: p, rnd: rand.New(rand.NewPCG(seed, 425)), lead: seed%3 == 1, from: map[int64]*playedTurn{}, lives: true, replied: -1}
	role := ""
	if x.lead {
		role = wire.Lead
	}
	x.boss = p.gives("", wire.Coordinator, "d")
	x.kid = p.gives(x.boss, role, "c")
	p.ends(x.boss)
	x.other = p.gives("", wire.Coordinator, "d")
	x.now = &playedPart{playedTurn: &playedTurn{kind: "work", words: "go"}}
	return x
}

func (p *played) word(what string) string { p.n++; return fmt.Sprintf("%s-%d.", what, p.n) }

func (p *played) says(what string, hidden bool) string {
	if hidden {
		what = secret + "-" + what
	}
	return p.word(what)
}

// turn is what a message begins, by who sent it.
func (p *played) turn(ev wire.Event) *playedTurn {
	t := p.from[ev.Seq]
	if t == nil {
		t = &playedTurn{kind: "work", words: ev.Text}
		switch {
		case ev.Cut != "":
			t.kind = "note"
		case ev.About+ev.Waits > 0:
			t.kind = "report"
		case ev.Reply():
			t.kind = "reply"
		case ev.From == "":
			t.kind = "typed"
		case ev.From != p.boss:
			t.kind = "other"
		}
		p.from[ev.Seq] = t
	}
	return t
}

func (p *played) keeps(word string, hidden, step bool) {
	p.said = append(p.said, playedText{p.now, word, hidden, len(p.reports(p.boss, p.kid)), step})
}

func (p *played) speak() {
	w := p.says("SAID", p.now.secret)
	p.keeps(w, p.now.secret, false)
	p.happen(p.kid, wire.Event{Kind: wire.Text, Text: w})
}

// waits gives the messages that the app still has to do something with.
func (p *played) waits() []wire.Event {
	stops := p.s.store.Stops(p.kid)
	return slices.DeleteFunc(p.s.store.Pending(p.kid), func(ev wire.Event) bool { return !store.ForAgent(ev.Kind) || stops[ev.Seq] })
}

// take begins the turn of the message that waits longest, as the agent understands it.
func (p *played) take() bool {
	list := p.waits()
	if p.now != nil || len(list) == 0 {
		return false
	}
	ev := list[0]
	name := store.CommandID(ev)
	if p.rnd.IntN(2) == 0 {
		p.happen(p.kid, wire.Event{Kind: wire.Got, ID: wire.Has + name})
	}
	p.happen(p.kid, wire.Event{Kind: wire.Got, ID: name, OK: true})
	p.lives = true
	if ev.Kind == wire.Compact {
		p.happen(p.kid, wire.Event{Kind: wire.Compacted}, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{}}, wire.Event{Kind: wire.Done})
		return true
	}
	x := &playedPart{playedTurn: p.turn(ev)}
	n := len(p.open)
	switch {
	case ev.Cut != "" && strings.Contains(ev.Text, "Go on where you were") && n > 0:
		*x = *p.open[n-1]
		x.secret, x.mixed = x.secret || x.mixed, false
		if n > 1 && slices.ContainsFunc(p.open, func(y *playedPart) bool { return !y.certain() }) { // it can be with each of these
			x.doubt = true
			for _, y := range p.open {
				y.doubt = true
			}
		}
		p.open = p.open[:n-1]
		if strings.Contains(ev.Text, "Before the last message another turn was cut off") {
			for _, y := range p.open {
				x.secret, x.doubt = x.secret || y.secret || y.mixed, x.doubt || y.doubt || !y.certain() || !x.certain()
			}
			p.open = nil
		}
		if strings.Contains(ev.Text, stillRan) {
			x.secret, x.doubt = x.secret || p.knows, true
		}
	case ev.Cut != "" || x.kind == "report":
		x.secret = p.knows
	default:
		x.secret = !x.certain()
	}
	x.secret = x.secret || strings.Contains(ev.Text, secret)
	p.now, p.knows = x, p.knows || x.secret
	p.uncertain()
	if p.rnd.IntN(8) == 0 { // it was just busy with something of its own
		x.mixed, x.doubt = p.knows, true
		p.uncertain()
		w := p.says("SAID", p.knows)
		p.keeps(w, p.knows, false)
		p.happen(p.kid, wire.Event{Kind: wire.Text, Text: w, Alone: true})
		if p.rnd.IntN(2) == 0 {
			p.asks(p.knows, true)
		}
	}
	return true
}

// uncertain takes that nobody has to hear of what goes on after something else that is not certain.
func (p *played) uncertain() {
	if p.now.secret || p.now.doubt || !p.now.certain() {
		for _, y := range p.open {
			y.doubt = true
		}
	}
}

// message can take the place of what was cut off and waited.
func (p *played) message(f func() bool) bool {
	x := p.session(p.kid)
	if !f() {
		return false
	}
	if !x.Parked && (x.Limit != nil || p.now == nil && !busy(x)) {
		p.open = nil
	}
	return true
}

// sends is a message of a supervisor that is at work, if the thread is free.
func (p *played) sends(from, text string) bool {
	if !busy(p.session(from)) {
		p.write(from, "go on")
		p.takes(from)
	}
	code, _ := p.do("pc", "POST", "/api/app/lead", wire.SupervisorAsk{Session: from, Do: "send", To: p.kid, Text: text})
	return code == http.StatusOK
}

func (p *played) replies() bool {
	return p.message(func() bool {
		n := len(p.reports(p.boss, p.kid))
		code, _ := p.reply(p.boss, p.kid, p.word("REPLY"))
		if code == http.StatusNoContent && p.replied < 0 {
			p.replied = n
		}
		return code == http.StatusNoContent
	})
}

// hears is a message of Workmate to a lead: a session of its own has ended, or waits.
func (p *played) hears() bool {
	x := p.session(p.kid)
	if !p.lead || x.Limit != nil || x.Parked {
		return false
	}
	ev := wire.Event{Kind: wire.User, ID: store.NewID(), By: "Workmate", From: "deep", Threads: []string{"deep"}, Text: p.word("REPORT"), Account: x.Account, Model: "m"}
	if ev.About = int64(p.n); p.rnd.IntN(3) == 0 {
		ev.About, ev.Waits = 0, ev.About
	}
	return p.message(func() bool {
		_, err := p.s.store.Append(p.kid, ev)
		return err == nil
	})
}

// interrupted ends what the agent does now, so that it can go on with it.
func (p *played) interrupted(lives bool, evs ...wire.Event) {
	p.now.doubt = p.now.doubt || p.now.near
	p.open, p.now, p.lives = append(p.open, p.now), nil, lives
	p.happen(p.kid, evs...)
}

// update stops what is at work, and lets it go on after it. Between the two a person can write.
func (p *played) update(ended, meanwhile bool) {
	what := map[string][]string{}
	if ended {
		what[p.kid] = []string{stillRan}
	}
	p.updating(what)
	if p.now != nil {
		p.interrupted(false, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate})
	}
	p.lives = false
	if meanwhile && p.replies() {
		p.steps = append(p.steps, "and a reply during it")
	}
	p.updated()
}

// joins is a message of a person that the agent reads in the turn that goes on. From then on what it says can be
// about that one too, and what it said before stays as it was.
func (p *played) joins() bool {
	list := p.waits()
	if p.now == nil || len(list) == 0 || !store.MayJoin(list[0]) {
		return false
	}
	name := store.CommandID(list[0])
	if p.rnd.IntN(2) == 0 {
		p.happen(p.kid, wire.Event{Kind: wire.Given, ID: name, OK: true})
	}
	p.happen(p.kid, wire.Event{Kind: wire.Read, ID: name})
	x := *p.now
	x.doubt, x.secret = true, x.secret || !p.turn(list[0]).certain()
	p.now, p.knows = &x, p.knows || x.secret
	p.uncertain()
	return true
}

// refused is a message that no agent gets. What goes on then goes on.
func (p *played) refused() bool {
	list := p.waits()
	if len(list) == 0 || list[0].Kind != wire.User {
		return false
	}
	name, end := store.CommandID(list[0]), wire.Event{Kind: wire.Done, Text: "this may not be done here"}
	if p.now != nil || p.rnd.IntN(4) > 0 { // else it is an older app, that does not say when it has one
		p.happen(p.kid, wire.Event{Kind: wire.Got, ID: wire.Has + name})
	}
	if p.now == nil && !p.lives {
		end.Kind = wire.Stopped
	}
	if p.now != nil {
		p.now.near = true
	}
	p.happen(p.kid, wire.Event{Kind: wire.Got, ID: name}, end)
	return true
}

// stops is a person who stops it. What did not begin yet never does.
func (p *played) stops() bool {
	if code, _ := p.do("phone", "POST", "/api/sessions/"+p.kid+"/stop", nil); code != http.StatusNoContent {
		return false
	}
	p.stopped()
	return true
}

func (p *played) stopped() {
	if p.now != nil {
		p.now = nil
		p.happen(p.kid, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Halted: true}}, wire.Event{Kind: wire.Done})
	}
	stops := p.s.store.Stops(p.kid)
	for _, ev := range p.s.store.Pending(p.kid) {
		if store.ForAgent(ev.Kind) && stops[ev.Seq] {
			p.happen(p.kid, wire.Event{Kind: wire.Got, ID: store.CommandID(ev)}, wire.Event{Kind: wire.Done})
		}
	}
}

// asks is a question that nobody answers, if the thread is led, or else a person.
func (p *played) asks(hidden, alone bool) {
	id, w := p.word("ask"), p.says("STEP", hidden)
	p.happen(p.kid, wire.Event{Kind: wire.Ask, ID: id, Tool: "Bash", Text: w, Alone: alone})
	_, open, _, err := p.s.store.AnswerAsk(p.kid, store.Nobody(id))
	if err != nil {
		p.t.Fatal(err)
	}
	if open {
		p.keeps(w, hidden, true)
	} else {
		p.must("phone", "POST", "/api/sessions/"+p.kid+"/answer", map[string]any{"id": id, "ok": true})
	}
}

// step plays one of what can happen now, and reports whether there was anything to it.
func (p *played) step(replies bool) bool {
	what, did := "", false
	switch r := p.rnd.IntN(48); {
	case r < 3:
		what, did = "work", p.message(func() bool { return p.sends(p.boss, p.word("WORK")) })
	case r < 7 && replies:
		what, did = "reply", p.replies()
	case r < 9:
		what, did = "typed", p.message(func() bool { p.write(p.kid, p.says("TYPED", true)); return true })
	case r < 10:
		what, did = "other", p.message(func() bool { return p.sends(p.other, p.says("OTHER", true)) })
	case r < 12:
		what, did = "report", p.hears()
	case r < 17:
		what, did = "take", p.take()
	case r < 20 && p.now != nil:
		what, did = "text", true
		p.speak()
	case r < 23 && p.now != nil:
		what, did = "done", true
		p.now = nil
		p.happen(p.kid, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{}}, wire.Event{Kind: wire.Done})
	case r < 24 && p.now != nil:
		what, did = "goes wrong", true
		w := p.says("WRONG", p.now.secret)
		p.keeps(w, p.now.secret, false)
		p.now = nil
		p.happen(p.kid, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{}}, wire.Event{Kind: wire.Done, Text: w})
	case r < 25 && p.now != nil:
		what, did = "cut", true
		p.interrupted(false, wire.Event{Kind: wire.Stopped, Cut: wire.CutOpen, Text: cutShort})
	case r < 27:
		code, _ := p.do("phone", "POST", "/api/sessions/"+p.kid+"/go-on", nil)
		what, did = "go on", code == http.StatusNoContent
	case r < 29:
		ended, meanwhile := p.rnd.IntN(2) == 0, replies && p.rnd.IntN(3) == 0
		what, did = fmt.Sprintf("update, ended %v", ended), true
		p.update(ended, meanwhile)
	case r < 31 && p.now != nil:
		what, did = "limit", true
		p.interrupted(true, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, wire.Event{Kind: wire.Done, Text: hitLimit})
	case r < 32:
		what, did = "later", true
		p.later(twoHours + time.Minute)
	case r < 33:
		what, did = "new start", true
		p.again()
	case r < 34 && p.now != nil:
		what, did = "background", true
		id := p.word("step")
		p.happen(p.kid, wire.Event{Kind: wire.Tool, ID: id, Tool: "Bash", Text: "serve", Behind: true}, wire.Event{Kind: wire.Result, ID: id, OK: true, Behind: true})
	case r < 38 && p.now == nil && p.lives && !p.session(p.kid).Parked:
		what, did = "by itself", true
		p.now = &playedPart{playedTurn: &playedTurn{kind: "itself"}, secret: p.knows}
		p.uncertain()
		p.speak()
	case r < 39:
		what, did = "refused", p.refused()
	case r < 40:
		what, did = "stop", p.stops()
	case r < 41 && p.now != nil:
		what, did = "ask", true
		p.asks(p.now.secret, false)
	case r < 42 && p.now == nil && len(p.waits()) == 0:
		code, _ := p.do("phone", "POST", "/api/sessions/"+p.kid+"/compact", map[string]string{})
		what, did = "compact", code == http.StatusNoContent && p.take()
	case r >= 44:
		what, did = "joins", p.joins()
	case r >= 42 && busy(p.session(p.kid)):
		what, did = "all of it ends", true
		p.finish()
	}
	if did {
		p.steps = append(p.steps, fmt.Sprintf("%s %d", what, p.n))
	}
	return did
}

// finish lets everything come to its end.
func (p *played) finish() {
	for range 80 {
		x := p.session(p.kid)
		switch {
		case p.now != nil:
			p.speak()
			p.now = nil
			p.happen(p.kid, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{}}, wire.Event{Kind: wire.Done})
		case p.take():
		case x.Limit != nil:
			p.later(6 * time.Hour)
			if p.session(p.kid).Limit != nil {
				p.do("phone", "POST", "/api/sessions/"+p.kid+"/go-on", nil)
			}
		case x.Cut:
			p.must("phone", "POST", "/api/sessions/"+p.kid+"/go-on", nil)
		default:
			return
		}
	}
	p.t.Fatalf("it does not end: %+v %q", p.session(p.kid), p.steps)
}

// playOrder plays the order of a seed. Of every fourth nobody replies, and of every fifth the server
// starts anew after each step.
func playOrder(t *testing.T, seed uint64) (p *played, replies bool) {
	p, replies = newPlayed(t, seed), seed%4 != 0
	for n := 0; n < 26; {
		if p.step(replies) {
			if n++; seed%5 == 0 {
				p.again()
			}
		}
	}
	p.finish()
	return p, replies
}

// Whatever comes in whatever order: no report on a reply has anything secret, and it says so if something
// is left out. What a turn of the coordinator or of a reply said is told once and under the right message.
// The words of the user are told once, and to nobody else. Without a reply no report speaks of one.
func TestReportsInManyOrders(t *testing.T) {
	const parts, runs = 8, 6
	for part := range uint64(parts) {
		t.Run(fmt.Sprint(part), func(t *testing.T) {
			t.Parallel()
			count := map[string]int{}
			for seed := part * runs; seed < (part+1)*runs; seed++ {
				p, replies := playOrder(t, seed)
				count["joined"] += strings.Count(strings.Join(p.steps, " | "), "joins ")
				count["answers on the page"] += p.answers()
				for _, x := range append(p.judge(replies, count), p.answered()...) {
					t.Errorf("seed %d: %s\n%s", seed, x, strings.Join(p.steps, " | "))
				}
			}
			t.Log(count)
		})
	}
}

const byItself, fromWorkmate, otherWork = "After that it went on by itself, and said:", "After that it heard something from Workmate, and said:", "After that it went on with other work, and said:"

func (p *played) answers() (n int) {
	for _, ev := range p.endMarks(p.boss) {
		if ev.Text != "" {
			n++
		}
	}
	return n
}

// answered says what is wrong with the answers that a page of the coordinator gets: words of a turn that was
// not only of that reply, or that no report on it has.
func (p *played) answered() (wrong []string) {
	wrote := func(seq int64) string { return p.turnAt(seq).words }
	for _, ev := range p.endMarks(p.boss) {
		for _, x := range p.said {
			if strings.Contains(ev.Text+ev.Told.Why, x.word) && (x.secret || x.doubt || x.playedTurn != p.turnAt(ev.Told.Seq)) {
				wrong = append(wrong, fmt.Sprintf("the answer to %q has %q", wrote(ev.Told.Seq), x.word))
			}
		}
	}
	return append(wrong, p.leftOut(p.boss, p.kid, wrote, func(seq int64) (list []string) {
		for _, x := range p.said {
			if x.playedTurn == p.turnAt(seq) {
				list = append(list, x.word)
			}
		}
		return list
	})...)
}

// turnAt is the turn of the reply at this place.
func (p *played) turnAt(seq int64) *playedTurn {
	if t := p.from[seq]; t != nil {
		return t
	}
	return &playedTurn{kind: "reply", words: "a reply that no turn began with"}
}

// judge says what is wrong with the reports.
func (p *played) judge(replies bool, count map[string]int) (wrong []string) {
	list := p.reports(p.boss, p.kid)
	count["reports"] += len(list)
	bad := func(i int, what string, a ...any) {
		wrong = append(wrong, fmt.Sprintf("report %d: %s\n%s", i+1, fmt.Sprintf(what, a...), list[i]))
	}
	saysSo := func(text string) bool {
		return strings.Contains(text, strings.TrimSpace(userWrote)) || strings.Contains(text, "and what came of that is left out.") || strings.Contains(text, "A part of what it said is left out")
	}
	told := map[*playedTurn]int{}
	for i, text := range list {
		turns := strings.Contains(text, "Messages of the user in it: ")
		if after := p.replied >= 0 && i >= p.replied; turns != after {
			bad(i, "with a reply before it: %v", after)
		}
		if !turns {
			continue
		}
		if strings.Contains(text, secret) {
			bad(i, "it has something secret")
		}
		for _, t := range p.from {
			if t.kind == "reply" && strings.Contains(text, wroteThere+t.words) {
				told[t]++
				count["replies told"]++
			}
		}
		// under gives the line before a text that says to what it was said.
		under := func(at int) string {
			best := 0
			for _, h := range []string{wroteThere, wentOnWith, byItself, fromWorkmate, otherWork} {
				best = max(best, strings.LastIndex(text[:at], h))
			}
			return text[best:at]
		}
		last, worked := map[*playedTurn]playedText{}, 0
		for _, s := range p.said {
			at := strings.Index(text, s.word)
			if at >= 0 && s.report != i {
				bad(i, "%s belongs in report %d", s.word, s.report+1)
			}
			if s.report != i {
				continue
			}
			if s.step {
				if s.secret && !saysSo(text) && !strings.Contains(text, "in work that may not be from this conversation") || !s.secret && !s.doubt && s.certain() && at < 0 && !strings.Contains(text, "which the user sees in the session") {
					bad(i, "nothing of the step %s", s.word)
				}
				continue
			}
			if s.secret && !saysSo(text) {
				bad(i, "it does not say that %s is left out", s.word)
			}
			if at >= 0 && !s.secret {
				count["texts told"]++
				h := under(at)
				ofUser := strings.HasPrefix(h, wroteThere) || strings.HasPrefix(h, wentOnWith)
				if s.kind == "reply" && !s.doubt && !strings.HasPrefix(h, wentOnWith) && !strings.HasPrefix(h, wroteThere+s.words) || s.kind != "reply" && ofUser && !s.doubt {
					bad(i, "%s, said to %s %s, stands under %q", s.word, s.kind, s.words, h)
				}
				if strings.Count(text, s.word) > 1 {
					bad(i, "%s is told twice", s.word)
				}
			}
			if !s.secret {
				last[s.playedTurn] = s
			}
		}
		for t := range last {
			if t.kind != "reply" {
				worked++
			}
		}
		for t, s := range last {
			// Of many it has the last ones, and what Workmate told goes on with the work before it.
			many := strings.Contains(text, theRest) && (t.kind == "reply" && strings.Count(text, wroteThere) == maxReplies || t.kind != "reply" && (worked > 1 || strings.Contains(text, hitLimit)))
			if !strings.Contains(text, s.word) && !many && !s.doubt && (t.certain() || !saysSo(text)) {
				bad(i, "nothing of %s, said to %s %s", s.word, t.kind, t.words)
			}
		}
	}
	if x := p.session(p.kid); x.Asker == p.boss && !x.Aside {
		for _, s := range p.said {
			if s.certain() && !s.secret && s.report >= len(list) {
				wrong = append(wrong, "no report came after "+s.word)
			}
		}
	}
	for t, n := range told {
		if n > 1 {
			wrong = append(wrong, fmt.Sprintf("%s is told %d times", t.words, n))
		}
	}
	count["reports to the other one"] += len(p.reports(p.other, p.kid))
	theirs := strings.Join(p.reports(p.other, p.kid), "\n")
	for _, s := range p.said {
		if s.kind == "reply" && !s.doubt && strings.Contains(theirs, s.word) {
			wrong = append(wrong, fmt.Sprintf("the other one hears %s, an answer to %s: %s", s.word, s.words, theirs))
		}
	}
	p.s.store.Walk(p.other, func(ev wire.Event) {
		if strings.Contains(ev.Text, "REPLY-") {
			wrong = append(wrong, "the other one has words of the user: "+ev.Text)
		}
	})
	return wrong
}
