package server

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

// What a phone may change. Everybody may take away, and the server does that at once. Turning a tool on for
// one session is for who may approve. The server looks whether it can be, and the app of the computer where
// the session runs does it, as if somebody pressed that in its window: so its own half is looked at there.

const (
	errToolAgents = "a computer that runs agents cannot turn a tool on from here; use a phone, or the Workmate window of the computer where the session runs"
	errToolLate   = "this request is over, so nothing changed"
)

// toolTime is how long a phone waits for the app, which asks the server a few times before it answers.
var toolTime = func(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 20*time.Second)
}

// toolGrant is one request of a phone. As long as it waits, the app can switch on what it is about, once.
type toolGrant struct {
	c       caller
	session string
	tool    string // or empty, for a card: the app knows which one that is about
	used    bool
	answer  chan wire.ToolSaid
}

// toolGrants are those that wait, by computer and ID.
type toolGrants struct {
	mu  sync.Mutex
	all map[string]*toolGrant
}

func (g *toolGrants) put(key string, x *toolGrant) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.all == nil {
		g.all = map[string]*toolGrant{}
	}
	g.all[key] = x
}

func (g *toolGrants) end(key string) *toolGrant {
	g.mu.Lock()
	defer g.mu.Unlock()
	x := g.all[key]
	delete(g.all, key)
	return x
}

// use gives the phone for which the app switches this on now.
func (g *toolGrants) use(key, session, tool string) (c caller, ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	x := g.all[key]
	if x == nil || x.used || x.session != session || x.tool != "" && x.tool != tool {
		return caller{}, false
	}
	x.used = true
	return x.c, true
}

// lessTool takes something away from a tool, for every linked device. Whether it does only that, toolbox
// looks at, and not the page.
func (s *Server) lessTool(w http.ResponseWriter, r *http.Request, c caller) {
	var q toolbox.Rules
	if !read(w, r, 256<<10, &q) {
		return
	}
	id := r.PathValue("id")
	was, err := s.tools.View(id)
	if err != nil {
		toolFail(w, err)
		return
	}
	s.moves.turn.Lock() // as in changeTool
	for _, f := range q.Not {
		if err == nil && !slices.Contains(was.Not, f) {
			err = s.moves.named(f)
		}
	}
	if err != nil {
		s.moves.turn.Unlock()
		fail(w, err)
		return
	}
	v, err := s.tools.Less(id, by(c), q)
	s.moves.turn.Unlock()
	s.toolSays(w, v, err)
}

// toolSwitch is what somebody chooses for one session.
type toolSwitch struct {
	Session string
	On      bool
	Over    []toolbox.Reason // of the server, as the app saw them
	For     string           // the request of a phone, if the app does this for one

	Seen  int // of a phone: the number of the tool, and what stood there as the reason that it is off
	Stops []string
}

// switchTool is the choice of a person for one session. Everybody can turn a tool off there, also if the
// computer is not there. On is for the window of that computer, and for who may approve, through its app.
func (s *Server) switchTool(w http.ResponseWriter, r *http.Request, c caller) {
	var q toolSwitch
	if !read(w, r, 8<<10, &q) {
		return
	}
	id := r.PathValue("id")
	sum, err := s.store.Session(q.Session)
	if err != nil {
		fail(w, err)
		return
	}
	switch {
	case !q.On:
		s.toolSays(w, struct{}{}, s.tools.Switch(id, by(c), toolbox.Session{ID: sum.ID}, false, nil))
	case c.isComputer:
		s.switchOnHere(w, c, id, q)
	default:
		if x, ok := s.toolForPhone(w, c, sum); ok && s.phoneMay(w, id, x) {
			s.asksTool(w, r, c, sum, id, wire.ToolWord{Do: wire.ToolOn, Tool: id, Seen: q.Seen, Stops: q.Stops})
		}
	}
}

// switchOnHere is that in the window of the computer where the session runs, or by its app for a phone.
func (s *Server) switchOnHere(w http.ResponseWriter, c caller, id string, q toolSwitch) {
	if !s.setsTools(w, c) {
		return
	}
	x, _, err := s.toolsIn(q.Session)
	if err == nil && x.Computer != c.id {
		err = errors.New("a tool is only turned on for a session in the Workmate window of its computer")
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if q.For == "" {
		s.toolSays(w, struct{}{}, s.tools.Switch(id, by(c), x, true, q.Over))
		return
	}
	phone, ok := s.toolGrants.use(c.id+" "+q.For, q.Session, id)
	if !ok || !s.mayApproveNow(phone) {
		http.Error(w, errToolLate, http.StatusConflict)
		return
	}
	s.toolSays(w, struct{}{}, s.tools.SwitchForPhone(id, by(phone), x, q.Over))
}

// toolForPhone looks who asks to turn something on, and for which session.
func (s *Server) toolForPhone(w http.ResponseWriter, c caller, sum wire.Session) (x toolbox.Session, ok bool) {
	if !c.mayApprove || c.isComputer { // the window has a way of its own, that knows whether an agent has the mouse
		http.Error(w, errToolAgents, http.StatusForbidden)
		return x, false
	}
	if sum.Archived {
		http.Error(w, "this session is archived. Take it back first", http.StatusConflict)
		return x, false
	}
	x, _, err := s.toolsIn(sum.ID)
	if s.linkOf(sum.Computer) == nil {
		off(w)
		return x, false
	}
	if err != nil || x.Knows < 5 {
		http.Error(w, "Workmate on "+s.called(sum.Computer)+" is too old to turn a tool on from here. Update it there", http.StatusConflict)
		return x, false
	}
	return x, true
}

// phoneMay says it early, with what the computer told of its half. The app looks at that again.
func (s *Server) phoneMay(w http.ResponseWriter, id string, x toolbox.Session) bool {
	v, _, err := s.tools.Why(id, x)
	if err != nil {
		toolFail(w, err)
		return false
	}
	half, sure := s.toolHalves.get(x.Computer)
	if !sure || !s.tools.PhoneMay(id, x) || !half.PhoneMay(v, x) {
		toolFail(w, toolbox.ErrPhone)
		return false
	}
	return true
}

// cardOfTool is a card on a phone: as it is now, or the yes of a person to that. The plain answer to a
// question is always a no for a card, so an app, a server or a page of before this has no yes of a phone.
func (s *Server) cardOfTool(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct{ ID, Sum, How string }
	if r.Method == http.MethodGet {
		q.ID = r.URL.Query().Get("id")
	} else if !read(w, r, 4<<10, &q) {
		return
	}
	sum, err := s.store.Session(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	if _, ok := s.toolForPhone(w, c, sum); !ok {
		return
	}
	switch {
	case s.store.WasLeft(sum.ID, q.ID):
		http.Error(w, wire.LateText, http.StatusConflict)
		return
	case s.store.Asked(sum.ID, q.ID).Tool != wire.AskTool:
		http.Error(w, "this question is no longer open", http.StatusConflict)
		return
	}
	word := wire.ToolWord{Do: wire.ToolLook, Ask: q.ID}
	if r.Method != http.MethodGet {
		word = wire.ToolWord{Do: wire.ToolYes, Ask: q.ID, Sum: q.Sum, How: q.How}
	}
	s.asksTool(w, r, c, sum, "", word)
}

// asksTool gives the app what a phone wants, and passes the answer on.
func (s *Server) asksTool(w http.ResponseWriter, r *http.Request, c caller, sum wire.Session, tool string, word wire.ToolWord) {
	l := s.linkOf(sum.Computer)
	if l == nil {
		off(w)
		return
	}
	id := store.NewID()
	key, x := l.id+" "+id, &toolGrant{c: c, session: sum.ID, tool: tool, used: word.Do == wire.ToolLook, answer: make(chan wire.ToolSaid, 1)}
	s.toolGrants.put(key, x)
	defer s.toolGrants.end(key)
	l.send(wire.Command{Type: wire.UseTool, ID: id, Session: sum.ID, By: c.name, Tool: &word})
	ctx, cancel := toolTime(r.Context())
	defer cancel()
	select {
	case said := <-x.answer:
		switch {
		case said.Problem != "":
			http.Error(w, clip(said.Problem, 300), toolCode(said.Code))
		case word.Do == wire.ToolLook && said.Card != nil:
			reply(w, said.Card)
		default:
			reply(w, struct{}{})
		}
		s.pushState()
	case <-l.stop:
		off(w)
	case <-ctx.Done():
		http.Error(w, "this computer does not answer", http.StatusGatewayTimeout)
	}
}

// toolCode keeps an app from giving a page anything but that something did not go.
func toolCode(code int) int {
	if code < 400 || code > 599 {
		return http.StatusConflict
	}
	return code
}

// saidTool takes the answer of an app to that.
func (s *Server) saidTool(w http.ResponseWriter, r *http.Request, c caller) {
	var x wire.ToolSaid
	if !read(w, r, 256<<10, &x) {
		return
	}
	if g := s.toolGrants.end(c.id + " " + x.ID); g != nil {
		g.answer <- x
	}
	w.WriteHeader(http.StatusNoContent)
}
