package server

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// auto before a kind of account asks Workmate to choose one of that kind.
const auto = "auto:"

// account looks up which account does the work. Only those that may work in
// the folder count.
//
// It looks an account up on a computer, or chooses one if a person left
// that to Workmate. The one that is at work in a session stays, because
// another one does not know the conversation, until it has nothing left. One
// that a turn just used up is not chosen. If that leaves none, the error says
// so and for how long; without an error there was none that may do it.
func (s *Server) account(l *link, folder, where, id, model, atWork string) (a *wire.Account, chosen bool, err error) {
	if l == nil {
		return nil, false, nil
	}
	now := time.Now()
	s.mu.Lock()
	list := slices.Clone(l.hello.Accounts)
	asks := map[string]bool{} // they need a yes of a person first
	if f := rights.Around(l.hello.Rights, folder); f != nil {
		list = slices.DeleteFunc(list, func(a wire.Account) bool {
			level := rights.Level(f, a.ID, rights.Real(&a, model))
			asks[a.ID] = level == wire.Asks
			return level == wire.No
		})
	}
	out := map[string]hit{}
	for i := range list {
		if h, ok := s.usedUp(l.id, &list[i], model, now); ok {
			out[list[i].ID] = h
		}
	}
	s.mu.Unlock()
	kind, chosen := strings.CutPrefix(id, auto)
	if !chosen {
		if i := slices.IndexFunc(list, func(a wire.Account) bool { return a.ID == id }); i >= 0 {
			return &list[i], false, nil
		}
		return nil, false, nil
	}
	most := -1000.0
	var soonest *hit
	for i := range list {
		x := &list[i]
		if x.Kind != kind || !x.SignedIn || !slices.ContainsFunc(x.Models, func(m wire.Model) bool { return m.ID == model }) {
			continue
		}
		if where == wire.Sandbox && !x.Sandbox {
			continue // it did not sign in there yet
		}
		if h, ok := out[x.ID]; ok {
			if soonest == nil || h.until.Before(soonest.until) {
				soonest = &h
			}
			continue
		}
		left, known := left(x, model, now)
		if x.ID == atWork && (left > 0 || !known) {
			return x, true, nil
		}
		if asks[x.ID] {
			left -= 200 // only if there is no other
		}
		if left > most {
			a, most = x, left
		}
	}
	if a == nil && soonest != nil {
		return nil, true, soonest.says(now)
	}
	return a, true, nil
}

// next is the account for a message that no person sends. It is chosen as for
// one that a person sends: only on Automatic, and not while the agent works.
func (s *Server) next(l *link, x wire.Session) (*wire.Account, error) {
	if x.Auto && l != nil && x.State != wire.Running && x.State != wire.Asking {
		kind := ""
		s.mu.Lock()
		for _, a := range l.hello.Accounts {
			if a.ID == x.Account {
				kind = a.Kind
			}
		}
		s.mu.Unlock()
		if a, _, err := s.account(l, x.Folder, x.Place, auto+kind, x.Model, x.Account); a != nil || err != nil {
			return a, err
		}
	}
	a, _, err := s.account(l, x.Folder, x.Place, x.Account, x.Model, x.Account)
	return a, err
}

// seat is an account on a computer.
type seat struct{ computer, account string }

// hit is a usage limit that a turn ended on. It says more than the last look at
// the usage, which can be old or have come back without limits. It is only in
// memory: after a restart an account can end on its limit once more.
type hit struct {
	limit     string // as a look calls it, or nothing if the error did not say
	model     string // that ended on it
	at, until time.Time
	sure      bool // a look told when it starts again
}

// guess is how long a limit counts as used up if nobody knows when it starts
// again.
const guess = time.Hour

var (
	passing    = regexp.MustCompile(`(?i)rate.?limit\w*|\b429\b`)
	ofFamily   = regexp.MustCompile(`(?i)\b(opus|sonnet|haiku|fable)( \w+)? limit`)
	ofTheHours = regexp.MustCompile(`(?i)\b(5|five).?hour|\bsession limit`)
	ofTheWeek  = regexp.MustCompile(`(?i)\bweek`)
)

// ended learns from the end of a turn whether its account is used up.
func (s *Server) ended(sum wire.Session, ev wire.Event) {
	at := seat{sum.Computer, sum.Account}
	// Too many requests at once pass by themselves in a moment.
	if text := passing.ReplaceAllString(ev.Text, ""); ev.Text != "" && why(wire.Event{Kind: ev.Kind, Text: text}, true) == wire.WhyLimit {
		h := hit{model: sum.Model, at: time.UnixMilli(ev.At)}
		h.until = h.at.Add(guess)
		if m := ofFamily.FindStringSubmatch(text); m != nil {
			h.limit = "seven_day_" + strings.ToLower(m[1])
		} else if ofTheHours.MatchString(text) {
			h.limit = "five_hour"
		} else if ofTheWeek.MatchString(text) {
			h.limit = "seven_day"
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.spent == nil {
			s.spent = map[seat][]hit{}
		}
		s.spent[at] = append(slices.DeleteFunc(s.spent[at], func(x hit) bool { return x.limit == h.limit }), h)
		// What the last look knew counts now: a later one can be of the next time.
		if l := s.computers[sum.Computer]; l != nil {
			for i := range l.hello.Accounts {
				if a := &l.hello.Accounts[i]; a.ID == sum.Account {
					s.usedUp(sum.Computer, a, sum.Model, time.Now())
				}
			}
		}
		return
	}
	s.mu.Lock()
	known := len(s.spent[at]) > 0
	s.mu.Unlock()
	if ev.Kind != wire.Done || ev.Text != "" || !known || !s.answered(sum.ID) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spent[at] = slices.DeleteFunc(s.spent[at], func(x hit) bool { return x.counts(sum.Model) })
}

// answered says that the model gave an answer in the last turn, and that nobody
// stopped it.
func (s *Server) answered(id string) bool {
	evs, err := s.store.Events(id, 0, 0, 20)
	if err != nil {
		return false
	}
	for _, ev := range slices.Backward(evs) {
		if ev.Kind == wire.Turned && ev.Turn != nil && !ev.Turn.Own {
			return ev.Turn.Out > 0 && !ev.Turn.Halted
		}
	}
	return false
}

// counts says whether a limit holds for a model.
func (h hit) counts(model string) bool {
	family, ok := strings.CutPrefix(h.limit, "seven_day_")
	return !ok || model == h.model || strings.Contains(model, family)
}

// usedUp looks up the limit that keeps an account from working with a model:
// of several, the one that holds the longest. It needs the lock.
func (s *Server) usedUp(computer string, a *wire.Account, model string, now time.Time) (out hit, ok bool) {
	at := seat{computer, a.ID}
	list := slices.DeleteFunc(s.spent[at], func(h hit) bool { return !h.until.After(now) })
	for i := range list {
		h := &list[i]
		if !h.sure {
			h.learn(a)
		}
		if h.counts(model) && h.until.After(out.until) {
			out, ok = *h, true
		}
	}
	if len(list) > 0 {
		s.spent[at] = list
	} else {
		delete(s.spent, at)
	}
	return out, ok
}

// learn finds in a look when the limit starts again. If the error did not say
// which limit, it is the first to start again of those that are almost used up:
// too soon costs one turn that fails, and too late an account for days.
func (h *hit) learn(a *wire.Account) {
	for _, l := range a.Limits {
		t, err := time.Parse(time.RFC3339, l.Resets)
		if err != nil || !t.After(h.at) {
			continue // it started again before this turn
		}
		// A look after the turn that shows room is of the next time.
		if a.Checked > h.at.UnixMilli() && l.Used < 90 {
			continue
		}
		family, ok := strings.CutPrefix(l.Name, "seven_day_")
		could := h.limit == "" && l.Used >= 90 && (!ok || strings.Contains(h.model, family))
		if l.Name == h.limit || could && (!h.sure || t.Before(h.until)) {
			h.until, h.sure = t, true
		}
	}
}

// says tells a person, or a session that leads, that nothing is left.
func (h hit) says(now time.Time) error {
	left := inWords(h.until.Sub(now))
	if !h.sure {
		return errors.New("every account that may do this has used up its limit, and it is not known until when; try again in " + left + ", or choose an account instead of Automatic")
	}
	return errors.New("every account that may do this has used up its limit; there is room again in " + left + ". Wait until then, or choose an account instead of Automatic")
}

// inWords is a time to wait. It is not the time of the clock, because the
// server can be in another zone than who reads it.
func inWords(d time.Duration) string {
	some := func(n int, what string) string {
		if n == 1 {
			return "1 " + what
		}
		return fmt.Sprint(n, " ", what, "s")
	}
	all := max(1, int((d+time.Minute-1)/time.Minute))
	big, small, a, b := all/60, all%60, "hour", "minute"
	if all >= 48*60 {
		big, small, a, b = all/60/24, all/60%24, "day", "hour"
	}
	switch {
	case big == 0:
		return some(small, b)
	case small == 0:
		return some(big, a)
	}
	return some(big, a) + " and " + some(small, b)
}

// left tells how much of an account can still be used, in percent: that of
// the limit that is nearest. Without known limits it counts as nothing, so an
// account with known room goes first.
func left(a *wire.Account, model string, now time.Time) (percent float64, known bool) {
	percent = 100
	for _, l := range a.Limits {
		// A limit of one family of models only counts for those.
		if family, ok := strings.CutPrefix(l.Name, "seven_day_"); ok && !strings.Contains(model, family) {
			continue
		}
		known = true
		if t, err := time.Parse(time.RFC3339, l.Resets); err == nil && t.Before(now) {
			continue // it started again since the last look
		}
		percent = min(percent, max(0, 100-l.Used))
	}
	if !known {
		return 0, false
	}
	return percent, true
}

// runServer starts or stops the own server of an account. The computer decides
// what that starts; from here it is only on or off.
func (s *Server) runServer(w http.ResponseWriter, r *http.Request, c caller) {
	if !c.mayApprove {
		http.Error(w, "a computer that runs agents cannot start or stop a model elsewhere; use a phone or the window of that computer", http.StatusForbidden)
		return
	}
	var q struct{ On bool }
	if !read(w, r, 1<<10, &q) {
		return
	}
	l, id := s.linkOf(r.PathValue("id")), r.PathValue("account")
	if l == nil {
		off(w)
		return
	}
	s.mu.Lock()
	known := slices.ContainsFunc(l.hello.Accounts, func(a wire.Account) bool { return a.ID == id && a.Runs != "" })
	s.mu.Unlock()
	if !known {
		http.Error(w, "that computer does not know how to start this model; choose that in its Workmate window", http.StatusBadRequest)
		return
	}
	l.send(wire.Command{Type: wire.Serve, Account: id, OK: q.On})
	w.WriteHeader(http.StatusNoContent)
}
