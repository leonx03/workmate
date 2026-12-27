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
// can be at rest, or without an ID whether one may begin to wait.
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
		case !known && !q.Kept:
			return no(wire.LandHold, "the server does not have it yet")
		case !known:
			return no(wire.LandOver, "the server does not know that this waits")
		case x.State == wire.LandMerged:
			return no(wire.LandOver, "it is merged already")
		case x.State != wire.LandWaits:
			return no(wire.LandOver, orElse(x.Why, "it does not wait any more"))
		case !sameRepo(x, q.Repo, q.Number) || x.Commit != q.Commit || x.Base != q.Base:
			return no(wire.LandOver, "this is not the commit, or not the branch to go into, that was asked about")
		case time.Since(time.UnixMilli(x.Since)) > landFor:
			return no(wire.LandOver, "it waited for more than 24 hours")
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
			return no(wire.LandOver, errNoLead.Error())
		}
	}
	ask := wire.Lead{Session: me.ID, Repo: q.Repo, Number: q.Number, Commit: q.Commit}
	with, over, err := s.pullOf(me, l, ask)
	if err != nil {
		return no(wire.LandOver, err.Error())
	}
	// Who asks to begin is at work itself, and that is no reason to hold it.
	if err := s.stillAt(me, l, ask, q.ID != ""); err != nil {
		return no(wire.LandHold, err.Error())
	}
	return wire.Landable{Do: wire.LandGo, Folder: with.Folder, With: with.ID, Over: over}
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

// endLandings ends the waits for a pull request. How says for each session with which
// state and why, or no state to leave it.
func (s *Server) endLandings(repo string, number int, by string, how func(wire.Session) (state, why string)) (n int, err error) {
	for _, x := range s.store.List() {
		was := x
		was.Landings = nil
		for _, land := range x.Landings {
			if !sameRepo(land, repo, number) {
				continue
			}
			if land.State, land.Why = how(x); land.State == "" {
				continue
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

// unland tells the app that what waited in this row does so no more. If that does not
// arrive, the app hears it when it asks whether it may merge.
func (s *Server) unland(was wire.Session) {
	if len(was.Landings) == 0 {
		return
	}
	if l := s.linkOf(was.Computer); l != nil {
		for _, x := range was.Landings {
			l.send(wire.Command{Type: wire.Landing, Session: was.ID, ID: x.ID})
		}
	}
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
