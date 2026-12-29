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

// played is one made-up order of what can happen to a thread, and what a person would expect of it.
type played struct {
	*tide
	rnd              *rand.Rand
	boss, other, kid string
	n                int // for words that nothing else has
	seen             int64
	turns            []*playedTurn
	bySeq            map[int64][]*playedTurn // with which message which turn began or went on, and those that it finishes too
	now, last, cut   *playedTurn
	parked           bool          // an update stopped a turn, and that goes on after it
	limited          []*playedTurn // they ended on a usage limit, and nobody finished them yet
	steps            []string
	said             []playedText
	behind           []*playedTurn // they began something that goes on in the background
	owed             []*playedTurn // they were cut off for an update, or had something behind, and the agent did not hear of that yet
	noted            []*playedTurn // the same, for a note that comes by itself
	hears            bool          // the turn of now began with that
}

type playedTurn struct {
	kind   string // work, reply, typed, other or note
	words  string
	with   bool // a later one finished it too
	capped bool // it ended on a usage limit once
	begun  bool
	goes   []*playedTurn // of a note: the turns that it can go on with; of another: those that it finishes too
}

// aside says whose work this goes on with, if that is not for the coordinator: typed or other.
func (t *playedTurn) aside() string {
	if t.kind == "typed" || t.kind == "other" {
		return t.kind
	}
	for _, of := range t.goes {
		if kind := of.aside(); kind != "" {
			return kind
		}
	}
	return ""
}

// leftOut says that nothing of this may be told. A turn that the coordinator or a reply began is told,
// also if it finishes one that is not for the coordinator.
func (t *playedTurn) leftOut() string {
	if t.kind == "work" || t.kind == "reply" {
		return ""
	}
	return t.aside()
}

type playedText struct {
	of     *playedTurn
	word   string
	report int  // how many the coordinator had when it was said, so it belongs in the next one
	alone  bool // the agent said it by itself
}

const cutShort = "the computer stopped"

func newPlayed(t *testing.T, seed uint64) *played {
	p, boss, kid := newSupervised(t, wire.Coordinator)
	x := &played{tide: p, rnd: rand.New(rand.NewPCG(seed, 425)), boss: boss, kid: kid, bySeq: map[int64][]*playedTurn{}}
	x.other = p.gives("", wire.Coordinator, "d")
	x.now = &playedTurn{kind: "work"}
	x.last, x.turns = x.now, []*playedTurn{x.now}
	x.said = []playedText{{of: x.now, word: "said before it"}}
	x.look()
	return x
}

func (p *played) word(what string) string { p.n++; return fmt.Sprintf("%s-%d.", what, p.n) }

// look takes in the messages that came since: who sent them, and which turn goes on with them.
func (p *played) look() {
	p.s.store.Walk(p.kid, func(ev wire.Event) {
		if ev.Seq <= p.seen {
			return
		}
		p.seen = ev.Seq
		if ev.Kind != wire.User || ev.Seq == 1 {
			return
		}
		switch {
		case ev.Cut == wire.CutLimit && len(p.limited) > 0:
			n := len(p.limited) - 1
			p.bySeq[ev.Seq] = append([]*playedTurn{p.limited[n]}, p.limited[:n]...)
		case ev.Cut != "" && p.cut != nil && (ev.Cut != wire.CutUpdate || p.parked): // else it is a note
			p.bySeq[ev.Seq] = append([]*playedTurn{p.cut}, p.limited...)
		default:
			t := &playedTurn{kind: "work", words: ev.Text}
			if ev.Cut != "" {
				t.kind, t.goes = "note", append(slices.Concat(p.owed, p.noted, p.behind), p.last)
				p.owed, p.noted, p.behind = nil, nil, nil
			} else if ev.Reply() {
				t.kind = "reply"
			} else if ev.From == "" {
				t.kind = "typed"
			} else if ev.From == p.other {
				t.kind = "other"
			}
			p.turns, p.bySeq[ev.Seq] = append(p.turns, t), []*playedTurn{t}
		}
		if ev.Cut != "" {
			p.cut = nil
		}
	})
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

func (p *played) speak(alone bool) {
	if p.hears {
		p.owed = nil
	}
	w := playedText{p.now, p.word("SAID"), len(p.reports(p.boss, p.kid)), alone}
	if alone {
		w.of = p.last
	}
	p.said = append(p.said, w)
	p.happen(p.kid, wire.Event{Kind: wire.Text, Text: w.word})
}

func (p *played) take() bool {
	i := slices.IndexFunc(p.s.store.Pending(p.kid), func(ev wire.Event) bool { return ev.Kind == wire.User })
	if p.now != nil || i < 0 {
		return false
	}
	ev := p.s.store.Pending(p.kid)[i]
	p.now = p.bySeq[ev.Seq][0]
	if p.now.kind == "note" && !p.now.begun { // or it goes on with what came just before it
		p.now.goes = append(p.now.goes, p.last)
	}
	p.now.begun, p.last, p.hears = true, p.now, ev.Cut != ""
	on := p.bySeq[ev.Seq][1:]
	for _, t := range on {
		t.with = true
		p.now.goes = append(p.now.goes, t)
	}
	if ev.Cut == "" && p.cut != nil && p.cut.capped { // that goes on after this one
		p.limited, p.cut = append(p.limited, p.cut), nil
	}
	if len(on) > 0 || ev.Cut != "" || p.cut != nil {
		p.limited, p.cut = nil, nil
	}
	p.happen(p.kid, wire.Event{Kind: wire.Got, ID: store.CommandID(ev), OK: true})
	return true
}

// message is what every message does that is none of Workmate: what waited or was cut off is over.
func (p *played) message(f func() bool) bool {
	x := p.session(p.kid)
	if !f() {
		return false
	}
	if x.Limit != nil {
		p.limited = nil
	}
	if !x.Parked && p.cut != nil {
		p.cut, p.limited = nil, nil
	}
	return true
}

// update stops what is at work, and lets it go on after it. Between the two a person can write.
func (p *played) update(ended, meanwhile bool) {
	what := map[string][]string{}
	if ended {
		what[p.kid] = []string{"npm run dev"}
	}
	p.updating(what)
	if p.now != nil {
		p.owed, p.behind = slices.Concat(p.owed, p.behind, []*playedTurn{p.now}), nil
		p.cut, p.now, p.parked = p.now, nil, true
		p.happen(p.kid, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate})
	}
	if ended && !p.parked { // the note can come later, if there is no room for it now
		p.noted, p.behind = slices.Concat(p.noted, p.behind, []*playedTurn{p.last}), nil
	}
	if meanwhile && p.replies2() {
		p.steps = append(p.steps, "and a reply during it")
	}
	p.updated()
	p.look()
	if p.parked && p.cut != nil { // its account is used up, so it waits for that now
		p.cut.capped = true
		p.limited, p.cut = append(p.limited, p.cut), nil
	}
	p.parked = false
}

func (p *played) replies2() bool {
	return p.message(func() bool {
		code, _ := p.reply(p.boss, p.kid, p.word("REPLY"))
		return code == http.StatusNoContent
	})
}

// step plays one of what can happen now, and reports whether there was anything to it.
func (p *played) step(replies bool) bool {
	what, did := "", false
	switch r := p.rnd.IntN(29); {
	case r < 2:
		what, did = "work", p.message(func() bool { return p.sends(p.boss, p.word("WORK")) })
	case r < 5 && replies:
		what, did = "reply", p.replies2()
	case r < 6:
		what, did = "typed", p.message(func() bool { p.write(p.kid, p.word("TYPED")); return true })
	case r < 7:
		what, did = "other", p.message(func() bool { return p.sends(p.other, p.word("OTHER")) })
	case r < 11:
		what, did = "take", p.take()
	case r < 14 && p.now != nil:
		what, did = "text", true
		p.speak(false)
	case r < 17 && p.now != nil:
		what, did = "done", true
		if p.hears {
			p.owed = nil
		}
		p.now = nil
		p.happen(p.kid, wire.Event{Kind: wire.Done})
	case r < 18 && p.now != nil:
		what, did = "cut", true
		p.cut, p.now, p.behind = p.now, nil, nil // the agent is gone, with all that it began
		p.happen(p.kid, wire.Event{Kind: wire.Stopped, Cut: wire.CutOpen, Text: cutShort})
	case r < 19:
		code, _ := p.do("phone", "POST", "/api/sessions/"+p.kid+"/go-on", nil)
		what, did = "go on", code == http.StatusNoContent
	case r < 21:
		ended, meanwhile := p.rnd.IntN(2) == 0, replies && p.rnd.IntN(3) == 0
		what, did = fmt.Sprintf("update, ended %v", ended), true
		p.update(ended, meanwhile)
	case r < 22 && p.now != nil:
		what, did = "limit", true
		p.now.capped = true
		p.limited, p.now = append(p.limited, p.now), nil
		p.happen(p.kid, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, wire.Event{Kind: wire.Done, Text: hitLimit})
	case r < 23:
		what, did = "later", true
		p.later(twoHours + time.Minute)
	case r < 24:
		what, did = "new start", true
		p.again()
	case r < 26 && p.now != nil:
		what, did = "background", true
		if p.behind = append(p.behind, p.now); p.hears {
			p.owed = nil
		}
		p.happen(p.kid, wire.Event{Kind: wire.Tool, ID: p.word("step"), Tool: "Bash", Text: "serve", Behind: true})
	case r >= 26 && busy(p.session(p.kid)):
		what, did = "all of it ends", true
		p.finish()
	}
	p.look()
	if did {
		p.steps = append(p.steps, fmt.Sprintf("%s %d", what, p.n))
	}
	return did
}

// ends lets everything come to its end.
func (p *played) finish() {
	for range 60 {
		x := p.session(p.kid)
		switch {
		case p.now != nil:
			p.speak(false)
			p.now = nil
			p.happen(p.kid, wire.Event{Kind: wire.Done})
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
		p.look()
	}
	p.t.Fatalf("it does not end: %+v %q", p.session(p.kid), p.steps)
}

// Whatever comes in whatever order: what a turn of the coordinator or of a reply said is told once and
// under the right message, or the report says that it is left out. The words of the user are told once,
// and to nobody else. Without a reply the report is the last text, as it always was.
func TestReportsInManyOrders(t *testing.T) {
	const parts, runs = 8, 6
	for part := range uint64(parts) {
		t.Run(fmt.Sprint(part), func(t *testing.T) {
			t.Parallel()
			count := map[string]int{}
			for seed := part * runs; seed < (part+1)*runs; seed++ {
				p, replies := newPlayed(t, seed), seed%4 != 0
				for n := 0; n < 24; {
					if p.step(replies) {
						n++
					}
				}
				p.finish()
				if p.judge(replies, count); t.Failed() {
					t.Fatalf("seed %d: %s", seed, strings.Join(p.steps, " | "))
				}
			}
			t.Log(count)
		})
	}
}

func (p *played) judge(replies bool, count map[string]int) {
	t, list := p.t, p.reports(p.boss, p.kid)
	count["reports"] += len(list)
	all := strings.Join(list, "\n=====\n")
	bad := func(what string, a ...any) { t.Helper(); t.Errorf(what+"\n%s", append(a, all)...) }
	heads := []string{wroteThere, wentOnWith, "After that it heard something from Workmate, and said:", "After that it went on with other work, and said:"}
	// head gives the last of those before this place, and what is under it.
	head := func(text string, at int) string {
		best := -1
		for _, h := range heads {
			best = max(best, strings.LastIndex(text[:at], h))
		}
		if best < 0 {
			return ""
		}
		return text[best:at]
	}
	inTurns := func(text string) bool { return strings.Contains(text, "Messages of the user in it: ") }

	for _, turn := range p.turns {
		n := strings.Count(all, turn.words)
		switch {
		case turn.words == "":
		case turn.kind == "reply" && n > 1:
			bad("%s is told %d times", turn.words, n)
		case turn.kind == "reply":
			count["replies told"] += n
		case turn.kind == "typed" && n > 0, turn.kind == "other" && n > 0:
			bad("%s is told", turn.words)
		}
	}
	for i, text := range list {
		if !replies && (inTurns(text) || strings.Contains(text, "The user wrote") || strings.Contains(text, "Another session gave work")) {
			bad("report %d speaks of a reply", i+1)
		}
		lasts, kinds := map[*playedTurn]string{}, map[bool]int{}
		for _, s := range p.said {
			// Before the first reply a report has the last text of the work, also if that is told already.
			if at := strings.Index(text, s.word); at >= 0 && s.report != i && (inTurns(text) || s.report > i) {
				bad("%s is in report %d, not in %d", s.word, i+1, s.report+1)
			} else if at >= 0 && inTurns(text) {
				h, first := head(text, at), strings.Contains(text, wroteThere+s.of.words)
				switch kind := s.of.kind; {
				case kind == "reply":
					if first && !strings.HasPrefix(h, wroteThere+s.of.words) || !first && !strings.HasPrefix(h, wentOnWith) {
						bad("%s, an answer to %s, stands under %q", s.word, s.of.words, h)
					}
				case s.of.leftOut() != "":
					bad("%s, said to a %s, goes on with what was %s there", s.word, kind, s.of.leftOut())
				default:
					if strings.HasPrefix(h, wroteThere) || strings.HasPrefix(h, wentOnWith) {
						bad("%s stands under a message of the user: %q", s.word, h)
					}
				}
				count["texts told"]++
			}
			if s.report == i && !s.alone {
				if lasts[s.of] == "" {
					kinds[s.of.kind == "reply"]++
				}
				lasts[s.of] = s.word
			}
		}
		noted := false // what it said to a note of Workmate goes on with the work before it
		for turn := range lasts {
			noted = noted || turn.kind == "note" && turn.leftOut() == ""
		}
		for turn, word := range lasts {
			if strings.Contains(text, word) || turn.leftOut() == "typed" && (!inTurns(text) || strings.Contains(text, "The user wrote in this session")) || turn.leftOut() == "other" && (!inTurns(text) || strings.Contains(text, "Another session gave work")) {
				continue
			}
			if turn.kind == "reply" && !inTurns(text) {
				bad("report %d has nothing of the reply %s", i+1, turn.words)
			}
			if turn.kind == "reply" && !strings.Contains(text, turn.words) && strings.Contains(text, " times more.)") {
				continue // it has the last ones
			}
			// Of many it has the last ones, and what Workmate told goes on with the work. Before the
			// first reply a report has the last text only.
			few := kinds[turn.kind == "reply"] <= maxReplies && turn.kind != "note" && !(turn.kind == "work" && noted)
			if inTurns(text) && (few || !strings.Contains(text, theRest)) {
				bad("report %d does not have %s of %s %s", i+1, word, turn.kind, turn.words)
			}
		}
	}
	theirs := strings.Join(p.reports(p.other, p.kid), "\n")
	count["reports to the other one"] += len(p.reports(p.other, p.kid))
	for _, s := range p.said {
		if s.of.kind == "reply" && strings.Contains(theirs, s.word) {
			t.Errorf("the other one hears %s, an answer to %s: %s", s.word, s.of.words, theirs)
		}
	}
	p.s.store.Walk(p.other, func(ev wire.Event) {
		if strings.Contains(ev.Text, "REPLY-") {
			t.Errorf("the other one has words of the user: %s", ev.Text)
		}
	})
}
