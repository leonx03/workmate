package server

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A pull request can go in by itself once its checks are green. The app waits and
// merges, because only that has the sign-in of GitHub and the rights. The server keeps
// what waits, and has a veto: the app asks it just before each merge.

// landFor is how long one can wait.
const landFor = 24 * time.Hour

// mayLand answers the app whether a pull request may be merged now for a session that
// can be at rest, or without an ID whether one may begin to wait. The answer to that
// names the Land, and is kept before the app gets it. So what a person stops or refuses
// from then on has an end, also if the step that it waits is still on its way.
func (s *Server) mayLand(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.MayLand
	if !read(w, r, 8<<10, &q) {
		return
	}
	if q.Session == "" || !goodRepo(q.Repo) || q.Number < 1 || q.Commit == "" || q.Base == "" {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	reply(w, s.landable(c.id, q))
}

func (s *Server) landable(computer string, q wire.MayLand) wire.Landable {
	no := func(do, why string) wire.Landable { return wire.Landable{Do: do, Why: why} }
	me, err := s.store.Session(q.Session)
	if err != nil || me.Computer != computer || me.Role == "" {
		return no(wire.LandOver, "the session that asked for it is gone, or does not lead others")
	}
	if me.Next != "" {
		return no(wire.LandOver, tookOver(me.Next).Error())
	}
	if q.ID == "" {
		switch {
		case !busy(me) || len(s.store.Halting(me.ID)) > 0:
			return no(wire.LandOver, "this session is not at work, or was stopped")
		case len(me.Landings) >= wire.MaxLands:
			return no(wire.LandOver, fmt.Sprintf("%d wait already for this session, and that is the most", wire.MaxLands))
		}
	} else {
		x, known := s.store.Landing(me.ID, q.ID)
		switch {
		case !known || x.State == wire.LandAsked && q.Kept:
			return no(wire.LandOver, "the server does not know that this waits")
		case x.State == wire.LandMerged:
			return no(wire.LandOver, "it is merged already")
		case x.State != wire.LandWaits && x.State != wire.LandAsked:
			return no(wire.LandOver, orElse(x.Why, "it does not wait any more"))
		case !sameRepo(x, q.Repo, q.Number) || x.Commit != q.Commit || x.Base != q.Base:
			return no(wire.LandOver, "this is not the commit, or not the branch to go into, that was asked about")
		case time.Since(time.UnixMilli(x.Since)) > landFor:
			return no(wire.LandOver, "it waited for more than 24 hours")
		case x.State == wire.LandAsked:
			return no(wire.LandHold, "the server does not have it yet")
		case s.heldFor(computer):
			return no(wire.LandHold, "Workmate is being updated")
		}
	}
	l := s.linkOf(computer)
	if l == nil { // what it may do is not known
		return no(wire.LandHold, errOff.Error())
	}
	if under(me) {
		if _, err := s.store.Session(me.Parent); err != nil {
			return no(wire.LandOver, errNoSupervisor.Error())
		}
	}
	ask := wire.SupervisorAsk{Session: me.ID, Repo: q.Repo, Number: q.Number, Commit: q.Commit}
	with, over, err := s.pullOf(me, l, ask)
	if err != nil {
		return no(wire.LandOver, err.Error())
	}
	// Who asks to begin is at work itself, and that is no reason to hold it.
	if err := s.stillAt(me, l, ask, q.ID != ""); err != nil {
		return no(wire.LandHold, err.Error())
	}
	yes := wire.Landable{Do: wire.LandGo, Folder: with.Folder, With: with.ID, Over: over}
	if q.ID != "" {
		return yes
	}
	x := wire.Land{ID: store.NewID(), Repo: q.Repo, Number: q.Number, Commit: q.Commit, Base: q.Base, Since: time.Now().UnixMilli(), State: wire.LandAsked, With: with.ID}
	evs, err := s.store.Append(me.ID, wire.Event{Kind: wire.Landing, Landing: &x})
	if err != nil {
		return no(wire.LandHold, errStorage.Error())
	}
	s.pushEvents(me.ID, evs)
	if x, _ = s.store.Landing(me.ID, x.ID); x.State != wire.LandAsked { // stopped just now
		return no(wire.LandOver, orElse(x.Why, "it may not wait any more"))
	}
	yes.ID, yes.Since = x.ID, x.Since
	return yes
}

func orElse(text, other string) string {
	if text == "" {
		return other
	}
	return text
}

func sameRepo(x wire.Land, repo string, number int) bool {
	return x.Number == number && strings.EqualFold(x.Repo, repo)
}

func goodRepo(repo string) bool {
	owner, name, is := strings.Cut(repo, "/")
	return is && owner != "" && name != "" && len(repo) <= 200 && !strings.ContainsAny(name, "/") && !strings.ContainsAny(repo, " \t\r\n#")
}

// landStep makes a step of an app about a wait fit to keep, or says that it is none.
func landStep(sum wire.Session, ev *wire.Event) bool {
	if ev.Landing == nil || sum.Role == "" {
		return false
	}
	x := *ev.Landing // it can be in use
	x.Why, x.Failed = clip(x.Why, 300), slices.Clone(x.Failed[:min(len(x.Failed), maxFailed)])
	for i := range x.Failed {
		x.Failed[i] = clip(x.Failed[i], 80)
	}
	x.Unsure = x.Unsure && x.State == wire.LandEnded
	ev.Landing = &x
	return store.Named(x.ID) == x.ID && goodRepo(x.Repo) && x.Number > 0 && x.Commit != "" && len(x.Commit) <= 100 && x.Base != "" && len(x.Base) <= 300 && x.Since > 0 &&
		slices.Contains([]string{wire.LandWaits, wire.LandMerged, wire.LandEnded, wire.LandCancelled}, x.State)
}

// stopLanding ends every wait for a pull request, because a person wants that. It is
// kept before the app hears of it, so a computer that is off cannot merge it later.
func (s *Server) stopLanding(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct {
		Repo   string
		Number int
	}
	if !read(w, r, 1<<10, &q) {
		return
	}
	n, err := s.endLandings(q.Repo, q.Number, c.name, func(wire.Session) (string, string) { return wire.LandEnded, "the user stopped it" })
	if err != nil {
		fail(w, err)
		return
	}
	if n == 0 {
		http.Error(w, "nothing waits to merge that pull request any more", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// endLandings ends the waits for a pull request, and what may begin to wait for it. How
// says for each session with which state and why, or no state to leave it.
func (s *Server) endLandings(repo string, number int, by string, how func(wire.Session) (state, why string)) (n int, err error) {
	for _, x := range s.store.List() {
		was := x
		was.Landings = nil
		for _, land := range s.store.Lands(x.ID) {
			if !sameRepo(land, repo, number) {
				continue
			}
			early := land.State == wire.LandAsked
			if land.State, land.Why = how(x); land.State == "" {
				continue
			}
			if early { // if it says later that it waits, the session has to hear that it does not
				land.State = wire.LandEnded
			}
			evs, e := s.store.Append(x.ID, wire.Event{Kind: wire.Landing, By: by, Landing: &land})
			if errors.Is(e, store.ErrUnknown) {
				continue // it was deleted just now
			} else if e != nil {
				err = errors.Join(err, e) // the others still have to end
				continue
			}
			n++
			was.Landings = append(was.Landings, land)
			s.pushEvents(x.ID, evs)
		}
		s.unland(was)
	}
	return n, err
}

// unland tells the app that what waited in this row does so no more, and the session
// how that ended. If it does not arrive, the app hears it when it asks whether it may
// merge.
func (s *Server) unland(was wire.Session) {
	if len(was.Landings) == 0 {
		return
	}
	if l := s.linkOf(was.Computer); l != nil {
		for _, x := range was.Landings {
			l.send(wire.Command{Type: wire.Landing, Session: was.ID, ID: x.ID})
		}
	}
	s.newFaults(was.Computer)
}

// refused ends all waits on a computer for the pull request that a person did not want
// merged. The session that asked it knows that from its answer. It comes before the
// answer is kept.
func (s *Server) refused(sum wire.Session, ask, answer wire.Event) error {
	at := strings.LastIndex(ask.Text, "#")
	if ask.Tool != mergeTool || answer.OK || nobody(answer) || at < 0 {
		return nil
	}
	number, err := strconv.Atoi(ask.Text[at+1:])
	if err != nil {
		return nil
	}
	_, err = s.endLandings(ask.Text[:at], number, answer.By, func(x wire.Session) (string, string) {
		switch {
		case x.Computer != sum.Computer:
			return "", ""
		case x.ID == sum.ID:
			return wire.LandCancelled, "the user refused this merge"
		}
		return wire.LandEnded, "the user refused to merge it"
	})
	return err
}

// mergeTool is the Tool of the question about a merge. Its Text is as in owner/name#12.
const mergeTool = "Merge"

// landsOut reports whether a supervisor still hears of a pull request
// that it wants merged: that waits, or its end is still to be told.
func (s *Server) landsOut(me wire.Session) bool {
	if me.Role == "" {
		return false
	}
	if len(me.Landings) > 0 {
		return true
	}
	ended, still := s.store.Landed(me.ID)
	var no deaf
	return len(ended) > 0 && !still && !errors.As(s.hears(me, s.linkOf(me.Computer), me), &no)
}

// landTells reports whether a session hears of a fault with the end of a wait for that
// commit.
func (s *Server) landTells(me wire.Session, f wire.Fault) bool {
	ended, _ := s.store.Landed(me.ID)
	return slices.ContainsFunc(append(ended, me.Landings...), func(x wire.Land) bool { return sameRepo(x, f.Repo, f.Number) && x.Commit == f.Commit })
}

// tellLandings tells the sessions on a computer how their waits ended: once, and what
// ended together in one message. A lead that cannot hear it, or that a person
// stopped, does nothing more by itself, so then its coordinator hears that. It needs
// reports.
func (s *Server) tellLandings(l *link) {
	for _, me := range s.store.List() {
		if me.Computer != l.id || me.Role == "" || me.Next != "" { // what waited for an earlier lead, the one after it hears
			continue
		}
		ended, still := s.store.Landed(me.ID)
		if len(ended) == 0 {
			continue
		}
		var no deaf
		if err := s.hears(me, l, me); still || errors.As(err, &no) {
			if under(me) {
				s.passOn(me.ID, "It wanted a pull request merged once its checks were green. That does not wait any more, and it did not hear how that ended.")
			}
			continue
		} else if err != nil {
			continue
		}
		evs, err := s.write(me.ID, l, func(me wire.Session) wire.Event { return s.landEvent(me, ended) })
		if err != nil {
			continue // later, once an account has room
		}
		s.pushEvents(me.ID, evs)
		s.deliver(me.ID, evs)
	}
}

// landEvent is the message about waits that ended. It names them, so that the store
// knows that they are told, also after a crash.
func (s *Server) landEvent(me wire.Session, ended []wire.Land) wire.Event {
	ev, all := wire.Event{From: me.ID}, s.store.List()
	about := []wire.Session{}
	text, again := "You wanted this merged once its checks were green, and that does not wait any more:\n", false
	for _, x := range ended {
		ev.Lands = append(ev.Lands, x.ID)
		have := slices.DeleteFunc(slices.Clone(all), func(y wire.Session) bool {
			return y.Computer != me.Computer || !hasPR(y, wire.SupervisorAsk{Repo: x.Repo, Number: x.Number})
		})
		about = append(about, have...)
		if ev.From == me.ID && len(have) > 0 { // without a session it would pass for one of a person
			ev.From = have[0].ID
		}
		for _, y := range have {
			if y.ID != me.ID && !slices.Contains(ev.Threads, y.ID) {
				ev.Threads = append(ev.Threads, y.ID)
			}
		}
		how, why := " was merged", x.Why
		if x.Unsure {
			how = " may have been merged or not; look at GitHub before you do anything with it"
		} else if x.State != wire.LandMerged {
			how, again = " was not merged", true
			why = orElse(why, "Workmate does not know why")
		}
		// A session with the pull request can have written the names itself.
		if len(x.Failed) > 0 && len(have) > 0 && !slices.ContainsFunc(have, func(y wire.Session) bool { return private(me, y) }) {
			names := []string{}
			for _, name := range x.Failed {
				names = append(names, strconv.Quote(clip(name, 80)))
			}
			why += " (" + strings.Join(names, ", ") + ")"
		}
		if text += fmt.Sprintf("- %s#%d%s, at commit %s", x.Repo, x.Number, how, clip(x.Commit, 10)); why != "" {
			text += ": " + why
		}
		text += "\n"
		if x.Fault { // spelled as the sessions have it, because that is how a fault is known
			for _, y := range have {
				for _, p := range y.PRs {
					if f := (wire.Fault{Repo: p.Repo, Number: p.Number, Commit: x.Commit}); sameRepo(x, p.Repo, p.Number) && !slices.Contains(ev.Faults, f) {
						ev.Faults = append(ev.Faults, f)
						if me.Role == wire.Lead && len(x.Failed) > 0 { // else it has conflicts, and says nothing of checks
							ev.Checks = append(ev.Checks, wire.Checked{Repo: p.Repo, Number: p.Number, Commit: x.Commit, State: wire.ChecksFailed})
						}
					}
				}
			}
		}
	}
	if ev.Text = text; again {
		ev.Text += "\nWhat was not merged stays open. To merge it after all, see to the reason first and then ask again, for the commit that it has then. What a person stopped or refused, only when they want it."
	}
	ev.Fine = landsFine(me, ended, about, ev)
	return ev
}

func landName(x wire.Land) string {
	return fmt.Sprintf("%s#%d at commit %s, into %s", x.Repo, x.Number, clip(x.Commit, 10), clip(x.Base, 80))
}

// landText lists for a session what it waits for, in at most so many bytes.
func landText(list []wire.Land, most int) string {
	if len(list) == 0 {
		return ""
	}
	text := "Pull requests that you wanted merged and that wait for their checks. Workmate merges them, and you get a message when that ended:\n"
	for i, x := range list {
		line := "- " + landName(x) + "\n"
		if len(text)+len(line) > most {
			return text + fmt.Sprintf("- and %d more: show_sessions gives them.\n", len(list)-i)
		}
		text += line
	}
	return text
}
