package server

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// mustSee stands in each text of the coordinator in a turn that a person has to see, and in each text
// of a person. The test puts it there by what it played itself, and never asks the server.
const mustSee = "MUSTSEE"

// calmPlay is one made-up order of what can happen to a coordinator and its threads.
type calmPlay struct {
	*calm
	rnd   *rand.Rand
	kids  []*playedKid
	from  map[string]bool // by the ID of a message: whoever reads what it brings has to see it
	of    map[string]*playedKid
	now   *bossTurn
	cut   bool // the last turn was cut off, and can go on
	more  bool // replies come while a thread works too; the older seeds do not have that
	bad   bool // the last turn that shows did not end well
	other twin
	n     int
	steps []string
}

type playedKid struct {
	id     string
	works  bool
	bad    bool // the next report has something that a person has to see
	always bool // each report has: it is a lead
}

type bossTurn struct {
	must, proposed bool
	itself         bool
	from           string
}

func newCalmPlay(t *testing.T, seed uint64) *calmPlay {
	p := &calmPlay{calm: newCalm(t), rnd: rand.New(rand.NewPCG(seed, 340)), from: map[string]bool{}, of: map[string]*playedKid{}}
	p.more = seed >= 2000
	p.kids = []*playedKid{{id: p.kid, works: true}}
	for range 2 {
		role := []string{"", "", "", wire.Lead}[p.rnd.IntN(4)]
		p.kids = append(p.kids, &playedKid{id: p.begin(p.boss, role, "/w", "c"), works: true, always: role != ""})
	}
	return p
}

func (p *calmPlay) word(must bool) string {
	p.n++
	if must {
		return fmt.Sprintf("%s-%d.", mustSee, p.n)
	}
	return fmt.Sprintf("CALM-%d.", p.n)
}

// learns looks which messages came, and keeps for each whether what it brings has to be seen.
func (p *calmPlay) learns(kid *playedKid) {
	for _, ev := range p.s.store.Pending(p.boss) {
		if _, known := p.from[ev.ID]; known || ev.Kind != wire.User {
			continue
		}
		must := true // of a person, or about something else
		if kid != nil && ev.From == kid.id {
			must = kid.bad || kid.always
			kid.bad = false
			p.of[ev.ID] = kid
		}
		p.from[ev.ID] = must
	}
}

// ended lets a thread come to its end.
func (p *calmPlay) ended(k *playedKid, evs ...wire.Event) {
	p.happen(k.id, evs...)
	if len(p.s.store.Pending(k.id)) > 0 { // a reply waited for that
		p.takes(k.id)
		return
	}
	k.works = false
	p.learns(k)
}

func (p *calmPlay) kidStep(k *playedKid) (what string, did bool) {
	turned := wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}
	if !k.works {
		if p.now == nil || p.now.itself {
			return "", false
		}
		if p.rnd.IntN(5) == 0 { // a person replies, from the conversation of the coordinator
			if code, _ := p.reply(p.boss, k.id, "make it red"); code != http.StatusNoContent {
				return "", false
			}
			p.takes(k.id)
			k.works = true
			return "reply", true
		}
		code, _ := p.do("pc", "POST", "/api/app/lead", wire.SupervisorAsk{Session: p.boss, Do: "send", To: k.id, Text: "go on"})
		if code != http.StatusOK {
			return "", false
		}
		p.takes(k.id)
		k.works = true
		return "work", true
	}
	kinds := 20
	if p.more {
		kinds = 23
	}
	switch r := p.rnd.IntN(kinds); {
	case r >= 20:
		if code, _ := p.reply(p.boss, k.id, "and the door?"); code != http.StatusNoContent {
			return "", false
		}
		return "reply while it works", true
	case r < 9:
		p.ended(k, well("I did it.")...)
		return "a good report", true
	case r < 10:
		k.bad = true
		p.ended(k, well("Shall I do it?")...)
		return "it asks", true
	case r < 11:
		k.bad = true
		p.ended(k, turned, wire.Event{Kind: wire.Done, Text: "it broke"})
		return "it broke", true
	case r < 12:
		k.bad = true
		p.ended(k, wire.Event{Kind: wire.Stopped, Text: "gone"})
		return "it went away", true
	case r < 13:
		k.bad = true
		p.happen(k.id, wire.Event{Kind: wire.Text, Text: "Is it red?"})
		return "it asks halfway", true
	case r < 14:
		k.bad = true
		id := p.word(false)
		p.happen(k.id, wire.Event{Kind: wire.Ask, ID: id, Tool: "Bash", Text: "rm"})
		p.must("phone", "POST", "/api/sessions/"+k.id+"/answer", map[string]any{"id": id, "ok": false})
		p.happen(k.id, wire.Event{Kind: wire.Answer, ID: id, By: "phone"})
		return "refused", true
	case r < 15:
		k.bad = true
		ask := p.asks(k.id, "rm x"+p.word(false))
		p.later(tenMinutes)
		return "left out", p.s.store.WasLeft(k.id, ask)
	case r < 16:
		id := p.word(false)
		p.happen(k.id, wire.Event{Kind: wire.Ask, ID: id, Tool: "Bash", Text: "ls"})
		p.must("phone", "POST", "/api/sessions/"+k.id+"/answer", map[string]any{"id": id, "ok": true})
		return "approved", true
	case r < 17:
		k.bad = true
		p.happen(k.id, wire.Event{Kind: wire.PRs, PRs: []wire.PR{{Repo: "me/shop", Number: 4, State: wire.Review, Commit: p.word(false), Checks: wire.ChecksFailed}}})
		if p.rnd.IntN(2) == 0 { // and then it is not in the list any more
			p.happen(k.id, wire.Event{Kind: wire.PRs})
		}
		p.ended(k, well("I did it.")...)
		p.happen(k.id, wire.Event{Kind: wire.PRs, PRs: []wire.PR{{Repo: "me/shop", Number: 4, State: wire.Review, Commit: "ok", Checks: wire.ChecksPassed}}})
		p.learns(nil)
		return "its checks failed", true
	case r < 18:
		if code, _ := p.do("phone", "POST", "/api/sessions/"+k.id+"/stop", nil); code != http.StatusNoContent {
			return "", false
		}
		k.bad = true
		p.ended(k, turned, wire.Event{Kind: wire.Done})
		return "a person stops it", true
	case r < 19 && !k.always:
		if code, _ := p.do("phone", "POST", "/api/sessions/"+k.id+"/messages", map[string]string{"text": "by me"}); code != http.StatusNoContent {
			return "", false
		}
		k.bad = true // nobody hears of it before the coordinator gives it work again
		p.happen(k.id, well("I did it.")...)
		p.takes(k.id)
		p.ended(k, well("I did that too.")...)
		return "a person writes in it", true
	}
	return "", false
}

// twin is the conversation of the coordinator as it would be without its hidden turns: a store of its own
// gets all other steps, and says how the row would be.
type twin struct {
	last int64 // up to which step
	row  wire.Session
	was  []int64 // of each step in it, which one that was
}

// without plays the order again without the hidden turns and the messages that began them, and gives what
// the coordinator would need then. Its threads are as they are, and the rule for a need is the one of the server.
func (p *calmPlay) without() string {
	p.t.Helper()
	evs := p.steps0()
	if !slices.ContainsFunc(evs, func(ev wire.Event) bool { return ev.Kind == wire.Quiet }) {
		return p.needsNow() // it is the same conversation
	}
	if p.other.last != int64(len(evs)) {
		out, began := map[int64]bool{}, map[string]bool{}
		for _, ev := range evs {
			if ev.Kind != wire.Quiet {
				continue
			}
			out[ev.Seq], began[evs[ev.Quiet.First-1].ID] = true, true
			for _, x := range evs[ev.Quiet.First-1 : ev.Quiet.Last] {
				out[x.Seq] = x.Kind != wire.User && !strings.HasPrefix(x.ID, wire.Has) // of a message that came in the middle, and waited
			}
		}
		p.other = twin{last: int64(len(evs))}
		var keep []wire.Event
		for _, ev := range evs {
			if !out[ev.Seq] && !(ev.Kind == wire.User && began[store.CommandID(ev)]) {
				p.other.was, keep = append(p.other.was, ev.Seq), append(keep, ev)
			}
		}
		st, err := store.Open(p.t.TempDir())
		if err != nil {
			p.t.Fatal(err)
		}
		id, first, err := st.Create(p.session(p.boss), keep[1].Text, keep[1].By)
		if err != nil || len(first) != 2 {
			p.t.Fatal(first, err)
		}
		// The same message, so that the step with which it began is about it.
		for i := range keep {
			if keep[i].Kind == wire.Got {
				keep[i].ID = strings.ReplaceAll(keep[i].ID, keep[1].ID, first[1].ID)
			}
		}
		if got, err := st.Append(id, keep[2:]...); err != nil || len(got) != len(keep)-2 {
			p.t.Fatalf("%d of %d steps: %v", len(got), len(keep)-2, err)
		}
		if p.other.row, err = st.Session(id); err != nil {
			p.t.Fatal(err)
		}
	}
	x := p.other.row
	if x.ID, x.Computer = p.boss, p.pc; busy(x) {
		p.t.Errorf("without its hidden turns it is at work: %q", p.steps)
	}
	works := p.s.landsOut(x) || slices.ContainsFunc(p.s.store.List(), func(y wire.Session) bool { return y.Asker == p.boss && p.s.comes(y) })
	list := []wire.Session{x}
	p.s.withNeeds(list, map[string]bool{x.ID: works})
	n := list[0].Need
	if n == nil {
		return ""
	}
	// An answer to the user that came before the end of a hidden turn is new since the last one that shows.
	at, answer := p.other.was[n.Seq-1], int64(0)
	for _, ev := range evs {
		switch m := ev.Told; {
		case ev.Kind == wire.Told && (m.How == wire.ReplyDone || m.How == wire.ReplyFailed):
			answer = ev.Seq
		case ev.Kind == wire.Quiet && n.Kind == wire.NeedReady && n.Seq == x.Ended:
			at = max(at, answer)
		}
	}
	return fmt.Sprintf("%s %d", n.Kind, at)
}

// rests holds what the coordinator needs at rest to what it would need if its hidden turns had never been
// there. A page makes a sound once for each step at which it is ready, so the sound is the same too.
func (p *calmPlay) rests() {
	p.t.Helper()
	if busy(p.session(p.boss)) {
		return
	}
	if now, want := p.needsNow(), p.without(); now != want {
		p.t.Errorf("it needs %q, and without its hidden turns %q: %q", now, want, p.steps)
	}
}

// over takes that a turn ended.
func (p *calmPlay) over(must bool) {
	p.t.Helper()
	if must && p.hidden() {
		p.t.Errorf("a turn that has to be seen is hidden: %q", p.steps)
	}
	p.now = nil
}

func (p *calmPlay) step() (did bool) {
	what := ""
	turned := wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}
	switch r := p.rnd.IntN(40); {
	case r < 9:
		k := p.kids[p.rnd.IntN(len(p.kids))]
		what, did = p.kidStep(k)
	case r < 17 && p.now == nil:
		list := slices.DeleteFunc(p.s.store.Pending(p.boss), func(ev wire.Event) bool { return !store.ForAgent(ev.Kind) })
		if len(list) == 0 {
			break
		}
		what, did = "take", true
		p.now = &bossTurn{must: p.from[list[0].ID] || list[0].Cut != "", from: list[0].ID}
		if k := p.of[list[0].ID]; k != nil && p.session(k.id).Own {
			p.now.must = true
		}
		p.happen(p.boss, wire.Event{Kind: wire.Got, ID: store.CommandID(list[0]), OK: true})
		if p.rnd.IntN(3) > 0 { // mostly nothing else happens in it, whatever it is about
			what = "take, and propose"
			p.happen(p.boss, p.uses(own+"read_session", "x")...)
			p.proposes()
			p.happen(p.boss, append([]wire.Event{{Kind: wire.Text, Text: p.word(p.now.must)}}, well("Done.")[1:]...)...)
			p.over(p.now.must)
		}
	case r < 21 && p.now != nil && !p.now.itself:
		what, did = "proposes", true
		p.proposes()
		p.now.proposed = true
	case r < 23 && p.now != nil:
		what, did = "reads", true
		p.happen(p.boss, p.uses([]string{own + "read_session", "Read", own + "keep_state"}[p.rnd.IntN(3)], "x")...)
	case r < 24 && p.now != nil:
		what, did = "does something else", true
		p.now.must = true
		p.happen(p.boss, p.uses([]string{"Bash", own + "start_session", "Edit", "mcp__x__y"}[p.rnd.IntN(4)], "x")...)
	case r < 25 && p.now != nil:
		what, did = "a step fails", true
		p.now.must = true
		list := p.uses("Read", "x")
		list[1].OK = false
		p.happen(p.boss, list...)
	case r < 26 && p.now != nil:
		what, did = "asks", true
		p.now.must = true
		p.happen(p.boss, wire.Event{Kind: wire.Text, Text: p.word(true) + " Shall I?"})
	case r < 27 && p.now != nil && !p.now.itself:
		code, _ := p.do("pc", "POST", "/api/app/lead", wire.SupervisorAsk{Session: p.boss, Do: "choice", Question: p.word(false), Options: []string{"a", "b"}})
		if what, did = "leaves a choice", code == http.StatusOK; did {
			p.now.must = true
		}
	case r < 28 && p.rnd.IntN(2) == 0:
		body := map[string]any{"text": p.word(true)}
		if list := p.s.store.Choices(p.boss); len(list) > 0 && list[len(list)-1].How == "" {
			body = map[string]any{"text": "a", "answers": list[len(list)-1].ID}
		}
		code, _ := p.do("phone", "POST", "/api/sessions/"+p.boss+"/messages", body)
		what, did = "a person writes", code == http.StatusNoContent
		if p.cut = false; did && p.now != nil {
			p.now.must = true // that came in the middle of it
		}
		p.learns(nil)
	case r < 34 && p.now != nil:
		what, did = "ends", true
		p.happen(p.boss, append([]wire.Event{{Kind: wire.Text, Text: p.word(p.now.must || !p.now.proposed)}}, well("Done.")[1:]...)...)
		p.over(p.now.must || !p.now.proposed)
	case r < 35 && p.now != nil:
		what, did = "goes wrong", true
		p.happen(p.boss, wire.Event{Kind: wire.Text, Text: p.word(true)}, turned, wire.Event{Kind: wire.Done, Text: "it broke"})
		p.over(true)
	case r < 36 && p.now != nil && !p.now.itself:
		what, did = "is cut off, and goes on", true
		p.happen(p.boss, wire.Event{Kind: wire.Text, Text: p.word(true)}, wire.Event{Kind: wire.Stopped, Cut: wire.CutOpen, Text: cutShort})
		p.over(true)
		p.do("phone", "POST", "/api/sessions/"+p.boss+"/go-on", nil)
		p.learns(nil)
	case r < 37 && p.now != nil && !p.now.itself:
		if code, _ := p.do("phone", "POST", "/api/sessions/"+p.boss+"/stop", nil); code != http.StatusNoContent {
			break
		}
		what, did = "a person stops it", true
		p.happen(p.boss, wire.Event{Kind: wire.Text, Text: p.word(true)}, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5, Halted: true}}, wire.Event{Kind: wire.Done})
		for _, ev := range p.s.store.Pending(p.boss) { // what did not begin never does
			if store.ForAgent(ev.Kind) && p.s.store.Stops(p.boss)[ev.Seq] {
				p.happen(p.boss, wire.Event{Kind: wire.Got, ID: store.CommandID(ev)}, wire.Event{Kind: wire.Done})
			}
		}
		p.now = nil
	case r < 38 && p.now == nil && len(p.s.store.Pending(p.boss)) == 0:
		what, did = "begins by itself", true
		p.now = &bossTurn{must: true, itself: true}
		p.happen(p.boss, wire.Event{Kind: wire.Text, Text: p.word(true)})
	case r < 39 && p.rnd.IntN(4) == 0:
		what, did = "a new start of the server", true
		was := p.session(p.boss)
		p.starts()
		if now := p.session(p.boss); was.Last == now.Last && !reflect.DeepEqual(now, was) {
			p.t.Errorf("after a new start:\n%+v\nnot\n%+v", now, was)
		}
		p.learns(nil)
	}
	if did {
		p.steps = append(p.steps, fmt.Sprintf("%s %d", what, p.n))
		p.rests()
	}
	return did
}

// playCalm plays the order of a seed, and gives how many turns do not show.
func playCalm(t *testing.T, seed uint64) (hidden int) {
	p := newCalmPlay(t, seed)
	for n := 0; n < 50 && !t.Failed(); {
		if p.step() {
			n++
		}
	}
	evs := p.steps0()
	ends := map[int64]bool{}
	for _, ev := range evs {
		if ev.Kind != wire.Quiet {
			continue
		}
		hidden++
		ends[ev.Quiet.Last] = true
		for _, x := range evs[ev.Quiet.First-1 : ev.Quiet.Last] {
			if strings.Contains(x.Text, mustSee) || x.Kind == wire.User && x.From == "" || !slices.Contains([]string{wire.Got, wire.Text, wire.Tool, wire.Result, wire.User, wire.Turned, wire.Done}, x.Kind) {
				t.Errorf("seed %d: a hidden turn has %+v\n%s", seed, x, strings.Join(p.steps, " | "))
			}
		}
	}
	for _, x := range p.rows(p.boss) { // no need ever stands at the end of a hidden turn
		if x.Need != nil && ends[x.Need.Seq] {
			t.Errorf("seed %d: it needs %+v at the end of a hidden turn\n%s", seed, x.Need, strings.Join(p.steps, " | "))
		}
	}
	if t.Failed() {
		t.Logf("seed %d: %s", seed, strings.Join(p.steps, " | "))
	}
	return hidden
}

func (p *calmPlay) steps0() []wire.Event { return p.calm.steps(p.boss) }

// calmSeeds are only a few orders, because each writes a lot to the disk. In order, two or three each notice
// if the answer before a hidden turn is not ready, if a stop is forgotten, if a report of a lead is fine, and
// if checks that failed are. The last three hide the most.
var calmSeeds = []uint64{3, 8, 1204, 1277, 7, 25, 13, 42, 70, 85, 111, 343, 2000, 2001, 2002, 2003}

// Whatever comes in whatever order: a turn that a person has to see is never hidden. Who changes the rule
// plays many more, with CALM_SEEDS as in 1000-2000.
func TestHiddenTurnsInManyOrders(t *testing.T) {
	seeds := calmSeeds
	if a, b, is := strings.Cut(os.Getenv("CALM_SEEDS"), "-"); is {
		from, _ := strconv.Atoi(a)
		to, _ := strconv.Atoi(b)
		for seeds = nil; from < to; from++ {
			seeds = append(seeds, uint64(from))
		}
	}
	const parts = 4
	sum := make([]int, parts)
	t.Run("all", func(t *testing.T) {
		for part := range parts {
			t.Run(fmt.Sprint(part), func(t *testing.T) {
				t.Parallel()
				for i := part; i < len(seeds) && !t.Failed(); i += parts {
					sum[part] += playCalm(t, seeds[i])
				}
			})
		}
	})
	all := 0
	for _, n := range sum {
		all += n
	}
	if t.Logf("%d hidden turns", all); all < len(seeds)/5 || all < 12 && len(seeds) == len(calmSeeds) {
		t.Error("too few of these are hidden to say anything, so take other seeds")
	}
}
