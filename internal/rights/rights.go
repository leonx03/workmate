// Package rights holds the rules about who may do what in a linked folder.
package rights

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// Default is what an account may do in a new folder, once it may work there:
// work, and ask before anything leaves it.
var Default = wire.Rule{Write: wire.Yes, Run: wire.Yes, Net: wire.Asks, Push: wire.Asks}

var levels = []string{wire.Yes, wire.Asks, wire.No}

// Least returns the narrower of two levels. What is not a level counts as no.
func Least(a, b string) string {
	i, j := slices.Index(levels, a), slices.Index(levels, b)
	if i < 0 || j < 0 {
		return wire.No
	}
	return levels[max(i, j)]
}

// Find returns a linked folder.
func Find(list []wire.Folder, path string) *wire.Folder {
	if i := slices.IndexFunc(list, func(f wire.Folder) bool { return f.Path == path }); i >= 0 {
		return &list[i]
	}
	return nil
}

// plain writes a path of any system in one way. The server may run on another
// system than the computer that has the folder.
func plain(path string) (p string, ok bool) {
	p = path
	if len(p) > 1 && p[1] == ':' || strings.HasPrefix(p, `\\`) { // Windows does not mind capitals
		p = strings.ToLower(strings.ReplaceAll(p, `\`, "/"))
	} else if !strings.HasPrefix(p, "/") {
		return "", false
	}
	p = strings.TrimRight(p, "/")
	for rest, more := p, true; more; { // without a list of the parts: this is asked very often
		var part string
		if part, rest, more = strings.Cut(rest, "/"); part == "." || part == ".." {
			return "", false
		}
	}
	return p, true
}

// Around returns the linked folder whose rights count for a path: that folder
// itself, or else the nearest one it is in.
func Around(list []wire.Folder, path string) (found *wire.Folder) {
	p, ok := plain(path)
	if !ok {
		return nil
	}
	most := -1
	for i, f := range list {
		if up, ok := plain(f.Path); ok && len(up) > most && (p == up || strings.HasPrefix(p, up+"/")) {
			found, most = &list[i], len(up)
		}
	}
	return found
}

// covers reports whether b gives nobody more than a.
func covers(a, b wire.Folder) bool {
	if b.Direct && !a.Direct || a.Sandbox && !b.Sandbox || b.NoVPN && !a.NoVPN || a.Local && !b.Local || loosens(a, b) {
		return false
	}
	ids := maps.Clone(a.Who)
	if ids == nil {
		ids = map[string]wire.Rule{}
	}
	maps.Copy(ids, b.Who)
	for id := range b.Always {
		ids[id] = wire.Rule{}
	}
	delete(ids, "") // what counts for a project counts in every folder
	for id := range ids {
		was, r := Of(&a, id), Of(&b, id)
		if more(&a, &b, id) || GoesOn(&b, id) && !GoesOn(&a, id) {
			return false
		}
		if slices.ContainsFunc(b.Always[id], func(k string) bool { return !slices.Contains(a.Always[id], k) }) {
			return false
		}
		for what := range names {
			x := *field(&r, what)
			if x = Least(x, x); Least(*field(&was, what), x) != x { // what is not a level counts as no
				return false
			}
		}
	}
	return true
}

// Clone copies a list, so that a change does not show in the old one.
func Clone(list []wire.Folder) []wire.Folder {
	out := make([]wire.Folder, len(list))
	for i, f := range list {
		out[i] = f
		out[i].Repos = slices.Clone(f.Repos)
		if out[i].Who = maps.Clone(f.Who); out[i].Who == nil {
			out[i].Who = map[string]wire.Rule{}
		}
		out[i].Always = map[string][]string{}
		for id, list := range f.Always {
			out[i].Always[id] = slices.Clone(list)
		}
		out[i].Off, out[i].Set = maps.Clone(f.Off), maps.Clone(f.Set)
		for id, list := range f.Set {
			out[i].Set[id] = slices.Clone(list)
		}
		out[i].Models, out[i].Known = map[string]map[string]string{}, maps.Clone(f.Known)
		for id, m := range f.Models {
			out[i].Models[id] = maps.Clone(m)
		}
	}
	return out
}

// Mark keeps in a new list who switched auto mode off, and when, so that the
// page can say why it is off. That gives and takes no rights.
func Mark(old, now []wire.Folder, by string, at int64) {
	for i := range now {
		f := &now[i]
		if was := Find(old, f.Path); was != nil {
			f.Off = maps.Clone(was.Off)
			for id, list := range was.Always {
				if slices.Contains(list, kinds.Auto) {
					if f.Off == nil {
						f.Off = map[string]wire.Off{}
					}
					f.Off[id] = wire.Off{By: by, At: at}
				}
			}
		}
		maps.DeleteFunc(f.Off, func(id string, _ wire.Off) bool { return slices.Contains(f.Always[id], kinds.Auto) })
	}
}

func field(r *wire.Rule, what string) *string {
	return map[string]*string{wire.Write: &r.Write, wire.Run: &r.Run, wire.Net: &r.Net, wire.Push: &r.Push, wire.Desk: &r.Desk}[what]
}

// loose are the things that a person can let follow the setting again.
var loose = append([]string{wire.Others, wire.Place, wire.Rules}, marks...)

// Apply returns the list after a change, and whether that gives anyone more
// than before. What a person sets gets a mark. A yes that was one already does
// not: it would stay when the setting allows less. The rest of the list is for
// Fill.
func Apply(list []wire.Folder, c wire.Change) (out []wire.Folder, wider bool, err error) {
	out = Clone(list)
	f := Find(out, c.Folder)
	yes := c.To == wire.Yes
	right := c.What == wire.Who || field(&wire.Rule{}, c.What) != nil
	follows := c.To == "" && slices.Contains(loose, c.What)
	if !yes && c.To != wire.No && (c.To != wire.Asks || !right) && !follows || !follows && slices.Contains([]string{wire.Auto, wire.Place, wire.Rules}, c.What) {
		return nil, false, fmt.Errorf("%q cannot be set to %q", c.What, c.To)
	}
	if yes && c.What == wire.Desk {
		return nil, false, errors.New("the desktop is only used after a question")
	}
	if c.Account == "" && (right || c.What == wire.Auto) {
		return nil, false, errors.New("which account?")
	}
	if c.What == wire.Link {
		switch {
		case c.Folder == "":
			return nil, false, errors.New("which folder?")
		case yes && f == nil:
			return append(out, wire.Folder{Path: c.Folder, Sandbox: true, Who: map[string]wire.Rule{}}), true, nil
		case !yes && f != nil:
			// Then the rights of the folder around it count, if there is one.
			handDown(out, f)
			was := *f
			out = slices.DeleteFunc(out, func(f wire.Folder) bool { return f.Path == c.Folder })
			up := Around(out, c.Folder)
			if was.Local && (up == nil || !up.Local) {
				alone(out, c.Folder)
			}
			// Its sessions can then get other repositories, from any folder around it.
			others := len(was.Repos) > 0 && slices.ContainsFunc(out, func(f wire.Folder) bool { return len(f.Repos) > 0 && Around([]wire.Folder{f}, c.Folder) != nil })
			// An account that comes later gets no there, and goes by the folder around it then.
			later := Marked(&was, "", wire.Others) && up != nil && RuleOf(out, up, "", wire.Others) == nil
			return out, up != nil && (others || later || !covers(was, *up)), nil
		}
		return out, false, nil
	}
	if f == nil {
		return nil, false, errors.New("this folder is not linked: " + c.Folder)
	}
	if follows && c.Model == "" {
		wider = let(f, c)
		if c.What == wire.Rules { // those for one model go by the folder around it, too
			models := map[string]map[string]string{}
			if up := outward(out, f); len(up) > 0 {
				models = Clone([]wire.Folder{*up[0]})[0].Models
			}
			if !sameModels(f.Models, models) {
				f.Models, wider = models, true
			}
		}
		return out, wider, nil
	}
	switch c.What {
	case wire.Others:
		if yes {
			reserve(f)
		} else {
			wider = let(f, c)
		}
	case wire.Repo:
		// Agents see what is in a repository, so a new one gives them more.
		i := slices.IndexFunc(f.Repos, func(r string) bool { return strings.EqualFold(r, c.Repo) })
		if yes && i < 0 {
			f.Repos, wider = append(f.Repos, c.Repo), true
		} else if !yes && i >= 0 {
			f.Repos = slices.Delete(f.Repos, i, i+1)
		}
	case wire.Always:
		// What is about a project, and not about a folder, is for all accounts.
		if land := strings.HasPrefix(c.Allow, kinds.Land); (c.Account == "") != land || !kind(c.Allow) {
			return nil, false, errors.New("this cannot be approved for good")
		} else if land {
			had := Lands(out, c.Allow[len(kinds.Land):])
			if yes && !had {
				f.Always[""], wider = append(f.Always[""], c.Allow), true
			} else if !yes {
				for i := range out {
					out[i].Always[""] = slices.DeleteFunc(out[i].Always[""], func(k string) bool { return strings.EqualFold(k, c.Allow) })
				}
			}
			break
		}
		had := slices.Contains(f.Always[c.Account], c.Allow)
		if yes && !had {
			f.Always[c.Account], wider = append(f.Always[c.Account], c.Allow), true
		} else if !yes && had {
			f.Always[c.Account] = slices.DeleteFunc(f.Always[c.Account], func(k string) bool { return k == c.Allow })
		}
		// Commands directly on the computer go on with auto alone. All of them is
		// that as well, and also deletes without a question.
		if on := level(f, c.Account, wire.Auto) == wire.Yes; c.Allow == kinds.Any && !(yes && on) || c.Allow == kinds.Auto && !(yes && had) {
			wider = wider || yes && !on
			set(f, c.Account, wire.Auto, c.To)
			mark(f, c.Account, wire.Auto)
		}
	case wire.Sandbox:
		// Without the sandbox, work that had a wall would lose it.
		wider = !yes && f.Sandbox
		if same := yes && f.Sandbox; !same {
			f.Sandbox = yes
			markPlace(f)
		}
	case wire.Direct:
		wider = yes && !f.Direct
		if same := yes && f.Direct; !same {
			f.Direct = yes
			markPlace(f)
		}
	case wire.VPN:
		wider = !yes && !f.NoVPN
		f.NoVPN = !yes
	case wire.Local:
		wider = !yes && f.Local
		if f.Local = yes; yes {
			shutIn(out, f.Path)
		} else {
			alone(out, f.Path)
		}
	case wire.Who:
		old := Clone([]wire.Folder{*f})
		if c.Model != "" {
			if f.Models[c.Account] == nil {
				f.Models[c.Account] = map[string]string{}
			}
			f.Models[c.Account][c.Model] = c.To
			if c.To == "" {
				delete(f.Models[c.Account], c.Model)
			}
			f.Who[c.Account] = tidy(Of(f, c.Account))
		} else {
			r, in := f.Who[c.Account]
			if !yes || !in || use(r) != wire.Yes {
				mark(f, c.Account, wire.Who)
			}
			if !in && yes {
				r = Default
			} else if !in {
				r = Of(f, c.Account)
			}
			if r.Use = c.To; yes {
				r.Use = ""
			}
			f.Who[c.Account] = tidy(r)
		}
		wider = more(&old[0], f, c.Account)
	default:
		r := Of(f, c.Account)
		level := field(&r, c.What)
		if level == nil {
			return nil, false, fmt.Errorf("unknown right %q", c.What)
		}
		wider = Least(*level, c.To) != c.To
		if top := most(c.What); c.To != top || *level != top {
			mark(f, c.Account, c.What)
		}
		*level = c.To
		f.Who[c.Account] = tidy(r)
	}
	if !f.Sandbox && !f.Direct {
		return nil, false, errors.New("a folder needs the sandbox, direct work, or both; unlink it to stop all work there")
	}
	return out, wider, nil
}

// most is the highest level that something can have.
func most(what string) string {
	if what == wire.Desk {
		return wire.Asks
	}
	return wire.Yes
}

// tidy leaves out what is the same as nothing.
func tidy(r wire.Rule) wire.Rule {
	if r.Desk == wire.No {
		r.Desk = ""
	}
	return r
}

// let takes away what a person set in a folder, and reports whether something
// was. That counts as more: the setting can give more than the rule did.
func let(f *wire.Folder, c wire.Change) (was bool) {
	switch c.What {
	case wire.Rules:
		was = len(f.Set) > 0
		for id := range f.Set {
			unmark(f, id, marks...)
		}
		unmark(f, "", wire.Others)
		unplace(f)
	case wire.Place:
		was = Marked(f, "", wire.Place)
		unplace(f)
	case wire.Others: // and each account that it kept out
		was = Marked(f, "", wire.Others)
		unmark(f, "", wire.Others)
		for id := range f.Set {
			if was && level(f, id, wire.Who) == wire.No {
				unmark(f, id, wire.Who)
			}
		}
	default:
		was = Marked(f, c.Account, c.What)
		unmark(f, c.Account, c.What)
	}
	return was
}

// Lands reports whether a person said for good, in any folder, that merging and
// pushing to the main branch of a repository do not have to ask.
func Lands(list []wire.Folder, repo string) bool {
	return slices.ContainsFunc(list, func(f wire.Folder) bool {
		return slices.ContainsFunc(f.Always[""], func(k string) bool { return strings.EqualFold(k, kinds.Land+repo) })
	})
}

// Same reports whether two lists say the same, also about what a person set, and which
// folders are unlinked by themselves.
func Same(a, b []wire.Folder) bool {
	return Alike(a, b) && slices.EqualFunc(a, b, func(f, g wire.Folder) bool { return f.LocalAround == g.LocalAround && same(f.Set, g.Set) })
}

// OnlyWho reports whether two lists differ in nothing but in who unlinked a folder: a
// person, or the one around it. Nobody sees that, and it changes no right.
func OnlyWho(a, b []wire.Folder) bool {
	a, b = Clone(a), Clone(b)
	for _, list := range [][]wire.Folder{a, b} {
		for i := range list {
			list[i].LocalAround = false
		}
	}
	return Same(a, b)
}

// Alike reports whether two lists give the same rights.
func Alike(a, b []wire.Folder) bool {
	return slices.EqualFunc(a, b, func(f, g wire.Folder) bool {
		return f.Path == g.Path && f.Root == g.Root && f.Sandbox == g.Sandbox && f.Direct == g.Direct && f.NoVPN == g.NoVPN && f.Local == g.Local && f.OnlyFor == g.OnlyFor && maps.Equal(f.Who, g.Who) &&
			sameModels(f.Models, g.Models) && maps.EqualFunc(f.Known, g.Known, slices.Equal) && slices.Equal(f.Repos, g.Repos) && same(f.Always, g.Always)
	})
}

// sameModels passes over accounts without a model of their own.
func sameModels(a, b map[string]map[string]string) bool {
	in := func(a, b map[string]map[string]string) bool {
		for id, m := range a {
			if !maps.Equal(m, b[id]) {
				return false
			}
		}
		return true
	}
	return in(a, b) && in(b, a)
}

// same passes over accounts without anything.
func same(a, b map[string][]string) bool {
	in := func(a, b map[string][]string) bool {
		for id, list := range a {
			if len(list) != len(b[id]) || slices.ContainsFunc(list, func(k string) bool { return !slices.Contains(b[id], k) }) {
				return false
			}
		}
		return true
	}
	return in(a, b) && in(b, a)
}

// kind reports whether a text is one of the kinds, and can be shown.
func kind(k string) bool {
	if len(k) > 300 || strings.ContainsFunc(k, func(r rune) bool { return !unicode.IsGraphic(r) }) {
		return false
	}
	if k == kinds.Any || k == kinds.Auto || k == kinds.Write || k == kinds.Search || k == kinds.Back {
		return true
	}
	return slices.ContainsFunc([]string{kinds.Run, kinds.Site, kinds.Reach, kinds.Tool, kinds.Issues, kinds.Pulls, kinds.Comments, kinds.Labels, kinds.People, kinds.Land}, func(p string) bool { return strings.HasPrefix(k, p) && len(k) > len(p) })
}

// SayKind tells a person what a kind is.
func SayKind(k string) string {
	switch k {
	case kinds.Any:
		return "every command directly on this computer, without a wall, also one that deletes"
	case kinds.Auto:
		return "commands directly on this computer, without a wall, and what else would ask (auto mode)"
	case kinds.Write:
		return "change files"
	case kinds.Back:
		return "put changed files from the sandbox in the folder"
	case kinds.Search:
		return "search the web"
	}
	what, about, _ := strings.Cut(k, " ")
	return map[string]string{"folder": "work in ", "run": "commands that begin with ", "site": "read from ", "reach": "let commands in the sandbox use ", "tool": "use ",
		"issues": "open and change issues in ", "pulls": "open and change pull requests in ", "comments": "write comments in ",
		"labels": "put labels on and off in ", "people": "assign people and ask for reviews in ", "land": "merge, and push to the main branch, in "}[what] + about
}

var names = map[string]string{wire.Write: "change files", wire.Run: "run commands", wire.Net: "use the internet", wire.Push: "push to the repository", wire.Desk: "use the desktop"}

// again is what Describe says of a folder that is not kept away any more.
const again = "linked to GitHub again: work from here can go there"

func notOnly(repo string) string {
	return "work from here can go anywhere on GitHub, and not only to " + repo
}

// Describe tells what differs between two lists, one line for each thing.
// Workmate shows this to a person instead of the words of an agent.
func Describe(old, now []wire.Folder, name func(id string) string) []string {
	out := []string{}
	account := func(id string) string {
		if id == "" {
			return "every account"
		}
		return name(id)
	}
	add := func(f, text string, args ...any) { out = append(out, f+": "+fmt.Sprintf(text, args...)) }
	for _, f := range old {
		if Find(now, f.Path) == nil {
			if up := Around(now, f.Path); up != nil {
				add(f.Path, "no own rules any more; those of %s count", up.Path)
				if f.Local && !up.Local {
					add(f.Path, "%s", again)
				} else if f.OnlyFor != "" && !up.Local && !strings.EqualFold(f.OnlyFor, up.OnlyFor) {
					add(f.Path, "%s", notOnly(f.OnlyFor))
				}
			} else {
				add(f.Path, "not linked any more")
			}
		}
	}
	for _, f := range now {
		was := Find(old, f.Path)
		if was == nil {
			add(f.Path, "linked")
			was = &wire.Folder{}
		}
		if f.Root != was.Root {
			add(f.Path, "the work folder: %s → %s", yesNo(was.Root), yesNo(f.Root))
		}
		if f.Sandbox != was.Sandbox {
			add(f.Path, "work in the sandbox: %s → %s", yesNo(was.Sandbox), yesNo(f.Sandbox))
		}
		if f.Direct != was.Direct {
			add(f.Path, "work directly on this computer, without a wall: %s → %s", yesNo(was.Direct), yesNo(f.Direct))
		}
		if f.NoVPN != was.NoVPN {
			add(f.Path, "the sandbox goes through the VPN: %s → %s", yesNo(!was.NoVPN), yesNo(!f.NoVPN))
		}
		if f.Local != was.Local {
			if f.Local {
				add(f.Path, "unlinked from GitHub: nothing goes there from here, also not after an earlier yes")
			} else {
				add(f.Path, "%s", again)
			}
		}
		if !f.Local && f.OnlyFor != "" && (was.Local || f.OnlyFor != was.OnlyFor) {
			add(f.Path, "only to %s on GitHub, and to nothing else there", f.OnlyFor)
		} else if !f.Local && f.OnlyFor == "" && was.OnlyFor != "" {
			add(f.Path, "%s", notOnly(was.OnlyFor))
		}
		for _, r := range was.Repos {
			if !slices.Contains(f.Repos, r) {
				add(f.Path, "without the repository %s; its files stay", r)
			}
		}
		for _, r := range f.Repos {
			if !slices.Contains(was.Repos, r) {
				add(f.Path, "with the repository %s from GitHub, for everyone who may work here", r)
			}
		}
		all := map[string]bool{}
		for _, x := range []*wire.Folder{was, &f} {
			for id := range x.Who {
				all[id] = true
			}
			for id := range x.Always {
				all[id] = true
			}
		}
		// Which models may work here is one line if it is kept for some, now or before.
		only := saysOnly(old, now, was, &f, name)
		if only != "" {
			add(f.Path, "%s", only)
		}
		ids := slices.Collect(maps.Keys(all))
		slices.SortFunc(ids, func(a, b string) int { return strings.Compare(account(a), account(b)) })
		for _, id := range ids {
			a, b := Of(was, id), Of(&f, id)
			if x, y := use(a), use(b); x != y && only == "" {
				add(f.Path, "%s may work here: %s → %s", account(id), x, y)
			}
			for _, k := range was.Always[id] {
				if !slices.Contains(f.Always[id], k) {
					add(f.Path, "%s asks again: %s", account(id), SayKind(k))
				}
			}
			for _, k := range f.Always[id] {
				if !slices.Contains(was.Always[id], k) {
					add(f.Path, "%s may always, without a question: %s", account(id), SayKind(k))
				}
			}
			models := slices.Collect(maps.Keys(f.Models[id]))
			for m := range was.Models[id] {
				if _, in := f.Models[id][m]; !in {
					models = append(models, m)
				}
			}
			slices.Sort(models)
			for _, m := range models {
				if f.Models[id][m] == was.Models[id][m] || only != "" {
					continue
				}
				_, own := f.Models[id][m]
				switch x, y := Level(was, id, m), Level(&f, id, m); {
				case x == y && own:
					add(f.Path, "%s with %s: work here: stays %s, also when its account changes", account(id), m, y)
				case x == y:
					add(f.Path, "%s with %s: work here: follows its account again", account(id), m)
				default:
					add(f.Path, "%s with %s may work here: %s → %s", account(id), m, x, y)
				}
			}
			if later := slices.DeleteFunc(slices.Clone(f.Known[id]), func(m string) bool { return slices.Contains(was.Known[id], m) }); len(later) > 0 && len(was.Known[id]) > 0 {
				add(f.Path, "%s: what counts for the account now counts for %s too", account(id), strings.Join(later, ", "))
			}
			for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push, wire.Desk} {
				if x, y := *field(&a, what), *field(&b, what); x != y {
					add(f.Path, "%s may %s: %s → %s", account(id), names[what], x, y)
				}
			}
			for _, what := range marks { // what is the same now, but not when the setting changes
				if x, y := Marked(was, id, what), Marked(&f, id, what); id != "" && x != y && (what != wire.Who || only == "") && level(was, id, what) == level(&f, id, what) {
					add(f.Path, "%s: %s", account(id), stays(map[string]string{wire.Who: "work here", wire.Auto: "commands directly on this computer without a question"}[what]+names[what], level(&f, id, what), y))
				}
			}
		}
		if x, y := Marked(was, "", wire.Others), Marked(&f, "", wire.Others); x != y && (only == "" || !y) {
			add(f.Path, "only these accounts may work here, and no later one: %s → %s", yesNo(x), yesNo(y))
		}
		if x, y := Marked(was, "", wire.Place), Marked(&f, "", wire.Place); x != y && f.Sandbox == was.Sandbox && f.Direct == was.Direct {
			add(f.Path, "%s", stays("where sessions work", "as it is", y))
		}
	}
	return out
}

func stays(what, level string, set bool) string {
	if set {
		return what + ": stays " + level + ", also when the setting changes"
	}
	return what + ": follows the setting again"
}

func use(r wire.Rule) string {
	if r.Use == "" {
		return wire.Yes
	}
	return r.Use
}

func yesNo(b bool) string {
	if b {
		return wire.Yes
	}
	return wire.No
}

// Local reports whether the work in a folder stays away from GitHub.
func Local(list []wire.Folder, path string) bool {
	f := Around(list, path)
	return f != nil && f.Local
}

// shutIn keeps the folders in a folder away from GitHub as well. Their own rules
// would let them go on, and whoever unlinks a folder means all that is in it. Those keep
// that it was done to the one around them. One that is or was for one repository does not:
// it never opens to more by what happens around it.
func shutIn(list []wire.Folder, path string) {
	for i := range list {
		f := &list[i]
		if !Within(path, f.Path) {
			continue
		}
		if Within(f.Path, path) { // that folder itself
			f.LocalAround = false
		} else if !f.Local {
			f.LocalAround = f.OnlyFor == ""
		}
		f.Local = true
	}
}

// alone says of a folder and those in it that whoever is unlinked there is so by itself:
// the one around them was linked again, and they did not go along.
func alone(list []wire.Folder, path string) {
	for i := range list {
		if Within(path, list[i].Path) {
			list[i].LocalAround = false
		}
	}
}

// settleWho does that for each folder that has no unlinked one around it any more.
func settleWho(list []wire.Folder) {
	for i := range list {
		if f := &list[i]; f.LocalAround {
			up := Outer(list, f.Path)
			f.LocalAround = f.Local && up != nil && up.Local
		}
	}
}

// KeepWho lets a folder that was unlinked by itself, and still is unlinked, stay that. One
// that is or was open for one repository counts as such a folder too: see shutIn. On the way
// from old to now it can have been linked, or out of the list, and nobody who approves that
// sees it.
func KeepWho(old, now []wire.Folder) {
	for i := range now {
		f := &now[i]
		if was := Around(old, f.Path); f.LocalAround && was != nil && Within(f.Path, was.Path) && (was.Local && !was.LocalAround || was.OnlyFor != "") {
			f.LocalAround = false
		}
	}
}

// Shut keeps a folder away from GitHub, with rules of its own. If those are new,
// all else is as in the folder around it: nobody gets more, also not where the
// setting gives more in this folder than in that one.
func Shut(list []wire.Folder, path string, s Setting) []wire.Folder {
	list = Clone(list)
	shutIn(list, path)
	if Find(list, path) != nil {
		return list
	}
	return ownRules(list, path, s, true)
}

// ownRules adds rules for a folder that say the same as those of the folder around it, but that it can be
// kept away from GitHub.
func ownRules(list []wire.Folder, path string, s Setting, shut bool) []wire.Folder {
	up := Around(list, path)
	if up == nil {
		return list
	}
	f := Clone([]wire.Folder{*up})[0]
	f.Path, f.Root, f.Local, f.LocalAround, f.Repos, f.Set = path, false, shut || up.Local, !shut && up.Local && up.OnlyFor == "", nil, nil
	delete(f.Always, "") // that counts in every folder already
	around := up.Path
	list = append(list, f)
	filled := Fill(list, s)
	was, now, own := Find(filled, around), Find(filled, path), Find(list, path)
	for id := range s.Accounts {
		for _, what := range marks {
			if to := level(was, id, what); Least(level(now, id, what), to) != level(now, id, what) {
				set(own, id, what, to)
				mark(own, id, what)
			}
		}
	}
	return Fill(list, s)
}

// Open lets the work in a folder go to GitHub again, but not in the ones inside
// it with rules of their own. Those of its own go away if Shut gave them.
func Open(list []wire.Folder, path string, s Setting) []wire.Folder {
	list = Clone(list)
	f := Find(list, path)
	if f == nil || !f.Local {
		return list
	}
	f.Local = false
	alone(list, path)
	return Follow(list, path, s)
}

// Follow takes the rules of a folder away if they say nothing else than those of
// the folder around it, so that it follows that one.
func Follow(list []wire.Folder, path string, s Setting) []wire.Folder {
	f := Find(list, path)
	if f == nil {
		return list
	}
	without := slices.DeleteFunc(Clone(list), func(x wire.Folder) bool { return x.Path == path })
	if fresh := Find(Shut(without, path, s), path); fresh != nil {
		if fresh.Local, fresh.LocalAround = f.Local, f.LocalAround; Same([]wire.Folder{*fresh}, []wire.Folder{*f}) {
			return Fill(without, s)
		}
	}
	return list
}

// Name is what a linked folder is called on every computer: the way to it from
// the outermost linked folder around it, with the name of that one in front.
// Folders with the same name count as the same one. It works for the paths of
// any system, also on another one.
func Name(list []wire.Folder, path string) string {
	path = small(path)
	top := path
	for _, f := range list {
		if p := small(f.Path); len(p) < len(top) && strings.HasPrefix(path, p+"/") {
			top = p
		}
	}
	return path[strings.LastIndex(top, "/")+1:]
}

func small(path string) string {
	return strings.ToLower(strings.TrimRight(strings.ReplaceAll(path, `\`, "/"), "/"))
}

// Within reports whether a path is a folder or something in it, for the paths
// of any system.
func Within(folder, path string) bool {
	up, ok := plain(folder)
	p, fine := plain(path)
	return ok && fine && (p == up || strings.HasPrefix(p, up+"/"))
}
