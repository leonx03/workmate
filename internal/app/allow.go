package app

import (
	"cmp"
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
	w := a.judging(session)
	act = a.unwritten(session, w, act)
	list := a.rules(w)
	here := rights.Around(list, w.Folder)
	if here == nil {
		return nil
	}
	switch act.What {
	case wire.Write:
		rules := rulerOf(list)
		if a.free(w) {
			folders := []*wire.Folder{}
			for _, p := range act.Paths {
				real, err := a.realOf(w, p)
				if err != nil && err != errUnopened {
					return nil
				}
				for _, f := range rules.others(w, real) {
					if a.inFolder(w, f, false) == wire.Asks && !slices.Contains(folders, f) {
						folders = append(folders, f)
					}
				}
				_, more := a.inTwins(w, rules, real)
				for _, f := range more {
					if !slices.Contains(folders, f) {
						folders = append(folders, f)
					}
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
				real, err := a.realOf(w, p)
				if err != nil || len(rules.others(w, real)) > 0 {
					return nil
				}
				if in, _ := a.inTwins(w, rules, real); in != wire.Yes {
					return nil
				}
			}
		}
		if len(act.Paths) > 0 {
			return []string{kinds.Write}
		}
	case wire.Run:
		if w.Place == wire.Sandbox || a.free(w) || kinds.Serves(act.Command, act.Power) {
			if why, later := a.holds(session, w, act); why != "" {
				return later
			}
		}
		if w.Place != wire.Sandbox && a.namesData(w, act) {
			return nil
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
		if act.Host != "" {
			return []string{kinds.Reach + act.Host}
		}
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

// writtenBy is kinds.Written. A test puts another one in its place.
var writtenBy = kinds.Written

// unwritten gives a command as the rules read it: without the texts that it only
// writes to files. That is only so where commands directly on the computer go on
// by themselves, if it is sure that the command does nothing else, and if the
// tool for files might write to each of those places without a question. Every
// other command is judged with all its text.
func (a *App) unwritten(session string, w work, act agent.Action) agent.Action {
	if act.What != wire.Run || !a.free(w) {
		return act
	}
	// Only a folder that is surely the one where it begins.
	rest, files, ok := writtenBy(act.Command, kinds.Where{Power: act.Power, Dir: act.Now, Look: a.looks(w)})
	if ok && a.decide(session, agent.Action{What: wire.Write, Paths: files}) == wire.Yes {
		act.Command = rest
	}
	return act
}

// nearby says which paths a command directly on the computer may name to have
// a kind: those of the session itself and the folder for temporary files, and
// nothing with sign-ins, keys or a folder that is closed to the model in it.
func (a *App) nearby(list []wire.Folder, w work, session, dir string) func(string) bool {
	closed := a.closedFrom(w.Folder)
	shutHere := append(slices.Clone(closed), a.hidden(list, w.Folder, w.Account, w.Real)...)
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
	rules := rulerOf(list)
	return func(path string) bool {
		real, err := a.realOf(w, path)
		if err != nil {
			return false
		}
		at := allNames(real)
		if in, _ := a.inTwins(w, rules, real); in != wire.Yes || slices.ContainsFunc(a.twins(w, rules, real), func(t twin) bool { return shuts(closed, t.at) }) {
			return false
		}
		if shuts(shutHere, real) || rules.never(real, w.Account, w.Real) ||
			slices.ContainsFunc(shutHere, func(c string) bool {
				return slices.ContainsFunc(at, func(name string) bool { return under(name, c) })
			}) {
			return false
		}
		if real == own || a.inside(w, session, path) {
			return !a.asksBelow(w, rules, real)
		}
		return slices.ContainsFunc(roots, func(d string) bool { return within(d, real) })
	}
}

// asksBelow reports whether a place is in a linked folder below that of the session
// where commands ask or are never, because of a rule that is not the one of the session's own folder.
// What a person approved here does not count there. A folder that only follows this one
// asks nothing of its own.
func (a *App) asksBelow(w work, rules ruler, real string) bool {
	here := rights.Around(rules.list, w.Folder)
	return slices.ContainsFunc(rules.others(w, real), func(f *wire.Folder) bool {
		ruled := func(account, what string) bool {
			up := rights.RuleOf(rules.list, f, account, what)
			return up != nil && up != rights.RuleOf(rules.list, here, account, what)
		}
		r := rights.Of(f, w.Account)
		return !a.letInto(w, f) && (rights.Least(r.Run, wire.Yes) != wire.Yes && ruled(w.Account, wire.Run) || rights.Least(r.Write, wire.Yes) != wire.Yes && ruled(w.Account, wire.Write) || !f.Direct && ruled("", wire.Place))
	})
}

// auto reports whether what would ask goes on by itself for a session: putting
// files back, remembering, and issues and comments at GitHub. A right that is on
// ask keeps asking, and what is never stays never.
func (a *App) auto(w work) bool {
	f := rights.Around(a.rules(w), w.Folder)
	return f != nil && rights.GoesOn(f, w.Account)
}

// The reasons why something asks, or why a command is refused. Each is a plain
// sentence for a person, without the point at its end.
const (
	whyFirst   = "This computer is set to ask first"
	whyBoxed   = "On this computer agents only work in the sandbox"
	whyNotYet  = "Nobody confirmed yet how agents work on this computer"
	whyLeave   = "This session wants to leave the sandbox"
	whyPush    = "This looks like a push, and pushing is not on yes here"
	whyMerge   = "This looks like a merge at GitHub, and pushing is not on yes here"
	whyNever   = "This looks like a push or a merge, and that is never allowed there"
	whyHub     = "This changes something at GitHub, and pushing is not on yes here"
	whyHubNo   = "This changes something at GitHub, and pushing is never allowed there"
	whyOneAway = "A repository of this session was unlinked from GitHub, so no command here reaches GitHub. For the other ones the push tool works, and a new session can do all"
	whyRelease = "This is a release to production"
	whyLand    = "This can go live by itself"
	whyTool    = "This is a tool of a connected service, which can do something for others to see"
	whyUnclear = "Workmate cannot tell what this reaches"
	whyRights  = "Rights only change after a person approves it"
	whyNotes   = "What later sessions are told only changes after a person approves it"
	whyPrivate = "This session is on a local model, and an outside model would hear of it"
	whyDesk    = "Each task on the desktop asks, also where agents go on by themselves"
	whyData    = "This names the folder where Workmate keeps the conversations and notes of this computer"
	whyServer  = "This gives a command to the Workmate server, which only a person does"
)

// whyRule names the folders with a rule that makes something ask.
func whyRule(folders ...string) string {
	if len(folders) == 1 {
		return "The folder " + folders[0] + " has a rule of its own"
	}
	return "The folders " + strings.Join(folders, ", ") + " have rules of their own"
}

// whyAsks says why something is on ask for a session: a rule of its folder or of
// one around it, or else how agents work on this computer.
func (a *App) whyAsks(w work, what string) string {
	list := a.rules(w)
	f := rights.Around(list, w.Folder)
	if f != nil && !(what == wire.Place && a.mode() == wire.ModeSandbox) { // no folder has a say in that then
		account := w.Account
		if what == wire.Place {
			account = ""
		} else if what == wire.Who && f.Models[w.Account][w.Real] != "" {
			return whyRule(f.Path)
		}
		if up := rights.RuleOf(list, f, account, what); up != nil {
			return whyRule(up.Path)
		}
	}
	return a.whyMode()
}

// whyMode says it for where nobody set a rule.
func (a *App) whyMode() string {
	switch a.mode() {
	case wire.ModeAsk:
		return whyFirst
	case wire.ModeSandbox:
		return whyBoxed
	}
	return whyNotYet
}

// whyInto says why linked folders ask a session that comes in from elsewhere.
func (a *App) whyInto(w work, folders ...*wire.Folder) string {
	list, ruled := a.rules(w), []string{}
	for _, f := range folders {
		if f.Models[w.Account][w.Real] != "" || rights.RuleOf(list, f, "", wire.Place) != nil ||
			slices.ContainsFunc([]string{wire.Who, wire.Write, wire.Run, wire.Net, wire.Push, wire.Auto}, func(what string) bool { return rights.RuleOf(list, f, w.Account, what) != nil }) {
			ruled = append(ruled, f.Path)
		}
	}
	if len(ruled) == 0 {
		return a.whyMode()
	}
	return whyRule(ruled...)
}

// whyWaits says why a session does not go on by itself: one of its rights asks, or
// all of them do. With out it is about directly on the computer.
func (a *App) whyWaits(w work, out bool) string {
	f := rights.Around(a.rules(w), w.Folder)
	if f != nil {
		r := rights.Of(f, w.Account)
		for _, x := range [][2]string{{wire.Write, r.Write}, {wire.Run, r.Run}, {wire.Net, r.Net}, {wire.Push, r.Push}} {
			if x[1] == wire.Asks {
				return a.whyAsks(w, x[0])
			}
		}
		if out && !f.Direct {
			return a.whyAsks(w, wire.Place)
		}
	}
	return a.whyAsks(w, wire.Auto)
}

// why says why something that an agent wants asks, or why a command is refused.
// Nothing means that it goes on, or that there is no more to say of a refusal.
func (a *App) why(session string, act agent.Action) string {
	w := a.judging(session)
	f := rights.Around(a.rules(w), w.Folder)
	if f == nil {
		return ""
	}
	act = a.unwritten(session, w, act)
	rule := rights.Of(f, w.Account)
	boxed := w.Place == wire.Sandbox
	switch act.What {
	case wire.Run:
		if !boxed {
			// Only one of its repositories is unlinked, and a command does not say for
			// sure which one it is about.
			if list := a.rules(w); stays(list, w) && !rights.Local(list, w.Folder) && kinds.GitHub(act.Command) {
				return whyOneAway
			}
			if why := a.refused(w, act); why != "" {
				return why
			}
		}
		level := rights.Least(rule.Run, rule.Write)
		if level == wire.No {
			return ""
		}
		if boxed || a.free(w) || kinds.Serves(act.Command, act.Power) || a.namesData(w, act) {
			if why, _ := a.holds(session, w, act); why != "" || !boxed || level == wire.Yes {
				return why
			}
		}
		return a.whyWaits(w, !boxed)
	case wire.Write:
		into := []*wire.Folder{}
		for _, p := range about(a.kindsOf(session, act), kinds.Folder) {
			into = append(into, rights.Find(a.rules(w), p))
		}
		if rules := rulerOf(a.rules(w)); !boxed && len(into) == 0 {
			for _, p := range act.Paths {
				if real, err := a.realOf(w, p); err == nil {
					_, more := a.inTwins(w, rules, real)
					into = append(into, more...)
				}
			}
		}
		if len(into) > 0 && !slices.Contains(into, nil) {
			return a.whyInto(w, into...)
		}
		switch {
		case len(act.Paths) == 0:
			return whyUnclear
		case rule.Write == wire.Asks:
			return a.whyAsks(w, wire.Write)
		case !a.free(w) && slices.ContainsFunc(act.Paths, func(p string) bool { return !a.inside(w, session, p) && !a.ownFile(session, w, p) }):
			return "This is outside the files of the session"
		}
		return ""
	case wire.Net, "network": // the second is a command of Codex
		if act.What == "network" || rule.Net == wire.Asks {
			return a.whyWaits(w, false)
		}
		return ""
	}
	if strings.HasPrefix(act.What, "mcp__") {
		return whyTool
	}
	return whyUnclear
}

// granted reports whether a person approved all of these kinds, for this
// session or for good, or with auto mode.
func (a *App) granted(w work, list []string) bool { return a.approved(w, list, a.auto(w)) }

func (a *App) approved(w work, list []string, auto bool) bool {
	folders := a.rules(w)
	f := rights.Around(folders, w.Folder)
	return (f != nil || w.guest()) && len(list) > 0 && !slices.ContainsFunc(list, func(k string) bool {
		if repo, ok := strings.CutPrefix(k, kinds.Land); ok { // capitals mean nothing in the name of a repository
			return !rights.Lands(folders, repo) && !slices.ContainsFunc(w.Allow, func(have string) bool { return strings.EqualFold(have, w.Account+" "+k) })
		}
		return f == nil || !(auto && kinds.ByAuto(k)) && !slices.Contains(f.Always[w.Account], k) && !slices.Contains(w.Allow, w.Account+" "+k)
	})
}

// free reports whether commands of this session go on directly on the computer.
// The sandbox has no such thing.
func (a *App) free(w work) bool { return w.Place != wire.Sandbox && a.hasAll(w) }

// hasAll reports whether commands directly on the computer go on for the account
// of a session in its folder. Then nothing asks but what holds says. It is also
// so for a session in the sandbox.
func (a *App) hasAll(w work) bool {
	f := rights.Around(a.rules(w), w.Folder)
	return w.guest() || f != nil && f.Direct && rights.Free(f, w.Account)
}

// everything reports whether a person once let all commands of the account go on,
// so also those that delete.
func (a *App) everything(w work) bool {
	f := rights.Around(a.rules(w), w.Folder)
	return f != nil && slices.Contains(f.Always[w.Account], kinds.Any)
}

// hasRights reports whether direct work is on in the folder of a session, and its
// account has a yes for each right.
func (a *App) hasRights(w work) bool {
	f := rights.Around(a.rules(w), w.Folder)
	if f == nil || !f.Direct {
		return false
	}
	r := rights.Of(f, w.Account)
	return r.Write == wire.Yes && r.Run == wire.Yes && r.Net == wire.Yes && r.Push == wire.Yes
}

// toOthers says why a command asks that would go on by itself, or
// nothing if it does not: it looks like a release, or it merges or pushes to the
// main branch of a project where nobody said that this may always go on. For the
// last it gives the kinds that a person can approve. In the sandbox there is no
// sign-in to merge or push with. This reads the text of a command, so one can
// hide it.
func (a *App) toOthers(w work, act agent.Action, boxed bool) (why string, land []string) {
	at := startOf(w, act)
	at.Look = a.looks(w)
	if what := kinds.Release(act.Command, at); what != "" {
		return whyRelease + ": " + what, nil
	}
	if boxed {
		return "", nil
	}
	if a.pushThere(w, act) != wire.Yes {
		if says, only := a.mergeRules(w, act); only {
			return a.whyMergeAsks(w, says), nil
		}
		return whyPush, nil
	}
	if a.changesThere(w, act) != wire.Yes {
		return whyHub, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), longSeen)
	defer cancel()
	unknown := false
	for _, g := range kinds.Landings(act.Command, at) {
		repos, lands, tag := landing(ctx, g, at.Look)
		if tag != "" {
			return whyRelease + ": " + tag, nil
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

// looks says at which paths there may be a look because a command names them.
func (a *App) looks(w work) func(string) bool {
	return func(path string) bool { _, yes := a.unopened(w, path); return !yes }
}

// pushThere gives the right to push in the linked folders where a command
// pushes or merges, if those are others than the one of the session, and for a
// merge also by the rules of the repository that it names. It is no
// where a command uses gh in one that stays away from GitHub, or leaves the one
// repository that a folder is open for.
func (a *App) pushThere(w work, act agent.Action) string {
	level, at := wire.Yes, startOf(w, act)
	dirs, lands := kinds.AtGitHub(act.Command, at), kinds.Landings(act.Command, at)
	if len(dirs) == 0 && len(lands) == 0 {
		return level
	}
	if a.strays(w, act, dirs, lands) {
		return wire.No
	}
	rules := rulerOf(a.rules(w))
	local := func(f *wire.Folder) bool { return f.Local }
	for _, dir := range dirs {
		if real, err := a.realOf(w, dir); (err == nil || err == errUnopened) && slices.ContainsFunc(rules.around(real), local) {
			return wire.No
		}
	}
	for _, g := range lands {
		real, err := a.realOf(w, g.Dir)
		if err != nil && err != errUnopened {
			real = g.Dir
		}
		for _, f := range rules.others(w, real) {
			says := rights.Of(f, w.Account).Push
			if g.Merge {
				says = rights.MergeSays(rules.list, f, w.Account)
			}
			if level = rights.Least(level, rights.Least(says, rights.Reach(f, w.Account, w.Real))); f.Local {
				level = wire.No
			}
		}
		level = rights.Least(level, rights.Least(a.pushInCopy(w, rules, real), a.pushInClone(w, rules, real)))
		if !g.Merge {
			continue
		}
		for _, x := range copiesOf(w, g.Vague, g.Repo) {
			level = rights.Least(level, a.pushOfCopy(w, x))
		}
		level = rights.Least(level, a.pushByName(w, rules, real, g.Repo))
	}
	return level
}

// copiesOf gives the copies of a session that a command is about by the name of a repository. If it
// cannot be told which one it is, each counts.
func copiesOf(w work, vague bool, repos ...string) (out []repoCopy) {
	for _, x := range w.Copies {
		if vague || slices.ContainsFunc(repos, func(r string) bool { return strings.EqualFold(r, x.Repo) }) {
			out = append(out, x)
		}
	}
	return out
}

// namedRules gives the folders with the rules for a repository that a command names and of which the
// session has no copy, as the merge tool finds them: those that it is linked to, with their clones. If
// more folders have it, those around where the command runs count, or else those around the session, or
// else all. They do not count for a session whose own folder is such a clone.
func namedRules(list []wire.Folder, w work, dir, repo string) []*wire.Folder {
	if repo == "" || len(copiesOf(w, false, repo)) > 0 || slices.ContainsFunc(list, func(f wire.Folder) bool {
		return hasRepo(&f, repo) && within(clonePath(f.Path, repo), w.Folder)
	}) {
		return nil
	}
	for _, at := range []string{dir, w.Folder} {
		if out := linkedRules(list, at, repo); len(out) > 0 {
			return out
		}
	}
	return linkedRules(list, "", repo)
}

// pushByName gives the right to push by those rules. That an account asks before it works there counts
// only where somebody set that.
func (a *App) pushByName(w work, rules ruler, dir, repo string) string {
	level := wire.Yes
	for _, f := range namedRules(rules.list, w, dir, repo) {
		level = rights.Least(level, ruledPush(rules.list, f, w.Account))
		if rights.Reach(f, w.Account, w.Real) == wire.No {
			return wire.No
		} else if rights.SetToAsk(rules.list, f, w.Account, w.Real) && !a.letInto(w, f) {
			level = rights.Least(level, wire.Asks)
		}
	}
	return level
}

// mergeRules gives the folders that have a say about the merges in a command, and whether it has those
// and pushes nothing.
func (a *App) mergeRules(w work, act agent.Action) (says []*wire.Folder, only bool) {
	list := a.rules(w)
	rules, lands := rulerOf(list), kinds.Landings(act.Command, startOf(w, act))
	says = []*wire.Folder{rights.Around(list, w.Folder)}
	only = len(lands) > 0
	for _, g := range lands {
		if !g.Merge {
			only = false
			continue
		}
		real, err := a.realOf(w, g.Dir)
		if err != nil && err != errUnopened {
			real = g.Dir
		}
		says = append(append(says, rules.others(w, real)...), a.cloneRules(w, rules, real)...)
		for _, x := range copiesOf(w, g.Vague, g.Repo) {
			says = append(says, copyRules(list, x.Clone)...)
		}
		says = append(says, namedRules(list, w, real, g.Repo)...)
	}
	return says, only
}

// whyNoPush says why a command that pushes or merges is refused. For a merge it names the folder
// whose rule that is.
func (a *App) whyNoPush(w work, act agent.Action) string {
	if says, only := a.mergeRules(w, act); only {
		list := a.rules(w)
		for _, f := range says {
			if f != nil && rights.NoMerge(list, f, w.Account) != nil {
				return whyNever + byRule(list, w, f)
			}
		}
	}
	return whyNever
}

// ruledPush is what a folder says about pushing, where a command goes on by itself; see rights.PushAsks.
func ruledPush(list []wire.Folder, f *wire.Folder, account string) string {
	level := pushSays(f, account)
	if f.Local {
		return wire.No
	} else if level == wire.Asks && !rights.PushAsks(list, f, account) {
		return wire.Yes
	}
	return level
}

// pushInCopy gives the right to push from a place in a copy of a session, by the rules of what it
// is a copy of: as the tool for pushing has it, or for a copy of another session as in the clone.
func (a *App) pushInCopy(w work, rules ruler, real string) string {
	level := wire.Yes
	for _, t := range a.twins(w, rules, real) {
		if i := slices.IndexFunc(w.Copies, func(x repoCopy) bool { return x.Clone == t.clone }); i >= 0 {
			level = rights.Least(level, a.pushOfCopy(w, w.Copies[i]))
			continue
		}
		for _, f := range rules.others(w, t.clone) {
			level = rights.Least(level, ruledPush(rules.list, f, w.Account))
		}
	}
	return level
}

// pushInClone gives the right to push from a place in the clone of a linked repository, or in a copy
// of it, by the rules that the tool for pushing has for a copy. They do not count for a session whose
// own folder is that clone: there the tool goes by that folder alone.
func (a *App) pushInClone(w work, rules ruler, real string) string {
	level := wire.Yes
	for _, f := range a.cloneRules(w, rules, real) {
		level = rights.Least(level, ruledPush(rules.list, f, w.Account))
	}
	return level
}

// cloneRules gives the folders with those rules.
func (a *App) cloneRules(w work, rules ruler, real string) (out []*wire.Folder) {
	places := with([]string{real}, allNames(real)...)
	for _, t := range a.twins(w, rules, real) {
		places = with(places, t.at)
	}
	for i, n := range rules.names {
		for _, repo := range rules.list[rules.of[i]].Repos {
			name := repo[strings.LastIndexByte(repo, '/')+1:]
			clone := filepath.Join(n.Path, name)
			if under(clone, w.Folder) || !slices.ContainsFunc(places, func(p string) bool { return under(clone, p) }) {
				continue
			}
			out = append(out, copyRules(rules.list, filepath.Join(rules.list[rules.of[i]].Path, name))...)
		}
	}
	return out
}

// pushOfCopy is mayPushCopy for a command: what the tool for pushing does without a question is a yes.
func (a *App) pushOfCopy(w work, x repoCopy) string {
	level := a.mayPushCopy(w, x)
	if level == wire.Asks && !a.pushAsks(w, x.Clone, level) {
		return wire.Yes
	}
	return level
}

// changesThere gives the right to push where a command changes something at GitHub with gh, such as
// an issue or a pull request: by the rules of the repository that it names, or else where it runs.
// Reading is always a yes. What the folder of the session itself says is not in it.
func (a *App) changesThere(w work, act agent.Action) string {
	level, rules := wire.Yes, rulerOf(a.rules(w))
	for _, g := range kinds.Changes(act.Command, startOf(w, act)) {
		copies := copiesOf(w, g.Vague, g.Repos...)
		for _, x := range copies {
			level = rights.Least(level, a.pushOfCopy(w, x))
		}
		real, err := a.realOf(w, g.Dir)
		if err != nil && err != errUnopened {
			real = g.Dir
		}
		for _, r := range g.Repos {
			level = rights.Least(level, a.pushByName(w, rules, real, r))
		}
		if len(copies) > 0 && !g.Vague {
			continue
		}
		for _, f := range rules.others(w, real) {
			level = rights.Least(level, ruledPush(rules.list, f, w.Account))
		}
		level = rights.Least(level, rights.Least(a.pushInCopy(w, rules, real), a.pushInClone(w, rules, real)))
	}
	return level
}

// landing looks in the repository whether something reaches the main branch, and
// to which projects it goes. With tag it says that a tag is pushed, or that git
// did not say whether it is one. A merge of a pull request counts whatever branch
// it goes to. So does a push of which git did not say where it goes, or what the
// main branch is.
func landing(ctx context.Context, g kinds.Landing, look func(string) bool) (repos []string, lands bool, tag string) {
	there := false // else the command makes it, or it cannot be known
	if look(g.Dir) {
		st, err := os.Stat(g.Dir)
		there = err == nil && st.IsDir()
	}
	if g.Merge {
		if g.Repo != "" && !g.Vague {
			return []string{g.Repo}, true, ""
		} else if there && !g.Vague {
			repos, _ = git.GitHub(ctx, g.Dir) // gh chooses one of these
		}
		return repos, true, ""
	}
	unsure := func(name string) string {
		return "git did not say whether " + strings.TrimPrefix(name, "refs/heads/") + " is a tag"
	}
	if !there { // so there is nothing to ask git
		for _, to := range g.To {
			if to != kinds.Now {
				return nil, true, unsure(to)
			}
		}
		return nil, true, ""
	}
	d := branchOf(ctx, g)
	for _, to := range g.To {
		if to == kinds.Now {
			lands = lands || d.reaches(ctx, g)
			continue
		}
		branches, tags := kinds.Names(to)
		for i, t := range tags {
			if is, err := git.IsTag(ctx, g.Dir, t); err != nil {
				return nil, true, unsure(to)
			} else if !is {
				continue
			} else if i > 0 { // whatever else has the name
				return nil, true, "the tag " + t
			}
			if branch, err := git.IsBranch(ctx, g.Dir, t); err != nil {
				return nil, true, unsure(to)
			} else if !branch {
				return nil, true, "the tag " + t
			}
		}
		if len(tags) > 1 && !d.isBranch(ctx, g.Dir, to) { // there can be such a tag elsewhere
			return nil, true, unsure(to)
		}
		lands = lands || d.isMain(branches)
	}
	if d.read {
		sends, tag, err := d.more(ctx, g)
		if tag != "" && err != nil {
			return nil, true, unsure(tag)
		} else if tag != "" {
			return nil, true, "the tag " + tag
		}
		lands = lands || sends
	}
	if lands = lands || g.All || g.Vague || !d.known || ctx.Err() != nil; lands {
		repos = d.projects(ctx, g.Dir)
	}
	return repos, lands, ""
}

// A bound is what the repository says about a push.
type bound struct {
	known   bool     // else git did not say all of this
	remotes []string // where it goes; with more it cannot be told apart
	main    []string // the names of the main branch there
	on      []string // how the branch that the folder is on by then can be called; empty if it is on none
	ways    git.Pushes
	was     git.Pushes // before any step to another branch
	read    bool       // the settings are known
	first   string     // the remote before any step to another branch
}

// branchOf asks the repository that. Without a branch or a remote in the command the
// settings decide.
func branchOf(ctx context.Context, g kinds.Landing) (d bound) {
	ways, err := git.PushesOf(ctx, g.Dir)
	d.ways, d.was = ways, ways
	d.known, d.read = err == nil, err == nil
	if d.ways.Now != "" {
		d.on = []string{d.ways.Now}
	}
	if d.remotes = []string{g.Remote}; g.Remote == "" {
		d.remotes = d.ways.To("").Remotes
	}
	d.first = d.remotes[0]
	d.main, err = d.ways.MainOf(ctx, d.remotes...)
	if d.known = d.known && err == nil; !d.known {
		return d
	}
	for _, s := range g.On {
		next, went, err := d.ways.After(ctx, s)
		d.known = d.known && err == nil
		if names, _ := kinds.Names(s.Name); went || d.isMain(names) {
			d.ways, d.on = next, append(names, next.Now)
		}
	}
	if g.Remote != "" {
		return d
	}
	was := d.remotes
	d.remotes = d.ways.To("").Remotes
	if slices.ContainsFunc(d.remotes, func(r string) bool { return !slices.Contains(was, r) && r != "origin" }) {
		names, err := d.ways.MainOf(ctx, d.remotes...) // what the one before says still counts
		d.known, d.main = d.known && err == nil, append(d.main, names...)
	}
	return d
}

// more is what the settings of git and what stands before a colon make of a push. It
// says whether that can reach the main branch, and which tag goes along. With an error
// it is not known whether that is one.
func (d bound) more(ctx context.Context, g kinds.Landing) (lands bool, tag string, err error) {
	for _, m := range g.Moves { // a tag becomes a tag, unless the name is of a branch there
		_, tags := kinds.Names(m.From)
		name, is, err := m.From, strings.Contains(m.From, "$"), error(nil)
		if is {
			err = errors.New("the command does not say what it is")
		}
		for _, t := range tags {
			if !is {
				is, err = git.IsTag(ctx, g.Dir, t)
				if is = is || err != nil; is && err == nil {
					name = t
				}
			}
		}
		if is && !d.has(ctx, m.To) {
			return false, name, err
		}
	}
	for _, name := range g.Plain {
		names, _ := kinds.Names(name)
		if name == kinds.Now {
			names = d.on
		}
		for _, n := range names {
			for _, r := range d.remotes {
				for _, p := range []git.Pushes{d.was, d.ways} { // a step can fail
					to := p.Named(r, n, g.Fresh)
					if t, ok := strings.CutPrefix(to, "refs/tags/"); ok {
						return false, t, nil
					}
					lands = lands || to == "" || d.isMain([]string{strings.TrimPrefix(to, "refs/heads/")})
				}
			}
		}
	}
	along, all := d.ways.Tags()
	if !along || g.Stay {
		return lands, "", nil
	} else if g.Tag != "" {
		return lands, g.Tag, nil
	} else if g.Light != "" && all {
		return lands, g.Light, nil
	}
	sent := slices.Clone(g.Sent)
	if len(g.On) > 0 {
		sent = append(sent, "HEAD")
	}
	for _, s := range g.On {
		if sent = append(sent, s.Name); s.Start != "" {
			sent = append(sent, s.Start)
		}
	}
	every := g.All || slices.ContainsFunc(sent, func(s string) bool { return strings.ContainsAny(s, "$*") })
	for _, r := range d.remotes {
		if tag, err := d.ways.Along(ctx, r, every, sent...); err != nil {
			return lands, cmp.Or(d.ways.Now, kinds.Now), err
		} else if tag != "" {
			return lands, tag, nil
		}
	}
	return lands, "", nil
}

// has reports whether a name is surely of a branch where the push goes.
func (d bound) has(ctx context.Context, name string) bool {
	names, _ := kinds.Names(name)
	if name == kinds.Now {
		names = d.on
	}
	return !slices.ContainsFunc(d.remotes, func(r string) bool {
		return !slices.ContainsFunc(names, func(n string) bool { is, err := d.ways.Has(ctx, r, n); return is && err == nil })
	})
}

func (d bound) isMain(names []string) bool {
	return slices.ContainsFunc(names, func(n string) bool { return slices.Contains(d.main, n) })
}

// isBranch reports whether a name that can also be of a tag is surely of a branch.
func (d bound) isBranch(ctx context.Context, dir, name string) bool {
	if slices.Contains(d.on, name) {
		return true
	}
	is, err := git.IsBranch(ctx, dir, name)
	if err == nil && !is {
		is, err = d.ways.Has(ctx, d.remotes[0], name)
	}
	return err == nil && is
}

// reaches reports whether a push of the branch that the folder is on can reach the
// main branch.
func (d bound) reaches(ctx context.Context, g kinds.Landing) bool {
	if !d.known || len(d.on) == 0 || slices.ContainsFunc(d.on, func(n string) bool { return strings.Contains(n, "$") }) {
		return true
	}
	if g.Named { // the settings do not send that to another branch
		return d.isMain(d.on)
	}
	to := d.ways.To(g.Remote).Branch
	if names, _ := kinds.Names(to); to == "" || d.isMain(names) || len(g.On) > 0 && d.isMain(d.on) {
		return true
	}
	// Where the last push went counts too, if that can be another place.
	other, _ := kinds.Names(d.ways.To("").Branch)
	shared := g.Remote == "" && strings.Contains(d.first, "/") // refs of my/hub can be of my
	if !shared && (len(g.On) > 0 || !d.isMain(d.on) && !d.isMain(other)) {
		return false
	}
	remote, branch, err := git.PushOf(ctx, g.Dir)
	if err != nil {
		return true
	}
	if g.Remote != "" {
		remote = g.Remote
	}
	main, err := git.MainOf(ctx, g.Dir, remote)
	if len(g.On) == 0 {
		return err != nil || branch == "" || slices.Contains(main, branch)
	}
	return err != nil || slices.ContainsFunc(d.on, func(n string) bool { return slices.Contains(main, n) })
}

// projects gives where the push goes, or nothing if one of them cannot be named.
func (d bound) projects(ctx context.Context, dir string) (out []string) {
	for _, r := range d.remotes {
		list := []string(nil)
		if !strings.Contains(r, "$") {
			list = git.Projects(ctx, dir, r)
		}
		if len(list) == 0 {
			return nil
		}
		for _, x := range list {
			if !slices.Contains(out, x) {
				out = append(out, x)
			}
		}
	}
	return out
}

// freeRead reports whether the reading tools may go to a place outside the
// folder without a question, because of that. What is closed stays closed, and a
// linked folder there keeps its rules. Where it cannot be told whether it is closed,
// it is not free. With below it is about all that is in it.
func (a *App) freeRead(w work, real string, below bool) bool {
	list := a.rules(w)
	if !a.free(w) || shuts(a.closed(), real) || below && len(a.closedIn(real)) > 0 || unsure(real, below) {
		return false
	}
	no := func(f *wire.Folder) bool {
		level := rights.Level(f, w.Account, w.Real)
		return level != wire.Yes && !(level == wire.Asks && a.letInto(w, f))
	}
	rules := rulerOf(list)
	if slices.ContainsFunc(rules.around(real), no) {
		return false
	}
	holds := func(at string) bool {
		return slices.ContainsFunc(list, func(f wire.Folder) bool { return no(&f) && len(in(at, f)) > 0 })
	}
	if slices.ContainsFunc(a.twins(w, rules, real), func(t twin) bool {
		return shuts(a.closed(), t.at) || slices.ContainsFunc(t.rules, no) || below && (len(a.closedIn(t.at)) > 0 || holds(t.at))
	}) {
		return false
	}
	return !below || !holds(real)
}

// refused says why a command directly on the computer may never go on, or nothing
// if it may: it pushes, merges or changes something at GitHub where pushing is never
// allowed, or it names a linked folder where this account may not work.
func (a *App) refused(w work, act agent.Action) string {
	if a.mayPush(w) == wire.No && len(kinds.Landings(act.Command, startOf(w, act))) > 0 || a.pushThere(w, act) == wire.No {
		return a.whyNoPush(w, act)
	}
	if a.mayPush(w) == wire.No && len(kinds.Changes(act.Command, startOf(w, act))) > 0 || a.changesThere(w, act) == wire.No {
		return whyHubNo
	}
	if to, folders := a.named(w, act); to == wire.No {
		return "This account may not do that in " + folders[0].Path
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
	if kinds.Serves(act.Command, act.Power) && !(a.hasAll(w) && kinds.OnlyLooks(act.Command, act.Power)) {
		return whyServer, nil
	}
	if a.mayPush(w) != wire.Yes {
		if kinds.Pushes(act.Command, act.Power) {
			return whyPush, nil
		} else if kinds.Merges(act.Command, act.Power) {
			return whyMerge, nil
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
			why = a.whyInto(w, folders...)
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
		return "This looks as if it throws away work that is not committed"
	case !a.spares(session, w, act):
		return "This deletes or moves something that is not surely the session's own"
	}
	return ""
}

// touchy says why a command asks because it names a place with sign-ins, or
// nothing if it does not. That ends when a person confirms how agents work here.
// Some files of the session itself are in a closed place, but may be used; see
// ownPlace. What a command only says is no use.
//
// The folder with the conversations is another matter: a command that names it always
// asks, whatever a person chose, and each time.
func (a *App) touchy(session string, w work, act agent.Action) string {
	if a.namesData(w, act) {
		return whyData
	}
	if a.Config().Chosen || a.everything(w) {
		return ""
	}
	home, _ := os.UserHomeDir()
	at := kinds.Where{Power: act.Power, Dir: act.Dir, Home: home}
	if at.Dir == "" {
		at.Dir = w.Folder
	}
	own := func(path string, run bool) bool { return a.ownPlace(session, w, act, path, run) }
	command := flat(kinds.Unsaid(kinds.Without(act.Command, at, own), at))
	for _, c := range a.closed() {
		rel, err := filepath.Rel(home, c)
		if strings.Contains(command, flat(c)) || err == nil && filepath.IsLocal(rel) && strings.Contains(command, flat(rel)) {
			return "This names a place that is closed: " + filepath.Base(c)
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
	if keep == wire.ThisComputer { // who asked keeps that itself, and only in memory
		if a.update.held() || !a.opt.Agent.OffersAll(session, id) {
			return errNoKind
		}
		return nil
	}
	list, rest := a.opt.Agent.KindsOf(session, id), a.opt.Agent.Offers(session, id)
	if x, ok := a.keptAsk(session, id); ok && x.Got == nil {
		list, rest = x.Kinds, x.Rest
	}
	if keep == "" || keep == wire.ThisSession && rest { // who asked keeps that itself
		return nil
	}
	w := a.works.get(session)
	f := rights.Around(a.rules(w), w.Folder)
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
		if w.Apart {
			return errNoAlways
		}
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
