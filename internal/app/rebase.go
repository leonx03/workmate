package app

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// tied is all that the app keeps by the path of a folder, as it is on disk. What is only in
// memory is made anew, and what a conversation said of a place stays as it was said.
type tied struct {
	Config Config
	Works  map[string]*work             // work.json, by session
	Files  map[string]map[string]string // files.json: by folder and file, what Workmate last saw there
	Offer  *ready.Offer                 // offer.json, if there is one
}

// rebase gives that as it is after a folder went from one place to another, with all that is
// in it. It only works it out: nothing is written, and what it was given stays as it is. A
// second time it changes nothing.
//
// The test that belongs to it goes through all these types. A new field that can hold a path
// fails there until somebody decided what happens with it.
func rebase(from, to string, x tied) tied {
	at := func(path string) string { return rights.Rebase(from, to, path) }
	x.Config = rebaseConfig(from, to, x.Config)

	if x.Works != nil {
		all := make(map[string]*work, len(x.Works))
		for session, w := range x.Works {
			all[session] = w.rebased(at)
		}
		x.Works = all
	}
	if x.Files != nil { // a draft has an ID with the folder in it, and is made anew from these
		all := make(map[string]map[string]string, len(x.Files))
		for folder, seen := range x.Files {
			all[at(folder)] = seen
		}
		x.Files = all
	}
	if x.Offer != nil {
		o := *x.Offer
		o.App.Path, o.New.Path, o.Program.Path, o.Dir = at(o.App.Path), at(o.New.Path), at(o.Program.Path), at(o.Dir)
		o.Files = slices.Clone(o.Files)
		for i := range o.Files {
			o.Files[i].Path = at(o.Files[i].Path)
		}
		if o.Release != nil { // the list is only somewhere else: it is proved again there
			o.Release = &ready.File{Path: at(o.Release.Path), Sum: o.Release.Sum}
		}
		x.Offer = &o
	}
	return x
}

func rebaseConfig(from, to string, c Config) Config {
	at := func(path string) string { return rights.Rebase(from, to, path) }
	c.Folder = at(c.Folder)
	c.Folders = rights.Rename(c.Folders, from, to)
	c.Closing = each(c.Closing, at)
	// That one was open for a repository does not go along: see rights.Rename.
	c.Opened = slices.DeleteFunc(slices.Clone(c.Opened), func(path string) bool { return rights.Within(from, path) })
	if len(c.ByPhone) > 0 {
		all := map[string]map[string]int{}
		for path, ids := range c.ByPhone {
			all[at(path)] = ids
		}
		c.ByPhone = all
	}
	// Where a deleted folder waits can be in this folder, and where it was around it, or the
	// other way round.
	c.Deleted = slices.Clone(c.Deleted)
	for i := range c.Deleted {
		d := &c.Deleted[i]
		d.Path, d.Dir, d.Of = at(d.Path), at(d.Dir), at(d.Of)
		if d.Rules != nil {
			d.Rules = rights.Rename(d.Rules, from, to)
		}
	}
	return c
}

// rebased gives what is known of a session, with other places.
func (w *work) rebased(at func(path string) string) *work {
	if w == nil {
		return nil
	}
	x := *w
	x.Folder, x.Dir = at(x.Folder), at(x.Dir)
	if x.Folder != w.Folder && w.Place != wire.Sandbox { // there it sees nothing of this
		x.Been = map[string]string{"": cmp.Or(w.Been[""], w.Folder)}
		for account, was := range w.Been {
			x.Been[account] = cmp.Or(was, w.Folder)
		}
		for account, was := range x.Been {
			if was == x.Folder { // it is back for this one
				x.Been[account] = ""
			}
		}
		if !slices.ContainsFunc(slices.Collect(maps.Values(x.Been)), func(was string) bool { return was != "" }) {
			x.Been = nil
		}
	}
	x.Reads, x.Places = each(x.Reads, at), each(x.Places, at)
	x.Copies = each(x.Copies, func(c repoCopy) repoCopy {
		if c.Clone = at(c.Clone); w.Place != wire.Sandbox { // there it is a place in the sandbox
			c.Dir = at(c.Dir)
		}
		return c
	})
	x.Allow = each(x.Allow, func(allowed string) string {
		account, kind, _ := strings.Cut(allowed, " ")
		if path, ok := strings.CutPrefix(kind, kinds.Folder); ok {
			return account + " " + kinds.Folder + at(path)
		}
		return allowed
	})
	x.Kept = each(x.Kept, func(q agent.Kept) agent.Kept {
		q.Kinds = each(q.Kinds, func(kind string) string {
			if path, ok := strings.CutPrefix(kind, kinds.Folder); ok {
				return kinds.Folder + at(path)
			}
			return kind
		})
		return q
	})
	return &x
}

// each gives a list with something done to all that is in it. The old one stays as it is.
func each[T any](list []T, f func(T) T) []T {
	list = slices.Clone(list)
	for i := range list {
		list[i] = f(list[i])
	}
	return list
}
