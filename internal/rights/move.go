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
// So does one that a person unlinked itself, if its rules were taken away and given back
// since: it goes by the folder around it from then on. One that was closed before
// LocalAround was there counts as closed by itself.
func shutByItself(f *wire.Folder) bool { return !f.LocalAround }

// A Row is one thing that is something else for a folder at its new place. It is written as
// the change that would do it, with To as what it is then.
type Row struct {
	wire.Change
	Was string `json:"was"`

	// Somebody can do more by it from then on. Then Was is what they could do until now: no
	// for one that could not work there, or in a folder away from GitHub, whatever was
	// written there. It can be the same as To, if only Covers is new, or commands directly on
	// the computer that go on. A lasting yes is more also where auto mode does the same: it
	// stays.
	More bool `json:"more,omitempty"`

	// To says more than it does now. It counts in full once something else allows that: a
	// person lets the account in, links the folder again, or lets it change files or work
	// directly on the computer. So a person has to see this one too, also without More.
	Sleeps bool `json:"sleeps,omitempty"`

	// What the new place says of it, where a rule of the folder itself goes on and gives more
	// than that. Then there is a row also if nothing changes.
	Place string `json:"place,omitempty"`

	Unknown bool `json:"unknown,omitempty"` // about a model of the account of which nobody knows the name
	Later   bool `json:"later,omitempty"`   // about an account that comes later, so without an Account

	// With Local: the folder is away from GitHub and the one around it then is not, so a
	// person can link it again there. Then there is a row also if it was away from it before.
	Linkable bool `json:"linkable,omitempty"`

	// With Auto, for a folder that opens to GitHub: what auto mode does there from then on
	// without a question, such as issues and pulls. The words are those of package kinds.
	Covers []string `json:"covers,omitempty"`
}

// Reads is the What of a row about an own model: whether it reads the folder without a
// question from a folder around it. It does so too where it asks and nobody set that. With
// Later it is an own model that comes later. With a Repo, a row about Push is about the copy
// that a session gets of that repository.
//
// With an Account, a row about Direct, VPN or merging is about one that could not do that
// until now, where the folder itself stays the same. A model that may not work in the folder
// has a row that says so, and none about the rights there.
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
	// Being open for one repository never comes along, also not from the folder around it. So
	// a folder without rules of its own gets them, and closes.
	shuts := !own && !keep && (up.OnlyFor != "" || IsOnly(place))
	for _, f := range inward(now) {
		switch {
		case !Within(to, f.Path) || shuts:
		case Held(place):
			if !f.Local {
				f.Local, f.LocalAround = true, f.OnlyFor == "" // see shutIn
			}
		case keep:
			f.LocalAround = false // the place would let it go, and a person keeps it here
		case f.Local && f.OnlyFor == "" && !shutByItself(f) && !Held(Outer(now, f.Path)):
			f.Local, f.LocalAround = false, false
			for id := range f.Always { // nobody was asked about those here
				f.Always[id] = slices.DeleteFunc(f.Always[id], sleeps)
			}
		}
	}
	if !shuts {
		now = Fill(now, s)
	} else {
		now = Shut(now, to, s)
		f := Find(now, to)
		f.OnlyFor = cmp.Or(up.OnlyFor, f.OnlyFor)
	}

	more := s
	if more.Accounts = maps.Clone(s.Accounts); more.Accounts == nil {
		more.Accounts = map[string]bool{}
	}
	more.Accounts[comes] = false
	d := differ{old: Fill(list, more), now: Fill(now, more), accounts: s.Accounts}
	if !keep {
		d.place = Around(d.now, place.Path)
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
	place    *wire.Folder // the folder around the new place, if they follow it; none with keep
	accounts map[string]bool
	rows     []Row
}

// add writes a row, if there is something to say.
func (d *differ) add(r Row) {
	if r.Was != r.To || r.More || r.Place != "" || r.Linkable {
		d.put(r)
	}
}

func (d *differ) put(r Row) {
	if r.Account == comes {
		r.Account, r.Later = "", true
	}
	d.rows = append(d.rows, r)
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

// atGitHub are the kinds that do nothing in a folder away from GitHub, and that auto mode
// covers in one that is not.
var atGitHub = []string{kinds.Issues, kinds.Pulls, kinds.Comments, kinds.Labels, kinds.People}

// folder writes the rows for one folder, with was and f as the rules that counted there and
// that count now. More goes by what somebody can do then. So it is narrower than Wider where
// nobody gets anything, and wider where something that was written there begins to count.
func (d *differ) folder(from, to string, was, f *wire.Folder) {
	ids := map[string]bool{comes: false}
	maps.Copy(ids, d.accounts)
	for _, x := range []*wire.Folder{was, f} {
		for id := range x.Who {
			ids[id] = ids[id]
		}
		for id := range x.Always {
			ids[id] = ids[id]
		}
	}
	delete(ids, "")
	some := false // whether anybody can work here
	for id := range ids {
		some = some || Ever(f, id)
	}
	opens := was.Local && !f.Local
	repo := ""
	if was.OnlyFor != "" && !was.Local {
		repo = was.OnlyFor
	}
	d.add(Row{Change: wire.Change{Folder: to, What: wire.Local, Repo: repo, To: yesNo(f.Local)}, Was: yesNo(was.Local),
		More: opens || loosens(*was, *f), Linkable: f.Local && !Held(Outer(d.now, to))})
	// What was approved for good about the main branch counts in every folder that can push.
	lands := []string{}
	for _, g := range d.now {
		for _, k := range g.Always[""] {
			if repo, ok := strings.CutPrefix(k, kinds.Land); ok && !holds(lands, repo) {
				lands = append(lands, repo)
			}
		}
	}
	if opens {
		for _, repo := range lands {
			sends := false
			for id := range ids {
				sends = sends || slices.ContainsFunc(d.models(id), func(m string) bool { return merges(d.now, to, f, id, m, repo) })
			}
			d.add(Row{Change: wire.Change{Folder: to, What: wire.Always, Allow: kinds.Land + repo, To: wire.Yes}, Was: wire.No, More: sends, Sleeps: !sends})
		}
	}
	// A wall that is off, as it is written and as it counts. The sandbox and the VPN are more
	// if they are off.
	wall := func(what string, a, b, had, has, there bool, say func(bool) string) {
		r := Row{Change: wire.Change{Folder: to, What: what, To: say(b)}, Was: say(a), More: some && has && !had, Sleeps: b && !(some && has)}
		if r.More {
			r.Was = say(false)
		}
		if d.place != nil && b && !there {
			r.Place = say(false)
		}
		d.add(r)
	}
	on := func(off bool) string { return yesNo(!off) }
	p := cmp.Or(d.place, f)
	wall(wire.Sandbox, !was.Sandbox, !f.Sandbox, !was.Sandbox, !f.Sandbox, !p.Sandbox, on)
	wall(wire.Direct, was.Direct, f.Direct, was.Direct, f.Direct, p.Direct, yesNo)
	around, goes := was.NoVPN && was.Sandbox, f.NoVPN && f.Sandbox // there is no VPN without the sandbox
	wall(wire.VPN, was.NoVPN, f.NoVPN, around, goes, p.NoVPN, on)
	a, b := RuleOf(d.old, was, "", wire.Others) != nil, RuleOf(d.now, f, "", wire.Others) != nil
	d.add(Row{Change: wire.Change{Folder: to, What: wire.Others, To: yesNo(b)}, Was: yesNo(a), More: a && !b})

	repos := slices.Concat(gives(d.old, from), gives(d.now, to))
	delete(ids, comes)
	for _, id := range append(slices.Sorted(maps.Keys(ids)), comes) {
		if id != comes { // the row about Others says that
			d.works(to, was, f, id)
		}
		if ids[id] || id == comes {
			d.reads(from, to, was, f, id)
		}
		c := wire.Change{Folder: to, Account: id}
		if was.Direct && f.Direct { // else the row of the folder says it
			c.What = wire.Direct
			d.right(c, was, f, func(*wire.Folder) string { return wire.Yes }, nil)
		}
		if around && goes {
			c.What = wire.VPN
			d.perModel(c, func(m string) one {
				begins := Reach(was, id, m) == wire.No && Reach(f, id, m) != wire.No
				return one{was: yesNo(begins), now: wire.No, more: begins, gone: Reach(f, id, m) == wire.No}
			})
		}
		for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push, wire.Desk} {
			c.What = what
			d.right(c, was, f, func(g *wire.Folder) string { l := level(g, id, what); return Least(l, l) }, // what is not a level counts as no
				func(g *wire.Folder) string { return counts(g, id, what) })
		}
		c.What = wire.Auto
		d.perModel(c, func(m string) one {
			x := d.one(c, m, was, f, func(g *wire.Folder) string { return auto(g, id) }, func(g *wire.Folder) string { return yesNo(GoesOn(g, id)) })
			free := func(g *wire.Folder) bool { return g.Direct && Free(g, id) && Reach(g, id, m) != wire.No }
			x.covers = opens && GoesOn(f, id) && !x.gone
			x.more = x.more || x.covers || free(f) && !free(was)
			return x
		})
		c.What = wire.Always
		for _, k := range slices.Compact(slices.Sorted(slices.Values(slices.Concat(was.Always[id], f.Always[id])))) {
			if k != kinds.Auto {
				c.Allow = k
				d.perModel(c, func(m string) one {
					x := d.one(c, m, was, f, func(g *wire.Folder) string { return yesNo(slices.Contains(g.Always[id], k)) },
						func(g *wire.Folder) string { return yesNo(slices.Contains(g.Always[id], k) && serves(g, id, k)) })
					if x.place != "" && kinds.ByAuto(k) && GoesOn(d.place, id) {
						x.place = "" // auto mode there lets the same thing go on
					}
					return x
				})
			}
		}
		if !opens { // else the row of the folder says it
			for _, repo := range lands {
				c.Allow = kinds.Land + repo
				d.perModel(c, func(m string) one {
					a, b := merges(d.old, from, was, id, m, repo), merges(d.now, to, f, id, m, repo)
					return one{was: yesNo(a), now: yesNo(b), more: b && !a, none: a, gone: !b}
				})
			}
		}
		d.copies(from, to, id, repos)
	}
}

// counts gives what a right of an account does in a folder, for a model that may work there.
// Commands and pushing never get more than changing files, nothing goes to GitHub from a
// folder away from it, and the desktop is for who works directly on the computer.
func counts(f *wire.Folder, account, what string) string {
	l := level(f, account, what)
	switch {
	case what == wire.Push && f.Local || what == wire.Desk && !f.Direct:
		return wire.No
	case what == wire.Run || what == wire.Push:
		return Least(l, level(f, account, wire.Write))
	}
	return Least(l, l)
}

// serves reports whether a lasting yes can do something in a folder: what it is about is not
// on never there.
func serves(f *wire.Folder, account, k string) bool {
	about := func(kinds ...string) bool {
		return slices.ContainsFunc(kinds, func(p string) bool { return strings.HasPrefix(k, p) })
	}
	switch {
	case f.Local && sleeps(k):
		return false
	case k == kinds.Any || about(kinds.Run):
		return counts(f, account, wire.Run) != wire.No
	case k == kinds.Search || about(kinds.Site, kinds.Reach):
		return counts(f, account, wire.Net) != wire.No
	case k == kinds.Write || k == kinds.Back:
		return counts(f, account, wire.Write) != wire.No
	}
	return true
}

// merges reports whether a session in a folder can send something to the main branch of a
// repository, if that was approved for good: it pushes from the folder, or from its copy.
func merges(list []wire.Folder, path string, f *wire.Folder, account, model, repo string) bool {
	if Reach(f, account, model) == wire.No {
		return false
	}
	level, _ := pushes(list, path, account, model, repo)
	return level != wire.No || counts(f, account, wire.Push) != wire.No
}

// one is how something is for one model: before, now, and at the new place if that says less.
type one struct {
	was, now, place string
	more, sleeps    bool
	covers          bool // see Row.Covers
	say             bool // it has a row, whatever is in it
	none            bool // another row says it already
	gone            bool // the model may not work there, so it has no row
}

func (x one) says() bool { return !x.none && (x.was != x.now || x.more || x.place != "" || x.say) }

func (x one) same(y one) bool {
	return x.was == y.was && x.now == y.now && x.more == y.more && x.sleeps == y.sleeps && x.covers == y.covers && x.place == y.place
}

// right writes the rows of an account about one right, with what it says in a folder, and
// what that does for a model that may work there. Without does that is the same.
func (d *differ) right(c wire.Change, was, f *wire.Folder, says, does func(*wire.Folder) string) {
	if does == nil {
		does = says
	}
	d.perModel(c, func(m string) one { return d.one(c, m, was, f, says, does) })
}

func (d *differ) one(c wire.Change, model string, was, f *wire.Folder, says, does func(*wire.Folder) string) one {
	can := func(g *wire.Folder) string {
		if Reach(g, c.Account, model) == wire.No {
			return wire.No
		}
		return does(g)
	}
	had, has := can(was), can(f)
	x := one{was: says(was), now: says(f), more: gains(had, has), gone: Reach(f, c.Account, model) == wire.No}
	if x.sleeps = gains(has, x.now); x.more {
		x.was = had
	}
	if has != wire.No {
		x.place = d.more(x.now, says)
	}
	return x
}

// models gives the models of an account that a folder names, one of which nobody knows the
// name, and one that comes later.
func (d *differ) models(account string) []string {
	names := []string{}
	for _, list := range [][]wire.Folder{d.old, d.now} {
		for i := range list {
			names = append(names, modelsIn(account, &list[i])...)
		}
	}
	return slices.Compact(slices.Sorted(slices.Values(names)))
}

// perModel writes the rows of an account about one thing: one for the account, which is what
// a model gets that comes later, and one for each model that goes another way. So who reads
// only the row of the account is right about each model without a row of its own.
func (d *differ) perModel(c wire.Change, look func(model string) one) {
	row := func(x one, model string, unknown bool) {
		r := Row{Change: c, Was: x.was, More: x.more, Sleeps: x.sleeps, Place: x.place, Unknown: unknown}
		if r.Model, r.To = model, x.now; x.covers {
			for _, k := range atGitHub {
				r.Covers = append(r.Covers, strings.TrimSpace(k))
			}
		}
		d.put(r)
	}
	all := look(later)
	if all.says() {
		row(all, "", false)
	}
	for _, m := range d.models(c.Account) {
		if x := look(m); m != later && !x.gone && (all.says() && !x.same(all) || !all.says() && x.says()) {
			row(x, m, m == "") // empty is one of which nobody knows the name
		}
	}
}

// works writes who may work in a folder.
func (d *differ) works(to string, was, f *wire.Folder, id string) {
	d.perModel(wire.Change{Folder: to, Account: id, What: wire.Who}, func(m string) one {
		a, b := Reach(was, id, m), Reach(f, id, m)
		return one{was: a, now: b, more: gains(a, b), place: d.more(b, func(p *wire.Folder) string { return Reach(p, id, m) })}
	})
}

// reads writes what an own model reads in a folder. That has a row too if the level says that
// it reads less, and it goes on.
func (d *differ) reads(from, to string, was, f *wire.Folder, id string) {
	d.perModel(wire.Change{Folder: to, Account: id, What: Reads}, func(m string) one {
		a, b := readsIn(d.old, from, was, id, m), readsIn(d.now, to, f, id, m)
		x, y := Reach(was, id, m), Reach(f, id, m) // as in the row above it
		return one{was: yesNo(a), now: yesNo(b), more: b && !a, say: b && x != y && y != wire.Yes}
	})
}

// readsIn reports whether an own model reads a place without a question from a folder around
// it, with f as the rules that count there; see JustAsks. Where it asks, it has to be able to
// work in one of those folders, as in ReadsMore. A place without rules is in f itself.
func readsIn(list []wire.Folder, path string, f *wire.Folder, account, model string) bool {
	return Level(f, account, model) == wire.Yes || JustAsks(list, f, account, model) && (!Within(path, f.Path) ||
		slices.ContainsFunc(outward(list, f), func(g *wire.Folder) bool { return Reach(g, account, model) != wire.No }))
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
			return one{was: a, now: b, more: gains(a, b), none: !got} // then the row about the copy says it
		})
	}
}

// Unseen reports whether the table of a move says something that a person did not see, with
// the rows that were shown and those of now: a thing that was not there, or one that gives
// more than it said. It also does if a row is gone, so that nothing changes there, and a
// person had seen that somebody loses it. That something gives less than was shown is no
// reason.
//
// The rows are what the move itself changes. A rule of the folder that somebody changed in
// the meantime, and that goes along, is not in them.
func Unseen(shown, now []Row) bool {
	find := func(list []Row, r Row) *Row {
		i := slices.IndexFunc(list, func(x Row) bool {
			a, b := x.Change, r.Change
			a.To, b.To = "", ""
			return a == b && x.Unknown == r.Unknown && x.Later == r.Later
		})
		if i < 0 {
			return nil
		}
		return &list[i]
	}
	for _, r := range now {
		if was := find(shown, r); was == nil || exceeds(*was, r) {
			return true
		}
	}
	for _, r := range shown {
		if find(now, r) != nil {
			continue
		}
		all := r // what counts for a model without a row is in that of its account
		all.Model, all.Unknown = "", false
		is := find(now, all)
		if is == nil {
			is = &Row{Change: r.Change, Was: r.Was}
			is.To = r.Was
		}
		if exceeds(r, *is) {
			return true
		}
	}
	return false
}

// exceeds reports whether a row gives more than the same one that was shown, or says
// something that it did not.
func exceeds(shown, now Row) bool {
	a, b := shown.To, now.To
	if slices.Contains([]string{wire.Local, wire.Sandbox, wire.VPN, wire.Others}, now.What) {
		a, b = yesNo(a == wire.No), yesNo(b == wire.No) // these are more if they are off
	}
	return gains(a, b) || now.More && !shown.More || shown.Sleeps && !now.Sleeps && b != wire.No ||
		now.Place != "" && now.Place != shown.Place || now.Linkable && !shown.Linkable ||
		slices.ContainsFunc(now.Covers, func(k string) bool { return !slices.Contains(shown.Covers, k) })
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
