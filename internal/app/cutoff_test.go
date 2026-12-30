package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/store"
)

// went writes how far an update is, as workmate-update does.
func (h *gitHub) went(x ready.Went) {
	h.t.Helper()
	b, err := json.Marshal(x)
	if err == nil {
		err = store.WriteFile(filepath.Join(h.a.opt.Dir, "replace.json"), b)
	}
	if err != nil {
		h.t.Error(err)
	}
}

// updaterRuns has the lock of workmate-update until free is called.
func (h *gitHub) updaterRuns() (free func()) {
	h.t.Helper()
	path := filepath.Join(h.a.opt.Dir, "replace.lock")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		h.t.Fatal(err)
	}
	free, err := store.LockFile(path)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(free)
	return free
}

// cutOff is an app that started after an update to the release newer was cut off. Its
// program does what ends says once it is started again, with the lock.
func (h *gitHub) cutOff(step string, ends func(x ready.Offer)) (started *atomic.Int32, was *ready.Offer) {
	h.t.Helper()
	h.releases(newer)
	h.found("a release", foundReady)
	was = h.a.offered()
	h.went(ready.Went{Began: 7, Step: step, Offer: was.ID})
	return h.starts(ends), was
}

func (h *gitHub) starts(ends func(x ready.Offer)) *atomic.Int32 {
	started := new(atomic.Int32)
	h.a.update.times.Mend, h.a.update.times.Look = 10*time.Millisecond, 5*time.Millisecond
	h.a.update.start = func(x ready.Offer, dir string) error {
		started.Add(1)
		if dir != h.a.opt.Dir {
			h.t.Errorf("it is started for %s", dir)
		}
		if ends == nil {
			return errors.New("it does not begin")
		}
		free := h.updaterRuns()
		go func() {
			defer free()
			time.Sleep(30 * time.Millisecond)
			ends(x)
		}()
		return nil
	}
	return started
}

// mendsNow runs the loop that ends what was cut off, until the test or stop ends it.
func (h *gitHub) mendsNow() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.a.watchCutOff(ctx); close(done) }()
	stop = func() { cancel(); <-done }
	h.t.Cleanup(stop)
	return stop
}

func (h *gitHub) says(what, want string) {
	h.t.Helper()
	eventually(h.t, what+": Settings says "+want, func() bool { return h.a.releaseState().Cut == want })
}

// next looks once more, and wants the release after it to be ready.
func (h *gitHub) next(what string) {
	h.t.Helper()
	h.releases("2026.12.29")
	h.found(what, foundReady)
	if o := h.a.offered(); o == nil || o.List.Version != "2026.12.29" {
		h.t.Errorf("%s: the button is for %+v", what, o)
	}
}

// Wherever it was cut off, it is ended by itself, and the next release is found.
func TestWhatWasCutOffIsEnded(t *testing.T) {
	for _, step := range []string{"server", stepApp, stepBack} {
		t.Run(step, func(t *testing.T) {
			h := newGitHub(t)
			started, was := h.cutOff(step, func(x ready.Offer) {
				if err := ready.Drop(h.a.opt.Dir, func(y ready.Offer) bool { return y.ID == x.ID }); err != nil {
					t.Error(err)
				}
				h.went(ready.Went{Began: 7, Ended: 8, Step: ready.Over, Outcome: "replaced", Offer: x.ID})
			})
			if step != "server" { // then the release itself runs by now
				server.Release = newer
			}
			h.a.setLink(Linked)
			h.mendsNow()
			eventually(t, "it is ended", func() bool { return ready.Last(h.a.opt.Dir).Step == ready.Over })
			eventually(t, "the program is gone", func() bool { return h.a.update.isQuiet(h.a.opt.Dir) })
			h.says("after it", "")
			time.Sleep(50 * time.Millisecond)
			if n := started.Load(); n != 1 {
				t.Errorf("it was started %d times for %s", n, was.ID)
			}
			h.next("the next release")
		})
	}
}

// One that only waited for the sessions replaced nothing. Starting it again would be an
// update that nobody asks for now, so it only counts as over.
func TestAnUpdateThatWaitedIsNotBegunAgain(t *testing.T) {
	h := newGitHub(t)
	started, was := h.cutOff(ready.Waits, nil)
	h.a.setLink(Linked)
	h.mendsNow()
	time.Sleep(100 * time.Millisecond)
	if n := started.Load(); n > 0 || h.a.releaseState().Cut != "" {
		t.Errorf("it was started %d times, and Settings says %q", n, h.a.releaseState().Cut)
	}
	if o := h.a.offered(); o == nil || o.ID != was.ID {
		t.Errorf("the button is for %+v", o)
	}
	h.next("the next release")
}

// If it cannot be ended, that is tried once for each start of the app and three times in
// all. The app looks for a release all the same.
func TestWhatCannotBeEnded(t *testing.T) {
	for name, ends := range map[string]func(ready.Offer){"it does not begin": nil, "it changes nothing": func(ready.Offer) {}} {
		t.Run(name, func(t *testing.T) {
			h := newGitHub(t)
			started, was := h.cutOff(stepApp, ends)
			server.Release = newer
			h.a.setLink(Linked)
			for start, want := range []int32{1, 2, 3, 3, 3} {
				stop := h.mendsNow()
				h.says("it was tried", cutTried)
				time.Sleep(60 * time.Millisecond)
				if stop(); started.Load() != want {
					t.Fatalf("after start %d of the app it was tried %d times, want %d", start+1, started.Load(), want)
				}
			}
			h.found("the one that runs", foundNewest)
			if o, err := ready.Read(h.a.opt.Dir); err != nil || o == nil || o.ID != was.ID || ready.Same(o.All()...) != nil {
				t.Errorf("what it needs is not there any more: %+v, %v", o, err)
			}
			h.next("the next release")
			// That one ends it first, once a person wants it.
			h.mendsNow()
			h.says("with another version ready", cutPress)
			if started.Load() != 3 {
				t.Error("an update that nobody asked for was begun")
			}
		})
	}
}

// What the program says itself, once it could not put all back, is for a person.
func TestWhatIsNotAllBack(t *testing.T) {
	h := newGitHub(t)
	started, was := h.cutOff(stepBack, nil)
	h.went(ready.Went{Began: 7, Ended: 8, Step: stepBack, Left: "the old server is not back", Offer: was.ID})
	h.a.setLink(Linked)
	h.mendsNow()
	h.says("it could not go back", "Not all of the old version is back: the old server is not back. "+cutPress)
	if started.Load() > 0 {
		t.Error("it was started")
	}
	h.next("the next release")
}

// The app counts as one that does not work without a link, and going back can end it.
func TestWhenItMayBeEnded(t *testing.T) {
	h := newGitHub(t)
	_, was := h.cutOff(stepApp, nil)
	h.a.update.times.Cold = time.Minute
	may := func(step string, link string, up time.Duration, want string) {
		t.Helper()
		h.a.setLink(link)
		x, why := h.a.mayEnd(ready.Went{Began: 7, Step: step, Offer: was.ID}, up, false)
		if why != want || (x != nil) != (want == "") {
			t.Errorf("%s, %s, after %s: %+v %q, want %q", step, link, up, x, why, want)
		}
	}
	may(stepApp, Linked, 0, "")
	may(stepApp, Connecting, time.Hour, cutLink)
	may("server", Linked, 0, "")
	may("server", Connecting, 0, cutSoon)
	may("server", Connecting, time.Hour, "")
	may(stepBack, Connecting, 0, cutSoon)
	may(stepBack, Connecting, time.Hour, "")
	h.a.update.mu.Lock()
	h.a.update.inside[keyStep]++ // a key is being changed
	h.a.update.mu.Unlock()
	may(stepBack, Linked, time.Hour, cutRest)
	may(stepApp, Linked, 0, "")
	h.a.update.leave(keyStep)
	may(stepBack, Linked, 0, "")
}

// Commands of a person, an own build and another version than the one that was cut off are
// never started by itself.
func TestOnlyTheReleaseThatWasCutOffIsStarted(t *testing.T) {
	h := newGitHub(t)
	started, was := h.cutOff("server", nil)
	h.a.setLink(Linked)
	for what, change := range map[string]func(x *ready.Offer){
		"another version":  func(x *ready.Offer) { x.ID = "another" },
		"a way to ask":     func(x *ready.Offer) { x.Reach = "ask" },
		"a way back":       func(x *ready.Offer) { x.Back = "back" },
		"for another app":  func(x *ready.Offer) { x.App.Path = x.New.Path },
		"an own build":     func(x *ready.Offer) { x.Release = nil },
		"no list any more": func(x *ready.Offer) { x.Release = &ready.File{Path: x.Release.Path + "x", Sum: x.Release.Sum} },
	} {
		x := *was
		change(&x)
		if err := x.Write(h.a.opt.Dir); err != nil {
			t.Fatal(err)
		}
		if y, why := h.a.mayEnd(ready.Last(h.a.opt.Dir), 0, false); y != nil || why != cutPress && why != cutHand {
			t.Errorf("%s: %+v %q", what, y, why)
		}
	}
	// With the command that puts the server back in it, no other version takes its place.
	// Its number is new, as of all that is put ready: by that the app knows it from the last.
	x := *was
	x.ID, x.Replace, x.Back = "with commands", "new", "old"
	if err := x.Write(h.a.opt.Dir); err != nil {
		t.Fatal(err)
	}
	h.went(ready.Went{Began: 7, Step: "server", Offer: x.ID})
	h.releases("2026.12.29")
	h.found("a newer release", foundBusy)
	if o, err := ready.Read(h.a.opt.Dir); err != nil || o == nil || o.ID != x.ID || ready.Same(o.All()...) != nil {
		t.Errorf("the words are gone: %+v %v", o, err)
	}
	h.went(ready.Went{Began: 7, Step: ready.Over, Offer: x.ID})
	h.found("once it is over", foundReady)
	if started.Load() > 0 {
		t.Error("something was started")
	}
}

// As long as the program runs, nothing is started beside it. If only that one is ended, the
// app ends the rest.
func TestAProgramThatRunsIsLeftAlone(t *testing.T) {
	h := newGitHub(t)
	started, was := h.cutOff("server", func(x ready.Offer) { h.went(ready.Went{Began: 7, Step: ready.Over, Offer: x.ID}) })
	h.a.setLink(Linked)
	free := h.updaterRuns()
	h.mendsNow()
	time.Sleep(80 * time.Millisecond)
	if x := h.a.releaseState(); started.Load() > 0 || x.Cut != "" {
		t.Fatalf("it was started %d times beside the other, and Settings says %q", started.Load(), x.Cut)
	}
	h.found("while it runs", foundBusy)
	free()
	eventually(t, "it is ended", func() bool { return ready.Last(h.a.opt.Dir).Step == ready.Over })
	if started.Load() != 1 || was == nil {
		t.Errorf("it was started %d times", started.Load())
	}
}

// Nobody can begin an update while the app ends the last one.
func TestNoUpdateBeginsWhileOneIsEnded(t *testing.T) {
	h := newGitHub(t)
	var got error
	_, _ = h.cutOff("server", func(x ready.Offer) {
		got = h.a.beginUpdate(false, "", x.ID)
		h.went(ready.Went{Began: 7, Step: ready.Over, Offer: x.ID})
	})
	h.a.setLink(Linked)
	h.mendsNow()
	eventually(t, "it is ended", func() bool { return ready.Last(h.a.opt.Dir).Step == ready.Over && h.a.update.isQuiet(h.a.opt.Dir) })
	if !errors.Is(got, errUpdates) {
		t.Errorf("pressing Update gives %v", got)
	}
}

// Switched off, what was ready goes: at once if nothing was replaced, and else once that
// is ended with it.
func TestSwitchedOffAfterACut(t *testing.T) {
	for _, step := range []string{ready.Waits, "server", stepApp, stepBack} {
		t.Run(step, func(t *testing.T) {
			h := newGitHub(t)
			started, was := h.cutOff(step, func(x ready.Offer) { h.went(ready.Went{Began: 7, Step: ready.Over, Code: 5, Offer: x.ID}) })
			if err := h.a.SetUpdates(false); err != nil {
				t.Fatal(err)
			}
			h.a.endReleases()
			if step != ready.Waits {
				if o, err := ready.Read(h.a.opt.Dir); err != nil || o == nil || o.ID != was.ID || ready.Same(o.All()...) != nil {
					t.Fatalf("what it needs to end went: %+v %v", o, err)
				}
				h.a.setLink(Linked)
				h.mendsNow()
				eventually(t, "it is ended", func() bool { return ready.Last(h.a.opt.Dir).Step == ready.Over && h.a.update.isQuiet(h.a.opt.Dir) })
				h.a.endReleases()
			}
			if o, err := ready.Read(h.a.opt.Dir); o != nil || err != nil || h.a.Config().Updates != updatesOff {
				t.Errorf("it is ready still: %+v %v, %s", o, err, h.a.Config().Updates)
			}
			if got := slices.DeleteFunc(h.there(), func(f string) bool { return !strings.Contains(f, "/") }); len(got) > 0 {
				t.Errorf("there is still %q", got)
			}
			if want := int32(1); step != ready.Waits && started.Load() != want || step == ready.Waits && started.Load() != 0 {
				t.Errorf("it was started %d times", started.Load())
			}
		})
	}
}

// TestRealCutOffEndsByItself in internal/replace waits for these times.
func TestHowSoonTheAppSeesACut(t *testing.T) {
	a, err := Open(Options{Dir: t.TempDir(), Agent: &agent.Host{}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.outbox.file.Close()
	if x := a.update.times; x.Mend < 10*time.Second || x.Mend > time.Minute || x.Cold < 5*time.Minute {
		t.Errorf("%+v", x)
	}
}
