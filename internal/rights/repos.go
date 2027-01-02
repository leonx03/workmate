package rights

import (
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

// ReposFor gives the folder whose repositories a session in a folder gets: that one, or
// else the nearest one around it that has any. A session only gets those of a folder in
// which it may work.
func ReposFor(list []wire.Folder, path, account, model string) *wire.Folder {
	var found *wire.Folder
	for i, f := range list {
		if len(f.Repos) > 0 && Within(f.Path, path) && (found == nil || Within(found.Path, f.Path)) {
			found = &list[i]
		}
	}
	if found == nil || !Lets(list, found, path, account, model) {
		return nil
	}
	return found
}

// Lets reports whether a session in a folder may use what is in a linked folder. The one
// that has the rules for the session asks before it starts, if it has to ask. There is no
// such question for another one, so that has to say yes.
func Lets(list []wire.Folder, f *wire.Folder, path, account, model string) bool {
	level := Level(f, account, model)
	return level == wire.Yes || level == wire.Asks && f == Around(list, path)
}

// LetsClone reports that for the clone of a repository, which can be a linked folder too,
// with rules of its own.
func LetsClone(list []wire.Folder, clone, path, account, model string) bool {
	in := Find(list, clone)
	return in == nil || Lets(list, in, path, account, model)
}

// hidesIn reports whether a folder has another one in it that a model may not simply use. An own
// model reads one where nobody set that. See hidden in the app.
func hidesIn(list []wire.Folder, folder, account, model string, own bool) bool {
	return slices.ContainsFunc(list, func(f wire.Folder) bool {
		return Within(folder, f.Path) && !Within(f.Path, folder) && Level(&f, account, model) != wire.Yes && !(own && JustAsks(list, &f, account, model))
	})
}

// cloneIn is where the clone of a repository is, for the paths of any system.
func cloneIn(folder, repo string) string {
	slash := "/"
	if !strings.HasPrefix(folder, "/") && strings.Contains(folder, `\`) {
		slash = `\`
	}
	return strings.TrimRight(folder, `/\`) + slash + repo[strings.LastIndexByte(repo, '/')+1:]
}

// pushes gives what a session in a folder may do with a repository that it gets a copy of:
// send it to GitHub, or no. That goes by the folder of the session, and by the one that the
// repository is linked to, with its clone. Set is that somebody set there that it asks, and got
// whether it gets a copy at all.
func pushes(list []wire.Folder, path, account, model, repo string) (level string, set, got bool) {
	f, from := Around(list, path), ReposFor(list, path, account, model)
	if f == nil || from == nil || Reach(f, account, model) == wire.No {
		return wire.No, false, false
	}
	// The clone has the name as it is there, which can have other capitals.
	i := slices.IndexFunc(from.Repos, func(r string) bool { return strings.EqualFold(r, repo) })
	if i < 0 {
		return wire.No, false, false
	}
	clone := cloneIn(from.Path, from.Repos[i])
	if !LetsClone(list, clone, path, account, model) {
		return wire.No, false, false
	}
	if f.Local || from.Local || Local(list, clone) || !Reaches(list, repo, path, clone, from.Path) {
		return wire.No, false, true
	}
	level = wire.Yes
	for _, g := range append(CopyRules(list, from.Path, clone), f) {
		r := Of(g, account)
		level = Least(level, Least(r.Push, r.Write))
	}
	return level, CopySetToAsk(list, from.Path, clone, account), true
}

// CopyRules gives the folders whose rules about pushing count for a copy of a repository, wherever
// the session works: the one that it is linked to, and its clone if that is a linked folder itself.
func CopyRules(list []wire.Folder, linked, clone string) (out []*wire.Folder) {
	for _, path := range []string{linked, clone} {
		if f := Find(list, path); f != nil {
			out = append(out, f)
		}
	}
	return out
}

// CopySetToAsk is PushSetToAsk for those.
func CopySetToAsk(list []wire.Folder, linked, clone, account string) bool {
	return slices.ContainsFunc(CopyRules(list, linked, clone), func(f *wire.Folder) bool { return PushSetToAsk(list, f, account) })
}

// PushSetToAsk reports whether somebody set that pushing asks for an account in a folder, there or in
// one around it. Pushing never gets more than changing files, so that counts too.
func PushSetToAsk(list []wire.Folder, f *wire.Folder, account string) bool {
	return slices.ContainsFunc([]string{wire.Push, wire.Write}, func(what string) bool {
		return level(f, account, what) == wire.Asks && RuleOf(list, f, account, what) != nil
	})
}

// MergeSays gives what the rules of a folder say about merging for an account: what they say about
// pushing, and never where it may not change files. That changing files asks counts where somebody
// set that.
func MergeSays(list []wire.Folder, f *wire.Folder, account string) string {
	r := Of(f, account)
	if Least(r.Write, wire.Yes) == wire.No {
		return wire.No
	} else if PushSetToAsk(list, f, account) {
		return Least(r.Push, wire.Asks)
	}
	return Least(r.Push, wire.Yes)
}

// CloneRules gives the clone of a repository in the folder that it is linked to, if that is a linked
// folder itself.
func CloneRules(list []wire.Folder, linked *wire.Folder, repo string) *wire.Folder {
	// The clone has the name as it is there, which can have other capitals.
	i := slices.IndexFunc(linked.Repos, func(r string) bool { return strings.EqualFold(r, repo) })
	if i < 0 {
		return nil
	}
	clone := cloneIn(linked.Path, linked.Repos[i])
	if f := Around(list, clone); f != nil && Within(clone, f.Path) {
		return f
	}
	return nil
}

// CloneSays is MergeSays for the rules of that clone, where another folder is the one of the pull
// request. It asks only where somebody set that.
func CloneSays(list []wire.Folder, linked *wire.Folder, repo, account string) string {
	f := CloneRules(list, linked, repo)
	if f == nil {
		return wire.Yes
	}
	level := MergeSays(list, f, account)
	if level == wire.Asks && !PushSetToAsk(list, f, account) {
		return wire.Yes
	}
	return level
}

// NoMerge gives the folder with the rule by which an account never merges in a folder, or nothing if
// its rules do not say never. That can be one around it.
func NoMerge(list []wire.Folder, f *wire.Folder, account string) *wire.Folder {
	if f.Local {
		return f
	} else if MergeSays(list, f, account) != wire.No {
		return nil
	} else if at := pushRule(list, f, account, wire.No); at != nil {
		return at
	}
	return f
}

// MergeAsks gives the folder where somebody set that merging in a folder asks for an account, or
// nothing if nobody did, or if it does not ask.
func MergeAsks(list []wire.Folder, f *wire.Folder, account string) *wire.Folder {
	if f.Local || MergeSays(list, f, account) != wire.Asks {
		return nil
	}
	return pushRule(list, f, account, wire.Asks)
}

// pushRule gives the folder with the rule that puts pushing or changing files on a level.
func pushRule(list []wire.Folder, f *wire.Folder, account, to string) *wire.Folder {
	for _, what := range []string{wire.Push, wire.Write} {
		if at := RuleOf(list, f, account, what); at != nil && Least(level(f, account, what), wire.Yes) == to {
			return at
		}
	}
	return nil
}

// keepsAway reports whether a session in a folder gets a copy of a repository that stays away from
// GitHub, by the folder that it is linked to or by its own clone. Directly on the computer no
// command of that session uses GitHub then.
func keepsAway(list []wire.Folder, path, account, model string) bool {
	from := ReposFor(list, path, account, model)
	return from != nil && slices.ContainsFunc(from.Repos, func(r string) bool {
		clone := cloneIn(from.Path, r)
		return LetsClone(list, clone, path, account, model) && (Local(list, from.Path) || Local(list, clone))
	})
}

// merges gives what an account may do in a folder with a pull request of a repository, as
// mayMerge does in the app: that goes by each folder around it that the repository is linked
// to as well, and by its clone there. Yes is without a question, for who does not have to ask for commands.
func merges(list []wire.Folder, path, account, model, repo string) string {
	at := Around(list, path)
	if at == nil || Reach(at, account, model) == wire.No {
		return wire.No
	}
	to := Of(at, account).Write // of the session itself
	may := func(f *wire.Folder) {
		if f.Local || !Reaches(list, repo, f.Path) || !Lets(list, f, path, account, model) {
			to = wire.No
		}
		to = Least(to, MergeSays(list, f, account))
	}
	may(at)
	for i := range list {
		f := &list[i]
		if !Within(f.Path, path) {
			continue
		}
		clone := cloneIn(f.Path, repo)
		if in := Around(list, clone); in != nil && in != f && in.Local {
			return wire.No // it was unlinked by itself
		} else if holds(f.Repos, repo) {
			may(f)
			to = Least(to, CloneSays(list, f, repo, account))
		}
	}
	return to
}
