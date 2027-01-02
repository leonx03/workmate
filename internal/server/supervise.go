package server

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/inorder"
	"github.com/leonx03/workmate/internal/notes"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	maxAlone      = 40      // messages between sessions in a row, without one from a person
	maxSupervised = 5       // sessions that one coordinator has at work
	maxUnder      = 10      // leads of one coordinator that are not finished
	maxReport     = 4 << 10 // of an answer, for a lead that asked
	maxRead       = 12 << 10
	maxListed     = 40
	maxTasks      = 40
	maxTask       = 500 // characters, for each part of a task
	maxWith       = 10  // helpers of one piece of work
	maxLeft       = 20  // steps that nobody answered, in a report
	maxFailed     = 3   // failed checks of a pull request that are named
)

// A coordinator hears of many sessions, so it gets less of an answer: the last
// text, and of one that is longer than maxEnding only the begin and the end.
const maxEnding, endingHead, endingTail = 2000, 1500, 400

// supervise carries out what the agent of a supervisor asks. This is the wall
// around such a session: whatever its model or its skill says, it reaches the
// sessions in its own folder and the folders in it, on its own computer, and of
// those only the ones where its own account may work. A session without a role reaches none: it only
// keeps its own list of steps here.
func (s *Server) supervise(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.SupervisorAsk
	if !read(w, r, maxMessage, &q) {
		return
	}
	me, err := s.store.Session(q.Session)
	l := s.linkOf(c.id)
	if err != nil || me.Computer != c.id || me.Role == "" && q.Do != "tasks" {
		http.Error(w, "this session does not lead others", http.StatusForbidden)
		return
	}
	if l == nil { // the app knows these words, and an older one gives them to the model
		http.Error(w, "this computer has no link to the server right now, so nothing was done; try again in a moment", http.StatusForbidden)
		return
	}
	if me.State != wire.Running && me.State != wire.Asking {
		http.Error(w, "this session is not at work", http.StatusForbidden)
		return
	}
	out, err := s.supervised(me, l, q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	reply(w, out)
}

// underLock are the requests that change who works, or what is kept of that. They wait for each other,
// for a stop by a person and for a takeover.
var underLock = []string{"start", "manage", "takeover", "step", "state", "decide", "choice", "send", "stop", "archive"}

func (s *Server) supervised(me wire.Session, l *link, q wire.SupervisorAsk) (wire.SupervisorAnswer, error) {
	if slices.Contains(underLock, q.Do) {
		s.supervising.Lock()
		defer s.supervising.Unlock()
	}
	if err := s.leadsNot(me.ID); err != nil { // with the lock, so also if that happened while this was on its way
		return wire.SupervisorAnswer{}, err
	}
	if under(me) && q.Do != "look" && q.Do != "tasks" {
		if _, err := s.store.Session(me.Parent); err != nil {
			return wire.SupervisorAnswer{}, errNoSupervisor
		}
	}
	if wire.KeyChangesOpen() && slices.Contains([]string{wire.AskKey, wire.HintKey, wire.StopKey}, q.Do) {
		return wire.SupervisorAnswer{}, fitsKey(q)
	}
	if wire.PrivatesOpen(wire.PrivateReading) && (q.Do == wire.AskPrivate || q.Do == wire.StopPrivate) {
		return wire.SupervisorAnswer{}, s.asksPrivate(me, q)
	}
	switch q.Do {
	case "look":
		return s.superviseLook(me, l)
	case "archived":
		return s.superviseArchived(me, l, q), nil
	case "start", "manage", "takeover":
		return s.superviseStart(me, l, q)
	case "folders": // the app looks on its disk
		if q.Folder == "" {
			q.Folder = me.Folder
		}
		if !s.maySupervise(me, l, q.Folder) || s.ofApart(l, q.Folder) {
			return wire.SupervisorAnswer{}, errNotUnder
		}
		return wire.SupervisorAnswer{Folder: q.Folder}, nil
	case "tasks":
		return s.superviseTasks(me, q)
	case "step":
		return s.superviseStep(me, l, q)
	case "pr":
		if me.Role != wire.Coordinator {
			return wire.SupervisorAnswer{}, errors.New("only a coordinator works with pull requests")
		}
		if err := s.mayMerge(me.ID); err != nil {
			return wire.SupervisorAnswer{}, err
		}
		x, _, err := s.pullOf(me, l, q)
		if err != nil {
			return wire.SupervisorAnswer{}, err
		}
		return wire.SupervisorAnswer{Folder: x.Folder}, s.stillAt(me, l, q, false)
	case "merge":
		return s.superviseMerge(me, l, q)
	case "back":
		return s.superviseBack(me, q)
	case "state":
		return s.superviseState(me, q)
	case "decide":
		return s.superviseDecide(me, q)
	case "choice":
		return s.superviseChoice(me, l, q)
	case "nothing":
		return s.superviseNothing(me, q)
	case "waiting":
		return s.superviseWaiting(me)
	}
	// The rest is about one session.
	list := s.reached(me, l)
	i := slices.IndexFunc(list, func(x wire.Session) bool { return x.ID == q.To })
	if i < 0 {
		return wire.SupervisorAnswer{}, errNoSuch
	}
	x := list[i]
	switch q.Do {
	case "read":
		if private(me, x) {
			return wire.SupervisorAnswer{}, errPrivate
		}
		return wire.SupervisorAnswer{Text: s.row(me, x) + "\n\n" + s.said(x.ID, maxRead, 0)}, nil
	case "send":
		return s.superviseSend(me, l, x, q)
	case "stop":
		return s.superviseStop(me, l, x)
	case "archive":
		if busy(x) {
			return wire.SupervisorAnswer{}, errors.New("this session is still at work; stop it first, or wait")
		}
		if s.waitsForWork(x) {
			return wire.SupervisorAnswer{}, errors.New("this lead still has work out; stop it first, or wait")
		}
		if err := s.moves.at(x.Computer, x.Folder); err != nil {
			return wire.SupervisorAnswer{}, err
		}
		if !x.Archived {
			evs, err := s.store.Append(x.ID, wire.Event{Kind: wire.Archive, OK: true, By: me.Role, From: me.ID})
			if err != nil {
				return wire.SupervisorAnswer{}, errStorage
			}
			s.pushEvents(x.ID, evs)
			s.lost(me, x, "One of its sessions was put away before it heard how that ended.")
			s.adminDrop(s.linkOf(x.Computer), x.ID)
			s.deskDrop(x.ID)
		}
		return wire.SupervisorAnswer{Text: "Archived. The user can take it back."}, nil
	}
	return wire.SupervisorAnswer{}, errors.New("unknown request")
}

func hasPR(x wire.Session, q wire.SupervisorAsk) bool {
	return slices.ContainsFunc(x.PRs, func(p wire.PR) bool { return strings.EqualFold(p.Repo, q.Repo) && p.Number == q.Number })
}

// wasStopped reports whether a session that asks for something was stopped, also if that happened since
// it asked. In a turn that its agent began by itself there is no message to stop.
func (s *Server) wasStopped(id string) (bool, error) {
	now, err := s.store.Session(id)
	return err == nil && (now.Halter != "" || len(s.store.Halting(id)) > 0), err
}

// mayMerge refuses a merge of a session that was stopped.
func (s *Server) mayMerge(id string) error {
	stopped, err := s.wasStopped(id)
	if err == nil && stopped {
		return errors.New("this session was stopped, so nothing was merged; end your turn")
	}
	return err
}

// superviseMerge is pr for a lead. That has a word of its own, because an older app
// does not hold a lead to the rights of its coordinator.
func (s *Server) superviseMerge(me wire.Session, l *link, q wire.SupervisorAsk) (wire.SupervisorAnswer, error) {
	if me.Role != wire.Lead {
		return wire.SupervisorAnswer{}, errors.New("only a lead asks it this way")
	}
	if err := s.mayMerge(me.ID); err != nil {
		return wire.SupervisorAnswer{}, err
	}
	x, over, err := s.pullOf(me, l, q)
	if err != nil {
		return wire.SupervisorAnswer{}, err
	}
	return wire.SupervisorAnswer{Folder: x.Folder, Over: over}, s.stillAt(me, l, q, false)
}

// pullOf finds the session with a pull request that a supervisor may merge, and
// says which coordinator has to have the rights too. For a lead it has to be of a
// session that it started, and of nobody else: two sessions can work on the same
// branch, and then it is not for this one to say that it is done.
func (s *Server) pullOf(me wire.Session, l *link, q wire.SupervisorAsk) (x wire.Session, over string, err error) {
	list := s.reached(me, l)
	i := slices.IndexFunc(list, func(x wire.Session) bool { return (me.Role == wire.Coordinator || x.Parent == me.ID) && hasPR(x, q) })
	if i < 0 {
		return x, "", errNoPR
	}
	if me.Role == wire.Coordinator {
		return list[i], "", nil
	}
	earlier := s.store.Earlier(me.ID) // those lead nothing any more, and what they built themselves is the work of this one now
	if slices.ContainsFunc(s.store.List(), func(x wire.Session) bool {
		return x.ID != me.ID && x.Parent != me.ID && !slices.Contains(earlier, x.ID) && hasPR(x, q)
	}) {
		return x, "", errors.New("a session that you did not start, and that did not come to you when you took over, works on that pull request too, so it is not yours to merge; say so in your report")
	}
	return list[i], me.Parent, nil
}

// stillAt refuses to merge what another session is at work on, whoever gave it that:
// what it still commits would not be in it. That counts too for one that waits for a
// usage limit and then goes on. One of a computer that is off does
// nothing now, and one that waits for the user can do so for days. With self the one
// that merges counts too, because it does not ask this itself.
func (s *Server) stillAt(me wire.Session, l *link, q wire.SupervisorAsk, self bool) error {
	list := slices.DeleteFunc(s.store.List(), func(x wire.Session) bool {
		return x.ID == me.ID && !self || !busy(x) && !x.Limit.MayGo() || !hasPR(x, q) || s.away(x.Computer) || x.State == wire.Asking && s.onlyWaits(x.ID, q)
	})
	if len(list) == 0 {
		return nil
	}
	// Which one it is, but only of one that this session may read.
	seen := s.reached(me, l)
	for _, x := range list {
		if x.ID == me.ID {
			return errors.New("this session itself is still at work on that pull request, so nothing was merged")
		} else if !private(me, x) && slices.ContainsFunc(seen, func(y wire.Session) bool { return y.ID == x.ID }) {
			waits := ""
			if x.State == wire.Asking {
				waits = " (it waits for an answer of the user)"
			} else if x.Limit != nil {
				waits = " (it waits for the usage limit of its account)"
			}
			return fmt.Errorf("the session %s %q is still at work on that pull request%s, so nothing was merged; wait until it is finished, or stop it first", x.ID, x.Title, waits)
		}
	}
	return errors.New("a session that you may not see is still at work on that pull request, so nothing was merged; wait until it is finished, or tell the user, who can look at it and stop it")
}

// awayFor is how long a computer has to be gone before what it was doing holds
// nothing up any more. A connection that breaks comes back sooner than that, and
// meanwhile its sessions go on.
const awayFor = 2 * time.Minute

// away reports whether a computer is off. The server itself can have just started.
func (s *Server) away(computer string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	since := s.began
	if at := s.left[computer]; at.After(since) {
		since = at
	}
	return s.computers[computer] == nil && time.Since(since) >= awayFor
}

// onlyWaits reports whether the server knows for certain that nothing in a session
// runs while it waits for an answer, that its question is only about reading,
// changing a file or the web, and that the last commit of the pull request is still
// the one from before its turn began. In doubt the merge is refused.
//
// The app of the one that merges says which commit it has now, as only GitHub knows
// that. An older one does not, and then nobody can say so.
func (s *Server) onlyWaits(id string, q wire.SupervisorAsk) bool {
	var known, began, before string // the commit: as last heard, and at the start of this turn and of the one before
	open, behind := false, false    // a turn goes on; something may run in the background
	opener := ""                    // the message that opened it, until the agent does something
	steps, asks := map[string]wire.Event{}, map[string]wire.Event{}
	err := s.store.Walk(id, func(ev wire.Event) {
		if !open && (ev.Kind == wire.Ask || (ev.Kind == wire.Text || ev.Kind == wire.Tool) && ev.Tool != wire.Self) {
			// A turn without a new message: that one waited already, or the agent
			// began by itself.
			open, began = true, known
		}
		if ev.Kind == wire.Text || ev.Kind == wire.Tool {
			opener = ""
		}
		behind = behind || ev.Behind
		switch ev.Kind {
		case wire.PRs:
			known = ""
			for _, p := range ev.PRs {
				if strings.EqualFold(p.Repo, q.Repo) && p.Number == q.Number {
					known = p.Commit
				}
			}
		case wire.User, wire.Compact:
			if open {
				break
			}
			if open, began, opener = true, known, store.CommandID(ev); ev.Cut != "" { // the turn before goes on
				began = before
			}
		case wire.TakeBack:
			if ev.OK && ev.ID == opener { // no turn began with it, so none ends
				open, opener = false, ""
			}
		case wire.Tool:
			steps[ev.ID] = ev
		case wire.Result:
			delete(steps, ev.ID)
			maps.DeleteFunc(steps, func(_ string, x wire.Event) bool { return x.Parent != "" && x.Parent == ev.ID })
		case wire.Ask:
			asks[ev.ID] = ev
		case wire.Answer:
			delete(asks, ev.ID)
		case wire.Done, wire.Stopped:
			clear(steps)
			clear(asks)
			if ev.Kind == wire.Stopped { // with the agent went what it began
				behind = false
			}
			if ev.Cut != wire.CutUpdate {
				open, before, began = false, began, known
			}
		}
	})
	return err == nil && q.Commit != "" && began == q.Commit && !behind && allAsk(steps, asks)
}

// allAsk reports whether each step that is open waits for an answer that sends
// nothing: each question has a step of its own from before it, and what is left are
// subagents that ask.
func allAsk(steps, asks map[string]wire.Event) bool {
	of := map[string]bool{} // the subagents with a question
	open := slices.Collect(maps.Values(asks))
	inorder.Sort(open, func(a, b wire.Event) int { return cmp.Compare(a.Seq, b.Seq) })
	for _, ask := range open {
		id := ""
		for _, x := range steps {
			if x.Tool == ask.Tool && x.Parent == ask.Parent && x.Seq < ask.Seq {
				id = x.ID
			}
		}
		if id == "" || !sendsNothing(ask.Tool) {
			return false
		}
		delete(steps, id)
		of[ask.Parent] = true
	}
	for _, x := range steps {
		if x.Tool != wire.Subagent || x.Parent != "" || !of[x.ID] {
			return false
		}
	}
	return len(asks) > 0
}

// sendsNothing reports whether a yes to a tool can change no pull request. Any
// command can push, also one that does not say so, and so can a tool that is not
// known here.
func sendsNothing(tool string) bool {
	switch tool {
	case "Write", "Edit", "MultiEdit", "NotebookEdit", "WebFetch", "WebSearch":
		return true
	}
	return wire.Reads(tool)
}

var errNoPR = errors.New("no session under this one has that pull request")

var errNoSupervisor = errors.New("the coordinator that started this session is gone, so you cannot work with other sessions any more; tell the user how far you are")

var errNoSuch = errors.New("there is no such session under this one")

var errNotUnder = errors.New("you only reach the folder of this session and those in it, where your account may work")

var errNoName = errors.New("that folder has rules for single models of your account, and this session does not say which one it has, so nothing started; the user can choose a model for it")

var errAtWork = errors.New("this session is still at work; wait until it is finished, or stop it first")

var errPrivate = errors.New("this session is on a local model, so what is in it does not go to an outside model; the user can look at it")

// private reports whether what is in a session may not go to the supervisor.
func private(me, x wire.Session) bool { return x.Own && !me.Own }

func busy(x wire.Session) bool { return x.State == wire.Running || x.State == wire.Asking }

// inArchive reports whether a session is only in the list of archived ones. One that
// works or asks something is never out of sight.
func inArchive(x wire.Session) bool { return x.Archived && !busy(x) }

// under reports whether a session is a lead that a coordinator started.
func under(me wire.Session) bool { return me.Role == wire.Lead && me.Parent != "" }

// maySupervise reports whether a session may lead others in a folder. A lead that
// a coordinator started may that only where the coordinator may it too, now.
func (s *Server) maySupervise(me wire.Session, l *link, folder string) bool {
	return s.coordinatorSupervises(me, l, folder) && s.supervisesIn(me, l, folder)
}

// coordinatorSupervises is about the coordinator above a session, if there is one.
func (s *Server) coordinatorSupervises(me wire.Session, l *link, folder string) bool {
	if !under(me) {
		return true
	}
	boss, err := s.store.Session(me.Parent)
	return err == nil && boss.Role == wire.Coordinator && boss.Computer == me.Computer && s.supervisesIn(boss, l, folder)
}

// onlySome reports whether the account of a session may work in a folder, by rules for
// single models.
func (s *Server) onlySome(me wire.Session, l *link, folder string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := rights.Around(l.hello.Rights, folder)
	return f != nil && rights.Ever(f, me.Account) && len(f.Models[me.Account]) > 0
}

// supervisesIn is about the session alone.
func (s *Server) supervisesIn(me wire.Session, l *link, folder string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := rights.Around(l.hello.Rights, folder)
	if f == nil || !rights.Within(me.Folder, folder) {
		return false
	}
	return opens(f, rights.Around(l.hello.Rights, me.Folder), l.hello.Accounts, me)
}

// opens reports whether what is kept of a linked folder is open to a session.
// Its own folder asked before it started. What asks first elsewhere does not
// open what sessions there said and shared.
func opens(f, own *wire.Folder, accounts []wire.Account, me wire.Session) bool {
	level := wire.Asks
	for _, a := range accounts {
		if a.ID == me.Account {
			level = rights.Level(f, a.ID, rights.Real(&a, me.Model))
		}
	}
	return level == wire.Yes || level == wire.Asks && f.Path == own.Path
}

// reached lists the sessions that a supervisor may reach. A lead that a
// coordinator started has only those that it started itself. One without a linked
// folder is for the user alone, also with a linked folder around its own one.
func (s *Server) reached(me wire.Session, l *link) []wire.Session {
	return slices.DeleteFunc(s.store.List(), func(x wire.Session) bool {
		return x.Apart || x.ID == me.ID || under(me) && x.Parent != me.ID || x.Computer != me.Computer || !s.maySupervise(me, l, x.Folder)
	})
}

// waiting is, for row, a lead that ended its turn while it has work out.
const waiting = "waiting"

// row is the line of a session as it is now.
func (s *Server) row(me, x wire.Session) string {
	if x.Limit != nil {
		return rowAs(me, x, s.limitSays(x.Limit))
	}
	if !busy(x) && !halted(x) && s.waitsForWork(x) { // one that was stopped does not hear of that work
		x.State = waiting
	}
	return row(me, s.timed(x))
}

// timed gives a session the times until which its questions wait.
func (s *Server) timed(x wire.Session) wire.Session {
	x.Until = s.nobody.ends(x.ID)
	return x
}

// replied tells a supervisor that the user wrote in a session from the conversation of the
// coordinator, until the report about that. It gives none of the words.
func (s *Server) replied(me, x wire.Session) string {
	list := s.store.Replies(x.ID)
	if len(list) == 0 || private(me, x) || x.Asker == "" || list[len(list)-1].Seq <= s.store.Heard(x.Asker, x.ID) {
		return ""
	}
	did := "wrote"
	if list[len(list)-1].Pressed != "" {
		did = "pressed a button"
	}
	if via := list[len(list)-1].Via; x.Asker == me.ID {
		return "\n  the user " + did + " there from " + conversationOf(me, via) + ", and the report will say what"
	} else if via == me.ID {
		return "\n  the user " + did + " there from this conversation, and the session that leads it gets the report"
	}
	return ""
}

// lockOf tells a coordinator that a lead right under it is locked, or that it may go on since the user
// answered and waits for a message. What was stopped, put away or taken over is held up by that, and the
// row says so.
func lockOf(me, x wire.Session) string {
	x.Own = private(me, x) // who is on a local model itself may know it of one
	switch {
	case !fitsUnder(me.ID, x):
		return ""
	case x.Alone >= maxAlone:
		return fmt.Sprintf("\n  locked: %d messages without the user", maxAlone)
	case x.Awaits:
		return "\n  may go on, and waits for a message from you"
	}
	return ""
}

func conversationOf(me wire.Session, via string) string {
	if me.ID == via {
		return "this conversation"
	}
	return "the conversation of the coordinator"
}

// row tells about a session in one line.
func row(me, x wire.Session) string { return rowAs(me, x, "") }

// rowAs is row, with other words for the state if there are any.
func rowAs(me, x wire.Session, says string) string {
	title := x.Title
	if private(me, x) {
		title = "(on a local model)"
	}
	state := map[string]string{wire.Idle: "finished", wire.Running: "at work", wire.Asking: "waits for an answer of the user", wire.Failed: "stopped with an error",
		waiting: "waits for its own sessions"}[x.State]
	if halted(x) { // the end of its turn does not say so
		state = "stopped before it was finished"
	}
	if x.State == waiting && len(x.Landings) > 0 {
		state = "waits for its own sessions, or for a merge"
	}
	if x.State == wire.Asking && len(x.Until) > 0 {
		first := slices.Min(slices.Collect(maps.Values(x.Until)))
		state += ", and leaves that step out if nobody answers in time (not before " + time.UnixMilli(first).UTC().Format("15:04") + " UTC)"
	}
	if x.Queued {
		state = "waits for its agent"
	}
	if says != "" {
		state = says
	}
	model := x.Model
	if model == "" {
		model = "of its account's choice"
	}
	out := fmt.Sprintf("%s %q: %s, in %s, model %s", x.ID, title, state, x.Folder, model)
	if x.Effort != "" {
		out += " " + x.Effort
	}
	if x.Parent == me.ID && me.Took != nil { // the lead before it can have started that one
		out += ", led by you"
	} else if x.Parent == me.ID {
		out += ", started by you"
	}
	if x.Role != "" {
		out += ", " + wire.RoleName(x.Role)
	}
	if x.Next != "" {
		out += ", but the lead " + x.Next + " took over from it"
	}
	if x.Archived {
		out += ", archived"
	}
	if x.Work != nil {
		out += ", its work is " + map[string]string{wire.WorkBuilding: "being built", wire.WorkReady: "ready for a review", wire.WorkReview: "in review", wire.WorkFixing: "being repaired"}[x.Work.Step]
	}
	for _, p := range x.PRs {
		out += fmt.Sprintf("\n  pull request %s#%d: %s", p.Repo, p.Number, p.State)
		if p.Merge == wire.MergeConflicts {
			out += ", has conflicts"
		}
		if p.Checks != "" {
			out += ", checks " + p.Checks
		}
		if !private(me, x) { // it can have written the names itself
			out += failed(p.Runs)
		}
	}
	for _, x := range x.Landings {
		out += "\n  waits to merge " + landName(x) + ", once its checks are green"
	}
	return out
}

// failed names the failed checks. Whoever writes in the repository chose those
// names, so they stand in quotes and on one line.
func failed(list []wire.Check) string {
	names, more := []string{}, 0
	for _, c := range list {
		if c.State != wire.ChecksFailed {
			continue
		} else if len(names) == maxFailed {
			more++
			continue
		}
		names = append(names, strconv.Quote(clip(c.Name, 80)))
	}
	if len(names) == 0 {
		return ""
	}
	out := ": " + strings.Join(names, ", ")
	if more > 0 {
		out += fmt.Sprintf(" and %d more", more)
	}
	return out
}

func (s *Server) superviseLook(me wire.Session, l *link) (wire.SupervisorAnswer, error) {
	var b strings.Builder
	b.WriteString("Folders where you can start sessions, with who may work there. A folder in one of these follows it; show_folders gives those:\n")
	s.mu.Lock()
	folders, accounts := slices.Clone(l.hello.Rights), slices.Clone(l.hello.Accounts)
	s.mu.Unlock()
	// Its own folder may follow one that is linked around it.
	if f := rights.Around(folders, me.Folder); f != nil && f.Path != me.Folder {
		own := *f
		own.Path = me.Folder
		folders = slices.Insert(folders, 0, own)
	}
	used := map[string]bool{}
	for _, f := range folders {
		if !s.maySupervise(me, l, f.Path) {
			continue
		}
		names := []string{}
		for _, a := range accounts {
			if rights.Ever(&f, a.ID) {
				names, used[a.ID] = append(names, a.Name), true
			}
		}
		places := []string{}
		if f.Direct {
			places = append(places, wire.Direct)
		}
		if f.Sandbox {
			places = append(places, wire.Sandbox)
		}
		fmt.Fprintf(&b, "- %s (%s): %s%s\n", f.Path, strings.Join(places, ", "), strings.Join(names, ", "), modelRules(folders, &f, accounts))
	}
	b.WriteString("\nAccounts and their models, with the levels of effort. You only choose the model: Workmate chooses the account: the one that the user set, or else the one with the most of its week left.\n")
	for _, a := range accounts {
		if !used[a.ID] {
			continue
		}
		fmt.Fprintf(&b, "- %s", a.Name)
		if !a.SignedIn {
			b.WriteString(" (cannot be used now)")
		}
		for _, n := range a.Limits {
			fmt.Fprintf(&b, ", %s %.0f%% used", n.Name, n.Used)
		}
		b.WriteString("\n")
		for _, m := range a.Models {
			if !m.Older {
				fmt.Fprintf(&b, "  - %s %s\n", m.ID, strings.Join(m.Efforts, "/"))
			}
		}
		if old := olderOf(a.Models); old != "" {
			fmt.Fprintf(&b, "  - older, only if the user asks for one: %s\n", old)
		}
	}
	list := slices.DeleteFunc(s.reached(me, l), inArchive)
	fmt.Fprintf(&b, "\nSessions, the last used first (%d, without the archived ones):\n", len(list))
	for i, x := range list {
		if i == maxListed {
			b.WriteString("The older ones are left out.\n")
			break
		}
		b.WriteString("- " + s.row(me, x) + lockOf(me, x) + s.replied(me, x) + "\n")
	}
	if text := landText(me.Landings, math.MaxInt); text != "" {
		b.WriteString("\n" + text)
	}
	if me.Role == wire.Lead {
		b.WriteString("\n" + taskList(me.Tasks))
		if lines := linesText(s.store.LeadState(me.ID), wire.MostAgain); lines != "" {
			b.WriteString("\nYour state besides that list. " + lines)
		}
	}
	return wire.SupervisorAnswer{Text: b.String()}, nil
}

// modelRules ends the line of a folder that has a rule for single models.
func modelRules(folders []wire.Folder, f *wire.Folder, accounts []wire.Account) string {
	if _, only := rights.Only(folders, f); only {
		return "; only these models: " + cmp.Or(modelsLeft(f, accounts), "none")
	}
	never, asks, some := []string{}, []string{}, ""
	for _, a := range accounts {
		if !rights.Ever(f, a.ID) {
			continue
		}
		if rights.Of(f, a.ID).Use == wire.No {
			some += "; " + a.Name + " only with: " + modelsLeft(f, []wire.Account{a})
			continue
		}
		for _, m := range a.Models {
			full := rights.Real(&a, m.ID)
			if _, own := f.Models[a.ID][full]; !own {
				continue
			}
			switch rights.Level(f, a.ID, full) {
			case wire.No:
				never = append(never, a.Name+" with "+m.ID)
			case wire.Asks:
				asks = append(asks, a.Name+" with "+m.ID)
			}
		}
	}
	if len(never) > 0 {
		some += "; never: " + strings.Join(never, ", ")
	}
	if len(asks) > 0 {
		some += "; asks first: " + strings.Join(asks, ", ")
	}
	return some
}

// modelsLeft names the models that the rules of a folder do not refuse, as the list of models
// calls them. That is no promise: the app decides when one begins.
func modelsLeft(f *wire.Folder, accounts []wire.Account) string {
	names, says := []string{}, map[string]string{}
	add := func(name, level, more string) {
		if level == wire.No {
			return
		}
		if level == wire.Asks {
			more = " (asks first)" + more
		}
		if old, in := says[name]; !in {
			names = append(names, name)
		} else if len(old) <= len(more) { // with another account there is less to say
			return
		}
		says[name] = more
	}
	for _, a := range accounts {
		for _, m := range a.Models {
			add(m.ID, rights.Level(f, a.ID, rights.Real(&a, m.ID)), "")
		}
	}
	for _, a := range accounts {
		for _, m := range slices.Sorted(maps.Keys(f.Models[a.ID])) {
			if listed(&a, m) == "" {
				add(m, rights.Level(f, a.ID, m), " (its account does not have it now)")
			}
		}
	}
	for i, name := range names {
		names[i] += says[name]
	}
	return strings.Join(names, ", ")
}

// shutTo reports whether the rules of a folder refuse a model with each of these accounts.
// What this server cannot tell, such as which model works if nobody names one, is no
// refusal: the app decides about that.
func shutTo(f *wire.Folder, accounts []wire.Account, model string) bool {
	return len(accounts) > 0 && !slices.ContainsFunc(accounts, func(a wire.Account) bool {
		full := rights.Real(&a, model)
		return rights.Ever(f, a.ID) && (full == "" || rights.Level(f, a.ID, full) != wire.No)
	})
}

// refuses says why a model may not work in a folder with any of the accounts that would
// do it, and which ones the rules leave. Empty is that the rules of the folder, as far as
// this server knows them, are not in the way.
func (s *Server) refuses(l *link, folder, model, nothing string, does func(a wire.Account) bool) string {
	s.mu.Lock()
	folders, accounts := l.hello.Rights, slices.Clone(l.hello.Accounts)
	s.mu.Unlock()
	f, by := rights.Around(folders, folder), slices.DeleteFunc(slices.Clone(accounts), func(a wire.Account) bool { return !does(a) })
	if f == nil || !shutTo(f, by, model) {
		return ""
	}
	what := "the model " + model
	if len(by) == 1 { // with another account it can be otherwise
		if what = "the account " + by[0].Name; model != "" {
			what += " with the model " + model
		}
	}
	left := "The rules there leave no model."
	if names := modelsLeft(f, accounts); names != "" {
		left = "The rules there leave these models: " + names + "."
	}
	return what + " may not work in that folder, and " + nothing + ". " + left + " Only the user can change that."
}

// olderOf names the models that have a newer one in their family. Those with the
// same levels of effort stand together, because this text is read often.
func olderOf(list []wire.Model) string {
	levels, names := []string{}, map[string][]string{}
	for _, m := range list {
		if !m.Older {
			continue
		}
		of := strings.Join(m.Efforts, "/")
		if names[of] == nil {
			levels = append(levels, of)
		}
		names[of] = append(names[of], m.ID)
	}
	for i, of := range levels {
		levels[i] = strings.Join(names[of], ", ")
		if of != "" {
			levels[i] += " (" + of + ")"
		}
	}
	return strings.Join(levels, "; ")
}

// superviseArchived lists what superviseLook leaves out, with Text only those that have it in
// their title. That finds none on a local model, because a hit would tell what is in it.
func (s *Server) superviseArchived(me wire.Session, l *link, q wire.SupervisorAsk) wire.SupervisorAnswer {
	search := strings.TrimSpace(q.Text)
	list := slices.DeleteFunc(s.reached(me, l), func(x wire.Session) bool {
		return !inArchive(x) || search != "" && (private(me, x) || !strings.Contains(strings.ToLower(x.Title), strings.ToLower(search)))
	})
	having := ""
	if search != "" {
		having = fmt.Sprintf(" with %q in the title", search)
	}
	if len(list) == 0 && search != "" {
		return wire.SupervisorAnswer{Text: "No archived session in reach has that in its title."}
	} else if len(list) == 0 {
		return wire.SupervisorAnswer{Text: "No archived session in reach."}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Archived sessions in reach%s, the last used first (%d):\n", having, len(list))
	for _, x := range list[:min(len(list), maxListed)] {
		b.WriteString("- " + s.row(me, x) + "\n")
	}
	if more := len(list) - maxListed; more > 0 {
		fmt.Fprintf(&b, "%d more are left out. Give a part of the title in search.\n", more)
	}
	return wire.SupervisorAnswer{Text: b.String()}
}

// room says why a supervisor has to wait before it gives out more work, to
// the session with this name or to a new one. A lead that only waits for its own
// sessions is not at work, so leads have a bound of their own.
func (s *Server) room(me wire.Session, to, role string) error {
	if stopped, err := s.wasStopped(me.ID); err != nil {
		return err
	} else if stopped {
		return errors.New("this session was stopped, so it gives out no more work; end your turn")
	}
	if me.Alone >= maxAlone {
		return errors.New("sessions have been talking to each other for a while without the user; tell the user how things are, and wait for an answer")
	}
	limit := maxSupervised
	if me.Role == wire.Lead {
		limit = 1
	}
	n, leads := 0, 0
	for _, x := range s.store.List() {
		if x.ID == to {
			continue
		}
		works := busy(x) && !(x.Aside && s.store.Unheard(x.ID) == 0) // else it only answers the user
		if works && x.Asker == me.ID {
			n++
		}
		if role == wire.Lead && x.Role == role && x.Parent == me.ID && (works || x.Limit != nil || s.waitsForWork(x)) {
			leads++
		}
	}
	if n >= limit {
		return fmt.Errorf("you have %d at work, and at most %d may be; end your turn, and you get a message when one is finished", n, limit)
	}
	if leads >= maxUnder {
		return fmt.Errorf("you have %d leads that are not finished, and at most %d may be, also if they only wait; end your turn, and you get a message when one is finished", leads, maxUnder)
	}
	return nil
}

func (s *Server) superviseStart(me wire.Session, l *link, q wire.SupervisorAsk) (wire.SupervisorAnswer, error) {
	none, role := wire.SupervisorAnswer{}, ""
	var before *wire.Session // that the new one takes over from
	if q.Do == "takeover" {
		var err error
		if before, err = s.superviseTakeover(me, l, &q); err != nil {
			return none, err
		}
		role = wire.Lead
	}
	if q.Do == "manage" {
		if role = wire.Lead; me.Role != wire.Coordinator {
			return none, errors.New("only a coordinator starts a lead, and nothing started")
		}
	}
	if strings.TrimSpace(q.Text) == "" {
		return none, errors.New("say what the session has to do")
	}
	if q.Folder == "" {
		q.Folder = me.Folder
	}
	if s.ofApart(l, q.Folder) {
		return none, errNotUnder
	}
	if !s.maySupervise(me, l, q.Folder) {
		// Where its account may work with another model, it hears which. Of other folders
		// it hears nothing.
		if rights.Within(me.Folder, q.Folder) && s.coordinatorSupervises(me, l, q.Folder) && s.onlySome(me, l, q.Folder) {
			if me.Model == "" {
				return none, errNoName
			}
			if why := s.refuses(l, q.Folder, me.Model, "nothing started", func(a wire.Account) bool { return a.ID == me.Account }); why != "" {
				return none, errors.New(why)
			}
		}
		return none, errNotUnder
	}
	// Without a place it works where the supervisor does, or not at all.
	where, err := s.place(l, q.Folder, cmp.Or(q.Place, me.Place))
	if errors.Is(err, errOnlySandbox) || errors.Is(err, errNoSandbox) {
		return none, fmt.Errorf("%w, and nothing started. Do not take the other place by yourself: tell the user, and name it only if they want it", err)
	} else if err != nil {
		return none, err
	}
	// The model decides of which kind the account is. Without one it is the model
	// of the supervisor.
	s.mu.Lock()
	accounts := slices.Clone(l.hello.Accounts)
	s.mu.Unlock()
	kind, effort := "", q.Effort != ""
	if me.Own {
		kind = wire.Own // also if its account is gone
	} else if i := slices.IndexFunc(accounts, func(a wire.Account) bool { return a.ID == me.Account }); i >= 0 {
		kind = accounts[i].Kind
	}
	if before != nil && before.Own {
		kind = wire.Own // it stays there, unless another model is asked for
	}
	if q.Model != "" {
		if kind = kindFor(accounts, kind, q.Model); kind == "" {
			return none, errors.New("no account on this computer has this model; show_sessions gives the names")
		}
	} else if q.Model = me.Model; !effort {
		q.Effort = me.Effort
	}
	if why := s.refuses(l, q.Folder, q.Model, "nothing started", func(a wire.Account) bool {
		return q.Model == "" && a.ID == me.Account || q.Model != "" && a.Kind == kind && has(&a, q.Model)
	}); why != "" {
		return none, errors.New(why)
	}
	if q.Skill != "" {
		q.Skill = strings.TrimPrefix(q.Skill, "/")
		if !s.hasSkill(l, q.Skill, q.Folder, kind, q.Model) {
			return none, errors.New("there is no such skill for this model in that folder")
		}
	}
	out := "" // it makes room itself
	if before != nil {
		out = before.ID
	}
	if err := s.room(me, out, role); err != nil { // it takes reports, so not while choosing
		return none, err
	}
	title := clip(q.Title, 60)
	if title == "" {
		title = clip(q.Text, 60)
	}
	text := q.Text
	if q.Skill != "" {
		text = "/" + q.Skill + " " + text
	} else if role != "" {
		text = s.withRole(l, role, q.Folder, kind, q.Model, text)
	}
	var along gaveAlong
	var gives []wire.Event
	made, after, ask, err := func() (made string, after func(), ask wire.SupervisorAnswer, err error) {
		s.choosing.Lock()
		defer s.choosing.Unlock()
		acc, chosen, err := s.forStarted(me, l, q.Folder, where, kind, q.Model)
		if err != nil {
			return "", nil, none, err
		}
		if i := slices.IndexFunc(acc.Models, func(m wire.Model) bool { return m.ID == q.Model }); q.Model != "" && q.Effort != "" && !slices.Contains(acc.Models[i].Efforts, q.Effort) {
			if effort {
				return "", nil, none, errors.New("this model does not know that effort; show_sessions gives the levels")
			}
			q.Effort = "" // that of the supervisor was only a beginning
		}
		if before == nil {
			along = s.givesAlong(me, l, q.Give)
		}
		ask = asksFor(me, q, acc, where, role, before, chosen && several(accounts, kind))
		if ask.Ask != "" && len(along.tools) > 0 {
			ask.Along = along.tools
			ask.Ask = strings.Replace(ask.Ask, "\n\nThe message:\n", "\nIt gets these tools along: "+strings.Join(along.names, ", ")+".\n\nThe message:\n", 1)
		}
		if wait, err := s.waitsForYes(me, ask, me.Own || before != nil && before.Own, q.OK); wait || err != nil {
			return "", nil, ask, err
		}
		row := wire.Session{Parent: me.ID, Role: role, Place: where, Title: title, Computer: me.Computer, Folder: q.Folder,
			Account: acc.ID, Model: q.Model, Effort: q.Effort, Auto: chosen, Own: acc.Kind == wire.Own, Along: along.tools}
		if before != nil {
			made, after, err = s.takeOver(*before, row, l, wire.Event{Text: text, By: me.Role, From: me.ID}, "The coordinator let another lead take over from this one")
			if no := (refusal{}); err != nil && !errors.As(err, &no) {
				err = errStorage
			}
			return made, after, ask, err
		}
		if gives, err = s.store.GivesOut(me.ID); err != nil {
			return "", nil, none, errStorage
		}
		made, evs, err := s.store.Create(row, text, me.Role)
		if err != nil {
			err = errStorage
		}
		return made, func() {
			s.pushEvents(made, evs)
			s.deliver(made, evs)
		}, ask, err
	}()
	if err != nil {
		return none, err
	} else if made == "" {
		return ask, nil
	}
	after()
	if len(gives) > 0 {
		s.hearsAgain(me)
	}
	out = "Started as " + made + ". You get a message when it is finished, so do not wait or look for it in this turn."
	if role != "" {
		out = "Started as " + made + ". It is a lead. You get a message when it is finished with its sessions, so do not wait or look for it in this turn."
	}
	if before != nil {
		out += " It took over from " + before.ID + ", which leads nothing any more."
	}
	if q.Account != "" { // from an older app or conversation, or made up
		out += " Workmate chose the account."
	}
	if before != nil && len(q.Give) > 0 {
		out += " It has the tools that the lead before it was given, and no others."
	}
	return wire.SupervisorAnswer{Text: out + along.says()}, nil
}

// gaveAlong is what a session gives one that it starts, of the tools.
type gaveAlong struct {
	tools []wire.ToolAlong
	names []string // of those, as the agent and a person read them
	left  []string // as the agent called them
}

const maxGive = 20 // tools that one session gives along

// givesAlong looks what of this a session has itself now, in the turn that goes on.
func (s *Server) givesAlong(me wire.Session, l *link, want []wire.ToolGive) (out gaveAlong) {
	if len(want) == 0 {
		return out
	}
	for i := range want {
		if want[i].Name, _ = toolbox.Plain(want[i].Name, 60); want[i].Name == "" {
			want[i].Name = "a tool without a name"
		}
	}
	for _, w := range want[min(len(want), maxGive):] {
		out.left = append(out.left, w.Name)
	}
	want = want[:min(len(want), maxGive)]
	x, err := s.toolSession(me.ID, caller{id: l.id})
	if err != nil {
		for _, w := range want {
			out.left = append(out.left, w.Name)
		}
		return out
	}
	tools, left := s.tools.Gives(x, want)
	out.tools, out.left = tools, append(left, out.left...)
	for _, t := range tools {
		v, err := s.tools.View(t.Tool)
		if err != nil { // removed just now: then it is nobody's
			continue
		}
		name := v.Name
		if t.Reads {
			name += " (only reading)"
		}
		out.names = append(out.names, name)
	}
	return out
}

// says is what the agent hears of it. What was left has one reason for all: another one for a tool that is off
// would tell that there is such a tool.
func (g gaveAlong) says() (out string) {
	if len(g.names) > 0 {
		out = "\nIt got along: " + strings.Join(g.names, ", ") + ". It can use that as long as you have it too, and only as its own folder, model and place allow."
	}
	if len(g.left) > 0 {
		out += "\nNot given along: " + strings.Join(slices.Compact(g.left), ", ") + ". You can only give what you have yourself, and not what the user turned on for only this session."
	}
	return out
}

// forStarted chooses the account of a session that another one starts. It needs
// choosing. Without a name for a model there is nothing to choose by, and an own
// model is not divided: those stay with the account of the supervisor.
func (s *Server) forStarted(me wire.Session, l *link, folder, where, kind, model string) (acc *wire.Account, chosen bool, err error) {
	switch {
	case model == "":
		acc, _, err = s.account(l, folder, where, me.Account, "", "", false)
	case kind == wire.Own:
		s.mu.Lock()
		list := slices.Clone(l.hello.Accounts)
		s.mu.Unlock()
		if i := slices.IndexFunc(list, func(a wire.Account) bool { return a.ID == me.Account }); i > 0 {
			list[0], list[i] = list[i], list[0] // its own one first
		}
		for _, a := range list {
			if a.Kind == wire.Own && has(&a, model) && (a.SignedIn || a.ID == me.Account) && acc == nil {
				acc, _, err = s.account(l, folder, where, a.ID, model, "", false)
			}
		}
	default:
		acc, chosen, err = s.account(l, folder, where, s.setFor(l, folder, where, kind, model), model, "", false)
	}
	if acc == nil && err == nil {
		err = errors.New("no account that may work in that folder can use this model there now")
	}
	return acc, chosen, err
}

// waitsForYes reports whether a person still has to approve what a session gives
// out. Between the question and the yes it can change where that goes. A yes that
// did not say that an outside model hears of a local one is none to that. It
// needs supervising. Own says that something of a local model is in it.
func (s *Server) waitsForYes(me wire.Session, ask wire.SupervisorAnswer, own, ok bool) (bool, error) {
	switch {
	case ask.Ask == "":
		return false, nil
	case !ok:
		if s.unsaid == nil {
			s.unsaid = map[string]bool{}
		}
		s.unsaid[me.ID] = own && !ask.Tells
		return true, nil
	case ask.Tells && s.unsaid[me.ID]:
		return false, errors.New("this would go to an outside model now, and the user did not see that; nothing was sent, so do it again")
	}
	delete(s.unsaid, me.ID)
	return false, nil
}

// asksFor is what a person has to approve before a session starts another one,
// or nothing. With more accounts the choice is made again after that answer.
func asksFor(me wire.Session, q wire.SupervisorAsk, acc *wire.Account, where, role string, before *wire.Session, more bool) wire.SupervisorAnswer {
	why, leaves, tells := []string{}, me.Place == wire.Sandbox && where != wire.Sandbox, me.Own && acc.Kind != wire.Own
	if before != nil {
		name := before.ID + " \"" + before.Title + "\""
		if private(me, *before) { // the question stays in the conversation of the one that asks
			name = before.ID + " (on a local model)"
		}
		why = append(why, "It takes over from the lead "+name+": it gets a copy of the state of that one, and its sessions with their pull requests. That one leads nothing any more.")
		if before.Own && acc.Kind != wire.Own {
			tells = true
			why = append(why, "That lead was on a local model, and what it kept goes to an outside model.")
		}
	}
	if leaves {
		why = append(why, "It works directly on the computer, without the wall of the sandbox that this session has.")
	}
	if me.Own && tells {
		why = append(why, "This session is on a local model, and the message goes to an outside model.")
	}
	what := "a session"
	if role != "" {
		what = "a lead"
		if where == wire.Sandbox {
			why = append(why, "It works in the sandbox.")
		} else if !leaves {
			why = append(why, "It works directly on the computer.")
		}
		why = append(why, "A lead keeps a list of tasks for one goal, and starts sessions of its own for them, one at a time. It does that without the coordinator, but only where the coordinator may too. It can merge the pull requests of those sessions, and that asks where it would ask the coordinator. It cannot start another lead.")
	}
	if len(why) == 0 {
		return wire.SupervisorAnswer{}
	}
	if more {
		why = append(why, "When it starts, Workmate can choose another account of the same provider.")
	}
	return wire.SupervisorAnswer{Leaves: leaves, Tells: tells, StartsLead: role != "", Ask: "Start " + what + " in " + q.Folder + "\nwith " + strings.TrimSpace(acc.Name+" "+q.Model+" "+q.Effort) + "\n" + strings.Join(why, "\n") + "\n\nThe message:\n" + q.Text}
}

func (s *Server) superviseSend(me wire.Session, l *link, x wire.Session, q wire.SupervisorAsk) (wire.SupervisorAnswer, error) {
	none := wire.SupervisorAnswer{}
	if strings.TrimSpace(q.Text) == "" {
		return none, errors.New("the message is empty")
	}
	if x.Next != "" {
		return none, errors.New("the lead " + x.Next + " took over from this session, so send it there")
	}
	if x.Role != "" && !(under(x) && x.Parent == me.ID) {
		return none, errors.New("this session leads others itself; only the user or who started it gives it work")
	}
	if busy(x) {
		return none, errAtWork
	} else if x.Limit != nil {
		return none, s.waitsForLimit(x)
	}
	if err := s.room(me, x.ID, x.Role); err != nil { // it takes reports, so not while choosing
		return none, err
	}
	var gives []wire.Event
	evs, ask, err := func() ([]wire.Event, wire.SupervisorAnswer, error) {
		s.choosing.Lock()
		defer s.choosing.Unlock()
		// A person can have written in it since.
		var err error
		if x, err = s.store.Session(x.ID); err != nil {
			return nil, none, errNoSuch
		}
		if err := s.moves.at(x.Computer, x.Folder); err != nil {
			return nil, none, err
		}
		if busy(x) {
			return nil, none, errAtWork
		} else if x.Limit != nil {
			return nil, none, s.waitsForLimit(x)
		}
		// The model stays: that is for the user to change.
		acc, err := s.next(l, x, false)
		if err != nil {
			return nil, none, err
		}
		if acc == nil {
			kind := s.kindOf(l, x.Account)
			if why := s.refuses(l, x.Folder, x.Model, "nothing was sent", func(a wire.Account) bool {
				return a.ID == x.Account || x.Auto && a.Kind == kind && has(&a, x.Model)
			}); why != "" {
				return nil, none, errors.New(why)
			}
			return nil, none, errors.New("the account of this session may not work in its folder any more")
		}
		ask := wire.SupervisorAnswer{Leaves: me.Place == wire.Sandbox && x.Place != wire.Sandbox, Tells: me.Own && !x.Own}
		why := ""
		if ask.Leaves {
			why += "\nThat session works directly on the computer, without the wall of the sandbox that this session has."
		}
		if ask.Tells {
			why += "\nThis session is on a local model, and the message goes to an outside model."
		}
		if why != "" {
			// It says "named", so that Event.Unnamed knows that this one is not on a local model.
			name := "named \"" + x.Title + "\""
			if private(me, x) { // the question stays in the conversation of the one that asks
				name = x.ID + " (on a local model), in " + x.Folder
			}
			ask.Ask = "Send a message to the session " + name + why + "\n\nThe message:\n" + q.Text
		}
		if wait, err := s.waitsForYes(me, ask, me.Own, q.OK); wait || err != nil {
			return nil, ask, err
		}
		if gives, err = s.store.GivesOut(me.ID); err != nil {
			return nil, none, errStorage
		}
		evs, err := s.store.Append(x.ID, wire.Event{Kind: wire.User, ID: store.NewID(), Text: q.Text, By: me.Role, From: me.ID,
			Account: acc.ID, Model: x.Model, Effort: x.Effort, Auto: x.Auto, Own: x.Own})
		if err != nil {
			return nil, none, errStorage
		}
		return evs, none, nil
	}()
	if err != nil {
		return none, err
	} else if evs == nil {
		return ask, nil
	}
	s.pushEvents(x.ID, evs)
	s.deliver(x.ID, evs)
	s.lost(me, x, "The coordinator went on with one of its sessions, so it does not hear how that ends.")
	if len(gives) > 0 {
		s.hearsAgain(me)
	}
	if x.Awaits { // as it was before this message
		s.hearsAgain(x)
	}
	return wire.SupervisorAnswer{Text: "Sent. You get a message when it is finished."}, nil
}

// superviseStop stops a session, and of a lead also the sessions that it started, as
// far as the one that asks reaches those. That lead does not go on when they end.
func (s *Server) superviseStop(me wire.Session, l *link, x wire.Session) (wire.SupervisorAnswer, error) {
	list, left := []wire.Session{}, []string{}
	if x.Role == wire.Lead {
		near := s.reached(me, l)
		for _, y := range s.store.List() {
			if y.Parent != x.ID || !busy(y) && y.Limit == nil {
				continue
			}
			if slices.ContainsFunc(near, func(z wire.Session) bool { return z.ID == y.ID }) {
				list = append(list, y)
			} else {
				left = append(left, y.ID)
			}
		}
	}
	if !busy(x) && x.Limit == nil && len(list)+len(left)+len(x.Landings) == 0 {
		return wire.SupervisorAnswer{Text: "It was not at work."}, nil
	}
	if busy(x) || x.Limit != nil {
		if s.haltTurn(l, x.ID, me.Role) != nil {
			return wire.SupervisorAnswer{}, errStorage
		}
	} else { // it waits, and has to stay so
		evs, err := s.store.Append(x.ID, wire.Event{Kind: wire.Halt, By: me.Role})
		if err != nil {
			return wire.SupervisorAnswer{}, errStorage
		}
		s.pushEvents(x.ID, evs)
	}
	s.unland(x)
	for _, y := range list {
		if s.haltTurn(l, y.ID, me.Role) != nil {
			return wire.SupervisorAnswer{}, errStorage
		}
	}
	text := "It is told to stop"
	if len(left) > 0 {
		text += ". These sessions that it started are not stopped, because you do not reach them: " + strings.Join(left, ", ")
		if len(list) > 0 {
			text += ". The others are"
		}
	} else if x.Role == wire.Lead {
		text += ", with the sessions that it started"
	}
	return wire.SupervisorAnswer{Text: text + ". The conversation and its files stay."}, nil
}

func (s *Server) superviseTasks(me wire.Session, q wire.SupervisorAsk) (wire.SupervisorAnswer, error) {
	if me.Role == wire.Coordinator {
		return wire.SupervisorAnswer{}, errors.New("a coordinator keeps no list of tasks; its sessions do")
	}
	if me.Role != wire.Lead && len(q.Lines) > 0 {
		return wire.SupervisorAnswer{}, errors.New("only a lead keeps lines beside its list, so nothing is kept; give the list without them")
	}
	if len(q.Tasks) > maxTasks {
		return wire.SupervisorAnswer{}, fmt.Errorf("at most %d tasks fit; put small ones together", maxTasks)
	}
	for i, t := range q.Tasks {
		if t.Text = clip(t.Text, maxTask); t.Text == "" || !slices.Contains(wire.TaskStates, t.State) {
			return wire.SupervisorAnswer{}, errors.New("each task needs a text, and a state: " + strings.Join(wire.TaskStates, ", "))
		}
		t.Done, t.Note = clip(t.Done, maxTask), clip(t.Note, maxTask)
		q.Tasks[i] = t
	}
	if me.Role == wire.Lead {
		return s.keepLead(me, q.Tasks, q.Lines)
	}
	evs, err := s.store.Append(me.ID, wire.Event{Kind: wire.Tasks, Tasks: q.Tasks})
	if err != nil {
		return wire.SupervisorAnswer{}, errStorage
	}
	s.pushEvents(me.ID, evs)
	return wire.SupervisorAnswer{Text: "Kept."}, nil
}

// superviseStep keeps where a piece of work stands, with the session that it began
// with. It needs supervising.
func (s *Server) superviseStep(me wire.Session, l *link, q wire.SupervisorAsk) (wire.SupervisorAnswer, error) {
	no := func(text string) (wire.SupervisorAnswer, error) { return wire.SupervisorAnswer{}, errors.New(text) }
	if me.Role != wire.Coordinator {
		return no("only a coordinator says where work stands")
	}
	if !slices.Contains(wire.WorkSteps, q.Step) {
		return no("the step is one of these: " + strings.Join(wire.WorkSteps, ", "))
	}
	near, all := s.reached(me, l), s.store.List()
	find := func(list []wire.Session, id string) *wire.Session {
		if i := slices.IndexFunc(list, func(x wire.Session) bool { return x.ID == id }); i >= 0 {
			return &list[i]
		}
		return nil
	}
	// helps gives the session with whose piece another one helps.
	helps := func(id string) *wire.Session {
		i := slices.IndexFunc(all, func(x wire.Session) bool { return x.Work != nil && len(without(x.Work.With, id)) < len(x.Work.With) })
		if i < 0 {
			return nil
		}
		return &all[i]
	}
	for _, id := range append([]string{q.To}, q.With...) {
		if x := find(near, id); x == nil {
			return wire.SupervisorAnswer{}, errNoSuch
		} else if x.Parent != me.ID {
			return no("you did not start the session " + id + ", so you do not say where its work stands")
		}
	}
	x := find(near, q.To)
	if y := helps(x.ID); y != nil {
		return no("this session helps with the piece of work that began with " + y.ID + ", so use that one")
	}
	work, left := wire.Work{Step: q.Step, At: time.Now().UnixMilli()}, map[string]*wire.Work{}
	if x.Work != nil { // who was named before stays, but for those that are deleted
		work.With = slices.DeleteFunc(slices.Clone(x.Work.With), func(h wire.Helper) bool { return find(all, h.ID) == nil })
	}
	for _, id := range q.With {
		if id == x.ID {
			continue
		}
		y := find(near, id)
		if y.Work != nil && len(y.Work.With) > 0 {
			return no("the session " + id + " began a piece of work with helpers of its own, so it cannot help with this one")
		} else if y.Work != nil { // from now on that of the other says where it stands
			left[id] = nil
		}
		if z := helps(id); z != nil && z.ID != x.ID {
			rest := *z.Work
			if r := left[z.ID]; r != nil {
				rest = *r
			}
			rest.With = without(rest.With, id)
			left[z.ID] = &rest
		}
		work.With = append(without(work.With, id), wire.Helper{ID: id, As: q.Step, At: work.At})
	}
	// Who was put away makes room, the first one first.
	for len(work.With) > maxWith {
		i := slices.IndexFunc(work.With, func(h wire.Helper) bool {
			y := find(all, h.ID)
			return y != nil && y.Archived && !slices.Contains(q.With, h.ID)
		})
		if i < 0 {
			break
		}
		work.With = slices.Delete(work.With, i, i+1)
	}
	if len(work.With) > maxWith {
		return no(fmt.Sprintf("at most %d other sessions fit with one piece of work", maxWith))
	}
	// First out of the other piece, so that after a crash it is never in two.
	for id, rest := range left {
		if err := s.stands(id, rest); err != nil {
			return wire.SupervisorAnswer{}, err
		}
	}
	if err := s.stands(x.ID, &work); err != nil {
		return wire.SupervisorAnswer{}, err
	}
	return wire.SupervisorAnswer{Text: "Kept."}, nil
}

func without(list []wire.Helper, id string) []wire.Helper {
	return slices.DeleteFunc(slices.Clone(list), func(h wire.Helper) bool { return h.ID == id })
}

// stands keeps where the work of a session stands. With nil it is no piece of its
// own any more.
func (s *Server) stands(id string, work *wire.Work) error {
	evs, err := s.store.Append(id, wire.Event{Kind: wire.Stands, Work: work})
	if err != nil {
		return errStorage
	}
	s.pushEvents(id, evs)
	return nil
}

func taskList(list []wire.Task) string {
	if len(list) == 0 {
		return "Your list of tasks is empty.\n"
	}
	out := "Your list of tasks:\n"
	for i, t := range list {
		out += fmt.Sprintf("%d. [%s] %s", i+1, t.State, t.Text)
		if t.Done != "" {
			out += " | done when: " + t.Done
		}
		if t.Note != "" {
			out += " | " + t.Note
		}
		out += "\n"
	}
	return out
}

// report tells a supervisor, once, that work it gave out has ended. A
// person who writes in that session in between gets the answer alone.
func (s *Server) report(id string) {
	s.reports.Lock()
	defer s.reports.Unlock()
	defer s.pushHeard()
	s.passOn(id, "")
}

// passOn does it with reports held. The end of a turn of a lead is no end of
// its work while that is still out: then the coordinator hears nothing yet. Once
// nothing can come any more it hears that at once, and why, or it would wait for
// ever.
func (s *Server) passOn(id, why string) {
	x, err := s.store.Session(id)
	if err != nil || busy(x) {
		return
	}
	if x.Role != "" {
		s.tellMissed(id)
		if x, err = s.store.Session(id); err != nil || busy(x) || x.Limit == nil && s.out(x) {
			return
		}
	}
	var no deaf
	if x.Limit != nil { // its work has not ended
		if errors.As(s.tellOf(x, ""), &no) && s.leadUnderCoordinator(x.Asker) {
			s.passOn(x.Asker, "One of its sessions waits for a usage limit and needs the user, and it does not hear that: "+string(no)+". It does nothing more by itself.")
		}
		return
	}
	if errors.As(s.tellOf(x, why), &no) && s.leadUnderCoordinator(x.Asker) {
		s.passOn(x.Asker, "One of its sessions ended, and it does not hear how: "+string(no)+". It does nothing more by itself.")
		if man, err := s.store.Session(x.Asker); err == nil && s.out(man) { // the coordinator hears of it with the rest
			s.heardAbove(x)
		}
	}
}

// tellMissed tells a supervisor what it could not hear before, and perhaps can now. It needs reports.
func (s *Server) tellMissed(id string) {
	for _, y := range s.workOf(id) {
		if !busy(y) && !y.Archived && !(y.Limit == nil && y.Role != "" && s.out(y)) {
			s.tellOf(y, "")
		}
	}
}

// hearsAgain is for one that heard nothing any more until a person said something there, or after an answer
// to its coordinator until somebody wrote there or it gave out work. It is at work with that now, and what
// it missed comes right behind it.
func (s *Server) hearsAgain(x wire.Session) {
	if x.Role == "" {
		return
	}
	func() {
		s.reports.Lock()
		defer s.reports.Unlock()
		defer s.pushHeard()
		s.tellMissed(x.ID)
		if l := s.linkOf(x.Computer); l != nil {
			s.tellLandings(l)
		}
	}()
	s.tellHeld(x.Computer) // also what a Stop took back, and the end of a session that is deleted
}

// personAnswered looks whether an answer ended that. Was is the session just before it.
func (s *Server) personAnswered(was wire.Session) {
	if was.Alone < maxAlone && !was.Awaits && !stoppedByPerson(was) {
		return
	}
	if now, err := s.store.Session(was.ID); err == nil && now.Alone < maxAlone && !now.Awaits && now.Halter == "" {
		s.hearsAgain(now)
	}
}

// leadUnderCoordinator reports whether a session is a lead that a coordinator started.
func (s *Server) leadUnderCoordinator(id string) bool {
	x, err := s.store.Session(id)
	return err == nil && under(x)
}

// lost looks again at the lead that a session worked for, after somebody else
// went on with it, put it away or deleted it.
func (s *Server) lost(by, x wire.Session, why string) {
	if x.Asker != by.ID && s.leadUnderCoordinator(x.Asker) {
		s.reports.Lock()
		defer s.reports.Unlock()
		defer s.pushHeard()
		s.passOn(x.Asker, why)
	}
}

// moved looks again at the reports after a person put a session away or took it
// back.
func (s *Server) moved(x wire.Session, away bool) {
	defer s.newFaults(x.Computer) // after the reports, which can say the same
	why := ""
	if under(x) { // it hears nothing more of what is at work
		why = "The user put it away."
	}
	if x.Limit != nil { // nobody heard of that end, because it was none
		why = "The user put it away while it waited for the usage limit of its account, so it does not go on."
	}
	if !away {
		s.report(x.ID)
		return
	}
	s.lost(wire.Session{}, x, "The user put one of its sessions away before it heard how that ended.")
	if why != "" {
		s.reports.Lock()
		defer s.reports.Unlock()
		defer s.pushHeard()
		s.passOn(x.ID, why)
	}
}

// workOf lists the sessions that answer to a supervisor.
func (s *Server) workOf(id string) []wire.Session {
	return slices.DeleteFunc(s.store.List(), func(x wire.Session) bool { return x.Asker != id })
}

// out reports whether a supervisor still hears of work that it gave out: that
// is going on, or its end waits. A pull request that waits for its checks counts as
// work. It needs reports.
func (s *Server) out(me wire.Session) bool {
	if s.landsOut(me) {
		return true
	}
	l := s.linkOf(me.Computer)
	return slices.ContainsFunc(s.workOf(me.ID), func(x wire.Session) bool {
		if busy(x) || x.Limit.ByItself() {
			return true
		}
		var no deaf
		if x.Limit != nil { // only a person can let it go on, and this one hears that once
			return s.store.HeardWait(me.ID, x.ID) < x.Limit.Seq && !errors.As(s.hears(me, l, x), &no)
		}
		about := s.unheard(x.ID)
		if about == 0 || errors.As(s.hears(me, l, x), &no) {
			return false
		}
		return !x.Archived || s.isHeld(x.ID, about)
	})
}

// waitsForWork is out for a lead, without the lock.
func (s *Server) waitsForWork(x wire.Session) bool {
	if x.Role != wire.Lead {
		return false
	}
	s.reports.Lock()
	defer s.reports.Unlock()
	return s.out(x)
}

// unheard is the message of which the end still has to be told, or 0.
func (s *Server) unheard(id string) int64 {
	if about := s.store.Unheard(id); about != 0 && !s.store.Old(id) {
		return about
	}
	return 0
}

// tellOf tells how the work of a session ended to the one that gave it, if that
// did not hear it yet. While its turn waits for a usage limit that work has not ended:
// then it only tells of the wait, if that is a long one.
func (s *Server) tellOf(x wire.Session, why string) error {
	if w := x.Limit; w != nil {
		if !w.Long() || x.Asker == "" || s.store.HeardWait(x.Asker, x.ID) >= w.Seq {
			return nil
		}
		return s.tellOrHold(ending{supervisor: x.Asker, work: x, wait: w.Seq})
	}
	about := s.unheard(x.ID)
	if about != 0 && why == "" && s.lulls(x, about) {
		return nil
	}
	delete(s.late, x.ID)
	if about == 0 {
		return nil
	}
	err := s.tellOrHold(s.endingOf(x, about, why))
	if err != nil && err != errOff { // else it is told, or once the computer is back
		s.heard(x, false)
	}
	return err
}

func (s *Server) endingOf(x wire.Session, about int64, why string) ending {
	itself, from := s.store.Itself(x.ID)
	r, work := ending{supervisor: x.Asker, about: about, upto: x.Last, itself: itself, work: x, why: why}, int64(0)
	turns, asked, left := s.turnsOf(x)
	if x.Aside {
		work, left = about, userWrote
	}
	r.why = strings.TrimSpace(why + left)
	me, err := s.store.Session(x.Asker)
	coordinates := err == nil && me.Role == wire.Coordinator
	// A lead hears all that was said, unless a reply is in it or something has to be left out.
	if turns != nil && (coordinates || left != "" || slices.ContainsFunc(turns, func(t turnSaid) bool { return t.reply })) {
		r.turns = turns
	} else if coordinates {
		r.said = s.ending(x.ID, work, from)
	} else {
		r.said = s.said(x.ID, maxReport, from)
	}
	if r.turns == nil && from > 0 {
		r.rounds = rounds(s.spoke(x.ID, work, from))
	}
	r.left = s.leftOut(x, asked != nil || itself > 0)
	for i, z := range r.left {
		r.left[i].hid = asked != nil && !asked(z)
	}
	return r
}

// leftStep is a step that nobody answered in time, in work that a report is about.
type leftStep struct {
	store.LeftOut
	of  string // a session of the lead that the report is about, or empty
	hid bool   // it is not certain that it belongs to the work, so it is only counted
}

// leftOut lists those since the last report about a session. With a lead come those
// of the sessions that worked for it, also if it said nothing of them. With all it has each since that
// report, also what came before a turn went on after a cut or without a message: if the user replied
// there, or the agent went on by itself.
func (s *Server) leftOut(x wire.Session, all bool) (list []leftStep) {
	own, since := s.store.LeftOut(x.ID, s.store.Heard(x.Asker, x.ID))
	if upto := s.store.HeardUpto(x.Asker, x.ID); all && upto > 0 {
		own = s.store.LeftAfter(x.ID, upto)
	}
	add := func(of string, y wire.Session, left []store.LeftOut) {
		for _, z := range left {
			z.Own = z.Own || y.Own
			list = append(list, leftStep{LeftOut: z, of: of})
		}
	}
	add("", x, own)
	if x.Role != wire.Lead || since == 0 {
		return list
	}
	for _, y := range s.store.List() {
		if y.ID != x.ID && (y.Parent == x.ID || y.Asker == x.ID) {
			add(y.ID, y, s.store.LeftSince(y.ID, since))
		}
	}
	inorder.SortStable(list, func(a, b leftStep) int { return cmp.Compare(a.At, b.At) })
	return list
}

// leftText says it to the supervisor. What is not for it, it only gets as a
// number.
func leftText(me wire.Session, list []leftStep) string {
	hidden, others, lines := 0, 0, []string{}
	for _, x := range list {
		if x.hid {
			others++
			continue
		} else if x.Own && !me.Own {
			hidden++
			continue
		}
		line := "- " + x.Step
		if x.of != "" {
			line += " (in its session " + x.of + ")"
		}
		lines = append(lines, line)
	}
	if len(list) == 0 {
		return ""
	}
	out := ""
	if len(lines) > 0 {
		more := len(lines) - maxLeft
		out = "Left out, because nobody answered in 10 minutes:\n" + strings.Join(lines[:min(len(lines), maxLeft)], "\n")
		if more > 0 {
			out += fmt.Sprintf("\n- and %d more, which the user sees in the session", more)
		}
	}
	if hidden > 0 {
		out = strings.TrimSpace(fmt.Sprintf("%s\nLeft out in work on a local model, because nobody answered in 10 minutes: %d. Which steps those are does not go to an outside model.", out, hidden))
	}
	if others > 0 {
		out = strings.TrimSpace(fmt.Sprintf("%s\nLeft out in work that may not be from this conversation, because nobody answered in 10 minutes: %d. Which steps those are is not told here.", out, others))
	}
	return out + "\n\nDo not do these yourself. Tell the user.\n\n"
}

func (s *Server) tellOrHold(r ending) error {
	err := s.tell(r)
	if r.turns != nil && r.wait == 0 { // this one has all that an older one would say
		s.held = slices.DeleteFunc(s.held, func(y ending) bool {
			return y.supervisor == r.supervisor && y.work.ID == r.work.ID && y.wait == 0 && y.about < r.about
		})
	}
	if err == errSpent { // the same work, and the agent went on by itself since: this one has both
		s.held = slices.DeleteFunc(s.held, func(y ending) bool {
			return y.work.ID == r.work.ID && y.about == r.about && y.wait == r.wait && !y.gone && y.itself < r.itself
		})
	}
	if (err == errSpent || r.gone && (err == errOff || err == errStopped)) && !slices.ContainsFunc(s.held, func(y ending) bool { return y.work.ID == r.work.ID && y.about == r.about && y.wait == r.wait }) {
		s.held = append(s.held, r)
	}
	return err
}

func (s *Server) isHeld(id string, about int64) bool {
	return slices.ContainsFunc(s.held, func(y ending) bool { return y.work.ID == id && y.about == about })
}

// ending is how work that a session gave out has ended, as it was then: what
// a person does with that session later does not change it.
type ending struct {
	supervisor string
	about      int64 // the message that gave the work
	upto       int64 // the last step that can be in it
	rounds     int   // how many turns said something since the report before it, if it also tells of one that the agent began by itself
	itself     int64 // what the agent said by itself since the report before it, or 0; see store.Itself
	work       wire.Session
	said       string
	turns      []turnSaid // instead of said, if the user replied from the conversation of the coordinator
	seen       bool       // there are answers to the user in it, and that conversation shows them all
	left       []leftStep
	why        string // it ends here, if the session itself does not say so
	gone       bool   // the session is deleted
	wait       int64  // it did not end, but waits for a usage limit: the Seq of that, and no about
}

var (
	errSpent = errors.New("every account of the one that leads is used up")
	errOff   = errors.New("the computer is not linked now")

	errStopped error = deaf("the user stopped it") // until somebody writes in it
)

// deaf says why a supervisor does not hear how work ended.
type deaf string

func (d deaf) Error() string { return string(d) }

// hears says why a supervisor cannot be told now of work that ended.
func (s *Server) hears(me wire.Session, l *link, x wire.Session) error {
	switch {
	case me.Role == "":
		return deaf("it does not lead others")
	case me.Next != "":
		return deaf("another lead took over from it")
	case me.Archived:
		return deaf("it was put away")
	case under(me) && x.Halter == wire.Coordinator:
		return deaf("the coordinator stopped that work") // else that would make the lead go on
	case me.Role == wire.Lead && me.Halter == wire.Coordinator:
		return deaf("the coordinator stopped it") // until somebody writes in it
	case me.Halter != "":
		return errStopped
	case me.Alone >= maxAlone:
		return deaf("sessions have been talking to each other for a while without the user, who has to write in that session first")
	case me.Awaits:
		return deaf("the user let it go on, and it waits for a message first")
	case l == nil:
		return errOff
	case !s.maySupervise(me, l, x.Folder):
		return deaf("it may not lead in that folder any more")
	}
	return nil
}

// stoppedByPerson reports whether a person stopped a session and nobody wrote in it since. It hears
// nothing then, or it would go on by itself. What it missed comes after the next message.
func stoppedByPerson(x wire.Session) bool { return x.Halter != "" && x.Halter != wire.Coordinator }

// asksSupervisor is all that the app needs to ask a supervisor about work of a
// session under it: who that is, and how its agent starts. The question shows what
// that work wrote, so the walls are those around what a supervisor may read.
func (s *Server) asksSupervisor(id string, l *link) (wire.Command, error) {
	no := func(err error) (wire.Command, error) { return wire.Command{}, err }
	x, err := s.store.Session(id)
	if err != nil || l == nil || x.Computer != l.id {
		return no(errNoSupervisor)
	}
	me, err := s.store.Session(cmp.Or(x.Asker, x.Parent))
	if err != nil || me.Computer != x.Computer {
		return no(errNoSupervisor)
	}
	if private(me, x) {
		return no(errPrivate)
	}
	me.Alone, me.Awaits = 0, false // this is no message, and nothing goes on because of it
	if err := s.hears(me, l, x); err != nil {
		return no(err)
	}
	// Another account does not know the conversation, so it could not tell.
	talk := s.store.Conversation(me.ID, me.Account)
	s.mu.Lock()
	there := slices.ContainsFunc(l.hello.Accounts, func(a wire.Account) bool { return a.ID == me.Account })
	s.mu.Unlock()
	if talk == "" || !there || me.Limit != nil || !s.hasRoomFor(l, me.Account, me.Model) {
		return no(errSpent)
	}
	return wire.Command{Session: me.ID, Folder: me.Folder, Branch: me.Branch, Dir: me.Dir, Place: me.Place, Role: me.Role, Text: x.Title,
		Account: me.Account, Model: me.Model, Effort: me.Effort, Room: s.roomFor(l, me.Account, me.Model), Agent: talk}, nil
}

// tellHeld tells what waited until an account had room.
func (s *Server) tellHeld(computer string) {
	s.reports.Lock()
	defer s.reports.Unlock()
	defer s.pushHeard()
	supervisors := []string{}
	s.mu.Lock()
	for _, x := range s.stalled {
		x.old = x.old || x.computer == computer
	}
	s.mu.Unlock()
	s.held = slices.DeleteFunc(s.held, func(r ending) bool {
		if r.work.Computer != computer {
			return false
		}
		if r.wait > 0 {
			x, err := s.store.Session(r.work.ID)
			if err != nil || x.Limit == nil || x.Limit.Seq != r.wait || !x.Limit.Long() || s.store.HeardWait(r.supervisor, x.ID) >= r.wait {
				return true // it went on meanwhile, or that was told
			}
			r.work = x
			return s.tell(r) == nil
		}
		heard := s.store.Heard(r.supervisor, r.work.ID)
		if _, err := s.store.Session(r.work.ID); err != nil && !r.gone || heard > r.about || heard == r.about && s.store.HeardUpto(r.supervisor, r.work.ID) >= r.itself {
			return true
		}
		supervisors = append(supervisors, r.supervisor)
		return s.tell(r) == nil
	})
	for _, id := range supervisors { // one that cannot hear it now may be a lead
		if s.leadUnderCoordinator(id) {
			s.passOn(id, "It does not hear any more how one of its sessions ended.")
		}
	}
	s.faults(computer)
	s.unstall(func(_ string, x *stall) bool { return x.old }) // all was tried just now
}

// newFaults looks at the pull requests after something changed.
func (s *Server) newFaults(computer string) {
	s.reports.Lock()
	defer s.reports.Unlock()
	defer s.pushHeard()
	s.faults(computer)
}

// faults tells coordinators of failed checks and conflicts in work that they gave
// out: once for each commit, and not if a report said it. A piece of work is a
// session with those that help with it, without what was put away. While one of
// them is at work or stopped, or a person went on with the first, somebody else
// sees to it. While a report to this coordinator about one of them waits, that will
// say it. This looks at all the work on a computer, so what cannot be told now is told
// later, if it is still so. First comes how the waits for a merge ended, because that
// can say the same. It needs reports.
func (s *Server) faults(computer string) {
	l := s.linkOf(computer)
	if l == nil {
		return
	}
	s.tellLandings(l)
	s.tellTaken(l)
	list := s.store.List()
	all, helps := map[string]wire.Session{}, map[string]bool{}
	for _, x := range list {
		all[x.ID] = x
		if x.Work != nil {
			for _, h := range x.Work.With {
				helps[h.ID] = true
			}
		}
	}
	for _, x := range list {
		// A person can have gone on with the first one. If that is put away, it does
		// not count.
		if x.Computer != computer || helps[x.ID] || all[x.Parent].Role != wire.Coordinator || !x.Archived && (x.Asker != x.Parent || x.Aside) {
			continue
		}
		piece := []wire.Session{x}
		if x.Work != nil {
			for _, h := range x.Work.With {
				piece = append(piece, all[h.ID]) // one that is deleted has no pull requests
			}
		}
		piece = slices.DeleteFunc(piece, func(y wire.Session) bool { return y.Archived })
		if slices.ContainsFunc(piece, func(y wire.Session) bool {
			return busy(y) || y.State == wire.Failed || y.Halter != "" || y.Role != "" && s.out(y)
		}) {
			continue
		}
		waits := false
		for _, y := range piece {
			waits = y.Asker == x.Parent && s.reportWaits(y) || waits
		}
		if !waits {
			s.tellFaults(x.Parent, l, piece)
		}
	}
	s.tellChecks(l) // last, so that a coordinator hears of its lead what it did before
}

// tellTaken tells supervisors again what a Stop took back before a model read it, as far as nothing else
// says it: a note, and the end of work in a session that is deleted. It needs reports.
func (s *Server) tellTaken(l *link) {
	for _, x := range s.store.List() {
		if x.Computer != l.id || x.Role == "" {
			continue
		}
		for _, old := range s.store.Retell(x.ID) {
			if old.About > 0 {
				if _, err := s.store.Session(old.From); err == nil {
					continue // tellMissed does
				}
			}
			if s.hears(x, l, x) != nil {
				break
			}
			evs, err := s.write(x.ID, l, func(me wire.Session) wire.Event {
				ev := wire.Event{From: old.From, Threads: old.Threads, About: old.About, Upto: old.Upto, Under: old.Under, Again: old.Seq, Words: old.Words}
				if ev.Text = strings.TrimPrefix(strings.TrimPrefix(old.Text, store.FromWorkmate+" "), notSeen); old.Own && !me.Own {
					ev.Text = "Something was told here on a local model, and a Stop took it back before the model read it. What it was does not go to an outside model. Tell the user."
				}
				return ev
			})
			if err != nil {
				break // later, once an account has room
			}
			s.pushEvents(x.ID, evs)
			s.deliver(x.ID, evs)
		}
	}
}

// reportWaits reports whether the end of the work of a session is still told later. One that only waits
// to be put together with others does not count, because news of checks does not wait for that; see lull. If
// it only waited for rights that are back, it is told now. It needs reports.
func (s *Server) reportWaits(x wire.Session) bool {
	about := s.unheard(x.ID)
	if about == 0 {
		return false
	}
	var no deaf
	return s.isHeld(x.ID, about) || !errors.As(s.tellOf(x, ""), &no) && s.late[x.ID] == nil && s.unheard(x.ID) != 0
}

// tellFaults gives a coordinator one message about all that is new in a piece of
// work. If it cannot hear that now, nothing is kept.
func (s *Server) tellFaults(supervisor string, l *link, piece []wire.Session) {
	me, err := s.store.Session(supervisor)
	if err != nil {
		return
	}
	about, where, faults := []wire.Session{}, []string{}, []wire.Fault{}
	for _, x := range piece {
		n := len(faults)
		for _, p := range x.PRs {
			if f, is := p.Fault(); is && !slices.Contains(faults, f) && !s.store.Told(me.ID, f) && !s.landTells(me, f) && s.hears(me, l, x) == nil {
				faults = append(faults, f)
				where = append(where, fmt.Sprintf("%s#%d at commit %s", f.Repo, f.Number, clip(f.Commit, 10)))
			}
		}
		if len(faults) > n {
			about = append(about, x)
		}
	}
	if len(faults) == 0 {
		return
	}
	evs, err := s.write(me.ID, l, func(me wire.Session) wire.Event {
		rows, threads := "", []string{} // for the model that it has now: another one may not read all of it
		for _, x := range about {
			rows += row(me, x) + "\n"
			threads = append(threads, x.ID)
		}
		return wire.Event{From: about[0].ID, Threads: threads, Faults: faults, Text: "Checks failed, or there are conflicts, in work that you gave out:\n" + rows +
			"\nThis is new: " + strings.Join(where, ", ") + ". Start a repair, or tell the user why not."}
	})
	if err != nil {
		return
	}
	s.pushEvents(me.ID, evs)
	s.deliver(me.ID, evs)
}

// deleted tells a supervisor of work that ends because a person deletes the
// session. Of a lead under a coordinator, that one hears it. It is called before, and
// what it returns after that.
func (s *Server) deleted(x wire.Session) func() {
	s.reports.Lock()
	defer s.reports.Unlock()
	supervisor, err := s.store.Session(x.Asker)
	about := s.store.Unheard(x.ID)
	if err != nil || about == 0 || supervisor.Role == "" || under(supervisor) || !busy(x) && s.store.Old(x.ID) {
		return func() {
			s.lost(wire.Session{}, x, "The user deleted one of its sessions before it heard how that ended.")
		}
	}
	why := "The user deleted this session, so nothing more comes of it."
	if x.Role != "" {
		why += " Sessions that it started can still be at work: show_sessions gives them."
	}
	x.State, x.Limit = wire.Idle, nil
	r := s.endingOf(x, about, why)
	r.gone = true
	return func() {
		s.reports.Lock()
		defer s.reports.Unlock()
		defer s.pushHeard()
		s.tellOrHold(r)
	}
}

// tell gives a supervisor the end of work. Without an error it is told, or
// there is nobody any more to tell.
func (s *Server) tell(r ending) error {
	x := r.work
	me, err := s.store.Session(r.supervisor)
	if err != nil {
		return nil
	}
	l := s.linkOf(x.Computer)
	if err := s.hears(me, l, x); err != nil {
		return err
	}
	if r.wait > 0 {
		out, err := s.write(r.supervisor, l, func(me wire.Session) wire.Event { return s.waitOf(me, x) })
		if err == nil {
			s.pushEvents(r.supervisor, out)
			s.deliver(r.supervisor, out)
		}
		return err
	}
	out, err := s.write(r.supervisor, l, func(me wire.Session) wire.Event {
		r.seen = s.seen(me, r)
		ev := reportOf(me, r)
		if r.itself > 0 {
			ev.At = s.now().UnixMilli() // the next one goes by it; see lulls
		}
		ev.Under = s.deafTo(x.ID)
		for _, z := range r.left { // steps of sessions under a lead stand in its report
			if z.of != "" && !slices.Contains(ev.Words, z.of) {
				ev.Words = append(ev.Words, s.store.WordsOf(z.of)...)
			}
		}
		ev.Fine = s.reportFine(me, r, ev)
		return ev
	})
	if err != nil {
		return err
	}
	s.heard(x, true)
	if x.Role != "" {
		for _, y := range s.workOf(x.ID) { // what x could not hear itself
			if !busy(y) {
				s.heardAbove(y)
			}
		}
	}
	s.pushEvents(r.supervisor, out)
	s.deliver(r.supervisor, out)
	return nil
}

// notSeen is for a coordinator, of which the conversation does not show what Workmate tells it.
const notSeen = "The user does not see this message. "

// write chooses the account of a supervisor, and stores a message of
// Workmate itself for it. One that is about no other session gets the name of the
// supervisor: without a session it would pass for one of a person.
func (s *Server) write(supervisor string, l *link, message func(me wire.Session) wire.Event) ([]wire.Event, error) {
	s.choosing.Lock()
	defer s.choosing.Unlock()
	me, err := s.store.Session(supervisor) // it can have moved since the first look
	if err != nil {
		return nil, nil
	}
	if me.Limit != nil { // this would push away what goes on there
		return nil, errSpent
	}
	if s.moves.at(me.Computer, me.Folder) != nil { // it waits in the same way: tellHeld comes after the move
		return nil, errSpent
	}
	acc, err := s.next(l, me, true)
	if err != nil || acc != nil && !s.hasRoomFor(l, acc.ID, me.Model) {
		s.stalls(me)
		s.watchLimits(true)
		return nil, errSpent
	}
	s.unstall(func(id string, _ *stall) bool { return id == me.ID })
	if acc != nil {
		me.Account = acc.ID
	}
	about := store.FromWorkmate + " "
	if me.Role == wire.Coordinator {
		about += notSeen
	}
	ev := message(me)
	ev.Kind, ev.ID, ev.By, ev.From, ev.Text = wire.User, cmp.Or(ev.ID, store.NewID()), wire.Self, cmp.Or(ev.From, me.ID), about+ev.Text
	ev.Account, ev.Model, ev.Effort, ev.Auto, ev.Own = me.Account, me.Model, me.Effort, me.Auto, me.Own
	evs, err := s.store.Tell(me.ID, ev)
	if errors.Is(err, store.ErrStopped) { // just now
		return nil, errStopped
	}
	return evs, err
}

// reportOf is the message to a supervisor about the end of work.
func reportOf(me wire.Session, r ending) wire.Event {
	x := r.work
	text := "A session that you gave work has ended its turn:\n" + row(me, x) + "\n\n"
	if r.why != "" {
		text += r.why + "\n\n"
	}
	if r.rounds > 1 {
		text += fmt.Sprintf("It went on by itself: there were %d turns since you last heard of it, and the newest text comes last.\n\n", r.rounds)
	}
	text += leftText(me, r.left)
	if private(me, x) {
		text += "What it said does not come here: " + errPrivate.Error() + "."
	} else {
		if r.turns != nil {
			said, wrote := turnsText(me, r.turns)
			said = cmp.Or(said, "(It said nothing that can be told here.)")
			each := ", each after a line that says so"
			if wrote == 0 {
				each = ""
			}
			text += fmt.Sprintf(store.ItSaid+". Messages of the user in it: %d%s.\n\n", wrote, each) + said
		} else {
			text += store.ItSaid + ":\n\n" + r.said
		}
	}
	if me.Role == wire.Lead {
		text += "\n\n" + taskList(me.Tasks)
	}
	if r.seen && r.turns[len(r.turns)-1].reply { // else the last words in it are others
		text += "\n\n" + userSees
	}
	ev := wire.Event{Text: text, From: x.ID, Threads: []string{x.ID}, About: r.about, Upto: r.upto}
	for _, p := range x.PRs { // the row says these
		if f, is := p.Fault(); is {
			ev.Faults = append(ev.Faults, f)
		}
		if c, is := p.Checked(); is && me.Role == wire.Lead { // not what ended while this waited
			ev.Checks = append(ev.Checks, c)
		}
	}
	return ev
}

// userSees ends a report of which the last words are an answer that the user got already.
const userSees = "The user sees this answer in this conversation. Do not repeat it. Say only what it changes."

// spoken is one text of an agent, or how its work went wrong.
type spoken struct {
	text  string
	wrong bool
	end   int64 // the step that ended its turn, or 0
}

// rounds counts the turns that these are of.
func rounds(list []spoken) (n int) {
	for i, x := range list {
		if i == 0 || x.end != list[i-1].end {
			n++
		}
	}
	return n
}

// spoke gives what an agent said since the last message, and how that ended,
// the newest first. With work it is about that message, without the turns for a
// person who wrote after it. A limit that ended a turn which went on after that is no
// end, so it is not in it. With from it is all after that step, whatever messages came since.
func (s *Server) spoke(id string, work, from int64) (list []spoken) {
	evs, err := s.store.Events(id, 0, 0, 2000) // the last ones, also of a longer stretch
	if err != nil {
		return nil
	}
	evs = slices.DeleteFunc(evs, func(ev wire.Event) bool { return ev.Seq <= from })
	later := func(ev wire.Event) bool { return work > 0 && ev.Seq > work && ev.Kind == wire.User && ev.Cut == "" }
	aside := map[string]bool{}
	for i, ev := range evs {
		if later(ev) {
			aside[store.CommandID(ev)] = true
		} else if (ev.Kind == wire.Got || ev.Kind == wire.Read) && aside[ev.ID] {
			evs = evs[:i]
			break
		}
	}
	goes, limited, more := false, false, false // more: a turn began after this
	limit, end := "", int64(0)                 // what the agent can have said as a text too, and where the turn ended
	for _, ev := range slices.Backward(evs) {
		switch ev.Kind {
		case wire.Got:
			more = more || strings.HasPrefix(ev.ID, wire.User+":")
		case wire.Limited:
			limited = !ev.Limited.Held
		case wire.User:
			if later(ev) {
				continue
			}
			if ev.Cut == "" && from > 0 {
				continue
			} else if ev.Cut == "" {
				return list
			}
			goes, more = true, true // the same turn, after it was cut off
		case wire.Text:
			if limit != "" && store.SameError(ev.Text, limit) {
				continue
			}
			limit = ""
			list = append(list, spoken{text: ev.Text, end: end})
		case wire.Done, wire.Stopped:
			end = ev.Seq
			was := limited && ev.Kind == wire.Done
			if limited, limit = false, ""; was {
				limit = ev.Text
			}
			if ev.Kind == wire.Stopped && goes || was && more {
				goes = false
			} else if ev.Text != "" {
				list = append(list, spoken{"It stopped: " + ev.Text, true, end})
			}
		}
	}
	return list
}

const nothingSaid = "(It said nothing.)"

// said is what an agent said since the last message, and how that ended. Of a
// long answer the end counts. For from see spoke.
func (s *Server) said(id string, limit int, from int64) string {
	parts, size := []string{}, 0
	for _, x := range s.spoke(id, 0, from) {
		text := x.text
		if left := limit - size; len(text) > left {
			parts = append(parts, "(The beginning is left out.) "+endOf(text, left))
			break
		}
		size += len(text)
		parts = append(parts, text)
	}
	if len(parts) == 0 {
		return nothingSaid
	}
	slices.Reverse(parts)
	return strings.Join(parts, "\n\n")
}

// ending is the last that an agent said, in short, for a session that has to
// hear of many: what went before stays where it is. For from see spoke.
func (s *Server) ending(id string, work, from int64) string {
	list, parts := s.spoke(id, work, from), []string{}
	for _, wrong := range []bool{false, true} { // the reason comes last
		if i := slices.IndexFunc(list, func(x spoken) bool { return x.wrong == wrong }); i == 0 || i > 0 && !(wrong && from > 0) { // what a later turn made good does not count
			parts = append(parts, list[i].text)
		}
	}
	more := len(list) > len(parts)
	for i, text := range parts {
		if short := shortened(text); short != text {
			parts[i], more = short, true
		}
	}
	if len(parts) == 0 {
		return nothingSaid
	}
	if more {
		parts = append(parts, theRest)
	}
	return strings.Join(parts, "\n\n")
}

const theRest = "read_session gives the rest."

func shortened(text string) string {
	if len(text) <= maxEnding {
		return text
	}
	return beginOf(text, endingHead) + "\n\n(A part is left out here.)\n\n" + endOf(text, endingTail)
}

// Of a report about replies: how many of them it has, and how much of each.
const maxReplies, maxReply = 3, 1000

// wentOnWith comes before what was said to a message that an earlier report has already.
const wentOnWith = "It went on with a message of the user that you heard of before, and said:"

// turnsText says that to a supervisor, and how many messages of the user are in it. Each
// comes before what was said to it.
func turnsText(me wire.Session, list []turnSaid) (text string, wrote int) {
	replies, work, more, was := 0, 0, false, false
	for _, t := range list {
		if t.reply && !t.again {
			replies++
		} else {
			work++
		}
	}
	parts := []string{}
	if n := replies - maxReplies; n > 0 {
		parts = append(parts, fmt.Sprintf("(Before this the user wrote there %d times more.)", n))
	}
	for _, t := range list {
		after := was // it comes after an answer to the user
		was = t.reply
		if t.reply && !t.again {
			if replies--; replies >= maxReplies {
				more = true
				continue
			}
		} else if work--; work >= maxReplies {
			more = true
			continue
		}
		if t.own && !me.Own {
			parts = append(parts, "(A turn on a local model is left out here. An outside model does not get what was said in it.)")
			continue
		}
		if t.reply && t.again {
			parts = append(parts, wentOnWith)
		} else if button := map[string]string{wire.PressedAsk: "Ask again", wire.PressedOn: "Go on"}[t.first.Pressed]; t.reply && button != "" {
			parts = append(parts, "The user pressed "+button+" there, from "+conversationOf(me, t.via)+". They wrote nothing with it, and it approved nothing.")
			if t.never || t.undone {
				parts = append(parts, "(It ended before it did anything with that.)")
				continue
			}
			parts = append(parts, "It said to that:")
		} else if t.reply {
			wrote++
			if t.never {
				parts = append(parts, "The user wrote there, from "+conversationOf(me, t.via)+", and that was stopped before the session got it. So its words are not here.")
				continue
			}
			text := t.wrote
			if len(text) > maxReply {
				text = beginOf(text, maxReply) + "\n\n(The rest of this message is left out.)"
				more = true
			}
			parts = append(parts, "The user wrote there, from "+conversationOf(me, t.via)+":\n\n"+text)
			if t.undone {
				parts = append(parts, "(It ended before it did anything with that message.)")
				continue
			}
			parts = append(parts, "It said to that:")
		} else if after && t.alone {
			parts = append(parts, "After that it went on by itself, and said:")
		} else if after && t.self {
			parts = append(parts, "After that it heard something from Workmate, and said:")
		} else if after {
			parts = append(parts, "After that it went on with other work, and said:")
		}
		n := len(parts)
		if t.said != "" {
			parts = append(parts, shortened(t.said))
			more = more || len(t.said) > maxEnding
		}
		if t.wrong != "" {
			parts = append(parts, "It stopped: "+shortened(t.wrong))
		}
		if t.with != nil && t.with.hid {
			parts = append(parts, "(It reached a usage limit there. It finished this together with a later message that is not from this conversation, so that answer is left out.)")
		} else if t.with != nil {
			parts = append(parts, "(It reached a usage limit there. It finished this together with a later message, so look at the last answer.)")
		} else if t.hid {
			parts = append(parts, "(What it said after that is left out here, because it can be about something that is not from this conversation.)")
		} else if len(parts) == n {
			parts = append(parts, nothingSaid)
		}
		more = more || t.more
	}
	if more {
		parts = append(parts, theRest)
	}
	return strings.Join(parts, "\n\n"), wrote
}

// beginOf and endOf give at most n bytes of a longer text, in whole characters.
func beginOf(text string, n int) string {
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}
	return text[:n]
}

func endOf(text string, n int) string {
	for text = text[len(text)-n:]; text != "" && !utf8.RuneStart(text[0]); {
		text = text[1:]
	}
	return text
}

func (s *Server) hasSkill(l *link, name, folder, kind, model string) bool {
	_, has := s.skill(l, name, folder, kind, model)
	return has
}

func (s *Server) skill(l *link, name, folder, kind, model string) (text string, has bool) {
	s.mu.Lock()
	at := rights.Name(l.hello.Rights, folder)
	s.mu.Unlock()
	list := notes.For(s.notes.now(), at)
	i := slices.IndexFunc(list, func(n wire.Note) bool {
		return n.Kind == wire.Skill && n.Name == name && notes.May(n, kind, model)
	})
	if i < 0 {
		return "", false
	}
	return list[i].Text, true
}

// withRole lets a supervisor begin with the skill of that name, if the user
// wrote one. For a lead the skill manager, its name before, counts until version 1.0 if
// there is no skill lead.
func (s *Server) withRole(l *link, role, folder, kind, model, text string) string {
	if strings.HasPrefix(strings.TrimSpace(text), "/") {
		return text
	}
	names := []string{wire.RoleName(role)}
	if role == wire.Lead {
		names = append(names, "manager")
	}
	for _, name := range names {
		if s.hasSkill(l, name, folder, kind, model) {
			return "/" + name + " " + text
		}
	}
	return text
}
