package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/desk"
	"github.com/leonx03/workmate/internal/wire"
)

// errAsks is why a step is not done yet: with a yes for one program a person approves it first.
var errAsks = errors.New("this step waits for a yes")

var (
	errStale    = errors.New("the window, or what it shows, is not as it was when the user saw this step and said yes, so that yes does not count any more. Look well at what is there now, and do the step again if it is still right. If something in the window changes by itself, such as a clock or a video, no yes can count for it: stop that first if you can, or ask the user to do this step")
	errRestless = fmt.Errorf("%w, such as a clock or a video, so no yes can count for it, and the user was not asked. Wait until it is still or stop it if you can, and do the step again, or ask the user to do this step", desk.ErrMoves)
	errSkipped  = errors.New(strings.TrimSuffix(skipped, "."))
	errNoNeed   = errors.New("the user now lets this session use the computer, so no step waits for a yes any more. Look well at what is there now. If the task still needs that step, do it again")
)

// card is a step that waits for a yes. There is no driver meanwhile, so nothing can press a key or
// move the mouse, and what comes from the window of Workmate is of a person.
type card struct {
	wait int64         // its number
	to   chan stepWord // has room for the only answer
}

// stepWord is what a person says about it.
type stepWord struct {
	word   string // wire.DeskApprove, DeskSkip or, if the session may use the whole computer by now, DeskAll
	here   bool   // in the window of this computer, so that person is at the mouse
	breaks int    // of the connection up to then, see task
}

var (
	errNoStep = errors.New("this step does not wait for you any more. Look what is there now")
	errCutOff = errors.New("Workmate has no connection now, so nobody could watch or stop this. Try it again once it is back")
)

// answersStep takes what a person says about the step that waits. That has to be the one with
// this number, and it takes one answer.
func (a *App) answersStep(session, word string, wait int64, here bool) error {
	d := &a.desks
	t := d.of(session)
	if t == nil {
		return errNoStep
	}
	t.mu.Lock()
	breaks := t.breaks // before the look at the line, so that a break after that counts
	t.mu.Unlock()
	if word == wire.DeskApprove && a.alone(t) {
		return errCutOff
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.task != t || t.card == nil || wait == 0 || t.card.wait != wait {
		return errNoStep
	}
	t.card.to <- stepWord{word, here, breaks}
	t.card = nil
	return nil
}

// misses keeps whether the last yes came to nothing, for the page.
func (a *App) misses(t *task, is bool) {
	a.desks.mu.Lock()
	defer a.desks.mu.Unlock()
	t.missed = is
}

// asksYes has a person approve a step, and then does it. The yes is for this one step, on the
// window and the picture that the person saw. Until it comes nothing else happens, and it has no
// time of its own. It gives the driver with which the call goes on; there is none if it does not.
func (a *App) asksYes(ctx context.Context, t *task, x DeskDriver, step int, s deskStep) (DeskDriver, context.Context, error) {
	window, had, model := t.front, t.window, t.shown
	all, saw, err := a.atRest(ctx, x, window)
	if err != nil {
		return x, ctx, err
	}
	if w, err := a.opt.Desk.Front(); err != nil || w.ID != window.ID || w.Bounds != window.Bounds {
		return x, ctx, errMoved // the picture is of another one
	}
	defer a.counts(t, "")
	got, err := a.waitsForYes(t, s, saw)
	if err == nil {
		err = a.leftAlone(t, s, &got)
	}
	if err == nil {
		x, ctx, err = a.ready(t)
	}
	if err == nil && got.word != wire.DeskSkip && t.breaksNow() != got.breaks {
		err = errBroke
	}
	if err != nil && got.word == wire.DeskSkip { // whatever else there was, the model hears that too
		err = fmt.Errorf("%w. %w", errSkipped, err)
	}
	if err != nil {
		return nil, nil, err
	}
	switch got.word {
	case wire.DeskSkip:
		return x, ctx, errSkipped
	case wire.DeskAll:
		return x, ctx, errNoNeed
	}
	t.mu.Lock()
	t.shown, t.window = model, had // places are still in the picture of the model
	t.mu.Unlock()
	t.given = &asSeen{window, all}
	err = a.deskStep(ctx, t, x, step, s)
	t.given = nil
	if errors.Is(err, errStale) {
		a.misses(t, true)
		a.showWait(t, wire.Desktop{State: wire.DeskLive}) // what comes next can fail before it shows anything
	}
	return x, ctx, err
}

// asSeen is a window with what it showed when a person was asked about it.
type asSeen struct {
	desk.Window
	all *desk.Still
}

// atRest gives what a window shows once nothing moves in it any more, and the picture of that. It
// is about what a person can see of it on their card, so about the screen in the picture.
func (a *App) atRest(ctx context.Context, x DeskDriver, w desk.Window) (all *desk.Still, p desk.Picture, err error) {
	on, ok := x.(desk.Reader)
	if !ok {
		return nil, p, errors.New("this step needs a yes, and nobody can give it here")
	}
	shot := func() (desk.Picture, error) { return x.Look(ctx, w.Bounds) }
	if p, err = shot(); err != nil {
		return nil, p, err
	}
	part := w.Shows
	if part.Width < 1 {
		part = w.Bounds
	}
	all, p, err = desk.Settle(ctx, on, part.Both(p.Bounds), deskBlink, 3*deskWait, shot)
	if errors.Is(err, desk.ErrMoves) {
		err = errRestless
	}
	return all, p, err
}

// waitsForYes lets go of the mouse and keyboard, shows the step and waits for an answer. That can
// take until the time of the task is over. A break of the connection changes nothing about it.
func (a *App) waitsForYes(t *task, s deskStep, saw desk.Picture) (got stepWord, err error) {
	a.dropTask(t)
	c := &card{wait: a.desks.waitsAnew(), to: make(chan stepWord, 1)}
	t.wait = c.wait
	t.unsay()
	show := wire.Desktop{State: wire.DeskReview}
	if s.Do == desk.Key {
		show.Press = keysOf(s.Keys)
	} else {
		show.Type = s.Text
	}
	a.counts(t, haltCard)
	a.desks.mu.Lock()
	t.card = c
	a.desks.mu.Unlock()
	defer func() {
		a.desks.mu.Lock()
		defer a.desks.mu.Unlock()
		t.card = nil
	}()
	a.showWaitAt(t, show, saw.JPEG)
	for {
		select {
		case got = <-c.to:
			return got, nil
		case <-t.poke: // a Go on is no yes, and what is about this step comes the other way
		case <-t.done:
			return got, a.whyEnded(t)
		case <-time.After(deskPace / 2):
		}
		if err := a.stillMay(t); err != nil {
			return got, err
		}
		if t.wide.Load() {
			return stepWord{word: wire.DeskAll, breaks: t.breaksNow()}, nil
		}
		if !a.alone(t) && a.anew(t.session) {
			a.showWaitAt(t, show, saw.JPEG)
		}
	}
}

// leftAlone waits after such an answer until nobody uses the mouse or keyboard. Who gives it in the
// window of this computer is at the mouse, so there a moment is enough.
func (a *App) leftAlone(t *task, s deskStep, got *stepWord) error {
	quiet, began := deskQuiet, time.Time{}
	if got.here {
		quiet = min(deskBusy, deskQuiet)
	}
	if !a.passed(t).IsZero() && a.stopLate(t) { // a Stop from during a break can still come
		quiet, began = deskQuiet, time.Now()
	}
	t.last, t.hand = time.Time{}, time.Now()
	a.showWait(t, wire.Desktop{State: wire.DeskLive, Now: s.say()}) // so the page asks no more
	for shown := (wire.Desktop{}); ; {
		now, last := time.Now(), t.person.Last()
		at := last.Add(quiet)
		if from := began.Add(quiet); from.After(at) {
			at = from
		}
		if t.breaksNow() != got.breaks && got.word != wire.DeskSkip { // that one needs nobody who can stop it
			return errBroke
		}
		if !now.Before(at) {
			return nil
		}
		show := wire.Desktop{State: wire.DeskPaused, Itself: true}
		if now.Sub(last) >= deskBusy {
			show.Back = at.UnixMilli()
		}
		if show != shown {
			a.showWait(t, show)
			shown = show
		}
		select {
		case word := <-t.poke:
			if word == wire.DeskSkip { // it is not too late for that
				got.word = word
			}
			return nil
		case <-t.done:
			return a.whyEnded(t)
		case <-time.After(min(deskPace/2, at.Sub(now))):
		}
	}
}

// sameAs brings the program of a step to the front again, and says whether that is still the
// window, at its place and with each pixel as it was, that a person said yes to. A caret may blink
// in it. In doubt it is not.
func (a *App) sameAs(ctx context.Context, t *task, x DeskDriver) error {
	was, on := t.given, x.(desk.Reader)
	if w, err := a.opt.Desk.Front(); err != nil || w.ID != was.ID {
		if _, err := a.opt.Desk.Raise(t.program); err != nil {
			return errStale
		}
	}
	for end := time.Now().Add(max(deskWait, 2*deskBlink)); ; pause(ctx, deskPeek) {
		if w, err := a.opt.Desk.Front(); err == nil && w.ID == was.ID && w.Bounds == was.Bounds && t.fits(w) {
			if same, err := was.all.Is(ctx, on); err != nil || same {
				return err
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !time.Now().Before(end) {
			return errStale
		}
	}
}

// breaksNow is how often the connection broke during a task.
func (t *task) breaksNow() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.breaks
}

// keysOf is how a person reads keys that go down together.
func keysOf(keys []string) string {
	all := []string{}
	for _, k := range keys {
		all = append(all, strings.ToUpper(k[:1])+k[1:])
	}
	return strings.Join(all, "+")
}
