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

var modeNames = map[string]string{wire.ModeAuto: "Go on by themselves", wire.ModeAsk: "Ask first", wire.ModeSandbox: "Only in the sandbox"}

// mode is how agents work here. What is not known counts as asking first.
func (a *App) mode() string { return known(a.Config().Mode) }

func known(mode string) string {
	if modeNames[mode] == "" {
		return wire.ModeAsk
	}
	return mode
}

// opens reports whether Ask first gives direct work too. A setting that is not
// known counts as asking first, but does not get that.
func opens(mode string, direct bool) bool { return mode == wire.ModeAsk && direct }

// called is the name of a setting in the history.
func called(mode string, direct bool) string {
	if known(mode) == wire.ModeAsk && !opens(mode, direct) {
		return modeNames[wire.ModeAsk] + ", only in the sandbox"
	}
	return modeNames[known(mode)]
}

func (a *App) setting() rights.Setting { return a.settingOf(a.Config()) }

func (a *App) settingOf(cfg Config) rights.Setting {
	s := rights.Setting{Mode: known(cfg.Mode), Chosen: cfg.Chosen, Direct: opens(cfg.Mode, cfg.Direct), Desk: cfg.Desk, Accounts: map[string]bool{}, Wide: a.wide}
	for _, x := range cfg.Accounts {
		s.Accounts[x.ID] = x.Kind == wire.Own
	}
	return s
}

// firstMode gives a computer from before there was a choice the one that fits what
// it had, and marks the rules of its folders, also of those that can be put back.
// Only at the very first start does Ask first give direct work by itself: nobody
// had less there before.
func (a *App) firstMode() {
	a.cfg.Direct = a.cfg.Key == "" && len(a.cfg.Folders) == 0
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

// Opening is what Ask first with direct work gives: the folders that get direct
// work by it, and where commands go on without a question all the same, because a
// person gave an account auto mode there.
type Opening struct {
	Opens []string        `json:"opens"`
	Goes  []rights.Onward `json:"goes"`
}

func (o Opening) same(x Opening) bool {
	return slices.Equal(o.Opens, x.Opens) && slices.EqualFunc(o.Goes, x.Goes, func(p, q rights.Onward) bool {
		return p.Folder == q.Folder && slices.Equal(p.Accounts, q.Accounts)
	})
}

// opening works that out from the rules of now, as SetMode will.
func (a *App) opening() Opening {
	cfg, s := a.Config(), a.setting()
	s.Mode, s.Chosen, s.Direct = wire.ModeAsk, true, true
	now, ids, opens := rights.Fill(cfg.Folders, s), []string{}, []string{}
	for i, f := range now {
		if f.Direct && !cfg.Folders[i].Direct {
			opens = append(opens, f.Path)
		}
	}
	for _, x := range cfg.Accounts {
		ids = append(ids, x.ID)
	}
	return Opening{opens, rights.Goes(now, ids)}
}

// SetMode chooses how agents work on this computer, as a person in its window.
// What was set in a folder stays. With shown, Ask first gives direct work too: it is
// what the person saw that this opens, and it only counts as long as that is so.
// Without it nothing opens, and what is open stays, so a page from before opens
// nothing.
func (a *App) SetMode(mode string, shown *Opening) error {
	if modeNames[mode] == "" {
		return errors.New("this is not one of the choices")
	}
	a.setup.Lock()
	defer a.setup.Unlock()
	cfg := a.Config()
	s := a.setting()
	if mode == wire.ModeAsk && shown != nil && !s.Direct && !shown.same(a.opening()) {
		return errors.New("what this opens changed since you looked; look again")
	}
	direct := opens(mode, shown != nil || s.Direct)
	was, is := called(cfg.Mode, cfg.Direct), called(mode, direct)
	text := "how agents work on this computer: " + was + " → " + is
	if was == is {
		text = "how agents work on this computer: " + is + ", confirmed"
	}
	s.Mode, s.Chosen, s.Direct = mode, true, direct
	next := setup{Mode: mode, Chosen: true, Direct: direct, Far: mode == wire.ModeAuto || mode == wire.ModeAsk && cfg.Far, Apart: cfg.Apart, Folders: rights.Fill(cfg.Folders, s)}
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
	to := rights.Least(rights.Reach(f, w.Account, w.Real), rights.Least(r.Write, wire.Yes))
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
// other linked folders that it names, and which of those ask. A place in a copy counts
// by who may work at that place in the folder that was copied. It only knows the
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
	rules := rulerOf(list)
	for _, p := range kinds.Named(act.Command, startOf(w, act)) {
		real, err := a.realOf(w, p)
		if err != nil && err != errUnopened {
			real = p
		}
		for _, f := range rules.others(w, real) {
			if slices.Contains(folders, f) {
				continue
			}
			switch a.inFolder(w, f, true) {
			case wire.No:
				return wire.No, []*wire.Folder{f}
			case wire.Asks:
				to, folders = wire.Asks, append(folders, f)
			}
		}
		in, more := a.inTwins(w, rules, real)
		if in == wire.No {
			return in, more
		}
		for _, f := range more {
			if to = wire.Asks; !slices.Contains(folders, f) {
				folders = append(folders, f)
			}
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
