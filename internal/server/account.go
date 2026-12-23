package server

import (
	"net/http"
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
// another one does not know the conversation, until it has nothing left.
func (s *Server) account(l *link, folder, where, id, model, atWork string) (a *wire.Account, chosen bool) {
	if l == nil {
		return nil, false
	}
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
	s.mu.Unlock()
	kind, chosen := strings.CutPrefix(id, auto)
	if !chosen {
		if i := slices.IndexFunc(list, func(a wire.Account) bool { return a.ID == id }); i >= 0 {
			return &list[i], false
		}
		return nil, false
	}
	most := -1000.0
	for i := range list {
		x := &list[i]
		if x.Kind != kind || !x.SignedIn || !slices.ContainsFunc(x.Models, func(m wire.Model) bool { return m.ID == model }) {
			continue
		}
		if where == wire.Sandbox && !x.Sandbox {
			continue // it did not sign in there yet
		}
		left, known := left(x, model, time.Now())
		if x.ID == atWork && (left > 0 || !known) {
			return x, true
		}
		if asks[x.ID] {
			left -= 200 // only if there is no other
		}
		if left > most {
			a, most = x, left
		}
	}
	return a, true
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
