package server

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	maxFar   = 8                // at once, for one session
	farGone  = time.Minute      // a computer that is off for this long does not finish it
	farKeep  = 10 * time.Minute // how long an answer waits to be fetched
	farReply = 128 << 10
)

// fars is what sessions ask of computers. It is only in memory: after a restart
// the session hears that nobody knows how it ended.
type fars struct {
	mu  sync.Mutex
	all map[string]*far
}

type far struct {
	wire.Far
	from, to string // computers
	taken    bool   // the other computer began, so it never gets this twice
	ask      string // the open question, if any
	asked    bool   // it asks once
	answered *wire.Event
	began    time.Time
	off      time.Time // since when that computer is off
	over     time.Time
	text     string
	ok       bool
	done     chan struct{}
}

func (x *far) finish(text string, ok bool) {
	if x.over.IsZero() {
		x.text, x.ok, x.over = text, ok, time.Now()
		close(x.done)
	}
}

const unsure = "Nobody knows whether it was carried out. Look at how things are there before you try again."

// asks reports whether somebody still waits for the answer to a question.
func (f *fars) asks(session, id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asking(session, id) != nil
}

func (f *fars) asking(session, id string) *far {
	for _, x := range f.all {
		if x.Session == session && id != "" && x.ask == id && x.over.IsZero() {
			return x
		}
	}
	return nil
}

// farAsked takes a request from the computer that runs the session. The other
// computer decides what happens with it.
func (s *Server) farAsked(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.Far
	if !read(w, r, farReply, &q) {
		return
	}
	sum, l, err := s.atWorkOn(q.Session, c)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	names, to := []string{}, []string{}
	for _, d := range s.state().Computers {
		if d.Online && d.Far {
			names = append(names, d.Name+" ("+d.OS+")")
			if strings.EqualFold(d.Name, q.To) || d.ID == q.To {
				to = append(to, d.ID)
			}
		}
	}
	list := "Computers that can be used now: " + strings.Join(names, ", ") + "."
	if len(names) == 0 {
		list = "No computer can be used now. The user switches that on in Workmate on the computer itself: Settings, Use from sessions. It also has to be on."
	}
	if q.Do == "list" {
		reply(w, map[string]string{"text": list})
		return
	}
	switch {
	case s.updates.get().holds(): // also between other computers: the server is replaced too
		http.Error(w, tryLater, http.StatusConflict)
		return
	case !slices.Contains([]string{wire.FarLook, wire.FarGet, wire.FarRun, wire.FarStart}, q.Do):
		http.Error(w, "unknown request", http.StatusBadRequest)
		return
	case len(to) == 0:
		http.Error(w, "that computer cannot be used now. "+list, http.StatusConflict)
		return
	case len(to) > 1:
		http.Error(w, "two computers have this name; the user has to rename one", http.StatusConflict)
		return
	}
	here, _ := s.reach(sum, l)
	if q.Do == wire.FarGet && here == "" {
		http.Error(w, "this folder has no shared files", http.StatusConflict)
		return
	}
	q.Kind, q.Account, q.Model = "", sum.Account, sum.Model
	s.mu.Lock()
	for _, a := range l.hello.Accounts {
		if a.ID == sum.Account {
			q.Kind, q.Account = a.Kind, a.Name
		}
	}
	s.mu.Unlock()
	q.ID = store.NewID()
	q.For = fmt.Sprintf("session: %s\nof: %s, in %s on %s", sum.Title, strings.TrimSpace(q.Account+" "+q.Model), sum.Folder, c.name)
	x := &far{Far: q, began: time.Now(), from: c.id, to: to[0], done: make(chan struct{})}
	f := &s.fars
	f.mu.Lock()
	busy := 0
	for id, y := range f.all {
		if !y.over.IsZero() && time.Since(y.over) > farKeep {
			delete(f.all, id)
		} else if y.Session == q.Session && y.over.IsZero() {
			busy++
		}
	}
	if busy >= maxFar {
		f.mu.Unlock()
		http.Error(w, "this session waits for enough already", http.StatusConflict)
		return
	}
	if err := s.moves.anyOn(x.to); err != nil { // with the lock: a hold looks at this list after it began
		f.mu.Unlock()
		refuse(w, err)
		return
	}
	if f.all == nil {
		f.all = map[string]*far{}
	}
	f.all[q.ID] = x
	f.mu.Unlock()
	if t := s.linkOf(x.to); t != nil {
		t.send(wire.Command{Type: wire.FarDo, Session: q.Session, ID: q.ID, Far: &q})
	}
	reply(w, map[string]string{"id": q.ID})
}

// farResult waits a while for the end. Without one, the app asks again.
func (s *Server) farResult(w http.ResponseWriter, r *http.Request, c caller) {
	f := &s.fars
	f.mu.Lock()
	x := f.all[r.PathValue("id")]
	f.mu.Unlock()
	if x == nil || x.from != c.id {
		http.Error(w, "The server restarted in the meantime. "+unsure, http.StatusNotFound)
		return
	}
	select {
	case <-x.done:
	case <-r.Context().Done():
		return
	case <-time.After(heartbeat):
		on := s.linkOf(x.to) != nil
		f.mu.Lock()
		if on {
			x.off = time.Time{}
		} else if x.off.IsZero() {
			x.off = time.Now()
		}
		lost := !on && time.Since(x.off) > farGone
		if lost {
			x.finish("That computer went off. "+unsure, false)
		}
		f.mu.Unlock()
		if !lost {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		s.closeAsk(x)
	}
	reply(w, map[string]any{"text": x.text, "ok": x.ok})
}

// farsOn lists the sessions that wait for something that a computer carries out for them.
func (s *Server) farsOn(computer string) (out []string) {
	f := &s.fars
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.all {
		if x.to == computer && x.over.IsZero() && !slices.Contains(out, x.Session) {
			out = append(out, x.Session)
		}
	}
	slices.Sort(out)
	return out
}

// closeAsk takes back a question that needs no answer any more.
func (s *Server) closeAsk(x *far) {
	s.fars.mu.Lock()
	ask := x.ask
	x.ask = ""
	s.fars.mu.Unlock()
	if ask != "" {
		s.farAnswer(x.Session, wire.Event{Kind: wire.Answer, ID: ask, By: "cancelled"})
	}
}

func (s *Server) farAnswer(session string, ev wire.Event) bool {
	was, _ := s.store.Session(session)
	evs, open, _, err := s.store.AnswerAsk(session, ev)
	if err != nil || !open {
		return false
	}
	s.pushEvents(session, evs)
	s.personAnswered(was)
	return true
}

// farStep takes what the computer that carries it out says. That computer can
// only ask and answer its own question.
func (s *Server) farStep(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.FarStep
	if !read(w, r, farReply*8, &q) {
		return
	}
	f := &s.fars
	f.mu.Lock()
	x := f.all[r.PathValue("id")]
	if x == nil || x.to != c.id || !x.over.IsZero() {
		f.mu.Unlock()
		http.Error(w, "nobody waits for this any more", http.StatusGone)
		return
	}
	switch q.Do {
	case "take":
		x.taken = true
	case "ask":
		if x.asked { // sent twice
			break
		}
		if q.ID == "" {
			f.mu.Unlock()
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		x.ask, x.asked = "far-"+x.ID+"-"+q.ID, true
		ev := wire.Event{Kind: wire.Ask, ID: x.ask, Tool: q.Tool, Text: q.Text, Detail: q.Detail, Why: q.Why, Computer: c.id}
		f.mu.Unlock()
		leaves := false
		if sum, err := s.store.Session(x.Session); err == nil {
			_, leaves = s.leaves(sum, c.id)
		}
		evs, err := s.store.AppendAsk(x.Session, ev, leaves)
		if err != nil {
			fail(w, err)
			return
		}
		s.passAnswer(x.Session, c.id, evs)
		// The turn can have ended just before the question came.
		f.mu.Lock()
		over := !x.over.IsZero()
		f.mu.Unlock()
		if over {
			s.farAnswer(x.Session, wire.Event{Kind: wire.Answer, ID: ev.ID, By: "cancelled"})
		}
		w.WriteHeader(http.StatusNoContent)
		return
	case "answer": // given in the window of that computer
		if x.ask != "far-"+x.ID+"-"+q.ID {
			f.mu.Unlock()
			http.Error(w, "this question is no longer open", http.StatusConflict)
			return
		}
		ask := x.ask
		f.mu.Unlock()
		// First the store, which decides who was first. If that was somebody else, the
		// computer hears their answer.
		if !s.farAnswer(x.Session, wire.Event{Kind: wire.Answer, ID: ask, OK: q.OK, By: c.name}) {
			http.Error(w, "this question is no longer open", http.StatusConflict)
			return
		}
		f.mu.Lock()
		x.ask = ""
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	case "done":
		if len(q.Text) > farReply*4 {
			q.Text = strings.ToValidUTF8(q.Text[:farReply*4], "")
		}
		x.finish(q.Text, q.OK)
		f.mu.Unlock()
		s.closeAsk(x)
		w.WriteHeader(http.StatusNoContent)
		return
	default:
		f.mu.Unlock()
		http.Error(w, "unknown step", http.StatusBadRequest)
		return
	}
	f.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// farFile takes the file that a session asked for. The server knows for which
// folder that is; the computer that sends it has no say in that.
func (s *Server) farFile(w http.ResponseWriter, r *http.Request, c caller) {
	s.fars.mu.Lock()
	x := s.fars.all[r.PathValue("id")]
	ok := x != nil && x.to == c.id && x.over.IsZero() && x.Do == wire.FarGet
	s.fars.mu.Unlock()
	if !ok {
		http.Error(w, "nobody waits for this any more", http.StatusGone)
		return
	}
	sum, err := s.store.Session(x.Session)
	l := s.linkOf(x.from)
	if err != nil || l == nil {
		http.Error(w, "nobody waits for this any more", http.StatusGone)
		return
	}
	here, _ := s.reach(sum, l)
	if here == "" {
		http.Error(w, "this account may not work in that folder any more", http.StatusForbidden)
		return
	}
	y, err := s.files.put(wire.File{Folder: here, Name: r.URL.Query().Get("name"), By: c.name, Session: sum.ID, Own: sum.Own}, true, r.Body)
	s.kept(w, y, err)
}

// farAnswered passes on what a person answered on a phone, or that nobody did.
func (s *Server) farAnswered(session string, ev wire.Event) {
	f := &s.fars
	f.mu.Lock()
	x := f.asking(session, ev.ID)
	if x == nil {
		f.mu.Unlock()
		return
	}
	x.ask, x.answered = "", &ev
	f.mu.Unlock()
	if l := s.linkOf(x.to); l != nil {
		l.send(wire.Command{Type: wire.FarAnswer, Session: session, ID: x.ID, OK: ev.OK, Nobody: ev.Nobody})
	}
}

// endFars stops what a session asked, because its turn is over.
func (s *Server) endFars(session string) {
	s.stopFars("The session stopped.", func(x *far) bool { return x.Session == session })
	s.toolCalls.stop("The session stopped.", func(x *toolCall) bool { return x.session == session })
}

func (s *Server) stopFars(why string, which func(*far) bool) bool {
	f := &s.fars
	stop := []*far{}
	f.mu.Lock()
	for _, x := range f.all {
		if x.over.IsZero() && which(x) {
			x.finish(why, false)
			stop = append(stop, x)
		}
	}
	f.mu.Unlock()
	for _, x := range stop {
		if l := s.linkOf(x.to); l != nil {
			l.send(wire.Command{Type: wire.FarStop, Session: x.Session, ID: x.ID})
		}
		s.closeAsk(x)
	}
	return len(stop) > 0
}

// farConnected brings a computer up to date that was away for a moment. What it
// began and does not know any more is not begun again.
func (s *Server) farConnected(computer string, l *link) {
	f := &s.fars
	lost := []*far{}
	f.mu.Lock()
	known := map[string]bool{}
	for id, x := range f.all {
		if x.to != computer || !x.over.IsZero() {
			continue
		}
		known[id] = true
		switch {
		case !x.taken:
			q := x.Far
			l.send(wire.Command{Type: wire.FarDo, Session: x.Session, ID: id, Far: &q})
		case !slices.Contains(l.hello.Doing, id):
			x.finish("Workmate stopped on that computer in the meantime. "+unsure, false)
			lost = append(lost, x)
		case x.answered != nil:
			l.send(wire.Command{Type: wire.FarAnswer, Session: x.Session, ID: id, OK: x.answered.OK, Nobody: x.answered.Nobody})
		}
	}
	f.mu.Unlock()
	for _, id := range l.hello.Doing {
		if !known[id] {
			l.send(wire.Command{Type: wire.FarStop, ID: id})
		}
	}
	for _, x := range lost {
		s.closeAsk(x)
	}
}
