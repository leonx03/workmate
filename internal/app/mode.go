package app

import (
	"errors"
	"slices"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// ---- How agents work on this computer ----
//
// It is one choice for all folders, accounts and models, in Config. Only a
// person in the window of this computer makes it. Package rights fills in what
// it means in each folder.

var modeNames = map[string]string{wire.ModeAuto: "Go on by themselves", wire.ModeAsk: "Ask first"}

// mode is how agents work here. What is not known counts as asking first.
func (a *App) mode() string { return known(a.Config().Mode) }

func known(mode string) string {
	if modeNames[mode] == "" {
		return wire.ModeAsk
	}
	return mode
}

func (a *App) setting() rights.Setting {
	cfg := a.Config()
	s := rights.Setting{Mode: known(cfg.Mode), Chosen: cfg.Chosen, Desk: cfg.Desk, Accounts: map[string]bool{}, Wide: a.wide}
	for _, x := range cfg.Accounts {
		s.Accounts[x.ID] = x.Kind == wire.Own
	}
	return s
}

// firstMode gives a computer from before there was a choice the one that fits what
// it had, and marks the rules of its folders, also of those that can be put back.
func (a *App) firstMode() {
	s := a.setting()
	mode, now := rights.Settle(a.cfg.Folders, s)
	s.Mode = mode
	gone := slices.Clone(a.cfg.Deleted)
	for i, x := range gone {
		if len(x.Rules) == 0 {
			continue
		}
		all := rights.Keep(append(slices.Clone(a.cfg.Folders), x.Rules...), s)
		gone[i].Rules = all[len(a.cfg.Folders):]
	}
	a.cfg.Mode, a.cfg.Folders, a.cfg.Deleted = mode, now, gone
}

// onlyBoxed was a third choice, from when there was a sandbox: only work in there.
const onlyBoxed = "sandbox"

// unbox takes the sandbox out of the setup of a computer that still knows it, and
// reports whether it did. Nobody gets more by that: where agents only worked in the
// sandbox they do nothing until a person opens the folder, and a computer that only
// had the sandbox asks first.
func (a *App) unbox() bool {
	now, was := rights.Unbox(a.cfg.Folders), a.cfg.Mode
	if was == onlyBoxed {
		a.cfg.Mode = wire.ModeAsk
		now = rights.Fill(now, a.setting())
	}
	news := was != a.cfg.Mode || !rights.Same(a.cfg.Folders, now)
	a.cfg.Folders, a.cfg.Deleted = now, slices.Clone(a.cfg.Deleted)
	for i, x := range a.cfg.Deleted {
		rules := rights.Unbox(x.Rules)
		news = news || !rights.Same(x.Rules, rules)
		a.cfg.Deleted[i].Rules = rules
	}
	return news
}

// SetMode chooses how agents work on this computer, as a person in its window.
// What was set in a folder stays.
func (a *App) SetMode(mode string) error {
	if modeNames[mode] == "" {
		return errors.New("this is not one of the choices")
	}
	a.setup.Lock()
	defer a.setup.Unlock()
	cfg := a.Config()
	s := a.setting()
	text := "how agents work on this computer: " + modeNames[s.Mode] + " → " + modeNames[mode]
	if s.Mode == mode {
		text = "how agents work on this computer: " + modeNames[mode] + ", confirmed"
	}
	s.Mode, s.Chosen = mode, true
	next := setup{Mode: mode, Chosen: true, Far: mode == wire.ModeAuto || mode == wire.ModeAsk && cfg.Far, Folders: rights.Fill(cfg.Folders, s)}
	if mode == wire.ModeAsk { // from here a model that comes later asks
		for i := range next.Folders {
			a.know(&next.Folders[i], false)
		}
	}
	return a.put(cfg.Name, "", next, []string{text})
}

// ---- Folders with a rule of their own, for a command from elsewhere ----

// inFolder says what a session may do in a linked folder that is not its own: a
// folder with a rule keeps that for who comes in from elsewhere. A person can
// say yes to one that asks, for the session.
func (a *App) inFolder(w work, f *wire.Folder, command bool) string {
	r := rights.Of(f, w.Account)
	to := rights.Least(rights.Level(f, w.Account, w.Real), rights.Least(r.Write, wire.Yes))
	if command {
		if to = rights.Least(to, r.Run); !rights.GoesOn(f, w.Account) {
			to = rights.Least(to, wire.Asks)
		}
	}
	if !f.Direct {
		to = rights.Least(to, wire.Asks)
	}
	if to == wire.Asks && a.letInto(w, f) {
		return wire.Yes
	}
	return to
}

// letInto reports whether a person let a session into a folder that asks.
func (a *App) letInto(w work, f *wire.Folder) bool {
	return slices.Contains(w.Allow, w.Account+" "+kinds.Folder+f.Path)
}

// named says what counts for a command, directly on the computer, because of the
// other linked folders that it names, and which of those ask. It only knows the
// paths that stand in the text, so this is no wall.
func (a *App) named(w work, act agent.Action) (to string, folders []*wire.Folder) {
	list := a.rules(w)
	here := rights.Around(list, w.Folder)
	to = wire.Yes
	if !slices.ContainsFunc(list, func(f wire.Folder) bool {
		return (here == nil || f.Path != here.Path) && a.inFolder(w, &f, true) != wire.Yes
	}) {
		return to, nil
	}
	for _, p := range kinds.Named(act.Command, startOf(w, act)) {
		real, err := realPath(p)
		if err != nil {
			real = p
		}
		f := rights.Around(list, real)
		if f == nil || f == here || slices.Contains(folders, f) {
			continue
		}
		switch a.inFolder(w, f, true) {
		case wire.No:
			return wire.No, []*wire.Folder{f}
		case wire.Asks:
			to, folders = wire.Asks, append(folders, f)
		}
	}
	return to, folders
}

func kindsIn(folders []*wire.Folder) (out []string) {
	for _, f := range folders {
		out = append(out, kinds.Folder+f.Path)
	}
	return out
}
