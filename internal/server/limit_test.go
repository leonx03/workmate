package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// tide is a pier where the test turns the clock, and where accounts have limits. No
// account here is a real one.
type tide struct {
	*pier
	at time.Time
}

// newTide has two accounts of one kind that may work in a folder, one of another kind and
// an own model. The first one is almost used up, for two hours more.
func newTide(t *testing.T) *tide {
	t.Helper()
	p := &tide{pier: newPier(t), at: time.Now().Truncate(time.Second)}
	p.clock()
	h := &p.l.hello
	h.Accounts = append(h.Accounts, wire.Account{ID: "e", Kind: wire.OpenAI, SignedIn: true, Models: []wire.Model{{ID: "m"}}}, wire.Account{ID: "o", Kind: wire.Own, SignedIn: true, Models: []wire.Model{{ID: "m"}}})
	for _, id := range []string{"e", "o"} {
		h.Rights[0].Who[id] = wire.Rule{Use: wire.Yes, Push: wire.Yes}
	}
	p.used("c", "five_hour", 95, 2*time.Hour)
	p.used("d", "five_hour", 10, 3*time.Hour)
	return p
}

func (p *tide) clock() { p.s.limits.now = func() time.Time { return p.at } }

// account changes what the app last told of an account.
func (p *tide) account(id string, change func(*wire.Account)) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	for i := range p.l.hello.Accounts {
		if a := &p.l.hello.Accounts[i]; a.ID == id {
			change(a)
		}
	}
}

// used is a look at one limit of an account, that starts again after some time.
func (p *tide) used(id, limit string, percent float64, resets time.Duration) {
	p.account(id, func(a *wire.Account) {
		a.Checked = p.at.UnixMilli()
		a.Limits = append(slices.DeleteFunc(slices.Clone(a.Limits), func(l wire.Limit) bool { return l.Name == limit }), wire.Limit{Name: limit, Used: percent, Resets: p.at.Add(resets).UTC().Format(time.RFC3339)})
	})
}

func (p *tide) may(id, level string) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	f := rights.Find(p.l.hello.Rights, "/w")
	r := f.Who[id]
	r.Use = level
	f.Who[id] = r
}

// news is the app that tells of its accounts again.
func (p *tide) news() {
	p.t.Helper()
	p.s.mu.Lock()
	list := slices.Clone(p.l.hello.Accounts)
	p.s.mu.Unlock()
	p.must("pc", "POST", "/api/app/accounts", list)
}

// later turns the clock, and looks as each minute.
func (p *tide) later(by time.Duration) {
	p.at = p.at.Add(by)
	p.s.minute()
}

// works begins a session that is at work, and forgets the message with which it began.
func (p *tide) works(account string, auto bool) string {
	p.t.Helper()
	id, _, err := p.s.store.Create(wire.Session{Title: "T", Computer: p.pc, Place: wire.Direct, Folder: "/w", Account: account, Model: "m", Auto: auto, Own: account == "o"}, "the work", "me")
	if err != nil {
		p.t.Fatal(err)
	}
	p.takes(id)
	p.happen(id, wire.Event{Kind: wire.Agent, ID: "talk-" + id, Account: account}, wire.Event{Kind: wire.Text, Text: "half of it"})
	p.got()
	return id
}

// limit ends the turn of a session on a limit.
func (p *tide) limit(id string) {
	p.t.Helper()
	p.takes(id)
	p.happen(id, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, wire.Event{Kind: wire.Done, Text: hitLimit})
}

// got gives the messages that the app got since the last time.
func (p *tide) got() (list []wire.Command) {
	for len(p.l.out) > 0 {
		if c := <-p.l.out; c.Type == wire.User {
			list = append(list, c)
		}
	}
	return list
}

// to holds the messages that the app got since the last time to these accounts.
func (p *tide) to(what string, accounts ...string) []wire.Command {
	p.t.Helper()
	list, is := p.got(), []string{}
	for _, c := range list {
		is = append(is, c.Account)
	}
	if slices.Sort(is); !slices.Equal(is, accounts) {
		p.t.Errorf("%s: messages went to %q, not to %q", what, is, accounts)
	}
	return list
}

// waits holds a session to a wait: for how long, or why it does not go on by itself.
func (p *tide) waits(what, id string, in time.Duration, why string) {
	p.t.Helper()
	x := p.session(id)
	if x.Limit == nil || x.State != wire.Failed || x.Limit.Why != why {
		p.t.Errorf("%s: %s %+v", what, x.State, x.Limit)
	} else if off := time.UnixMilli(x.Limit.Goes).Sub(p.at) - in; why == "" && off.Abs() > 2*time.Second {
		p.t.Errorf("%s: it goes on in %s", what, off+in)
	}
	if need := need(x, 0, hush{}, false, false); (need != nil) != (why != "" || in > wire.LongWait) {
		p.t.Errorf("%s: it needs %+v", what, need)
	}
}

// restart is a new server with what is on disk.
func (p *tide) restart() {
	p.t.Helper()
	p.off()
	p.s.Close()
	s, err := New(p.s.opt)
	if err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(s.Close)
	p.s = s
	p.clock()
}

// links is a computer that comes back.
func (p *tide) links() {
	p.s.mu.Lock()
	p.s.computers[p.pc] = p.l
	p.s.mu.Unlock()
	p.s.lookLimits(p.pc)
	p.on()
}

const twoHours = 2*time.Hour + limitGrace

// Without a linked folder a turn goes on too, but only with an account that a person chose
// for that, also with a linked folder around it where another one may work.
func TestALimitWithoutAFolder(t *testing.T) {
	for name, x := range map[string]struct {
		around bool // the home folder is linked, with a yes for both
		chosen []string
		later  []string // who may once its time has come
		at     string   // it goes on at once with this one
		then   string   // or later
	}{
		"nothing around it":                    {chosen: []string{"c", "d"}, then: "c"}, // nobody knows whether another one would ask
		"nothing around it, and one is chosen": {chosen: []string{"c"}, then: "c"},
		"a folder around it":                   {around: true, chosen: []string{"c", "d"}, at: "d"},
		"a folder around it, and one chosen":   {around: true, chosen: []string{"c"}, then: "c"},
		"it was taken out meanwhile":           {around: true, chosen: []string{"c"}, later: []string{"o"}},
		"it was switched off meanwhile":        {chosen: []string{"c"}, later: []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			p := newTide(t)
			home := "/home/me"
			set := func(ids []string) {
				p.s.mu.Lock()
				defer p.s.mu.Unlock()
				p.l.hello.Apart = &wire.Apart{In: home + "/workmate-sessions", Accounts: ids}
			}
			set(x.chosen)
			if x.around {
				p.s.mu.Lock()
				p.l.hello.Rights = append(p.l.hello.Rights, wire.Folder{Path: home, Direct: true, Who: map[string]wire.Rule{"c": rights.Default, "d": rights.Default}})
				p.s.mu.Unlock()
			}
			id, _, err := p.s.store.Create(wire.Session{Title: "T", Computer: p.pc, Place: wire.Direct, Apart: true, Folder: home + "/workmate-sessions/abcdefgh", Account: "c", Model: "m", Auto: true}, "the work", "me")
			if err != nil {
				t.Fatal(err)
			}
			p.takes(id)
			p.happen(id, wire.Event{Kind: wire.Agent, ID: "talk", Account: "c"}, wire.Event{Kind: wire.Text, Text: "half of it"})
			p.limit(id)
			if y := p.session(id); x.at != "" && (y.Limit != nil || y.Account != x.at) || x.at == "" && (y.Limit == nil || y.Account != "c") {
				t.Fatalf("at once: %+v", y)
			}
			if x.at != "" {
				return
			}
			if x.later != nil {
				set(x.later)
			}
			p.later(twoHours + time.Minute)
			switch y := p.session(id); {
			case y.Account != "c":
				t.Errorf("it went to %s", y.Account)
			case x.then != "" && y.Limit != nil:
				t.Errorf("it does not go on: %+v", y.Limit)
			case x.then == "" && (y.Limit == nil || y.Limit.Why != wire.LimitBarred):
				t.Errorf("nobody may, and it says %+v", y.Limit)
			}
		})
	}
}

func TestALimitMovesOrWaits(t *testing.T) {
	for name, x := range map[string]struct {
		fixed bool
		own   string // the account, if it is not the first one
		do    func(p *tide)
		to    string // it goes on at once with this one
		in    time.Duration
		why   string
		none  bool // nothing waits
	}{
		"another account with room":   {to: "d"},
		"none":                        {do: func(p *tide) { p.used("d", "five_hour", 100, time.Hour) }, in: time.Hour + limitGrace},
		"the other is free later":     {do: func(p *tide) { p.used("d", "five_hour", 100, 5*time.Hour) }, in: twoHours},
		"one that asks first":         {do: func(p *tide) { p.may("d", wire.Asks) }, in: twoHours},
		"one that may not work there": {do: func(p *tide) { p.may("d", wire.No) }, in: twoHours},
		"one that is signed out":      {do: func(p *tide) { p.account("d", func(a *wire.Account) { a.SignedIn = false }) }, in: twoHours},
		"one without this model":      {do: func(p *tide) { p.account("d", func(a *wire.Account) { a.Models = nil }) }, in: twoHours},
		"another kind":                {do: func(p *tide) { p.account("d", func(a *wire.Account) { a.Kind = wire.OpenAI }) }, in: twoHours},
		"its own one asks first":      {do: func(p *tide) { p.may("c", wire.Asks); p.may("d", wire.No) }, in: twoHours},
		"an own model":                {own: "o", none: true},
		"an own model that was fixed": {own: "o", fixed: true, none: true},
		"a fixed account":             {fixed: true, in: twoHours},
		"the week": {do: func(p *tide) {
			p.used("d", "five_hour", 100, 100*time.Hour)
			p.used("c", "seven_day", 100, 50*time.Hour)
		}, in: 50*time.Hour + limitGrace},
		"the week, with a fixed account":    {fixed: true, do: func(p *tide) { p.used("c", "seven_day", 100, 50*time.Hour) }, in: 50*time.Hour + limitGrace},
		"the week of other models":          {fixed: true, do: func(p *tide) { p.used("c", "seven_day_opus", 100, 50*time.Hour) }, in: twoHours},
		"nobody knows until when":           {fixed: true, do: func(p *tide) { p.account("c", func(a *wire.Account) { a.Limits = nil }) }, why: wire.LimitUnknown},
		"not known, but the other has room": {do: func(p *tide) { p.account("c", func(a *wire.Account) { a.Limits = nil }) }, to: "d"},
		"an older app that knows no rights": {do: func(p *tide) { p.l.hello.Rights = nil }, in: twoHours},
	} {
		t.Run(name, func(t *testing.T) {
			p := newTide(t)
			if x.do != nil {
				x.do(p)
			}
			own := x.own
			if own == "" {
				own = "c"
			}
			id := p.works(own, !x.fixed)
			p.limit(id)
			switch {
			case x.none:
				p.to("at once")
				if y := p.session(id); y.Limit != nil || y.State != wire.Failed {
					t.Errorf("%+v", y)
				}
				p.later(200 * time.Hour)
				p.to("later")
				return
			case x.to != "":
				list := p.to("at once", x.to)
				if y := p.session(id); y.Account != x.to || !y.Auto || y.State != wire.Running || y.Limit != nil {
					t.Errorf("%+v", y)
				}
				if c := list[0]; !c.On || c.Agent != "" || !strings.Contains(c.History, "half of it") || !strings.Contains(c.Text, "another account") {
					t.Errorf("it gets %+v", c)
				}
				return
			}
			p.waits("at the end", id, x.in, x.why)
			p.news()
			p.later(time.Minute)
			p.to("a minute later")
			if x.why != "" {
				p.later(30 * time.Hour)
				p.to("never by itself")
				p.waits("much later", id, 0, x.why)
				return
			}
			p.later(x.in - 2*time.Minute)
			p.to("just before its time")
			p.later(time.Minute)
			p.to("in time", p.session(id).Account)
			p.later(time.Hour)
			p.news()
			p.to("once")
		})
	}
}

func TestALimitDividesTheWork(t *testing.T) {
	p := newTide(t)
	more := wire.Account{ID: "f", Kind: wire.Claude, SignedIn: true, Models: []wire.Model{{ID: "m"}}}
	p.l.hello.Accounts = append(p.l.hello.Accounts, more)
	p.l.hello.Rights[0].Who["f"] = wire.Rule{Use: wire.Yes}
	p.used("f", "five_hour", 10, 3*time.Hour)
	a, b := p.works("c", true), p.works("c", true)
	p.limit(a)
	p.limit(b)
	p.to("two that stop together", "d", "f")

	// And if both wait, the news of one account lets both go, each once.
	p = newTide(t)
	p.used("d", "five_hour", 100, time.Hour)
	a, b = p.works("c", true), p.works("c", true)
	p.limit(a)
	p.limit(b)
	p.to("both wait")
	p.used("d", "five_hour", 1, 5*time.Hour)
	var all sync.WaitGroup
	for range 4 { // news, a computer that links and the minute, all at once
		all.Go(p.news)
		all.Go(func() { p.s.lookLimits(p.pc) })
		all.Go(func() { p.s.minute() })
	}
	all.Wait()
	p.to("all at once", "d", "d")
}

// Without a known time nothing goes to that account, until a look tells it, or a turn on
// it ends well.
func TestALimitThatNobodyKnows(t *testing.T) {
	begin := func() (*tide, string) {
		p := newTide(t)
		p.account("c", func(a *wire.Account) { a.Limits = nil })
		id := p.works("c", false)
		p.limit(id)
		p.waits("nobody knows it", id, 0, wire.LimitUnknown)
		return p, id
	}
	p, id := begin()
	p.later(10 * time.Minute)
	p.used("c", "five_hour", 100, time.Hour)
	p.news()
	p.waits("a look tells it", id, time.Hour+limitGrace, "")
	p.later(time.Hour + time.Minute)
	p.to("before that")
	p.later(time.Minute)
	p.to("after that", "c")

	p, id = begin()
	p.later(2 * time.Minute)
	p.used("c", "five_hour", 1, 5*time.Hour)
	p.news()
	p.to("room so soon can be an old number")
	p.waits("", id, 0, wire.LimitUnknown)
	p.later(guess)
	p.to("a look after the turn shows that it started again", "c")

	p, _ = begin()
	other := p.works("c", false)
	p.happen(other, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, wire.Event{Kind: wire.Done})
	p.to("another turn on it ended well", "c")
}

// The rights at the moment itself count, and not those when it began to wait.
func TestALimitGivesNoRights(t *testing.T) {
	for name, do := range map[string]func(p *tide){
		"it may not work there": func(p *tide) { p.may("c", wire.No) },
		"it is signed out":      func(p *tide) { p.account("c", func(a *wire.Account) { a.SignedIn = false }) },
		"the model is gone":     func(p *tide) { p.account("c", func(a *wire.Account) { a.Models = nil }) },
		"the account is gone":   func(p *tide) { p.l.hello.Accounts = p.l.hello.Accounts[1:] },
		"the folder is gone":    func(p *tide) { p.l.hello.Rights = p.l.hello.Rights[2:] },
	} {
		p := newTide(t)
		id := p.works("c", false)
		p.limit(id)
		do(p)
		p.later(time.Hour)
		p.waits(name+", halfway", id, time.Hour+limitGrace, "")
		p.later(2 * time.Hour)
		p.to(name)
		p.waits(name, id, 0, wire.LimitBarred)
		if code, _ := p.do("phone", "POST", "/api/sessions/"+id+"/go-on", nil); code != http.StatusConflict {
			t.Errorf("%s: a person lets it go on: %d", name, code)
		}
		p.to(name)
	}
	// What passes is not the end: once it is over, the turn goes on by itself, and once.
	for name, x := range map[string]struct{ do, undo func(p *tide) }{
		"the folder": {func(p *tide) { p.folders(p.l.hello.Rights[2:]) }, func(p *tide) { p.folders(p.rights()) }},
		"the rights": {func(p *tide) { p.folders(p.rights("c")) }, func(p *tide) { p.folders(p.rights()) }},
		"the sign-in": {func(p *tide) { p.account("c", func(a *wire.Account) { a.SignedIn = false }) },
			func(p *tide) { p.account("c", func(a *wire.Account) { a.SignedIn = true }); p.news() }},
	} {
		p := newTide(t)
		id := p.works("c", false)
		p.limit(id)
		x.do(p)
		p.later(3 * time.Hour)
		p.waits(name, id, 0, wire.LimitBarred)
		p.restart()
		p.links()
		p.waits(name+", after a restart", id, 0, wire.LimitBarred)
		p.to(name)
		x.undo(p)
		p.to(name+" is back", "c")
		x.undo(p)
		p.news()
		p.s.minute()
		p.to(name + " is back, once")
	}
	// Another one that may work there only now takes over, and one that may not any more does not.
	p := newTide(t)
	p.may("d", wire.Asks)
	id := p.works("c", true)
	p.limit(id)
	p.waits("both cannot", id, twoHours, "")
	p.may("d", wire.Yes)
	p.later(time.Minute)
	p.to("the other may now", "d")
}

// What was open in an earlier turn needs a person, also if the last one had nothing open.
// And a turn that ended on a limit is not forgotten if the message behind it ends well.
func TestALimitWithAMessageBehindIt(t *testing.T) {
	for _, open := range []bool{false, true} {
		for _, well := range []bool{false, true} {
			p := newTide(t)
			boss := p.gives("", wire.Coordinator, "d")
			id := p.gives(boss, "", "c")
			p.ends(boss)
			if open {
				p.happen(id, wire.Event{Kind: wire.Tool, ID: "t", Tool: "Bash", Text: "make"})
			}
			p.write(id, "second")
			p.happen(id, wire.Event{Kind: wire.Done, Text: hitLimit})
			p.takes(id)
			p.got()
			if well {
				p.happen(id, wire.Event{Kind: wire.Text, Text: "that is done"}, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, wire.Event{Kind: wire.Done})
			} else {
				p.happen(id, wire.Event{Kind: wire.Done, Text: hitLimit})
			}
			what := fmt.Sprintf("open %v, well %v", open, well)
			switch {
			case open:
				p.waits(what, id, 0, wire.LimitOpen)
				if x := p.row(id); x.Need == nil || x.Need.Kind != wire.NeedStuck {
					t.Errorf("%s: nobody sees it: %+v", what, x.Need)
				}
				p.later(3 * time.Hour)
				p.links()
				for _, c := range p.got() {
					if c.Session == id {
						t.Errorf("%s: it goes on by itself: %+v", what, c)
					}
				}
				p.must("phone", "POST", "/api/sessions/"+id+"/go-on", nil)
			case !well:
				p.waits(what, id, twoHours, "")
				p.to(what)
				p.later(twoHours)
			}
			list := p.to(what, "c")
			if len(list) == 1 && strings.Contains(list[0].Text, "do not simply run it again") != open {
				t.Errorf("%s: it hears %s", what, list[0].Text)
			}
			p.later(time.Hour)
			p.links()
			p.to(what + ", once")
			p.ends(id)
			for _, c := range p.got() {
				if c.Session == id {
					t.Errorf("%s: again: %+v", what, c)
				}
			}
		}
	}
}

// spends says that a turn of somebody else on an account ended on its limit.
func (p *tide) spends(id string) { p.s.hitLimit(seat{p.pc, id}, "m", hitLimit, p.at) }

// updating puts an update in place that holds the computer.
func (p *tide) updating(ended map[string][]string) {
	p.s.updates.mu.Lock()
	defer p.s.updates.mu.Unlock()
	p.s.updates.now = update{ID: "u", Computer: p.pc, Phase: wire.UpdateHolding, Ended: ended}
}

// updated ends that. No session holds it up.
func (p *tide) updated() {
	p.t.Helper()
	if !p.s.endUpdate("u", wire.UpdateOff, "a test") || p.s.updates.get().active() {
		p.t.Fatal("the update does not end")
	}
}

// Where Workmate itself lets something go on, it looks at the account too. What cannot go
// waits as after a limit, with all that the agent has to hear.
func TestWorkmateWaitsForALimitToo(t *testing.T) {
	const note = "These did not run: x"
	parked := wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Detail: note}
	for name, x := range map[string]struct {
		do   func(p *tide, id string)
		has  string
		more func(p *tide, id string) // after the update
	}{
		"parked after the update was over": {do: func(p *tide, id string) { p.happen(id, parked) }, has: note},
		"the end of an update": {do: func(p *tide, id string) {
			p.updating(nil)
			p.happen(id, parked)
			p.updated()
		}, has: note},
		"the last answer": {do: func(p *tide, id string) {
			p.happen(id, wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash", Text: "make it"}, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Asks: []string{"q"}})
			p.to("while it asks")
			p.must("phone", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": "q", "ok": true})
		}, has: "- Bash: make it"},
		"what was ended for it, at rest": {do: func(p *tide, id string) {
			p.happen(id, wire.Event{Kind: wire.Done})
			p.updating(map[string][]string{id: {"serve"}})
			p.updated()
		}, has: "- serve"},
	} {
		for how, y := range map[string]struct {
			auto bool
			look func(p *tide)
			in   time.Duration
			why  string
			on   func(p *tide)
			to   string
		}{
			"another has room": {auto: true, to: "d"},
			"a fixed account":  {in: twoHours, on: func(p *tide) { p.later(twoHours) }, to: "c"},
			"for long":         {look: func(p *tide) { p.used("c", "seven_day", 100, 50*time.Hour) }, in: 50*time.Hour + limitGrace, on: func(p *tide) { p.later(51 * time.Hour) }, to: "c"},
			"nobody knows for how": {look: func(p *tide) { p.account("c", func(a *wire.Account) { a.Limits = nil }) }, why: wire.LimitUnknown, on: func(p *tide) {
				p.later(2 * time.Hour)
				p.used("c", "five_hour", 1, 5*time.Hour)
				p.news()
			}, to: "c"},
		} {
			t.Run(name+", "+how, func(t *testing.T) {
				p := newTide(t)
				if y.look != nil {
					y.look(p)
				}
				id := p.works("c", y.auto)
				p.spends("c")
				x.do(p, id)
				what := how
				if y.on != nil {
					p.to(what)
					p.waits(what, id, y.in, y.why)
					if z := p.session(id); !z.Limit.Held || z.Parked || z.Cut {
						t.Errorf("%+v", z)
					}
					if z := p.row(id); (z.Need != nil) != (y.why != "" || y.in > wire.LongWait) {
						t.Errorf("it needs %+v", z.Need)
					}
					p.news()
					p.restart()
					p.links()
					p.to(what + ", after a restart")
					p.waits(what, id, y.in, y.why)
					y.on(p)
				}
				list := p.to(what+", with room", y.to)
				if len(list) == 1 && (!strings.Contains(list[0].Text, x.has) || strings.Contains(list[0].Text, "another account") != y.auto || list[0].Text == "") {
					t.Errorf("it hears: %s", list[0].Text)
				}
				p.news()
				p.s.minute()
				p.links()
				p.to(what + ", once")
				p.ends(id)
				p.news()
				p.to(what + ", at the end")
				if z := p.session(id); z.State != wire.Idle || z.Limit != nil {
					t.Errorf("%+v", z)
				}
			})
		}
	}
}

// A message of a person goes also to an account that is used up. What Workmate had to say
// comes after that, and is not lost.
func TestAPersonWritesDuringAnUpdateAndALimit(t *testing.T) {
	for _, well := range []bool{false, true} {
		for what, do := range map[string]func(p *tide, id string){
			"it was parked": func(p *tide, id string) {
				p.updating(nil)
				p.happen(id, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Detail: "note: serve"})
				p.write(id, "second")
				p.to("during the update")
				p.updated()
			},
			"it waited already": func(p *tide, id string) {
				p.happen(id, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Detail: "note: serve"})
				p.write(id, "second")
			},
			"it went on with its work": func(p *tide, id string) {
				p.updating(map[string][]string{id: {"note: serve"}})
				p.updated()
				p.to("while it works")
				p.happen(id, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{}}, wire.Event{Kind: wire.Done})
				p.to("at the end of its turn")
				p.waits("at the end of its turn", id, twoHours, "")
				p.write(id, "second")
			},
		} {
			p := newTide(t)
			id := p.works("c", false)
			p.spends("c")
			do(p, id)
			if list := p.to(what, "c"); len(list) == 1 && !strings.HasSuffix(list[0].Text, "second") {
				t.Errorf("%s: %s", what, list[0].Text)
			}
			if well { // a person can have bought more
				p.takes(id)
				p.happen(id, wire.Event{Kind: wire.Text, Text: "ok"}, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, wire.Event{Kind: wire.Done, At: p.at.Add(time.Second).UnixMilli()})
			} else {
				p.limit(id)
				p.to(what + ", on the limit")
				p.waits(what, id, twoHours, "")
				p.later(twoHours)
			}
			list := p.to(what+", after it", "c")
			if well && len(list) == 1 && !strings.Contains(list[0].Text, "note: serve") {
				t.Errorf("%s: it does not hear of the update: %s", what, list[0].Text)
			}
			p.takes(id)
			p.happen(id, wire.Event{Kind: wire.Text, Text: "ok"}, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, wire.Event{Kind: wire.Done, At: p.at.Add(time.Second).UnixMilli()})
			if !well && what != "it was parked" {
				if list = p.to(what+", at last", "c"); len(list) == 1 && !strings.Contains(list[0].Text, "note: serve") {
					t.Errorf("%s: it does not hear of the update: %s", what, list[0].Text)
				}
				p.takes(id)
				p.happen(id, wire.Event{Kind: wire.Text, Text: "ok"}, wire.Event{Kind: wire.Done})
			}
			p.news()
			p.to(what + ", at the end")
			if z := p.session(id); z.State != wire.Idle || z.Limit != nil {
				t.Errorf("%s: %+v", what, z)
			}
		}
	}
}

// An update between the Go on of a person and the first step of the agent: something was
// open, and no agent looked at it yet. So a person has to do that again.
func TestAnUpdateAfterALimitWithSomethingOpen(t *testing.T) {
	p := newTide(t)
	id := p.works("c", false)
	p.happen(id, wire.Event{Kind: wire.Tool, ID: "t", Tool: "Bash", Text: "make"})
	p.limit(id)
	p.later(3 * time.Hour)
	p.must("phone", "POST", "/api/sessions/"+id+"/go-on", nil)
	p.takes(id)
	p.to("a person lets it go on", "c")
	p.happen(id, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Detail: "note"})
	p.to("after the update")
	p.waits("after the update", id, 0, wire.LimitOpen)
	p.must("phone", "POST", "/api/sessions/"+id+"/go-on", nil)
	if list := p.to("once more", "c"); len(list) == 1 && (!strings.Contains(list[0].Text, "do not simply run it again") || !strings.Contains(list[0].Text, "note")) {
		t.Errorf("it hears: %s", list[0].Text)
	}
	p.ends(id)
	p.to("at the end")
}

// An app that started anew does not know its turns any more. What goes on by itself then
// waits too if the account is used up.
func TestAStartOfTheAppWithALimit(t *testing.T) {
	for _, used := range []bool{false, true} {
		n := newNet(t)
		pc := n.join("pc", "key")
		n.join("phone", "")
		hello := wire.Hello{Run: "r1", Folders: []string{"/w"}, Accounts: []wire.Account{{ID: "c", Kind: wire.Claude, SignedIn: true, Models: []wire.Model{{ID: "big"}}, Limits: hours(95, 2*time.Hour)}}}
		_, cut := n.connect("pc", "key", hello)
		id := n.begin(pc, "/w", "c", "big", "")
		n.happen(id, wire.Event{Kind: wire.Got, OK: true, ID: wire.User + ":" + n.srv.store.Pending(id)[0].ID}, wire.Event{Kind: wire.Text, Text: "half of it"})
		if used {
			n.used(pc, "c")
		}
		was := n.srv.linkOf(pc)
		cut()
		n.connect("pc", "key", hello)
		sent := func() (list []wire.Event) {
			evs, err := n.srv.store.Events(id, 0, 0, 2000)
			if err != nil {
				t.Fatal(err)
			}
			for _, ev := range evs {
				if ev.Kind == wire.User && ev.By == wire.Self {
					list = append(list, ev)
				}
			}
			return list
		}
		for n.srv.linkOf(pc) == nil || n.srv.linkOf(pc) == was || n.session(id).Limit == nil && len(sent()) == 0 {
			time.Sleep(time.Millisecond)
		}
		if !used {
			if list := sent(); len(list) != 1 || list[0].Cut != wire.CutOff {
				t.Errorf("with room: %+v", list)
			}
			continue
		}
		if x := n.session(id); x.State != wire.Failed || !x.Limit.ByItself() || !x.Limit.Held || x.Limit.Name != "five_hour" || len(sent()) != 0 {
			t.Fatalf("%+v %+v, sent %d", x, x.Limit, len(sent()))
		}
		n.srv.mu.Lock()
		clear(n.srv.spent)
		n.srv.mu.Unlock()
		n.news(pc)
		n.news(pc)
		if list := sent(); len(list) != 1 || list[0].Cut != wire.CutLimit || list[0].Account != "c" {
			t.Errorf("with room again: %+v", list)
		}
	}
}

// rights are those of the folder of these tests, without the accounts that may do nothing.
func (p *tide) rights(without ...string) []wire.Folder {
	who := map[string]wire.Rule{}
	for _, id := range []string{"c", "d", "e", "o"} {
		if who[id] = (wire.Rule{Use: wire.Yes, Push: wire.Yes}); slices.Contains(without, id) {
			who[id] = wire.Rule{Use: wire.No}
		}
	}
	return []wire.Folder{{Path: "/w", Direct: true, Who: who}}
}

// folders is the app that tells which folders are linked, with their rights.
func (p *tide) folders(list []wire.Folder) {
	p.t.Helper()
	p.must("pc", "POST", "/api/app/folders", list)
}

// startsAnew is an app that just started and links: it did not look at its accounts yet.
func (p *tide) startsAnew() (looked []wire.Account) {
	looked = slices.Clone(p.l.hello.Accounts)
	for i := range p.l.hello.Accounts {
		a := &p.l.hello.Accounts[i]
		*a = wire.Account{ID: a.ID, Name: a.Name, Kind: a.Kind, Models: []wire.Model{}}
	}
	p.l.since = p.at
	p.links()
	return looked
}

// A computer that was off for the night: its app links before it looked at the accounts.
func TestALimitBeforeTheFirstLook(t *testing.T) {
	for _, auto := range []bool{false, true} {
		night := func() (p *tide, id string, looked []wire.Account) {
			p = newTide(t)
			p.may("d", wire.Asks)
			id = p.works("c", auto)
			p.limit(id)
			p.off()
			p.later(9 * time.Hour)
			looked = p.startsAnew()
			p.later(time.Minute)
			p.to("nothing is known yet")
			if x := p.session(id); x.Limit == nil || x.Limit.Why != "" || p.row(id).Need != nil {
				t.Fatalf("%+v", x.Limit)
			}
			return p, id, looked
		}
		look := func(p *tide, list []wire.Account, in bool) {
			for i := range list {
				list[i].Checked, list[i].Limits, list[i].SignedIn = p.at.UnixMilli(), nil, in
			}
			p.must("pc", "POST", "/api/app/accounts", list)
		}
		p, id, looked := night()
		look(p, looked, true)
		p.to("after the look", "c")
		p.news()
		p.s.minute()
		p.to("once")

		// It is really signed out, so a person has to act.
		p, id, looked = night()
		look(p, slices.Clone(looked), false)
		p.waits("signed out", id, 0, wire.LimitBarred)
		p.later(time.Hour)
		p.to("signed out")
		look(p, looked, true)
		p.news()
		p.to("signed in again", "c")

		// If no look comes at all, a person sees that.
		p, id, looked = night()
		p.later(firstLook)
		p.waits("no look", id, 0, wire.LimitBarred)
		p.to("no look")
		look(p, looked, true)
		p.to("a late look", "c")
	}
}

func TestALimitOverARestart(t *testing.T) {
	for _, off := range []bool{false, true} {
		p := newTide(t)
		id := p.works("c", false)
		if off { // also of the app
			p.off()
		}
		p.limit(id)
		p.restart()
		if off { // nobody could tell yet
			p.waits("after the restart", id, 0, wire.LimitUnknown)
		} else {
			p.waits("after the restart", id, twoHours, "")
		}
		p.later(3 * time.Hour)
		p.to("the computer is off")
		p.links()
		p.s.minute()
		p.links()
		p.to("its time passed meanwhile", "c")
		p.restart()
		p.links()
		if y := p.session(id); y.Limit != nil || y.State != wire.Running {
			t.Errorf("%+v", y)
		}
	}
	// Another session still knows that the account is used up, and not after a turn on it
	// that ended well.
	for _, well := range []bool{false, true} {
		p := newTide(t)
		first := p.works("c", false)
		p.limit(first)
		if well {
			p.at = p.at.Add(time.Second)
			p.must("phone", "POST", "/api/sessions/"+first+"/go-on", nil)
			p.takes(first)
			p.happen(first, wire.Event{Kind: wire.Turned, At: p.at.UnixMilli(), Turn: &wire.Turn{Out: 5}}, wire.Event{Kind: wire.Done, At: p.at.UnixMilli()})
		}
		p.restart()
		p.links()
		p.used("c", "five_hour", 1, 5*time.Hour)
		p.used("d", "five_hour", 90, 5*time.Hour)
		p.got()
		acc, _, err := p.s.account(p.l, "/w", wire.Direct, auto+wire.Claude, "m", "", false)
		if err != nil || (acc.ID == "c") != well {
			t.Errorf("well %v: it chooses %+v %v", well, acc, err)
		}
	}
}

// A wait holds no update up, and what goes on during one waits for the end of it.
func TestALimitDuringAnUpdate(t *testing.T) {
	for _, used := range []bool{false, true} {
		p := newTide(t)
		id := p.works("c", false)
		p.limit(id)
		p.updating(nil)
		p.later(3 * time.Hour)
		p.s.minute()
		p.to("during the update")
		if used { // meanwhile somebody else used it up again
			p.used("c", "five_hour", 100, time.Hour)
			p.updated()
			p.to("used up again")
			p.waits("used up again", id, time.Hour+limitGrace, "")
			p.later(time.Hour + limitGrace)
		} else {
			p.updated()
		}
		p.to("after it", "c")
		p.news()
		p.to("once")
	}
}

// TestAStopTakesTheDesktopToo: also of a session that waits for a limit or whose turn is over, for
// which the app hears of no Stop, and also while the app is away.
func TestAStopTakesTheDesktopToo(t *testing.T) {
	for name, stop := range map[string]func(p *tide, id string){
		"a person": func(p *tide, id string) { p.must("phone", "POST", "/api/sessions/"+id+"/stop", nil) },
		"a person while the app is away": func(p *tide, id string) {
			p.off()
			p.must("phone", "POST", "/api/sessions/"+id+"/stop", nil)
		},
		"a person, twice": func(p *tide, id string) { // the second one is for a turn that is over
			p.must("phone", "POST", "/api/sessions/"+id+"/stop", nil)
			p.s.showDesk(p.l.id, id, wire.Desktop{State: wire.DeskRest, Run: 7, Wide: true})
			p.s.desks.mu.Lock()
			delete(p.s.desks.pressed, id)
			p.s.desks.mu.Unlock()
			p.must("phone", "POST", "/api/sessions/"+id+"/stop", nil)
		},
		"the session above it": func(p *tide, id string) {
			if err := p.s.haltTurn(p.l, id, wire.Lead); err != nil {
				t.Fatal(err)
			}
		},
	} {
		p := newTide(t)
		p.l.hello.Presses = true
		p.used("d", "five_hour", 100, 4*time.Hour)
		id := p.works("c", false)
		p.limit(id)
		p.waits("it waits", id, twoHours, "")
		p.s.showDesk(p.l.id, id, wire.Desktop{State: wire.DeskRest, Run: 7, Wide: true})
		stop(p, id)
		p.s.desks.mu.Lock()
		x := p.s.desks.pressed[id]
		p.s.desks.mu.Unlock()
		if x.Text != wire.DeskStop || x.About != 7 {
			t.Errorf("%s: the app is not told: %+v", name, x)
		}
	}
}

func TestAPersonAndALimit(t *testing.T) {
	path := func(id, do string) string { return "/api/sessions/" + id + "/" + do }
	begin := func(auto bool) (*tide, string) {
		p := newTide(t)
		p.used("d", "five_hour", 100, 4*time.Hour)
		id := p.works("c", auto)
		p.limit(id)
		p.waits("it waits", id, twoHours, "")
		return p, id
	}
	after := func(p *tide, what string) {
		p.t.Helper()
		p.later(100 * time.Hour)
		p.news()
		p.to(what + ", later")
	}

	p, id := begin(true)
	p.must("phone", "POST", path(id, "go-on"), nil)
	p.to("go on now, also when it is used up", "c")
	if code, _ := p.do("phone", "POST", path(id, "go-on"), nil); code != http.StatusConflict {
		t.Errorf("twice: %d", code)
	}
	after(p, "go on now")

	p, id = begin(false)
	p.off()
	p.must("phone", "POST", path(id, "stop"), nil)
	if x := p.session(id); x.Limit != nil || x.State != wire.Idle || x.Halter == "" {
		t.Errorf("stopped: %+v", x)
	}
	p.links()
	after(p, "a stop")

	p, id = begin(false)
	p.must("phone", "POST", path(id, "archive"), map[string]bool{"ok": true})
	after(p, "put away")
	p.must("phone", "POST", path(id, "archive"), map[string]bool{"ok": false})
	after(p, "taken back")
	if x := p.session(id); !x.Cut || x.Limit != nil {
		t.Errorf("taken back: %+v", x)
	}
	p.must("phone", "POST", path(id, "go-on"), nil)
	p.to("the button after that", "c")

	p, id = begin(false)
	p.must("phone", "POST", path(id, "messages"), map[string]string{"text": "first this"})
	p.to("a message", "c")
	after(p, "a message")

	// On Automatic no account has room, so it is not taken and the wait stays.
	p, id = begin(true)
	p.s.hitLimit(seat{p.pc, "d"}, "m", hitLimit, p.at)
	code, text := p.do("phone", "POST", path(id, "messages"), map[string]string{"text": "x", "account": auto + wire.Claude, "model": "m"})
	if code != http.StatusConflict || !strings.Contains(text, "goes on by itself in 2 hours and 2 minutes") {
		t.Errorf("%d %s", code, text)
	}
	p.waits("the message was refused", id, twoHours, "")
	if code, _ = p.do("phone", "POST", path(id, "compact"), map[string]string{}); code != http.StatusConflict {
		t.Errorf("a summary: %d", code)
	}
	p.waits("so was a summary", id, twoHours, "")

	// Another account, also one that asks first, but none of another kind or without room.
	choose := func(p *tide, id, account string) int {
		code, _ := p.do("phone", "POST", path(id, "go-on"), map[string]string{"account": account})
		return code
	}
	for _, x := range []struct {
		account string
		do      func(p *tide)
		ok      bool
	}{
		{"d", func(p *tide) {}, false},
		{"d", func(p *tide) { p.used("d", "five_hour", 1, 5*time.Hour) }, true},
		{"d", func(p *tide) { p.used("d", "five_hour", 1, 5*time.Hour); p.may("d", wire.Asks) }, true},
		{"d", func(p *tide) { p.used("d", "five_hour", 1, 5*time.Hour); p.may("d", wire.No) }, false},
		{"e", func(p *tide) {}, false},
		{"o", func(p *tide) {}, false},
		{"nobody", func(p *tide) {}, false},
	} {
		p, id := begin(false)
		x.do(p)
		if code := choose(p, id, x.account); (code == http.StatusNoContent) != x.ok {
			t.Errorf("%s: %d", x.account, code)
		}
		if !x.ok {
			p.to("refused")
			p.waits("refused", id, twoHours, "")
			continue
		}
		p.to("chosen", "d")
		if y := p.session(id); y.Account != "d" || y.Auto {
			t.Errorf("it does not stay with it: %+v", y)
		}
		after(p, "chosen")
	}

	// Whatever a person does at the moment that its time comes, it goes on once.
	for _, do := range []string{"go-on", "messages", "stop", "archive"} {
		p, id := begin(false)
		p.at = p.at.Add(3 * time.Hour)
		var all sync.WaitGroup
		for range 3 {
			all.Go(func() { p.s.minute() })
			all.Go(p.news)
		}
		all.Go(func() {
			p.do("phone", "POST", path(id, do), map[string]any{"text": "now", "ok": true})
		})
		all.Wait()
		users := 0
		evs, _ := p.s.store.Events(id, 0, 0, 1000)
		for _, ev := range evs {
			if ev.Cut == wire.CutLimit {
				users++
			}
		}
		if users > 1 || (do == "go-on") && users != 1 {
			t.Errorf("%s: it goes on %d times", do, users)
		}
	}
}

// A second end on a limit is a new one only if the agent did something in between, and
// what was open is for a person.
func TestALimitAgain(t *testing.T) {
	p := newTide(t)
	id := p.works("c", false)
	p.limit(id)
	p.later(twoHours)
	p.to("the first time", "c")
	p.used("c", "five_hour", 100, 5*time.Hour)
	p.takes(id)
	p.happen(id, wire.Event{Kind: wire.Text, Text: hitLimit}, wire.Event{Kind: wire.Done, Text: hitLimit})
	p.waits("nothing was done", id, 0, wire.LimitAgain)
	p.later(20 * time.Hour)
	p.to("nothing was done")

	p = newTide(t)
	id = p.works("c", false)
	p.limit(id)
	p.later(twoHours)
	p.to("the first time", "c")
	p.used("c", "five_hour", 100, 5*time.Hour)
	p.takes(id)
	p.happen(id, wire.Event{Kind: wire.Text, Text: "more"}, wire.Event{Kind: wire.Done, Text: hitLimit})
	p.waits("more was done", id, 5*time.Hour+limitGrace, "")
	p.later(6 * time.Hour)
	p.to("more was done", "c")

	p = newTide(t)
	id = p.works("c", true)
	p.happen(id, wire.Event{Kind: wire.Tool, ID: "t", Tool: "Bash", Text: "deploy"})
	p.limit(id)
	p.waits("a command was open", id, 0, wire.LimitOpen)
	p.later(20 * time.Hour)
	p.to("a command was open")
	p.must("phone", "POST", "/api/sessions/"+id+"/go-on", nil)
	if list := p.to("a person looked", "c"); !strings.Contains(list[0].Text, "do not simply run it again") {
		t.Errorf("%s", list[0].Text)
	}
}

// The end of a turn that the app sends twice is stored once, also with its wait.
func TestALimitThatIsToldTwice(t *testing.T) {
	p := newTide(t)
	id := p.works("c", false)
	done := wire.Event{Kind: wire.Done, Text: hitLimit, Src: "again", N: 1}
	for range 2 {
		p.must("pc", "POST", "/api/app/events", []wire.Posted{{Session: id, Event: done}})
	}
	evs, _ := p.s.store.Events(id, 0, 0, 1000)
	if n := len(slices.DeleteFunc(evs, func(ev wire.Event) bool { return ev.Kind != wire.Limited && ev.Kind != wire.Done })); n != 2 {
		t.Errorf("%d steps", n)
	}
	// An app cannot say itself that a turn waits.
	last := p.session(id).Last
	p.must("pc", "POST", "/api/app/events", []wire.Posted{{Session: id, Event: wire.Event{Kind: wire.Limited, Limited: &wire.AtLimit{}, Src: "again", N: 2}}})
	if p.session(id).Last != last {
		t.Error("the app adds a wait")
	}
}

// What a page needs is in the row and in the step.
func TestAPageSeesALimit(t *testing.T) {
	p := newTide(t)
	id := p.works("c", false)
	p.limit(id)
	_, text := p.do("phone", "GET", "/api/sessions/"+id+"/events", nil)
	var got struct{ Events []wire.Event }
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatal(err)
	}
	last := got.Events[len(got.Events)-1]
	if last.Kind != wire.Limited || last.Limited == nil || last.Limited.Account != "c" || last.Limited.Goes != p.session(id).Limit.Goes {
		t.Errorf("%+v", last)
	}
	row, _ := json.Marshal(p.session(id))
	if want := fmt.Sprintf(`"goes":%d`, p.at.Add(twoHours).UnixMilli()); !strings.Contains(string(row), want) {
		t.Errorf("%s has no %s", row, want)
	}
}

// gives begins a session for a supervisor, on an account that stays.
func (p *tide) gives(parent, role, account string) string {
	p.t.Helper()
	id := p.begin(parent, role, "/w", account)
	p.happen(id, wire.Event{Kind: wire.Text, Text: "said before it"})
	return id
}

// heard gives what a session heard since a step: the reports about an end, and those
// about a wait.
func (p *tide) heard(id string, since int64) (ends, waits []string) {
	p.t.Helper()
	evs, err := p.s.store.Events(id, 0, 0, 2000)
	if err != nil {
		p.t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Seq > since && ev.About > 0 {
			ends = append(ends, ev.Text)
		} else if ev.Seq > since && ev.Waits > 0 {
			waits = append(waits, ev.Text)
		}
	}
	return ends, waits
}

// hears holds that to a number of each.
func (p *tide) hears(what, id string, ends, waits int) (e, w []string) {
	p.t.Helper()
	if e, w = p.heard(id, 0); len(e) != ends || len(w) != waits {
		p.t.Errorf("%s: %d ends and %d waits, not %d and %d: %q %q", what, len(e), len(w), ends, waits, e, w)
	}
	return e, w
}

// newSupervised gives the supervisor an account with room, so that only the other waits.
func newSupervised(t *testing.T, role string) (p *tide, boss, kid string) {
	p = newTide(t)
	boss = p.gives("", role, "d")
	kid = p.gives(boss, "", "c")
	p.ends(boss)
	p.got()
	return p, boss, kid
}

// A wait is no end of the work.
func TestALimitIsNoEnd(t *testing.T) {
	for _, role := range []string{wire.Coordinator, wire.Lead} {
		t.Run(role, func(t *testing.T) {
			p, boss, kid := newSupervised(t, role)
			p.happen(kid, wire.Event{Kind: wire.Text, Text: hitLimit})
			p.limit(kid)
			p.hears("a short wait", boss, 0, 0)
			if x := p.row(boss); x.Need != nil {
				t.Errorf("the supervisor still has work out: %+v", x.Need)
			}
			if line := p.s.row(p.session(boss), p.session(kid)); !strings.Contains(line, "reached the usage limit of its account and goes on by itself in 2 hours and 2 minutes") {
				t.Error(line)
			}
			p.later(twoHours)
			p.links()
			p.hears("it goes on", boss, 0, 0)
			p.takes(kid)
			p.happen(kid, wire.Event{Kind: wire.Text, Text: "said after it"}, wire.Event{Kind: wire.Done})
			ends, _ := p.hears("the real end", boss, 1, 0)
			if strings.Contains(ends[0], hitLimit) || strings.Contains(ends[0], "It stopped") || !strings.Contains(ends[0], "said after it") {
				t.Errorf("it heard: %s", ends[0])
			}
			if role == wire.Lead && !strings.Contains(ends[0], "said before it") {
				t.Errorf("without what came before: %s", ends[0])
			}

			// A long one, and one of which nobody knows the time, is told at once.
			for what, x := range map[string]struct {
				do   func(p *tide)
				says string
				on   func(p *tide, kid string)
			}{
				"long": {func(p *tide) { p.used("c", "seven_day", 100, 50*time.Hour) }, "goes on by itself in 2 days and 2 hours", func(p *tide, kid string) { p.later(51 * time.Hour) }},
				"unknown": {func(p *tide) { p.account("c", func(a *wire.Account) { a.Limits = nil }) }, "it is not known when", func(p *tide, kid string) {
					p.must("phone", "POST", "/api/sessions/"+kid+"/go-on", nil)
				}},
			} {
				p, boss, kid := newSupervised(t, role)
				x.do(p)
				p.limit(kid)
				_, waits := p.hears(what, boss, 0, 1)
				if !strings.Contains(waits[0], x.says) || !strings.Contains(waits[0], "another model") {
					t.Errorf("%s: %s", what, waits[0])
				}
				p.news()
				p.links()
				p.ends(boss)
				p.restart()
				p.links()
				p.hears(what+", once", boss, 0, 1)
				x.on(p, kid)
				p.ends(kid)
				p.hears(what+", the real end", boss, 1, 1)
			}
		})
	}
}

// row is that of the list on a page.
func (p *tide) row(id string) wire.Session {
	p.t.Helper()
	for _, x := range p.s.allWithNeeds() {
		if x.ID == id {
			return x
		}
	}
	p.t.Fatal("no such row")
	return wire.Session{}
}

func TestALimitUnderALead(t *testing.T) {
	for _, long := range []bool{false, true} {
		p := newTide(t)
		boss := p.gives("", wire.Coordinator, "d")
		man := p.gives(boss, wire.Lead, "d")
		kid := p.gives(man, "", "c")
		p.ends(boss)
		p.ends(man)
		p.hears("it waits for its session", boss, 0, 0)
		if long {
			p.used("c", "seven_day", 100, 50*time.Hour)
		}
		p.limit(kid)
		n := 0
		if long {
			n = 1
		}
		p.hears("the lead", man, 0, n)
		p.ends(man)
		p.hears("the coordinator, while a session under the lead goes on later", boss, 0, 0)
		p.later(51 * time.Hour)
		p.ends(kid)
		p.hears("the lead at the end", man, 1, n)
		p.ends(man)
		p.hears("the coordinator at the end", boss, 1, 0)
	}

	// The lead itself waits. What it has to hear comes once, and after that.
	for _, long := range []bool{false, true} {
		p := newTide(t)
		boss := p.gives("", wire.Coordinator, "d")
		man := p.gives(boss, wire.Lead, "c")
		kid := p.gives(man, "", "d")
		other := p.gives(man, "", "d")
		p.ends(boss)
		n := 0
		if long {
			p.used("c", "seven_day", 100, 50*time.Hour)
			n = 1
		}
		p.limit(man)
		p.hears("the lead waits", boss, 0, n)
		p.ends(kid)
		p.news()
		p.links()
		p.later(time.Minute)
		p.hears("nothing goes to an account that is used up", man, 0, 0)
		p.ends(other)
		if x := p.session(man); x.Limit == nil {
			t.Fatal("a report took its wait away")
		}
		p.later(51 * time.Hour)
		p.hears("after its wait", man, 2, 0)
		p.ends(man)
		p.links()
		p.hears("and once", man, 2, 0)
		p.hears("the coordinator", boss, 1, n)
	}
}

// What was held back about a wait is dropped once that is over.
func TestAHeldReportOfALimit(t *testing.T) {
	p := newTide(t)
	boss := p.gives("", wire.Lead, "c")
	kid := p.gives(boss, "", "c")
	p.used("c", "seven_day", 100, 50*time.Hour)
	p.limit(boss)
	p.at = p.at.Add(time.Second) // the supervisor waits longer, so it goes on first
	p.limit(kid)
	p.hears("both wait", boss, 0, 0)
	p.later(51 * time.Hour)
	p.ends(kid)
	p.hears("only the end", boss, 1, 0)

	// A supervisor with a fixed account that is used up, but does not wait itself.
	p = newTide(t)
	boss = p.gives("", wire.Coordinator, "c")
	kid = p.gives(boss, "", "d")
	p.ends(boss)
	p.s.hitLimit(seat{p.pc, "c"}, "m", hitLimit, p.at)
	p.got()
	p.ends(kid)
	p.hears("held", boss, 0, 0)
	p.to("held")
	p.later(twoHours)
	p.hears("told", boss, 1, 0)
	p.to("told", "c")

	// A wait that was held and then told another way is not told again.
	p = newTide(t)
	boss = p.gives("", wire.Coordinator, "c")
	kid = p.gives(boss, "", "d")
	p.ends(boss)
	p.s.hitLimit(seat{p.pc, "c"}, "m", hitLimit, p.at)
	p.used("d", "seven_day", 100, 50*time.Hour)
	p.limit(kid)
	p.hears("a held wait", boss, 0, 0)
	p.s.mu.Lock()
	delete(p.s.spent, seat{p.pc, "c"})
	p.s.mu.Unlock()
	p.s.report(kid)
	p.hears("told another way", boss, 0, 1)
	p.ends(boss)
	p.s.tellHeld(p.pc)
	p.hears("not twice", boss, 0, 1)
}

// Reports for a supervisor that does not wait itself can be held for long too. Then
// a person sees that, and each report comes once after it.
func TestHeldReportsNeedAPerson(t *testing.T) {
	for name, x := range map[string]struct {
		look  func(p *tide)
		sees  bool
		why   string
		later func(p *tide, boss string)
	}{
		"for two hours": {later: func(p *tide, _ string) { p.later(twoHours) }},
		"for a week":    {sees: true, look: func(p *tide) { p.used("c", "seven_day", 100, 50*time.Hour) }, later: func(p *tide, _ string) { p.later(51 * time.Hour) }},
		"nobody knows, and then a look": {sees: true, why: wire.LimitUnknown, look: func(p *tide) { p.account("c", func(a *wire.Account) { a.Limits = nil }) }, later: func(p *tide, _ string) {
			p.later(30 * time.Hour)
			p.to("still not")
			p.used("c", "five_hour", 1, 5*time.Hour)
			p.news()
		}},
		"nobody knows, and a person writes": {sees: true, why: wire.LimitUnknown, look: func(p *tide) { p.account("c", func(a *wire.Account) { a.Limits = nil }) }, later: func(p *tide, boss string) {
			p.write(boss, "try it")
			p.to("a person tries", "c")
			p.takes(boss)
			p.happen(boss, wire.Event{Kind: wire.Text, Text: "it works"}, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, wire.Event{Kind: wire.Done, At: p.at.Add(time.Second).UnixMilli()})
		}},
	} {
		for _, role := range []string{wire.Coordinator, wire.Lead} {
			for _, busy := range []bool{false, true} { // the supervisor
				what := fmt.Sprintf("%s, %s, at work %v", name, role, busy)
				p := newTide(t)
				boss := p.gives("", role, "c")
				one, two := p.gives(boss, "", "d"), p.gives(boss, "", "d")
				if !busy {
					p.ends(boss)
				}
				if x.look != nil {
					x.look(p)
				}
				p.spends("c")
				p.got()
				p.ends(one)
				p.ends(two)
				sees := func(when string) *wire.Need {
					t.Helper()
					n := p.row(boss).Need
					if x.sees != (n != nil && n.Kind == wire.NeedStuck && n.Held != nil && n.Held.Why == x.why && n.Seq > 0) {
						t.Errorf("%s, %s: %+v", what, when, n)
					}
					return n
				}
				first := sees("at once")
				p.later(time.Minute)
				p.news()
				if n := sees("a minute later"); x.sees && n != nil && n.Seq != first.Seq {
					t.Errorf("%s: it is new each time: %d and %d", what, first.Seq, n.Seq)
				}
				p.restartWith(func() { p.spends("c") })
				sees("after a restart")
				p.to(what)
				p.hears(what, boss, 0, 0)
				if busy {
					p.ends(boss) // without a word of how much it took, so that says nothing of the limit
					sees("after its turn")
					p.hears(what+", after its turn", boss, 0, 0)
				}
				x.later(p, boss)
				p.hears(what+", with room", boss, 2, 0)
				p.news()
				p.s.minute()
				p.links()
				p.hears(what+", once", boss, 2, 0)
				for range 2 {
					p.takes(boss)
				}
				if n := p.row(boss).Need; n != nil && n.Kind == wire.NeedStuck {
					t.Errorf("%s, after it: %+v", what, n)
				}
			}
		}
	}

	// Nothing waits any more if the one that ended is told of nobody.
	p := newTide(t)
	boss := p.gives("", wire.Coordinator, "c")
	kid := p.gives(boss, "", "d")
	p.ends(boss)
	p.account("c", func(a *wire.Account) { a.Limits = nil })
	p.spends("c")
	p.ends(kid)
	if n := p.row(boss).Need; n == nil || n.Held == nil {
		t.Fatalf("%+v", n)
	}
	p.must("phone", "POST", "/api/sessions/"+boss+"/archive", map[string]bool{"ok": true})
	p.s.minute()
	if n := p.row(boss).Need; n != nil {
		t.Errorf("put away: %+v", n)
	}

	// Or if it was only about a wait that is over.
	p = newTide(t)
	boss = p.gives("", wire.Coordinator, "c")
	kid = p.gives(boss, "", "d")
	p.ends(boss)
	p.account("c", func(a *wire.Account) { a.Limits = nil })
	p.spends("c")
	p.used("d", "seven_day", 100, 50*time.Hour)
	p.limit(kid)
	if n := p.row(boss).Need; n == nil || n.Held == nil {
		t.Fatalf("%+v", n)
	}
	p.must("phone", "POST", "/api/sessions/"+kid+"/go-on", nil)
	p.s.minute()
	if n := p.row(boss).Need; n != nil {
		t.Errorf("it went on: %+v", n)
	}
	p.hears("it went on", boss, 0, 0)
}

// restartWith is a restart after which something is known again.
func (p *tide) restartWith(known func()) {
	p.restart()
	known()
	p.links()
}

// What the supervisor can do with a wait, and what the user can.
func TestWhoLeadsAndALimit(t *testing.T) {
	ask := func(p *tide, boss, do, kid string) string {
		p.t.Helper()
		if !busy(p.session(boss)) {
			p.write(boss, "go on")
			p.takes(boss)
		}
		p.got()
		code, text := p.do("pc", "POST", "/api/app/lead", wire.SupervisorAsk{Session: boss, Do: do, To: kid, Text: "other work"})
		if code != http.StatusOK {
			return text
		}
		return ""
	}
	p, boss, kid := newSupervised(t, wire.Coordinator)
	p.limit(kid)
	if why := ask(p, boss, "send", kid); !strings.Contains(why, "goes on by itself in") || !strings.Contains(why, "push away") {
		t.Errorf("a message: %q", why)
	}
	p.waits("the message was refused", kid, twoHours, "")
	if err := p.s.room(p.session(boss), "", ""); err != nil {
		t.Error(err)
	}
	if why := ask(p, boss, "stop", kid); why != "" {
		t.Error(why)
	}
	if x := p.session(kid); x.Limit != nil || x.State != wire.Idle || x.Halter != wire.Coordinator {
		t.Errorf("stopped: %+v", x)
	}
	p.hears("the stop is the end", boss, 1, 0)
	p.later(100 * time.Hour)
	for _, c := range p.got() {
		if c.Session == kid {
			t.Errorf("it went on after the stop: %+v", c)
		}
	}
	if why := ask(p, boss, "send", kid); why != "" {
		t.Error(why)
	}

	// Of a lead also those under it.
	p = newTide(t)
	boss = p.gives("", wire.Coordinator, "d")
	man := p.gives(boss, wire.Lead, "d")
	kid = p.gives(man, "", "c")
	p.ends(man)
	p.limit(kid)
	if why := ask(p, boss, "stop", man); why != "" {
		t.Error(why)
	}
	if x := p.session(kid); x.Limit != nil {
		t.Errorf("a session of a lead that was stopped: %+v", x)
	}

	// The user puts it away, stops it or deletes it: then it has ended, and that is told.
	for what, do := range map[string]func(p *tide, kid string){
		"put it away": func(p *tide, kid string) {
			p.must("phone", "POST", "/api/sessions/"+kid+"/archive", map[string]bool{"ok": true})
		},
		"stop":         func(p *tide, kid string) { p.must("phone", "POST", "/api/sessions/"+kid+"/stop", nil) },
		"deleted this": func(p *tide, kid string) { p.must("phone", "DELETE", "/api/sessions/"+kid, nil) },
	} {
		for _, role := range []string{wire.Coordinator, wire.Lead} {
			p, boss, kid := newSupervised(t, role)
			other := p.gives(boss, "", "c")
			p.limit(kid)
			p.limit(other)
			do(p, kid)
			if ends, _ := p.hears(role+", "+what, boss, 1, 0); len(ends) == 1 && !strings.Contains(ends[0], what) {
				t.Errorf("%s, %s: %s", role, what, ends[0])
			}
			p.ends(boss)
			p.restart()
			p.links()
			p.hears(role+", "+what+", once", boss, 1, 0)

			// The supervisor heard of the wait, and cannot hear now that it is over.
			p, boss, kid = newSupervised(t, role)
			p.used("c", "seven_day", 100, 50*time.Hour)
			p.limit(kid)
			p.ends(boss)
			p.used("d", "seven_day", 100, 20*time.Hour)
			do(p, kid)
			p.hears(role+", "+what+", held", boss, 0, 1)
			p.later(21 * time.Hour)
			p.hears(role+", "+what+", with room", boss, 1, 1)
			p.s.tellHeld(p.pc)
			p.hears(role+", "+what+", with room, once", boss, 1, 1)
		}
	}

	// Of a lead under a coordinator that one hears it, and the lead does not go on.
	p = newTide(t)
	boss = p.gives("", wire.Coordinator, "d")
	man = p.gives(boss, wire.Lead, "d")
	kid = p.gives(man, "", "c")
	p.ends(boss)
	p.ends(man)
	p.limit(kid)
	p.must("phone", "DELETE", "/api/sessions/"+kid, nil)
	p.hears("the lead", man, 0, 0)
	if ends, _ := p.hears("its coordinator", boss, 1, 0); len(ends) == 1 && !strings.Contains(ends[0], "The user deleted one of its sessions") {
		t.Error(ends[0])
	}
}

// A long wait was told as one that goes on by itself. If it cannot any more when its time
// comes, that is news, and it is told once more.
func TestALongWaitBeginsToNeedAPerson(t *testing.T) {
	const barred = "no account may do this work there now"
	long := func(p *tide) { p.used("c", "seven_day", 100, 50*time.Hour) }
	for _, role := range []string{wire.Coordinator, wire.Lead} {
		p, boss, one := newSupervised(t, role)
		two := p.gives(boss, "", "c")
		long(p)
		p.limit(one)
		p.limit(two)
		p.hears(role+", at first", boss, 0, 2)
		was := p.row(one).Need
		p.ends(boss)
		p.folders(p.rights("c"))
		p.later(time.Hour)
		p.hears(role+", before its time", boss, 0, 2)
		p.later(50 * time.Hour)
		_, waits := p.hears(role+", at its time", boss, 0, 4)
		for _, text := range waits[min(2, len(waits)):] {
			if !strings.Contains(text, barred) || !strings.Contains(text, "It goes on once that is over") {
				t.Errorf("%s: %s", role, text)
			}
		}
		now := p.row(one).Need
		if was == nil || now == nil || now.Seq <= was.Seq {
			t.Errorf("%s: the need was %+v and is %+v", role, was, now)
		}
		for range 2 {
			p.ends(boss)
			p.news()
			p.s.minute()
			p.restart()
			p.links()
		}
		p.hears(role+", once", boss, 0, 4)
		if x := p.row(one).Need; x == nil || now == nil || x.Seq != now.Seq {
			t.Errorf("%s: after a restart the need is %+v, not %+v", role, x, now)
		}
		p.got()
		p.folders(p.rights())
		p.to(role+", it may again", "c", "c")
		p.ends(one)
		p.ends(two)
		p.hears(role+", the real end", boss, 2, 4)

		// A short wait was not told before.
		p, boss, kid := newSupervised(t, role)
		p.limit(kid)
		p.folders(p.rights("c"))
		p.later(3 * time.Hour)
		p.news()
		p.hears(role+", a short one", boss, 0, 1)

		// Nothing could be told until now: then only how it is now.
		p, boss, kid = newSupervised(t, role)
		long(p)
		p.used("d", "seven_day", 100, 60*time.Hour)
		p.limit(kid)
		p.folders(p.rights("c"))
		p.later(51 * time.Hour)
		p.hears(role+", held", boss, 0, 0)
		p.later(10 * time.Hour)
		if _, waits := p.hears(role+", with room", boss, 0, 1); len(waits) == 1 && !strings.Contains(waits[0], barred) {
			t.Errorf("%s: %s", role, waits[0])
		}
	}

	// Under a coordinator the lead hears it, and else the coordinator.
	for _, away := range []bool{false, true} {
		p := newTide(t)
		boss := p.gives("", wire.Coordinator, "d")
		man := p.gives(boss, wire.Lead, "d")
		kid := p.gives(man, "", "c")
		p.ends(boss)
		long(p)
		p.limit(kid)
		p.ends(man)
		p.hears("the lead, at first", man, 0, 1)
		if away {
			p.must("phone", "POST", "/api/sessions/"+man+"/archive", map[string]bool{"ok": true})
		}
		p.hears("the coordinator, at first", boss, 0, 0)
		p.folders(p.rights("c"))
		p.later(51 * time.Hour)
		if away {
			p.hears("the lead that was put away", man, 0, 1)
			if ends, _ := p.hears("the coordinator instead", boss, 1, 0); len(ends) == 1 && !strings.Contains(ends[0], "it was put away") {
				t.Error(ends[0])
			}
		} else {
			p.hears("the lead", man, 0, 2)
			p.hears("the coordinator, while the lead looks at it", boss, 0, 0)
			p.ends(man)
		}
		p.restart()
		p.links()
		p.hears("the coordinator, once", boss, 1, 0)
	}
}

// What nobody answered before the wait and after it is in the one report at the end.
func TestALimitBetweenQuestions(t *testing.T) {
	p, boss, kid := newSupervised(t, wire.Coordinator)
	p.l.hello.Nobody = true
	left := func(name string) {
		p.happen(kid, wire.Event{Kind: wire.Ask, ID: name, Tool: "Bash", Text: "step " + name})
		p.s.leaveOut(kid, name)
	}
	left("one")
	was := p.session(kid)
	p.limit(kid)
	if x := p.session(kid); len(p.s.until(x)) > 0 || len(p.s.store.Asks(kid)) > 0 || x.Supervised() != was.Supervised() {
		t.Errorf("a question runs out while it waits: %+v", x)
	}
	p.later(twoHours)
	p.takes(kid)
	left("two")
	if x := p.session(kid); !x.Supervised() || x.Wrote != was.Wrote || x.Asker != was.Asker {
		t.Errorf("going on changed who leads: %+v", x)
	}
	p.ends(kid)
	ends, _ := p.hears("the end", boss, 1, 0)
	if !strings.Contains(ends[0], "step one") || !strings.Contains(ends[0], "step two") {
		t.Errorf("it heard: %s", ends[0])
	}
}

// A session that waits hears of failed checks and of merges after that, each once, and
// what it still does holds a merge up.
func TestALimitAndAMerge(t *testing.T) {
	p := newTide(t)
	boss := p.begin("", wire.Coordinator, "/w", "c")
	kid := p.begin(boss, "", "/w", "d", 7)
	p.ends(kid)
	p.ends(boss)
	p.write(boss, "merge it")
	p.takes(boss)
	x := p.lands(boss, 7)
	p.limit(boss)
	p.got()
	p.over(boss, x, wire.LandMerged, "")
	p.news()
	p.links()
	p.later(time.Hour)
	p.to("it waits")
	if p.session(boss).Limit == nil {
		t.Fatal("the end of a merge took its wait away")
	}
	p.later(time.Hour + 3*time.Minute)
	p.takes(boss)
	lands := 0
	evs, _ := p.s.store.Events(boss, 0, 0, 1000)
	for _, ev := range evs {
		lands += len(ev.Lands)
	}
	if lands != 1 {
		t.Errorf("it heard %d times of the merge", lands)
	}

	p = newTide(t)
	boss = p.begin("", wire.Coordinator, "/w", "d")
	kid = p.begin(boss, "", "/w", "c", 7)
	p.ends(kid)
	x = p.lands(boss, 7)
	p.write(kid, "one more thing")
	p.limit(kid)
	p.says("it goes on with it later", p.mayNow(x, boss), wire.LandHold, "usage limit")
	p.must("phone", "POST", "/api/sessions/"+kid+"/stop", nil)
	p.says("it was stopped", p.mayNow(x, boss), wire.LandGo, "")
}

func (p *tide) lands(id string, number int) wire.Land { return p.pier.waits(id, number) }
func (p *tide) mayNow(x wire.Land, id string) wire.Landable {
	return p.pier.may(x, id, x.ID)
}

// A coordinator goes on with another account: that gets the turn as one, without the
// error, and not as a turn that broke off.
func TestALimitOfACoordinator(t *testing.T) {
	p := newTide(t)
	id, _, err := p.s.store.Create(wire.Session{Role: wire.Coordinator, Title: "C", Computer: p.pc, Place: wire.Direct, Folder: "/w", Account: "c", Model: "m", Auto: true}, "build the hall", "me")
	if err != nil {
		t.Fatal(err)
	}
	p.takes(id)
	p.happen(id, wire.Event{Kind: wire.Agent, ID: "talk", Account: "c"}, wire.Event{Kind: wire.Text, Text: "the walls stand"}, wire.Event{Kind: wire.Text, Text: hitLimit})
	p.got()
	p.limit(id)
	c := p.to("it goes on", "d")[0]
	if !strings.Contains(c.History, "build the hall") || !strings.Contains(c.History, "the walls stand") || strings.Contains(c.History, hitLimit) || strings.Contains(c.History, "(your turn on this ended with an error") {
		t.Errorf("it gets: %s", c.History)
	}
}

// A lead that waits for a usage limit is not at work, but goes on later, so it counts
// for how many leads there are.
func TestLeadsAtALimitHaveABound(t *testing.T) {
	p, boss, _ := newSupervised(t, wire.Coordinator)
	for i := range maxUnder {
		if err := p.s.room(p.session(boss), "", wire.Lead); err != nil {
			t.Fatalf("beside %d: %v", i, err)
		}
		p.limit(p.gives(boss, wire.Lead, "c"))
	}
	if err := p.s.room(p.session(boss), "", wire.Lead); err == nil || !strings.Contains(err.Error(), "10 leads that are not finished") {
		t.Errorf("one more: %v", err)
	}
	if err := p.s.room(p.session(boss), "", ""); err != nil {
		t.Errorf("an ordinary session: %v", err)
	}
}

// A reply to a thread that waits for a limit makes it try at once. If no account has room it is
// refused, and the wait stays.
func TestAReplyAtALimit(t *testing.T) {
	p, boss, kid := newSupervised(t, wire.Coordinator)
	p.limit(kid)
	p.got()
	p.spends("d")
	last := p.session(boss).Last
	if code, why := p.do("phone", "POST", "/api/sessions/"+kid+"/messages", map[string]string{"text": "make it red", "via": boss, "account": auto + wire.Claude, "model": "m"}); code != http.StatusConflict {
		t.Errorf("while every account is used up: %d %s", code, why)
	}
	p.waits("refused", kid, twoHours, "")
	if len(p.s.store.Replies(kid)) != 0 || p.session(kid).Asker != boss || p.session(boss).Last != last {
		t.Errorf("a refused reply left something: %+v", p.s.store.Replies(kid))
	}

	p, boss, kid = newSupervised(t, wire.Coordinator)
	p.limit(kid)
	p.got()
	if code, why := p.do("phone", "POST", "/api/sessions/"+kid+"/messages", map[string]string{"text": "make it red", "via": boss, "account": "d", "model": "m"}); code != http.StatusNoContent {
		t.Fatal(code, why)
	}
	p.to("another account", "d")
	if x := p.session(kid); x.Limit != nil || x.Asker != boss || !x.Supervised() {
		t.Errorf("%+v", x)
	}
	p.takes(kid)
	p.happen(kid, wire.Event{Kind: wire.Text, Text: "it is red"}, wire.Event{Kind: wire.Done})
	ends, _ := p.hears("after the answer", boss, 1, 0)
	inOrder(t, "the report", ends[0], "said before it", "It stopped: "+hitLimit, wroteThere+"make it red", "it is red")
	p.restart()
	p.links()
	p.hears("after a new start", boss, 1, 0)

	// The turn of a reply that ends on a limit did not end yet.
	p, boss, kid = newSupervised(t, wire.Coordinator)
	p.replies(boss, kid, "make it red")
	p.happen(kid, wire.Event{Kind: wire.Text, Text: "the work is done"}, wire.Event{Kind: wire.Done})
	p.limit(kid)
	p.hears("the reply waits", boss, 0, 0)
	if r := p.s.store.Replies(kid)[0]; r.How != "" {
		t.Errorf("%+v", r)
	}
	p.later(twoHours + time.Minute)
	p.takes(kid)
	p.happen(kid, wire.Event{Kind: wire.Text, Text: "it is red"}, wire.Event{Kind: wire.Done})
	ends, _ = p.hears("once it went on", boss, 1, 0)
	inOrder(t, "the report", ends[0], "the work is done", wroteThere+"make it red", "it is red")
	lacks(t, "the report", ends[0], "It stopped")
	if r := p.s.store.Replies(kid)[0]; r.How != wire.ReplyDone {
		t.Errorf("%+v", r)
	}
}

// While a report waits for an account, a reply is stopped before its turn. The report that comes then has
// none of its words.
func TestAStoppedReplyWhileAReportWaits(t *testing.T) {
	p, boss, kid := newSupervised(t, wire.Coordinator)
	p.spends("d")
	p.spends("c")
	p.happen(kid, wire.Event{Kind: wire.Text, Text: "the work is done"}, wire.Event{Kind: wire.Done})
	ev := wire.Event{Kind: wire.User, ID: store.NewID(), Text: "SECRET words", By: "phone", Via: boss, Account: "c", Model: "m"}
	if _, err := p.s.store.Append(kid, ev); err != nil {
		t.Fatal(err)
	}
	p.happen(kid, wire.Event{Kind: wire.Got, ID: wire.Has + store.CommandID(ev)})
	p.must("phone", "POST", "/api/sessions/"+kid+"/stop", nil)
	p.happen(kid, wire.Event{Kind: wire.Got, ID: store.CommandID(ev)}, wire.Event{Kind: wire.Done})
	p.hears("no account has room", boss, 0, 0)
	if len(p.s.held) != 1 {
		t.Fatalf("%+v", p.s.held)
	}
	p.later(4 * time.Hour)
	p.used("c", "five_hour", 1, 5*time.Hour)
	p.used("d", "five_hour", 1, 5*time.Hour)
	p.news()
	if ends, _ := p.hears("once there is room", boss, 1, 0); len(ends) == 1 {
		inOrder(t, "the report", ends[0], "the work is done", stoppedThere)
		lacks(t, "the report", ends[0], "SECRET")
	}
}

// While a report waits for an account, a reply follows. One report comes then, with all of it.
func TestAReplyWhileAReportWaits(t *testing.T) {
	p, boss, kid := newSupervised(t, wire.Coordinator)
	p.spends("d")
	p.spends("c")
	p.happen(kid, wire.Event{Kind: wire.Text, Text: "the work is done"}, wire.Event{Kind: wire.Done})
	p.hears("no account has room", boss, 0, 0)
	if len(p.s.held) != 1 {
		t.Fatalf("%+v", p.s.held)
	}
	ev := wire.Event{Kind: wire.User, ID: store.NewID(), Text: "make it red", By: "phone", Via: boss, Account: "c", Model: "m"}
	if _, err := p.s.store.Append(kid, ev); err != nil {
		t.Fatal(err)
	}
	p.takes(kid)
	p.happen(kid, wire.Event{Kind: wire.Text, Text: "it is red"}, wire.Event{Kind: wire.Done})
	if len(p.s.held) != 1 {
		t.Errorf("%d reports wait", len(p.s.held))
	}
	p.later(4 * time.Hour)
	p.used("c", "five_hour", 1, 5*time.Hour)
	p.used("d", "five_hour", 1, 5*time.Hour)
	p.news()
	ends, _ := p.hears("once there is room", boss, 1, 0)
	if len(ends) == 1 {
		inOrder(t, "the report", ends[0], "the work is done", wroteThere+"make it red", "it is red")
	}
}

// A turn that waited for a limit and goes on is one turn in the report, wherever the reply came. If
// one turn finishes two, the report does not say of the first that it stopped.
func TestAReportOnATurnAfterALimit(t *testing.T) {
	red := func(p *tide, boss, kid string) { p.replies(boss, kid, "make it red") }
	on := func(p *tide, kid, text string) {
		p.takes(kid)
		p.happen(kid, wire.Event{Kind: wire.Text, Text: text}, wire.Event{Kind: wire.Done})
	}
	for _, x := range []struct {
		what  string
		do    func(p *tide, boss, kid string)
		n     int
		has   []string
		lacks []string
	}{
		{"the reply before it", func(p *tide, boss, kid string) {
			red(p, boss, kid)
			p.happen(kid, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, wire.Event{Kind: wire.Done, Text: hitLimit})
			on(p, kid, "it is red")
			p.later(twoHours + time.Minute)
			on(p, kid, "THEWORKISDONE")
		}, 1, []string{"THEWORKISDONE", wroteThere + "make it red", "it is red"}, []string{"It stopped"}},
		{"the reply before it, and both reach it", func(p *tide, boss, kid string) {
			red(p, boss, kid)
			p.happen(kid, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, wire.Event{Kind: wire.Done, Text: hitLimit})
			p.limit(kid)
			p.later(twoHours + time.Minute)
			on(p, kid, "all of it is done")
		}, 1, []string{"look at the last answer", wroteThere + "make it red", "all of it is done"}, []string{"It stopped"}},
		{"the reply after it", func(p *tide, boss, kid string) {
			p.limit(kid)
			p.later(twoHours + time.Minute)
			p.takes(kid)
			red(p, boss, kid)
			p.happen(kid, wire.Event{Kind: wire.Text, Text: "THEWORKISDONE"}, wire.Event{Kind: wire.Done})
			on(p, kid, "it is red")
		}, 1, []string{"THEWORKISDONE", wroteThere + "make it red", "it is red"}, []string{"It stopped"}},
		{"it was put away while it waited, and that was reported", func(p *tide, boss, kid string) {
			p.limit(kid)
			p.must("phone", "POST", "/api/sessions/"+kid+"/archive", map[string]bool{"ok": true})
			p.must("phone", "POST", "/api/sessions/"+kid+"/archive", map[string]bool{"ok": false})
			p.must("phone", "POST", "/api/sessions/"+kid+"/go-on", nil)
			p.takes(kid)
			red(p, boss, kid)
			p.happen(kid, wire.Event{Kind: wire.Text, Text: "THEWORKISDONE"}, wire.Event{Kind: wire.Done})
			on(p, kid, "it is red")
		}, 2, []string{"THEWORKISDONE", wroteThere + "make it red", "it is red"}, []string{"It stopped"}},
	} {
		p, boss, kid := newSupervised(t, wire.Coordinator)
		x.do(p, boss, kid)
		list := p.reports(boss, kid)
		if len(list) != x.n {
			t.Errorf("%s: %d reports, not %d: %q", x.what, len(list), x.n, list)
			continue
		}
		inOrder(t, x.what, list[x.n-1], x.has...)
		lacks(t, x.what, list[x.n-1], x.lacks...)
	}
}
