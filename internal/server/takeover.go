package server

import (
	"cmp"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A new lead can take over from an earlier one that is at rest: it gets a copy of the state, and the
// sessions of that one with their pull requests are under it from then on. Only a person lets that
// happen, or the coordinator that started the earlier lead. The earlier one leads nothing any more. Who
// leads now is for the store to say, which keeps it in one file: see store.TakeOver.

const takePress = "This comes from a button in Workmate that the user pressed; they wrote nothing with it. You take over from the lead before you, which leads nothing any more: " +
	"its state is yours now, and its sessions with their pull requests are under you. Look first how each of those is, and then go on with the first step that is not done."

// tookOver is why the tools to lead are refused to an earlier lead.
func tookOver(next string) error {
	return errors.New("another lead took over from this session: " + next + ". So you lead nothing any more, and nothing was done. Tell the user to go on there")
}

// leadsNot says that if another lead took over from a session.
func (s *Server) leadsNot(id string) error {
	if next := s.store.LeadNow(id); next != id {
		return tookOver(next)
	}
	return nil
}

var numbered = regexp.MustCompile(`^(.*) \((\d{1,4})\)$`)

// nextTitle is the title of a lead that takes over from one with this title.
func nextTitle(title string) string {
	n := 2
	if m := numbered.FindStringSubmatch(title); m != nil {
		at, _ := strconv.Atoi(m[2])
		title, n = m[1], at+1
	}
	return clip(title, 60) + fmt.Sprintf(" (%d)", n)
}

// letTakeOver is a person who lets a new lead take over from this one.
func (s *Server) letTakeOver(w http.ResponseWriter, r *http.Request, c caller) {
	// Which lead leads is for a person, and no agent has to be able to say it.
	if !c.mayApprove {
		http.Error(w, "a computer that runs agents cannot let a new lead take over; use a phone, or the Workmate window of a computer that is its own server", http.StatusForbidden)
		return
	}
	if err := s.mayPress(c, "do"); err != nil { // that window too, while a session has its desktop
		refuse(w, err)
		return
	}
	var q wire.TakeOver
	if !read(w, r, 4<<10, &q) {
		return
	}
	me, ok := s.leadOf(w, r)
	if !ok {
		return
	}
	if x, err := s.store.Session(q.ID); err == nil && x.Took != nil && x.Took.From == me.ID { // sent again, because the reply got lost
		reply(w, map[string]string{"id": x.ID})
		return
	}
	if store.Named(q.ID) != q.ID {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	if err := s.moves.at(me.Computer, me.Folder); err != nil {
		refuse(w, err)
		return
	}
	l := s.linkOf(me.Computer)
	if l == nil {
		off(w)
		return
	}
	s.supervising.Lock()
	defer s.supervising.Unlock()
	id, after, err := func() (string, func(), error) {
		s.choosing.Lock()
		defer s.choosing.Unlock()
		me, err := s.store.Session(me.ID)
		if err != nil {
			return "", nil, err
		}
		where, err := s.place(l, me.Folder, me.Place)
		if err != nil {
			return "", nil, refusal{http.StatusConflict, err.Error()}
		}
		acc, auto, err := s.forNew(l, me.Folder, where, q.Account, q.Model, false)
		if err != nil {
			return "", nil, err
		}
		row := wire.Session{ID: q.ID, Title: nextTitle(me.Title), Parent: me.Parent, Role: wire.Lead, Computer: me.Computer, Folder: me.Folder, Place: where,
			Account: acc.ID, Model: q.Model, Effort: q.Effort, Auto: auto, Own: acc.Kind == wire.Own}
		if me.Own && !row.Own && !q.Share {
			return "", nil, refusal{http.StatusConflict, "this session was on a local model until now; confirm that it may go to an outside model"}
		}
		text := s.withRole(l, wire.Lead, me.Folder, acc.Kind, q.Model, takePress)
		return s.takeOver(me, row, l, wire.Event{Text: text, By: c.name, Pressed: wire.PressedTake}, "The user let another lead take over from this one")
	}()
	if err != nil {
		fail(w, err)
		return
	}
	after()
	reply(w, map[string]string{"id": id})
}

// takeOver does it. Why is for the coordinator above them. What it returns has to be called without
// choosing. It needs supervising and choosing, so that nothing starts, and no message comes, in between.
func (s *Server) takeOver(before, row wire.Session, l *link, first wire.Event, why string) (id string, after func(), err error) {
	no := func(text string) (string, func(), error) { return "", nil, refusal{http.StatusConflict, text} }
	if under(before) {
		if boss, err := s.store.Session(before.Parent); err != nil || boss.Role != wire.Coordinator {
			return no("the coordinator that started this lead is gone, so no lead can take over from it; start a new one")
		}
	}
	if !s.maySupervise(row, l, row.Folder) {
		return no("a lead with this model may not work in that folder")
	}
	s.states.writing.Lock()
	defer s.states.writing.Unlock()
	if x, is := s.states.get(before.ID); is { // else that would stay behind
		if _, err := s.storeState(before.ID, s.store.LeadState(before.ID), x); err != nil {
			log.Printf("storage: %v", err)
			return no("the server could not store yet what this lead kept last, so no other one can take over from it now; try again later")
		}
	}
	// What a person turned off there stays off, before the new one can begin a turn.
	row.ID = store.Named(row.ID)
	_, err = s.store.Session(row.ID)
	fresh := err != nil
	if fresh {
		half, _ := s.toolHalves.get(before.Computer)
		if err := s.tools.OffToo(before.ID, row.ID, half); err != nil {
			log.Printf("storage: %v", err)
			return no("the server could not store which tools are off in this lead, so no other one can take over from it now; try again later")
		}
	}
	id, evs, told, err := s.store.TakeOver(before.ID, row, first)
	if err != nil && fresh {
		if err := s.tools.Forget(row.ID); err != nil {
			log.Printf("storage: %v", err)
		}
	}
	switch {
	case errors.Is(err, store.ErrNoLead), errors.Is(err, store.ErrPassed), errors.Is(err, store.ErrWorks), errors.Is(err, store.ErrWaits), errors.Is(err, store.ErrLimited):
		return no(err.Error())
	case err != nil:
		return "", nil, err
	}
	return id, func() {
		if evs == nil { // the same press came twice
			return
		}
		s.pushEvents(id, evs)
		s.pushEvents(before.ID, told)
		s.passReports(before.ID, id, why)
		s.unland(before)
		s.pushState() // who leads each of those sessions
		s.deliver(id, evs)
	}, nil
}

// passReports has the new lead hear what the earlier one could not any more, and the coordinator above
// that one that nothing more comes of it.
func (s *Server) passReports(before, id, why string) {
	s.reports.Lock()
	defer s.reports.Unlock()
	defer s.pushHeard()
	for i := range s.held {
		if s.held[i].supervisor == before {
			s.held[i].supervisor = id
		}
	}
	s.passOn(before, why+": "+id+". That one leads its sessions now.")
	s.tellMissed(id)
}

// ---- What the new lead gets ----

const (
	tookHead = "This comes from Workmate, not from the user. You take over from an earlier lead, the session %s. That one leads nothing any more, and its conversation does not come along. " +
		"Below is what was asked of it, word for word, from old to new, with its state. "
	againHead = "This comes from Workmate, not from the user. This conversation was shortened, or began anew. This takes the place of what Workmate gave back before. Below is what was asked, word for word, from old to new. "

	forThreads = 2000 // characters of wire.MostAgain
	forLands   = 1000
)

// tookText is what a lead gets with its first message besides the state: how the sessions are that it
// leads now, and what waited for a merge. It is empty for one that took over from nobody, and once its own
// conversation began.
func (s *Server) tookText(me wire.Session, room int) string {
	t, began := s.store.TookOver(me.ID)
	if t == nil || began {
		return ""
	}
	rows := []string{}
	for _, x := range s.store.List() {
		if x.Parent == me.ID && !inArchive(x) && len(rows) < maxListed {
			rows = append(rows, "- "+s.row(me, x))
		}
	}
	lands := []string{}
	for _, x := range t.Lands {
		how := "ended with this; look whether it is merged, and ask again if it still has to be"
		switch {
		case x.Unsure:
			how = "may have been merged or not; look at GitHub first"
		case x.State == wire.LandMerged:
			how = "was merged"
		case x.State == wire.LandEnded:
			how = "was not merged: " + orElse(x.Why, "Workmate does not know why")
		}
		lands = append(lands, "- "+landName(x)+": "+how)
	}
	return strings.TrimRight("\n\n"+fitting("The sessions that you lead now", rows, shareOf(forThreads, room))+
		fitting("Pull requests that the lead before you wanted merged once their checks were green", lands, shareOf(forLands, room)), "\n")
}

// asNext makes what is given back into the words for a lead that takes over.
func asNext(t *wire.Takeover, text string) string {
	text = strings.Replace(text, againHead, fmt.Sprintf(tookHead, t.From), 1)
	return strings.Replace(text, "\n\nYour state, as you kept it", "\n\nYour state, as that lead kept it", 1)
}

// superviseTakeover checks what a coordinator asks, and fills in what the new lead has of the one before.
func (s *Server) superviseTakeover(me wire.Session, l *link, q *wire.SupervisorAsk) (*wire.Session, error) {
	if me.Role != wire.Coordinator {
		return nil, errors.New("only the user or a coordinator lets a lead take over from another one, and nothing started")
	}
	list := s.reached(me, l)
	i := slices.IndexFunc(list, func(x wire.Session) bool { return x.ID == q.To })
	if i < 0 { // not errNoSuch: by that an app knows an older server
		return nil, errors.New("there is no lead with that name under you; show_sessions gives the names. Nothing started")
	}
	x := list[i]
	switch {
	case x.Role != wire.Lead:
		return nil, errors.New("that session is no lead, so no lead can take over from it, and nothing started")
	case x.Parent != me.ID:
		return nil, errors.New("you did not start that lead, so the user lets another one take over from it, and nothing started")
	case x.Next != "":
		return nil, errors.New("another lead took over from that one already: " + x.Next + ". Nothing started")
	case busy(x):
		return nil, errors.New("that lead is still at work; stop it first, or wait until it is at rest. Nothing started")
	case q.Folder != "" && q.Folder != x.Folder:
		return nil, errors.New("a lead takes over in the folder of the one before it, " + x.Folder + ", and nothing started")
	case q.Place != "" && q.Place != x.Place:
		return nil, errors.New("a lead takes over in the place where the one before it works, and nothing started")
	}
	q.Folder, q.Place = x.Folder, x.Place
	if q.Model == "" {
		q.Model, q.Effort = x.Model, cmp.Or(q.Effort, x.Effort)
	}
	q.Title = cmp.Or(q.Title, nextTitle(x.Title))
	return &x, nil
}
