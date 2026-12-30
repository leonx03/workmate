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

	// What the new place says of it, where a rule of the folder itself goes on and gives more
	// than that. Then there is a row also if nothing changes.
	Place string `json:"place,omitempty"`

	Unknown bool `json:"unknown,omitempty"` // about a model of the account of which nobody knows the name
	Later   bool `json:"later,omitempty"`   // about an account that comes later, so without an Account
}

// Reads is the What of a row about an own model: whether it reads the folder without a
// question from a folder around it. It does so too where it asks and nobody set that. With a
// Repo, a row about Push is about the copy that a session gets of that repository.
const Reads = "read"

// Move gives the rules after a folder got a place in another linked folder, and what is
// something else there, for the folder and for each one in it with rules of its own. It does
// not do anything. The list has to be one of Fill.
//
// What a person set in a folder goes along as it is. The rest follows the new place, or with
// keep the folder gets rules of its own that say what counted until now. Nothing goes to
// GitHub from an unlinked place, and what was open for one repository closes.
//
// Fill gives a folder no models, no choice about the VPN and no lasting yeses, so those of a
// folder with rules of its own are its own, as when the rules around it change. Where that is
// more than the new place gives, Row.Place says so.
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

	later := s
	if later.Accounts = maps.Clone(s.Accounts); later.Accounts == nil {
		later.Accounts = map[string]bool{}
	}
	later.Accounts[comes] = false
	d := differ{old: Fill(list, later), now: Fill(now, later), accounts: s.Accounts}
	if !keep {
		d.place = Around(now, place.Path)
	}
	if !own {
		d.folder(from, to, Around(d.old, from), Around(d.now, to))
	}
	at := []int{} // Rename and Fill leave the order as it is
	for i := range list {
		if in(list[i]) {
			at = append(at, i)
		}
	}
	slices.SortStableFunc(at, func(i, j int) int { return strings.Compare(now[i].Path, now[j].Path) })
	for _, i := range at {
		d.folder(list[i].Path, now[i].Path, &d.old[i], &d.now[i])
	}
	return now, append([]Row{}, d.rows...), nil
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

// comes is an account that comes later. It is in the lists that a differ looks at, to know
// what it would get.
const comes = "\x00later"

// A differ writes the table: what is something else in the folders that moved.
type differ struct {
	old, now []wire.Folder
	place    *wire.Folder // the folder that they follow now; none with keep
	accounts map[string]bool
	rows     []Row
}

// add writes a row, if there is something to say.
func (d *differ) add(r Row) {
	if r.Was != r.To || r.More || r.Place != "" {
		d.rows = append(d.rows, r)
	}
}

// more gives what the new place says, if the folder has more than that.
func (d *differ) more(is string, says func(place *wire.Folder) string) string {
	if d.place != nil {
		if x := says(d.place); gains(x, is) {
			return x
		}
	}
	return ""
}

// folder writes the rows for one folder. With was and f, the rules that counted there and
// that count now, all that Wider finds is More. Wider does not look at the repositories of a
// folder around it, at what an own model reads, and at whether a later account may come.
func (d *differ) folder(from, to string, was, f *wire.Folder) {
	add := func(c wire.Change, a, b string, more bool, place string) {
		c.Folder, c.To = to, b
		d.add(Row{Change: c, Was: a, More: more, Place: place})
	}
	opens := was.Local && !f.Local
	repo := ""
	if was.OnlyFor != "" && !was.Local {
		repo = was.OnlyFor
	}
	add(wire.Change{What: wire.Local, Repo: repo}, yesNo(was.Local), yesNo(f.Local), opens || loosens(*was, *f), "")
	if opens {
		// What was approved for good about the main branch counts in every folder that can push.
		lands := []string{}
		for _, g := range d.now {
			for _, k := range g.Always[""] {
				if strings.HasPrefix(k, kinds.Land) && !holds(lands, k) {
					lands = append(lands, k)
				}
			}
		}
		for _, k := range lands {
			add(wire.Change{What: wire.Always, Allow: k}, wire.No, wire.Yes, true, "")
		}
	}
	// Two of these three are more if they are off.
	place := ""
	if p := d.place; p != nil && p.Sandbox && !f.Sandbox {
		place = wire.Yes
	}
	add(wire.Change{What: wire.Sandbox}, yesNo(was.Sandbox), yesNo(f.Sandbox), was.Sandbox && !f.Sandbox, place)
	add(wire.Change{What: wire.Direct}, yesNo(was.Direct), yesNo(f.Direct), f.Direct && !was.Direct,
		d.more(yesNo(f.Direct), func(p *wire.Folder) string { return yesNo(p.Direct) }))
	place = ""
	if p := d.place; p != nil && f.NoVPN && !p.NoVPN {
		place = wire.Yes
	}
	add(wire.Change{What: wire.VPN}, yesNo(!was.NoVPN), yesNo(!f.NoVPN), f.NoVPN && !was.NoVPN, place)
	a, b := RuleOf(d.old, was, "", wire.Others) != nil, RuleOf(d.now, f, "", wire.Others) != nil
	add(wire.Change{What: wire.Others}, yesNo(a), yesNo(b), a && !b, "")

	ids := maps.Clone(d.accounts)
	if ids == nil {
		ids = map[string]bool{}
	}
	for _, x := range []*wire.Folder{was, f} {
		for id := range x.Who {
			ids[id] = ids[id]
		}
		for id := range x.Always {
			ids[id] = ids[id]
		}
	}
	delete(ids, "")
	delete(ids, comes)
	repos := slices.Concat(gives(d.old, from), gives(d.now, to))
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		d.works(to, was, f, id, ids[id])
		x, y := Of(was, id), Of(f, id)
		for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push, wire.Desk} {
			a, b := *field(&x, what), *field(&y, what)
			a, b = Least(a, a), Least(b, b) // what is not a level counts as no
			if what == wire.Push && opens && b == wire.Yes && Ever(f, id) {
				a = wire.No // nothing went until now
			}
			place := ""
			if Ever(f, id) && !(what == wire.Push && f.Local) {
				place = d.more(b, func(p *wire.Folder) string { l := level(p, id, what); return Least(l, l) })
			}
			add(wire.Change{Account: id, What: what}, a, b, gains(a, b), place)
		}
		a, b := auto(was, id), auto(f, id)
		place := ""
		if Ever(f, id) {
			place = d.more(b, func(p *wire.Folder) string { return auto(p, id) })
		}
		add(wire.Change{Account: id, What: wire.Auto}, a, b, gains(a, b), place)
		for _, k := range slices.Compact(slices.Sorted(slices.Values(slices.Concat(was.Always[id], f.Always[id])))) {
			if k != kinds.Auto {
				a, b, place := slices.Contains(was.Always[id], k), slices.Contains(f.Always[id], k), ""
				if b && opens && sleeps(k) {
					a = false // it did nothing until now
				}
				if Ever(f, id) && !(f.Local && sleeps(k)) {
					place = d.more(yesNo(b), func(p *wire.Folder) string { return yesNo(slices.Contains(p.Always[id], k)) })
				}
				add(wire.Change{Account: id, What: wire.Always, Allow: k}, yesNo(a), yesNo(b), b && !a, place)
			}
		}
		d.copies(from, to, id, repos)
	}
	d.copies(from, to, comes, repos)
}

// one is how something is for one model: before, now, and at the new place if that says less.
type one struct {
	was, now, place string
	more, say       bool // say is that it has a row, whatever is in it
	none            bool // there is nothing to say about this model here
}

func (x one) says() bool { return x.was != x.now || x.more || x.place != "" || x.say }

// perModel writes the rows of an account about one thing: one for the account, which is what
// a model gets that comes later, and one for each model that goes another way. So who reads
// only the row of the account is right about each model without a row of its own.
func (d *differ) perModel(c wire.Change, look func(model string) one) {
	row := func(x one, model string, unknown bool) {
		r := Row{Change: c, Was: x.was, More: x.more, Place: x.place, Unknown: unknown, Later: c.Account == comes}
		if r.Model, r.To = model, x.now; r.Later {
			r.Account = ""
		}
		d.rows = append(d.rows, r)
	}
	all := look("a model that does not exist yet")
	if all.says() {
		row(all, "", false)
	}
	names := map[string]bool{"": true} // empty is one of which nobody knows the name
	for _, list := range [][]wire.Folder{d.old, d.now} {
		for _, f := range list {
			for m := range f.Models[c.Account] {
				names[m] = true
			}
			for _, m := range f.Known[c.Account] {
				names[m] = true
			}
		}
	}
	for _, m := range slices.Sorted(maps.Keys(names)) {
		if x := look(m); x != all && !x.none && (x.says() || all.says() && x.now != all.now) {
			row(x, m, m == "")
		}
	}
}

// works writes who may work in a folder, and what an own model reads there. That last one
// has a row too if the level says that it reads less, and it goes on.
func (d *differ) works(to string, was, f *wire.Folder, id string, own bool) {
	d.perModel(wire.Change{Folder: to, Account: id, What: wire.Who}, func(m string) one {
		a, b := Reach(was, id, m), Reach(f, id, m)
		return one{was: a, now: b, more: gains(a, b), place: d.more(b, func(p *wire.Folder) string { return Reach(p, id, m) })}
	})
	if !own {
		return
	}
	d.perModel(wire.Change{Folder: to, Account: id, What: Reads}, func(m string) one {
		a, b := Level(was, id, m) == wire.Yes || JustAsks(d.old, was, id, m), Level(f, id, m) == wire.Yes || JustAsks(d.now, f, id, m)
		x, y := Reach(was, id, m), Reach(f, id, m) // as in the row above it
		return one{was: yesNo(a), now: yesNo(b), more: b && !a, say: b && x != y && y != wire.Yes}
	})
}

// copies writes which repositories sessions of an account get a copy of, and what they may
// push from there, also where another folder gives the same one.
func (d *differ) copies(from, to, id string, repos []string) {
	done := []string{}
	for _, r := range repos {
		if holds(done, r) {
			continue
		}
		done = append(done, r)
		c := wire.Change{Folder: to, Account: id, What: wire.Repo, Repo: r}
		d.perModel(c, func(m string) one {
			_, a := pushes(d.old, from, id, m, r)
			_, b := pushes(d.now, to, id, m, r)
			return one{was: yesNo(a), now: yesNo(b), more: b && !a}
		})
		c.What = wire.Push
		d.perModel(c, func(m string) one {
			a, _ := pushes(d.old, from, id, m, r)
			b, got := pushes(d.now, to, id, m, r)
			if !got { // the row about the copy says it
				return one{was: b, now: b, none: true}
			}
			return one{was: a, now: b, more: gains(a, b)}
		})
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
