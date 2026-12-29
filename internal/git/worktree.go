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

	"github.com/leonx03/workmate/internal/store"
)

// A copy and its repository each know the full path of the other. So one that gets another
// place by something else than git is broken, and a prune throws away what git knows of it:
// its commit, its branch and what is staged. Git finds none of that back by itself.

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

// waits gives the place where the copy that belongs at path waits, or nothing. One deleted
// folder can wait in another one.
func (k Known) waits(path string) string {
	for i, a := range k.Away {
		rel, err := filepath.Rel(a.From, path)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		now := filepath.Join(a.To, rel)
		if _, err := os.Lstat(filepath.Join(now, ".git")); !errors.Is(err, os.ErrNotExist) {
			return now
		}
		if deeper := (Known{Away: slices.Delete(slices.Clone(k.Away), i, i+1)}).waits(now); deeper != "" {
			return deeper
		}
	}
	return ""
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
func Moving(f func() error) error {
	places.Lock()
	defer places.Unlock()
	return f()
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
	// name, with the old place. So as long as there is one, a prune can take something from it.
	errStranger = errors.New("this folder is no copy of this repository, or git does not know it any more")
	errShared   = errors.New("another copy of this repository says that it is the same one")
	errWaits    = errors.New("this copy is in a folder that was deleted and can be put back. Put that folder back, or remove it for good")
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
		if now := known.waits(path); now != "" {
			all = append(all, now)
		}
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

// commonDir is where a repository keeps what is of all its copies.
func commonDir(ctx context.Context, folder string) (string, error) {
	dir, err := run(ctx, folder, "rev-parse", "--path-format=absolute", "--git-common-dir")
	return filepath.FromSlash(dir), err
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
	link := filepath.Join(path, ".git")
	name, err := entryOf(path)
	if err != nil {
		return err
	}
	entry := filepath.Join(common, "worktrees", name) // what git keeps of this copy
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
		if known.waits(at) != "" || slices.ContainsFunc(known.At, func(p string) bool { return samePlace(p, at) && !samePlace(p, path) }) {
			return errStranger
		}
	}
	if err := store.WriteFile(filepath.Join(entry, "gitdir"), []byte(filepath.ToSlash(link)+"\n")); err != nil {
		return err
	}
	return store.WriteFile(link, []byte("gitdir: "+filepath.ToSlash(entry)+"\n"))
}

// prune lets git forget the copy that belongs at path, because somebody deleted it by hand,
// and all others that are gone. Those that Workmate knows are mended first. If one of them is
// not in order after that, or a copy waits in a deleted folder, only the one at path is
// forgotten. One that waits itself is not, and that is an error.
func prune(ctx context.Context, folder, path string, ask func() Known) error {
	places.RLock()
	defer places.RUnlock()
	// The caller saw nothing there, but that was before nothing could move.
	if _, err := os.Lstat(filepath.Join(path, ".git")); err == nil {
		return errBack
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	known := asked(ask)
	if known.waits(path) != "" {
		return errWaits
	}
	common, err := commonDir(ctx, folder)
	if err != nil {
		return err
	}
	all := mend(ctx, folder, known, known.At) == nil
	list, err := kept(common)
	if err != nil {
		return err
	}
	if all && !slices.ContainsFunc(slices.Concat(known.At, list), func(p string) bool { return known.waits(p) != "" }) {
		if _, err := run(ctx, folder, "worktree", "prune"); err != nil {
			return err
		}
		if list, err = kept(common); err != nil { // one that is locked is still there
			return err
		}
	}
	if !slices.ContainsFunc(list, func(p string) bool { return samePlace(p, path) }) {
		return nil
	}
	os.Remove(path) // only if it is empty; git wants it whole or not there
	_, err = run(ctx, folder, "worktree", "remove", "--force", "--force", path)
	return err
}

// takeAway removes a copy that is there. If its folder went away since, git would only forget
// the copy.
func takeAway(ctx context.Context, folder, path string) error {
	places.RLock()
	defer places.RUnlock()
	if _, err := os.Lstat(filepath.Join(path, ".git")); err != nil {
		return err
	}
	_, err := run(ctx, folder, "worktree", "remove", "--force", path)
	return err
}

// kept gives the places of all copies that git keeps something of, also of those that are
// gone.
func kept(common string) (out []string, err error) {
	list, err := os.ReadDir(filepath.Join(common, "worktrees"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, e := range list {
		if link, err := pointer(filepath.Join(common, "worktrees", e.Name(), "gitdir")); err == nil {
			out = append(out, filepath.Dir(link))
		}
	}
	return out, nil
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
func pointer(file string) (string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	to := filepath.FromSlash(strings.TrimSpace(strings.TrimPrefix(string(b), "gitdir:")))
	if !filepath.IsAbs(to) {
		to = filepath.Join(filepath.Dir(file), to)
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
