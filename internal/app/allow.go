package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// kindsOf returns the kinds of what an agent wants to do, for a person to
// approve once. Nothing means that it is asked each time.
func (a *App) kindsOf(session string, act agent.Action) []string {
	w := a.works.get(session)
	list := a.Config().Folders
	here := rights.Around(list, w.Folder)
	if here == nil {
		return nil
	}
	switch act.What {
	case wire.Write:
		// Only the files of the session, and not where other rules count.
		for _, p := range act.Paths {
			if !a.inside(w, session, p) && !a.ownFile(session, w, p) {
				return nil
			}
			if w.Place != wire.Sandbox {
				real, err := realPath(p)
				if f := rights.Around(list, real); err != nil || f != nil && f != here {
					return nil
				}
			}
		}
		if len(act.Paths) > 0 {
			return []string{kinds.Write}
		}
	case wire.Run:
		at := kinds.Where{Power: act.Power, Dir: act.Dir}
		if w.Place == wire.Sandbox {
			if at.Dir == "" {
				at.Dir = w.Box
			}
		} else {
			at.Home, _ = os.UserHomeDir()
			at.Now = act.Now
			for _, d := range []string{w.Dir, w.Folder} {
				if at.Dir == "" {
					at.Dir = d
				}
			}
			at.Inside = a.nearby(list, w, session, at.Dir)
		}
		out := kinds.Of(act.Command, at)
		if rights.Of(here, w.Account).Net == wire.No && slices.ContainsFunc(out, func(k string) bool { return strings.HasPrefix(k, kinds.Site) }) {
			return nil
		}
		return out
	case wire.Net:
		if act.URL == "" {
			return []string{kinds.Search}
		}
		if s := kinds.SiteOf(act.URL); s != "" {
			return []string{s}
		}
	default:
		if strings.HasPrefix(act.What, "mcp__") {
			return []string{kinds.Tool + act.What}
		}
	}
	return nil
}

// nearby says which paths a command directly on the computer may name to have
// a kind: those of the session itself and the folder for temporary files, and
// nothing with sign-ins, keys or a folder that is closed to the model in it.
func (a *App) nearby(list []wire.Folder, w work, session, dir string) func(string) bool {
	shutHere := append(a.closed(), a.hidden(list, w.Folder, w.Account, w.Real)...)
	roots := []string{}
	for _, d := range []string{os.TempDir(), tmp} {
		if real, err := filepath.EvalSymlinks(d); err == nil && filepath.IsAbs(real) {
			roots = append(roots, real)
		}
	}
	own := w.Dir
	if own == "" {
		own = w.Folder
	}
	own, _ = filepath.EvalSymlinks(own)
	return func(path string) bool {
		real, err := realPath(path)
		if err != nil || shut(shutHere, real) || never(list, real, w.Account, w.Real) ||
			slices.ContainsFunc(shutHere, func(c string) bool { return under(real, c) }) {
			return false
		}
		return real == own || a.inside(w, session, path) || slices.ContainsFunc(roots, func(d string) bool { return within(d, real) })
	}
}

// auto reports whether a session works in auto mode: what would ask goes on,
// except what is hard to undo. What is never stays never.
func (a *App) auto(w work) bool {
	f := rights.Around(a.Config().Folders, w.Folder)
	return f != nil && slices.Contains(f.Always[w.Account], kinds.Auto)
}

// hard says why a command, directly on the computer, asks also in auto mode, or
// nothing if it does not. In the sandbox there is a wall, so there it does not
// matter.
func (a *App) hard(session string, w work, act agent.Action) string {
	c := act.Command
	switch own := w.Dir == "" || w.Dir == w.Folder; { // the user's own files, and not a copy
	case kinds.Hard(c, act.Power) != "":
		return "it looks risky: " + kinds.Hard(c, act.Power)
	case own && kinds.Loses(c):
		return "it looks as if it throws away work that is not committed"
	case kinds.Pushes(c, act.Power) && (own && a.mayPush(w) != wire.Yes || a.mayPush(w) == wire.No):
		return whyPush
	}
	if !a.spares(session, w, act) {
		return "it deletes or moves something, and that is not surely the session's own"
	}
	return ""
}

const (
	whyPush  = "it looks as if it pushes, and that is not on yes here"
	whyMerge = "it looks as if it merges at GitHub"
)

// why says in a few words which rule makes that something asks, for a person to
// read. Nothing means that no rule stands out: it asks because all of that does.
func (a *App) why(session string, act agent.Action) string {
	w := a.works.get(session)
	switch act.What {
	case wire.Run:
		switch {
		case w.Place == wire.Sandbox:
		case a.free(w):
			return a.sendsOut(w, act)
		case a.auto(w):
			if why := a.touchy(session, w, act); why != "" {
				return why
			}
			return a.hard(session, w, act)
		}
	case wire.Write:
		if slices.ContainsFunc(act.Paths, func(p string) bool { return !a.inside(w, session, p) && !a.ownFile(session, w, p) }) && !a.free(w) {
			return "this is outside the files of the session"
		}
	}
	return ""
}

// granted reports whether a person approved all of these kinds, for this
// session or for good, or with auto mode.
func (a *App) granted(w work, list []string) bool { return a.approved(w, list, a.auto(w)) }

func (a *App) approved(w work, list []string, auto bool) bool {
	f := rights.Around(a.Config().Folders, w.Folder)
	return f != nil && len(list) > 0 && !slices.ContainsFunc(list, func(k string) bool {
		return !(auto && kinds.ByAuto(k)) && !slices.Contains(f.Always[w.Account], k) && !slices.Contains(w.Allow, w.Account+" "+k)
	})
}

// free reports whether a person let everything of this session go on directly on
// the computer: all commands, in the folder with the rules, with yes for running
// commands and changing files. The sandbox has no such thing.
func (a *App) free(w work) bool {
	f := rights.Around(a.Config().Folders, w.Folder)
	return f != nil && w.Place != wire.Sandbox && freeIn(f, w.Account)
}

func freeIn(f *wire.Folder, account string) bool {
	r := rights.Of(f, account)
	return slices.Contains(f.Always[account], kinds.Any) && r.Run == wire.Yes && r.Write == wire.Yes
}

// freeRead reports whether the reading tools may go to a place outside the
// folder without a question, because of that. What is closed stays closed, and a
// linked folder there keeps its rules. With below it is about all that is in it.
func (a *App) freeRead(w work, real string, below bool) bool {
	list := a.Config().Folders
	if !a.free(w) || shut(a.closed(), real) || below && len(a.closedIn(real)) > 0 {
		return false
	}
	yes := func(f *wire.Folder) bool { return rights.Level(f, w.Account, w.Real) == wire.Yes }
	if f := rights.Around(list, real); f != nil && !yes(f) {
		return false
	}
	return !below || !slices.ContainsFunc(list, func(f wire.Folder) bool { return under(real, f.Path) && !yes(&f) })
}

// sendsOut says why a command, directly on the computer, asks also if all others
// do not, or nothing if it does not: it looks as if it pushes, or merges at
// GitHub, and the account has no yes for pushing. A command can hide that; there
// is no wall.
func (a *App) sendsOut(w work, act agent.Action) string {
	switch {
	case a.mayPush(w) == wire.Yes:
	case kinds.Pushes(act.Command, act.Power):
		return whyPush
	case kinds.Merges(act.Command, act.Power):
		return whyMerge + ", and pushing is not on yes here"
	}
	return ""
}

// touchy says why a command, directly on the computer, asks also in auto mode, or
// nothing if it does not: it looks as if it merges or uses a place with
// sign-ins. Some files of the session itself are in a closed place, but may be
// used; see ownPlace. What a command only says is no use.
func (a *App) touchy(session string, w work, act agent.Action) string {
	if kinds.Merges(act.Command, act.Power) {
		return whyMerge
	}
	home, _ := os.UserHomeDir()
	flat := func(s string) string {
		return strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(s, `\`, "/"), "//", "/"))
	}
	at := kinds.Where{Power: act.Power, Dir: act.Dir, Home: home}
	if at.Dir == "" {
		at.Dir = w.Folder
	}
	own := func(path string, run bool) bool { return a.ownPlace(session, w, act, path, run) }
	command := flat(kinds.Unsaid(kinds.Without(act.Command, at, own), at))
	for _, c := range a.closed() {
		rel, err := filepath.Rel(home, c)
		if strings.Contains(command, flat(c)) || err == nil && filepath.IsLocal(rel) && strings.Contains(command, flat(rel)) {
			return "it names a place that is closed: " + filepath.Base(c)
		}
	}
	return ""
}

var errNoKind = errors.New("this question is not open here any more, or it can only be approved once")

// allow keeps the kinds of an open question, for the session or for good. The
// second is only for a person at this computer.
func (a *App) allow(session, id, keep string) error {
	if keep == "" {
		return nil
	}
	list := a.opt.Agent.KindsOf(session, id)
	w := a.works.get(session)
	f := rights.Around(a.Config().Folders, w.Folder)
	if len(list) == 0 || f == nil {
		return errNoKind
	}
	switch keep {
	case wire.ThisSession:
		a.works.change(session, func(w2 *work) {
			for _, k := range list {
				if k = w.Account + " " + k; !slices.Contains(w2.Allow, k) {
					w2.Allow = append(slices.Clone(w2.Allow), k)
				}
			}
		})
		return nil
	case wire.Always:
		changes := []wire.Change{}
		for _, k := range list {
			changes = append(changes, wire.Change{Folder: f.Path, Account: w.Account, What: wire.Always, Allow: k, To: wire.Yes})
		}
		return a.Change(a.Config().Name, true, false, changes...)
	}
	return errors.New("unreadable request")
}
