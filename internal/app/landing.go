package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/inorder"
	"github.com/leonx03/workmate/internal/wire"
)

// ---- A pull request that goes in by itself, once its checks are green ----
//
// The app waits and merges, because only that has the sign-in of GitHub and the
// rights. It merges the commit that was asked about, or nothing. The server has a
// veto, and is asked just before each try: what a person stopped is kept there first.
// So whatever is in doubt here, waits or ends.

const (
	landEvery   = 30 * time.Second
	greenFor    = 30 * time.Second // between two looks, so that a first quick check does not pass for all
	firstCheck  = 10 * time.Minute // for a check to appear
	landFor     = 24 * time.Hour
	mostRefused = 3 // times that GitHub refused the merge itself
)

// toLand is a wait of a session, on disk with its work. Its State is wire.LandWaits
// until it ended here. After that it is only there until the server is told.
type toLand struct {
	wire.Land
	Method   string    `json:"method"`
	Began    int64     `json:"began"`              // by the clock of this computer, in Unix milliseconds; Since is by that of the server
	Approved bool      `json:"approved,omitempty"` // by a person; else it began by Always, and ends with that
	Kept     bool      `json:"kept,omitempty"`     // the server has the step that it waits
	Tried    bool      `json:"tried,omitempty"`    // GitHub was asked to merge it, so it can be merged without this app knowing
	Refused  int       `json:"refused,omitempty"`
	Green    time.Time `json:"-"` // when that was first seen; a new start looks anew
}

func (x toLand) of(repo string, number int) bool {
	return x.Number == number && strings.EqualFold(x.Repo, repo)
}

// landings is what the app needs for that beside the disk.
type landings struct {
	one  sync.Mutex    // held while something is merged, also by the tool itself
	wake chan struct{} // look now

	now func() time.Time                                                    // for tests
	ask func(session string, ev wire.Event) (got agent.Said, answered bool) // the same
}

func (l *landings) ring() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// landing alters a wait of a session. Nothing is returned if there is none, or not any
// more. With an error it is so here, but the disk does not have it.
func (w *works) landing(session, id string, f func(*toLand)) (x *toLand, err error) {
	err = w.gone(session, func(y *work) {
		if i := slices.IndexFunc(y.Lands, func(z toLand) bool { return z.ID == id }); i >= 0 {
			y.Lands = slices.Clone(y.Lands) // others can have the list
			f(&y.Lands[i])
			now := y.Lands[i]
			x = &now
		}
	})
	return x, err
}

type landingOf struct {
	session string
	toLand
}

// landings lists the waits of all sessions, the oldest first.
func (w *works) landings() (list []landingOf) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for id, x := range w.all {
		for _, y := range x.Lands {
			list = append(list, landingOf{id, y})
		}
	}
	inorder.Sort(list, func(a, b landingOf) int {
		if a.Began != b.Began {
			return int(a.Began - b.Began)
		}
		return strings.Compare(a.ID, b.ID)
	})
	return list
}

func (a *App) watchLandings(ctx context.Context) {
	a.landAgain()
	for ctx.Err() == nil {
		a.lookAtLandings(ctx)
		select {
		case <-a.lands.wake:
		case <-time.After(landEvery): // counted from the last look, so that the next one can be the second green one
		case <-ctx.Done():
		}
	}
}

// landAgain tells the server at a start what waits, if that may not have arrived: the
// app can have ended between keeping it and telling it.
func (a *App) landAgain() {
	for _, x := range a.works.landings() {
		if x.State == wire.LandWaits && !x.Kept {
			a.tellLand(x.session, x.Land)
		}
	}
}

func (a *App) tellLand(session string, x wire.Land) error {
	return a.record(session, wire.Event{Kind: wire.Landing, Landing: &x, At: time.Now().UnixMilli()})
}

func (a *App) lookAtLandings(ctx context.Context) {
	for _, x := range a.works.landings() {
		if ctx.Err() == nil {
			a.lookAtLanding(ctx, x.session, x.ID)
		}
	}
}

// What a look at GitHub says of a wait: one of the states of a wire.Land in which it
// ended, or one of these.
const (
	landHold   = "hold"   // not yet, or GitHub does not know
	landUnsure = "unsure" // the checks are green, and GitHub does not know the rest yet
	landGreen  = "green"
)

type verdict struct {
	state, why string
	fault      bool
	failed     []string
}

// judge says what a look at GitHub means for a wait. It decides by the commit and the
// branch that were asked about, and never lets another one go on.
func judge(x toLand, p github.Pull, pr wire.PR, now time.Time) verdict {
	ended := func(why string) verdict { return verdict{state: wire.LandEnded, why: why} }
	age := now.Sub(time.UnixMilli(x.Began))
	switch {
	case pr.State == wire.Merged:
		return x.landed(p)
	case pr.State == wire.Closed && p.State != "open":
		return ended("it was closed without merging")
	case p.State != "open" || pr.State == wire.Closed:
		return verdict{state: landHold} // the two answers do not fit, so one of them is old
	case p.Head.SHA != x.Commit:
		return ended("there is a new commit, and only the one from before was asked about")
	case p.Base.Ref != x.Base:
		return ended(otherBase)
	case p.Draft || pr.State == wire.Draft:
		return ended("it is a draft now")
	case pr.State == wire.Changes:
		return ended("a reviewer asked for changes")
	case pr.Merge == wire.MergeConflicts:
		return verdict{state: wire.LandEnded, why: "it has conflicts with the branch that it goes into", fault: true}
	case pr.Commit != x.Commit:
		return verdict{state: landHold} // these are the checks of another commit
	case pr.Checks == wire.ChecksFailed:
		v := verdict{state: wire.LandEnded, why: "its checks failed", fault: true}
		for _, c := range pr.Runs {
			if c.State == wire.ChecksFailed && len(v.failed) < 3 {
				v.failed = append(v.failed, c.Name)
			}
		}
		return v
	case age >= landFor:
		return ended(tooLong)
	case pr.Checks == "" && age >= firstCheck:
		return ended("no check began within 10 minutes, so it can never be green; without checks, use when now")
	case pr.Checks != wire.ChecksPassed || slices.ContainsFunc(pr.Runs, func(c wire.Check) bool { return c.State != wire.ChecksPassed && c.State != wire.ChecksSkipped }):
		return verdict{state: landHold}
	case pr.Merge == wire.MergeReady:
		return verdict{state: landGreen}
	case pr.Merge == "" && pr.State == wire.Review:
		return ended("its checks passed, but GitHub still requires a review")
	}
	return verdict{state: landUnsure}
}

const (
	tooLong   = "it waited for 24 hours"
	otherBase = "it goes into another branch now than was asked about"
)

func (x toLand) old(now time.Time) bool { return now.Sub(time.UnixMilli(x.Began)) >= landFor }

// landed says what it means for a wait that a pull request is merged. One that Workmate
// tried to merge counts as its own, also if it went into another branch.
func (x toLand) landed(p github.Pull) verdict {
	switch {
	case p.Head.SHA != x.Commit || p.Base.Ref != x.Base && !x.Tried:
		return verdict{state: wire.LandEnded, why: "somebody else merged it, with another commit or into another branch than was asked about"}
	case p.Base.Ref != x.Base:
		return verdict{state: wire.LandMerged, why: fmt.Sprintf("but into the branch %q, while %q was asked about", p.Base.Ref, x.Base)}
	case x.Tried:
		return verdict{state: wire.LandMerged}
	}
	return verdict{state: wire.LandMerged, why: "somebody else merged it"}
}

// seePR gives what GitHub says now. The commit and the branch are asked last.
func (a *App) seePR(ctx context.Context, repo string, number int) (p github.Pull, pr wire.PR, err error) {
	list, _, err := a.opt.GitHub.Look(ctx, []github.Ref{{Repo: repo, Number: number, Whole: true}})
	if err != nil {
		return p, pr, err
	} else if len(list) != 1 || len(list[0]) != 1 {
		return p, pr, errors.New("GitHub does not say how this pull request is")
	}
	p, err = a.opt.GitHub.Pull(ctx, repo, number)
	return p, list[0][0], err
}

func (a *App) lookAtLanding(ctx context.Context, session, id string) {
	l := &a.lands
	l.one.Lock()
	defer l.one.Unlock()
	list := a.works.get(session).Lands
	i := slices.IndexFunc(list, func(x toLand) bool { return x.ID == id })
	if i < 0 {
		return
	}
	x := list[i]
	if x.State != wire.LandWaits {
		a.settleLanding(ctx, session, x)
		return
	}
	if a.update.held() {
		return
	}
	began := l.now()
	p, pr, err := a.seePR(ctx, x.Repo, x.Number)
	if err != nil {
		part := (*github.Partial)(nil)
		if errors.As(err, &part) && x.Tried { // whether that merged it is in another answer
			if p, err := a.opt.GitHub.Pull(ctx, x.Repo, x.Number); err == nil && p.Merged {
				a.endLanding(ctx, session, id, x.landed(p))
				return
			}
		}
		if x.old(began) && ctx.Err() == nil {
			why := tooLong + ", and GitHub gives no answer"
			if part != nil {
				why = fmt.Sprintf("%s, and GitHub gives no full answer: %q", tooLong, part.Text)
			}
			a.endLanding(ctx, session, id, verdict{state: wire.LandEnded, why: why})
		} else if !x.Green.IsZero() {
			a.works.landing(session, id, func(x *toLand) { x.Green = time.Time{} })
		}
		return
	}
	switch v := judge(x, p, pr, l.now()); v.state {
	case landHold:
		if !x.Green.IsZero() {
			a.works.landing(session, id, func(x *toLand) { x.Green = time.Time{} })
		}
	case landUnsure, landGreen:
		if x.Green.IsZero() {
			a.works.landing(session, id, func(x *toLand) { x.Green = l.now() })
		} else if v.state == landGreen && began.Sub(x.Green) >= greenFor {
			a.tryLanding(ctx, session, x, p)
		}
	default:
		a.endLanding(ctx, session, id, v)
	}
}

// tryLanding merges it, if the server and the rights still say that it may. All that
// takes long comes before the question to the server, because a stop after its answer
// can be too late. Only one short look comes after it: GitHub merges into the branch that
// the pull request has at that moment, and cannot be told which one it has to be.
func (a *App) tryLanding(ctx context.Context, session string, x toLand, p github.Pull) {
	if x.ID == "" {
		return // the server would take it for a question to begin, and its yes is none to merge
	}
	if !x.Kept && a.outbox.told() {
		x.Kept = true
		a.works.landing(session, x.ID, func(x *toLand) { x.Kept = true })
	}
	got, err := a.askLanding(ctx, wire.MayLand{Session: session, ID: x.ID, Kept: x.Kept, Repo: x.Repo, Number: x.Number, Commit: p.Head.SHA, Base: p.Base.Ref})
	if err != nil {
		return // no answer is no, and not the end
	}
	ended := func(why string) { a.endLanding(ctx, session, x.ID, verdict{state: wire.LandEnded, why: why}) }
	switch got.Do {
	case wire.LandGo:
	case wire.LandOver:
		if got.Why == "" {
			got.Why = a.says("the server", "Workmate") + " does not allow it any more"
		}
		ended(got.Why)
		return
	default:
		return
	}
	switch last, err := a.glance(ctx, x); {
	case err != nil:
		return
	case last.Base.Ref != x.Base:
		ended(otherBase)
		return
	case last.State != "open" || last.Draft || last.Head.SHA != x.Commit:
		return // the next look says what that means
	}
	free, _, _, err := a.mergesIn(session, got.Folder, got.Over, x.Repo)
	if err != nil {
		ended(err.Error())
		return
	}
	if !free && !x.Approved {
		ended("it may not be merged without a question any more")
		return
	}
	// A stop that came in the meantime has ended it here. If this cannot be written
	// down, nobody would know after a crash that it was tried.
	now, err := a.works.landing(session, x.ID, func(x *toLand) { x.Tried = x.Tried || x.State == wire.LandWaits })
	if err != nil || now == nil || now.State != wire.LandWaits || a.update.held() {
		return
	}
	err = a.opt.GitHub.Merge(context.WithoutCancel(ctx), x.Repo, x.Number, x.Commit, x.Method) // closing waits for it
	if err == nil {
		v := verdict{state: wire.LandMerged, why: "Workmate could not see afterwards into which branch"}
		if p, err := a.glance(context.WithoutCancel(ctx), x); err == nil {
			p.Head.SHA = x.Commit // GitHub merged no other one
			v = now.landed(p)
		}
		a.endLanding(ctx, session, x.ID, v)
		a.lookSoon()
		return
	}
	// The next look says whether it was merged after all, before anything else.
	log.Printf("a pull request that waited was not merged: %v", err)
	if no := (*github.Refused)(nil); errors.As(err, &no) && no.Code < http.StatusInternalServerError {
		now, _ = a.works.landing(session, x.ID, func(x *toLand) { x.Refused++ })
		if now != nil && now.Refused >= mostRefused {
			words := strings.TrimSpace(no.Text)
			if words == "" {
				words = no.Status
			}
			ended(fmt.Sprintf("GitHub refused to merge it %d times: %q", mostRefused, words))
		}
	}
}

// glance is a look at GitHub that may not take long.
func (a *App) glance(ctx context.Context, x toLand) (github.Pull, error) {
	ctx, cancel := context.WithTimeout(ctx, knock)
	defer cancel()
	return a.opt.GitHub.Pull(ctx, x.Repo, x.Number)
}

// endLanding ends a wait here, and tells the server. What a stop ended keeps that
// reason, unless it was merged.
func (a *App) endLanding(ctx context.Context, session, id string, v verdict) {
	x, _ := a.works.landing(session, id, func(x *toLand) {
		if x.State == wire.LandWaits || v.state == wire.LandMerged {
			x.State, x.Why, x.Fault, x.Failed = v.state, v.why, v.fault, v.failed
		}
	})
	if x != nil {
		a.settleLanding(ctx, session, *x)
	}
}

// settleLanding tells the server how a wait ended, and forgets it once that is written
// down. If GitHub was asked to merge it, it is first seen whether that happened. Without
// an answer it is tried again at the next look; it never merges any more. If GitHub does
// answer, but still only with an error when the time of the wait is over, then what is
// told is that nobody knows it.
func (a *App) settleLanding(ctx context.Context, session string, x toLand) {
	if x.Tried && x.State != wire.LandMerged {
		p, err := a.opt.GitHub.Pull(ctx, x.Repo, x.Number)
		no := (*github.Refused)(nil)
		switch {
		case err == nil && p.Merged:
			if v := x.landed(p); v.state == wire.LandMerged {
				x.State, x.Why, x.Fault, x.Failed = v.state, v.why, false, nil
			}
		case err == nil:
		case errors.As(err, &no) && x.old(a.lands.now()):
			x.State, x.Unsure, x.Fault, x.Failed = wire.LandEnded, true, false, nil
			x.Why = fmt.Sprintf("Workmate asked GitHub to merge it and does not know whether that happened, because GitHub only answers with %q", strings.TrimSpace(no.Status+" "+no.Text))
		default:
			return
		}
	}
	if a.tellLand(session, x.Land) == nil {
		a.works.gone(session, func(w *work) {
			w.Lands = slices.DeleteFunc(slices.Clone(w.Lands), func(y toLand) bool { return y.ID == x.ID })
		})
	}
}

// stopLandings ends waits at once, also while one of them is looked at. The state and
// the reason say how; without a state it goes on. It returns those that it ended.
func (a *App) stopLandings(how func(landingOf) (state, why string)) (list []toLand) {
	for _, x := range a.works.landings() {
		state, why := how(x)
		if state == "" || x.State != wire.LandWaits {
			continue
		}
		now, _ := a.works.landing(x.session, x.ID, func(x *toLand) {
			if x.State == wire.LandWaits {
				x.State, x.Why = state, why
			}
		})
		if now == nil {
			continue
		}
		list = append(list, *now)
		if now.Tried {
			a.lands.ring() // whether it was merged takes a look at GitHub
		} else {
			a.settleLanding(context.Background(), x.session, *now)
		}
	}
	return list
}

// refusedLandings ends all waits here for a pull request that a person did not want
// merged. The session that asked knows it from the answer of its tool.
func (a *App) refusedLandings(session, repo string, number int) {
	a.stopLandings(func(x landingOf) (string, string) {
		switch {
		case !x.of(repo, number):
			return "", ""
		case x.session == session:
			return wire.LandCancelled, "the user refused this merge"
		}
		return wire.LandEnded, "the user refused to merge it"
	})
}

// landedNow settles what a session waited for and merged itself. Who else waited for it
// hears that.
func (a *App) landedNow(session, repo string, number int) {
	for _, x := range a.works.landings() {
		if x.session == session && x.of(repo, number) {
			a.works.landing(session, x.ID, func(x *toLand) { x.Tried = false }) // it is known now
		}
	}
	a.stopLandings(func(x landingOf) (string, string) {
		if x.session != session || !x.of(repo, number) {
			return "", ""
		}
		return wire.LandCancelled, "this session merged it itself"
	})
	a.lands.ring()
}

func (a *App) cancelLanding(session, repo string, number int) string {
	name := fmt.Sprintf("%s#%d", repo, number)
	list := a.stopLandings(func(x landingOf) (string, string) {
		if x.session != session || !x.of(repo, number) {
			return "", ""
		}
		return wire.LandCancelled, "the session that asked for it cancelled it"
	})
	switch {
	case len(list) == 0:
		return "Nothing of yours waited to merge " + name + ". If it did before, you got or get a message about how that ended."
	case slices.ContainsFunc(list, func(x toLand) bool { return x.Tried }):
		return name + " does not wait any more. But Workmate had asked GitHub to merge it already: you get a message if that went through."
	}
	return name + " does not wait any more, and Workmate did not merge it."
}

var errOldLand = errors.New("The server is older than Workmate on this computer and cannot let a pull request wait for its checks yet, so nothing waits. Tell the user to update the server.")

// askLanding asks the server whether a pull request may be merged now, or without an ID
// whether it may begin to wait. An answer that comes late is none, because a stop can
// have come after it.
func (a *App) askLanding(ctx context.Context, q wire.MayLand) (got wire.Landable, err error) {
	b, err := json.Marshal(q)
	if err != nil {
		return got, err
	}
	ctx, cancel := context.WithTimeout(ctx, knock)
	defer cancel()
	r, err := a.request(ctx, http.MethodPost, "/api/app/landing", bytes.NewReader(b))
	if err != nil {
		return got, err
	}
	resp, err := a.client().Do(r)
	if err != nil {
		return got, a.noServer()
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return got, json.NewDecoder(resp.Body).Decode(&got)
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return got, errOldLand
	}
	return got, badStatus(resp.StatusCode)
}

// stillWaits asks the server whether a wait goes on that the session asks for once more.
// A person can have ended it while this computer had no link, and that is then not known
// here. If so it ends here too, and makes room for a new one.
func (a *App) stillWaits(ctx context.Context, session string, x toLand) (bool, error) {
	got, err := a.askLanding(ctx, wire.MayLand{Session: session, ID: x.ID, Kept: x.Kept, Repo: x.Repo, Number: x.Number, Commit: x.Commit, Base: x.Base})
	switch {
	case errors.Is(err, errOldLand):
		return false, err
	case err == nil && (got.Do == wire.LandGo || got.Do == wire.LandHold):
		return true, nil
	case err != nil || got.Do != wire.LandOver:
		return false, errors.New(a.says("The server", "Workmate") + " did not answer whether this still waits, so nothing changed: what you asked for before stays as it was. Try again later.")
	}
	a.stopLandings(func(y landingOf) (string, string) {
		if y.session != session || y.ID != x.ID {
			return "", ""
		}
		return wire.LandCancelled, "the session asked for it anew"
	})
	return false, nil
}

// mayBegin asks the server whether a session may begin to wait. It says why not in the
// words for its tool.
func (a *App) mayBegin(ctx context.Context, session, repo string, number int, was github.Pull) (got wire.Landable, err error) {
	got, err = a.askLanding(ctx, wire.MayLand{Session: session, Repo: repo, Number: number, Commit: was.Head.SHA, Base: was.Base.Ref})
	switch {
	case errors.Is(err, errOldLand):
		return got, err
	case err != nil:
		return got, errors.New(a.says("The server", "Workmate") + " did not answer whether this may wait, so nothing waits. Try again later.")
	case got.Do != wire.LandGo || got.ID == "" || got.Since <= 0:
		if got.Why == "" {
			got.Why = a.says("the server", "Workmate") + " does not allow it now"
		}
		return got, errors.New(got.Why + ". Nothing waits.")
	}
	return got, nil
}

// fitToWait looks whether a pull request can begin to wait, or go on after a person took
// a while.
func (a *App) fitToWait(ctx context.Context, repo string, number int, was github.Pull) error {
	p, pr, err := a.seePR(ctx, repo, number)
	if err != nil {
		return fmt.Errorf("%w. Nothing waits.", err)
	} else if p != was {
		return errors.New("This pull request changed in the meantime, so nothing waits. Look at it again.")
	}
	now := a.lands.now()
	v := judge(toLand{Land: wire.Land{Commit: was.Head.SHA, Base: was.Base.Ref}, Began: now.UnixMilli()}, p, pr, now)
	if v.state != wire.LandEnded && v.state != wire.LandMerged {
		return nil
	}
	if len(v.failed) > 0 {
		v.why += fmt.Sprintf(" (%q)", v.failed)
	}
	return fmt.Errorf("%s#%d cannot wait to be merged: %s. Nothing waits.", repo, number, v.why)
}

// beginLanding lets a pull request wait, for a session that may merge it. It is on disk
// before the tool answers. What the session waited for with it before makes room.
func (a *App) beginLanding(session, method string, approved bool, repo string, number int, was github.Pull, got wire.Landable) (string, bool) {
	x := toLand{Land: wire.Land{ID: got.ID, Repo: repo, Number: number, Commit: was.Head.SHA, Base: was.Base.Ref, Since: got.Since, State: wire.LandWaits, With: got.With},
		Method: method, Approved: approved, Began: a.lands.now().UnixMilli()}
	if err := a.works.surely(session, func(w *work) { w.Lands = append(slices.Clone(w.Lands), x) }); err != nil {
		return "This computer cannot write down that this waits: " + reason(err) + ". Nothing waits.", false
	}
	err := a.tellLand(session, x.Land)
	a.stopLandings(func(y landingOf) (string, string) {
		if y.session != session || !y.of(repo, number) || y.ID == x.ID && err == nil {
			return "", ""
		}
		return wire.LandCancelled, "the session asked for it anew"
	})
	if err != nil {
		return err.Error(), false
	}
	a.lands.ring()
	return fmt.Sprintf("%s#%d waits. Workmate merges it by itself once its checks are green, at commit %s into %s and no other. A new commit, failed checks or a conflict ends that. End your turn now instead of waiting: you get a message when it was merged, or why not.",
		repo, number, was.Head.SHA, was.Base.Ref), true
}
