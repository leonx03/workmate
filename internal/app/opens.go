package app

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// A path on the network is only opened when that is allowed. What an agent names is
// first judged by its text, by the links on this disk and by what the system knows
// of its shares: see elsewhere. Only then something is asked of another computer.

var errUnopened = errors.New("this is on another computer, and was not opened")

// unopened says where a path leads if it is on another computer, and a session may
// not look there without a question. It may in what the user linked or let it
// read, and where commands go on by themselves unless a linked folder says no.
func (a *App) unopened(w work, path string) (to string, yes bool) {
	to, out := elsewhere(path)
	if !out {
		return "", false
	}
	list := a.rules(w)
	rules := rulerOf(list).around(to)
	if shuts(a.closed(), to) || slices.ContainsFunc(rules, func(f *wire.Folder) bool { return rights.Level(f, w.Account, w.Real) == wire.No }) {
		return to, true
	}
	if slices.ContainsFunc(append(slices.Clone(w.Reads), w.Places...), func(p string) bool { return within(p, to) }) {
		return to, false
	}
	if len(rules) == 0 {
		return to, !a.free(w) || w.waits
	}
	here, own := rights.Around(list, w.Folder), a.own(w.Account)
	return to, slices.ContainsFunc(rules, func(f *wire.Folder) bool {
		return f != here && !a.letInto(w, f) && hides(list, w.Folder, own, f, w.Account, w.Real)
	})
}

// realOf is realPath for what a session names. If that may not be opened, it gives
// what is known without that, and errUnopened.
func (a *App) realOf(w work, path string) (string, error) {
	if to, yes := a.unopened(w, path); yes {
		return to, errUnopened
	}
	return a.opened(w, path)
}

// opened is realPath, also for a path on another computer. If that computer says it
// is really a place that is closed or has rules, then it is that place.
func (a *App) opened(w work, path string) (string, error) {
	real, err := realPath(path)
	if _, out := elsewhere(path); err != nil || !out {
		return real, err
	}
	if name := saidName(real); name != "" && (shuts(a.closed(), name) || len(rulerOf(a.rules(w)).around(name)) > 0) {
		return name, nil
	}
	return real, nil
}

// really says where a path leads, for a question about it.
func (a *App) really(session, path string) string {
	if to, yes := a.unopened(a.judging(session), path); yes {
		return to
	}
	real, err := follows(path)
	if err != nil {
		return ""
	}
	return real
}

// after gives what is still to be looked at when a person said yes to a change of
// something that was not opened, or nothing. What is really in another place than
// the person saw needs a yes for that place: it gives those, each time that they are
// others than before. What was seen is in act.Led, so that the same action gives the same.
func (a *App) after(session string, act agent.Action) agent.Afterwards {
	w, shown := a.judging(session), act.Led
	if shown == nil {
		shown = map[string]string{}
	}
	if act.What != wire.Write || w.Place == wire.Sandbox {
		return nil
	}
	if len(shown) == 0 {
		for _, p := range act.Paths {
			if to, yes := a.unopened(w, p); yes {
				shown[p] = to
			}
		}
	}
	if len(shown) == 0 {
		return nil
	}
	return func() (really []string, ok bool) {
		w := a.judging(session)
		rules := rulerOf(a.rules(w))
		for _, p := range act.Paths {
			to := shown[p]
			real, err := a.opened(w, p)
			if err != nil && to != "" {
				return nil, false
			} else if err != nil {
				real = filepath.Clean(p)
			}
			if name := saidName(real); to != "" && name != "" {
				real = name
			}
			if shuts(a.closed(), real) || rules.never(real, w.Account, w.Real) || slices.ContainsFunc(rules.others(w, real), func(f *wire.Folder) bool { return a.inFolder(w, f, false) == wire.No }) {
				return nil, false
			}
			if to != "" && !samePlace(to, real) {
				shown[p], really = real, append(really, real)
			}
		}
		return really, true
	}
}

// sameName reports whether two paths are written the same.
func sameName(a, b string) bool { return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) }
