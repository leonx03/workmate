package rights

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// Rebase gives a path the place that it has after a folder went from one place to another.
// It goes by whole parts, for the paths of any system. What is not in that folder stays as
// it is.
func Rebase(from, to, path string) string {
	if !Within(from, path) {
		return path
	}
	up, _ := plain(from)
	// By the parts and not by the length: in small letters a name can be longer.
	rest, slash := path, "/"
	if !strings.HasPrefix(up, "/") || strings.HasPrefix(from, `\\`) {
		slash = `/\`
	}
	for range strings.Count(up, "/") {
		rest = rest[strings.IndexAny(rest, slash)+1:]
	}
	i := strings.IndexAny(rest, slash)
	if i < 0 {
		return to
	}
	return strings.TrimRight(to, slash) + rest[i:]
}

// Rename gives the rules of a folder, and of those in it, after it got another name in the
// same folder. All else that they say stays. Only one that was open for one repository
// closes, by itself: that yes was for the folder at that place.
func Rename(list []wire.Folder, from, to string) []wire.Folder {
	now := Clone(list)
	for _, f := range list {
		if IsOnly(&f) && Within(from, f.Path) {
			shutIn(now, f.Path)
		}
	}
	for i := range now {
		now[i].Path = Rebase(from, to, now[i].Path)
	}
	return now
}

// shutByItself reports whether a folder with rules of its own that is away from GitHub
// counts as closed by itself. Then it stays closed at a new place, always. Only one that
// was closed by nothing but the folder around it opens there.
//
// LocalAround says which one it is, but not for sure: if a person unlinked a folder itself,
// and its rules were taken away and given back since, it looks the same as one that nobody
// unlinked. So until the owner of Workmate decides about that, each of them counts as closed
// by itself. To go by LocalAround instead, this gives !f.LocalAround.
func shutByItself(*wire.Folder) bool { return true }

// A Row is one thing that is something else for a folder at its new place. It is written as
// the change that would do it, with To as what it is then.
type Row struct {
	wire.Change
	Was  string `json:"was"`
	More bool   `json:"more,omitempty"` // somebody gets more by it
}

// Move gives the rules after a folder got a place in another linked folder, and what is
// something else there, for the folder and for each one in it with rules of its own. It does
// not do anything. The list has to be one of Fill.
//
// What a person set in a folder goes along as it is. The rest follows the new place, or with
// keep the folder gets rules of its own that say what counted until now. Nothing goes to
// GitHub from an unlinked place, and what was open for one repository closes.
//
// Fill gives a folder no models, no choice about the VPN and no lasting yeses, so those of a
// folder with rules of its own are its own, as when the rules around it change.
func Move(list []wire.Folder, from, to string, keep bool, s Setting) (now []wire.Folder, rows []Row, err error) {
	return move(list, from, to, keep, s, shutByItself)
}

func move(list []wire.Folder, from, to string, keep bool, s Setting, itself func(*wire.Folder) bool) (now []wire.Folder, rows []Row, err error) {
	in := func(f wire.Folder) bool { return Within(from, f.Path) }
	rest := slices.DeleteFunc(slices.Clone(list), in)
	up, place := Around(rest, from), Around(rest, to)
	own := slices.ContainsFunc(list, func(f wire.Folder) bool { return in(f) && Within(f.Path, from) })
	switch {
	case up == nil && !own:
		return nil, nil, errors.New("this folder is not linked: " + from)
	case Within(from, to) && !Within(to, from):
		return nil, nil, errors.New("a folder cannot go into itself")
	case place == nil:
		return nil, nil, errors.New("the new place is not in a linked folder: " + to)
	case slices.ContainsFunc(list, func(f wire.Folder) bool { return in(f) && f.Root }):
		return nil, nil, errors.New("the work folder stays where it is")
	case slices.ContainsFunc(rest, func(f wire.Folder) bool { return Within(to, f.Path) }):
		return nil, nil, errors.New("there are rules for the new place already: " + to)
	}

	old := Clone(list)
	if keep {
		if !own {
			f := Clone([]wire.Folder{*up})[0]
			f.Path, f.Root, f.LocalAround, f.Repos, f.Set = from, false, up.Local && up.OnlyFor == "", nil, nil
			delete(f.Always, "") // that counts in every folder already
			old = append(old, f)
		}
		hold(old, from, s)
	}
	now = Rename(old, from, to)
	if !keep {
		follows(old, now, from, place, s)
	}
	for _, f := range inward(now) {
		switch {
		case !Within(to, f.Path):
		case Held(place):
			if !f.Local {
				f.Local, f.LocalAround = true, f.OnlyFor == "" // see shutIn
			}
		case keep:
			f.LocalAround = false // the place would let it go, and a person keeps it here
		case f.Local && f.OnlyFor == "" && !itself(f) && !Held(Outer(now, f.Path)):
			f.Local, f.LocalAround = false, false
			for id := range f.Always { // nobody was asked about those here
				f.Always[id] = slices.DeleteFunc(f.Always[id], sleeps)
			}
		}
	}
	now = Fill(now, s)
	if !own && !keep && (up.OnlyFor != "" || IsOnly(place)) {
		// Being open for one repository never comes along, also not from the folder around it.
		now = Shut(now, to, s)
		f := Find(now, to)
		f.OnlyFor = cmp.Or(up.OnlyFor, f.OnlyFor)
	}

	rows = []Row{}
	if !own {
		rows = differs(list, now, from, to, up, Around(now, to))
	}
	at := []int{} // Rename and Fill leave the order as it is
	for i := range list {
		if in(list[i]) {
			at = append(at, i)
		}
	}
	slices.SortStableFunc(at, func(i, j int) int { return strings.Compare(now[i].Path, now[j].Path) })
	for _, i := range at {
		rows = append(rows, differs(list, now, list[i].Path, now[i].Path, &list[i], &now[i])...)
	}
	return now, rows, nil
}

// outside reports whether something in a folder does not come from that folder or from one
// around it that moves along, and gives where it does come from, if a person set it at all.
func outside(list []wire.Folder, f *wire.Folder, from, account, what string) (src *wire.Folder, yes bool) {
	src = RuleOf(list, f, account, what)
	return src, src == nil || !Within(from, src.Path)
}

// hold makes all that counts in a folder that moves, and in those in it, a rule of its own.
func hold(list []wire.Folder, from string, s Setting) {
	for _, f := range slices.Backward(inward(list)) { // the inner ones first: they look at the outer ones
		if !Within(from, f.Path) {
			continue
		}
		for id := range s.Accounts {
			if _, in := f.Who[id]; !in {
				delete(f.Models, id) // without a rule for the account those do not count
			}
			for _, what := range marks {
				if _, yes := outside(list, f, from, id, what); yes {
					set(f, id, what, level(f, id, what))
					mark(f, id, what)
				}
			}
			f.Who[id] = tidy(f.Who[id])
		}
		if _, yes := outside(list, f, from, "", wire.Place); yes {
			markPlace(f)
		}
		if src, yes := outside(list, f, from, "", wire.Others); yes && src != nil {
			mark(f, "", wire.Others)
		}
	}
}

// follows gives the folders that moved what the new place has, where they had it from the
// folders around the old one. Fill does not do all of that before a person confirmed the
// setting. Which models a yes is for goes with that yes, unless it was given here.
func follows(old, now []wire.Folder, from string, place *wire.Folder, s Setting) {
	up := Around(slices.DeleteFunc(slices.Clone(old), func(f wire.Folder) bool { return Within(from, f.Path) }), from)
	comes := func(f *wire.Folder, account, what string) bool {
		src, yes := outside(old, f, from, account, what)
		return yes && (src != nil || RuleOf(now, place, account, what) != nil)
	}
	for i := range old {
		was, f := &old[i], &now[i]
		if !Within(from, was.Path) {
			continue
		}
		if comes(was, "", wire.Place) {
			f.Sandbox, f.Direct = place.Sandbox, place.Direct
		}
		for id := range s.Accounts {
			for _, what := range marks { // auto is the last, because it goes by the others
				if !comes(was, id, what) {
					continue
				}
				to := level(place, id, what)
				if what == wire.Auto && asks(f, id) {
					to = wire.No
				}
				set(f, id, what, to)
				f.Who[id] = tidy(f.Who[id])
				if what != wire.Who {
					continue
				}
				if had := f.Known[id]; len(had) == 0 || up != nil && slices.Equal(had, up.Known[id]) {
					if delete(f.Known, id); len(place.Known[id]) > 0 {
						if f.Known == nil {
							f.Known = map[string][]string{}
						}
						f.Known[id] = slices.Clone(place.Known[id])
					}
				}
			}
		}
	}
}

// gains reports whether a level is more than another one.
func gains(was, now string) bool { return Least(was, now) != now }

// differs gives the rows for one folder. With was and f, the rules that counted there and
// that count now, More is what Wider finds. Wider does not look at two things: the
// repositories that come from a folder around it, and whether a later account may come.
func differs(old, now []wire.Folder, from, to string, was, f *wire.Folder) (out []Row) {
	add := func(c wire.Change, a, b string, more bool) {
		if a != b || more {
			c.Folder, c.To = to, b
			out = append(out, Row{c, a, more})
		}
	}
	opens := was.Local && !f.Local
	repo := ""
	if was.OnlyFor != "" && !was.Local {
		repo = was.OnlyFor
	}
	add(wire.Change{What: wire.Local, Repo: repo}, yesNo(was.Local), yesNo(f.Local), opens || loosens(*was, *f))
	if opens {
		// What was approved for good about the main branch counts in every folder that can push.
		lands := []string{}
		for _, g := range now {
			for _, k := range g.Always[""] {
				if strings.HasPrefix(k, kinds.Land) && !holds(lands, k) {
					lands = append(lands, k)
				}
			}
		}
		for _, k := range lands {
			add(wire.Change{What: wire.Always, Allow: k}, wire.No, wire.Yes, true)
		}
	}
	add(wire.Change{What: wire.Sandbox}, yesNo(was.Sandbox), yesNo(f.Sandbox), was.Sandbox && !f.Sandbox)
	add(wire.Change{What: wire.Direct}, yesNo(was.Direct), yesNo(f.Direct), f.Direct && !was.Direct)
	add(wire.Change{What: wire.VPN}, yesNo(!was.NoVPN), yesNo(!f.NoVPN), f.NoVPN && !was.NoVPN)
	had, has := gives(old, from), gives(now, to)
	for _, r := range had {
		if !holds(has, r) {
			add(wire.Change{What: wire.Repo, Repo: r}, wire.Yes, wire.No, false)
		}
	}
	for _, r := range has {
		if !holds(had, r) {
			add(wire.Change{What: wire.Repo, Repo: r}, wire.No, wire.Yes, true)
		}
	}
	a, b := RuleOf(old, was, "", wire.Others) != nil, RuleOf(now, f, "", wire.Others) != nil
	add(wire.Change{What: wire.Others}, yesNo(a), yesNo(b), a && !b)

	ids := map[string]bool{}
	for _, x := range []*wire.Folder{was, f} {
		for id := range x.Who {
			ids[id] = true
		}
		for id := range x.Always {
			ids[id] = true
		}
	}
	delete(ids, "")
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		whoWorks(was, f, id, add)
		x, y := Of(was, id), Of(f, id)
		for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push, wire.Desk} {
			a, b := *field(&x, what), *field(&y, what)
			a, b = Least(a, a), Least(b, b) // what is not a level counts as no
			if what == wire.Push && opens && b == wire.Yes && Ever(f, id) {
				a = wire.No // nothing went until now
			}
			add(wire.Change{Account: id, What: what}, a, b, gains(a, b))
		}
		a, b := auto(was, id), auto(f, id)
		add(wire.Change{Account: id, What: wire.Auto}, a, b, gains(a, b))
		for _, k := range slices.Compact(slices.Sorted(slices.Values(slices.Concat(was.Always[id], f.Always[id])))) {
			if k != kinds.Auto {
				a, b := slices.Contains(was.Always[id], k) && !(opens && sleeps(k)), slices.Contains(f.Always[id], k)
				add(wire.Change{Account: id, What: wire.Always, Allow: k}, yesNo(a), yesNo(b), b && !a)
			}
		}
	}
	return out
}

// whoWorks gives the rows about who may work in a folder: one for the account, and one for
// each model where that is something else. A model that is not known, or that comes later,
// goes by the account.
func whoWorks(was, f *wire.Folder, id string, add func(c wire.Change, a, b string, more bool)) {
	levels := func(model string) (a, b string) { return Level(was, id, model), Level(f, id, model) }
	a, b := levels("a model that does not exist yet")
	x, y := levels("")
	more := gains(a, b) || gains(x, y)
	if a == b {
		a, b = x, y
	}
	add(wire.Change{Account: id, What: wire.Who}, a, b, more)
	names := map[string]bool{}
	for _, g := range []*wire.Folder{was, f} {
		for m := range g.Models[id] {
			names[m] = true
		}
		for _, m := range g.Known[id] {
			names[m] = true
		}
	}
	for _, m := range slices.Sorted(maps.Keys(names)) {
		if x, y := levels(m); x != a || y != b {
			add(wire.Change{Account: id, Model: m, What: wire.Who}, x, y, gains(x, y))
		}
	}
}

// auto is yes if commands of an account go on in a folder without a question, and ask if
// they would, but for a right there that still asks.
func auto(f *wire.Folder, account string) string {
	switch {
	case GoesOn(f, account):
		return wire.Yes
	case slices.Contains(f.Always[account], kinds.Auto):
		return wire.Asks
	}
	return wire.No
}

// gives names the repositories that sessions in a folder get: its own, or else those of the
// nearest folder around it that has any.
func gives(list []wire.Folder, path string) []string {
	list = slices.DeleteFunc(slices.Clone(list), func(f wire.Folder) bool { return len(f.Repos) == 0 })
	if f := Around(list, path); f != nil {
		return f.Repos
	}
	return nil
}

// holds reports whether a list has a name of something on GitHub, where capitals say nothing.
func holds(list []string, name string) bool {
	return slices.ContainsFunc(list, func(x string) bool { return strings.EqualFold(x, name) })
}
