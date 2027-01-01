package server

import (
	"net/http"
	"slices"

	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

// What a session misses, and what a person chooses for just that session. The card itself is made by the
// app, because only that knows what its own computer allows.

// wantsTool looks for the tool that an agent means, and says what stops it for that session. It is for the
// app alone: no agent hears any of it.
func (s *Server) wantsTool(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct{ Session, Service, Tool string }
	if !read(w, r, 8<<10, &q) {
		return
	}
	x, err := s.toolSession(q.Session, c)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if err := s.tools.Broken(); err != nil {
		toolFail(w, err)
		return
	}
	views, names := s.tools.Views(), []string{}
	for _, v := range views {
		names = append(names, v.Name)
	}
	at := slices.IndexFunc(views, func(v toolbox.View) bool { return v.ID == q.Tool }) // that a person added for it
	if at < 0 {
		at = toolbox.Search(q.Service, names)
	}
	out := toolbox.Found{Led: x.Led || len(x.From) > 0}
	if at >= 0 {
		v, why, err := s.tools.Why(views[at].ID, x)
		if err != nil {
			toolFail(w, err)
			return
		}
		out.Tool, out.Stops = &v, why
		out.Known = toolbox.KnownAs(v.Name)
		out.Named = s.namedIn(q.Session, v.Name, out.Known)
		out.Phone = s.tools.PhoneMay(v.ID, x)
	} else {
		out.Known = toolbox.KnownAs(q.Service)
		name := out.Known
		if name == "" {
			name, _ = toolbox.Plain(q.Service, 60)
		}
		out.Named = s.namedIn(q.Session, name)
	}
	reply(w, out)
}

// namedIn says whether a person wrote one of these names in a session: yes, no, or nothing if that cannot
// be told. What another session, a page or Workmate wrote does not count, and neither does what an agent
// offered them to choose from.
func (s *Server) namedIn(session string, names ...string) string {
	said, whole := false, true
	err := s.store.Walk(session, func(ev wire.Event) {
		if ev.Kind == wire.Lost || ev.Raw != nil {
			whole = false
		}
		text, is := byPerson(ev)
		if !is || ev.By == wire.Self {
			return
		}
		if ev.Answers != nil {
			text = ev.Answers.Words
		}
		said = said || slices.ContainsFunc(names, func(n string) bool { return toolbox.Says(text, n) })
	})
	switch {
	case said:
		return "yes"
	case err != nil || !whole:
		return ""
	}
	return "no"
}

// toolsIn is a session as it is now, at work or not.
func (s *Server) toolsIn(id string) (toolbox.Session, wire.Session, error) {
	sum, err := s.store.Session(id)
	if err != nil {
		return toolbox.Session{}, sum, err
	}
	l := s.linkOf(sum.Computer)
	if l == nil {
		return toolbox.Session{}, sum, errAway
	}
	if sum.State == wire.Running || sum.State == wire.Asking {
		x, err := s.toolSession(id, caller{id: sum.Computer})
		return x, sum, err
	}
	x, err := s.toolAsker(sum, l)
	return x, sum, err
}

// toolHere is a tool as it is for one session.
type toolHere struct {
	ID    string           `json:"id"`
	Name  string           `json:"name"`
	On    bool             `json:"on"`
	Just  bool             `json:"just,omitempty"`  // only for this session
	Stops []toolbox.Reason `json:"stops,omitempty"` // of both halves
	Over  []toolbox.Reason `json:"over,omitempty"`  // those of the server
	Sure  bool             `json:"sure"`            // its computer said what it allows
	Along bool             `json:"along,omitempty"` // who started this session gave it along
	Reads bool             `json:"reads,omitempty"` // it has only what reads, because who gave it has or gave no more
	Seq   int              `json:"seq"`
	Phone bool             `json:"phone,omitempty"` // it is off, and who may approve can turn it on from anywhere
}

// toolsOf gives the tools of a session for the line above its conversation.
func (s *Server) toolsOf(w http.ResponseWriter, r *http.Request, c caller) {
	id, out := r.PathValue("id"), struct {
		Tools []toolHere `json:"tools"`
		Away  bool       `json:"away,omitempty"` // its computer is not there, or is too old
	}{Tools: []toolHere{}}
	x, sum, err := s.toolsIn(id)
	if sum.ID == "" {
		fail(w, err)
		return
	}
	if out.Away = err != nil; err == nil && !sum.Apart && x.Folder != "" {
		half, sure := s.toolHalves.get(x.Computer)
		here := x
		here.Computer = ""
		for _, v := range s.tools.Views() {
			_, why, err := s.tools.Why(v.ID, x)
			if err != nil {
				continue
			}
			t := toolHere{ID: v.ID, Name: v.Name, Over: why, Sure: sure, Seq: v.Seq}
			t.Just, _ = s.tools.Just(v.ID, x)
			t.Along, t.Reads = s.tools.Given(v.ID, x)
			if t.Stops = slices.Clone(why); sure {
				t.Stops = toolbox.Together(why, half.Stops(v, here))
			}
			t.On = len(t.Stops) == 0
			t.Phone = !t.On && sure && !sum.Archived && s.tools.PhoneMay(v.ID, x) && half.PhoneMay(v, here)
			out.Tools = append(out.Tools, t)
		}
	} else if err != nil && !sum.Apart { // a person can still turn one off
		for _, v := range s.tools.Views() {
			t := toolHere{ID: v.ID, Name: v.Name, Seq: v.Seq}
			if _, no := s.tools.Just(v.ID, toolbox.Session{ID: id}); no {
				t.Stops = []toolbox.Reason{toolbox.NotNow}
			}
			out.Tools = append(out.Tools, t)
		}
	}
	reply(w, out)
}
