package store

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

// A lead can take over from an earlier one. All that says so is one file, that of the new lead, and it
// appears whole or not at all. So at each moment, also after a crash, one of the two leads, and never both
// or none. The step in the earlier one, and who leads its sessions, follow from that file.

const takingExt = ".taking" // the file of a new lead that is not there yet

// Why a lead cannot be taken over from.
var (
	ErrNoLead  = errors.New("only from a lead can another one take over")
	ErrPassed  = errors.New("another lead took over from this one already")
	ErrWorks   = errors.New("this lead is still at work; stop it first, or wait until it is at rest")
	ErrWaits   = errors.New("a message still waits for this lead; take it back first, or wait until it is done")
	ErrLimited = errors.New("this lead waits for a usage limit and then goes on; stop it first")

	errStopped = errors.New("stopped here by a test")
)

// passedOn is who took over from whom, for the whole store. It is taken last.
type passedOn map[string]string

// now is the lead that leads in the place of this one, or this one itself.
func (p passedOn) now(id string) string {
	for n := 0; p[id] != "" && n <= len(p); n++ {
		id = p[id]
	}
	return id
}

// take has a new lead lead for all those before it.
func (p passedOn) take(id string, t *wire.Takeover) {
	for _, x := range append([]string{t.From}, t.Older...) {
		p[x] = id
	}
}

// LeadNow is the lead that took over from this one in the end, or this one itself.
func (s *Store) LeadNow(id string) string {
	s.passing.RLock()
	defer s.passing.RUnlock()
	return s.passed.now(id)
}

// Earlier lists the leads from which this one took over, the last one first.
func (s *Store) Earlier(id string) []string {
	ses, err := s.get(id)
	if err != nil || ses.took == nil {
		return nil
	}
	return append([]string{ses.took.From}, ses.took.Older...)
}

// TookOver gives all that a lead got when it took over, or nil. Began says that a conversation with an
// agent began since.
func (s *Store) TookOver(id string) (t *wire.Takeover, began bool) {
	ses, err := s.get(id)
	if err != nil {
		return nil, false
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.took, ses.agent != ""
}

// row is a session as it is now. What its file says of who leads it can be of an earlier lead. It needs
// the lock of the session.
func (s *Store) row(ses *session) wire.Session {
	x := ses.sum
	s.passing.RLock()
	defer s.passing.RUnlock()
	if len(s.passed) == 0 {
		return x
	}
	x.Parent, x.Asker = s.passed.now(x.Parent), s.passed.now(x.Asker)
	if next := s.passed.now(x.ID); next != x.ID {
		x.Next, x.Landings = next, nil
	}
	return x
}

// takes follows the step with which a new lead began: it knows what the earlier one was told.
func (s *session) takes(ev wire.Event) {
	t := ev.Took
	if t == nil || s.sum.Role != wire.Lead {
		return
	}
	all := *t
	all.At = ev.At
	s.took, s.sum.Took = &all, all.ForPage()
	s.heard, s.upto, s.waited, s.under = map[string]int64{}, map[string]int64{}, map[string]int64{}, map[string]int64{}
	for _, x := range t.Heard {
		for to, seq := range map[*map[string]int64]int64{&s.heard: x.About, &s.upto: x.Upto, &s.waited: x.Waits, &s.under: x.Under} {
			if seq > 0 {
				(*to)[x.Session] = seq
			}
		}
	}
	s.told, s.knows = map[wire.Fault]bool{}, map[wire.Checked]bool{}
	for _, f := range t.Faults {
		s.told[f] = true
	}
	for _, c := range t.Checks {
		s.knows[c] = true
	}
}

// wasTold is that of a lead, for the next one.
func (s *session) wasTold(t *wire.Takeover) {
	of := map[string]*wire.HeardOf{}
	put := func(from map[string]int64, to func(*wire.HeardOf) *int64) {
		for id, seq := range from {
			if of[id] == nil {
				of[id] = &wire.HeardOf{Session: id}
			}
			*to(of[id]) = seq
		}
	}
	put(s.heard, func(x *wire.HeardOf) *int64 { return &x.About })
	put(s.upto, func(x *wire.HeardOf) *int64 { return &x.Upto })
	put(s.waited, func(x *wire.HeardOf) *int64 { return &x.Waits })
	put(s.under, func(x *wire.HeardOf) *int64 { return &x.Under })
	for _, x := range of {
		t.Heard = append(t.Heard, *x)
	}
	slices.SortFunc(t.Heard, func(a, b wire.HeardOf) int { return strings.Compare(a.Session, b.Session) })
	for f := range s.told {
		t.Faults = append(t.Faults, f)
	}
	for c := range s.knows {
		t.Checks = append(t.Checks, c)
	}
	for _, x := range s.lands {
		if x.open() || !x.told {
			t.Lands = append(t.Lands, x.Land)
		}
	}
}

// mayPass says why nobody can take over from this lead now.
func (s *session) mayPass() error {
	switch {
	case s.gone:
		return ErrUnknown
	case s.sum.Role != wire.Lead:
		return ErrNoLead
	case s.sum.Limit != nil:
		return ErrLimited
	case AtWork(s.sum) || s.sum.Parked || s.turns > 0 || len(s.asks) > 0:
		return ErrWorks
	case len(s.pending) > 0:
		return ErrWaits
	}
	return nil
}

// passes says in an earlier lead who took over, once.
func (s *session) passes(next *session) ([]wire.Event, error) {
	next.mu.Lock()
	id, title, by := next.sum.ID, next.sum.Title, next.tookBy
	next.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.passesLocked(id, title, by)
}

func (s *session) passesLocked(next, title, by string) ([]wire.Event, error) {
	if s.passedTo != "" {
		return nil, nil
	}
	return s.addLocked([]wire.Event{{Kind: wire.Passed, From: next, Text: title, By: by}})
}

// settlePassed works out who leads for whom, from all that was read. It also says it in an earlier lead
// where a stop came before that. If the disk does not take it, that lead leads nothing all the same.
func (s *Store) settlePassed() {
	list := []*session{}
	for _, ses := range s.all {
		if ses.took != nil {
			list = append(list, ses)
		}
	}
	slices.SortFunc(list, func(a, b *session) int {
		if n := len(a.took.Older) - len(b.took.Older); n != 0 {
			return n
		}
		return strings.Compare(a.sum.ID, b.sum.ID)
	})
	for _, ses := range list {
		s.passed.take(ses.sum.ID, ses.took)
	}
	for id, ses := range s.all { // the one that took over can be deleted since
		if ses.passedTo != "" && s.passed[id] == "" {
			s.passed[id] = ses.passedTo
		}
	}
	for _, ses := range list {
		if was := s.all[ses.took.From]; was != nil {
			was.passes(ses)
		}
	}
}

// TakeOver makes a lead that takes over from another one: it gets a copy of the state, and from then on
// the sessions of that one are under it. Of row the name, the title and the model count: the computer, the
// folder, the place, who it is under and the tools that it was given are those of the earlier one. First is its first message. Told is
// the step in the earlier one, or nothing if the disk did not take that: then TellPassed has to.
func (s *Store) TakeOver(before string, row wire.Session, first wire.Event) (id string, evs, told []wire.Event, err error) {
	s.creating.Lock()
	defer s.creating.Unlock()
	id = Named(row.ID)
	first.Kind = wire.User
	s.signs(id, &first)
	for range 3 { // a step can come in between, and then it reads once more
		was, err := s.Session(before)
		if err != nil {
			return "", nil, nil, err
		}
		asked, err := s.Questions(before, math.MaxInt64)
		if err != nil {
			return "", nil, nil, err
		}
		list := stateFor(was, asked, s.Stops(before), s.LeadState(before))
		evs, told, err = s.takeOver(was, id, row, first, list)
		if !errors.Is(err, errMoved) {
			return id, evs, told, err
		}
	}
	return "", nil, nil, ErrWorks
}

var errMoved = errors.New("something came in between")

// stateFor is what the new lead gets, as steps of its own. Each line keeps its name, because all of them
// go along in their order. A message gets the name of its new place, and what was struck out stays so.
func stateFor(was wire.Session, asked []Question, stops map[int64]bool, state LeadState) []wire.Event {
	const first = 2 // behind Created
	list, struck := []wire.Event{}, []wire.Event{}
	off := func(id string, x Strike) {
		struck = append(struck, wire.Event{Kind: wire.Struck, ID: id, OK: true, By: x.By, At: x.At, From: was.ID})
	}
	for _, q := range asked {
		ev := wire.Event{Kind: wire.WasAsked, ID: q.ID, At: q.At, By: q.By, From: q.From, Text: q.Text, Own: q.Own}
		if q.Kind == wire.WasAsked {
			ev.Why, ev.OK = q.Why, q.OK
		} else if early, is := stops[q.Seq]; is {
			ev.Why, ev.OK = "stopped", early
		}
		for _, f := range q.Files { // those stay with the earlier one
			ev.Files = append(ev.Files, wire.File{Name: f.Name})
		}
		list = append(list, ev)
		if q.Off {
			off(OfMessage(int64(len(list)+first-1)), state.Struck[OfMessage(q.Seq)])
		}
	}
	for _, l := range state.Lines {
		list = append(list, wire.Event{Kind: wire.KeptLine, At: l.At, Line: &l.Line})
		if x, is := state.Struck[l.ID]; is {
			off(l.ID, x)
		}
	}
	if len(was.Tasks) > 0 {
		list = append(list, wire.Event{Kind: wire.Tasks, Tasks: was.Tasks})
	}
	return append(list, struck...)
}

func (s *Store) takeOver(was wire.Session, id string, row wire.Session, first wire.Event, list []wire.Event) (evs, told []wire.Event, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, gone := s.gone[id]; gone {
		return nil, nil, ErrUnknown
	}
	if there := s.all[id]; there != nil { // the same press, once more
		if there.took == nil || there.took.From != was.ID {
			return nil, nil, ErrUnknown
		}
		return nil, nil, nil
	}
	old := s.all[was.ID]
	if old == nil {
		return nil, nil, ErrUnknown
	}
	old.mu.Lock()
	defer old.mu.Unlock()
	if s.LeadNow(was.ID) != was.ID {
		return nil, nil, ErrPassed
	}
	if err := old.mayPass(); err != nil {
		return nil, nil, err
	}
	if old.sum.Last != was.Last {
		return nil, nil, errMoved
	}
	t := &wire.Takeover{From: was.ID, Title: old.sum.Title, Kept: old.sum.Keeps.At}
	if old.took != nil {
		t.Older = append([]string{old.took.From}, old.took.Older...)
	}
	old.wasTold(t)
	t.Words = old.toldWords(0)
	first.Kind, first.Account, first.Model, first.Effort, first.Auto, first.Own = wire.User, row.Account, row.Model, row.Effort, row.Auto, row.Own
	if first.ID == "" {
		first.ID = NewID()
	}
	all := append([]wire.Event{{Kind: wire.Created, Text: row.Title, Computer: old.sum.Computer, Folder: old.sum.Folder, Place: old.sum.Place, Role: wire.Lead, From: old.sum.Parent, Along: old.sum.Along}}, list...)
	all = append(all, wire.Event{Kind: wire.Took, By: first.By, Took: t}, first)

	path := filepath.Join(s.dir, id+".jsonl")
	ses := fresh(filepath.Join(s.dir, id+takingExt), id)
	ses.in = s
	defer func() {
		if err != nil && !errors.Is(err, errStopped) {
			os.Remove(ses.path)
		}
	}()
	if s.stopsAt("begin") {
		return nil, nil, errStopped
	}
	if evs, err = ses.add(all); err != nil {
		return nil, nil, err
	}
	if s.stopsAt("written") {
		return nil, nil, errStopped
	}
	if err := os.Rename(ses.path, path); err != nil { // from here on the new one leads
		return nil, nil, err
	}
	ses.path = path
	syncDir(s.dir)
	s.all[id] = ses
	s.passing.Lock()
	s.passed.take(id, t)
	s.passing.Unlock()
	if s.stopsAt("there") {
		return nil, nil, errStopped
	}
	told, _ = old.passesLocked(id, row.Title, first.By)
	if s.stopsAt("told") {
		return nil, nil, errStopped
	}
	return evs, told, nil
}

// stopsAt lets a test end the work halfway, as if the server stopped there.
func (s *Store) stopsAt(step string) bool { return s.halfway == step }

// dropTaking clears what a stop left of leads that never were there.
func dropTaking(dir string) error {
	list, err := filepath.Glob(filepath.Join(dir, "*"+takingExt))
	for _, f := range list {
		err = errors.Join(err, os.Remove(f))
	}
	return err
}
