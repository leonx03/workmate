package rights

import (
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
// What nobody changed since then is as it was before, and what a person did change stays. All
// that follows the folder around it, follows the one around the old place, as that is now. With
// none around it, the folder is the outermost one again.
//
// For GitHub each is closed that was closed before, and that a person closed since. What was
// open for one repository never comes back.
func Back(list, was, after []wire.Folder, from, to string, s Setting) (now []wire.Folder, t Table, err error) {
	in := func(f wire.Folder) bool { return Within(from, f.Path) }
	rest := slices.DeleteFunc(slices.Clone(list), in)
	place := Around(rest, to)
	switch {
	case Around(list, from) == nil:
		return nil, t, errors.New("this folder is not linked: " + from)
	case Within(from, to) && !Within(to, from):
		return nil, t, errors.New("a folder cannot go into itself")
	case slices.ContainsFunc(list, func(f wire.Folder) bool { return in(f) && f.Root }):
		return nil, t, errors.New("the work folder stays where it is")
	case slices.ContainsFunc(rest, func(f wire.Folder) bool { return Within(to, f.Path) }):
		return nil, t, errors.New("there are rules for the old place already: " + to)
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
		return nil, t, errors.New("the old place is not in a linked folder any more: " + to)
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
	if !shuts {
		now = Fill(now, s)
	} else {
		now = Shut(now, to, s)
	}

	d := newDiffer(list, now, s)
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
	}
	return now, Table{append([]Row{}, d.rows...), d.counts}, nil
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
