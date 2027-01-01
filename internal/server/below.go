package server

import (
	"errors"
	"net/http"
	"slices"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A person can stop or put away a lead together with the sessions below it. For each of them that is
// the same as when they do it there.

// belowOf lists the sessions that a session started, and those that they started, at every depth. A
// private thread is no session, so it is never one of them.
func (s *Server) belowOf(id string) (out []wire.Session) {
	list := s.store.List()
	for ids := []string{id}; len(ids) > 0; ids = ids[1:] {
		for _, x := range list {
			if x.Parent == ids[0] {
				out, ids = append(out, x), append(ids, x.ID)
			}
		}
	}
	return out
}

var errNotBelow = refusal{http.StatusBadRequest, "only a lead can be stopped or archived with the sessions below it"}

// stopBelow stops a session and what is below it, and names what it could not reach. What it could reach
// stops all the same. The lead comes first, so that it does not go on when the others end.
func (s *Server) stopBelow(sum wire.Session, by string) ([]string, error) {
	if sum.Role != wire.Lead {
		return nil, errNotBelow
	}
	s.supervising.Lock() // so that it starts nothing in between
	defer s.supervising.Unlock()
	var failed error
	left := []string{}
	stop := func(x wire.Session) {
		if err := s.stopOne(x, by); errors.Is(err, errAway) {
			left = append(left, x.ID)
		} else if !errors.Is(err, store.ErrUnknown) { // else it was deleted just now
			failed = errors.Join(failed, err)
		}
	}
	stop(sum)
	for _, x := range s.belowOf(sum.ID) {
		if busy(x) || x.Limit != nil || x.Role == wire.Lead || len(s.store.Lands(x.ID)) > 0 {
			stop(x)
		}
	}
	return left, failed
}

// archiveBelow puts a session away with what is below it: all of it, or nothing if one is at work.
func (s *Server) archiveBelow(sum wire.Session, by string) error {
	if sum.Role != wire.Lead {
		return errNotBelow
	}
	s.supervising.Lock()
	defer s.supervising.Unlock()
	list, steps, err := func() (list []wire.Session, steps [][]wire.Event, err error) {
		s.choosing.Lock() // so that no message comes in between
		defer s.choosing.Unlock()
		if sum, err = s.store.Session(sum.ID); err != nil {
			return nil, nil, err
		}
		list = append([]wire.Session{sum}, s.belowOf(sum.ID)...)
		for _, x := range list {
			if s.works(x) {
				return nil, nil, refusal{http.StatusConflict, "one of these sessions is still at work; stop them first"}
			}
			if err := s.moves.at(x.Computer, x.Folder); err != nil {
				return nil, nil, err
			}
		}
		list = slices.DeleteFunc(list, func(x wire.Session) bool { return x.Archived })
		for _, x := range list {
			evs, err := s.store.Append(x.ID, wire.Event{Kind: wire.Archive, OK: true, By: by})
			if err != nil && !errors.Is(err, store.ErrUnknown) {
				return list, steps, err // the disk: the same press does the rest later
			}
			steps = append(steps, evs)
		}
		return list, steps, nil
	}()
	for i, evs := range steps {
		if len(evs) > 0 {
			s.archived(list[i], evs, true)
		}
	}
	return err
}
