package server

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
	"github.com/leonx03/workmate/internal/wordtest"
)

// newMover is a coordinator that can go to another account and back. Nobody wrote
// instructions, skills or memory.
func newMover(t *testing.T) *past {
	p := newPast(t, false)
	p.join()
	p.got()
	p.add(wire.Event{Kind: wire.Done})
	return p
}

func (p *past) join() {
	models := []wire.Model{{ID: "big", Size: 200_000}, {ID: "mid", Size: 64_000}, {ID: "small", Size: 32_000}}
	l := p.srv.computers["pc"]
	l.hello.Accounts = []wire.Account{{ID: "c", Name: "C", Kind: wire.Claude, SignedIn: true, Models: models}, {ID: "d", Name: "D", Kind: wire.Claude, SignedIn: true, Models: models}, {ID: "o", Name: "O", Kind: wire.Own, SignedIn: true, Models: models}}
	l.hello.Rights = []wire.Folder{{Path: "/w", Direct: true}}
}

func (p *past) reopen() {
	p.t.Helper()
	p.open()
	p.join()
}

// send stores a message and gives what the computer gets.
func (p *past) send(ev wire.Event) wire.Command {
	p.t.Helper()
	if p.n++; ev.ID == "" {
		ev.ID = fmt.Sprint("m", p.n)
	}
	evs, err := p.srv.store.Append(p.id, ev)
	if err != nil {
		p.t.Fatal(err)
	}
	return p.deliver(evs)
}

// deliver passes new messages on, and gives how the last of them comes to the computer.
func (p *past) deliver(evs []wire.Event) wire.Command {
	p.t.Helper()
	return p.gets(evs, func() { p.srv.deliver(p.id, evs) })
}

// again is a computer that links again and did not confirm these messages.
func (p *past) again(evs []wire.Event) wire.Command {
	p.t.Helper()
	return p.gets(evs, func() { p.srv.deliverAgain(p.id) })
}

func (p *past) gets(evs []wire.Event, pass func()) wire.Command {
	p.t.Helper()
	l, last := p.srv.linkOf("pc"), evs[len(evs)-1]
	drain(l)
	pass()
	got := drain(l)
	i := slices.IndexFunc(got, func(c wire.Command) bool { return c.Type == last.Kind && c.ID == last.ID })
	if i < 0 {
		p.t.Fatalf("the computer does not get %q, but %d others", last.Text, len(got))
	}
	return got[i]
}

// app tells the server steps, as the app of the computer does.
func (p *past) app(evs ...wire.Event) {
	p.t.Helper()
	batch := []wire.Posted{}
	for _, ev := range evs {
		p.n++
		if ev.Src == "" {
			ev.Src, ev.N = "app", int64(p.n)
		}
		batch = append(batch, wire.Posted{Session: p.id, Event: ev})
	}
	b, _ := json.Marshal(batch)
	w := httptest.NewRecorder()
	p.srv.posted(w, httptest.NewRequest("POST", "/api/app/events", strings.NewReader(string(b))), caller{id: "pc", isComputer: true})
	if w.Code != 204 {
		p.t.Fatal(w.Code, w.Body)
	}
}

// turn lets the agent take a message in a conversation with this name.
func (p *past) turn(c wire.Command, talk string, evs ...wire.Event) {
	p.t.Helper()
	p.app(append([]wire.Event{{Kind: wire.Got, ID: c.Type + ":" + c.ID, OK: true}, {Kind: wire.Agent, ID: talk, Account: c.Account}}, evs...)...)
}

func at(account, model, text string) wire.Event {
	return wire.Event{Kind: wire.User, Text: text, By: "phone", Account: account, Model: model}
}

func (p *past) rows() (list []wire.Event) {
	p.srv.store.Walk(p.id, func(ev wire.Event) {
		if ev.Kind == wire.Compacted {
			list = append(list, ev)
		}
	})
	return list
}

func with(t *testing.T, what, text string, want ...string) {
	t.Helper()
	for _, x := range want {
		if !strings.Contains(text, x) {
			t.Errorf("%s: without %q:\n%.1200s", what, x, text)
		}
	}
}

func lacks(t *testing.T, what, text string, not ...string) {
	t.Helper()
	for _, x := range not {
		if wordtest.In(text, x) {
			t.Errorf("%s: it has %q:\n%.1200s", what, x, text)
		}
	}
}

// What the owner cares for most: whatever happens in between, each new conversation has
// each decision, letter for letter, until it is put away.
func TestNoDecisionGetsLost(t *testing.T) {
	p := newMover(t)
	const words, later, gone = "Do NOT merge \"plüm\" —\n  not before 1/1, 25% off.", "Yes, merge it after all.", "Use the old key."
	c := p.send(at("c", "big", "Good.\n"+words+" "+gone))
	p.turn(c, "t0", wire.Event{Kind: wire.Ask, ID: "long", Tool: "Merge", Text: "shop#7"}, wire.Event{Kind: wire.Answer, ID: "long", By: "the user"},
		wire.Event{Kind: wire.Ask, ID: "real", Tool: "Merge", Text: "shop#8"}, wire.Event{Kind: wire.Answer, ID: "real", By: "phone"})
	for _, w := range []string{"NOT merge \"plüm\" — not", "the old key"} {
		if got := p.decide("what to do", w); !strings.HasPrefix(got, "Kept as") {
			t.Fatal(got)
		}
	}
	p.ask(wire.SupervisorAsk{Do: "decide", Done: "d2", Why: "the key is new"})
	p.ask(wire.SupervisorAsk{Do: "state", Text: "At work: STATE-1"})
	p.app(wire.Event{Kind: wire.Done})
	for i := range 10 {
		for j := range 4 {
			p.add(wire.Event{Kind: wire.User, From: "gone0gone0", About: int64(j + 1), By: "Workmate", Text: strings.Repeat("report ", 4000), Account: "c", Model: "big"}, said(strings.Repeat("answer ", 4000)), wire.Event{Kind: wire.Done})
		}
		p.got()
		p.app(wire.Event{Kind: wire.Done})
		if i%3 == 0 {
			p.reopen()
		}
		account := []string{"d", "c"}[i%2]
		c := p.send(at(account, "big", fmt.Sprintf("message %d", i)))
		what := fmt.Sprintf("round %d", i)
		if c.Agent != "" {
			t.Fatalf("%s: no new conversation", what)
		}
		with(t, what, c.History, "gives all of it):\n"+words+"\n\n", fmt.Sprintf("At work: STATE-%d", max(1, i)), "refused by the user: Merge shop#8")
		lacks(t, what, c.History, gone, "shop#7", fmt.Sprintf("message %d", i))
		if len(c.History) > store.MaxHistory {
			t.Errorf("%s: %d bytes", what, len(c.History))
		}
		if i == 6 {
			with(t, what, c.History, "about what to do:\n"+later)
			if strings.Index(c.History, words) > strings.Index(c.History, later) {
				t.Errorf("the older decision comes last")
			}
		}
		p.turn(c, fmt.Sprint("t", i+1))
		p.ask(wire.SupervisorAsk{Do: "state", Text: fmt.Sprintf("At work: STATE-%d", i+1)})
		if i == 5 {
			p.app(wire.Event{Kind: wire.Done})
			p.turn(p.send(at(account, "big", later)), "t6")
			p.decide("what to do", "merge it after all")
		}
		p.app(said("Good."), wire.Event{Kind: wire.Done})
	}
	if n := len(p.rows()); n != 10 {
		t.Errorf("%d rows", n)
	}
	if got := p.back(wire.SupervisorAsk{Find: "the key is new"}); !strings.Contains(got, gone) {
		t.Errorf("what was put away cannot be found: %s", got)
	}
}

// A model that keeps half of what was said, and one that keeps nothing.
func TestWhatTheModelForgets(t *testing.T) {
	p := newMover(t)
	c := p.send(at("c", "big", "Do not merge it. Call it plum."))
	p.turn(c, "t0", wire.Event{Kind: wire.Ask, ID: "q", Parent: "sub", Tool: "Merge", Text: "shop#12"}, wire.Event{Kind: wire.Answer, ID: "q", By: "phone"},
		wire.Event{Kind: wire.Ask, ID: "r", Tool: "Merge", Text: "shop#13"}, wire.Event{Kind: wire.Answer, ID: "r", By: "phone"},
		wire.Event{Kind: wire.Ask, ID: "s", Tool: "Merge", Text: "shop#13"}, wire.Event{Kind: wire.Answer, ID: "s", By: "phone", OK: true},
		wire.Event{Kind: wire.Ask, ID: "u", Tool: "Merge", Text: "shop#14"}, wire.Event{Kind: wire.Answer, ID: "u", By: "cancelled"},
		said(strings.Repeat("Much text. ", 100)+"Which colour: 1a red, or 1b blue?"), wire.Event{Kind: wire.Done})
	p.decide("the merge", "merge it")
	p.turn(p.send(at("c", "big", "1a")), "t0", said(strings.Repeat("filler ", 3000)), wire.Event{Kind: wire.Done})
	for range 8 { // so that it is not with the last messages
		p.app(said(strings.Repeat("filler ", 3000)))
	}
	c = p.send(at("d", "big", "go on"))
	with(t, "half", c.History, "about the merge (they wrote more in that message, which can limit this or turn it around: look_back with from 5 gives all of it):\nDo not merge it.\n\n", "[d1] Call it plum.", "refused by the user: Merge shop#12", "Which colour: 1a red, or 1b blue?)\n1a\n\n")
	lacks(t, "half", c.History, "shop#13", "shop#14", "Do not [d1]", "go on")

	// Once all of it is covered it stays away, also after its decisions are put away.
	p.turn(c, "t1")
	p.decide("the colour", "Call it plum")
	p.decide("red or blue", "1a")
	p.ask(wire.SupervisorAsk{Do: "decide", Done: "d2", Why: "it is so"})
	p.app(wire.Event{Kind: wire.Done})
	for range 8 {
		p.app(said(strings.Repeat("filler ", 3000)))
	}
	p.app(wire.Event{Kind: wire.Done})
	c = p.send(at("c", "big", "and again"))
	with(t, "covered", c.History, "about red or blue:\n1a\n\n")
	lacks(t, "covered", c.History, "plum", "[d1", "Which colour")

	// Of a sentence that is too long only a part is kept, so the message stays whole.
	p = newMover(t)
	long := "Do not " + strings.Repeat("wait and ", 200) + "merge it"
	p.turn(p.send(at("c", "big", long)), "t0")
	p.decide("the merge", "merge it")
	p.app(wire.Event{Kind: wire.Done})
	c = p.send(at("d", "big", "go on"))
	with(t, "a part", c.History, "about the merge (only a part of what they wrote there, so a \"not\" can be missing: look_back with from 5 gives all of it):\nmerge it\n\n", long)
}

// A no only goes when the very same thing is approved later. A question with the same
// name can be about something else.
func TestANoStaysUntilTheSameIsApproved(t *testing.T) {
	for name, x := range map[string]struct {
		no, yes wire.Event
		stays   bool
	}{
		"the same":               {wire.Event{Tool: "Sessions", Text: "Start in /shop", Detail: "task A"}, wire.Event{Tool: "Sessions", Text: "Start in /shop", Detail: "task A"}, false},
		"the same, by a helper":  {wire.Event{Tool: "Bash", Text: "x", Detail: "x -y"}, wire.Event{Tool: "Bash", Text: "x", Detail: "x -y", Parent: "sub"}, false},
		"another task":           {wire.Event{Tool: "Sessions", Text: "Start in /shop", Detail: "task A"}, wire.Event{Tool: "Sessions", Text: "Start in /shop", Detail: "task B"}, true},
		"a longer first line":    {wire.Event{Tool: "Bash", Text: strings.Repeat("a", 2000) + "1"}, wire.Event{Tool: "Bash", Text: strings.Repeat("a", 2000) + "2"}, true},
		"other white space":      {wire.Event{Tool: "Bash", Text: "rm a b"}, wire.Event{Tool: "Bash", Text: "rm a\nb"}, true},
		"on another computer":    {wire.Event{Tool: "Bash", Text: "x", Computer: "one"}, wire.Event{Tool: "Bash", Text: "x", Computer: "two"}, true},
		"another commit":         {wire.Event{Tool: "Merge", Text: "shop#12", Detail: "commit: a"}, wire.Event{Tool: "Merge", Text: "shop#12", Detail: "commit: b"}, true},
		"it does not say what":   {wire.Event{Tool: "Bash"}, wire.Event{Tool: "Bash"}, true},
		"what another tool asks": {wire.Event{Tool: "Bash", Text: "x"}, wire.Event{Tool: "Read", Text: "x"}, true},
	} {
		for _, own := range []bool{false, true} {
			p := newMover(t)
			first := at("c", "big", "begin")
			first.Own = own
			p.turn(p.send(first), "t0")
			x.no.Kind, x.no.ID, x.yes.Kind, x.yes.ID = wire.Ask, "n", wire.Ask, "y"
			p.add(x.no, wire.Event{Kind: wire.Answer, ID: "n", By: "phone"}, x.yes, wire.Event{Kind: wire.Answer, ID: "y", By: "phone", OK: true}, wire.Event{Kind: wire.Done})
			h := p.send(at("d", "big", "go on")).History
			if got := strings.Count(h, "refused by the user: "); got != count(x.stays) {
				t.Errorf("%s, own model %v: %d times in it:\n%s", name, own, got, h)
			}
			if private := own && x.no.Tool != "Merge"; private && x.no.Text != "" && len(x.no.Text) > 1 {
				lacks(t, name, h, x.no.Text, "task A")
			}
		}
	}
}

// A no to a merge is about a pull request, and not only about the commit it had then. So
// a yes to a newer commit is not enough, and once it is merged nothing of the no is left.
func TestANoToAMergeGoesOnceItIsMerged(t *testing.T) {
	p := newMover(t)
	p.turn(p.send(at("c", "big", "begin")), "t0")
	ask := func(id, tool, text, commit string, ok bool) {
		p.add(wire.Event{Kind: wire.Ask, ID: id, Tool: tool, Text: text, Detail: "commit: " + commit}, wire.Event{Kind: wire.Answer, ID: id, By: "phone", OK: ok})
	}
	ask("a", "Merge", "O/shop#12", "a", false)
	ask("b", "Merge", "o/shop#1", "a", false)
	ask("c", "Merge", "o/bakery#12", "a", false)
	ask("d", "Bash", "o/shop#12", "a", false)
	ask("e", "Merge", "o/shop#12", "b", true)
	p.add(wire.Event{Kind: wire.Done})
	const no = "refused by the user: Merge O/shop#12\n"
	others := []string{"refused by the user: Merge o/shop#1\n", "refused by the user: Merge o/bakery#12\n", "refused by the user: Bash o/shop#12\n"}

	kid := p.session(wire.Session{Title: "paint", Account: "c", Parent: p.id}, "x")
	for _, state := range []string{wire.Review, wire.Closed, wire.Merged} {
		if _, err := p.srv.store.Append(kid, wire.Event{Kind: wire.PRs, PRs: []wire.PR{{Repo: "o/shop", Number: 12, State: state}}}); err != nil {
			t.Fatal(err)
		}
		merged := state == wire.Merged
		w, r := httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil)
		r.SetPathValue("id", p.id)
		p.srv.remembers(w, r, caller{})
		me, _ := p.srv.store.Session(p.id)
		for where, text := range map[string]string{
			"a new conversation": p.srv.recall(p.srv.linkOf("pc"), me, wire.Event{Seq: me.Last + 1, Account: "d", Model: "big"}).text + "\n",
			"what is kept":       p.back(wire.SupervisorAsk{}) + "\n",
		} {
			with(t, state+", "+where, text, others...)
			if strings.Contains(text, no) == merged {
				t.Errorf("%s, %s:\n%s", state, where, text)
			}
		}
		if strings.Contains(w.Body.String(), "Merge O/shop#12") == merged {
			t.Errorf("%s, on the page: %s", state, w.Body)
		}
	}
}

// A disk that fails for a moment takes nothing of what is kept: that is in memory.
func TestWhatIsKeptComesAlongWithoutTheDisk(t *testing.T) {
	p := newMover(t)
	p.turn(p.send(at("c", "big", "Do NOT merge it.")), "t0")
	p.decide("the merge", "merge it")
	p.ask(wire.SupervisorAsk{Do: "state", Text: "At work: the shop"})
	p.app(wire.Event{Kind: wire.Done})
	p.session(wire.Session{Title: "paint the shop", Account: "c", Parent: p.id}, "x")
	evs, err := p.srv.store.Append(p.id, at("d", "big", "go on"))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(p.dir, "sessions", p.id+".jsonl")
	if err := os.Rename(file, file+".gone"); err != nil {
		t.Fatal(err)
	}
	c := p.deliver(evs)
	me, _ := p.srv.store.Session(p.id)
	row := p.srv.anewRow(me, nil, wire.Event{Kind: wire.Agent, ID: "t1", Account: "d", Src: "run", N: 1}).Text
	small := p.srv.recall(p.srv.linkOf("pc"), me, wire.Event{Seq: me.Last, Account: "d", Model: "small"}).text
	if err := os.Rename(file+".gone", file); err != nil {
		t.Fatal(err)
	}
	for what, text := range map[string]string{"the new conversation": c.History, "a small window": small} {
		with(t, what, text, "could not be read now", "Tell the user", "about the merge:\nDo NOT merge it.\n\n", "At work: the shop", "paint the shop")
		lacks(t, what, text, "go on\n", recallHead)
	}
	with(t, "the row", row, "Do NOT merge it.", "At work: the shop", "could not be read")
	lacks(t, "the row", row, "came along")

	// Once the disk is back so is all the rest.
	with(t, "later", p.again(evs).History, recallHead, "Do NOT merge it.", "The last messages")
}

// A signal that is no letter still says something.
func TestWhatCoversAMessage(t *testing.T) {
	for _, x := range []struct {
		text    string
		words   []string // of decisions; the second is put away
		left    string
		covered bool
	}{
		{"Merge it. Now!", []string{"Merge it", "Now"}, "[d1] [d2, put away]", true},
		{"Merge it. Now! ❌", []string{"Merge it", "Now"}, "[d1] [d2, put away] ❌", false},
		{"Merge it.\n\n- \nNow! …", []string{"Merge it", "Now"}, "[d1]\n\n- \n[d2, put away] …", true},
		{"Do not merge it. Merge it.", []string{"Merge it."}, "Do not merge it. [d1]", false},
		{"Rather not.\nMerge it.", []string{"Merge it"}, "Rather not.\n[d1]", false},
		{"Not these:\n- merge 12\n- merge 13", []string{"merge 12"}, "Not these:\n[d1]\n- merge 13", false},
		{"Not these:\n- merge 12\n- merge 13", []string{"merge 12", "merge 13"}, "Not these:\n[d1]\n[d2, put away]", true},
		{"Merge all\n- not 12", []string{"Merge all"}, "[d1]\n- not 12", true},
		{"Merge it. " + strings.Repeat("long ", 300), []string{"long"}, "Merge it. " + strings.Repeat("long ", 300), false},
	} {
		list := []wire.Decision{}
		for i, words := range x.words {
			_, place, part, _ := placeOf(regexp.MustCompile(words), x.text)
			list = append(list, wire.Decision{ID: fmt.Sprintf("d%d", i+1), Place: place, Part: part, Done: int64(i)})
		}
		if left, covered := cover(x.text, list); left != x.left || covered != x.covered {
			t.Errorf("%.60q: %.80q %v", x.text, left, covered)
		}
	}
	if left, covered := cover("👍", nil); left != "👍" || covered {
		t.Error("a message of which nothing is kept is covered")
	}
	if left, covered := cover("short", []wire.Decision{{ID: "d1", Place: [][2]int{{2, 90}}}}); left != "short" || covered {
		t.Error("a place that is not there covers something")
	}
}

// A short answer never comes along without what it answers, wherever the limit of the
// last messages falls.
func TestAShortAnswerHasItsQuestion(t *testing.T) {
	const question = "Number 12: 1a merge it, or 1b throw it away?"
	alone := regexp.MustCompile(`the user[^\n]*:\n1a\n`)
	for name, x := range map[string]struct {
		texts []string // of the coordinator before the answer
		kept  bool     // the answer is in a decision
	}{
		"a long text":    {[]string{strings.Repeat("Much text. ", 200) + question}, false},
		"a short one":    {[]string{question}, false},
		"more after it":  {[]string{strings.Repeat("Much text. ", 200), question, "I wait for you."}, false},
		"it is kept too": {[]string{strings.Repeat("Much text. ", 200) + question}, true},
	} {
		t.Run(name, func(t *testing.T) {
			p := newMover(t)
			c := p.send(at("c", "big", "begin"))
			evs := []wire.Event{}
			for _, text := range x.texts {
				evs = append(evs, said(text))
			}
			p.turn(c, "t0", append(evs, wire.Event{Kind: wire.Done})...)
			first := p.send(at("c", "big", "1a"))
			p.turn(first, "t0")
			if x.kept {
				p.decide("number 12", "1a")
			}
			me, _ := p.srv.store.Session(p.id)
			r, err := p.srv.remember(me, me.Last+1, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			seq := r.spoken[len(r.spoken)-1].seq
			with, without, gone := 0, 0, 0
			before := len(r.spoken)
			for n := 0; n < maxSpoken+3000; n += 37 {
				// The same as when the coordinator said so much after it.
				r := *r
				r.spoken = slices.Clone(r.spoken)
				for left := n; left > 0; left -= 3000 {
					r.speak(told{seq: me.Last + 1, who: "you", text: strings.Repeat("x", min(left, 3000))})
				}
				for _, most := range []int{maxSpoken, 6000, 1500} {
					text, there, _ := r.spokenText(most)
					if len(text) > most {
						t.Fatalf("%d after it, at most %d: %d bytes", n, most, len(text))
					}
					switch at := alone.FindStringIndex(text); {
					case !there[seq]:
						gone++
						if strings.Contains(text, "\n1a\n") {
							t.Fatalf("%d after it, at most %d: it is there and not counted", n, most)
						}
					case !strings.Contains(text, question):
						t.Fatalf("%d after it, at most %d: without its question:\n%.900s", n, most, text)
					case at != nil:
						with++ // the question is a message of its own
						if strings.Index(text, question) > at[0] {
							t.Fatal("the question comes after it")
						}
					default:
						without++
					}
				}
			}
			// A short question takes no more room itself than with the answer, so it is
			// always there itself.
			if short := name == "a short one"; with == 0 || (without == 0) != short || gone == 0 || before < 3 {
				t.Errorf("not each place of the limit was tried: %d %d %d", with, without, gone)
			}

			// And in a whole new conversation, around the limit.
			for n := 11_000; n < 17_000; n += 1500 {
				p.app(said(strings.Repeat("y", 1500)))
				c := p.send(at("d", "big", "go on"))
				if h := c.History; strings.Contains(h, "\n1a\n") && !strings.Contains(h, question) && !x.kept {
					t.Errorf("a new conversation has the answer alone:\n%.2000s", h)
				}
				p.srv.store.Append(p.id, wire.Event{Kind: wire.Got, ID: "user:" + c.ID, OK: true})
			}
		})
	}
	// What is cut says so, with the way to all of it.
	if got := (spokenTo{first: 7, text: "one two"}).end(3).tell(); got != "(just before this you said more than this, look_back with from 7 gives all of it: … two)\n" {
		t.Error(got)
	}
}

// Whatever a text looks like, what is kept has the words, and all of it is of the user.
func TestAnyTextHangsTogether(t *testing.T) {
	bits := []string{"Do not", "merge it", "word", "Now", ".", "!", "?", ":", " ", " ", "\n", "\n", "\n\n", "- ", "1. ", "2b ", "a) ", "  ", "\t", "> ", "# ", "(", ")", "\"", "~~", "€", "\r\n", "e.g. ", "\xff"}
	rnd := rand.New(rand.NewPCG(1, 2))
	find := regexp.MustCompile("merge it")
	for range 20_000 {
		text := ""
		for range 3 + rnd.IntN(25) {
			text += bits[rnd.IntN(len(bits))]
		}
		said, place, part, _ := placeOf(find, text)
		if said == "" {
			if len(place) > 0 || strings.Contains(text, " merge it ") {
				t.Fatalf("%q: nothing", text)
			}
			continue
		}
		if !strings.Contains(text[place[0][0]:place[0][1]], "merge it") || part {
			t.Fatalf("%q: %q %v", text, said, part)
		}
		for piece := range strings.SplitSeq(said, "\n"+leftOut+"\n") {
			if !strings.Contains(text, piece) {
				t.Fatalf("%q: %q", text, said)
			}
		}
		// Right after a "not" at the end of a line it never stands without it.
		if strings.Contains(text, "Do not\nmerge it") && strings.Count(text, "merge it") == 1 && !strings.Contains(said, "Do not") {
			t.Fatalf("%q: %q", text, said)
		}
	}
	// A very long message takes no long time.
	for _, bit := range []string{"merge it. ", "- merge it\n", "word \"( ", "- a\nb:\n", "# x\n", "  - x\n    - y\n"} {
		from := time.Now()
		placeOf(find, strings.Repeat(bit, 200_000/len(bit))+" merge it")
		if took := time.Since(from); took > 2*time.Second {
			t.Errorf("%q: it took %s", bit, took)
		}
	}
}

// Nothing is done twice: neither what waits, nor what was done, nor what a session has.
func TestNothingIsDoneTwice(t *testing.T) {
	p := newMover(t)
	kid := p.session(wire.Session{Title: "paint the shop", Account: "c", Parent: p.id}, "paint")
	put := p.session(wire.Session{Title: "put away", Account: "c", Parent: p.id}, "x")
	p.session(wire.Session{Title: "of somebody else", Account: "c"}, "x")
	for id, ev := range map[string]wire.Event{kid: {Kind: wire.PRs, PRs: []wire.PR{{Repo: "o/shop", Number: 12, State: wire.Merged}}}, put: {Kind: wire.Archive, OK: true}} {
		if _, err := p.srv.store.Append(id, ev); err != nil {
			t.Fatal(err)
		}
	}
	c := p.send(at("c", "big", "start the paint"))
	p.turn(c, "t0", wire.Event{Kind: wire.Tool, ID: "old", Tool: "Bash", Text: "an older step"}, wire.Event{Kind: wire.Result, ID: "old", OK: true}, said("Done."), wire.Event{Kind: wire.Done})
	c = p.send(at("c", "big", "merge number 12"))
	p.turn(c, "t0", wire.Event{Kind: wire.Tool, ID: "a", Tool: "mcp__workmate__start_session", Detail: `{"title":"paint"}`}, wire.Event{Kind: wire.Result, ID: "a", OK: true},
		wire.Event{Kind: wire.Tool, ID: "b", Tool: "Agent", Text: "look around"}, wire.Event{Kind: wire.Tool, ID: "in", Parent: "b", Tool: "Bash", Text: "INNER"}, wire.Event{Kind: wire.Result, ID: "b"},
		wire.Event{Kind: wire.Tool, ID: "back", Tool: "mcp__workmate__look_back", Detail: "SEARCH"},
		wire.Event{Kind: wire.Tool, ID: "c", Tool: "Bash", Text: "gh pr merge 12"},
		wire.Event{Kind: wire.Done, Text: "You've hit your session limit"})
	waits, _ := p.srv.store.Append(p.id, wire.Event{Kind: wire.User, ID: "waits", Text: "THIS WAITS", By: "phone", Account: "d", Model: "big"})
	c = p.send(at("d", "big", "THE NEW ONE"))
	check := func(when, h string) {
		t.Helper()
		with(t, when, h, "- start_session: {\"title\":\"paint\"}\n", "- Agent: look around (it went wrong)\n", "- Bash: gh pr merge 12 (no result came, so look first how far it got)\n",
			"the user (your turn on this ended with an error, so it may not be finished):\nmerge number 12", "the user:\nstart the paint\n",
			"\"paint the shop\": waits for its agent, in /w", "started by you", "pull request o/shop#12: "+wire.Merged)
		lacks(t, when, h, "THIS WAITS", "THE NEW ONE", "INNER", "SEARCH", "an older step", "put away", "somebody else")
	}
	check("a limit", c.History)
	if first := p.again(waits); strings.Contains(first.History, "THIS WAITS") || strings.Contains(first.History, "THE NEW ONE") || first.Text != "THIS WAITS" {
		t.Errorf("the one that waits: %+v", first)
	}
	p.reopen()
	again := p.again(p.srv.store.Pending(p.id)[1:]) // the one before it waits
	if again.Text != "THE NEW ONE" || again.History != c.History {
		t.Errorf("after a restart it gets something else:\n%s\n\nand not\n\n%s", again.History, c.History)
	}

	// The next one comes to an account that did not even start: the tools still count.
	p.app(wire.Event{Kind: wire.Got, ID: "user:waits", OK: true}, wire.Event{Kind: wire.Stopped, Text: "the agent did not start"})
	p.app(wire.Event{Kind: wire.Got, ID: "user:" + c.ID, OK: true}, wire.Event{Kind: wire.Tool, ID: "z", Tool: "Bash", Text: "a later step"}, wire.Event{Kind: wire.Done, Text: "You've hit your session limit"})
	p.add(wire.Event{Kind: wire.Agent, ID: "elsewhere", Account: "x"})
	c = p.send(at("c", "big", "AND NOW"))
	with(t, "once more", c.History, "gh pr merge 12", "a later step", "error, so it may not be finished):\nTHIS WAITS", "error, so it may not be finished):\nTHE NEW ONE")

	// Only what came before the message counts.
	me, _ := p.srv.store.Session(p.id)
	early := p.srv.recall(p.srv.linkOf("pc"), me, wire.Event{Seq: 5, Account: "d", Model: "big"})
	with(t, "early", early.text, "the first message")
	lacks(t, "early", early.text, "start the paint", "gh pr merge")

	// A turn that was cut off before it did anything goes on: its message comes with that.
	p = newMover(t)
	p.turn(p.send(at("c", "big", "older")), "t0", said("Fine."), wire.Event{Kind: wire.Done})
	c = p.send(at("d", "big", "CUT OFF"))
	p.app(wire.Event{Kind: wire.Got, ID: "user:" + c.ID, OK: true})
	evs, err := p.srv.store.CutOff(p.id, "Workmate restarted on this computer")
	if err != nil || len(evs) != 2 {
		t.Fatal(evs, err)
	}
	c = p.deliver(evs[1:])
	if !c.On || strings.Count(c.Text+c.History, "CUT OFF") != 1 || !strings.Contains(c.History, "older") {
		t.Errorf("%+v", c)
	}

	// What the user stopped is no order any more, and what never got to a model keeps its words.
	p = newMover(t)
	p.turn(p.send(at("c", "big", "begin")), "t0", wire.Event{Kind: wire.Done})
	c = p.send(at("c", "big", "merge all of it"))
	p.add(wire.Event{Kind: wire.Halt, By: "phone"})
	p.app(wire.Event{Kind: wire.Got, ID: "user:" + c.ID}, wire.Event{Kind: wire.Done})
	got := p.send(at("d", "big", "go on")).History
	with(t, "stopped", got, "the user (the user stopped this before you began with it, so it is no order any more):\n"+neverTold)
	if strings.Contains(got, "merge all of it") {
		t.Errorf("a later model gets what was stopped before its turn:\n%s", got)
	}
}

// A turn goes on with another account just after a message joined it. The one that it began with is
// not in the text that goes on, because the agent worked on it, so the new conversation has it. The one
// that joined is in that text, and only there.
func TestATurnOfTwoMessagesGoesOnInANewConversation(t *testing.T) {
	for _, cut := range []string{wire.CutLimit, wire.CutOff} {
		for _, worked := range []bool{true, false} {
			p := newMover(t)
			p.turn(p.send(at("c", "big", "older")), "t0", said("Fine."), wire.Event{Kind: wire.Done})
			p.turn(p.send(at("c", "big", "THE FIRST")), "t0")
			if worked {
				p.app(said("I begin."))
			}
			c := p.send(at("c", "big", "THE SECOND"))
			p.app(wire.Event{Kind: wire.Given, ID: "user:" + c.ID}, wire.Event{Kind: wire.Read, ID: "user:" + c.ID})
			var evs []wire.Event
			var err error
			if cut == wire.CutLimit {
				if _, err = p.srv.store.EndAtLimit(p.id, wire.Event{Kind: wire.Done, Text: hitLimit}, wire.AtLimit{Account: "c", At: 1}); err != nil {
					t.Fatal(err)
				}
				me, _ := p.srv.store.Session(p.id)
				evs, err = p.srv.store.GoOnLimited(p.id, me.Limit.Seq, "phone", "d", false)
			} else {
				p.add(wire.Event{Kind: wire.Agent, ID: "elsewhere", Account: "x"}) // so that c begins anew
				evs, err = p.srv.store.CutOff(p.id, "Workmate restarted on this computer")
			}
			if err != nil || len(evs) == 0 {
				t.Fatal(evs, err)
			}
			c = p.deliver(evs[len(evs)-1:])
			if !c.On || c.Agent != "" || strings.Contains(c.Text, "THE FIRST") == worked || !strings.Contains(c.Text, "THE SECOND") || !strings.Contains(c.History, "older") {
				t.Errorf("%s, worked on %v: %+v", cut, worked, c)
			}
			for _, x := range []string{"THE FIRST", "THE SECOND"} {
				if n := strings.Count(c.Text+c.History, x); n != 1 {
					t.Errorf("%s, worked on %v: %s is there %d times:\n%s\n%s", cut, worked, x, n, c.Text, c.History)
				}
			}
		}
	}
}

// A report can move a coordinator, while the server holds the lock on reports. It comes
// once, and the server does not stand still, also with a lead among its sessions.
func TestAReportThatMovesACoordinator(t *testing.T) {
	p := newMover(t)
	gives := func(ev wire.Event) wire.Event {
		ev.Kind, ev.By, ev.From, ev.Account, ev.Model = wire.User, wire.Coordinator, p.id, "c", "big"
		return ev
	}
	kid := p.session(wire.Session{Title: "paint", Account: "c", Model: "big", Parent: p.id}, "paint it")
	boss := p.session(wire.Session{Title: "the goal", Account: "c", Model: "big", Role: wire.Lead, Parent: p.id}, "lead it")
	p.session(wire.Session{Title: "of the goal", Account: "c", Model: "big", Parent: boss}, "work")
	end := func(id string, evs ...wire.Event) {
		for _, ev := range p.srv.store.Pending(id) {
			p.srv.store.Append(id, wire.Event{Kind: wire.Got, ID: store.CommandID(ev), OK: true})
		}
		if _, err := p.srv.store.Append(id, append(evs, wire.Event{Kind: wire.Done})...); err != nil {
			t.Fatal(err)
		}
	}
	end(boss)
	p.turn(p.send(at("c", "big", "begin")), "t0", said("Good."), wire.Event{Kind: wire.Done})
	p.add(wire.Event{Kind: wire.Agent, ID: "elsewhere", Account: "x"}) // so that c begins anew
	end(kid, said("THE REPORT"))
	during := func(what string, do func()) wire.Command {
		t.Helper()
		l := p.srv.linkOf("pc")
		for len(l.out) > 0 {
			<-l.out
		}
		done := make(chan bool)
		go func() { do(); close(done) }()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatalf("%s: the server stands still", what)
		}
		if len(l.out) != 1 {
			t.Fatalf("%s: %d messages", what, len(l.out))
		}
		return <-l.out
	}
	c := during("a report", func() { p.srv.report(kid) })
	if strings.Count(c.Text, "THE REPORT") != 1 || strings.Contains(c.History, "THE REPORT") || c.Agent != "" {
		t.Errorf("%+v", c)
	}
	with(t, "a report", c.History, "\"paint\": finished", "\"the goal\": waits for its own sessions", "the user:\nbegin")
	p.turn(c, "t1", said("I see."), wire.Event{Kind: wire.Done})
	if p.srv.report(kid); len(p.srv.linkOf("pc").out) != 0 {
		t.Error("the report comes twice")
	}
	p.add(wire.Event{Kind: wire.Agent, ID: "elsewhere", Account: "x"})
	if c := p.send(at("c", "big", "next")); strings.Count(c.History, "THE REPORT") != 1 {
		t.Errorf("a report that was heard is there %d times", strings.Count(c.History, "THE REPORT"))
	} else {
		p.turn(c, "t2", wire.Event{Kind: wire.Done})
	}

	p.srv.store.Append(kid, gives(wire.Event{ID: "more", Text: "more"}))
	end(kid)
	during("a second report", func() { p.srv.report(kid) })
	p.got()
	p.app(wire.Event{Kind: wire.Done})
	p.add(wire.Event{Kind: wire.Agent, ID: "elsewhere", Account: "x"})
	p.srv.store.Append(kid, wire.Event{Kind: wire.PRs, PRs: []wire.PR{{Repo: "o/r", Number: 1, State: wire.Review, Checks: wire.ChecksFailed, Commit: "abc"}}})
	c = during("failed checks", func() { p.srv.newFaults("pc") })
	with(t, "failed checks", c.Text, "Checks failed")
	with(t, "failed checks", c.History, "\"the goal\": waits for its own sessions")
}

// With little room the newest of each kind stays, and what is left out is counted.
func TestWhatFitsInAWindow(t *testing.T) {
	p := newMover(t)
	p.turn(p.send(at("c", "big", "the oldest message of all")), "t0", said("Good."), wire.Event{Kind: wire.Done})
	for i := range 120 {
		p.turn(p.send(at("c", "big", fmt.Sprintf("open %d: %s", i, strings.Repeat("words ", 60)))), "t0", said(fmt.Sprintf("answer %d", i)), wire.Event{Kind: wire.Done})
	}
	for range 5 {
		p.session(wire.Session{Title: strings.Repeat("long ", 12), Account: "c", Model: "big", Parent: p.id}, "x")
	}
	first := p.send(at("d", "big", "x"))
	h := first.History
	order := []string{"No decision of the user was kept.", "You did not keep a state yet.", "The sessions that you started", "Nothing was kept from these messages", "The last messages, the oldest first"}
	for i, x := range order {
		if at := strings.Index(h, x); at < 0 || i > 0 && at < strings.Index(h, order[i-1]) {
			t.Errorf("%q is at %d", x, at)
		}
	}
	with(t, "a large one", h, "open 119: ", "answer 119", "older messages of the user from which nothing was kept are not here. look_back with open gives them.")
	lacks(t, "a large one", h, "open 5: ", "the oldest message")
	whole, begins, missing := 0, 0, 0
	for i := range 120 {
		if full := fmt.Sprintf("open %d: %s", i, strings.TrimSpace(strings.Repeat("words ", 60))); strings.Count(h, full) == 1 {
			whole++
		} else if strings.Contains(h, full[:beginSize]+"…") {
			begins++
		} else {
			missing++
		}
	}
	var left int
	fmt.Sscanf(h[strings.Index(h, "older messages of")-4:], "%d", &left)
	if left == 0 {
		fmt.Sscanf(strings.TrimSpace(h[strings.Index(h, "older messages of")-4:strings.Index(h, "older messages of")]), "%d", &left)
	}
	if whole < 25 || begins < 15 || missing+2 != left { // and the two before these
		t.Errorf("%d whole, %d begins, %d missing, and it says %d", whole, begins, missing, left)
	}
	p.turn(first, "t1", wire.Event{Kind: wire.Done})

	// All that can be kept, at its largest.
	for i := range maxDecisions {
		p.turn(p.send(at("d", "big", fmt.Sprintf("Decided %d %s.", i, strings.Repeat("é", 95)))), "t1", wire.Event{Kind: wire.Done})
		if i == maxDecisions-1 {
			break
		}
	}
	p.turn(p.send(at("d", "big", "now")), "t1")
	for i := range maxDecisions {
		if got := p.decide("a subject", fmt.Sprintf("Decided %d ", i)); !strings.HasPrefix(got, "Kept as") {
			t.Fatal(got)
		}
	}
	p.ask(wire.SupervisorAsk{Do: "state", Text: "STATE " + strings.Repeat("s", maxState-10) + "END"})
	p.app(wire.Event{Kind: wire.Done})
	for model, size := range map[string]int{"big": store.MaxHistory, "mid": 39000, "small": 4 << 10} {
		c := p.send(at("c", model, "x"))
		n := strings.Count(c.History, "about a subject:\nDecided ")
		if len(c.History) > size || !strings.Contains(c.History, "Decided 59 ") || !strings.Contains(c.History, "STATE sss") {
			t.Errorf("%s: %d bytes and %d decisions:\n%.3000s", model, len(c.History), n, c.History)
		}
		if whole := model != "small"; whole != (n == maxDecisions) || whole != strings.Contains(c.History, "sEND") || whole == strings.Contains(c.History, fmt.Sprintf("%d older decisions did not fit here, and they count too", maxDecisions-n)) || whole == strings.Contains(c.History, "bytes did not fit here") {
			t.Errorf("%s: %d decisions, and it does not say what is left out:\n%.5000s", model, n, c.History)
		}
		p.turn(c, "again", wire.Event{Kind: wire.Done})
		p.add(wire.Event{Kind: wire.Agent, ID: "elsewhere", Account: "x"})
	}
	// The skill of the user takes a part of the room.
	c := p.send(at("c", "mid", "x"))
	if err := p.srv.notes.add(wire.NoteChange{Note: wire.Note{Kind: wire.Skill, Name: wire.Coordinator, About: "x", Text: strings.Repeat("skill ", 1000)}}); err != nil {
		t.Fatal(err)
	}
	if less := p.srv.historyFor(p.srv.linkOf("pc"), "c", "mid", 0) - 6000; len(p.again(p.srv.store.Pending(p.id)).History) > less || len(c.History) <= less {
		t.Errorf("a skill takes no room: %d", len(c.History))
	}
}

func TestALongConversationBeginsAnewFast(t *testing.T) {
	p := newMover(t)
	evs := []wire.Event{}
	for i := range 2500 {
		id := fmt.Sprint("t", i)
		if i%25 == 0 {
			evs = append(evs, user(fmt.Sprintf("message %d %s", i, strings.Repeat("words ", 100))), said("fine"))
			continue
		}
		evs = append(evs, wire.Event{Kind: wire.Tool, ID: id, Tool: "Bash", Text: "ls"}, wire.Event{Kind: wire.Result, ID: id, OK: true, Text: strings.Repeat("out ", 125)})
	}
	p.add(evs...)
	p.got()
	took := time.Hour
	for range 3 { // a computer can be busy with something else
		me, _ := p.srv.store.Session(p.id)
		began := time.Now()
		got := p.srv.recall(p.srv.linkOf("pc"), me, wire.Event{Seq: me.Last + 1, Account: "d", Model: "big"})
		if took = min(took, time.Since(began)); got.along < 10 {
			t.Fatalf("%+v", got)
		}
	}
	if took > 100*time.Millisecond {
		t.Errorf("it took %v", took)
	}
}

// One row for each conversation that begins anew, with what was kept, and never two.
func TestTheRowOfANewConversation(t *testing.T) {
	p := newMover(t)
	c := p.send(at("c", "big", "Call it *plum*."))
	first := wire.Event{Kind: wire.Agent, ID: "t0", Account: "c", Src: "one", N: 1}
	p.app(wire.Event{Kind: wire.Got, ID: "user:" + c.ID, OK: true}, first, said("Good."))
	p.decide("the colour", "plum")
	p.app(wire.Event{Kind: wire.Agent, ID: "t0", Account: "c"}, wire.Event{Kind: wire.Done})
	if len(p.rows()) != 0 {
		t.Fatalf("the first conversation has a row: %+v", p.rows())
	}
	c = p.send(at("d", "big", "go on"))
	batch := []wire.Event{{Kind: wire.Got, ID: "user:" + c.ID, OK: true, Src: "run", N: 1}, {Kind: wire.Agent, ID: "t1", Account: "d", Src: "run", N: 2}, {Kind: wire.Text, Text: "On it.", Src: "run", N: 3}}
	p.app(batch...)
	p.app(batch...)
	p.app(first) // the computer did not hear that this is stored
	p.app(wire.Event{Kind: wire.Agent, ID: "t1", Account: "d"})
	list := p.rows()
	if len(list) != 1 || !list[0].OK || !list[0].Auto || list[0].By != "Workmate" || list[0].Src != "run:row" || list[0].N != 2 || list[0].Before+list[0].After != 0 {
		t.Fatalf("%+v", list)
	}
	with(t, "the row", list[0].Text, "- the colour: “Call it *plum*.”\n", "2 of your messages came along.")
	evs, _ := p.srv.store.Events(p.id, 0, 0, 100)
	if i := slices.IndexFunc(evs, func(ev wire.Event) bool { return ev.Kind == wire.Compacted }); evs[i-1].Kind != wire.Agent || evs[i+1].Text != "On it." {
		t.Error("it is not right behind the step that begins the conversation")
	}
	if x := p.srv.store.Kept(p.id); x.At != 0 || len(visible(list)) != 1 {
		t.Error("the page does not get it")
	}

	// The computer of the server stopped just when it wrote: the step is there, and its row
	// is not.
	file := filepath.Join(p.dir, "sessions", p.id+".jsonl")
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, b[:strings.Index(string(b), `"src":"run:row"`)], 0o600); err != nil {
		t.Fatal(err)
	}
	p.reopen()
	if len(p.rows()) != 0 {
		t.Fatal("it is still there")
	}
	p.app(batch...)
	p.app(batch...)
	if list := p.rows(); len(list) != 1 || !strings.Contains(list[0].Text, "plum") {
		t.Errorf("after a crash: %+v", list)
	}
	// An old step that comes once more begins nothing.
	p.app(wire.Event{Kind: wire.Done, Src: "run", N: 9})
	p.turn(p.send(at("c", "big", "back")), "t2", wire.Event{Kind: wire.Done})
	p.app(batch...)
	if n := len(p.rows()); n != 2 {
		t.Errorf("%d rows", n)
	}

	// Not in the diagnosis: no model made it.
	w, req := httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil)
	req.SetPathValue("id", p.id)
	p.srv.diagnostics(w, req, caller{})
	if w.Code != 200 || strings.Contains(w.Body.String(), "compacted") {
		t.Errorf("%d %s", w.Code, w.Body)
	}

	text := rowText(store.Kept{}, recalled{along: 3, left: 31})
	if text != "No decision and no state was kept.\n\n3 of your messages came along, and 31 older ones from which nothing was kept did not fit." {
		t.Error(text)
	}
	kept := store.Kept{State: strings.Repeat("s", maxState), At: 1}
	for i := range maxDecisions {
		kept.Decisions = append(kept.Decisions, wire.Decision{ID: "d", About: "x", Words: strings.Repeat("w", 200), Seq: int64(i)})
	}
	if text := rowText(kept, recalled{}); len(text) > maxRow || !strings.HasSuffix(text, "All of it is under What it remembers.") || !strings.Contains(text, " older ones\n") {
		t.Errorf("%d bytes: %s", len(text), text[len(text)-200:])
	}
}

// An ordinary session gets what it got, a lead its state in the place of its list, and neither has a row.
func TestOnlyACoordinatorBeginsThisWay(t *testing.T) {
	for _, role := range []string{wire.Lead, ""} {
		p := newMover(t)
		p.id = p.session(wire.Session{Title: "goal", Role: role, Account: "c", Model: "big"}, "THE GOAL")
		p.got()
		p.add(wire.Event{Kind: wire.Agent, ID: "t0", Account: "c"}, said("Fine."), wire.Event{Kind: wire.Tasks, Tasks: []wire.Task{{Text: "one", State: wire.TaskStates[0]}}}, wire.Event{Kind: wire.Done})
		c := p.send(at("d", "big", "go on"))
		if role == wire.Lead {
			with(t, "a lead", c.History, "Steps, 0 of 1 done:\n- ["+wire.TaskStates[0]+"] one", "Assistant: Fine.")
			lacks(t, "a lead", c.History, "Your list of tasks")
		} else if want := "User: THE GOAL\n\nAssistant: Fine.\n\nYour list of tasks:\n1. [" + wire.TaskStates[0] + "] one\n"; c.History != want {
			t.Errorf("%q: %q", role, c.History)
		}
		if p.turn(c, "t1"); len(p.rows()) != 0 {
			t.Errorf("%q has a row", role)
		}
	}
	// Nor is there anything before the very first message.
	p := newPast(t, false)
	p.join()
	if c := p.deliver(p.srv.store.Pending(p.id)); c.History != "" {
		t.Errorf("%q", c.History)
	}
}

// A person can always read back to the first message.
func TestAllMessagesCanBeReadBack(t *testing.T) {
	p := newMover(t)
	want := []string{"the first message"}
	p.got()
	p.app(wire.Event{Kind: wire.Agent, ID: "t", Account: "c"}, wire.Event{Kind: wire.Done})
	for i := range 3 {
		for j := range 90 {
			text := fmt.Sprintf("message %d of %d %s", j, i, strings.Repeat("é", j))
			c := p.send(at([]string{"d", "c", "d"}[i], "big", text))
			p.turn(c, fmt.Sprint("t", i), said("on "+text), wire.Event{Kind: wire.Done})
			want = append(want, text, "on "+text)
		}
	}
	got, rows, before := []string{}, 0, int64(0)
	for range 100 {
		w, req := httptest.NewRecorder(), httptest.NewRequest("GET", fmt.Sprintf("/?own=1&before=%d", before), nil)
		req.SetPathValue("id", p.id)
		p.srv.events(w, req, caller{})
		var page struct {
			Events []wire.Event
			First  int64
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		here := []string{}
		for _, ev := range page.Events {
			if ev.Kind == wire.Compacted {
				rows++
			} else if ev.Kind == wire.User || ev.Kind == wire.Text {
				here = append(here, ev.Text)
			}
		}
		got = append(here, got...)
		if before = page.First; before <= 1 {
			break
		}
	}
	if !slices.Equal(got, want) || rows != 3 {
		t.Errorf("%d of %d messages, and %d rows", len(got), len(want), rows)
	}
}

// Without words and number look_back gives all that is kept, and with open the user's
// own words are read whole, from the oldest on.
func TestLookingBackAtWhatIsKept(t *testing.T) {
	p := newMover(t)
	big := ""
	for i := 0; len(big) < 40_000; i++ {
		big += fmt.Sprintf("€%d ", i)
	}
	want := []string{"the first message", big}
	p.add(user(big))
	for i := range 60 {
		text := fmt.Sprintf("open %d %s", i, strings.Repeat("w", 500))
		p.add(said("What now?"), user(text))
		want = append(want, text)
	}
	p.add(user("Use blue. "))
	p.got()
	p.decide("the colour", "Use blue")
	p.ask(wire.SupervisorAsk{Do: "state", Text: "At rest."})
	got := p.back(wire.SupervisorAsk{})
	with(t, "kept", got, "about the colour:\nUse blue.\n\n", "At rest.", "open 59 ", "older messages of the user from which nothing was kept are not here")
	lacks(t, "kept", got, "[d1]")
	if len(got) > maxKept {
		t.Errorf("%d bytes", len(got))
	}
	all, q := "", wire.SupervisorAsk{Open: true}
	texts := map[string]string{}
	for range 50 {
		page := p.back(q)
		if len(page) > maxRead {
			t.Fatalf("%d bytes", len(page))
		}
		all += page
		list := backHead.FindAllStringSubmatchIndex(page, -1)
		for i, m := range list {
			end := strings.LastIndex(page, "\n\n")
			if i+1 < len(list) {
				end = list[i+1][0] - 2
			}
			texts[page[m[2]:m[3]]] += page[m[1]:end]
		}
		last := page[strings.LastIndex(page, "\n")+1:]
		if last == "That is the end." {
			break
		}
		q.From, q.Skip = 0, 0
		if i := strings.Index(last, "o on with open and from "); i < 0 {
			t.Fatalf("it does not say how to go on: %q", last)
		} else if n, _ := fmt.Sscanf(last[i:], "o on with open and from %d and skip %d.", &q.From, &q.Skip); n == 0 {
			t.Fatal(last)
		}
	}
	if len(texts) != len(want) {
		t.Errorf("%d messages and not %d", len(texts), len(want))
	}
	for _, x := range want {
		if n := 0; true {
			for _, y := range texts {
				if y == x || strings.HasSuffix(y, "(just before this you said: What now?)\n"+x) {
					n++
				}
			}
			if n != 1 {
				t.Errorf("%.40q is there %d times", x, n)
			}
		}
	}
	if got := p.ask(wire.SupervisorAsk{Do: "back", Open: true, Find: "x"}); !strings.HasPrefix(got, "no: open goes alone") {
		t.Error(got)
	}
	p = newMover(t)
	p.got()
	p.decide("x", "the first message")
	if got := p.back(wire.SupervisorAsk{Open: true}); got != "There is nothing of the user from which nothing was kept." {
		t.Error(got)
	}
}

// What an own model heard of a private session stays there, also in a new conversation
// with an outside model.
func TestWhatStaysPrivateInANewConversation(t *testing.T) {
	p := newMover(t)
	home := p.session(wire.Session{Title: "SECRET", Account: "o", Own: true, Parent: p.id}, "x")
	own := func(ev wire.Event) wire.Event { ev.Own, ev.Account = true, "o"; return ev }
	p.turn(p.send(own(at("o", "big", "now at home"))), "t0")
	p.add(wire.Event{Kind: wire.Ask, ID: "q", Tool: "Sessions", Text: "Message SECRET"}, wire.Event{Kind: wire.Answer, ID: "q", By: "phone"},
		wire.Event{Kind: wire.Ask, ID: "r", Tool: "Merge", Text: "shop#12"}, wire.Event{Kind: wire.Answer, ID: "r", By: "phone"},
		wire.Event{Kind: wire.Tool, ID: "x", Tool: "mcp__workmate__read_session", Detail: "SECRET"}, wire.Event{Kind: wire.Done})
	p.add(own(wire.Event{Kind: wire.User, From: home, About: 2, By: "Workmate", Text: "SECRET ended", Model: "big"}))
	p.got()
	p.add(wire.Event{Kind: wire.Agent, ID: "t1", Account: "x"}, wire.Event{Kind: wire.Done})
	c := p.send(at("d", "big", "go on"))
	lacks(t, "outside", c.History, "SECRET")
	with(t, "outside", c.History, "now at home", "refused by the user: Merge shop#12", "refused by the user: Sessions (not told for what", "\"(on a local model)\"")
	outside := p.srv.store.Pending(p.id)
	c = p.send(own(at("o", "big", "home again")))
	with(t, "at home", c.History, "Message SECRET", "SECRET ended", "\"SECRET\"")
	// The one before it is still for the outside model.
	lacks(t, "outside, once more", p.again(outside).History, "SECRET")
}
