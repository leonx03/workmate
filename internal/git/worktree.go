package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
)

// A copy and its repository each know the full path of the other. So one that gets another
// place by something else than git is broken, and "git worktree prune" throws away what git knows
// of it: its commit, its branch and what is staged. Git finds none of that back by itself. A copy
// can also be away for a while, with its disk, and git cannot tell that from one that is gone. So
// Workmate never runs that.

// Copy is one copy of a repository, as git knows it.
type Copy struct {
	Path   string
	Branch string // empty if it is on none
	Gone   bool   // there is no copy at that place now
}

// Copies lists all copies of a repository, also those that a person made, and tells where
// the repository itself is. The folder can be that one, or one of the copies.
func Copies(ctx context.Context, folder string) (repo string, list []Copy, err error) {
	out, err := run(ctx, folder, "worktree", "list", "--porcelain")
	if err != nil {
		return "", nil, err
	}
	for l := range strings.Lines(out) {
		what, value, _ := strings.Cut(strings.TrimRight(l, "\r\n"), " ")
		switch {
		case what == "worktree" && repo == "": // it always comes first
			repo = filepath.FromSlash(value)
		case what == "worktree":
			c := Copy{Path: filepath.FromSlash(value)}
			_, err := os.Lstat(filepath.Join(c.Path, ".git"))
			c.Gone = err != nil
			list = append(list, c)
		case what == "branch" && len(list) > 0:
			list[len(list)-1].Branch = strings.TrimPrefix(value, "refs/heads/")
		}
	}
	return repo, list, nil
}

// Known is what Workmate knows of the copies of a repository.
type Known struct {
	At   []string  // where they belong, also if one is not there now
	Away []Waiting // deleted folders that can be put back
}

// Waiting is a folder that waits at another place until somebody puts it back.
type Waiting struct{ From, To string }

// waits gives each place where something of git waits that belonged at path. One deleted
// folder can wait in another one. More than one can have been at the same place, one after the
// other, so the place alone does not say which repository or copy it is: see claims and mayBe.
func (k Known) waits(path string) (out []string) {
	for i, a := range k.Away {
		rel, err := filepath.Rel(a.From, path)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		now := filepath.Join(a.To, rel)
		if _, err := os.Lstat(filepath.Join(now, ".git")); !errors.Is(err, os.ErrNotExist) {
			out = append(out, now)
		}
		out = append(out, Known{Away: slices.Delete(slices.Clone(k.Away), i, i+1)}.waits(now)...)
	}
	return out
}

// claims reports whether there is a copy at a place that says that git keeps it at this entry,
// and that is not surely one of another repository. If that cannot be read, it is one.
func claims(at, entry string) bool {
	name, unread := entryOf(at)
	if errors.Is(unread, os.ErrNotExist) || errors.Is(unread, errStranger) {
		return false
	} else if unread != nil {
		return true
	}
	// Not by its name: on some systems one in other capitals is the same.
	return sameFile(filepath.Join(filepath.Dir(entry), name), entry) && !ofAnother(at, entry)
}

// mayBe reports whether there is a copy at a place that can be one of this repository, also if
// git does not know it there any more.
func mayBe(at, common string) bool {
	name, err := entryOf(at)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, errStranger) {
		return false
	}
	return err != nil || !ofAnother(at, filepath.Join(common, "worktrees", name))
}

// ofAnother reports whether what a copy names is there, is not this entry, and is of no other
// copy. If it is of another one, that repository only took the old place of this one.
func ofAnother(at, entry string) bool {
	named, err := pointer(filepath.Join(at, ".git"))
	if err != nil || sameFile(named, entry) {
		return false
	}
	if _, err := os.Stat(named); err != nil {
		return false
	}
	link, err := pointer(filepath.Join(named, "gitdir"))
	if err != nil || sameFile(link, filepath.Join(at, ".git")) {
		return true
	}
	back, err := pointer(link)
	if errors.Is(err, os.ErrNotExist) {
		return false // the copy of that one is gone, so its entry does not say whose this one is
	}
	return err != nil || !sameFile(back, named)
}

// wasHere reports whether a copy can be of this entry, if it names an entry that is there and
// of which the copy is gone. That can be its own one, or one of a repository that only took the
// old place of this one. Then this entry has it at the same place beside the repository.
func wasHere(at, entry string) bool {
	named, err := pointer(filepath.Join(at, ".git"))
	if err != nil || sameFile(named, entry) {
		return true
	}
	link, err := pointer(filepath.Join(named, "gitdir"))
	if err != nil {
		return true // there is no such entry
	}
	was, err := pointer(filepath.Join(entry, "gitdir"))
	if err != nil {
		return true // the caller sees that too
	}
	if _, err := os.Lstat(link); !errors.Is(err, os.ErrNotExist) {
		return true // see ofAnother
	}
	repo := func(entry string) string { return filepath.Dir(filepath.Dir(filepath.Dir(entry))) }
	return samePlace(rights.Rebase(repo(named), repo(entry), was), filepath.Join(at, ".git"))
}

// places is held for reading from the question where the copies are until git has forgotten
// or written what follows from the answer, and for writing by who takes a folder to another
// place. It is only in memory: a program that ends halfway leaves nothing locked.
//
// Who needs more than one lock takes them in this order: that of the caller, the turn of a
// repository, this one, and what known needs. So known asks for no turn and moves nothing.
var places sync.RWMutex

// Moving does something that takes a folder to another place, with all copies in it, of
// whichever repositories. Meanwhile git forgets and mends none. What known has to say of the
// new place is written down in f too, before the folder goes: then a program that ends halfway
// knows it when it begins again.
//
// It tries for some seconds and then gives ErrBusy: who calls it mostly holds something that
// others wait for. While it tries, nobody else has to wait for it.
func Moving(f func() error) error {
	for began := time.Now(); !places.TryLock(); time.Sleep(20 * time.Millisecond) {
		if time.Since(began) > movingTime {
			return ErrBusy
		}
	}
	defer places.Unlock()
	return f()
}

const movingTime = 3 * time.Second

// ErrBusy says that git is still at work on a copy, so no folder can get another place now.
var ErrBusy = errors.New("git is still at work on a copy of a repository")

// Moved tells git the new places of all copies of a repository after a folder went from one
// place to another: those in that folder, and those of a repository in it. It goes by what git
// itself keeps, so also a copy that Workmate does not know is not forgotten, and neither is
// one that waits in a deleted folder. The work in a copy stays as it is, and a second time it
// changes nothing. It is for who is in Moving.
//
// The folder is where the repository belongs now, also if it waits itself, and known has the
// new places too. A deleted repository can wait that had this place before, or that got it by
// this: then it is not known which one the caller means, so each of them hears of its own copies.
// In one that surely is no repository of this place nothing changes, and that is an error.
func Moved(ctx context.Context, folder, from, to string, known func() Known) error {
	k := asked(known)
	all := k.waits(folder)
	if _, err := os.Lstat(filepath.Join(folder, ".git")); err == nil || errors.Is(err, os.ErrNotExist) && Bare(folder) {
		all = append([]string{folder}, all...)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(all) == 0 {
		return fmt.Errorf("%s: %w", folder, errNoTop)
	}
	problems := []error{}
	for _, is := range all {
		if err := movedIn(ctx, is, folder, from, to, k); err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", is, err))
		}
	}
	return errors.Join(problems...)
}

// Bare reports whether a folder is what git keeps of a repository itself, without files of
// it beside that. It can have copies too.
func Bare(folder string) bool {
	head, err := os.Lstat(filepath.Join(folder, "HEAD"))
	objects, err2 := os.Lstat(filepath.Join(folder, "objects"))
	return err == nil && err2 == nil && head.Mode().IsRegular() && objects.IsDir()
}

// movedIn is Moved for one repository, that is at one place now and belongs in folder.
func movedIn(ctx context.Context, is, folder, from, to string, known Known) error {
	common, err := commonDir(ctx, is)
	if err != nil {
		return err
	}
	list, err := os.ReadDir(filepath.Join(common, "worktrees"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	home := common // where that belongs
	if rel, err := filepath.Rel(is, common); err == nil && filepath.IsLocal(rel) {
		home = filepath.Join(folder, rel)
	}
	problems := []error{}
	for _, e := range list {
		entry := filepath.Join(common, "worktrees", e.Name())
		at := func(now string) []string { // where its copy can be, the surest one first
			places := append([]string{now}, known.waits(now)...)
			if rel, err := filepath.Rel(folder, now); err == nil && filepath.IsLocal(rel) {
				places = append([]string{filepath.Join(is, rel)}, places...) // it went with its repository
			}
			return places
		}
		if err := movedOne(entry, filepath.Join(home, "worktrees", e.Name()), from, to, at); err != nil && !errors.Is(err, os.ErrNotExist) {
			problems = append(problems, fmt.Errorf("%s: %w", e.Name(), err))
		}
	}
	return errors.Join(problems...)
}

// movedOne is Moved for one copy: what git keeps of it is at entry, and belongs at home. at gives
// where a copy that belongs somewhere can be.
func movedOne(entry, home, from, to string, at func(now string) []string) error {
	file := filepath.Join(entry, "gitdir")
	was, err := pointerIn(file, rights.Rebase(to, from, home)) // a path from there on was written there
	if err != nil {
		return err
	}
	now := rights.Rebase(from, to, was)
	// First which copy it is, by what that says itself. Without one it is gone, or something else
	// is there now.
	link := ""
	for _, place := range at(filepath.Dir(now)) {
		x := filepath.Join(place, ".git")
		if st, err := os.Lstat(x); errors.Is(err, os.ErrNotExist) || err == nil && !st.Mode().IsRegular() {
			continue
		} else if err != nil {
			return err
		}
		named, err := pointerIn(x, filepath.Dir(was))
		if err != nil {
			return err
		}
		if samePlace(rights.Rebase(from, to, named), home) {
			link = x
			break
		}
	}
	if said, err := pointerIn(file, home); err != nil {
		return err
	} else if said != now {
		if err := store.WriteFile(file, []byte(filepath.ToSlash(now)+"\n")); err != nil {
			return err
		}
	}
	if link == "" {
		return nil
	}
	if said, err := pointerIn(link, filepath.Dir(now)); err != nil || said == home {
		return err
	}
	return store.WriteFile(link, []byte("gitdir: "+filepath.ToSlash(home)+"\n"))
}

// asked gives what is known now. That can change until nothing moves any more, so it is only
// asked by who holds places.
func asked(known func() Known) Known {
	if known == nil {
		return Known{}
	}
	return known()
}

var (
	// errStranger says that a folder is no copy of this repository, or that git does not know
	// it any more under the name that the folder gives. Git can still know it under another
	// name, with the old place. So as long as there is one, "git worktree prune" by a person can
	// take something from it.
	errStranger = errors.New("this folder is no copy of this repository, or git does not know it any more")
	errShared   = errors.New("another copy of this repository says that it is the same one")
	errWaits    = errors.New("this copy is in a folder that was deleted and can be put back. Put that folder back, or remove it for good")
	errNoTop    = errors.New("there is no repository at this place itself")
	errBack     = errors.New("this copy was put back just now. Try it again")
)

// Mend tells git the places that copies of a repository have now. It does nothing to one
// that is in order, or that is not there. The work in a copy stays as it is. With an error
// the others are mended all the same. Known are all copies that Workmate has of it.
func Mend(ctx context.Context, folder string, known func() Known, at ...string) error {
	if len(wrong(at)) == 0 { // mostly none is, and then nobody has to wait
		return nil
	}
	defer turn(folder)()
	places.RLock()
	defer places.RUnlock()
	return mend(ctx, folder, asked(known), at)
}

// Mistaken reports whether git takes a copy for another one that is there, for one that
// could not be mended. A commit there lands on the branch of that one, and what is staged in one
// changes the other.
func Mistaken(path string) bool {
	link := filepath.Join(path, ".git")
	entry, err := pointer(link)
	if err != nil {
		return false
	}
	of, err := pointer(filepath.Join(entry, "gitdir"))
	return err == nil && !sameFile(of, link) && claims(filepath.Dir(of), entry)
}

// wrong gives the copies that are there and not in order.
func wrong(at []string) (out []string) {
	for _, path := range at {
		if there, ok := copyAt(path); there && !ok {
			out = append(out, path)
		}
	}
	return out
}

// mend is Mend for who has the turn and holds places.
func mend(ctx context.Context, folder string, known Known, at []string) error {
	at = wrong(at)
	if len(at) == 0 {
		return nil
	}
	common, err := commonDir(ctx, folder)
	if err != nil {
		return err
	}
	// All of them, before anything is written: what the first one takes, the second one
	// cannot show any more.
	all := slices.Concat(known.At, at)
	for _, path := range known.At {
		all = append(all, known.waits(path)...)
	}
	shared := sharing(common, all)
	problems := []error{}
	for _, path := range at {
		err := errShared
		if !slices.Contains(shared, path) {
			err = mendOne(common, path, known)
		}
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", path, err))
		}
	}
	return errors.Join(problems...)
}

// commonDir is where a repository keeps what is of all its copies. If there is none in the
// folder itself, or one that is broken, git takes the one around it. That is another one.
func commonDir(ctx context.Context, folder string) (string, error) {
	out, err := run(ctx, folder, "rev-parse", "--path-format=absolute", "--git-common-dir", "--show-prefix")
	if err != nil {
		return "", err
	}
	dir, inner, _ := strings.Cut(out, "\n")
	if strings.TrimSpace(inner) != "" {
		return "", errNoTop
	}
	return filepath.FromSlash(strings.TrimSpace(dir)), nil
}

// sharing gives the copies that name the same entry of git as another one. What a copy
// names can be written by an agent, so then nobody knows of which one it is.
func sharing(common string, all []string) (out []string) {
	type claim struct {
		path       string
		dir, entry os.FileInfo
	}
	claims := []claim{}
	for _, path := range all {
		name, err := entryOf(path)
		if err != nil {
			continue
		}
		// Not by its name: on some systems one in other capitals is the same.
		entry, err := os.Stat(filepath.Join(common, "worktrees", name))
		if err != nil {
			continue
		}
		if dir, err := os.Stat(path); err == nil {
			claims = append(claims, claim{path, dir, entry})
		}
	}
	for _, a := range claims {
		if slices.ContainsFunc(claims, func(b claim) bool { return os.SameFile(a.entry, b.entry) && !os.SameFile(a.dir, b.dir) }) {
			out = append(out, a.path)
		}
	}
	return out
}

// entryOf gives the name under which git keeps a copy, as the copy itself says.
func entryOf(path string) (string, error) {
	link := filepath.Join(path, ".git")
	if st, err := os.Lstat(link); err != nil {
		return "", err
	} else if !st.Mode().IsRegular() {
		return "", errStranger
	}
	to, err := pointer(link)
	if err != nil {
		return "", err
	}
	name := filepath.Base(to)
	if filepath.Base(filepath.Dir(to)) != "worktrees" || !filepath.IsLocal(name) || name == "." {
		return "", errStranger
	}
	return name, nil
}

// mendOne writes in both what the other one is called now. That is what "git worktree
// repair" does too, but that also looks at the places it was not asked about. If another
// repository is at the old place by now, it takes the copies of that one.
func mendOne(common, path string, known Known) error {
	if err := straight(path); err != nil {
		return err
	}
	link := filepath.Join(path, ".git")
	name, err := entryOf(path)
	if err != nil {
		return err
	}
	entry := filepath.Join(common, "worktrees", name) // what git keeps of this copy
	if ofAnother(path, entry) || !wasHere(path, entry) {
		return errStranger
	}
	was, err := pointer(filepath.Join(entry, "gitdir"))
	if errors.Is(err, os.ErrNotExist) {
		return errStranger
	} else if err != nil {
		return err
	}
	// What the link says can be written by an agent, so it takes nothing from a copy that
	// is still at its place, that belongs there, or that waits in a deleted folder.
	if !sameFile(was, link) {
		if other, err := pointer(was); err == nil && filepath.Base(other) == name {
			if _, err := os.Stat(other); sameFile(other, entry) || err != nil {
				return errStranger
			}
		}
		at := filepath.Dir(was)
		if slices.ContainsFunc(known.waits(at), func(p string) bool { return claims(p, entry) }) || slices.ContainsFunc(known.At, func(p string) bool { return samePlace(p, at) && !samePlace(p, path) }) {
			return errStranger
		}
	}
	if err := store.WriteFile(filepath.Join(entry, "gitdir"), []byte(filepath.ToSlash(link)+"\n")); err != nil {
		return err
	}
	return store.WriteFile(link, []byte("gitdir: "+filepath.ToSlash(entry)+"\n"))
}

// makeWay lets git forget the copy that belongs at path, because somebody deleted it by hand, and
// what git still has of that copy at an old place of the repository. All others stay, also those
// that are not there: they can be away for a while. Those that Workmate knows are mended first.
// If the copy waits in a deleted folder, or if another one has the branch, that is an error.
func makeWay(ctx context.Context, folder, path, branch string, ask func() Known) error {
	places.RLock()
	defer places.RUnlock()
	// The caller saw nothing there, but that was before nothing could move.
	if _, err := os.Lstat(filepath.Join(path, ".git")); err == nil {
		return errBack
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	known := asked(ask)
	common, err := commonDir(ctx, folder)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(known.waits(path), func(at string) bool { return mayBe(at, common) }) {
		return errWaits
	}
	mend(ctx, folder, known, known.At) // one that cannot be mended only stays as it is
	list, err := kept(common)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(list, func(e copyKept) bool { return samePlace(e.at, path) }) {
		os.Remove(path) // only if it is empty; git wants it whole or not there
		if _, err = run(ctx, folder, "worktree", "remove", "--force", "--force", path); err != nil {
			return err
		}
	}
	for _, e := range list {
		if e.branch != branch || samePlace(e.at, path) {
			continue
		}
		// The repository got another place, and git still has this copy at the old one. As long
		// as it has, no other copy gets that branch.
		if at := e.whose(path, known); at != "" {
			if _, err := os.Lstat(at); errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("another copy of this repository has the branch %s: %s. Its folder is not there now. Put that back if it is only away. If it is gone for good, run \"git worktree remove\" with that path, and try again", branch, at)
			}
			return fmt.Errorf("another copy of this repository has the branch %s: %s. Put that copy on another branch, or remove it, and try again", branch, at)
		}
		if err := os.RemoveAll(e.dir); err != nil {
			return err
		}
	}
	return nil
}

// takeAway removes a copy that is there. If its folder went away since, git would only forget
// the copy.
func takeAway(ctx context.Context, folder, path string) error {
	places.RLock()
	defer places.RUnlock()
	if _, err := os.Lstat(filepath.Join(path, ".git")); err != nil {
		return err
	}
	if err := straight(path); err != nil { // the look at what is in it can take long
		return err
	}
	_, err := run(ctx, folder, "worktree", "remove", "--force", path)
	return err
}

// copyKept is what git keeps of a copy.
type copyKept struct {
	dir    string // where it keeps that
	at     string // the place of the copy, as git knows it
	branch string // empty if it is on none
}

// kept gives all that git keeps something of, also those that are gone.
func kept(common string) (out []copyKept, err error) {
	list, err := os.ReadDir(filepath.Join(common, "worktrees"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, e := range list {
		x := copyKept{dir: filepath.Join(common, "worktrees", e.Name())}
		if link, err := pointer(filepath.Join(x.dir, "gitdir")); err == nil {
			x.at = filepath.Dir(link)
			// In the middle of a rebase git keeps the branch in another file, and gives it to no
			// other copy either.
			for _, f := range []string{"HEAD", "rebase-merge/head-name", "rebase-apply/head-name"} {
				head, _ := os.ReadFile(filepath.Join(x.dir, filepath.FromSlash(f)))
				if name, ok := strings.CutPrefix(strings.TrimPrefix(strings.TrimSpace(string(head)), "ref: "), "refs/heads/"); ok {
					x.branch = name
					break
				}
			}
			out = append(out, x)
		}
	}
	return out, nil
}

// making is what git writes in the lock of a copy while it makes that. If it was stopped then,
// nobody takes that lock away.
const making = "initializing"

// half reports whether git was stopped while it made a copy. Git works in some of those, but
// files are missing in it, and that looks as if somebody deleted them.
func half(path string) bool {
	entry, err := pointer(filepath.Join(path, ".git"))
	if err != nil {
		return false
	}
	why, err := os.ReadFile(filepath.Join(entry, "locked"))
	return err == nil && strings.TrimSpace(string(why)) == making
}

// putAside makes room for a whole copy in the place of a half one. An earlier version let
// sessions work in such a one, so its files stay, beside it. What the copy names can be of
// another repository, so only an entry of this one goes.
func putAside(ctx context.Context, folder, path string) error {
	entry, err := pointer(filepath.Join(path, ".git"))
	if err != nil {
		return err
	}
	common, err := commonDir(ctx, folder)
	if err != nil {
		return err
	}
	ours := sameFile(filepath.Dir(entry), filepath.Join(common, "worktrees"))
	to := path + ".half"
	for n := 2; ; n++ {
		if _, err := os.Lstat(to); err != nil {
			break
		}
		to = fmt.Sprintf("%s.half%d", path, n)
	}
	if err := os.Rename(path, to); err != nil || !ours {
		return err
	}
	return os.RemoveAll(entry)
}

// whose gives the place of the copy that an entry is of, or nothing if that is the one that
// belongs at path. That one is gone: who asks looked there.
func (e copyKept) whose(path string, known Known) string {
	if why, err := os.ReadFile(filepath.Join(e.dir, "locked")); !errors.Is(err, os.ErrNotExist) && !(err == nil && strings.TrimSpace(string(why)) == making) {
		return e.at // a person said that it stays, also if its disk is away
	}
	if claims(e.at, e.dir) {
		return e.at
	}
	for _, p := range known.waits(e.at) {
		if claims(p, e.dir) {
			return p
		}
	}
	for _, at := range known.At {
		if samePlace(at, path) {
			continue
		}
		if samePlace(at, e.at) {
			return at
		}
		for _, p := range append([]string{at}, known.waits(at)...) {
			if claims(p, e.dir) {
				return p
			}
		}
	}
	if !sameCopy(e.at, path) {
		return e.at // nobody knows whether it is gone, or only away
	}
	return ""
}

// sameCopy reports whether two places are those of one copy of a session, before and after its
// repository got another place: what comes after the folder of Workmate is the same.
func sameCopy(a, b string) bool {
	in := func(path string) string {
		path = filepath.ToSlash(path)
		return path[max(0, strings.LastIndex(path, "/"+Dir+"/")):]
	}
	return strings.HasPrefix(in(b), "/"+Dir+"/") && samePlace(in(a), in(b))
}

// samePlace compares paths as this system does, also if nothing is there.
func samePlace(a, b string) bool {
	rel, err := filepath.Rel(a, b)
	return err == nil && rel == "."
}

// copyAt reports whether there is something of git in a folder, and whether that is a copy
// that is in order: it and its repository name each other.
func copyAt(path string) (there, ok bool) {
	link := filepath.Join(path, ".git")
	if _, err := os.Lstat(link); err != nil {
		return false, false
	}
	return true, sound(path)
}

func sound(path string) bool {
	link := filepath.Join(path, ".git")
	known, err := pointer(link)
	if err != nil {
		return false
	}
	back, err := pointer(filepath.Join(known, "gitdir"))
	return err == nil && sameFile(back, link)
}

// pointer reads the path in a file with which git points to another place. It can be one
// from the folder of that file.
func pointer(file string) (string, error) { return pointerIn(file, filepath.Dir(file)) }

// pointerIn is pointer for a file that belongs in dir, and can be somewhere else now.
func pointerIn(file, dir string) (string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	to := filepath.FromSlash(strings.TrimSpace(strings.TrimPrefix(string(b), "gitdir:")))
	if !filepath.IsAbs(to) {
		to = filepath.Join(dir, to)
	}
	return filepath.Clean(to), nil
}

func sameFile(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}
