package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

// toolCalls are the calls of sessions that go on, or ended a while ago. The app makes the ID,
// sends a call once and then only asks how it ended. What has to stay known after a restart is
// in the notes of the box.
type toolCalls struct {
	mu  sync.Mutex
	all map[string]*toolCall
}

type toolCall struct {
	id, session, computer, name string
	began, over                 time.Time
	cut                         context.CancelFunc
	why                         string // it was cut off, in words for the agent
	res                         toolbox.Result
	done                        chan struct{}
}

// toolRounds are the sign-ins of the tools in the list that a session got last, for an app from before it said
// that with each call. After a start of the server nobody knows them, until that app gets its list again.
type toolRounds struct {
	mu  sync.Mutex
	all map[string]offeredRounds // by session
}

type offeredRounds struct {
	computer string
	rounds   map[string]int // by tool
}

func (t *toolRounds) put(session, computer string, offers []toolbox.Offer) {
	x := offeredRounds{computer, map[string]int{}}
	for _, o := range offers {
		x.rounds[o.Tool] = o.Round
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.all == nil {
		t.all = map[string]offeredRounds{}
	}
	t.all[session] = x
}

// get gives 0 if that is not known.
func (t *toolRounds) get(session, computer, tool string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if x := t.all[session]; x.computer == computer {
		return x.rounds[tool]
	}
	return 0
}

func (t *toolRounds) forget(session string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.all, session)
}

var toolCallID = regexp.MustCompile(`^[a-z0-9]{16,64}$`)

const (
	maxToolInput = 32 << 10
	maxToolCalls = 8 // that one session waits for
	toolOff      = "This session may not do this now. The user can change that in Workmate, under Settings, Tools. Go on without it."
)

// offerTools gives what a session may use, at the beginning of a message.
func (s *Server) offerTools(w http.ResponseWriter, r *http.Request, c caller) {
	x, err := s.toolSession(r.URL.Query().Get("session"), c)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	out := toolbox.Offers{Rules: wire.ToolRules}
	out.Offers, out.Left = s.tools.For(x)
	s.toolRounds.put(x.ID, c.id, out.Offers)
	read := map[string]bool{}
	for _, o := range out.Offers {
		if !read[o.Tool] {
			read[o.Tool] = true
			s.tools.Refresh(o.Tool)
		}
	}
	reply(w, out)
}

// callTool takes one action of a session. All that is wrong with it is said before anything goes
// to the service, so then it surely was not carried out.
func (s *Server) callTool(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.ToolCall
	if !read(w, r, 2*maxToolInput, &q) {
		return
	}
	if !toolCallID.MatchString(q.ID) || len(q.Input) > maxToolInput {
		http.Error(w, "this is too long, or it is no call", http.StatusBadRequest)
		return
	}
	x, err := s.toolSession(q.Session, c)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if s.updates.get().holds() {
		http.Error(w, tryLater, http.StatusConflict)
		return
	}
	if q.Round == 0 {
		q.Round = s.toolRounds.get(q.Session, c.id, q.Tool)
	}
	a := toolbox.Ask{Tool: q.Tool, Action: q.Action, Sum: q.Sum, Session: q.Session, Input: q.Input, Most: q.Most, Round: q.Round}
	permit, use, why := s.tools.May(a, x)
	if len(why) > 0 || use.Stricter(toolbox.Choice(q.Use)) || !slices.Equal(permit.By(), q.By) { // the app gets its list again, and looks at its half
		http.Error(w, toolOff, http.StatusForbidden)
		return
	}
	view, err := s.tools.View(q.Tool)
	if err != nil {
		toolFail(w, err)
		return
	}
	ctx, cut := context.WithCancel(s.closing.life)
	call := &toolCall{id: q.ID, session: q.Session, computer: c.id, name: view.Name, began: time.Now(), cut: cut, done: make(chan struct{})}
	// In the list first: somebody who asks for it from now on waits for the end.
	if err := s.toolCalls.add(call); err != nil {
		cut()
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err := s.tools.Note(q.ID, a, q.Again); err != nil {
		s.toolCalls.drop(call, err)
		switch {
		case errors.Is(err, toolbox.ErrDoubt):
			http.Error(w, err.Error(), http.StatusPreconditionRequired)
		case errors.Is(err, toolbox.ErrTwice), errors.Is(err, toolbox.ErrVoided):
			http.Error(w, err.Error(), http.StatusConflict)
		default:
			toolFail(w, err)
		}
		return
	}
	if !s.enter() {
		if err := s.tools.Ended(q.ID, toolbox.NotSent); err != nil {
			log.Printf("storage: %v", err)
		}
		s.toolCalls.end(call, toolbox.Result{Text: "Workmate is closing, so " + view.Name + " did not get this.", End: toolbox.NotSent})
		http.Error(w, "the server is closing", http.StatusServiceUnavailable)
		return
	}
	go func() {
		defer s.closing.work.Done()
		seq := s.tools.Seq()
		res := s.tools.Call(ctx, permit, a, func() (toolbox.Session, bool) {
			x, err := s.toolSession(q.Session, c)
			return x, err == nil && s.devices.has(c.id)
		})
		if err := s.tools.Ended(q.ID, res.End); err != nil {
			log.Printf("storage: %v", err)
		}
		s.toolCalls.end(call, res)
		if s.tools.Seq() != seq { // it was away, or its list is another one
			s.pushState()
		}
	}()
	reply(w, map[string]string{"id": q.ID})
}

// toolEnded waits a while for the end of a call. Without one, the app asks again. For a call that
// never came it says so, and that one is refused if it still comes.
func (s *Server) toolEnded(w http.ResponseWriter, r *http.Request, c caller) {
	id := r.PathValue("id")
	x := s.toolCalls.get(id)
	switch {
	case !toolCallID.MatchString(id) || x != nil && x.computer != c.id:
		http.Error(w, "there is no such call", http.StatusNotFound)
	case x == nil && s.tools.Noted(id):
		reply(w, toolbox.Result{Text: "The server of Workmate restarted in the meantime. " + unsure, End: toolbox.Unsure})
	case x == nil:
		reply(w, toolbox.Result{Text: "The service did not get this. Try again later.", End: toolbox.NotSent})
	default:
		select {
		case <-x.done:
			reply(w, x.res)
		case <-r.Context().Done():
		case <-time.After(heartbeat):
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

// toolTold is what the app says once it has the outcome of a call.
func (s *Server) toolTold(w http.ResponseWriter, r *http.Request, c caller) {
	if x := s.toolCalls.get(r.PathValue("id")); x != nil && x.computer == c.id {
		select {
		case <-x.done:
			if x.res.End != toolbox.Unsure {
				if err := s.tools.Told(x.id); err != nil {
					fail(w, err)
					return
				}
			}
		default: // nobody can know it yet
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (t *toolCalls) get(id string) *toolCall {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.all[id]
}

func (t *toolCalls) add(x *toolCall) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.all == nil {
		t.all = map[string]*toolCall{}
	}
	if t.all[x.id] != nil {
		return toolbox.ErrTwice
	}
	busy := 0
	for id, y := range t.all {
		if !y.over.IsZero() && time.Since(y.over) > farKeep {
			delete(t.all, id)
		} else if y.over.IsZero() && y.session == x.session {
			busy++
		}
	}
	if busy >= maxToolCalls {
		return errors.New("this session waits for enough already")
	}
	t.all[x.id] = x
	return nil
}

// drop forgets a call that did not begin.
func (t *toolCalls) drop(x *toolCall, err error) {
	t.end(x, toolbox.Result{Text: "Workmate did not send this: " + err.Error() + ".", End: toolbox.NotSent})
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.all, x.id)
}

func (t *toolCalls) end(x *toolCall, res toolbox.Result) {
	t.mu.Lock()
	defer t.mu.Unlock()
	x.cut()
	if x.why != "" && res.End == toolbox.Unsure {
		res.Text = x.why + " " + unsure
	}
	x.res, x.over = res, time.Now()
	close(x.done)
}

// stop cuts calls off, and reports whether there was one.
func (t *toolCalls) stop(why string, which func(*toolCall) bool) (any bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, x := range t.all {
		if x.over.IsZero() && which(x) {
			x.why, any = why, true
			x.cut()
		}
	}
	return any
}

// steps lists the calls that go on. An update waits for them, because the server is replaced too.
func (t *toolCalls) steps() (out []wire.Step) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, x := range t.all {
		if x.over.IsZero() {
			out = append(out, wire.Step{ID: x.id, Session: x.session, Kind: wire.StepRuns, Tool: x.name, Text: clip("asks "+strings.TrimSpace(x.name), 300), Since: x.began.UnixMilli()})
		}
	}
	return out
}

// ToolSteps are the calls of tools that go on now.
func (s *Server) ToolSteps() []wire.Step { return s.toolCalls.steps() }
