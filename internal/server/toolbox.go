package server

import (
	"cmp"
	"errors"
	"log"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"sync"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

// toolWay is another way to connect to a service, for a program that is built for tests only: see
// toolbox.Way.
var toolWay *toolbox.Way

func openTools(opt Options) *toolbox.Box {
	at := filepath.Join(opt.Dir, "tools")
	return toolbox.Open(toolbox.Options{Dir: at, Keys: filepath.Join(at, "keys"), Way: cmp.Or(opt.ToolWay, toolWay)})
}

// maySetTools says who may add a tool, or change what may use it. That is a window, and never a
// phone, a browser or a session. Inside an app the connection says that it is the window. A
// server elsewhere cannot tell the window of a computer from a program on it, so there each
// computer also looks at a yes of its own.
func (s *Server) maySetTools(c caller) bool {
	return c.person || c.isComputer && s.opt.Own == ""
}

const errToolWindow = "only the window of Workmate on a computer can add or change a tool"

// toolFail answers with what went wrong. The errors of a tool are sentences for a person, without
// anything that the service said.
func toolFail(w http.ResponseWriter, err error) {
	for _, x := range []struct {
		err  error
		code int
	}{{toolbox.ErrNoTool, http.StatusNotFound}, {toolbox.ErrOld, http.StatusConflict}, {toolbox.ErrBroken, http.StatusConflict}, {toolbox.ErrKeyFile, http.StatusConflict}, {toolbox.ErrOldApp, http.StatusConflict}, {toolbox.ErrDirect, http.StatusForbidden}, {toolbox.ErrWider, http.StatusForbidden}, {toolbox.ErrPhone, http.StatusForbidden}, {toolbox.ErrOther, http.StatusConflict}} {
		if errors.Is(err, x.err) {
			http.Error(w, x.err.Error(), x.code)
			return
		}
	}
	for _, x := range []error{toolbox.ErrAddress, toolbox.ErrInward, toolbox.ErrAway, toolbox.ErrSlow, toolbox.ErrTooMuch, toolbox.ErrElse, toolbox.ErrSignIn, toolbox.ErrNoTools, toolbox.ErrMany,
		toolbox.ErrRefused, toolbox.ErrOwnApp, toolbox.ErrNoWay, toolbox.ErrBack, toolbox.ErrTry, toolbox.ErrNotYou, toolbox.ErrName, toolbox.ErrTooMany, toolbox.ErrRules} {
		if errors.Is(err, x) {
			http.Error(w, x.Error(), http.StatusBadRequest)
			return
		}
	}
	fail(w, err)
}

// ToolList is what a page gets.
type toolList struct {
	Tools  []toolRow   `json:"tools"`
	Broken string      `json:"broken,omitempty"`
	Rules  int         `json:"rules"` // the number of the rules that this server knows
	May    bool        `json:"may"`   // this device may change them, as far as the server can tell
	Places []toolPlace `json:"places"`
}

// toolRow is a tool, with how it is on each computer where it is on.
type toolRow struct {
	toolbox.View
	On map[string]toolbox.On `json:"on"`
}

// toolHalves are what the computers allow, by ID, as each of them said since this server started.
// Only pages go by it: the app looks at its own half before each call, and May never asks for it.
type toolHalves struct {
	mu  sync.Mutex
	all map[string]toolbox.Half
}

func (t *toolHalves) get(computer string) (toolbox.Half, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	h, ok := t.all[computer]
	return h, ok
}

func (t *toolHalves) put(computer string, h *toolbox.Half) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if delete(t.all, computer); h == nil {
		return
	}
	if t.all == nil {
		t.all = map[string]toolbox.Half{}
	}
	t.all[computer] = *h
}

// hearsTools takes what a computer says of its own half.
func (s *Server) hearsTools(w http.ResponseWriter, r *http.Request, c caller) {
	var h toolbox.Half
	if !read(w, r, 1<<20, &h) {
		return
	}
	s.toolHalves.put(c.id, &h)
	s.tools.News()
	s.pushState()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) toolRows() []toolRow {
	out := []toolRow{}
	for _, v := range s.tools.Views() {
		x := toolRow{v, map[string]toolbox.On{}}
		for _, id := range v.Computers {
			x.On[id] = toolbox.On{Is: toolbox.IsUnknown}
			if h, ok := s.toolHalves.get(id); ok {
				x.On[id] = h.On(v, id)
			}
		}
		out = append(out, x)
	}
	return out
}

// toolPlace is a linked folder by the name that the rules of a tool have for it. The same name on
// two computers is one choice.
type toolPlace struct {
	Name      string   `json:"name"`
	Computers []string `json:"computers"`
}

func (s *Server) toolPlaces() []toolPlace {
	on := map[string][]string{}
	for _, d := range s.devices.list() {
		if !d.Computer || d.Waiting {
			continue
		}
		linked, _, _ := s.devices.places(d.ID)
		list := []wire.Folder{}
		for _, p := range linked {
			list = append(list, wire.Folder{Path: p})
		}
		for _, p := range linked {
			if name := rights.Name(list, p); name != "" && !slices.Contains(on[name], d.ID) {
				on[name] = append(on[name], d.ID)
			}
		}
	}
	out := []toolPlace{}
	for _, name := range slices.Sorted(maps.Keys(on)) {
		out = append(out, toolPlace{name, on[name]})
	}
	return out
}

// listTools is for every linked device. There is no sign-in and no whole address in it.
func (s *Server) listTools(w http.ResponseWriter, r *http.Request, c caller) {
	out := toolList{Tools: s.toolRows(), Rules: wire.ToolRules, May: s.maySetTools(c), Places: s.toolPlaces()}
	if err := s.tools.Broken(); err != nil {
		out.Broken = err.Error()
	}
	reply(w, out)
}

// setsTools is for the routes that change something.
func (s *Server) setsTools(w http.ResponseWriter, c caller) bool {
	if !s.maySetTools(c) {
		http.Error(w, errToolWindow, http.StatusForbidden)
		return false
	}
	return true
}

func by(c caller) toolbox.By { return toolbox.By{ID: c.id, Name: c.name} }

func (s *Server) toolSays(w http.ResponseWriter, v any, err error) {
	if err != nil {
		toolFail(w, err)
		s.pushState() // also what went wrong can be news, such as a sign-in that ended
		return
	}
	s.pushState()
	reply(w, v)
}

func (s *Server) addTool(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct{ Address, Name string }
	if !s.setsTools(w, c) || !read(w, r, 8<<10, &q) {
		return
	}
	v, err := s.tools.Add(r.Context(), by(c), q.Address, q.Name)
	s.toolSays(w, v, err)
}

func (s *Server) changeTool(w http.ResponseWriter, r *http.Request, c caller) {
	var q toolbox.Rules
	if !s.setsTools(w, c) || !read(w, r, 256<<10, &q) {
		return
	}
	id := r.PathValue("id")
	was, err := s.tools.View(id)
	if err != nil {
		toolFail(w, err)
		return
	}
	// A computer or a folder that is new in it has to be there now.
	for _, x := range q.Computers {
		if !slices.Contains(was.Computers, x) && !s.devices.isComputer(x) {
			http.Error(w, "one of these computers is not linked any more", http.StatusConflict)
			return
		}
	}
	s.moves.turn.Lock() // so that a folder that gets such a name meanwhile knows that this tool has to wait in it
	for _, f := range slices.Concat(q.Folders, q.Not) {
		if err == nil && !slices.Contains(was.Folders, f) && !slices.Contains(was.Not, f) {
			err = s.moves.named(f)
		}
	}
	if err != nil {
		s.moves.turn.Unlock()
		fail(w, err)
		return
	}
	v, err := s.tools.Set(id, by(c), q)
	s.moves.turn.Unlock()
	s.toolSays(w, v, err)
}

// beginTool gives the page where a person signs in, to the computer that listens for the answer.
func (s *Server) beginTool(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct{ Back string }
	if !s.setsTools(w, c) || !read(w, r, 8<<10, &q) {
		return
	}
	page, err := s.tools.Begin(r.Context(), r.PathValue("id"), by(c), q.Back)
	s.toolSays(w, map[string]string{"page": page}, err)
}

func (s *Server) finishTool(w http.ResponseWriter, r *http.Request, c caller) {
	var q toolbox.Answer
	if !s.setsTools(w, c) || !read(w, r, 32<<10, &q) {
		return
	}
	v, err := s.tools.Finish(r.Context(), by(c), q)
	s.toolSays(w, v, err)
}

func (s *Server) sameTool(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct {
		Seen int
		Same bool
	}
	if !s.setsTools(w, c) || !read(w, r, 8<<10, &q) {
		return
	}
	v, err := s.tools.SameAccount(r.PathValue("id"), by(c), max(q.Seen, 0), q.Same)
	s.toolSays(w, v, err)
}

// oldEnded takes the mark away that the old access may still be open: a person ended it at the service.
func (s *Server) oldEnded(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct{ Round int }
	if !s.setsTools(w, c) || !read(w, r, 8<<10, &q) {
		return
	}
	v, err := s.tools.OldEnded(r.PathValue("id"), by(c), q.Round)
	s.toolSays(w, v, err)
}

// tryTool looks again whether a tool that was away is there.
func (s *Server) tryTool(w http.ResponseWriter, r *http.Request, c caller) {
	if !s.setsTools(w, c) {
		return
	}
	v, err := s.tools.Again(r.Context(), r.PathValue("id"))
	s.toolSays(w, v, err)
}

func (s *Server) removeTool(w http.ResponseWriter, r *http.Request, c caller) {
	if !s.setsTools(w, c) {
		return
	}
	how, err := s.tools.Remove(r.Context(), r.PathValue("id"), by(c))
	s.toolSays(w, map[string]toolbox.Gone{"gone": how}, err)
}

// siftTools takes computers away from the tools that are not linked any more.
func (s *Server) siftTools() {
	for _, id := range s.tools.Computers() {
		if !s.devices.has(id) {
			if err := s.tools.Unlinked(id); err != nil {
				log.Printf("storage: %v", err)
			}
		}
	}
}

// toolSession gives what counts for a session that works on this computer now: the message of the
// turn that goes on says which account and model it is.
func (s *Server) toolSession(id string, c caller) (toolbox.Session, error) {
	sum, l, err := s.atWorkOn(id, c)
	if err != nil {
		return toolbox.Session{}, err
	}
	return s.toolAsker(sum, l, s.store.BegunBy(id)...)
}

// toolAsker is that for any session of a computer that is there, with who gave it its tools. By are the other
// sessions that began the turn that goes on, if there is one.
func (s *Server) toolAsker(sum wire.Session, l *link, by ...string) (toolbox.Session, error) {
	x, err := s.toolStands(sum, l, 0)
	if err != nil {
		return x, err
	}
	if sum.Asker != "" && !slices.Contains(by, sum.Asker) {
		by = append(by, sum.Asker)
	}
	for _, id := range by {
		x.From = append(x.From, s.toolGiver(id, l, 0))
	}
	return x, nil
}

// mostAbove is how many sessions can stand above one, which is more than there ever are.
const mostAbove = 8

// toolGiver is a session that another one got a tool or its words from, as that is now, at work or not. It is
// nil for one that is gone, or that is not of this computer.
func (s *Server) toolGiver(id string, l *link, above int) *toolbox.Session {
	sum, err := s.store.Session(id)
	if err != nil || sum.Computer != l.id || above > mostAbove {
		return nil
	}
	x, err := s.toolStands(sum, l, above)
	if err != nil {
		return nil
	}
	return &x
}

// toolStands is a session by itself, with the one that leads it, all the way up. An earlier lead leads nothing
// any more, and neither does one that was put away: see store.TakeOver.
func (s *Server) toolStands(sum wire.Session, l *link, above int) (toolbox.Session, error) {
	x := toolbox.Session{ID: sum.ID, Computer: sum.Computer, Local: sum.Own, Sandbox: sum.Place == wire.Sandbox, Led: sum.Parent != "", Along: sum.Along}
	if boss, err := s.store.Session(sum.Parent); x.Led && err == nil && !inArchive(boss) {
		x.Giver = s.toolGiver(boss.ID, l, above+1)
	}
	turn := s.store.Begun(sum.ID)
	account, model := sum.Account, sum.Model
	if turn.Account != "" {
		account, model = turn.Account, cmp.Or(turn.Model, sum.Model)
	}
	s.mu.Lock()
	list, accounts, knows := l.hello.Rights, l.hello.Accounts, l.hello.Tools
	s.mu.Unlock()
	if x.Knows = knows; knows < 1 {
		return x, errors.New("the app on this computer is too old for tools")
	}
	own := rights.Around(list, sum.Folder)
	if own == nil || sum.Apart {
		return x, nil
	}
	x.Folder = rights.Name(list, sum.Folder)
	for i := range accounts {
		if a := &accounts[i]; a.ID == account {
			x.Kind, x.Account, x.Model = a.Kind, a.Name, rights.Real(a, model)
			x.Local = x.Local || a.Kind == wire.Own
			x.Lets = rights.Level(own, a.ID, x.Model) != wire.No
		}
	}
	return x, nil
}
