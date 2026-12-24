package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/git"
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
		if a.free(w) {
			folders := []*wire.Folder{}
			for _, p := range act.Paths {
				real, err := realPath(p)
				if f := rights.Around(list, real); err != nil {
					return nil
				} else if f != nil && f != here && a.inFolder(w, f, false) == wire.Asks {
					folders = append(folders, f)
				}
			}
			if len(folders) > 0 {
				return kindsIn(folders)
			}
		}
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
		if w.Place == wire.Sandbox || a.free(w) {
			if why, later := a.holds(session, w, act); why != "" {
				return later
			}
		}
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

// auto reports whether what would ask goes on by itself for a session: putting
// files back, remembering, and issues and comments at GitHub. A right that is on
// ask keeps asking, and what is never stays never.
func (a *App) auto(w work) bool {
	f := rights.Around(a.Config().Folders, w.Folder)
	return f != nil && rights.GoesOn(f, w.Account)
}

const (
	whyPush  = "it looks as if it pushes, and that is not on yes here"
	whyMerge = "it looks as if it merges at GitHub"
	whyRule  = "this folder has a rule of its own that asks: "
	whyNever = "it looks as if it pushes or merges, and that is never allowed there"
)

// why says in a few words which rule makes that something asks, for a person to
// read. Nothing means that no rule stands out: it asks because all of that does.
func (a *App) why(session string, act agent.Action) string {
	w := a.works.get(session)
	switch act.What {
	case wire.Run:
		if w.Place != wire.Sandbox {
			if why := a.refused(w, act); why != "" {
				return why
			}
		}
		if w.Place == wire.Sandbox || a.free(w) {
			why, _ := a.holds(session, w, act)
			return why
		}
	case wire.Write:
		if folders := about(a.kindsOf(session, act), kinds.Folder); len(folders) > 0 {
			return whyRule + strings.Join(folders, ", ")
		}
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
	folders := a.Config().Folders
	f := rights.Around(folders, w.Folder)
	return f != nil && len(list) > 0 && !slices.ContainsFunc(list, func(k string) bool {
		if repo, ok := strings.CutPrefix(k, kinds.Land); ok { // capitals mean nothing in the name of a repository
			return !rights.Lands(folders, repo) && !slices.ContainsFunc(w.Allow, func(have string) bool { return strings.EqualFold(have, w.Account+" "+k) })
		}
		return !(auto && kinds.ByAuto(k)) && !slices.Contains(f.Always[w.Account], k) && !slices.Contains(w.Allow, w.Account+" "+k)
	})
}

// free reports whether commands of this session go on directly on the computer.
// The sandbox has no such thing.
func (a *App) free(w work) bool { return w.Place != wire.Sandbox && a.hasAll(w) }

// hasAll reports whether commands directly on the computer go on for the account
// of a session in its folder. Then nothing asks but what holds says. It is also
// so for a session in the sandbox.
func (a *App) hasAll(w work) bool {
	f := rights.Around(a.Config().Folders, w.Folder)
	return f != nil && f.Direct && freeIn(f, w.Account)
}

// everything reports whether a person once let all commands of the account go on,
// so also those that delete.
func (a *App) everything(w work) bool {
	f := rights.Around(a.Config().Folders, w.Folder)
	return f != nil && slices.Contains(f.Always[w.Account], kinds.Any)
}

// hasRights reports whether direct work is on in the folder of a session, and its
// account has a yes for each right.
func (a *App) hasRights(w work) bool {
	f := rights.Around(a.Config().Folders, w.Folder)
	if f == nil || !f.Direct {
		return false
	}
	r := rights.Of(f, w.Account)
	return r.Write == wire.Yes && r.Run == wire.Yes && r.Net == wire.Yes && r.Push == wire.Yes
}

const (
	whyRelease = "it looks like a release to production: "
	whyLand    = "it merges or pushes to the main branch, and that can go live by itself"
)

// toOthers says why a command asks that would go on by itself, or
// nothing if it does not: it looks like a release, or it merges or pushes to the
// main branch of a project where nobody said that this may always go on. For the
// last it gives the kinds that a person can approve. In the sandbox there is no
// sign-in to merge or push with. This reads the text of a command, so one can
// hide it.
func (a *App) toOthers(w work, act agent.Action, boxed bool) (why string, land []string) {
	at := startOf(w, act)
	if what := kinds.Release(act.Command, at); what != "" {
		return whyRelease + what, nil
	}
	if boxed {
		return "", nil
	}
	if a.pushThere(w, act) != wire.Yes {
		return whyPush, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), longSeen)
	defer cancel()
	unknown := false
	for _, g := range kinds.Landings(act.Command, at) {
		repos, lands, tag := landing(ctx, g, at.Dir)
		if tag != "" {
			return whyRelease + "the tag " + tag, nil
		}
		if !lands {
			continue
		}
		unknown = unknown || len(repos) == 0
		for _, r := range repos {
			if k := kinds.Land + r; !a.granted(w, []string{k}) && !slices.Contains(land, k) {
				land = append(land, k)
			}
		}
	}
	switch {
	case unknown: // a yes for good would be for nothing that can be named
		return whyLand, nil
	case len(land) > 0:
		return whyLand, land
	}
	return "", nil
}

// startOf says where a command begins.
func startOf(w work, act agent.Action) kinds.Where {
	at := kinds.Where{Power: act.Power, Dir: act.Now}
	at.Home, _ = os.UserHomeDir()
	for _, d := range []string{act.Dir, w.Dir, w.Folder} {
		if at.Dir == "" {
			at.Dir = d
		}
	}
	return at
}

// pushThere gives the right to push in the linked folders where a command
// pushes or merges, if those are others than the one of the session.
func (a *App) pushThere(w work, act agent.Action) string {
	list, level := a.Config().Folders, wire.Yes
	for _, g := range kinds.Landings(act.Command, startOf(w, act)) {
		real, err := realPath(g.Dir)
		if err != nil {
			real = g.Dir
		}
		f := rights.Around(list, real)
		if f == nil || f == rights.Around(list, w.Folder) {
			continue
		}
		if level = rights.Least(level, rights.Least(rights.Of(f, w.Account).Push, rights.Level(f, w.Account, w.Real))); f.Local {
			level = wire.No
		}
	}
	return level
}

// landing looks in the repository whether something reaches the main branch, or
// is a tag, and to which projects it goes. A merge of a pull
// request counts whatever branch it goes to.
func landing(ctx context.Context, g kinds.Landing, usual string) (repos []string, lands bool, tag string) {
	st, err := os.Stat(g.Dir)
	there := err == nil && st.IsDir() // else the command makes it, or it cannot be known
	if g.Merge {
		if g.Repo != "" && !g.Vague {
			return []string{g.Repo}, true, ""
		} else if there && !g.Vague {
			repos, _ = git.GitHub(ctx, g.Dir) // gh chooses one of these
		}
		return repos, true, ""
	}
	dir := g.Dir
	if !there {
		dir = usual
	}
	main := git.Main(ctx, dir)
	remote, now := git.PushesTo(ctx, dir)
	if !there {
		now = ""
	} else if g.Named && slices.Contains(g.To, kinds.Now) { // git is not set to another branch for that
		now = git.Branch(ctx, dir)
	}
	for _, s := range g.On {
		if s.Made || slices.Contains(main, s.Name) || git.HasBranch(ctx, dir, s.Name) {
			now = s.Name
		}
	}
	lands = g.All || g.Vague
	for _, to := range g.To {
		if to == kinds.Now {
			to = now
			lands = lands || now == "" || strings.Contains(now, "$")
		} else if there && git.HasTag(ctx, dir, to) && !git.HasBranch(ctx, dir, to) {
			return nil, false, to
		}
		lands = lands || slices.Contains(main, to)
	}
	if g.Remote != "" {
		remote = g.Remote
	}
	if lands && there && !strings.Contains(remote, "$") {
		repos = git.Projects(ctx, dir, remote)
	}
	return repos, lands, ""
}

func freeIn(f *wire.Folder, account string) bool {
	r := rights.Of(f, account)
	return rights.GoesOn(f, account) && r.Run == wire.Yes && r.Write == wire.Yes
}

// freeRead reports whether the reading tools may go to a place outside the
// folder without a question, because of that. What is closed stays closed, and a
// linked folder there keeps its rules. With below it is about all that is in it.
func (a *App) freeRead(w work, real string, below bool) bool {
	list := a.Config().Folders
	if !a.free(w) || shut(a.closed(), real) || below && len(a.closedIn(real)) > 0 {
		return false
	}
	yes := func(f *wire.Folder) bool {
		level := rights.Level(f, w.Account, w.Real)
		return level == wire.Yes || level == wire.Asks && a.letInto(w, f)
	}
	if f := rights.Around(list, real); f != nil && !yes(f) {
		return false
	}
	return !below || !slices.ContainsFunc(list, func(f wire.Folder) bool { return under(real, f.Path) && !yes(&f) })
}

// refused says why a command directly on the computer may never go on, or nothing
// if it may: it pushes or merges where that is never allowed, or it names a
// linked folder where this account may not work.
func (a *App) refused(w work, act agent.Action) string {
	if a.mayPush(w) == wire.No && len(kinds.Landings(act.Command, startOf(w, act))) > 0 || a.pushThere(w, act) == wire.No {
		return whyNever
	}
	if to, folders := a.named(w, act); to == wire.No {
		return "this account may not do that in " + pathsOf(folders)
	}
	return ""
}

// holds says why a command asks although those of the session go on by
// themselves, or nothing if it does not ask. With later a person can approve it
// for longer than once. In the sandbox only a release asks, and only where
// agents go on by themselves. A command can hide all of this; there is no wall.
func (a *App) holds(session string, w work, act agent.Action) (why string, later []string) {
	boxed := w.Place == wire.Sandbox
	if a.hasAll(w) || boxed && (a.mode() != wire.ModeAsk || a.everything(w) && a.hasRights(w)) {
		if why, later = a.toOthers(w, act, boxed); why != "" && later == nil {
			return why, nil
		}
	}
	if boxed {
		return why, later
	}
	if a.mayPush(w) != wire.Yes {
		if kinds.Pushes(act.Command, act.Power) {
			return whyPush, nil
		} else if kinds.Merges(act.Command, act.Power) {
			return whyMerge + ", and pushing is not on yes here", nil
		}
	}
	if x := a.touchy(session, w, act); x != "" {
		return x, nil
	}
	if x := a.deletes(session, w, act); x != "" {
		return x, nil
	}
	if to, folders := a.named(w, act); to != wire.Yes {
		if later = append(later, kindsIn(folders)...); why == "" {
			why = whyRule + pathsOf(folders)
		}
	}
	return why, later
}

// deletes says why a command asks because of what it deletes, or nothing if it
// does not.
func (a *App) deletes(session string, w work, act agent.Action) string {
	switch {
	case a.everything(w):
	case w.shared() && kinds.Loses(act.Command): // the user's own files, and not a copy
		return "it looks as if it throws away work that is not committed"
	case !a.spares(session, w, act):
		return "it deletes or moves something, and that is not surely the session's own"
	}
	return ""
}

// touchy says why a command asks because it names a place with sign-ins, or
// nothing if it does not. That ends when a person confirms how agents work here.
// Some files of the session itself are in a closed place, but may be used; see
// ownPlace. What a command only says is no use.
func (a *App) touchy(session string, w work, act agent.Action) string {
	if a.Config().Chosen || a.everything(w) {
		return ""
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

// about gives what kinds of one sort are about.
func about(list []string, sort string) (out []string) {
	for _, k := range list {
		if x, ok := strings.CutPrefix(k, sort); ok {
			out = append(out, x)
		}
	}
	return out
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
			c := wire.Change{Folder: f.Path, Account: w.Account, What: wire.Always, Allow: k, To: wire.Yes}
			if strings.HasPrefix(k, kinds.Land) { // about the project, for everyone
				c.Account = ""
			}
			changes = append(changes, c)
		}
		return a.Change(a.Config().Name, true, false, changes...)
	}
	return errors.New("unreadable request")
}
