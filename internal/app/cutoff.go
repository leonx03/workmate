package app

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/store"
)

// An update can be cut off: the power goes, or somebody ends workmate-update. All that has
// to be done is on the disk then, and the same program with the same words goes on or goes
// back. A person would have to know that, so the app starts it by itself. It does so only
// for a release, of which all that is started is signed, and never to begin an update.

// mostMends is how often it is tried for one update, over all starts of the app. Going back
// starts the app anew, so without an end to it that could go on for ever.
const mostMends = 3

// The steps of replace.json that count here, besides those of internal/ready.
const (
	stepApp  = "app"
	stepBack = "goingBack"
)

// What Settings says of one that is not ended, behind that it was cut off.
const (
	cutLink  = "Workmate ends it by itself once this computer is linked"
	cutSoon  = "Workmate ends it by itself soon"
	cutRest  = "Workmate ends it by itself once no session is at work"
	cutTried = "Workmate tried to end it by itself, and that did not work. The next version repairs it too"
	cutPress = "Press Update: that ends it first"
	cutHand  = "Start workmate-update once more, in the way it was started then"
)

// updaterRuns reports whether a workmate-update runs. It has this file for itself as long as it
// does, and the system lets go of that when it ends in whatever way. Who may not even open
// the file cannot run that program either.
func updaterRuns(dir string) bool {
	free, err := store.LockFile(filepath.Join(dir, "replace.lock"))
	if err == nil {
		free()
	}
	return errors.Is(err, store.ErrTaken)
}

// halfway reports whether something was replaced, and the update is not over. If no program
// is at work then, it was cut off, or could not put all back.
func halfway(x ready.Went) bool {
	return x.Began > 0 && x.Step != ready.Waits && x.Step != ready.Over
}

// ownWords reports whether an offer has commands of a person in it.
func ownWords(x *ready.Offer) bool { return x.Reach != "" || x.Replace != "" || x.Back != "" }

// needsItsWords reports whether what is ready is halfway, and has the only command that puts
// the server back. Then no other version may come in its place.
func (a *App) needsItsWords(x *ready.Offer) bool {
	last := ready.Last(a.opt.Dir)
	return x != nil && x.Replace != "" && x.ID == last.Offer && halfway(last)
}

func (u *updating) cutSays() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.cut
}

// watchCutOff ends an update that was cut off, once for each start of the app.
func (a *App) watchCutOff(ctx context.Context) {
	u, up, tried := &a.update, time.Now(), int64(0)
	for {
		if pause(ctx, u.times.Mend); ctx.Err() != nil {
			return
		}
		why := ""
		if last := ready.Last(a.opt.Dir); halfway(last) && u.isQuiet(a.opt.Dir) {
			var x *ready.Offer
			if x, why = a.mayEnd(last, time.Since(up), last.Began == tried); x != nil && a.endsCutOff(ctx, *x, last) {
				tried = last.Began
				if last = ready.Last(a.opt.Dir); halfway(last) {
					_, why = a.mayEnd(last, time.Since(up), true)
				}
			}
		}
		u.mu.Lock()
		u.cut = why
		u.mu.Unlock()
	}
}

// mayEnd gives the release with which it can be ended now, or what Settings says instead.
func (a *App) mayEnd(last ready.Went, up time.Duration, tried bool) (*ready.Offer, string) {
	person := cutHand
	if a.offered() != nil {
		person = cutPress
	}
	if last.Left != "" { // it was not cut off: it tried, and says itself what is wrong
		return nil, line("Not all of the old version is back: "+last.Left) + ". " + person
	}
	x, err := ready.Read(a.opt.Dir)
	if err != nil || x == nil || x.ID != last.Offer || x.List == nil || ownWords(x) || !isSelf(x.App.Path) {
		return nil, person
	}
	linked := a.LinkState() == Linked
	switch {
	case tried || a.mended(last.Began) >= mostMends:
		return nil, cutTried
	case last.Step == stepApp && !linked:
		return nil, cutLink // without a link the new app counts as one that does not work
	case !linked && up < a.update.times.Cold:
		return nil, cutSoon // its server, or Docker, can still be starting
	case last.Step == stepBack && len(a.wouldCut())+len(a.waitsFor()) > 0:
		return nil, cutRest // the app can be the new one still, and is ended then
	}
	return x, ""
}

func isSelf(path string) bool {
	self, err := os.Executable()
	if err != nil {
		return false
	}
	here, err := os.Stat(self)
	if err != nil {
		return false
	}
	there, err := os.Stat(path)
	return err == nil && os.SameFile(here, there)
}

// endsCutOff starts the program in the way of the button, and waits until it ended. It
// reports false if something else goes on just now.
func (a *App) endsCutOff(ctx context.Context, x ready.Offer, last ready.Went) bool {
	u, dir := &a.update, a.opt.Dir
	u.mu.Lock()
	ok := !u.puts && u.quiet(dir)
	u.mends = ok
	u.mu.Unlock()
	if !ok {
		return false
	}
	defer func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.mends = false
	}()
	err := a.mending(last.Began) // first, or a next start of the app would not know of it
	if err == nil {
		log.Printf("an update of Workmate was cut off at the step %s: it is ended now", last.Step)
		err = u.start(x, dir)
	}
	if err != nil {
		log.Printf("an update of Workmate that was cut off could not be ended: %v", err)
		return true
	}
	for updaterRuns(dir) && ctx.Err() == nil {
		pause(ctx, u.times.Look)
	}
	return true
}

// mends is how often the app tried to end one update.
type mends struct {
	Began int64 `json:"began"` // of that update
	Times int   `json:"times"`
}

func (a *App) mendsAt() string { return filepath.Join(ready.Releases(a.opt.Dir), "cutoff.json") }

func (a *App) mended(began int64) int {
	var x mends
	b, err := os.ReadFile(a.mendsAt())
	if err != nil || json.Unmarshal(b, &x) != nil || x.Began != began {
		return 0
	}
	return x.Times
}

func (a *App) mending(began int64) error {
	b, err := json.Marshal(mends{began, a.mended(began) + 1})
	if err != nil {
		return err
	}
	return store.WriteFile(a.mendsAt(), b)
}
