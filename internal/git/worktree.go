package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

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

// errStranger says that a folder is no copy of this repository, or that git does not know
// it any more. A prune takes nothing from it.
var errStranger = errors.New("this folder is no copy of this repository, or git does not know it any more")

// Mend tells git the places that copies of a repository have now. It does nothing to one
// that is in order, or that is not there. The work in a copy stays as it is. With an error
// the others are mended all the same.
func Mend(ctx context.Context, folder string, at ...string) error {
	wrong := []string{}
	for _, path := range at { // mostly none is, and then nobody has to wait
		if there, ok := copyAt(path); there && !ok {
			wrong = append(wrong, path)
		}
	}
	if len(wrong) == 0 {
		return nil
	}
	defer turn(folder)()
	return mend(ctx, folder, wrong)
}

// mend is Mend for who has the turn.
func mend(ctx context.Context, folder string, at []string) error {
	problems, common := []error{}, ""
	for _, path := range at {
		if there, ok := copyAt(path); !there || ok {
			continue
		}
		if common == "" {
			var err error
			if common, err = run(ctx, folder, "rev-parse", "--path-format=absolute", "--git-common-dir"); err != nil {
				return err
			}
		}
		if err := mendOne(filepath.FromSlash(common), path); err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", path, err))
		}
	}
	return errors.Join(problems...)
}

// mendOne writes in both what the other one is called now. That is what "git worktree
// repair" does too, but that also looks at the places it was not asked about. If another
// repository is at the old place by now, it takes the copies of that one.
func mendOne(common, path string) error {
	link := filepath.Join(path, ".git")
	if st, err := os.Lstat(link); err != nil {
		return err
	} else if !st.Mode().IsRegular() {
		return errStranger
	}
	to, err := pointer(link)
	if err != nil {
		return err
	}
	name := filepath.Base(to)
	if filepath.Base(filepath.Dir(to)) != "worktrees" || !filepath.IsLocal(name) || name == "." {
		return errStranger
	}
	known := filepath.Join(common, "worktrees", name) // what git keeps of this copy
	was, err := pointer(filepath.Join(known, "gitdir"))
	if errors.Is(err, os.ErrNotExist) {
		return errStranger
	} else if err != nil {
		return err
	}
	// What the link says can be written by an agent, so it takes nothing from a copy that
	// is still at its place.
	if !sameFile(was, link) {
		if other, err := pointer(was); err == nil && filepath.Base(other) == name {
			if _, err := os.Stat(other); sameFile(other, known) || err != nil {
				return errStranger
			}
		}
	}
	if err := store.WriteFile(filepath.Join(known, "gitdir"), []byte(filepath.ToSlash(link)+"\n")); err != nil {
		return err
	}
	return store.WriteFile(link, []byte("gitdir: "+filepath.ToSlash(known)+"\n"))
}

// prune lets git forget the copies that somebody deleted by hand. Those that Workmate knows
// are mended first. If git still has the wrong place of one after that, nothing is
// forgotten now.
func prune(ctx context.Context, folder string, known []string) error {
	for _, path := range known {
		if err := mend(ctx, folder, []string{path}); err != nil && !errors.Is(err, errStranger) {
			return nil
		}
	}
	_, err := run(ctx, folder, "worktree", "prune")
	return err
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
