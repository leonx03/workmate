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

// Back gives the rules after a move is put back, and what is something else then, as Move does.
// was are the rules that the folder and those in it had themselves just before that move, by the
// place where it goes back to, and after those that they had just after it, by the place where
// it is now. The list has what counts now.
//
// What nobody changed since then is as it was before, and what a person did change stays. But
// what they made less is never more than it was before the move; see lessens. What they made
// more has More in the table, also if it is no more than at the present place; see since. All
// that follows the folder around it, follows the one around the old place, as that is now. With
// none around it, the folder is the outermost one again.
//
// For GitHub each is closed that was closed before, and that a person closed since. What was
// open for one repository never comes back.
func Back(list, was, after []wire.Folder, from, to string, s Setting) (now []wire.Folder, t Table, err error) {
	if now, err = goesBack(list, was, after, from, to, s); err != nil {
		return nil, t, err
	}
	in := func(f wire.Folder) bool { return Within(from, f.Path) }
	rest := slices.DeleteFunc(slices.Clone(list), in)
	place := Around(rest, to)

	// The same if nobody had changed the folder since the move: before it goes back, and after that.
	still := Fill(append(slices.Clone(rest), after...), s)
	same, err := goesBack(still, was, after, from, to, s)
	if err != nil { // then only a person's own rules link it there, and it was not
		still, same, err = nil, nil, nil
	}
	for _, path := range pathsIn(now, to) {
		f, n, a := Find(now, path), ruleAt(list, Rebase(to, from, path)), Around(still, Rebase(to, from, path))
		if b := Around(same, path); n != nil && a != nil && b != nil && lessens(f, n, a, b, ruleAt(was, path)) {
			now = Fill(now, s) // those in it can follow it
		}
	}

	d := newDiffer(list, now, s)
	since := newDiffer(same, now, s)
	if place != nil {
		d.place = Around(d.now, place.Path)
	}
	at := []string{to}
	for _, f := range slices.Concat(now, list) {
		p := Rebase(from, to, f.Path)
		if (in(f) || Within(to, f.Path)) && !slices.ContainsFunc(at, func(x string) bool { return small(x) == small(p) }) {
			at = append(at, p)
		}
	}
	slices.Sort(at)
	for _, p := range at {
		here := Rebase(to, from, p)
		d.folder(here, p, Around(d.old, here), Around(d.now, p))
		if old := Around(since.old, p); old != nil {
			since.folder(p, p, old, Around(since.now, p))
		}
	}
	rows := withSince(append([]Row{}, d.rows...), since.rows)
	if place != nil && !s.Chosen {
		for _, p := range pathsIn(now, to) {
			rows = withBehind(rows, now, Find(now, p), Around(now, place.Path), Around(list, Rebase(to, from, p)), s)
		}
	}
	return now, Table{rows, d.counts}, nil
}

// sinceText is what a row says of something that a person allowed since the move.
const sinceText = "A person allowed this after the move. Where the folder goes back to, it was less."

// behindText is what a row says where the folder does not follow the one around it, though no rule says so.
const behindText = "The folder around it allows more. This stays as it was before the move, because nobody set it here."

// withSince adds to the rows of a table what is more by what a person changed since the move. That is so
// too where the present place gives the same, so that there is no row, or none that says it.
func withSince(rows, since []Row) []Row {
	for _, r := range since {
		if !r.More {
			continue
		}
		i := slices.IndexFunc(rows, func(x Row) bool {
			a, b := x.Change, r.Change
			a.To, b.To = "", ""
			return a == b && x.Unknown == r.Unknown && x.Later == r.Later
		})
		if i < 0 {
			r.Text, r.Place = cmp.Or(r.Text, sinceText), ""
			rows = append(rows, r)
		} else if x := &rows[i]; !x.More {
			x.More, x.Text = true, cmp.Or(x.Text, sinceText)
		}
	}
	return rows
}

// withBehind adds where a folder has less than the one around the old place, and no rule says so. Before a
// person confirmed the setup such a folder does not follow; see Fill and follows. Nobody can tell there
// whether one that never moved would have followed by now, and following could give more than that one has.
func withBehind(rows []Row, now []wire.Folder, f, up, was *wire.Folder, s Setting) []Row {
	add := func(account, what, had, to string) {
		c := wire.Change{Folder: f.Path, Account: account, What: what, To: to}
		i := slices.IndexFunc(rows, func(r Row) bool { return r.Change == c && !r.Unknown && !r.Later })
		if i < 0 {
			rows = append(rows, Row{Change: c, Was: had, Text: behindText})
		} else if x := &rows[i]; !x.More {
			x.Text = cmp.Or(x.Text, behindText)
		}
	}
	if RuleOf(now, f, "", wire.Place) == nil && up.Direct && !f.Direct {
		add("", wire.Direct, yesNo(was.Direct), wire.No)
	}
	for _, id := range slices.Sorted(maps.Keys(s.Accounts)) {
		for _, what := range marks {
			if what == wire.Auto && asks(f, id) || RuleOf(now, f, id, what) != nil || !gains(level(f, id, what), level(up, id, what)) {
				continue
			}
			add(id, what, level(was, id, what), level(f, id, what))
		}
	}
	return rows
}

// pathsIn gives the places of the rules in a folder, each after those around it.
func pathsIn(list []wire.Folder, path string) (out []string) {
	for _, f := range inward(list) {
		if Within(path, f.Path) {
			out = append(out, f.Path)
		}
	}
	return out
}

// lessens takes from a folder that goes back what a person made less since the move, where the old place
// gives more than they left: the least of what it is now, what it would be there without that change, and
// what it was before the move, counts. n is how it is now, a how it would be at the same place if nobody
// had changed it, b that at the old place, and w its own rules before the move, or none. What a person
// made more stays. It reports whether it took something.
func lessens(f, n, a, b, w *wire.Folder) (took bool) {
	had := []*wire.Folder{n, b}
	if w != nil {
		had = append(had, w)
	}
	ids := map[string]bool{}
	for _, x := range append([]*wire.Folder{f, a}, had...) {
		for _, keys := range [][]string{slices.Collect(maps.Keys(x.Who)), slices.Collect(maps.Keys(x.Models)), slices.Collect(maps.Keys(x.Always))} {
			for _, id := range keys {
				ids[id] = true
			}
		}
	}
	delete(ids, "")
	for id := range ids {
		for _, what := range marks {
			if falls(level(n, id, what), level(a, id, what)) {
				continue
			}
			from := []*wire.Folder{b} // also if a person said that it stays as it was there
			if falls(level(a, id, what), level(n, id, what)) {
				from = had
			}
			to := level(f, id, what)
			for _, x := range from {
				to = Least(to, level(x, id, what))
			}
			if falls(level(f, id, what), to) {
				set(f, id, what, to)
				mark(f, id, what)
				took = true
			}
		}
		// A right that goes from ask to no is no question any more; see Hold. That lets no commands go on.
		if GoesOn(f, id) && !GoesOn(b, id) && (GoesOn(a, id) || !GoesOn(n, id)) {
			set(f, id, wire.Auto, wire.No)
			mark(f, id, wire.Auto)
			took = true
		}
		// These follow nothing, so they came along if a person gave the folder rules since. What nobody made
		// more is no more than it would be there.
		if l := len(f.Always[id]); l > 0 {
			f.Always[id] = slices.DeleteFunc(f.Always[id], func(k string) bool {
				return k != kinds.Auto && slices.Contains(a.Always[id], k) && !slices.Contains(b.Always[id], k)
			})
			took = took || len(f.Always[id]) < l
		}
		for _, m := range modelsIn(id, append([]*wire.Folder{f, a}, had...)...) {
			if falls(Level(n, id, m), Level(a, id, m)) {
				continue
			}
			from := []*wire.Folder{b}
			if falls(Level(a, id, m), Level(n, id, m)) {
				from = had
			}
			for _, x := range from {
				took = asModel(f, x, id, m) || took
			}
		}
	}
	if f.NoVPN && !b.NoVPN && (!n.NoVPN || a.NoVPN) {
		f.NoVPN, took = false, true
	}
	direct, sandbox := f.Direct, f.Sandbox
	if !n.Direct || a.Direct {
		direct = direct && b.Direct && (n.Direct || !a.Direct || w == nil || w.Direct)
	}
	if n.Sandbox || !a.Sandbox {
		sandbox = sandbox || b.Sandbox || n.Sandbox && !a.Sandbox
	}
	if sandbox = sandbox || !direct; direct != f.Direct || sandbox != f.Sandbox {
		f.Direct, f.Sandbox, took = direct, sandbox, true
		markPlace(f)
	}
	return took
}

// asModel gives a model of an account no more in a folder than it has in another one. An ask that
// is set there comes along too, as one that nobody set lets an own model read; see JustAsks.
func asModel(f, as *wire.Folder, account, model string) bool {
	to := Level(as, account, model)
	_, theirs := as.Models[account][model]
	_, mine := f.Models[account][model]
	less := falls(Level(f, account, model), to)
	if !less && (!theirs || mine || to != wire.Asks) {
		return false
	}
	if _, in := f.Who[account]; !in { // without a rule for the account none for a model counts
		f.Who[account] = tidy(Of(f, account))
	}
	if f.Models[account] == nil {
		f.Models[account] = map[string]string{}
	}
	switch model {
	case "": // it can be any of those that have a rule of their own there
		for m, l := range as.Models[account] {
			f.Models[account][m] = Least(l, Level(f, account, m))
		}
	case later:
	default:
		f.Models[account][model] = to
	}
	if known := as.Known[account]; less && len(known) > 0 && model != "" {
		if had := f.Known[account]; len(had) > 0 {
			known = slices.DeleteFunc(slices.Clone(had), func(m string) bool { return !slices.Contains(known, m) })
		}
		if len(known) == 0 { // an empty list would be all of them
			set(f, account, wire.Who, Least(to, level(f, account, wire.Who)))
			mark(f, account, wire.Who)
		} else {
			if f.Known == nil {
				f.Known = map[string][]string{}
			}
			f.Known[account] = slices.Clone(known)
		}
	}
	return true
}

// goesBack gives only the rules, with what a person changed as they left it.
func goesBack(list, was, after []wire.Folder, from, to string, s Setting) (now []wire.Folder, err error) {
	in := func(f wire.Folder) bool { return Within(from, f.Path) }
	rest := slices.DeleteFunc(slices.Clone(list), in)
	place := Around(rest, to)
	switch {
	case Around(list, from) == nil:
		return nil, errors.New("this folder is not linked: " + from)
	case Within(from, to) && !Within(to, from):
		return nil, errors.New("a folder cannot go into itself")
	case slices.ContainsFunc(list, func(f wire.Folder) bool { return in(f) && f.Root }):
		return nil, errors.New("the work folder stays where it is")
	case slices.ContainsFunc(rest, func(f wire.Folder) bool { return Within(to, f.Path) }):
		return nil, errors.New("there are rules for the old place already: " + to)
	}

	// The rules that go along, first as if they were at the present place.
	old, shut, before := Clone(rest), map[string]closing{}, map[string]bool{}
	for _, f := range list {
		if !in(f) {
			continue
		}
		w, a := ruleAt(was, Rebase(from, to, f.Path)), ruleAt(after, f.Path)
		if x, c := since(w, a, &f, place); x != nil {
			x.Path, before[f.Path] = f.Path, w != nil
			old = append(old, *x)
			shut[Rebase(from, to, f.Path)] = c
		}
	}
	own := Around(old, from) != nil && Within(from, Around(old, from).Path)
	if place == nil && !own {
		return nil, errors.New("the old place is not in a linked folder any more: " + to)
	}
	now = Rename(old, from, to)
	if place != nil {
		follows(old, now, from, place, s, before)
	}
	shuts := !own && IsOnly(place) // as in Move
	for _, f := range inward(now) {
		c, mine := shut[f.Path]
		if !mine {
			continue
		}
		held := Held(Outer(now, f.Path))
		f.Local, f.LocalAround = c.shut || held || shuts, held && f.OnlyFor == "" && (!c.shut || c.around)
		if c.wakes && !f.Local {
			for id := range f.Always { // nobody was asked about those here
				f.Always[id] = slices.DeleteFunc(f.Always[id], sleeps)
			}
		}
	}
	if shuts {
		return Shut(now, to, s), nil
	}
	return Fill(now, s), nil
}

func ruleAt(list []wire.Folder, path string) *wire.Folder {
	if f := Find(list, path); f != nil {
		return f
	}
	for i := range list {
		if small(list[i].Path) == small(path) {
			return &list[i]
		}
	}
	return nil
}

// closing is what there is to say about GitHub for a folder that goes back.
type closing struct {
	shut   bool // whatever counts around it
	around bool // and that was done to the folder around it
	wakes  bool // it opens because of its new place, so what slept in it does not come along
}

// since gives the own rules of a folder that goes back: w are those of before the move, a those
// just after it, and n those of now. Each can be none, but not n.
func since(w, a, n, place *wire.Folder) (*wire.Folder, closing) {
	one := func(f *wire.Folder) *wire.Folder { return &Clone([]wire.Folder{*f})[0] }
	if a == nil { // a person gave it these since
		by := shutByItself(n) || n.OnlyFor != ""
		return one(n), closing{shut: n.Local && by || n.OnlyFor != "", wakes: n.Local && !by}
	}
	c := closing{}
	changed := n.Local != a.Local || n.LocalAround != a.LocalAround || !strings.EqualFold(n.OnlyFor, a.OnlyFor)
	switch {
	case changed:
		c.shut = n.Local || n.OnlyFor != ""
	case w != nil:
		c = closing{shut: w.Local || w.OnlyFor != "", around: w.Local && w.LocalAround}
	}

	var r *wire.Folder
	if w != nil {
		r = one(w)
	} else if place != nil { // it only got rules by the move, so what nobody changed follows again
		r = one(place)
		r.Root, r.Local, r.LocalAround, r.OnlyFor, r.Repos, r.Set = false, false, false, "", nil, nil
		delete(r.Always, "") // that counts in every folder already
	} else {
		return nil, c
	}
	if changed {
		r.OnlyFor = n.OnlyFor
	}
	takes := func(f *wire.Folder, account, what string) {
		if Marked(n, account, what) {
			mark(f, account, what)
		} else {
			unmark(f, account, what)
		}
	}
	if x := Marked(n, "", wire.Place); x != Marked(a, "", wire.Place) || x && (n.Sandbox != a.Sandbox || n.Direct != a.Direct) {
		if changed = true; x {
			r.Sandbox, r.Direct = n.Sandbox, n.Direct
			markPlace(r)
		} else {
			unplace(r)
		}
	}
	if Marked(n, "", wire.Others) != Marked(a, "", wire.Others) {
		changed = true
		takes(r, "", wire.Others)
	}
	if n.NoVPN != a.NoVPN {
		changed, r.NoVPN = true, n.NoVPN
	}
	if !slices.Equal(n.Repos, a.Repos) {
		changed, r.Repos = true, slices.Clone(n.Repos)
	}
	ids := map[string]bool{}
	for _, f := range []*wire.Folder{a, n} {
		for _, keys := range [][]string{slices.Collect(maps.Keys(f.Who)), slices.Collect(maps.Keys(f.Models)), slices.Collect(maps.Keys(f.Always)), slices.Collect(maps.Keys(f.Set)), slices.Collect(maps.Keys(f.Known)), slices.Collect(maps.Keys(f.Off))} {
			for _, id := range keys {
				ids[id] = true
			}
		}
	}
	for id := range ids {
		if id != "" {
			for _, what := range marks { // auto is the last, because it goes by the others
				if x := Marked(n, id, what); x != Marked(a, id, what) || x && level(n, id, what) != level(a, id, what) {
					changed = true
					set(r, id, what, level(n, id, what))
					takes(r, id, what)
				}
			}
			if x, in := r.Who[id]; in {
				r.Who[id] = tidy(x)
			}
		}
		if !maps.Equal(n.Models[id], a.Models[id]) {
			if changed = true; len(n.Models[id]) == 0 {
				delete(r.Models, id)
			} else {
				r.Models[id] = maps.Clone(n.Models[id])
			}
		}
		if !slices.Equal(n.Known[id], a.Known[id]) { // it is no change of a person by itself
			if delete(r.Known, id); len(n.Known[id]) > 0 {
				if r.Known == nil {
					r.Known = map[string][]string{}
				}
				r.Known[id] = slices.Clone(n.Known[id])
			}
		}
		if n.Off[id] != a.Off[id] {
			if delete(r.Off, id); n.Off[id] != (wire.Off{}) {
				if r.Off == nil {
					r.Off = map[string]wire.Off{}
				}
				r.Off[id] = n.Off[id]
			}
		}
		has := func(f *wire.Folder, k string) bool { return slices.Contains(f.Always[id], k) }
		for _, k := range slices.Concat(a.Always[id], n.Always[id]) {
			if k == kinds.Auto || has(a, k) == has(n, k) {
				continue
			}
			changed = true
			if r.Always[id] = slices.DeleteFunc(r.Always[id], func(x string) bool { return x == k }); has(n, k) {
				r.Always[id] = append(r.Always[id], k)
			}
		}
	}
	if w == nil && !changed {
		return nil, c
	}
	return r, c
}
