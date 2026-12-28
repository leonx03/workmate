package server

import (
	"log"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A question in a session that another one leads does not wait without end: one that
// nobody sees would hold up all work behind it. After a while the server refuses it,
// by the way that an answer of a phone goes. This path has no way to approve: the
// only answer that it gives is store.Nobody.

// NobodyTimes are fields, so that a test can make them short.
type NobodyTimes struct {
	Wait time.Duration // from the question, or from the last thing that a person did there
	Look time.Duration // how often the server looks
}

var usualWaits = NobodyTimes{Wait: 10 * time.Minute, Look: 15 * time.Second}

// nobodies are the questions of which the time runs.
type nobodies struct {
	times NobodyTimes
	now   func() time.Time

	mu   sync.Mutex // taken last
	all  map[string]map[string]wait
	on   bool // somebody looks
	news bool // something was asked since that began its last look
}

// wait is one of them. If the computers or the update are not the same any more, it
// begins anew.
type wait struct {
	end    time.Time
	by, to *link  // of the computer of the session, and of the one that asks
	update string // the last one of those computers
}

// watchNobody goes on as long as a session that is led asks something.
func (s *Server) watchNobody() {
	n := &s.nobody
	for s.rests(n.times.Look) {
		n.mu.Lock()
		n.news = false
		n.mu.Unlock()
		asks := s.lookNobody()
		n.mu.Lock()
		if !asks && !n.news {
			n.on = false
			n.mu.Unlock()
			return
		}
		n.mu.Unlock()
	}
}

// leaves says whether an unanswered question may end now, and what that hangs on: a
// session that is led, computers that are there, an app that knows this answer, and
// no update. Asks is the computer that the question is about, or empty.
func (s *Server) leaves(x wire.Session, asks string) (w wait, ok bool) {
	if !x.Supervised() {
		return w, false
	}
	w.by = s.linkOf(x.Computer)
	if w.to = w.by; asks != "" {
		w.to = s.linkOf(asks)
	}
	if w.by == nil || w.to == nil || !w.to.hello.Nobody {
		return w, false
	}
	if u := s.updates.get(); u.Computer == w.by.id || u.Computer == w.to.id {
		if w.update = u.ID; u.active() {
			return w, false
		}
	}
	return w, true
}

// until brings the times of a session up to date, and gives them for its row.
func (s *Server) until(x wire.Session) map[string]int64 {
	waits, asks := map[string]wait{}, x.State == wire.Asking && x.Supervised()
	if asks {
		for _, ask := range s.store.Asks(x.ID) {
			if w, ok := s.leaves(x, ask.Computer); ok && (ask.Computer == "" || s.fars.asks(x.ID, ask.ID)) {
				waits[ask.ID] = w
			}
		}
	}
	n := &s.nobody
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.news = n.news || asks; asks && !n.on {
		n.on = true
		s.beside(s.watchNobody)
	}
	if len(waits) == 0 {
		delete(n.all, x.ID)
		return nil
	}
	out := map[string]int64{}
	for id, w := range waits {
		was, is := n.all[x.ID][id]
		if w.end = was.end; !is || was != w {
			w.end = n.now().Add(n.times.Wait)
		}
		waits[id], out[id] = w, w.end.UnixMilli()
	}
	n.all[x.ID] = waits
	return out
}

// over takes the questions away of which the time is over.
func (n *nobodies) over(session string) (list []string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, id := range slices.Sorted(maps.Keys(n.all[session])) {
		if !n.now().Before(n.all[session][id].end) {
			delete(n.all[session], id)
			list = append(list, id)
		}
	}
	return list
}

// ends are the times of a session as they were last told.
func (n *nobodies) ends(session string) map[string]int64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.all[session]) == 0 {
		return nil
	}
	out := map[string]int64{}
	for id, w := range n.all[session] {
		out[id] = w.end.UnixMilli()
	}
	return out
}

// stay moves the end, because a person is there. It reports whether something waits.
func (n *nobodies) stay(session string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	end := n.now().Add(n.times.Wait)
	for id, w := range n.all[session] {
		if w.end.Before(end) {
			w.end = end
			n.all[session][id] = w
		}
	}
	return len(n.all[session]) > 0
}

// forget drops what is about sessions that are gone.
func (n *nobodies) forget(list []wire.Session) {
	there := map[string]bool{}
	for _, x := range list {
		there[x.ID] = true
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	maps.DeleteFunc(n.all, func(id string, _ map[string]wait) bool { return !there[id] })
}

// lookNobody refuses what nobody answered in time. It reports whether a session that
// is led still asked something, also if its time stands still.
func (s *Server) lookNobody() (asks bool) {
	list := s.store.List()
	s.nobody.forget(list)
	for _, x := range list {
		was := s.nobody.ends(x.ID)
		if x.State != wire.Asking && was == nil {
			continue
		}
		asks = asks || x.State == wire.Asking && x.Supervised()
		now := s.until(x)
		for _, ask := range s.nobody.over(x.ID) {
			s.leaveOut(x.ID, ask)
		}
		if !maps.Equal(was, now) { // the time began, or stands still
			s.pushRow(x.ID)
		}
	}
	return asks
}

// leaveOut refuses a question that nobody answered. Whoever answers first counts, and
// the store decides that in one step.
func (s *Server) leaveOut(id, ask string) {
	far := s.store.AskedBy(id, ask)
	evs, open, _, err := s.store.AnswerAsk(id, store.Nobody(ask))
	if err != nil {
		log.Printf("storage: %v", err)
	} else if open {
		s.passAnswer(id, far, evs)
	}
}

// here is told by a page on which a person does something with a session. It moves the
// end of what is asked there, and can do nothing else.
func (s *Server) here(w http.ResponseWriter, r *http.Request, _ caller) {
	id := r.PathValue("id")
	if _, err := s.store.Session(id); err != nil {
		fail(w, err)
		return
	}
	if s.nobody.stay(id) {
		s.pushRow(id)
	}
	w.WriteHeader(http.StatusNoContent)
}
