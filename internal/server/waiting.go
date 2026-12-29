package server

import (
	"cmp"
	"net/http"
	"slices"

	"github.com/leonx03/workmate/internal/wire"
)

// What waits under a coordinator: the open questions of the sessions that it leads, at
// every depth. That is for the page of a person. It goes to no model, and it gives no
// right: who may answer is up to answer, for each session, as it always was.

// waitingAsk is one of them. Way goes from the session right under the coordinator to the
// one that asks. Of a private session there is only that it waits.
type waitingAsk struct {
	Session string     `json:"session"`
	Way     []string   `json:"way"`
	Until   int64      `json:"until,omitempty"` // when it is left out, in Unix milliseconds
	Private bool       `json:"private,omitempty"`
	Event   wire.Event `json:"event"`
}

type threadAt struct {
	wire.Session
	way []string
}

// threadsUnder gives the sessions that one started, and those that these started, without
// what is out of sight and what is under that.
func threadsUnder(list []wire.Session, id string, inSight func(wire.Session) bool) (out []threadAt) {
	kids := map[string][]wire.Session{}
	for _, x := range list {
		kids[x.Parent] = append(kids[x.Parent], x)
	}
	seen := map[string]bool{id: true}
	var walk func(id string, way []string)
	walk = func(id string, way []string) {
		for _, x := range kids[id] {
			if seen[x.ID] || !inSight(x) {
				continue
			}
			seen[x.ID] = true
			at := threadAt{x, append(slices.Clone(way), x.ID)}
			out = append(out, at)
			walk(x.ID, at.way)
		}
	}
	walk(id, nil)
	return out
}

// waitsUnder tells a page what waits under a coordinator, the oldest first.
func (s *Server) waitsUnder(w http.ResponseWriter, r *http.Request, _ caller) {
	me, err := s.store.Session(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	if me.Role != wire.Coordinator {
		http.Error(w, "this session is no coordinator", http.StatusNotFound)
		return
	}
	// What was put away stays out of sight, as in the column, unless it is at work.
	inSight := func(x wire.Session) bool { return !x.Archived || busy(x) && s.linkOf(x.Computer) != nil }
	type asked struct {
		waitingAsk
		at int64
	}
	var all []asked
	for _, x := range threadsUnder(s.store.List(), me.ID, inSight) {
		asks := s.store.Asks(x.ID)
		if len(asks) == 0 {
			continue
		}
		until := s.until(x.Session)
		for _, ask := range visible(asks) {
			one := waitingAsk{Session: x.ID, Way: x.way, Until: until[ask.ID], Event: ask}
			if private(me, x.Session) {
				one = waitingAsk{Session: x.ID, Way: x.way, Private: true, Event: wire.Event{Kind: ask.Kind, ID: ask.ID}}
			}
			all = append(all, asked{one, ask.At})
		}
	}
	slices.SortStableFunc(all, func(a, b asked) int { return cmp.Compare(a.at, b.at) })
	out := make([]waitingAsk, len(all))
	for i, x := range all {
		out[i] = x.waitingAsk
	}
	reply(w, map[string]any{"asks": out})
}
