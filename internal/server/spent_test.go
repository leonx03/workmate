package server

import (
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

const hitLimit = "You've hit your 5-hour limit"

func in(d time.Duration) string { return time.Now().Add(d).UTC().Format(time.RFC3339) }

func hours(used float64, resets time.Duration) []wire.Limit {
	return []wire.Limit{{Name: "five_hour", Used: used, Resets: in(resets)}}
}

// look is what the app last saw of an account.
func (n *net) look(pc, id string, change func(*wire.Account)) {
	l := n.srv.linkOf(pc)
	n.srv.mu.Lock()
	defer n.srv.mu.Unlock()
	for i := range l.hello.Accounts {
		if a := &l.hello.Accounts[i]; a.ID == id {
			change(a)
		}
	}
}

// spentNet has two accounts that may work in a folder, the first with the most
// left, and a session on Automatic that begins there.
func spentNet(t *testing.T, role string) (n *net, pc, id string) {
	n, pc = supervisorNet(t)
	n.look(pc, "c", func(a *wire.Account) { a.Sandbox, a.Limits = true, hours(1, 2*time.Hour) })
	n.look(pc, "d", func(a *wire.Account) {
		a.Sandbox, a.Limits = true, append(hours(5, 3*time.Hour), wire.Limit{Name: "seven_day", Used: 50, Resets: in(90 * time.Hour)})
	})
	id = n.begin(pc, "/w/a", "auto:claude", "big", role)
	if got := n.session(id); got.Account != "c" || !got.Auto {
		t.Fatalf("it begins with %s", got.Account)
	}
	return n, pc, id
}

// end ends the turn of a session, with what went wrong or nothing.
func (n *net) end(id, problem string) {
	n.t.Helper()
	for _, p := range n.srv.store.Pending(id) {
		n.happen(id, wire.Event{Kind: wire.Got, ID: p.Kind + ":" + p.ID})
	}
	n.happen(id, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, wire.Event{Kind: wire.Done, Text: problem})
}

func (n *net) say(id, account, model string) (int, string) {
	n.t.Helper()
	resp := n.request(n.t.Context(), "phone", "", "POST", "/api/sessions/"+id+"/messages", map[string]string{"text": "again", "account": account, "model": model})
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// A turn that ends on a usage limit says more than the last look at the usage:
// that can be old, or have come back without limits.
func TestAMessageLeavesAnAccountThatIsUsedUp(t *testing.T) {
	for _, c := range []struct {
		what, problem, model, want string
		limits                     []wire.Limit
	}{
		{"an old look", hitLimit, "big", "d", hours(90, 2*time.Hour)},
		{"a look without limits", hitLimit, "big", "d", nil},
		{"another way to say it", "You've hit your usage limit. Try again later.", "big", "d", hours(90, 2*time.Hour)},
		{"too many requests pass by themselves", "API Error: 429 rate_limit_error: rate limit reached", "big", "c", hours(90, 2*time.Hour)},
		{"the server is busy", "API Error: Server is temporarily limiting requests (not your usage limit) · Rate limited", "big", "c", hours(90, 2*time.Hour)},
		{"the conversation is full", "Context limit reached · /compact or /clear to continue", "big", "c", hours(90, 2*time.Hour)},
		{"a full disk", "write failed: Disk quota exceeded", "big", "c", hours(90, 2*time.Hour)},
		{"no credits", "You're out of usage credits", "big", "d", hours(90, 2*time.Hour)},
		{"a limit of this one model", "You've hit your usage limit for big. Switch to another model now, or try again later.", "big", "d", hours(90, 2*time.Hour)},
		{"but not of another one", "You've hit your usage limit for big. Switch to another model now, or try again later.", "small", "c", hours(90, 2*time.Hour)},
		{"something else went wrong", "the network is gone", "big", "c", hours(90, 2*time.Hour)},
		{"a limit of these models", "You've reached your Opus weekly limit", "big", "d", nil},
		{"but not of others", "You've reached your Opus weekly limit", "small", "c", nil},
	} {
		t.Run(c.what, func(t *testing.T) {
			n, pc, id := spentNet(t, "")
			n.look(pc, "c", func(a *wire.Account) { a.Limits = c.limits })
			n.end(id, c.problem)
			if code, text := n.say(id, "auto:claude", c.model); code != 204 {
				t.Fatal(code, text)
			}
			if got := n.session(id); got.Account != c.want || !got.Auto {
				t.Errorf("the next message goes to %s", got.Account)
			}
		})
	}
}

func TestAnAccountThatAPersonChoseStays(t *testing.T) {
	n, _, id := spentNet(t, "")
	n.end(id, "")
	if code, text := n.say(id, "c", "big"); code != 204 {
		t.Fatal(code, text)
	}
	n.end(id, hitLimit)
	if code, text := n.say(id, "c", "big"); code != 204 || n.session(id).Account != "c" || n.session(id).Auto {
		t.Errorf("%d %s %+v", code, text, n.session(id))
	}
}

func TestALimitHoldsUntilItStartsAgain(t *testing.T) {
	n, pc, id := spentNet(t, "")
	key := seat{pc, "c"}
	used := func() (hit, bool) {
		n.srv.mu.Lock()
		defer n.srv.mu.Unlock()
		for i := range n.srv.computers[pc].hello.Accounts {
			if a := &n.srv.computers[pc].hello.Accounts[i]; a.ID == "c" {
				return n.srv.usedUp(pc, a, "big", time.Now())
			}
		}
		return hit{}, false
	}
	// Without a look that knows it, it is a guess; a later look tells better.
	n.look(pc, "c", func(a *wire.Account) { a.Limits = nil })
	n.end(id, hitLimit)
	if h, ok := used(); !ok || h.sure || time.Until(h.until) > guess {
		t.Errorf("without a look: %+v %v", h, ok)
	}
	n.look(pc, "c", func(a *wire.Account) {
		a.Limits, a.Checked = hours(3, 5*time.Hour), time.Now().Add(time.Second).UnixMilli()
	})
	if h, _ := used(); h.sure {
		t.Errorf("a look with room is of the next time: %+v", h)
	}
	n.look(pc, "c", func(a *wire.Account) { a.Limits = hours(100, 2*time.Hour) })
	if h, _ := used(); !h.sure || time.Until(h.until) < 119*time.Minute {
		t.Errorf("after a look: %+v", h)
	}
	// Then nothing holds it any more.
	n.srv.mu.Lock()
	for i := range n.srv.spent[key] {
		n.srv.spent[key][i].until = time.Now().Add(-time.Second)
	}
	n.srv.mu.Unlock()
	if h, ok := used(); ok {
		t.Errorf("it started again: %+v", h)
	}
}

// An error that does not say which limit it is, does not cost the week.
func TestALimitWithoutAName(t *testing.T) {
	at := time.Now()
	week := func(used float64) wire.Limit {
		return wire.Limit{Name: "seven_day", Used: used, Resets: in(90 * time.Hour)}
	}
	for _, c := range []struct {
		what   string
		limits []wire.Limit
		sure   bool
		until  time.Duration
	}{
		{"both are almost used up", append(hours(91, 2*time.Hour), week(97)), true, 2 * time.Hour},
		{"only the week is", append(hours(20, 2*time.Hour), week(97)), true, 90 * time.Hour},
		{"none is", append(hours(20, 2*time.Hour), week(50)), false, guess},
		{"the week of this model", []wire.Limit{{Name: "seven_day_big", Used: 100, Resets: in(90 * time.Hour)}}, true, 90 * time.Hour},
		{"one of other models", []wire.Limit{{Name: "seven_day_opus", Used: 100, Resets: in(90 * time.Hour)}}, false, guess},
	} {
		h := hit{model: "big", at: at, until: at.Add(guess)}
		h.learn(&wire.Account{Limits: c.limits})
		if off := h.until.Sub(at) - c.until; h.sure != c.sure || off.Abs() > 2*time.Second {
			t.Errorf("%s: %+v", c.what, h)
		}
		if family := c.limits[0].Name == "seven_day_big"; h.counts("small") == family {
			t.Errorf("%s: for other models %v", c.what, !family)
		}
	}
}

// The error says more than one thing here; the 5 hours are what counts.
func TestTheLimitThatAnErrorNames(t *testing.T) {
	n, pc, _ := spentNet(t, "")
	for text, want := range map[string]string{
		"You've hit your 5-hour limit · resets 2:10pm (UTC) · out of usage credits": "five_hour",
		"You've reached your Fable limit for this week":                             "seven_day_fable",
		"You've hit your weekly limit":                                              "seven_day",
		"You hit your spend cap":                                                    "",
	} {
		n.srv.mu.Lock()
		clear(n.srv.spent)
		n.srv.mu.Unlock()
		n.srv.hitLimit(seat{pc, "c"}, "big", text, time.Now())
		if got := n.srv.spent[seat{pc, "c"}]; len(got) != 1 || got[0].limit != want {
			t.Errorf("%s: %+v", text, got)
		}
	}
}

// What was known when the turn ended counts, also if the next look is already
// of the next time.
func TestALimitKeepsWhatTheLookKnew(t *testing.T) {
	n, pc, id := spentNet(t, "")
	n.end(id, hitLimit)
	n.look(pc, "c", func(a *wire.Account) { a.Limits, a.Checked = nil, time.Now().Add(time.Second).UnixMilli() })
	if got := n.srv.spent[seat{pc, "c"}]; len(got) != 1 || !got[0].sure || time.Until(got[0].until) < 119*time.Minute {
		t.Errorf("%+v", got)
	}
}

// While a turn is at work, a message with another model can wait behind it.
func TestALimitIsOfTheModelOfItsTurn(t *testing.T) {
	n, pc, id := spentNet(t, "")
	first := n.srv.store.Pending(id)
	if code, text := n.say(id, "auto:claude", "small"); code != 204 {
		t.Fatal(code, text)
	}
	for _, p := range first {
		n.happen(id, wire.Event{Kind: wire.Got, ID: p.Kind + ":" + p.ID})
	}
	n.happen(id, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, wire.Event{Kind: wire.Done, Text: "You've hit your usage limit for this one. Switch to another model now."})
	if got := n.srv.spent[seat{pc, "c"}]; len(got) != 1 || got[0].model != "big" {
		t.Errorf("%+v", got)
	}
}

// Somebody who bought more does not have to wait: a turn that ends well shows it.
func TestATurnThatEndsWellFreesTheAccount(t *testing.T) {
	n, pc, id := spentNet(t, "")
	n.end(id, hitLimit)
	n.say(id, "c", "big")
	for _, p := range n.srv.store.Pending(id) {
		n.happen(id, wire.Event{Kind: wire.Got, ID: p.Kind + ":" + p.ID})
	}
	n.happen(id, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5, Halted: true}}, wire.Event{Kind: wire.Done})
	if len(n.srv.spent[seat{pc, "c"}]) != 1 {
		t.Error("a turn that somebody stopped shows nothing")
	}
	n.say(id, "c", "big")
	n.end(id, "")
	if len(n.srv.spent[seat{pc, "c"}]) != 0 {
		t.Error("it still counts as used up")
	}
}

func TestEveryAccountUsedUp(t *testing.T) {
	n, pc, id := spentNet(t, "")
	n.end(id, hitLimit)
	n.say(id, "auto:claude", "big")
	n.end(id, hitLimit)
	last := n.session(id).Last
	code, text := n.say(id, "auto:claude", "big")
	if code != 409 || !strings.Contains(text, "room again in 2 hours. You can also choose an account") {
		t.Errorf("%d %s", code, text)
	}
	if n.session(id).Last != last {
		t.Error("a turn began")
	}
	if got := n.do("phone", "", "POST", "/api/sessions", map[string]string{"computer": pc, "folder": "/w/a", "account": "auto:claude", "model": "big", "text": "new"}); got != 409 {
		t.Errorf("a new session: %d", got)
	}
	if code, text := n.say(id, "d", "big"); code != 204 {
		t.Errorf("chosen by hand: %d %s", code, text)
	}
}

// What an account may not do, it does not get because another one is used up.
func TestUsedUpGivesNoRights(t *testing.T) {
	for what, change := range map[string]func(*net, string){
		"it did not sign in there": func(n *net, pc string) { n.look(pc, "d", func(a *wire.Account) { a.Sandbox = false }) },
		"it may not work there": func(n *net, pc string) {
			l := n.srv.linkOf(pc)
			n.srv.mu.Lock()
			defer n.srv.mu.Unlock()
			rights.Find(l.hello.Rights, "/w/a").Who["d"] = wire.Rule{Use: wire.No}
		},
		"it is signed out":   func(n *net, pc string) { n.look(pc, "d", func(a *wire.Account) { a.SignedIn = false }) },
		"it is another kind": func(n *net, pc string) { n.look(pc, "d", func(a *wire.Account) { a.Kind = wire.OpenAI }) },
	} {
		t.Run(what, func(t *testing.T) {
			n, pc, id := spentNet(t, "")
			change(n, pc)
			n.end(id, hitLimit)
			if code, text := n.say(id, "auto:claude", "big"); code != 409 || !strings.Contains(text, "used up") {
				t.Errorf("%d %s", code, text)
			}
		})
	}
	// One that asks first is there if there is no other.
	n, pc, id := spentNet(t, "")
	l := n.srv.linkOf(pc)
	n.srv.mu.Lock()
	r := rights.Find(l.hello.Rights, "/w/a").Who["d"]
	r.Use = wire.Asks
	rights.Find(l.hello.Rights, "/w/a").Who["d"] = r
	n.srv.mu.Unlock()
	n.look(pc, "c", func(a *wire.Account) { a.Limits = hours(80, 2*time.Hour) })
	if got := n.session(n.begin(pc, "/w/a", "auto:claude", "big", "")).Account; got != "c" {
		t.Error("it asks while another has room")
	}
	n.end(id, hitLimit)
	if n.say(id, "auto:claude", "big"); n.session(id).Account != "d" {
		t.Error("it is not used when it is the only one")
	}
}

func TestInWords(t *testing.T) {
	got := []string{}
	for _, d := range []time.Duration{-time.Second, 30 * time.Second, 5 * time.Minute, time.Hour, 130 * time.Minute, 50 * time.Hour} {
		got = append(got, inWords(d))
	}
	if want := []string{"1 minute", "1 minute", "5 minutes", "1 hour", "2 hours and 10 minutes", "2 days and 2 hours"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

// supervisedNet has a supervisor, on Automatic, and one that it gave work. The
// supervisor is ready.
func supervisedNet(t *testing.T, role string) (n *net, pc, boss, kid string) {
	n, pc, boss = spentNet(t, role)
	if _, err := n.ask(wire.SupervisorAsk{Session: boss, Do: "start", Folder: "/w/a", Text: "work"}); err != "" {
		t.Fatal(err)
	}
	n.end(boss, "")
	for _, x := range n.srv.store.List() {
		if x.Parent == boss {
			kid = x.ID
		}
	}
	return n, pc, boss, kid
}

// reports counts what a session heard of others.
func (n *net) reports(id string) (count int) {
	evs, err := n.srv.store.Events(id, 0, 0, 2000)
	if err != nil {
		n.t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Kind == wire.User && ev.By == "Workmate" {
			count++
		}
	}
	return count
}

// used says that a turn on an account ended on its limit.
func (n *net) used(pc string, accounts ...string) {
	for _, id := range accounts {
		n.srv.hitLimit(seat{pc, id}, "big", hitLimit, time.Now())
	}
}

// news is what the app tells of its accounts now and then.
func (n *net) news(pc string) {
	n.t.Helper()
	l := n.srv.linkOf(pc)
	n.srv.mu.Lock()
	list := slices.Clone(l.hello.Accounts)
	n.srv.mu.Unlock()
	if got := n.do("pc", "key", "POST", "/api/app/accounts", list); got != 204 {
		n.t.Fatal(got)
	}
}

// What a person does with the work in between does not take the report away.
func TestAReportThatWaitsIsNotLost(t *testing.T) {
	for what, c := range map[string]struct {
		do   func(n *net, kid string)
		want int
	}{
		"put away": {func(n *net, kid string) {
			if got := n.do("phone", "", "POST", "/api/sessions/"+kid+"/archive", map[string]bool{"ok": true}); got != 204 || !n.session(kid).Archived {
				n.t.Fatalf("archive: %d", got)
			}
		}, 1},
		"a person wrote in it": {func(n *net, kid string) {
			n.say(kid, "c", "big")
			n.happen(kid, wire.Event{Kind: wire.Text, Text: "only for the person"})
		}, 1},
		"private": {func(n *net, kid string) {}, 1},
		"told already, as when the computer comes back": {func(n *net, kid string) {
			n.srv.mu.Lock()
			clear(n.srv.spent)
			n.srv.mu.Unlock()
			n.srv.report(kid)
		}, 1},
		"deleted": {func(n *net, kid string) {
			if got := n.do("phone", "", "DELETE", "/api/sessions/"+kid, nil); got != 204 {
				n.t.Fatalf("delete: %d", got)
			}
		}, 0},
	} {
		for _, role := range []string{wire.Manager, wire.Coordinator} {
			t.Run(role+" "+what, func(t *testing.T) {
				n, pc, boss, kid := supervisedNet(t, role)
				if what == "private" {
					n.end(kid, "")
					if _, err := n.srv.store.Append(kid, wire.Event{Kind: wire.User, ID: "private1", Text: "x", From: boss, Account: "o", Model: "qwen", Own: true}); err != nil {
						t.Fatal(err)
					}
					n.end(boss, "")
				}
				before := n.reports(boss)
				n.used(pc, "c", "d")
				n.happen(kid, wire.Event{Kind: wire.Text, Text: "on the way"}, wire.Event{Kind: wire.Text, Text: "the result"})
				n.end(kid, "a turn that failed") // a limit is no end
				if n.reports(boss) != before {
					t.Fatal("it did not wait")
				}
				c.do(n, kid)
				n.srv.mu.Lock()
				clear(n.srv.spent)
				n.srv.mu.Unlock()
				n.news(pc)
				n.news(pc)
				if got := n.reports(boss) - before; got != c.want {
					t.Fatalf("%d reports", got)
				}
				if c.want == 0 {
					return
				}
				text := n.last(boss).Text
				if strings.Contains(text, "the result") == (what == "private") || strings.Contains(text, "only for the person") {
					t.Errorf("it heard: %s", text)
				}
				if strings.Contains(text, "on the way") != (role == wire.Manager && what != "private") {
					t.Errorf("what a %s heard of the way there: %s", role, text)
				}
			})
		}
	}
}

func TestAReportLeavesAnAccountThatIsUsedUp(t *testing.T) {
	n, pc, boss, kid := supervisedNet(t, wire.Manager)
	n.used(pc, "c")
	n.end(kid, "a turn that failed")
	if got := n.session(boss); got.Account != "d" || !got.Auto || n.reports(boss) != 1 {
		t.Errorf("%s, %d reports", got.Account, n.reports(boss))
	}
}

func TestAReportWaitsUntilAnAccountHasRoom(t *testing.T) {
	n, pc, boss, kid := supervisedNet(t, wire.Manager)
	n.used(pc, "c", "d")
	n.end(kid, "a turn that failed")
	news := func() { n.news(pc) }
	news()
	if got := n.session(boss); n.reports(boss) != 0 || got.State != wire.Idle {
		t.Fatalf("%d reports, %s", n.reports(boss), got.State)
	}
	n.srv.mu.Lock()
	delete(n.srv.spent, seat{pc, "d"})
	n.srv.mu.Unlock()
	news()
	news()
	if got := n.session(boss); n.reports(boss) != 1 || got.Account != "d" {
		t.Errorf("%d reports, with %s", n.reports(boss), got.Account)
	}
}

// A report to a session at work waits there for its turn, with the same account. If that is
// used up, the report comes after it, and once.
func TestAReportDoesNotMoveASessionAtWork(t *testing.T) {
	n, _, boss, kid := supervisedNet(t, wire.Manager)
	n.say(boss, "auto:claude", "big")
	n.end(kid, "a turn that failed")
	if got := n.session(boss); got.Account != "c" || n.reports(boss) != 1 {
		t.Errorf("with room: %s, %d reports", got.Account, n.reports(boss))
	}

	n, pc, boss, kid := supervisedNet(t, wire.Manager)
	n.say(boss, "auto:claude", "big")
	n.used(pc, "c", "d")
	n.end(kid, "a turn that failed")
	n.news(pc)
	if got := n.session(boss); got.Account != "c" || n.reports(boss) != 0 {
		t.Errorf("used up: %s, %d reports", got.Account, n.reports(boss))
	}
	n.end(boss, "") // it ends well, so there is room after all
	n.news(pc)
	n.news(pc)
	if got := n.session(boss); got.Account != "c" || n.reports(boss) != 1 {
		t.Errorf("after its turn: %s, %d reports", got.Account, n.reports(boss))
	}
}

func TestAMessageOfASessionLeavesAnAccountThatIsUsedUp(t *testing.T) {
	n, pc, boss, kid := supervisedNet(t, wire.Manager)
	send := func() string {
		_, err := n.ask(wire.SupervisorAsk{Session: boss, Do: "send", To: kid, Text: "again"})
		return err
	}
	// It stays while something is left, however little.
	n.end(kid, "")
	n.say(boss, "c", "big") // only while it works, it can give work
	n.look(pc, "c", func(a *wire.Account) { a.Limits = hours(99, 2*time.Hour) })
	if err := send(); err != "" || n.session(kid).Account != "c" {
		t.Errorf("with something left: %s %s", n.session(kid).Account, err)
	}
	n.used(pc, "c")
	n.end(kid, "a turn that failed")
	if err := send(); err != "" || n.session(kid).Account != "d" || !n.session(kid).Auto {
		t.Errorf("used up: %s %s", n.session(kid).Account, err)
	}
	// One that a person put on an account stays there.
	n.end(kid, "")
	if code, text := n.say(kid, "c", "big"); code != 204 {
		t.Fatal(code, text)
	}
	n.end(kid, "a turn that failed")
	if err := send(); err != "" || n.session(kid).Account != "c" {
		t.Errorf("a fixed account: %s %s", n.session(kid).Account, err)
	}
	n.end(kid, "")
	n.used(pc, "c")
	if code, text := n.say(kid, "auto:claude", "big"); code != 204 {
		t.Fatal(code, text)
	}
	n.end(kid, "")
	n.used(pc, n.session(kid).Account)
	was := n.session(kid).Account
	n.srv.mu.Lock()
	for _, other := range []string{"c", "d"} {
		if other != was {
			delete(n.srv.spent, seat{pc, other})
		}
	}
	n.srv.mu.Unlock()
	if err := send(); err != "" || n.session(kid).Account == was || !n.session(kid).Auto {
		t.Errorf("on Automatic: %s after %s, %s", n.session(kid).Account, was, err)
	}
	n.end(kid, "")
	n.used(pc, "c", "d")
	last := n.session(kid).Last
	if err := send(); !strings.Contains(err, "used up") || n.session(kid).Last != last {
		t.Errorf("all used up: %q", err)
	}
	if _, err := n.ask(wire.SupervisorAsk{Session: boss, Do: "start", Text: "more"}); !strings.Contains(err, "room again in") || strings.Contains(err, "choose") {
		t.Errorf("a new one with all used up: %q", err)
	}
	// An account that did not sign in for the sandbox is no way out here either.
	now := n.session(kid).Account
	n.srv.mu.Lock()
	clear(n.srv.spent)
	n.srv.mu.Unlock()
	for _, other := range []string{"c", "d"} {
		if other != now {
			n.look(pc, other, func(a *wire.Account) { a.Sandbox = false })
		}
	}
	n.used(pc, now)
	if err := send(); !strings.Contains(err, "used up") {
		t.Errorf("an account that cannot work there: %q", err)
	}
}
