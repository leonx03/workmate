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
	s, err := New(p.s.opt)
	if err != nil {
		p.t.Fatal(err)
	}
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
		acc, _, err := p.s.account(p.l, "/w", wire.Direct, auto+wire.Claude, "m", "")
		if err != nil || (acc.ID == "c") != well {
			t.Errorf("well %v: it chooses %+v %v", well, acc, err)
		}
	}
}

// A wait holds no update up, and what goes on during one waits for the end of it.
func TestALimitDuringAnUpdate(t *testing.T) {
	p := newTide(t)
	id := p.works("c", false)
	p.limit(id)
	p.s.updates.mu.Lock()
	p.s.updates.now = update{ID: "u", Computer: p.pc, Phase: wire.UpdateHolding}
	p.s.updates.mu.Unlock()
	p.later(3 * time.Hour)
	p.s.minute()
	p.to("during the update")
	p.s.updates.mu.Lock()
	p.s.updates.now = update{}
	p.s.updates.mu.Unlock()
	p.s.deliverAll(p.pc)
	p.to("after it", "c")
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
