// Package store keeps sessions on disk: one file per session, one line per
// event, only ever added to.
package store

import (
	"bufio"
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/inorder"
	"github.com/leonx03/workmate/internal/wire"
)

// ErrUnknown says that there is no such session.
var ErrUnknown = errors.New("unknown session")

var goodID = regexp.MustCompile(`^[a-z0-9]{10,40}$`)

type session struct {
	passing sync.Mutex // see Passing; taken before mu
	mu      sync.Mutex
	in      *Store
	path    string
	sum     wire.Session
	starts  []int64 // where each event starts in the file
	size    int64
	agent   string
	agentOf string // the account it belongs to
	agentIs struct {
		was, src string // the name before this one, and the step that brought this one
		n        int64
	}
	old      struct{ waits, left string } // the conversation that a message with Anew leaves, and the one that was left
	turns    int                          // messages the agent took and did not finish
	asks     map[string]wire.Event
	once     map[string]bool // the questions since the last end, also with an answer: the app can tell of one again after an update
	pending  []wire.Event    // messages and answers the computer did not confirm
	there    map[string]bool // of those, the messages that wait on the computer
	now      *begun          // the turn that goes on
	does     doing           // the same turn, or the last one, for the page
	did      doing           // what that was before the last turn that a message began
	cut      *begun          // the last one, if it was cut off and nothing came after it
	wait     *wire.AtLimit   // that one waits for a usage limit; replaced, never changed
	taken    bool            // somebody wrote instead of letting a turn go on after a limit that had something open
	later    *begun          // what the agent still has to hear after an update, once the turn that goes on has ended
	behindIt bool            // the turn that ends now leaves one that waits again
	over     *begun          // the turn that ended with an error in the step before, as it would go on
	alone    *begun          // the turn that the agent began by itself, while there is no other
	turned   *wire.Turn      // what the turn that ends now took
	hits     []wire.AtLimit  // limits that its turns ended on; see Used
	fine     map[[2]string]int64
	well     struct { // the last turn that ended well, and the step with which it did
		msg wire.Event
		at  int64
	}
	last   *begun           // the last one that a message began, also after its end
	behind bool             // the agent began something in the background
	seen   map[string]int64 // highest N per Src
	gone   bool             // deleted
	halts  map[string]bool  // messages that a person stopped before their turn
	stops  map[int64]bool   // by place: messages of which a person stopped the turn, true if nothing was done yet
	ended  int64            // place of the last end of a turn
	said   []string         // the names of the last messages
	asked  int64            // place of the last message
	itself int64            // place of the last thing that the agent said in a turn that it began by itself; see Itself
	texts  []text           // what was said since the last message; see says
	whole  int64            // place of the message since which all that is said here is for the same one; see turnsTo
	heard  map[string]int64 // which message the last report was about, by the session that it came from
	upto   map[string]int64 // the last step that can be in it, if it says so
	lately map[string]int64 // when it last heard what one said by itself; see HeardItself
	waited map[string]int64 // of which wait for a usage limit it heard last, by the session that waits
	under  map[string]int64 // which end of a turn a report was for too, by the session that ended; see wire.Event.Under
	told   map[wire.Fault]bool
	checks map[pull]checks       // of its pull requests, as they were last
	knows  map[wire.Checked]bool // of a lead: the ends of checks that it was told of
	news   []news                // of a lead: what it was told by messages that wait
	untell map[int64]bool        // by place: those of them that a Stop named
	parts  parts                 // which steps are of a subagent
	short  bool                  // see Shortened
	kept   Kept
	left   []LeftOut        // the steps that nobody answered in time
	anew   int64            // place since which those count for vain
	looked int64            // place since which those count in the row
	begins []place          // of the messages with which something begins, also of reports
	lands  []landed         // in the order in which they came
	still  bool             // a person stopped it or put it away, and nobody wrote to it since
	gave   map[string]bool  // of pending, the messages that may have left the server: true if the app did not tell of it yet
	had    map[string]bool  // of pending, the messages that this app told of; it also says so when no turn begins
	reach  map[string]reach // of pending, how far the messages are that the app told more of
	bare   bool             // the last end was of nothing: the app has no work here
	back   []givenBack      // messages that no turn began with, and of which the end did not come yet
	beside map[int64]bool   // of sum.Undone, by place: the others of a turn of which one was sent again
	ends   *begun           // the turn that waited for a usage limit until a person stopped that just now
	marks  []wire.AskMark   // of a coordinator; see Marks. Replaced, never changed

	settled []wire.AskMark // of a coordinator; see MarksDone. Replaced, never changed

	choices []Choice // of a coordinator; see Choices. Replaced, never changed

	shows, showed lastShown // the last turn that shows, and what that was before the last end
	ending        *Ended    // the turn that ended with the last step, if all of it is certain
	halt          int64     // the last time that somebody stopped it

	lifted lifted       // the Stop that somebody lifted
	retell []wire.Event // see Retell

	replies []*Reply                    // that a person sent from the conversation of a coordinator
	onward  map[int64][]int64           // by the message with which a turn goes on: the one that it began with, and then those that it finishes too
	wrote   []Writer                    // everybody who gave work here, each with the first message
	tells   map[replyKey]wire.ReplyMark // of a coordinator: how each of those ended, as its conversation says
	stirs   stirs                       // since when something goes on here
	listed  int64                       // place of the newest list of steps
	closed  map[int64]shutList          // by the place of a message that made a list one line, and by that where its turn began

	lead    *leading       // of a lead; see LeadState
	pressed map[int64]bool // by place: what a person pressed in that state

	took     *wire.Takeover // of a lead that took over; set before others see this session, and never changed
	tookBy   string         // who let it
	passedTo string         // the lead that took over from this one, as its own file says; see Store.row

	presses // on messages that wait
	mixed   // whether another session has a part in what the agent does
}

// landed is a pull request that waited for its checks, or still does.
type landed struct {
	wire.Land
	told  bool // the session knows how it ended, or does not have to
	early bool // the app did not say yet that it waits, so the session thinks nothing of it
}

// Store is a folder of sessions.
type Store struct {
	dir string
	mu  sync.RWMutex
	all map[string]*session

	creating sync.Mutex // held while a session is made

	passing sync.RWMutex // for passed, and taken last
	passed  passedOn
	halfway string // where a test ends a takeover

	// Where the work had ended when reports were not kept yet. With oldItself before the name of a session it is
	// where that had ended when nobody was told yet of a turn that an agent began by itself.
	old map[string]int64

	// Deleted sessions that their computer did not hear about yet, with that
	// computer. On disk each is a file that holds only its name.
	gone map[string]string

	// Shut says why no agent gets work in a folder of a computer now, if that is so. All work
	// goes by it. It is set before anybody uses the store, and may be nil.
	Shut func(computer, folder string) error
}

// Open reads the sessions in dir, and makes the folder if needed.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	s := &Store{dir: dir, all: map[string]*session{}, gone: map[string]string{}, passed: passedOn{}}
	if err := dropTaking(dir); err != nil {
		return nil, err
	}
	deleted, err := filepath.Glob(filepath.Join(dir, "*"+goneExt))
	if err != nil {
		return nil, err
	}
	for _, f := range deleted {
		id := strings.TrimSuffix(filepath.Base(f), goneExt)
		if !goodID.MatchString(id) {
			continue
		}
		computer, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		// A crash may have come between.
		if err := os.Remove(filepath.Join(dir, id+".jsonl")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		s.gone[id] = string(computer)
	}
	var wg sync.WaitGroup
	var firstErr error
	slots := make(chan struct{}, runtime.NumCPU())
	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), ".jsonl")
		if _, deleted := s.gone[id]; deleted || !goodID.MatchString(id) {
			continue
		}
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			ses, err := load(f, id)
			s.mu.Lock()
			defer s.mu.Unlock()
			if ses != nil {
				ses.in = s
			}
			if err != nil {
				firstErr = errors.Join(firstErr, fmt.Errorf("%s: %w", f, err))
			} else if len(ses.starts) > 0 {
				s.all[id] = ses
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return s, firstErr
	}
	s.settlePassed()
	return s, s.sinceWhen()
}

// sinceWhen notes, once, which work had ended before the server knew whether
// the session that gave it had heard of that. Nobody hears of it any more.
func (s *Store) sinceWhen() error {
	path := filepath.Join(s.dir, "reports.json")
	b, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(b, &s.old); err != nil {
			s.old = nil
			log.Printf("%s is damaged and was put aside: %v", path, err)
			if err := Replace(path, path+".damaged"); err != nil {
				return err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, is := s.old[oldItself]; is {
		return nil
	}
	first := s.old == nil // else it is from before the turns that an agent begins by itself
	if first {
		s.old = map[string]int64{}
	}
	s.old[oldItself] = 0 // those are in it from now on, also if there is none
	for id, ses := range s.all {
		if first && ses.sum.Asker != "" && ses.ended > 0 {
			s.old[id] = ses.ended
		}
		if ses.itself > 0 {
			s.old[oldItself+id] = ses.itself
		}
	}
	if b, err = json.Marshal(s.old); err != nil {
		return err
	}
	return WriteFile(path, b)
}

// NoneOld reports whether this is what reports.json has while it names no session. An older version has no
// mark in it.
func NoneOld(b []byte) bool {
	var old map[string]int64
	if json.Unmarshal(b, &old) != nil || old == nil {
		return false
	}
	delete(old, oldItself)
	return len(old) == 0
}

// Old reports whether the last work of a session ended before that.
func (s *Store) Old(id string) bool {
	ses, err := s.get(id)
	if err != nil {
		return true
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.ended <= s.old[id]
}

func fresh(path, id string) *session {
	return &session{path: path, sum: wire.Session{ID: id, State: wire.Idle}, asks: map[string]wire.Event{}, once: map[string]bool{}, seen: map[string]int64{}, there: map[string]bool{}}
}

func load(path, id string) (*session, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	ses := fresh(path, id)
	r := bufio.NewReaderSize(f, 256<<10)
	for {
		line, err := r.ReadBytes('\n')
		if err == io.EOF {
			// Without a line end the last write was cut off: it never happened.
			if len(line) > 0 {
				if err := f.Truncate(ses.size); err != nil {
					return nil, err
				}
			}
			for _, p := range ses.pending { // the server before this one can have passed it on
				ses.gives(CommandID(p), false)
			}
			return ses, nil
		}
		if err != nil {
			return nil, err
		}
		ses.apply(decode(line), int64(len(line)))
	}
}

func decode(line []byte) wire.Event {
	var ev wire.Event
	if json.Unmarshal(line, &ev) != nil || ev.Kind == "" {
		return wire.Event{Kind: wire.Lost}
	}
	if ev.Past {
		return past(ev)
	}
	if ev.Kind == wire.Done || ev.Kind == wire.Stopped {
		ev.Text = wire.Problem(ev.Text) // an older version kept inner words of an agent
	}
	return ev
}

// givesWork reports whether a message is work from the supervisor of this session. One
// that Workmate writes by itself never is: a report, checks that failed, a merge that
// ended. Only the one that started a lead leads it.
func (s *session) givesWork(ev wire.Event) bool {
	return ev.From != "" && ev.By != wire.Self && !ev.ByWorkmate() && (s.sum.Role == "" || ev.From == s.sum.Parent)
}

// apply moves the session on by one event that is on disk.
func (s *session) apply(ev wire.Event, size int64) {
	s.starts = append(s.starts, s.size)
	s.size += size
	ev.Seq = int64(len(s.starts))
	s.sum.Last = ev.Seq
	if ev.At > s.sum.Updated && ev.Kind != wire.Archive && ev.Kind != wire.Stands && ev.Kind != wire.PRs && ev.Kind != wire.Landing && ev.Kind != wire.Limited && ev.Kind != wire.Moved && ev.Kind != wire.Asked && ev.Kind != wire.Told && ev.Kind != wire.LeftChoice && ev.Kind != wire.Quiet && ev.Kind != wire.Showed && ev.Kind != wire.Passed && ev.Kind != wire.Counted {
		s.sum.Updated = ev.At
	}
	if ev.Src != "" && ev.N > s.seen[ev.Src] {
		s.seen[ev.Src] = ev.N
	}
	s.parted(ev)
	s.shortens(ev)
	s.goesOn(ev)
	s.choose(ev)
	s.stir(ev)
	s.leads(ev)
	state := s.sum.State
	s.ending = nil
	switch ev.Kind {
	case wire.Created:
		s.sum.Title, s.sum.Computer, s.sum.Folder, s.sum.Place, s.sum.Apart = ev.Text, ev.Computer, ev.Folder, ev.Place, ev.Apart
		s.sum.Role, s.sum.Parent, s.sum.Along = ev.Role, ev.From, ev.Along
	case wire.Lost: // it can have been a message of another session
		s.mix, s.mixGone = []string{nobodyKnows}, false
	case wire.User:
		if s.said = append(s.said, ev.ID); len(s.said) > maxSaid {
			s.said = slices.Delete(s.said, 0, len(s.said)-maxSaid)
		}
		if ev.OfState() { // it is no work, so it changes nothing of whose this is
			if s.pressed == nil {
				s.pressed = map[int64]bool{}
			}
			s.pressed[ev.Seq] = true
		} else {
			s.keepsWhose(ev)
			s.turnsTo(ev)
		}
		if ev.Cut == "" {
			byPerson := ev.From == "" && ev.Pressed != wire.PressedTool
			s.counts(ev.Seq, byPerson, (byPerson || s.givesWork(ev)) && !ev.ByWorkmate() && !ev.OfState())
		}
		if ev.Cut == "" && !ev.ByWorkmate() && !ev.OfState() && ev.Pressed != wire.PressedTool {
			if s.anew = ev.Seq; ev.From == "" {
				s.looked = ev.Seq
			}
			if !slices.ContainsFunc(s.wrote, func(w Writer) bool { return w.From == ev.From && w.Via == ev.Via }) {
				s.wrote = append(s.wrote, Writer{ev.From, ev.Via, ev.Seq})
			}
		}
		if ev.Cut == "" {
			s.begins = append(s.begins, place{ev.Seq, ev.At})
		}
		s.hearsNews(ev)
		for _, x := range ev.Under {
			if s.under == nil {
				s.under = map[string]int64{}
			}
			s.under[x.Session] = x.Seq
		}
		if ev.Cut == "" { // else it goes on for the same one, and a newer message may wait
			// Parked goes on first. And if this waits behind a turn that ended on a limit,
			// both have to be finished.
			if behind := s.cut != nil && s.cut.atLimit && s.wait == nil && s.atWork(); !s.sum.Parked && !behind {
				if b := s.cut; b != nil && b.atLimit {
					s.taken = s.taken || b.held
					if note := b.heard(); note != "" && !b.did {
						s.later = b.tell(note)
					}
				}
				s.cut = nil
			}
			if ev.Reply() {
				s.replies = append(s.replies, &Reply{Seq: ev.Seq, At: ev.At, Via: ev.Via, Shows: ev.Shows, Pressed: ev.Pressed, From: s.going(ev.Seq)})
			}
		}
		// It goes on with what was cut off. After an update only a parked turn goes on, and else
		// this is a note about what has ended.
		if on := ev.Cut != "" && (ev.Cut != wire.CutUpdate || s.sum.Parked); on && s.cut != nil {
			if s.onward == nil {
				s.onward = map[int64][]int64{}
			}
			s.onward[ev.Seq] = s.cut.goesOn()
		}
		if ev.Cut == wire.CutUpdate {
			s.sum.Parked = false
		}
		s.wait = nil
		s.lifts(ev.Seq, wakes(ev))
		if s.sum.State != wire.Asking {
			s.sum.State = wire.Running
		}
		s.sum.Archived = false // who goes on with it, wants to see it
		if ev.Anew {
			s.old.waits = s.agent
		}
		s.pending = append(s.pending, ev)
	case wire.Archive:
		if s.sum.Archived = ev.OK; ev.OK {
			s.looked, s.wait = ev.Seq, nil
			s.landNone("this session was put away")
		}
	case wire.Compact:
		if s.sum.State != wire.Asking {
			s.sum.State = wire.Running
		}
		s.sum.Compacting, s.sum.Packing = true, ev.At
		if !s.sum.Parked {
			s.cut, s.wait = nil, nil
		}
		s.pending = append(s.pending, ev)
	case wire.Compacting:
		if !s.sum.Compacting { // else a person asked for it, and it counts from there
			s.sum.Compacting, s.sum.Packing = true, ev.At
		}
	case wire.Compacted:
		s.sum.Compacting, s.sum.Packing = false, 0
	case wire.Measured:
		if c := ev.Context; c != nil {
			now := *c
			// While the agent does not summarise by itself, it does not say where it would.
			if old := s.sum.Context; now.Stop == 0 && old != nil && old.Size == now.Size {
				now.Stop = old.Stop
			}
			s.sum.Context = &now
		}
	case wire.Text, wire.Tool:
		s.follow(ev)
		if ev.Kind == wire.Text && ev.Tool == "" && ev.Parent == "" {
			s.says(ev.Seq, ev.Text)
		}
		if ev.Tool == wire.Self && !s.atWork() {
			break // Workmate tidies up after a turn, and nothing follows that ends it
		}
		if s.sum.State != wire.Asking {
			s.sum.State = wire.Running
		}
	case wire.Result:
		s.follow(ev)
	case wire.Ask:
		s.asks[ev.ID], s.once[ev.ID] = ev, true
		delete(s.heardYet, ev.ID)
		if s.ofSubs == nil {
			s.ofSubs = map[string]bool{}
		}
		s.ofSubs[ev.ID] = outlives(ev)
		s.sum.State = wire.Asking
	case wire.Answer:
		if ask, open := s.asks[ev.ID]; open {
			delete(s.asks, ev.ID)
			s.answered(ask, ev)
			if ev.Src == "" && ask.Computer == "" { // given on a phone, so the computer must hear it
				s.pending = append(s.pending, ev)
				if !ev.Unanswered() {
					if s.heardYet == nil {
						s.heardYet = map[string][2]int64{}
					}
					s.heardYet[ev.ID] = [2]int64{ev.Seq, ask.Seq}
				}
			}
			if ev.Nobody && !ev.OK {
				s.left = append(s.left, LeftOut{Own: s.sum.Own, ID: ev.ID, Step: stepOf(ask, s.sum.Own), Seq: ev.Seq, At: ev.At, Ask: ask.Seq, same: sameStep(ask)})
			} else if !ev.Unanswered() {
				s.anew = ev.Seq
				s.deals(ask, ev)
				s.counts(ev.Seq, true, true)
				s.lifts(ev.Seq, true)
			}
		} else if ev.By == "cancelled" && ev.Src != "" {
			s.withdrawn(ev.ID)
		} else if ev.Src != "" { // it repeats what the agent heard
			// Or a person was first in the window of the computer, and the refusal came too late there.
			if !ev.Unanswered() && slices.ContainsFunc(s.left, func(x LeftOut) bool { return x.ID == ev.ID }) {
				s.counts(ev.Seq, true, true)
				s.lifts(ev.Seq, true)
			}
			if delete(s.heardYet, ev.ID); ev.OK {
				s.ranAfterAll(ev)
			}
		}
		if len(s.asks) == 0 && s.sum.State == wire.Asking {
			s.sum.State = wire.Running
			if s.stayed { // the turn before it ended already
				s.rests()
			}
		}
	case wire.Got:
		s.bare = false // what it tells of now came after that end
		if stop, is := strings.CutPrefix(ev.ID, "stop:"); is && s.alone != nil && s.alone.stop == stop {
			s.alone.stop = ""
		}
		if id, waits := strings.CutPrefix(ev.ID, wire.Has); waits {
			if slices.ContainsFunc(s.pending, func(p wire.Event) bool { return CommandID(p) == id }) {
				s.there[id] = true
				s.gives(id, false)
				if s.had == nil {
					s.had = map[string]bool{}
				}
				s.had[id] = true
				s.reaches(id, reach{given: s.reach[id].given, cuts: ev.Cuts, why: ev.Why})
			}
			break
		}
		sent := s.reach[ev.ID].given
		delete(s.reach, ev.ID)
		delete(s.taking, ev.ID)
		delete(s.sends, ev.ID)
		// Only an app that tells of a message before its turn also says when none begins.
		knows := s.there[ev.ID] || s.had[ev.ID] || ev.Src == ""
		delete(s.there, ev.ID)
		delete(s.had, ev.ID)
		delete(s.gave, ev.ID)
		own := s.alone
		keep := s.pending[:0]
		for _, p := range s.pending {
			if CommandID(p) != ev.ID {
				keep = append(keep, p)
			} else if ForAgent(p.Kind) {
				if knows && !ev.OK {
					s.back = append(s.back, givenBack{p, s.halts[ev.ID], sent, own})
					s.unlooks(p.Seq)
				}
				halted, first := s.halts[ev.ID] && !ev.OK, s.turns == 0
				if halted && (knows || first) {
					if s.neverGot(p.Seq); knows {
						s.reopens(p.Seq, ev.Seq)
					}
				}
				if ev.OK && !s.halts[ev.ID] {
					s.goesWith(p)
				}
				if p.Anew && ev.OK && s.agent == s.old.waits { // from here on nobody goes back to that conversation
					s.old.left = s.agent
				}
				s.begin(p, ev.OK)
				s.now.unsure = halted && !knows && first
				if s.turns == 0 {
					s.now.got = ev.Seq
				}
				s.turns++
			}
		}
		s.pending = keep
	case wire.Given:
		s.isGiven(ev)
	case wire.Read:
		s.isRead(ev)
	case wire.TakeBack:
		s.takesBack(ev)
	case wire.SendNow:
		s.sendsNow(ev)
	case wire.Agent:
		if ev.ID != s.agent {
			s.agentIs.was, s.agentIs.src, s.agentIs.n = s.agent, ev.Src, ev.N
		}
		s.agent, s.agentOf = ev.ID, ev.Account
	case wire.Branch:
		s.sum.Branch = ev.Text
		if ev.Folder != "" {
			s.sum.Dir = ev.Folder
		}
		if ev.Detail != "" {
			s.sum.Base = ev.Detail
		}
	case wire.Moved:
		s.sum.Folder = ev.Folder
		if ev.Detail != "" {
			s.sum.Dir = ev.Detail
		}
		if ev.Text != "" {
			s.sum.Title = ev.Text
		}
	case wire.Tasks:
		s.keepsList(ev)
	case wire.Took:
		s.tookBy = ev.By
		s.takes(ev)
	case wire.Passed:
		s.passedTo = ev.From
		s.landNone("another lead took over")
	case wire.Stands:
		s.sum.Work = ev.Work
	case wire.KeptState:
		s.kept.State, s.kept.At = ev.Text, ev.At
	case wire.Decided:
		if d := ev.Decision; d != nil {
			// A new list, because the one before can be in use.
			list := slices.Clone(s.kept.Decisions)
			if i := slices.IndexFunc(list, func(x wire.Decision) bool { return x.ID == d.ID }); i >= 0 {
				list[i] = *d
			} else {
				list = append(list, *d)
			}
			s.kept.Decisions = list
		}
	case wire.Asked:
		if m := ev.Asked; m != nil {
			s.marks = slices.DeleteFunc(slices.Clone(s.marks), m.Same)
			s.settled = slices.DeleteFunc(slices.Clone(s.settled), m.Same)
			switch m.How {
			case "", wire.AskLeft:
				s.marks = append(s.marks, *m)
			case wire.AskApproved, wire.AskRefused:
				if s.settled = append(s.settled, *m); len(s.settled) > mostSettled {
					s.settled = s.settled[1:]
				}
			}
		}
	case wire.Told:
		if m := ev.Told; m != nil {
			if s.tells == nil {
				s.tells = map[replyKey]wire.ReplyMark{}
			}
			s.tells[replyKey{m.Session, m.Seq}] = *m
			if m.Shows && (m.How == wire.ReplyDone || m.How == wire.ReplyFailed) {
				s.sum.Answered = ev.Seq
			}
		}
	case wire.PRs:
		s.sum.PRs = fitting(ev.PRs)
		s.checks, _ = checksOf(s.checks, ev.PRs)
		for _, c := range ev.Checks {
			x := s.checks[pull{c.Repo, c.Number}]
			x.news = true
			s.checks[pull{c.Repo, c.Number}] = x
		}
	case wire.Landing:
		if ev.Landing != nil {
			s.land(*ev.Landing)
		}
	case wire.Turned:
		if ev.Turn != nil && !ev.Turn.Own {
			s.turned = ev.Turn
		}
	case wire.Limited:
		s.limit(ev)
	case wire.Quiet:
		s.hide(ev)
	case wire.Counted:
		s.counted(ev)
	case wire.Showed:
		if s.now != nil {
			s.now.showed = true
		}
	case wire.Halt:
		if ev.ID != "" && s.alone != nil {
			s.alone.stop, s.alone.ends = ev.ID, s.alone.main // what it does once its subagent ends is not stopped yet
		}
		if s.alone != nil { // what it said in the turn that is stopped now is told to nobody
			s.itself = s.alone.was
		}
		if ev.Alone {
			break
		}
		s.sum.Halter, s.halt, s.shows.well, s.lifted = ev.By, ev.Seq, false, lifted{}
		if s.wait != nil {
			s.stopped(s.cut)
			s.ends = s.cut
			s.cut, s.wait, s.later = nil, nil, nil
		}
		for _, name := range ev.Names {
			s.halting(name)
			if msg, waits := s.waitsFor(name); waits && msg.ByWorkmate() {
				if s.untell == nil {
					s.untell = map[int64]bool{}
				}
				s.untell[msg.Seq] = true
			}
		}
		s.stop()
		s.landNone(stoppedLand)
	case wire.Done, wire.Stopped:
		s.tookOver = s.tookOver || s.agent != ""
		was := s.sum.State
		s.sum.Compacting, s.sum.Packing = false, 0
		s.wentWell(ev)
		s.bare = ev.Src != "" && ev.Kind == wire.Done && ev.Text == "" && s.turns == 0 && s.now == nil && s.alone == nil && s.turned == nil && len(s.back) == 0 && !s.sum.Parked
		s.ending = s.endsForSure(ev)
		halted := s.now != nil && s.now.halt
		ends := s.endsReplies(ev)
		beside, own := s.isBeside(ev)
		if ev.Text != "" && !beside {
			s.says(ev.Seq, ev.Text)
		}
		undone := s.withoutPresses(s.undoes(ev))
		if s.now != nil && s.now.unsure { // now it is certain
			s.reopens(s.now.msg.Seq, ev.Seq)
		}
		s.end(ev, beside)
		s.turned = nil
		s.ended = ev.Seq
		stays := func(id string) bool {
			return (s.sum.Parked || beside || ev.Kind == wire.Done && s.ofSubs[id]) && slices.Contains(ev.Asks, id)
		}
		maps.DeleteFunc(s.asks, func(id string, _ wire.Event) bool { return !stays(id) })
		maps.DeleteFunc(s.once, func(id string, _ bool) bool { return !stays(id) })
		maps.DeleteFunc(s.heardYet, func(id string, _ [2]int64) bool { return !stays(id) })
		maps.DeleteFunc(s.ofSubs, func(id string, _ bool) bool { return !s.once[id] })
		keep := s.pending[:0]
		for _, p := range s.pending {
			if ForAgent(p.Kind) || stays(p.ID) {
				keep = append(keep, p)
			}
		}
		s.pending = keep
		s.fell, s.stayed = ev.Kind == wire.Stopped || ev.Text != "", len(s.asks) > 0
		maps.DeleteFunc(s.sends, func(_ string, x pressed) bool { return x.done && !beside }) // for that turn
		s.turns = max(s.turns-1, 0)
		if ev.Kind == wire.Stopped {
			s.turns = 0
			clear(s.there) // if the app stopped, it does not have them any more
			for name := range s.reach {
				s.lets(name)
			}
			if ev.Cut != wire.CutUpdate {
				clear(s.had) // and the next one can be older
			}
		}
		if s.behindIt && len(keep)+s.turns == 0 && !s.sum.Archived {
			s.wait = s.cut.at
		}
		s.behindIt = false
		ends(undone)
		s.sum.State, s.alone = wire.Idle, own
		if len(keep)+s.turns > 0 || s.sum.Parked || own != nil {
			s.sum.State = wire.Running
		} else if ev.Kind == wire.Stopped || ev.Text != "" || s.wait != nil {
			s.sum.State = wire.Failed
		}
		if len(s.asks) > 0 {
			s.sum.State = wire.Asking
		}
		if s.sum.State != was { // else it was at rest already
			s.sum.Ended = ev.Seq
		}
		s.showed, s.shows = s.shows, lastShown{end: ev.Seq, well: s.well.at == ev.Seq && !halted && s.well.msg.Seq >= s.halt} // a stop is also of what waited then
		s.sum.Shown = 0
		if len(undone) > 0 {
			s.addUndone(undone...)
		}
	}
	if s.sum.State != state || s.sum.At == 0 {
		s.sum.At = ev.At
	}
	s.sum.Asks = 0
	for _, ask := range s.asks {
		s.sum.Asks = max(s.sum.Asks, ask.Seq)
	}
	s.sum.LeftOut = len(s.leftSince(s.looked))
	s.sum.Cut = s.cut != nil && s.wait == nil && s.sum.State == wire.Failed
	if s.sum.Limit = nil; s.sum.State == wire.Failed {
		s.sum.Limit = s.wait
	}
	if s.sum.Limit != nil || s.sum.Cut || s.sum.Parked || s.hasMore() {
		s.keepUndone(s.outlasts) // that turn goes on, or has a button for it
	}
	s.sum.Queued = s.sum.State == wire.Running && !s.sum.Parked && s.turns == 0 && len(s.there) == 0 && s.atWork()
	s.sum.Unread = s.unread()
	s.keepNow(ev)
}

// wentWell keeps for which account and model a turn ended well, before that turn is
// forgotten: then no limit holds there any more.
func (s *session) wentWell(ev wire.Event) {
	b := s.now
	if b == nil {
		b = s.alone
	}
	if b == nil || ev.Kind != wire.Done || ev.Text != "" || s.turned == nil || s.turned.Halted || s.turned.Out == 0 {
		return
	}
	if s.fine == nil {
		s.fine = map[[2]string]int64{}
	}
	s.fine[[2]string{b.msg.Account, b.msg.Model}] = ev.At
	s.well.msg, s.well.at = b.msg, ev.Seq
}

const stoppedLand = "this session was stopped"

// land takes what is said of a pull request that waits for its checks. The server says
// first that it may, before the app hears that. So whatever a person ends has an end
// here, also if the step of the app that it waits comes later: that never makes it wait
// again. But if it turns out to be merged after all, that is so, and the session hears it.
// It also hears it if the app cannot say whether it was, because an end by a person says
// that it was not.
func (s *session) land(x wire.Land) {
	i := slices.IndexFunc(s.lands, func(y landed) bool { return y.ID == x.ID })
	if i < 0 {
		y := landed{Land: x, told: x.State != wire.LandMerged, early: x.State == wire.LandAsked}
		switch {
		case y.early && s.halted():
			y.State, y.Why = wire.LandEnded, stoppedLand
		case x.State == wire.LandWaits:
			y.State, y.Why, y.told = wire.LandEnded, neverLand, false
		}
		s.lands = append(s.lands, y)
		s.landings()
		return
	}
	y := &s.lands[i]
	switch {
	case y.State != wire.LandMerged && (x.State == wire.LandMerged || x.State == wire.LandEnded && x.Unsure && !y.Unsure):
		*y = landed{Land: x}
	case x.State == wire.LandWaits && y.early:
		was := y.Land
		*y = landed{Land: x}
		y.Since, y.State, y.Why = was.Since, was.State, was.Why
		if was.State != wire.LandAsked {
			break // it ended while this was on its way, and now the session has to know
		}
		y.State = wire.LandEnded
		switch {
		case s.halted():
			y.Why = stoppedLand
		case !strings.EqualFold(was.Repo, x.Repo) || was.Number != x.Number || was.Commit != x.Commit || was.Base != x.Base:
			y.Why = neverLand
		case len(s.sum.Landings) >= wire.MaxLands:
			y.Why = fmt.Sprintf("at most %d can wait for one session", wire.MaxLands)
		default:
			y.State = wire.LandWaits
		}
	case x.State == wire.LandWaits || x.State == wire.LandAsked:
		return
	case y.State == wire.LandAsked:
		y.State, y.Why = x.State, x.Why
	case y.State == wire.LandWaits:
		*y = landed{Land: x, told: x.State == wire.LandCancelled}
	default:
		return
	}
	s.landings()
}

const neverLand = "the server did not let this wait"

// halted reports whether a person wants nothing more of what this session did.
func (s *session) halted() bool {
	return s.sum.Archived || s.sum.Halter != "" || s.turns > 0 && s.now != nil && s.now.halt
}

// open reports whether this can still be merged, now or once the app says that it waits.
func (x landed) open() bool { return x.State == wire.LandWaits || x.State == wire.LandAsked }

// landNone ends all that waits or may begin to, because a person wants nothing more of
// this session.
func (s *session) landNone(why string) {
	s.still = true
	for i := range s.lands {
		if x := &s.lands[i]; x.open() {
			x.State, x.Why = wire.LandEnded, why
		}
	}
	s.landings()
}

// landings makes the open ones anew, because the list before can be in use.
func (s *session) landings() {
	s.sum.Landings = nil
	for _, x := range s.lands {
		if x.State == wire.LandWaits {
			s.sum.Landings = append(s.sum.Landings, x.Land)
		}
	}
}

// Landing returns what is known of a pull request that a session wanted merged, by its
// ID, also after its end.
func (s *Store) Landing(id, land string) (x wire.Land, is bool) {
	ses, err := s.get(id)
	if err != nil {
		return x, false
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if i := slices.IndexFunc(ses.lands, func(y landed) bool { return y.ID == land }); i >= 0 {
		return ses.lands[i].Land, true
	}
	return x, false
}

// Lands returns all that can still be merged for a session: what waits, and what may
// begin to. The last is in no row, because it can be that nothing comes of it.
func (s *Store) Lands(id string) (list []wire.Land) {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	for _, x := range ses.lands {
		if x.open() {
			list = append(list, x.Land)
		}
	}
	return list
}

// Landed returns those that ended without the session having heard of it. With still
// it hears nothing before somebody writes to it, because a person stopped it.
func (s *Store) Landed(id string) (list []wire.Land, still bool) {
	ses, err := s.get(id)
	if err != nil {
		return nil, false
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	for _, x := range ses.lands {
		if !x.open() && !x.told {
			list = append(list, x.Land)
		}
	}
	return list, ses.still
}

// atWork says whether a message waits for its end.
func (s *session) atWork() bool {
	return s.turns > 0 || slices.ContainsFunc(s.pending, func(p wire.Event) bool { return ForAgent(p.Kind) })
}

// ForAgent says that something is work for the agent, which ends with Done.
func ForAgent(kind string) bool { return kind == wire.User || kind == wire.Compact }

// CommandID names a message or answer, for the computer to confirm.
func CommandID(ev wire.Event) string { return ev.Kind + ":" + ev.ID }

// NewID makes a random name.
func NewID() string { return strings.ToLower(rand.Text()) }

// Named returns a name that somebody else made, or a new one if that cannot be
// one of a session or a message.
func Named(id string) string {
	if goodID.MatchString(id) {
		return id
	}
	return NewID()
}

const maxSaid = 50

// Said reports whether a session has a message with this name. When the reply to
// a message gets lost, the same one can be sent once more.
func (s *Store) Said(id, message string) bool {
	ses, err := s.get(id)
	if err != nil {
		return false
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return slices.Contains(ses.said, message)
}

// Say stores a message, unless the session has it already.
func (s *Store) Say(id string, ev wire.Event) ([]wire.Event, error) { return s.Press(id, ev, nil) }

// Press stores a message that a person pressed. Its words are made in the same lock, of what they
// missed there then, or it is refused.
func (s *Store) Press(id string, ev wire.Event, words func(Missed, *wire.Event) error) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.press(ev, words)
}

func (s *session) press(ev wire.Event, words func(Missed, *wire.Event) error) ([]wire.Event, error) {
	if slices.Contains(s.said, ev.ID) {
		return nil, nil
	}
	if words != nil {
		if err := words(s.missed(), &ev); err != nil {
			return nil, err
		}
	}
	if ev.Again > 0 && !s.isUndone(ev.Again) {
		return nil, ErrWentOn
	}
	if ev.Answers != nil {
		if err := s.mayAnswer(ev); err != nil {
			return nil, err
		}
	}
	return s.addLocked([]wire.Event{ev})
}

// Unheard returns the place of the last message of a session, if the session
// that it came from did not hear yet how that ended, or what the agent said by
// itself after that, if that is not what it heard last. Else it returns 0.
func (s *Store) Unheard(id string) int64 {
	ses, err := s.get(id)
	if err != nil {
		return 0
	}
	ses.mu.Lock()
	asker, asked, itself := s.LeadNow(ses.sum.Asker), ses.asked, s.itselfOf(ses)
	ses.mu.Unlock()
	supervisor, err := s.get(asker)
	if err != nil {
		return 0
	}
	supervisor.mu.Lock()
	heard, upto := supervisor.heard[id], supervisor.upto[id]
	supervisor.mu.Unlock()
	if heard < asked {
		return asked
	}
	if upto >= itself {
		return 0
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ses.saysAgain(upto) {
		return 0
	}
	return asked
}

// Heard returns the last message of a session of which the supervisor heard
// how it ended, or 0.
func (s *Store) Heard(supervisor, id string) int64 {
	ses, err := s.get(supervisor)
	if err != nil {
		return 0
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.heard[id]
}

// HeardUpto returns the last step of a session that can be in the last report on it, or 0 if that
// does not say so, because it is from an older server.
func (s *Store) HeardUpto(supervisor, id string) int64 {
	ses, err := s.get(supervisor)
	if err != nil {
		return 0
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.upto[id]
}

// HeardWait returns the last wait for a usage limit of a session of which the supervisor
// heard, or 0.
func (s *Store) HeardWait(supervisor, id string) int64 {
	ses, err := s.get(supervisor)
	if err != nil {
		return 0
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.waited[id]
}

// HeardUnder returns the last end of a turn of a session of which a supervisor heard with
// the report of the one that gave that work, or 0.
func (s *Store) HeardUnder(supervisor, id string) int64 {
	ses, err := s.get(supervisor)
	if err != nil {
		return 0
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.under[id]
}

// Told reports whether a supervisor was told of a fault.
func (s *Store) Told(supervisor string, f wire.Fault) bool {
	ses, err := s.get(supervisor)
	if err != nil {
		return false
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.told[f]
}

// Create starts a session with its first message. Of row, the title, the place
// where it runs and the model count. If it has a name, and there is a session
// with that already, nothing happens.
func (s *Store) Create(row wire.Session, text, by string, files ...wire.File) (string, []wire.Event, error) {
	s.creating.Lock()
	defer s.creating.Unlock()
	id := Named(row.ID)
	first := wire.Event{Kind: wire.User, ID: NewID(), Text: text, By: by, Account: row.Account, Model: row.Model, Effort: row.Effort, Auto: row.Auto, Own: row.Own, From: row.Parent, Files: files}
	s.signs(id, &first)
	s.mu.RLock()
	there := s.all[id] != nil
	_, gone := s.gone[id]
	s.mu.RUnlock()
	if gone {
		return "", nil, ErrUnknown
	} else if there {
		return id, nil, nil
	}
	ses := fresh(filepath.Join(s.dir, id+".jsonl"), id)
	ses.in = s
	evs, err := ses.add([]wire.Event{
		{Kind: wire.Created, Text: row.Title, Computer: row.Computer, Folder: row.Folder, Place: row.Place, Apart: row.Apart, Role: row.Role, From: row.Parent, Along: row.Along},
		first,
	})
	if err != nil {
		return "", nil, err
	}
	syncDir(s.dir)
	s.mu.Lock()
	s.all[id] = ses
	s.mu.Unlock()
	return id, evs, nil
}

// Settled is List with the sessions that are being made just now. After Shut began to say
// no, it misses no work that began before that.
func (s *Store) Settled() []wire.Session {
	s.creating.Lock()
	defer s.creating.Unlock()
	return s.List()
}

// Move gives a session the place that its folder has now. By how the session is, to says
// what changes, or nothing. The session was not used by that, so it keeps its place in the
// list.
func (s *Store) Move(id string, to func(wire.Session) *wire.Event) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	ev := to(s.row(ses))
	if ev == nil {
		return nil, nil
	}
	ev.Kind = wire.Moved
	return ses.addLocked([]wire.Event{*ev})
}

const goneExt = ".gone"

// Delete removes a session for good. Its computer still has to clean up: see
// Deleted.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ses := s.all[id]
	if ses == nil {
		return ErrUnknown
	}
	if ses.took != nil && s.all[ses.took.From] != nil { // or that one would lead again after the next start
		if _, err := s.all[ses.took.From].passes(ses); err != nil {
			return err
		}
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	// First the note, so that after a crash the rest still happens.
	if err := WriteFile(filepath.Join(s.dir, id+goneExt), []byte(ses.sum.Computer)); err != nil {
		return err
	}
	ses.gone = true
	delete(s.all, id)
	s.gone[id] = ses.sum.Computer
	if err := os.Remove(ses.path); err != nil {
		return err
	}
	syncDir(s.dir)
	return nil
}

// Deleted lists the deleted sessions that a computer did not clean up yet.
func (s *Store) Deleted(computer string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []string{}
	for id, c := range s.gone {
		if c == computer {
			out = append(out, id)
		}
	}
	return out
}

// Forgotten notes that the computer of a deleted session cleaned up.
func (s *Store) Forgotten(id, computer string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.gone[id]; !ok || c != computer {
		return nil
	}
	if err := os.Remove(filepath.Join(s.dir, id+goneExt)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	delete(s.gone, id)
	return nil
}

func (s *Store) get(id string) (*session, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if ses := s.all[id]; ses != nil {
		return ses, nil
	}
	return nil, ErrUnknown
}

// Append stores events, and returns the new ones with their number. When it
// returns, they are on disk.
func (s *Store) Append(id string, evs ...wire.Event) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	evs = slices.Clone(evs)
	for i := range evs {
		s.signs(id, &evs[i])
	}
	return ses.add(evs)
}

// ErrStopped says that a session hears nothing that Workmate writes by itself, because it was stopped.
var ErrStopped = errors.New("this session was stopped, and nobody wrote in it since")

// Tell stores a message that Workmate writes by itself, but not in a session that was stopped.
func (s *Store) Tell(id string, ev wire.Event) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	s.signs(id, &ev)
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ses.sum.Halter != "" {
		return nil, ErrStopped
	}
	return ses.addLocked([]wire.Event{ev})
}

// AskedBy says which computer put a question in a session, if that is not the
// app that runs its agent.
func (s *Store) AskedBy(id, ask string) string { return s.Asked(id, ask).Computer }

// Asked returns an open question of a session, or nothing.
func (s *Store) Asked(id, ask string) wire.Event {
	ses, err := s.get(id)
	if err != nil {
		return wire.Event{}
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.asks[ask]
}

// AnswerAsk stores an answer, but only to a question that is still open. With
// here it says that this one can only be approved at the computer itself.
func (s *Store) AnswerAsk(id string, ev wire.Event) (evs []wire.Event, open, here bool, err error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, false, false, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	ask, open := ses.asks[ev.ID]
	if ev.Nobody && !ses.sum.Supervised() { // a person wrote just now, so it waits
		return nil, false, false, nil
	}
	if !open || ask.Here && ev.OK {
		return nil, false, open, nil
	}
	evs, err = ses.addLocked([]wire.Event{ev})
	return evs, err == nil, false, err
}

func (s *session) add(evs []wire.Event) ([]wire.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addLocked(evs)
}

func (s *session) addLocked(evs []wire.Event) ([]wire.Event, error) {
	if s.gone {
		return nil, ErrUnknown
	}
	computer, folder := s.sum.Computer, s.sum.Folder
	for _, ev := range evs {
		if ev.Kind == wire.Created {
			computer, folder = ev.Computer, ev.Folder
		}
		if ForAgent(ev.Kind) && s.in != nil && s.in.Shut != nil {
			if err := s.in.Shut(computer, folder); err != nil {
				return nil, err
			}
		}
	}
	var buf bytes.Buffer
	var out []wire.Event
	var sizes []int64
	seen := map[string]int64{}
	once, over := map[string]bool{}, false
	dealt := map[string]bool{}
	checks := s.checks
	for _, ev := range evs {
		if ev.Src != "" {
			if ev.N <= max(s.seen[ev.Src], seen[ev.Src]) {
				continue
			}
			seen[ev.Src] = ev.N
		}
		switch ev.Kind {
		case wire.Ask:
			if once[ev.ID] || !over && s.once[ev.ID] {
				if ev.Src != "" {
					s.seen[ev.Src] = ev.N
				}
				continue // the same question, after an update
			}
			once[ev.ID] = true
		case wire.Done, wire.Stopped:
			once, over = map[string]bool{}, true
		}
		if ev.At == 0 {
			ev.At = time.Now().UnixMilli()
		}
		if ev.Kind == wire.PRs {
			checks, ev.Checks = checksOf(checks, ev.PRs)
		}
		ev.Seq = 0
		line, err := json.Marshal(ev)
		if err != nil {
			return nil, err
		}
		buf.Write(line)
		buf.WriteByte('\n')
		sizes = append(sizes, int64(len(line))+1)
		out = append(out, ev)
		if on := s.turnedOn(ev); on != nil {
			if line, err = json.Marshal(on); err != nil {
				return nil, err
			}
			buf.Write(line)
			buf.WriteByte('\n')
			sizes = append(sizes, int64(len(line))+1)
			out = append(out, *on)
		}
		for _, old := range s.forOlder(ev, dealt) {
			if line, err = json.Marshal(old); err != nil {
				return nil, err
			}
			buf.Write(line)
			buf.WriteByte('\n')
			sizes = append(sizes, int64(len(line))+1)
			out = append(out, past(old))
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	f, err := OpenToWrite(s.path, os.O_CREATE|os.O_WRONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// Written at the known end, so what a failed write left behind is replaced.
	_, err = f.WriteAt(buf.Bytes(), s.size)
	if err == nil {
		err = f.Sync()
	}
	if err != nil {
		f.Truncate(s.size)
		return nil, err
	}
	for i := range out {
		s.apply(out[i], sizes[i])
		out[i].Seq = s.sum.Last
	}
	return out, nil
}

// Events returns at most limit events with a number between after and before.
// Without after it returns the last ones, else the first ones.
func (s *Store) Events(id string, after, before int64, limit int) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ses.gone {
		return nil, ErrUnknown
	}
	from, to := max(after, 0), int64(len(ses.starts))
	if before > 0 {
		to = min(before-1, to)
	}
	if to-from > int64(limit) {
		if after > 0 {
			to = from + int64(limit)
		} else {
			from = to - int64(limit)
		}
	}
	if from >= to {
		return []wire.Event{}, nil
	}
	f, err := os.Open(ses.path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ses.read(f, make([]wire.Event, 0, to-from), from, to)
}

// read adds the steps after from, up to and with to.
func (s *session) read(f *os.File, out []wire.Event, from, to int64) ([]wire.Event, error) {
	end := s.size
	if to < int64(len(s.starts)) {
		end = s.starts[to]
	}
	buf := make([]byte, end-s.starts[from])
	if _, err := f.ReadAt(buf, s.starts[from]); err != nil {
		return nil, err
	}
	for i, line := range bytes.SplitAfter(buf, []byte{'\n'}) {
		if len(line) == 0 {
			break
		}
		ev := decode(line)
		if ev.Seq = from + int64(i) + 1; s.removed[ev.Seq] {
			ev = past(ev)
		}
		out = append(out, ev)
	}
	return out, nil
}

// parts says by their numbers which steps are of a subagent, the oldest first.
type parts struct {
	inner []int64            // of any subagent
	of    map[string][]int64 // of each: the step that began it, what it did, and its end
	open  []string           // those that did not end
}

// parted comes before all else in apply, because an answer closes its question there.
func (s *session) parted(ev wire.Event) {
	p, of := &s.parts, ev.Parent
	switch {
	case ev.Kind == wire.Answer:
		of = s.asks[ev.ID].Parent
	case ev.Kind == wire.Done || ev.Kind == wire.Stopped:
		for _, id := range p.open {
			p.of[id] = append(p.of[id], ev.Seq)
		}
		p.open = nil
		return
	}
	if of != "" {
		p.inner = append(p.inner, ev.Seq)
	} else if _, known := p.of[ev.ID]; ev.Kind == wire.Tool && ev.Tool == wire.Subagent {
		if of = ev.ID; !slices.Contains(p.open, of) {
			p.open = append(p.open, of)
		}
	} else if ev.Kind == wire.Result && known {
		of = ev.ID
		p.open = slices.DeleteFunc(p.open, func(id string) bool { return id == of })
	} else {
		return
	}
	if p.of == nil {
		p.of = map[string][]int64{}
	}
	p.of[of] = append(p.of[of], ev.Seq)
}

// Part returns the last steps before a number, at most limit, of one subagent or
// without one of the session itself. A question of a subagent that is still open
// is with both, because a person answers it in the session, and so is one that nobody
// answered. The step that began a subagent always comes with its newest ones. Since first all were looked at, and
// last is the newest step of the whole session.
func (s *Store) Part(id, of string, before int64, limit int) (evs []wire.Event, first, last int64, err error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, 0, 0, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ses.gone {
		return nil, 0, 0, ErrUnknown
	}
	last = int64(len(ses.starts))
	to := last
	if before > 0 {
		to = min(before-1, last)
	}
	var want []int64 // the newest first
	first = 1
	if of != "" {
		all := ses.parts.of[of]
		n, _ := slices.BinarySearch(all, to+1)
		from := max(n-limit, 0)
		if want = slices.Clone(all[from:n]); from > 0 {
			first = all[from]
			if before <= 0 {
				want = slices.Insert(want, 0, all[0])
			}
		}
		slices.Reverse(want)
	} else {
		asked := map[int64]bool{}
		for _, ask := range ses.asks {
			asked[ask.Seq] = true
		}
		for _, x := range ses.left {
			asked[x.Ask], asked[x.Seq] = true, true
		}
		inner := ses.parts.inner
		n, _ := slices.BinarySearch(inner, to+1)
		for seq := to; seq > 0; seq-- {
			if n > 0 && inner[n-1] == seq {
				if n--; !asked[seq] {
					continue
				}
			}
			if want = append(want, seq); len(want) == limit {
				first = seq
				break
			}
		}
	}
	if evs = make([]wire.Event, 0, len(want)); len(want) == 0 {
		return evs, first, last, nil
	}
	f, err := os.Open(ses.path)
	if err != nil {
		return nil, 0, 0, err
	}
	defer f.Close()
	// What stands together is read together.
	for i := len(want) - 1; i >= 0; i-- {
		from := want[i] - 1
		for i > 0 && want[i-1] == want[i]+1 {
			i--
		}
		if evs, err = ses.read(f, evs, from, want[i]); err != nil {
			return nil, 0, 0, err
		}
	}
	return evs, first, last, nil
}

// Walk reads a whole session, one event at a time, so that a long one does not
// have to fit in memory. What is added meanwhile does not come along.
func (s *Store) Walk(id string, each func(wire.Event)) error {
	ses, err := s.get(id)
	if err != nil {
		return err
	}
	ses.mu.Lock()
	size, gone, removed := ses.size, ses.gone, maps.Clone(ses.removed)
	ses.mu.Unlock()
	if gone {
		return ErrUnknown
	}
	f, err := os.Open(ses.path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(io.LimitReader(f, size), 64<<10)
	for seq := int64(1); ; seq++ {
		line, err := r.ReadBytes('\n')
		if err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		ev := decode(line)
		if ev.Seq = seq; removed[seq] {
			ev = past(ev)
		}
		each(ev)
	}
}

// Session returns one row.
func (s *Store) Session(id string) (wire.Session, error) {
	ses, err := s.get(id)
	if err != nil {
		return wire.Session{}, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return s.row(ses), nil
}

// Kept is what a coordinator keeps outside its conversation. It is not in the row,
// which every page gets after each step.
type Kept struct {
	State     string
	At        int64           // when that was written, or 0 if it never was
	Decisions []wire.Decision // in the order of their names, also those that were put away
}

// Kept returns that.
func (s *Store) Kept(id string) Kept {
	ses, err := s.get(id)
	if err != nil {
		return Kept{}
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.kept
}

// Marks gives the questions of other sessions that this one was told of, the oldest first:
// those that are open there, and those that nobody answered in time, because a yes can
// still turn out to have come before that.
func (s *Store) Marks(id string) []wire.AskMark {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.marks
}

const mostSettled = 50

// MarksDone gives the last questions of other sessions of which this one was told that a person
// answered them. Such an answer can still turn out to have come too late.
func (s *Store) MarksDone(id string) []wire.AskMark {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.settled
}

// AskText is what the question of a mark is about, in one line for a person. It is empty if
// that question is not there any more.
func (s *Store) AskText(m wire.AskMark) string {
	evs, err := s.Events(m.Session, m.Seq-1, m.Seq+1, 1)
	if err != nil || len(evs) != 1 || evs[0].Seq != m.Seq || evs[0].Kind != wire.Ask || evs[0].ID != m.ID {
		return ""
	}
	return short(stepOf(evs[0], true), maxLine)
}

// EndOfAsk reads how the question of a mark ended, and who answered it. An answer to one that was
// withdrawn before the agent heard it counts for nothing.
func (s *Store) EndOfAsk(m wire.AskMark) (how, by string) {
	how = wire.AskGone
	void, sub, refused := s.Withdrawn(m.Session), false, 0
	for after := m.Seq - 1; ; {
		evs, err := s.Events(m.Session, after, 0, 500)
		if err != nil || len(evs) == 0 {
			return how, ""
		}
		for _, ev := range evs {
			switch {
			case ev.Seq == m.Seq:
				sub = outlives(ev)
			case ev.Kind == wire.Answer && ev.ID == m.ID:
				switch {
				case void[ev.Seq] != 0:
					return wire.AskGone, ""
				case ev.OK:
					return wire.AskApproved, ev.By
				case ev.Nobody:
					how = wire.AskLeft // see ranAfterAll
				case how == wire.AskLeft: // the computer repeats it
				case ev.Unanswered():
					return wire.AskGone, ""
				default:
					return wire.AskRefused, ev.By
				}
			case ev.Kind == wire.Got && !ev.OK && strings.HasPrefix(ev.ID, wire.User+":"):
				refused++
			case ev.Kind == wire.Done && refused > 0 && slices.Contains(ev.Asks, m.ID): // of that message alone
				refused--
			case ev.Kind == wire.Done && !(sub && slices.Contains(ev.Asks, m.ID)), ev.Kind == wire.Stopped && !slices.Contains(ev.Asks, m.ID):
				return how, ""
			}
		}
		after = evs[len(evs)-1].Seq
	}
}

// Reply is a message that a person sent from the conversation of a coordinator.
type Reply struct {
	Seq, At int64
	Via     string // that coordinator
	Shows   bool   // the page that sent it shows the answer
	Pressed string // what a person pressed instead of writing, as in wire.Event
	From    int64  // where what went on when it came began, or its own place
	End     int64  // the step that ended its turn, or 0 as long as that goes on, or can by itself
	How     string // and how, as in wire.ReplyMark
}

// stirs is what goes on in a session, as far as its steps say. In doubt it began earlier.
type stirs struct {
	from    int64 // the first step of it; 0 if nothing goes on
	refused int   // messages that no turn began with, of which the end did not come yet
}

// stir comes with every step.
func (s *session) stir(ev wire.Event) {
	x := &s.stirs
	switch ev.Kind {
	case wire.Got, wire.Read, wire.Text, wire.Tool, wire.Result, wire.Ask, wire.Turned:
		if strings.HasPrefix(ev.ID, wire.Has) && ev.Kind == wire.Got {
			return
		}
		if x.from == 0 {
			x.from = ev.Seq
		}
		if ev.Kind == wire.Got && !ev.OK {
			x.refused++
		}
	case wire.Stopped:
		*x = stirs{}
	case wire.Done: // the end of a refused message is not that of what went on beside it
		if x.refused > 0 {
			x.refused--
		} else if s.turns < 2 { // else an older app has the next message already
			*x = stirs{}
		}
	}
}

// going gives where what goes on now began, and else the step that is given.
func (s *session) going(seq int64) int64 {
	if s.stirs.from > 0 {
		return s.stirs.from
	}
	return seq
}

// replyKey names one: the session that got it, and its place there.
type replyKey struct {
	session string
	seq     int64
}

// goesOnWith reports whether the turn of a message did not end yet. One that waits for a
// usage limit, or for an update, goes on later.
func (s *session) goesOnWith(seq int64) bool {
	in := func(b *begun) bool {
		return b != nil && (b.holds(seq) || slices.ContainsFunc(b.prior, func(p *begun) bool { return p.holds(seq) }))
	}
	return slices.ContainsFunc(s.pending, func(p wire.Event) bool { return p.Kind == wire.User && p.Seq == seq }) ||
		in(s.now) || in(s.cut) && (s.sum.Parked || s.wait != nil || s.atWork())
}

// endsReplies keeps with which step the turn of a reply ended. It comes before end, which
// forgets the turn, and what it returns after that. A turn that goes on after this gets a
// later end, so an end only counts once goesOnWith says no.
func (s *session) endsReplies(ev wire.Event) func([]wire.Undone) {
	if len(s.replies) == 0 {
		return func([]wire.Undone) {}
	}
	b, was := s.now, s.ends
	if s.sum.Parked {
		b = s.cut
	} else if b == nil {
		b = was
	}
	wrong := ev.Kind == wire.Stopped || ev.Text != ""
	how, ends := wire.ReplyDone, map[int64]string{}
	if b != nil {
		halt := b.halt || b == was || s.sum.Parked || s.turned != nil && s.turned.Halted
		of := func(said bool) string {
			switch {
			case !said && (halt || ev.Kind == wire.Stopped && ev.Cut == ""):
				return wire.ReplyUndone
			case halt:
				return wire.ReplyStopped
			case wrong:
				return wire.ReplyFailed
			}
			return wire.ReplyDone
		}
		how = of(b.said)
		all := []*begun{b}
		if b.msg.Cut != "" { // it finished these too
			all = append(all, b.prior...)
		}
		for _, p := range all {
			ends[p.seq] = how
			for _, j := range p.joined {
				ends[j.msg.Seq] = of(b.said && !j.fresh)
			}
		}
	} else if wrong {
		how = wire.ReplyFailed
	}
	return func(back []wire.Undone) {
		for _, r := range s.replies {
			if slices.ContainsFunc(back, func(x wire.Undone) bool { return !x.Sent && x.Seq == r.Seq }) { // no agent got it; another turn can go on
				r.End, r.How = ev.Seq, wire.ReplyUndone
				continue
			}
			// An older app takes more messages in one turn, and that has the name of the first.
			if is, in := ends[r.Seq]; in {
				r.End, r.How = ev.Seq, is
			} else if r.End == 0 && !s.goesOnWith(r.Seq) {
				r.End, r.How = ev.Seq, how
			}
		}
	}
}

// Replies gives those of a session, the oldest first.
func (s *Store) Replies(id string) []Reply {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.repliesNow()
}

// Onward gives, for each message with which a turn went on after it was cut off, the place of
// the message that the turn first began with, and then of those that it finishes too. A 0 is what
// no message began. A message of Workmate that is not in it begins a turn of its own.
func (s *Store) Onward(id string) map[int64][]int64 {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return maps.Clone(ses.onward)
}

// Writer is who gave work to a session: the session From, a person from the conversation of the
// coordinator Via, or with neither a person in the session itself. First is their first message.
type Writer struct {
	From, Via string
	First     int64
}

// Wrote gives everybody who ever gave work to a session, also with a message that no agent got.
func (s *Store) Wrote(id string) []Writer {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return slices.Clone(ses.wrote)
}

func (s *session) repliesNow() (list []Reply) {
	for _, r := range s.replies {
		x := *r
		if s.goesOnWith(r.Seq) {
			x.End, x.How = 0, ""
		}
		list = append(list, x)
	}
	return list
}

// NewTells gives what the conversation of a coordinator does not say yet of the replies that
// were sent from there, in the order in which they were sent. Of a session that is deleted
// nothing more comes.
func (s *Store) NewTells(id string) (out []wire.ReplyMark) {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	tells := maps.Clone(ses.tells)
	ses.mu.Unlock()
	type told struct {
		wire.ReplyMark
		at int64
	}
	var list []told
	s.mu.RLock()
	for thread, x := range s.all {
		if x == ses {
			continue
		}
		x.mu.Lock()
		for _, r := range x.repliesNow() {
			if r.Via != id {
				continue
			}
			m, key := wire.ReplyMark{Session: thread, Seq: r.Seq, Shows: r.Shows, Pressed: r.Pressed}, replyKey{thread, r.Seq}
			was, is := tells[key]
			if !is {
				list = append(list, told{m, r.At})
			}
			if m.End, m.How = r.End, r.How; was.How == "" && r.How != "" {
				list = append(list, told{m, r.At})
			}
			delete(tells, key)
		}
		x.mu.Unlock()
	}
	s.mu.RUnlock()
	for key, m := range tells {
		if m.How == "" {
			list = append(list, told{wire.ReplyMark{Session: key.session, Seq: key.seq, How: wire.ReplyStopped}, 0})
		}
	}
	inorder.SortStable(list, func(a, b told) int {
		return cmp.Or(cmp.Compare(a.at, b.at), cmp.Compare(a.Session, b.Session), cmp.Compare(a.Seq, b.Seq))
	})
	for _, x := range list {
		out = append(out, x.ReplyMark)
	}
	return out
}

// TellOf gives what the conversation of a coordinator says of a reply. Without a How it does not say
// yet how that ended.
func (s *Store) TellOf(id, thread string, seq int64) wire.ReplyMark {
	ses, err := s.get(id)
	if err != nil {
		return wire.ReplyMark{}
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.tells[replyKey{thread, seq}]
}

// ReplyText is what a person wrote in the message of a mark, and whether it went to a
// private session. Not there any more, it is empty.
func (s *Store) ReplyText(m wire.ReplyMark) (text, id string, own bool) {
	evs, err := s.Events(m.Session, m.Seq-1, m.Seq+1, 1)
	if err != nil || len(evs) != 1 || evs[0].Seq != m.Seq || !evs[0].Reply() {
		return "", "", false
	}
	return evs[0].Text, evs[0].ID, evs[0].Own
}

// Conversation returns the agent's own name for the conversation, if the last
// one was held with this account.
func (s *Store) Conversation(id, account string) string {
	ses, err := s.get(id)
	if err != nil {
		return ""
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ses.agentOf != account || ses.agent == ses.old.left {
		return ""
	}
	return ses.agent
}

// RowOf is the Src of the step that the server puts behind one of the app.
func RowOf(src string) string { return src + ":row" }

// Anew reports whether a step of the kind Agent begins another conversation than the
// last one, with any account, and has no row about that yet. The very first one is not
// anew. A write that was cut off behind the step itself left it without its row.
func (s *Store) Anew(id string, ev wire.Event) bool {
	ses, err := s.get(id)
	if err != nil {
		return false
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ev.ID != ses.agent {
		return ses.agent != "" && ev.N > ses.seen[ev.Src]
	}
	is := ses.agentIs
	return is.was != "" && is.src == ev.Src && is.n == ev.N && ses.seen[RowOf(ev.Src)] < ev.N
}

// Begun returns the message of the turn that goes on, or nothing.
func (s *Store) Begun(id string) wire.Event {
	ses, err := s.get(id)
	if err != nil {
		return wire.Event{}
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ses.now == nil {
		return wire.Event{}
	}
	return ses.now.msg
}

// MaxHistory is the most that comes along to another model, in bytes.
const MaxHistory = 60 << 10

// History tells what was said before a step, for a model that was not there.
// It begins at the last summary, if there is one. Of a long session only the
// end comes along, at most size bytes besides that summary. Skip are steps to leave out.
// What was stopped before a model got it is not in it. It is as an outside model may hear it.
func (s *Store) History(id string, before int64, size int, skip ...int64) string {
	text, _ := s.HistoryFor(false, id, before, size, nil, skip...)
	return text
}

// HistoryFor is History, for a local model if own is set. Above are messages that the model gets
// before this, so here they are only named. Whole are the messages that stand in it with all their words.
func (s *Store) HistoryFor(own bool, id string, before int64, size int, above []int64, skip ...int64) (told string, whole []int64) {
	evs, err := s.Events(id, 0, before, 2000)
	if err != nil {
		return "", nil
	}
	parts, used, never, struck := []string{}, 0, s.Never(id), s.LeadState(id).Struck
	full := false
	for _, ev := range slices.Backward(evs) {
		if ev.Kind == wire.Compacted && ev.OK && ev.Text != "" {
			if full {
				parts = append(parts, "(A part is left out here.)")
			}
			parts, full = append(parts, "Summary of what came before: "+ev.Text), false
			break
		}
		if full || slices.Contains(skip, ev.Seq) || never[ev.Seq] || ev.OfState() {
			continue // when full it still looks for a summary
		}
		if _, off := struck[OfMessage(ev.Seq)]; off {
			continue
		}
		who := map[string]string{wire.User: "User: ", wire.Text: "Assistant: ", wire.Tool: "Assistant used " + ev.Tool + ": "}[ev.Kind]
		if who == "" {
			continue
		}
		text := ev.Text
		if !own {
			text = ToldOutside(ev, text)
		}
		if ev.Cut != "" {
			text = s.WithoutStruck(id, text)
		}
		for _, f := range ev.Files {
			text += "\n[added file: " + f.Name + "]"
		}
		named := slices.Contains(above, ev.Seq)
		if named {
			text = "(the message of " + Stamp(ev.At) + ", above)"
		}
		if used += len(who) + len(text) + 2; used > size {
			full = true
			continue
		}
		parts = append(parts, who+text)
		if ev.Kind == wire.User && !named {
			whole = append(whole, ev.Seq)
		}
	}
	if full {
		parts = append(parts, "(The beginning is left out.)")
	}
	slices.Reverse(parts)
	return strings.Join(parts, "\n\n"), whole
}

// Pending returns what the computer still has to hear in this session. Answers come
// first, because a turn that goes on can need them. What goes on with a turn that was
// cut off comes before what waited behind it.
func (s *Store) Pending(id string) []wire.Event {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.inOrder()
}

func (s *session) inOrder() []wire.Event {
	out := append([]wire.Event(nil), s.pending...)
	place := func(ev wire.Event) int {
		switch {
		case ev.Kind == wire.Answer:
			return 0
		case ev.Cut != "":
			return 1
		}
		return 2
	}
	inorder.SortStable(out, func(a, b wire.Event) int { return place(a) - place(b) })
	return out
}

// Busy reports whether the agent took a message and did not finish it, or asks
// something. Known are questions that the app still has, and that do not count.
func (s *Store) Busy(id string, known ...string) bool {
	ses, err := s.get(id)
	if err != nil {
		return false
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	for ask := range ses.asks {
		if !slices.Contains(known, ask) {
			return true
		}
	}
	return ses.turns > 0
}

// List returns all sessions, the last used first.
func (s *Store) List() []wire.Session {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]wire.Session, 0, len(s.all))
	for _, ses := range s.all {
		ses.mu.Lock()
		out = append(out, s.row(ses))
		ses.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Updated > out[j].Updated })
	return out
}

// WriteFile replaces a file in one step, so a crash leaves the old or the new.
func WriteFile(path string, data []byte) error {
	if err := stands(path); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err := Replace(f.Name(), path); err != nil {
		return err
	}
	syncDir(filepath.Dir(path))
	return nil
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
}
