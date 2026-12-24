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
	n, pc = leadNet(t)
	n.look(pc, "c", func(a *wire.Account) { a.Sandbox, a.Limits = true, hours(1, 2*time.Hour) })
	n.look(pc, "d", func(a *wire.Account) { a.Sandbox, a.Limits = true, hours(5, 3*time.Hour) })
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
	n.srv.spent[key][0].until = time.Now().Add(-time.Second)
	n.srv.mu.Unlock()
	if h, ok := used(); ok {
		t.Errorf("it started again: %+v", h)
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
	if code != 409 || !strings.Contains(text, "room again in 2 hours") {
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
	n.end(id, "")
	if n.say(id, "auto:claude", "big"); n.session(id).Account != "c" {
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
