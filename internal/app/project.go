package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// A project is a linked folder that a person added: one that is on this computer
// already, or a repository from GitHub that Workmate puts there. Only a person in
// the window of this computer adds one, because agents may then work in it.

// adding is a repository that is on its way to being a project, or that did not
// get there.
type adding struct {
	Repo string `json:"repo"`
	Path string `json:"path"`
	repoNow
}

// projectsAt is where a repository goes if the person names no other place: the
// work folder, else beside the one that was added before, else a folder of
// Workmate in the home folder.
func (a *App) projectsAt() string {
	list := a.Config().Folders
	if i := slices.IndexFunc(list, func(f wire.Folder) bool { return f.Root }); i >= 0 {
		return list[i].Path
	}
	for _, f := range slices.Backward(list) {
		if f.Repo != "" {
			return filepath.Dir(f.Path)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "workmate")
}

// LinkFolder makes a folder a project, as a person at this computer. Agents may
// work there from then on, also if the folder around it is closed.
func (a *App) LinkFolder(path string) error {
	_, err := a.addProject(path, "")
	return err
}

func (a *App) addProject(path, repo string) (string, error) {
	path, err := a.linkable(path)
	if err != nil {
		return "", err
	}
	return path, a.Change(a.Config().Name, true, true, wire.Change{Folder: path, What: wire.Link, Repo: repo, To: wire.Yes}, wire.Change{Folder: path, What: wire.Direct, To: wire.Yes})
}

// AddRepo makes a repository on GitHub a project: a clone of it in a folder on
// this computer, by the name of the repository. It returns where that comes. The
// clone itself takes a while; the window shows how it goes.
func (a *App) AddRepo(ctx context.Context, repo, in string) (string, error) {
	if repoFolder(repo) == "" {
		return "", errRepoName
	}
	if in == "" {
		in = a.projectsAt()
	}
	if !filepath.IsAbs(in) {
		return "", errors.New("choose a folder for this project")
	}
	if err := os.MkdirAll(in, 0o755); err != nil {
		return "", err
	}
	in, err := a.linkable(in)
	if err != nil {
		return "", err
	}
	if git.Inside(ctx, in) {
		return "", errors.New(in + " is a repository itself, or in one. Choose another place")
	}
	path := clonePath(in, repo)
	if err := usable(ctx, path, repo); err != nil {
		return "", err
	}
	if rights.Local(a.Config().Folders, path) {
		return "", errors.New(in + " stays on this computer, so nothing comes there from GitHub. Choose another place")
	}
	a.repos.mu.Lock()
	defer a.repos.mu.Unlock()
	if x := slices.IndexFunc(a.repos.adding, func(x adding) bool { return x.Path == path }); x >= 0 {
		if a.repos.adding[x].Busy {
			return path, nil
		}
		a.repos.adding = slices.Delete(a.repos.adding, x, x+1)
	}
	a.repos.adding = append(a.repos.adding, adding{repo, path, repoNow{Busy: true}})
	a.repos.pending.Go(func() {
		err := a.getRepo(context.Background(), in, repo, false)
		if err == nil {
			_, err = a.addProject(path, repo)
		}
		a.repos.mu.Lock()
		defer a.repos.mu.Unlock()
		a.repos.adding = slices.DeleteFunc(a.repos.adding, func(x adding) bool { return x.Path == path })
		if err != nil {
			a.repos.adding = append(a.repos.adding, adding{repo, path, repoNow{Problem: err.Error()}})
		}
	})
	return path, nil
}

// addingNow lists what is on its way, for the window.
func (a *App) addingNow() []adding {
	a.repos.mu.Lock()
	defer a.repos.mu.Unlock()
	return append([]adding{}, a.repos.adding...)
}

// dropAdding forgets a repository that did not become a project.
func (a *App) dropAdding(path string) {
	a.repos.mu.Lock()
	defer a.repos.mu.Unlock()
	a.repos.adding = slices.DeleteFunc(a.repos.adding, func(x adding) bool { return x.Path == path && !x.Busy })
}

var errRepoName = errors.New("give a repository on GitHub, as owner/name")

// repoFolder is the name of the folder for a repository, or nothing if that
// cannot be a folder of its own.
func repoFolder(repo string) string {
	name := repo[strings.LastIndexByte(repo, '/')+1:]
	if !goodRepo.MatchString(repo) || strings.Trim(name, ".") == "" || strings.HasSuffix(name, ".") || slices.Contains([]string{".git", git.Dir}, strings.ToLower(name)) {
		return ""
	}
	return name
}

// startsAt says at which commit a new session in a folder begins. A project that
// Workmate got from GitHub begins at the newest default branch there, because
// nobody keeps that clone up to date by hand. Any other folder begins at what it
// is on now.
func (a *App) startsAt(ctx context.Context, folder string) string {
	f := rights.Find(a.Config().Folders, folder)
	if f == nil || f.Repo == "" || !isClone(ctx, folder, f.Repo) {
		return "HEAD"
	}
	a.getRepo(ctx, filepath.Dir(folder), f.Repo, true) // without a connection it begins at what is known
	at, err := git.Newest(ctx, folder)
	if err != nil {
		return "HEAD"
	}
	return at
}
