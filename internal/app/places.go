package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/rights"
)

// freeIn gives the path of a new folder in another one. The folder may be worked
// in, the name is good, and nothing has it yet, also no empty folder or link.
func (a *App) freeIn(in, name string) (string, error) {
	if err := a.workable(in); err != nil {
		return "", err
	}
	if err := goodName(name); err != nil {
		return "", err
	}
	path := filepath.Join(in, name)
	if _, err := os.Lstat(path); err == nil {
		return "", errTaken
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return path, nil
}

var errTaken = errors.New("there is something with this name already")

// canHold is freeIn for a folder that is a project of its own, such as a clone.
// That does not go in a repository; an ordinary new folder does.
func (a *App) canHold(in, name string) (string, error) {
	path, err := a.freeIn(in, name)
	if err != nil {
		return "", err
	}
	if top := a.anyRepoAround(in); top != "" {
		return "", errors.New("this folder is a repository, or in one: " + top + ". Choose a folder outside it")
	}
	if folder, repo := a.placeFor(path); repo != "" { // the clone of one that is linked can still come
		return "", errors.New("this is the place of " + repo + ", which is linked to " + folder)
	}
	return path, nil
}

// canHoldAgain is that for the outermost linked folder that goes back to where it was, so where
// nothing around it is linked. It is in no place that is closed for agents.
func (a *App) canHoldAgain(in, name string) (string, error) {
	path := filepath.Join(in, name)
	if err := goodName(name); err != nil {
		return "", err
	} else if st, err := os.Lstat(in); err != nil {
		return "", err
	} else if !st.IsDir() {
		return "", errors.New("this is no folder: " + in)
	} else if shuts(a.closed(), in) {
		return "", errors.New("this is a place for sign-ins or keys, which stays closed for agents")
	} else if _, err := os.Lstat(path); err == nil {
		return "", errTaken
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	} else if top := a.anyRepoAround(in); top != "" {
		return "", errors.New("this folder is a repository, or in one: " + top + ". Choose a folder outside it")
	}
	return path, nil
}

// anyRepoAround is repoAround that also finds a repository around the linked folders.
// The work folder stays the end: it holds the projects.
func (a *App) anyRepoAround(path string) string {
	list := a.Config().Folders
	for {
		if f := rights.Find(list, path); f != nil && f.Root {
			return ""
		}
		if hasGit(path) {
			return path
		}
		up := filepath.Dir(path)
		if up == path {
			return ""
		}
		path = up
	}
}

// How far whereRepos looks. A test makes it less.
var (
	placesDeep = 6
	placesMost = 5000
	placesTime = 5 * time.Second
)

// seenRepos keeps to which repositories each clone leads, only in memory, and as long
// as its settings stay the same.
type seenRepos struct {
	mu  sync.Mutex
	all map[string]seenRepo // by folder
}

type seenRepo struct {
	at    time.Time
	size  int64
	repos []string
}

// whereRepos tells for each repository on GitHub that is in Workmate in which folder
// it is, by owner/name in small letters. If more than one has it, the shortest path
// counts. It looks in the linked folders and does not follow links. What is linked and
// still being fetched is in it with its place, and in coming. part says that it did not
// look everywhere, so what is not in the list can still be there.
func (a *App) whereRepos(ctx context.Context) (here map[string]string, coming map[string]bool, part bool) {
	seen := &a.repos.seen
	seen.mu.Lock()
	defer seen.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, placesTime)
	defer cancel()

	var mu sync.Mutex // for now and missed
	now, missed := map[string]seenRepo{}, false
	clones := make(chan string)
	var readers sync.WaitGroup
	for range 8 {
		readers.Go(func() {
			for path := range clones {
				st, err := os.Stat(filepath.Join(path, ".git", "config"))
				if err != nil || a.workable(path) != nil {
					continue // git does not take it for a repository, or nobody may work there
				}
				x, ok := seen.all[path]
				if !ok || !x.at.Equal(st.ModTime()) || x.size != st.Size() {
					x = seenRepo{at: st.ModTime(), size: st.Size()}
					x.repos, err = isOf(ctx, path)
				}
				mu.Lock()
				if err != nil {
					missed = true
				} else {
					now[path] = x
				}
				mu.Unlock()
			}
		})
	}
	part = a.eachClone(ctx, clones)
	close(clones)
	readers.Wait()
	seen.all = now

	here = map[string]string{}
	for path, x := range now {
		for _, r := range x.repos {
			r = strings.ToLower(r)
			if old, ok := here[r]; !ok || len(path) < len(old) || len(path) == len(old) && path < old {
				here[r] = path
			}
		}
	}
	coming = map[string]bool{}
	for _, f := range a.Config().Folders {
		for _, r := range f.Repos {
			name, clone := strings.ToLower(r), clonePath(f.Path, r)
			if _, ok := here[name]; !ok && !hasGit(clone) {
				here[name], coming[name] = clone, true
			}
		}
	}
	return here, coming, part || missed
}

// isOf gives the repositories that a clone is the place of. That is the one of origin.
// Another remote, such as the one that a fork came from, only counts without that.
func isOf(ctx context.Context, path string) ([]string, error) {
	list, err := git.GitHub(ctx, path)
	if origin, _ := git.Origin(ctx, path); err == nil && origin != "" {
		return []string{origin}, nil
	}
	return list, err
}

// eachClone walks the linked folders, the nearest ones first, and gives each
// repository in them. It does not go into one. Whether a session may work in it is
// for who gets it: workable takes some milliseconds, which is too long for each of
// thousands of folders. Here only what stays closed is passed over, by its name.
func (a *App) eachClone(ctx context.Context, clones chan<- string) (part bool) {
	type place struct {
		path   string
		deep   int
		closed []string
	}
	next, known, root := []place{}, map[string]bool{}, ""
	add := func(path string, deep int, closed []string) {
		if known[path] {
			return
		}
		if len(next) == placesMost {
			part = true
			return
		}
		known[path] = true
		next = append(next, place{path, deep, closed})
	}
	list := a.Config().Folders
	for _, f := range list {
		for _, r := range f.Repos {
			if clone := a.cloneOf(f.Path, r); isRepo(clone) {
				add(clone, 0, nil)
			}
		}
	}
	for _, f := range list {
		if f.Root {
			root = f.Path
		}
		if _, err := os.Lstat(f.Path); err != nil { // its disk can be away
			part = true
		} else if top := a.repoAround(f.Path); top == "" || top == f.Path {
			add(f.Path, 0, a.closedFrom(f.Path))
		}
	}
	for i := 0; i < len(next); i++ {
		if ctx.Err() != nil {
			return true
		}
		p := next[i]
		if shut(p.closed, p.path) {
			continue
		}
		if hasGit(p.path) && p.path != root {
			if isRepo(p.path) { // else it is a copy of another one
				clones <- p.path
			}
			continue
		}
		in, err := foldersIn(p.path)
		if err != nil || len(in) == maxFolders || p.deep == placesDeep && len(in) > 0 {
			part = true
		}
		if p.deep < placesDeep {
			for _, e := range in {
				add(filepath.Join(p.path, e.Name), p.deep+1, p.closed)
			}
		}
	}
	return part
}
