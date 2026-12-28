package server

import (
	"cmp"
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
//
// With apart it is for a session without a linked folder. Then only the accounts count
// that a person chose for that on the computer, and the linked folder around its own one,
// if there is one, still has its say.
//
// Who chooses for a new message holds choosing until the store has it, because
// only then the next choice counts it.
func (s *Server) account(l *link, folder, where, id, model, atWork string, apart bool) (a *wire.Account, chosen bool, err error) {
	return s.accountFor(l, folder, where, id, model, atWork, apart, false)
}

// accountFor is account. With self Workmate sends the message, and no person or agent.
// Then an account of which nobody knows until when it is used up counts as such for as
// long as that is so.
func (s *Server) accountFor(l *link, folder, where, id, model, atWork string, apart, self bool) (a *wire.Account, chosen bool, err error) {
	if l == nil {
		return nil, false, nil
	}
	now := s.now()
	s.mu.Lock()
	list := slices.Clone(l.hello.Accounts)
	if apart {
		list = slices.DeleteFunc(list, func(a wire.Account) bool {
			return l.hello.Apart == nil || !slices.Contains(l.hello.Apart.Accounts, a.ID)
		})
	}
	asks := map[string]bool{} // they need a yes of a person first
	if f := rights.Around(l.hello.Rights, folder); f != nil {
		list = slices.DeleteFunc(list, func(a wire.Account) bool {
			level := rights.Level(f, a.ID, rights.Real(&a, model))
			asks[a.ID] = level == wire.Asks
			if level == wire.No && model == "" && a.ID == id && rights.Ever(f, a.ID) {
				level = wire.Asks // only the app knows which model that would be, and it decides
			}
			return level == wire.No || apart && !f.Direct
		})
	}
	out := map[string]hit{}
	for i := range list {
		if h, ok := s.usedUp(l.id, &list[i], model, now); ok {
			out[list[i].ID] = h
		} else if self {
			if at, known := s.roomAt(l.id, &list[i], model, now); !known || !at.IsZero() {
				out[list[i].ID] = hit{until: at, sure: known}
			}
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
	work := s.busyOn(l.id)
	var best standing
	var soonest *hit
	for i := range list {
		x := &list[i]
		if x.Kind != kind || !x.SignedIn || !has(x, model) {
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
		week, hours, known := left(x, model, now)
		if x.ID == atWork && (min(week, hours) > 0 || !known) {
			return x, true, nil
		}
		if y := stands(week, hours, known, asks[x.ID], work[x.ID]); a == nil || y.before(best) {
			a, best = x, y
		}
	}
	if a == nil && soonest != nil {
		return nil, true, soonest.says(now)
	}
	return a, true, nil
}

// perSession is how much more of an account counts as used, in percent, for each
// session at work on it: a look at the usage comes too late for sessions that
// start together. From nearlyFull of the five hours, an account comes after all
// that have room there.
const (
	perSession = 5
	nearlyFull = 90
)

// standing is the place of an account in the order for new work.
type standing struct {
	asks        bool // it needs a yes of a person first
	room        int  // the least goes first
	week, hours float64
}

// The room of an account now.
const (
	hasRoom = iota
	almostNone
	notKnown
	nothing
)

// stands gives that place. The sessions at work only change the order: whether
// something is left goes by what a look saw.
func stands(week, hours float64, known, asks bool, work int) standing {
	busy := float64(work * perSession)
	x := standing{asks: asks, week: week - busy, hours: hours - busy}
	switch {
	case !known:
		x.room = notKnown
	case min(week, hours) <= 0:
		x.room = nothing
	case x.hours <= 100-nearlyFull:
		x.room = almostNone
	}
	return x
}

func (x standing) before(y standing) bool {
	if x.asks != y.asks {
		return y.asks
	}
	return cmp.Or(cmp.Compare(x.room, y.room), cmp.Compare(y.week, x.week), cmp.Compare(y.hours, x.hours)) < 0
}

// busyOn counts the sessions at work on each account of a computer.
func (s *Server) busyOn(computer string) map[string]int {
	n := map[string]int{}
	for _, x := range s.store.List() {
		if x.Computer == computer && busy(x) {
			n[x.Account]++
		}
	}
	return n
}

// next is the account for a message that no person sends. It is chosen as for
// one that a person sends: only on Automatic, and not while the agent works. With self
// it is a message of Workmate, and not of a session that leads.
func (s *Server) next(l *link, x wire.Session, self bool) (*wire.Account, error) {
	if x.Auto && l != nil && x.State != wire.Running && x.State != wire.Asking {
		kind := ""
		s.mu.Lock()
		for _, a := range l.hello.Accounts {
			if a.ID == x.Account {
				kind = a.Kind
			}
		}
		s.mu.Unlock()
		if a, _, err := s.accountFor(l, x.Folder, x.Place, auto+kind, x.Model, x.Account, x.Apart, self); a != nil || err != nil {
			return a, err
		}
	}
	a, _, err := s.accountFor(l, x.Folder, x.Place, x.Account, x.Model, x.Account, x.Apart, self)
	return a, err
}

// kindFor says which kind of account works with a model that a session named:
// its own kind if that has it, and else the first that does.
func kindFor(list []wire.Account, own, model string) string {
	for _, kind := range []string{own, wire.Claude, wire.OpenAI, wire.Own} {
		if kind != "" && slices.ContainsFunc(list, func(a wire.Account) bool { return a.Kind == kind && has(&a, model) }) {
			return kind
		}
	}
	return ""
}

// setFor is what does the work of a new session if nobody chooses for that
// session: the account that a person set for the folder, or else for the
// computer, and otherwise Automatic. A set account only counts where it can do
// this work without a question: the setting never brings in one that the folder
// refuses, or one that asks first there.
func (s *Server) setFor(l *link, folder, where, kind, model string) string {
	s.mu.Lock()
	list, folders := slices.Clone(l.hello.Accounts), l.hello.Rights
	s.mu.Unlock()
	set, ok := s.starts.seat(rights.Name(folders, folder))
	if !ok {
		set = s.devices.seat(l.id)
	}
	i := slices.IndexFunc(list, func(a wire.Account) bool { return a.Kind == set.Kind && a.Name == set.Name })
	if i < 0 || set.Kind != kind {
		return auto + kind
	}
	a := &list[i]
	if !a.SignedIn || !has(a, model) || where == wire.Sandbox && !a.Sandbox {
		return auto + kind
	}
	if f := rights.Around(folders, folder); f != nil && rights.Level(f, a.ID, rights.Real(a, model)) != wire.Yes {
		return auto + kind
	}
	return a.ID
}

// several reports whether there is a choice between accounts of a kind.
func several(list []wire.Account, kind string) bool {
	n := 0
	for _, a := range list {
		if a.Kind == kind {
			n++
		}
	}
	return n > 1
}

func has(a *wire.Account, model string) bool {
	return slices.ContainsFunc(a.Models, func(m wire.Model) bool { return m.ID == model })
}

// seat is an account on a computer.
type seat struct{ computer, account string }

// hit is a usage limit that a turn ended on. It says more than the last look at
// the usage, which can be old or have come back without limits. It is in memory, and
// comes back from the steps on disk after a restart; see knownLimits.
type hit struct {
	limit     string // as a look calls it, or nothing if nobody said
	model     string // that ended on it
	only      bool   // it holds for that model and no other
	at, until time.Time
	sure      bool // a look told when it starts again
}

// guess is how long a limit counts as used up if nobody knows when it starts
// again.
const guess = time.Hour

var (
	passing    = regexp.MustCompile(`(?i)rate.?limit\w*|\b429\b|not your usage limit`)
	ofOne      = regexp.MustCompile(`(?i)\banother model\b`)
	ofFamily   = regexp.MustCompile(`(?i)\b(opus|sonnet|haiku|fable)( \w+)? limit`)
	ofTheHours = regexp.MustCompile(`(?i)\b(5|five).?hour|\bsession limit`)
	ofTheWeek  = regexp.MustCompile(`(?i)\bweek`)
)

// ended learns from the end of a turn whether its account is used up. It reports
// whether one is so no more. An ordinary end on a limit is for endAtLimit.
func (s *Server) ended(computer, id string, ev wire.Event) (freed bool) {
	if ev.Kind == wire.Done {
		if ev.Text != "" || !s.anySpent(computer) {
			return false
		}
		well, is := s.store.EndedWell(id, ev)
		if !is {
			return false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		at := seat{computer, well.Account}
		n := len(s.spent[at])
		s.spent[at] = slices.DeleteFunc(s.spent[at], func(x hit) bool { return x.counts(well.Model) })
		return len(s.spent[at]) < n
	}
	text, limit := isLimit(ev)
	if !limit {
		return false
	}
	// The session can have a newer message already, with another model.
	var turn *wire.Diagnosis
	d := newDiagnosis(func(x *wire.Diagnosis) {
		if turn == nil {
			turn = x
		}
	})
	err := s.store.Walk(id, func(x wire.Event) {
		if x.Seq <= ev.Seq {
			turn = nil
			d.add(x)
		}
	})
	if err == nil && turn != nil {
		s.hitLimit(seat{computer, turn.Account}, turn.Model, text, time.UnixMilli(ev.At))
	}
	return false
}

func (s *Server) anySpent(computer string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for at, list := range s.spent {
		if at.computer == computer && len(list) > 0 {
			return true
		}
	}
	return false
}

// hitLimit keeps that a turn ended on a limit.
func (s *Server) hitLimit(at seat, model, text string, when time.Time) hit {
	h := hit{model: model, at: when, until: when.Add(guess)}
	if m := ofFamily.FindStringSubmatch(text); m != nil {
		h.limit = "seven_day_" + strings.ToLower(m[1])
	} else if ofTheHours.MatchString(text) {
		h.limit = "five_hour"
	} else if ofOne.MatchString(text) || strings.Contains(strings.ToLower(text), "limit for "+strings.ToLower(model)) {
		h.only = true
	} else if ofTheWeek.MatchString(text) {
		h.limit = "seven_day"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// What the last look knew counts now: a later one can be of the next time.
	if l := s.computers[at.computer]; l != nil {
		for i := range l.hello.Accounts {
			if a := &l.hello.Accounts[i]; a.ID == at.account {
				h.learn(a)
			}
		}
	}
	s.keepHit(at, h)
	return h
}

// keepHit needs the lock.
func (s *Server) keepHit(at seat, h hit) {
	if s.spent == nil {
		s.spent = map[seat][]hit{}
	}
	s.spent[at] = append(slices.DeleteFunc(s.spent[at], h.same), h)
}

// same reports whether two hits are of the same limit.
func (h hit) same(x hit) bool {
	return x.limit == h.limit && x.only == h.only && (!h.only || x.model == h.model)
}

// counts says whether a limit holds for a model.
func (h hit) counts(model string) bool {
	if h.only {
		return model == h.model
	}
	family, ok := strings.CutPrefix(h.limit, "seven_day_")
	return !ok || model == h.model || strings.Contains(model, family)
}

// usedUp looks up the limit that keeps an account from working with a model:
// of several, the one that holds the longest. One that is over stays in the list for as
// long as roomAt needs it. It needs the lock.
func (s *Server) usedUp(computer string, a *wire.Account, model string, now time.Time) (out hit, ok bool) {
	at := seat{computer, a.ID}
	list := slices.DeleteFunc(s.spent[at], func(h hit) bool { return h.sure && !h.until.Add(limitGrace).After(now) })
	for i := range list {
		h := &list[i]
		if !h.sure {
			h.learn(a)
		}
		if h.counts(model) && h.until.After(now) && h.until.After(out.until) {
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
	if h.only {
		return // a look does not tell of these
	}
	named := h.limit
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
		could := named == "" && l.Used >= 90 && (!ok || strings.Contains(h.model, family))
		if l.Name == named || could && (!h.sure || t.Before(h.until)) {
			h.limit, h.until, h.sure = l.Name, t, true
		}
	}
}

// says tells a person, or a session that leads, that nothing is left. Only a
// person can choose an account, so that is not in it.
func (h hit) says(now time.Time) error {
	left := inWords(h.until.Sub(now))
	if !h.sure {
		return errors.New("every account that may do this has used up its limit, and it is not known until when; try again in " + left)
	}
	return errors.New("every account that may do this has used up its limit; there is room again in " + left)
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

// counts says whether a limit in a look holds for a model: one of a family of models only
// does for those.
func counts(l wire.Limit, model string) bool {
	family, ok := strings.CutPrefix(l.Name, "seven_day_")
	return !ok || strings.Contains(model, family)
}

// left tells how much of an account can still be used with a model, in percent:
// of the five hours, and of the week, which is every other limit. Of several the
// fullest counts, and what has no limit is empty.
func left(a *wire.Account, model string, now time.Time) (week, hours float64, known bool) {
	week, hours = 100, 100
	for _, l := range a.Limits {
		if !counts(l, model) {
			continue
		}
		known = true
		if t, err := time.Parse(time.RFC3339, l.Resets); err == nil && t.Before(now) {
			continue // it started again since the last look
		}
		which := &week
		if l.Name == "five_hour" {
			which = &hours
		}
		*which = min(*which, max(0, 100-l.Used))
	}
	return week, hours, known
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
