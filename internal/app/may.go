package app

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// question waits for a person before there is an agent that could ask.
type question struct {
	session string
	hash    string // of all that is shown
	done    chan agent.Said
}

// ask puts a question of Workmate about the next turn in a session, and waits
// for the answer. The end of a turn closes the questions before it, so a turn
// that is still busy, or just stopped, ends first.
//
// An update takes the question back, and after that it is still the same one.
func (a *App) ask(ctx context.Context, session string, ev wire.Event) agent.Said {
	a.update.leave(session)
	defer a.update.enter(ctx, session)
	for ctx.Err() == nil {
		if got, answered := a.askOnce(ctx, session, ev); answered {
			return got
		}
		a.update.enter(ctx, session)
		a.update.leave(session)
	}
	return agent.Said{}
}

// rests waits until no turn of a session is at work, and says no if ctx ended before that.
func (a *App) rests(ctx context.Context, session string) bool {
	for a.opt.Agent.Working(session) {
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return false
		}
	}
	return true
}

func (a *App) askOnce(ctx context.Context, session string, ev wire.Event) (got agent.Said, answered bool) {
	if !a.rests(ctx, session) {
		return got, false
	}
	ev.Kind, ev.ID, ev.At = wire.Ask, "workmate-"+store.NewID(), time.Now().UnixMilli()
	q := question{session, agent.Same("before a turn", ev.Tool, ev.Text, ev.Detail, ev.Why), make(chan agent.Said, 1)}
	a.mu.Lock()
	if a.update.held() {
		a.mu.Unlock()
		return got, false
	}
	k := keeps{&a.works}
	if got, there := k.Answer(session, q.hash, nil); there {
		a.mu.Unlock()
		return got, true
	}
	for _, x := range a.works.get(session).Kept {
		if x.First && x.Hash == q.hash && x.Got == nil {
			ev.ID = x.ID // the server knows it, and shows it once
			k.Drop(session, x.ID)
			break
		}
	}
	a.asks[ev.ID] = q
	a.record(session, ev)
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.asks, ev.ID)
		a.mu.Unlock()
	}()
	look := time.NewTicker(50 * time.Millisecond)
	defer look.Stop()
	for turned := false; ; {
		select {
		case got, answered = <-q.done:
			// What follows can need that the agent rests, and it can have begun a turn by itself.
			return got, answered && a.rests(ctx, session)
		case <-ctx.Done():
			if context.Cause(ctx) == errDropped { // nobody asks this any more
				a.record(session, wire.Event{Kind: wire.Answer, ID: ev.ID, By: "cancelled", At: time.Now().UnixMilli()})
			}
			return got, false
		case <-look.C:
		}
		if a.opt.Agent.Working(session) {
			turned = true
			continue // an answer still counts
		} else if !turned {
			continue
		}
		// The agent of before began a turn by itself. The end of that closed this question at the
		// server, so it is asked once more, unless there is an answer already.
		a.mu.Lock()
		delete(a.asks, ev.ID)
		a.mu.Unlock()
		select {
		case got, answered = <-q.done:
		default:
		}
		return got, answered
	}
}

// answered gives an answer to whoever asked: Workmate or the agent.
func (a *App) answered(session, id string, ok, here bool) bool {
	return a.answeredFor(session, id, ok, here, 0, "")
}

// answeredFor is answered with the time that the person chose.
func (a *App) answeredFor(session, id string, ok, here bool, minutes int, keep string) bool {
	return a.give(session, id, agent.Said{OK: ok, Minutes: minutes, Rest: ok && keep == wire.ThisSession, All: ok && keep == wire.ThisComputer}, here)
}

// leaveOut refuses a question because nobody answered it in time. If a person did
// that just before, their answer stands.
func (a *App) leaveOut(session, id string) {
	if a.give(session, id, agent.Said{Nobody: true}, false) {
		a.late(id)
	}
}

// missed are the questions that nobody answered in time.
type missed struct {
	mu  sync.Mutex
	ids map[string]bool
}

// late keeps that a question ended without an answer, for who still answers it in the
// window. After a start of the app the page knows it from the steps.
func (a *App) late(id string) {
	a.missed.mu.Lock()
	defer a.missed.mu.Unlock()
	if a.missed.ids == nil || len(a.missed.ids) > 200 {
		a.missed.ids = map[string]bool{}
	}
	a.missed.ids[id] = true
}

func (a *App) wasLate(id string) bool {
	a.missed.mu.Lock()
	defer a.missed.mu.Unlock()
	return a.missed.ids[id]
}

// asksOr puts a question of a tool in a session, and gives the answer. Use is that of the tool, if known. Without a yes,
// why is what the agent hears: no if a person refused it, else that nobody answered.
func (a *App) asksOr(session, use string, ev wire.Event, no string) (got agent.Said, why string) {
	if got, _ = a.opt.Agent.AnsweredOr(session, use, ev, no); got.OK {
		return got, ""
	} else if got.Nobody {
		return got, wire.NobodyText
	}
	return got, no
}

func (a *App) give(session, id string, got agent.Said, here bool) bool {
	lost := got.OK && a.outbox.broken()
	if lost {
		got.OK, got.Rest, got.All = false, false, false
	}
	a.mu.Lock()
	q, open := a.asks[id]
	open = open && q.session == session
	if open {
		delete(a.asks, id)
		if a.update.held() && (keeps{&a.works}).Keep(session, agent.Kept{ID: id, Hash: q.hash, First: true, Got: &got}) == nil {
			close(q.done) // who asked looks there once all goes on
		} else if (keeps{&a.works}).Clean(session) != nil && got.OK {
			close(q.done) // asked anew, or an earlier yes for the same could count too
		} else {
			q.done <- got
		}
	} else if !lost {
		open = a.answerKept(session, id, got, here, true) // with the lock, or it could be asked again just now
	}
	a.mu.Unlock()
	if open {
		return true
	}
	if lost {
		return a.opt.Agent.Lose(session, id)
	}
	if got.Nobody {
		return a.opt.Agent.LeaveOut(session, id) || a.answerKept(session, id, got, here, false)
	}
	return a.opt.Agent.AnswerWith(session, id, got, here) || a.answerKept(session, id, got, here, false)
}

// ---- Questions that outlive an update ----

// keeps has what sessions asked when they were stopped for an update, on disk.
type keeps struct{ w *works }

func (k keeps) Keep(session string, q agent.Kept) error {
	if q.Got != nil && q.Got.All {
		got := *q.Got
		got.All = false // see agent.Said
		q.Got = &got
	}
	return k.w.surely(session, func(w *work) {
		if q.Tool == toLeave && k.w.asked[session] != k.w.offs { // it is from before the switch went off; see unread
			q.Hash = ""
		}
		w.Kept = append(slices.DeleteFunc(slices.Clone(w.Kept), func(x agent.Kept) bool { return x.ID == q.ID }), q)
	})
}

func (k keeps) Drop(session, id string) error {
	return k.w.gone(session, func(w *work) {
		w.Kept = slices.DeleteFunc(slices.Clone(w.Kept), func(x agent.Kept) bool { return x.ID == id })
	})
}

func (k keeps) Clean(session string) error {
	if !k.w.stays() {
		return nil
	}
	return k.w.gone(session, func(*work) {})
}

// Answer takes an answer away before anybody uses it, so that it never counts twice.
// If that cannot be written down, there is no answer, and the person is asked anew.
func (k keeps) Answer(session, hash string, open []string) (got agent.Said, there bool) {
	is := func(x agent.Kept) bool { return x.Got != nil && x.Hash == hash && !slices.Contains(open, x.ID) }
	if !slices.ContainsFunc(k.w.get(session).Kept, is) {
		return got, false
	}
	err := k.w.gone(session, func(w *work) {
		if i := slices.IndexFunc(w.Kept, is); i >= 0 {
			got, there = *w.Kept[i].Got, true
			w.Kept = slices.Delete(slices.Clone(w.Kept), i, i+1)
		}
	})
	if err != nil {
		return agent.Said{}, false
	}
	return got, there
}

// keptAsk gives a question that was written down.
func (a *App) keptAsk(session, id string) (agent.Kept, bool) {
	list := a.works.get(session).Kept
	i := slices.IndexFunc(list, func(x agent.Kept) bool { return x.ID == id })
	if i < 0 {
		return agent.Kept{}, false
	}
	return list[i], true
}

// answerKept answers one of those: with first one from before a turn, else one of an
// agent. The same answer can come twice, if the app stopped before the server heard
// of the first. A no stays a no. What nobody answered in time stays that, and it takes
// the place of no answer of a person.
func (a *App) answerKept(session, id string, got agent.Said, here, first bool) (done bool) {
	got.All = false // that is only in memory, so what waits here is an ordinary yes
	may := func(x agent.Kept) bool {
		return x.ID == id && x.First == first && !(got.OK && x.Here && !here) && (x.Got == nil || !got.Nobody && !x.Got.Nobody && (x.Got.OK || !got.OK))
	}
	if x, _ := a.keptAsk(session, id); !may(x) {
		return false
	}
	err := a.works.surely(session, func(w *work) {
		if i := slices.IndexFunc(w.Kept, may); i >= 0 {
			w.Kept = slices.Clone(w.Kept)
			w.Kept[i].Got, done = &got, true
		}
	})
	return done && err == nil
}

// forgetAsked drops what is left of those: the turn that it was for is over.
func (a *App) forgetAsked(session string) error {
	if len(a.works.get(session).Kept) == 0 && !a.works.stays() {
		return nil
	}
	return a.works.gone(session, func(w *work) { w.Kept = nil })
}

// askedFirst names the questions before a turn that are still the same ones.
func (a *App) askedFirst() (list []string) {
	a.works.mu.Lock()
	defer a.works.mu.Unlock()
	for _, w := range a.works.all {
		for _, x := range w.Kept {
			if x.First {
				list = append(list, x.ID)
			}
		}
	}
	return list
}

// interrupt stops what a session does, also if that is waiting for an answer.
// With names, only the turns of those messages stop; a question before the turn
// of another one stays. A Stop can come late: if those are over, a task on the desktop
// began after it, and goes on. A yes for longer ends in any case, and with it a task that
// began on that alone.
func (a *App) interrupt(session string, only ...string) {
	a.interruptIf(session, a.has(session, only...), only...)
}

// has reports whether one of these messages is not over yet: it is on its way to the
// agent, or that has it. Without names that is whatever there is.
func (a *App) has(session string, only ...string) bool {
	a.works.mu.Lock()
	comes := slices.ContainsFunc(a.works.halts, func(h *halting) bool { return h.session == session && slices.Contains(only, h.message) })
	a.works.mu.Unlock()
	return len(only) == 0 || comes || a.opt.Agent.Knows(session, only...)
}

// interruptIf is interrupt for who looked before whether there was something to stop.
func (a *App) interruptIf(session string, has bool, only ...string) {
	if has {
		a.deskTurn(session, true) // also with names: who presses Stop wants the mouse to rest
		a.admins.stop(session)
	} else {
		a.forgetYes(session)
		if t := a.desks.of(session); t != nil && (t.yes > 0 || t.wide.Load()) && a.desks.detach(t, stoppedBy) {
			go a.finishTask(t, wire.DeskEnded, "")
		}
	}
	a.forgetAsked(session)
	if len(only) > 0 {
		for _, id := range a.opt.Agent.Interrupt(session, only...) {
			a.stopped(session, id)
		}
		return
	}
	a.mu.Lock()
	for id, q := range a.asks {
		if q.session == session {
			delete(a.asks, id)
			q.done <- agent.Said{}
		}
	}
	a.mu.Unlock()
	for _, id := range a.opt.Agent.Interrupt(session) { // they only waited for an update
		a.endsBeside(session, id, "")
	}
}

// realModel is the full name of a model. Short names can mean another model
// tomorrow, so the rights go by the full one. Empty means unknown.
func (a *App) realModel(ctx context.Context, x agent.Account, model string) string {
	y := a.withModels(ctx, x, model != "")
	return rights.Real(&y, model)
}

// usualModel is the full name of the model that an account takes if a message names
// none. Empty means unknown. It asks the account only where a folder has a setting for
// single models.
func (a *App) usualModel(ctx context.Context, x agent.Account) string {
	ask := slices.ContainsFunc(a.Config().Folders, func(f wire.Folder) bool { return rights.PerModel(&f, x.ID) })
	return a.withModels(ctx, x, ask).Usual
}

// withModels gives what is known of an account. With ask, and just after the start, it
// asks for its models first.
func (a *App) withModels(ctx context.Context, x agent.Account, ask bool) wire.Account {
	look := func() (wire.Account, bool) {
		for _, y := range a.accounts() {
			if y.ID == x.ID {
				return y, len(y.Models) > 0
			}
		}
		return wire.Account{}, true
	}
	y, known := look()
	if !known && ask {
		a.readUsage(ctx, x)
		y, _ = look()
	}
	return y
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
		if w.Apart {
			return errApart
		}
		return err
	}
	if err := keepsCopies(list, w); err != nil {
		return err
	}
	f := rights.Around(list, w.Folder)
	if rights.Unsure(f, w.Account, w.Real) {
		return errWhich
	}
	// Without a setting for single models a yes from before the name was known stays one.
	before := w.Model == "" && !rights.PerModel(f, w.Account) && slices.Contains(w.Uses, w.Account+" ")
	if rights.Level(f, w.Account, w.Real) == wire.Asks && !before && !slices.Contains(w.Uses, w.Account+" "+w.Real) {
		return errNotYet
	}
	return nil
}

// strict reports whether a session works in a folder that is kept for some models.
func strict(list []wire.Folder, w work) bool {
	f := rights.Around(list, w.Folder)
	return f != nil && rights.Strict(f, w.Account)
}

// binds lets no agent of a session stay in such a folder that is not held to one model.
func (a *App) binds(session string, list []wire.Folder, w work) {
	if strict(list, w) {
		a.opt.Agent.Bind(session, "This folder was just kept for some models, so the session needs a new agent.")
	}
}

// errAnew is for a message whose agent was started before its folder was kept for some
// models. It can use others beside the one that may.
var errAnew = errors.New("this folder was just kept for some models, so this needs a new agent; send it again")

// errWhich is for a model that is not known, where one of the account never may. A yes
// would be about a model that nobody can name.
var errWhich = errors.New("Workmate cannot tell which model would do this, and this account has one that may not work in this folder; choose a model and send it again")

var errNotYet = errors.New("this model asks first in this folder; send a message to be asked")

// letIn asks a person whether a session may work with its model, if the folder
// says so. That counts once for each model in each session.
func (a *App) letIn(ctx context.Context, session string, w work) error {
	err := may(a.rules(w), w)
	if err != errNotYet {
		return err
	}
	name := a.accountName(w.Account)
	if w.Real != "" {
		name += " with " + w.Real
	} else if rights.PerModel(rights.Around(a.rules(w), w.Folder), w.Account) {
		name += " with a model that Workmate does not know"
	}
	got := a.ask(ctx, session, wire.Event{Tool: "Start", Text: name, Why: a.whyAsks(w, wire.Who), Detail: a.startDetail(w, name)})
	if !got.OK {
		if ctx.Err() != nil {
			return ctx.Err()
		} else if got.Nobody {
			return errors.New("Nobody answered within 10 minutes whether " + name + " may work in this folder, so this did not begin. The user did not refuse it, and did not approve it")
		}
		return errors.New(name + " may not work in this folder in this session")
	}
	w.Uses = a.works.change(session, func(w2 *work) { w2.Uses = append(slices.Clone(w2.Uses), w.Account+" "+w.Real) }).Uses
	return may(a.rules(w), w)
}

// startDetail is what a person reads before they let a model in.
func (a *App) startDetail(w work, name string) string {
	if !w.Apart {
		return name + " wants to work in:\n\n" + w.Folder + "\n\nIt can then read this folder and all that is below it, and its provider sees what it reads. Yes counts for this session."
	}
	rest := "Commands ask first there, but one that you allow can reach everything."
	if a.free(w) {
		rest = "It goes on by itself there, so nobody looks first."
	}
	return name + " wants to work on this computer without a linked folder. It gets a folder of its own:\n\n" + w.Folder + "\n\nIt can also use the rest of the computer. " + rest + " Its provider sees what it reads. Yes counts for this session."
}
