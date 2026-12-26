package app

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// question waits for a person before there is an agent that could ask.
type question struct {
	session string
	done    chan bool
}

// ask puts a question of Workmate about the next turn in a session, and waits
// for the answer. The end of a turn closes the questions before it, so a turn
// that is still busy, or just stopped, ends first.
//
// An update takes the question back, and it is asked again after that.
func (a *App) ask(ctx context.Context, session string, ev wire.Event) bool {
	a.update.leave(session)
	defer a.update.enter(ctx, session)
	for ctx.Err() == nil {
		if ok, answered := a.askOnce(ctx, session, ev); answered {
			return ok
		}
		a.update.enter(ctx, session)
		a.update.leave(session)
	}
	return false
}

func (a *App) askOnce(ctx context.Context, session string, ev wire.Event) (ok, answered bool) {
	for a.opt.Agent.Working(session) {
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return false, false
		}
	}
	ev.Kind, ev.ID, ev.At = wire.Ask, "workmate-"+store.NewID(), time.Now().UnixMilli()
	q := question{session, make(chan bool, 1)}
	a.mu.Lock()
	if a.update.held() {
		a.mu.Unlock()
		return false, false
	}
	a.asks[ev.ID] = q
	a.record(session, ev)
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.asks, ev.ID)
		a.mu.Unlock()
	}()
	select {
	case ok, answered = <-q.done:
		return ok, answered
	case <-ctx.Done():
		return false, false
	}
}

// answered gives an answer to whoever asked: Workmate or the agent.
func (a *App) answered(session, id string, ok, here bool) bool {
	return a.answeredFor(session, id, ok, here, 0, "")
}

// answeredFor is answered with the time that the person chose.
func (a *App) answeredFor(session, id string, ok, here bool, minutes int, keep string) bool {
	lost := ok && a.outbox.broken()
	ok = ok && !lost
	a.mu.Lock()
	q, open := a.asks[id]
	open = open && q.session == session
	if open {
		delete(a.asks, id)
	}
	a.mu.Unlock()
	if open {
		q.done <- ok
		return true
	}
	if lost {
		return a.opt.Agent.Lose(session, id)
	}
	return a.opt.Agent.AnswerFor(session, id, ok, here, minutes, keep == wire.ThisSession)
}

// interrupt stops what a session does, also if that is waiting for an answer.
// With names, only the turns of those messages stop; a question before the turn
// of another one stays.
func (a *App) interrupt(session string, only ...string) {
	a.deskTurn(session, true) // also with names: who presses Stop wants the mouse to rest
	if len(only) > 0 {
		for _, id := range a.opt.Agent.Interrupt(session, only...) {
			a.settle(session, id)
			a.record(session, wire.Event{Kind: wire.Done, At: time.Now().UnixMilli()})
		}
		return
	}
	a.mu.Lock()
	for id, q := range a.asks {
		if q.session == session {
			delete(a.asks, id)
			q.done <- false
		}
	}
	a.mu.Unlock()
	for _, id := range a.opt.Agent.Interrupt(session) { // they only waited for an update
		a.settle(session, id)
		a.record(session, wire.Event{Kind: wire.Done, At: time.Now().UnixMilli()})
	}
}

// realModel is the full name of a model. Short names can mean another model
// tomorrow, so the rights go by the full one. Empty means unknown.
func (a *App) realModel(ctx context.Context, x agent.Account, model string) string {
	look := func() (string, bool) {
		for _, y := range a.accounts() {
			if y.ID == x.ID {
				return rights.Real(&y, model), len(y.Models) > 0
			}
		}
		return "", true
	}
	name, known := look()
	if !known && model != "" { // just started
		a.readUsage(ctx, x)
		name, _ = look()
	}
	return name
}

// models are the full names of the models that an account has now.
func (a *App) models(account string) []string {
	out := []string{}
	for _, x := range a.accounts() {
		if x.ID == account {
			for _, m := range x.Models {
				out = append(out, rights.Real(&x, m.ID))
			}
		}
	}
	return out
}

// remember keeps which models an account had when it got its yes, once that is
// known. A model that comes later then asks first, unless a person chose that
// agents go on by themselves.
func (a *App) remember() {
	a.setup.Lock()
	defer a.setup.Unlock()
	if cfg := a.Config(); cfg.Chosen && a.mode() != wire.ModeAsk {
		return
	}
	now := rights.Clone(a.Config().Folders)
	for i := range now {
		a.know(&now[i], false)
	}
	if !rights.Same(now, a.Config().Folders) {
		a.keep(func(c *Config) { c.Folders = now })
		go a.tellFolders(context.Background())
	}
}

// know writes the models of the accounts with a yes in a folder.
func (a *App) know(f *wire.Folder, again bool, only ...string) {
	for id, r := range f.Who {
		if len(only) > 0 && !slices.Contains(only, id) || r.Use != "" && r.Use != wire.Yes || len(f.Known[id]) > 0 && !again {
			continue
		}
		if list := a.models(id); len(list) > 0 {
			if f.Known == nil {
				f.Known = map[string][]string{}
			}
			f.Known[id] = list
		}
	}
}

// may says why a session may not go on, if it may not. What asks first is fine
// once a person said yes in this session.
func may(list []wire.Folder, w work) error {
	if err := allowed(list, w.Folder, w.Account, w.Real, w.Place); err != nil {
		return err
	}
	if rights.Level(rights.Around(list, w.Folder), w.Account, w.Real) == wire.Asks && !slices.Contains(w.Uses, w.Account+" "+w.Real) {
		return errNotYet
	}
	return nil
}

var errNotYet = errors.New("this model asks first in this folder; send a message to be asked")

// letIn asks a person whether a session may work with its model, if the folder
// says so. That counts once for each model in each session.
func (a *App) letIn(ctx context.Context, session string, w work) error {
	err := may(a.Config().Folders, w)
	if err != errNotYet {
		return err
	}
	name := a.accountName(w.Account)
	if w.Real != "" {
		name += " with " + w.Real
	}
	if !a.ask(ctx, session, wire.Event{Tool: "Start", Text: name, Why: a.whyAsks(w, wire.Who),
		Detail: name + " wants to work in:\n\n" + w.Folder + "\n\nIt can then read this folder and all that is below it, and its provider sees what it reads. Yes counts for this session."}) {
		if ctx.Err() != nil {
			return errors.New("Workmate stopped before there was an answer")
		}
		return errors.New(name + " may not work in this folder in this session")
	}
	w.Uses = a.works.change(session, func(w2 *work) { w2.Uses = append(slices.Clone(w2.Uses), w.Account+" "+w.Real) }).Uses
	return may(a.Config().Folders, w)
}
