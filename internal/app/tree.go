package app

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/inorder"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// maxFolders is how many folders in one folder show.
const maxFolders = 1000

// aboutTime is how long git may take to tell about one. A test makes it shorter.
var aboutTime = 12 * time.Second

// workable says why a session may not start in a folder, if it may not. The
// folder is a linked one or somewhere in it, and by its real path: a link could
// lead out of it.
func (a *App) workable(path string) error {
	list := a.Config().Folders
	f := rights.Around(list, path)
	if f == nil {
		return errors.New("this folder is not in one that Workmate may work in")
	}
	if err := a.moves.heldAt(path); err != nil {
		return err
	}
	real, err := a.linkable(path)
	if errors.Is(err, fs.ErrNotExist) {
		return errors.New("this folder was not found on this computer: " + path + ". If its disk is not connected, connect it and try again")
	} else if err != nil {
		return err
	}
	if real != path {
		return errors.New("this folder is a link to another one; start in that one")
	}
	if err := a.ofAnother(path, f.Path); err != nil {
		return err
	}
	for _, g := range rulerOf(list).around(path) {
		at := *g
		if at.Path = f.Path; g != f && rights.Wider([]wire.Folder{at}, []wire.Folder{*f}) {
			return errors.New("this folder is also in " + g.Path + ", which has stricter rules; start there")
		}
	}
	rel, err := filepath.Rel(f.Path, path)
	if err != nil || !filepath.IsLocal(rel) {
		return errors.New("this folder is not in one that Workmate may work in")
	}
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part = strings.ToLower(part); part == ".git" || part == git.Dir {
			return errors.New("this folder belongs to git or to Workmate itself")
		}
	}
	return nil
}

// lookIn tells the server which folders are in a folder, and makes one first if
// a person asked for that.
func (a *App) lookIn(ctx context.Context, c wire.Command) {
	if c.Type == wire.Look && c.Text == wire.AskRename && c.Rename != nil {
		a.looksForPhone(ctx, c)
		return
	}
	out := wire.Looked{ID: c.ID, Folders: []wire.Entry{}}
	var err error
	if c.Type == wire.Make {
		if out.Path, err = a.freeIn(c.Folder, c.Text); err == nil {
			if err = os.Mkdir(out.Path, 0o755); errors.Is(err, fs.ErrExist) {
				err = errTaken
			} else if err == nil { // it can have the place of one that is gone
				err = a.settleOpened(ctx, out.Path)
			}
		}
	} else {
		err = a.workable(c.Folder)
	}
	if err == nil {
		out.Folders, err = foldersIn(c.Folder)
	}
	// The folders of a project are not places to begin at. Another repository in
	// it is.
	if out.Repo = err == nil && a.inRepo(c.Folder); out.Repo {
		out.Folders = slices.DeleteFunc(out.Folders, func(e wire.Entry) bool { return !isRepo(filepath.Join(c.Folder, e.Name)) })
	}
	if err == nil && c.Type == wire.Look && (c.Text == wire.AskGitHub || c.Text == wire.AskUnsent) {
		short, cancel := context.WithTimeout(ctx, aboutTime) // the server does not wait longer
		x, why := a.About(short, c.Folder, c.Text == wire.AskUnsent)
		cancel()
		if err = why; err == nil {
			out.About = &x
		}
	}
	if err != nil {
		go a.tellMissing(ctx, false)
		out.Problem = err.Error()
	}
	if b, err := json.Marshal(out); err == nil {
		a.post(ctx, "/api/app/looked", b)
	}
}

// Limits for the list of repositories. A test makes the first shorter.
var reposTime = 27 * time.Second // the server waits a little longer

const aboutSize = 100 // characters of what a repository is about

// tellRepos tells the server, for a person who asks now, what the sign-in of this
// computer can reach on GitHub. None of it goes into a log.
func (a *App) tellRepos(ctx context.Context, c wire.Command) {
	out := wire.Looked{ID: c.ID, Folders: []wire.Entry{}}
	short, cancel := context.WithTimeout(ctx, reposTime)
	defer cancel()
	if err := a.workable(c.Folder); err != nil {
		out.Problem = err.Error()
	} else {
		a.opt.GitHub.Again() // a person can have signed in since the last time
		x := a.onGitHub(short, c.Text)
		out.GitHub = &x
	}
	if b, err := json.Marshal(out); err == nil {
		a.post(ctx, "/api/app/looked", b)
	}
}

// onGitHub is that list, or what is known of one repository that somebody typed.
func (a *App) onGitHub(ctx context.Context, repo string) (out wire.GitHub) {
	out.Repos = []wire.OnGitHub{}
	if out.Signed = a.opt.GitHub.SignedIn(ctx); !out.Signed {
		out.Problem = plainHub(github.ErrNoSignIn)
		return out
	}
	// The disk and GitHub at the same time, because a person waits for both.
	var here map[string]string
	var coming map[string]bool
	var disk sync.WaitGroup
	disk.Go(func() { here, coming, out.Part = a.whereRepos(ctx) })
	list, err := []github.Repo{}, error(nil)
	if repo == "" {
		var owners []github.Owner
		var why error
		disk.Go(func() { owners, why = a.opt.GitHub.Owners(ctx) })
		list, out.More, err = a.opt.GitHub.Repos(ctx)
		disk.Wait()
		for _, o := range owners {
			out.Owners = append(out.Owners, wire.Owner{Name: o.Name, Org: o.Org})
		}
		if err == nil {
			err = why
		}
	} else {
		if err = goodRepoName(repo); err == nil {
			var r github.Repo
			var found bool
			if r, found, err = a.opt.GitHub.Find(ctx, repo); err == nil && !found {
				err = errors.New(notFoundText(repo))
			} else if err == nil {
				list = append(list, r)
			}
		}
		disk.Wait()
	}
	if err != nil {
		out.Problem = plainHub(err)
	}
	for _, r := range list {
		about := []rune(r.About)
		if len(about) > aboutSize {
			about = append(about[:aboutSize-1], '…')
		}
		out.Repos = append(out.Repos, wire.OnGitHub{Name: r.Name, About: string(about), Private: r.Private, Old: r.Old, Fork: r.Fork, Pushed: r.Pushed, Size: r.Size, Push: r.Push})
		name := strings.ToLower(r.Name)
		if at, ok := here[name]; ok {
			if out.Here == nil {
				out.Here = map[string]string{}
			}
			if out.Here[name] = at; coming[name] {
				out.Coming = append(out.Coming, name)
			}
		}
	}
	return out
}

// notFoundText is one message for two things, because GitHub does not tell them apart.
func notFoundText(repo string) string {
	return repo + " was not found on GitHub, or this sign-in may not see it."
}

// plainHub says in plain words why GitHub gave no answer.
func plainHub(err error) string {
	limited, signOn := (*github.Limited)(nil), (*github.SignOn)(nil)
	switch {
	case errors.Is(err, github.ErrNoSignIn):
		return "This computer has no sign-in to GitHub that works. Run gh auth login on this computer, and look again."
	case errors.As(err, &limited) && !limited.Until.IsZero():
		return "GitHub got too many requests and asks to wait until " + limited.Until.Local().Format("15:04") + "."
	case errors.As(err, &limited), errors.As(err, &signOn):
		return err.Error() + "."
	case errors.Is(err, github.ErrUnreachable), errors.Is(err, context.DeadlineExceeded):
		return "GitHub cannot be reached now."
	}
	return err.Error()
}

// isRepo reports whether a folder is the top of a repository of its own. A part
// of another one, such as a submodule, has a file with this name.
func isRepo(path string) bool {
	x, err := os.Lstat(filepath.Join(path, ".git"))
	return err == nil && x.IsDir()
}

// inRepo reports whether a folder is a repository or somewhere in one. The work
// folder never counts: it holds the projects, also when git keeps it.
func (a *App) inRepo(path string) bool { return a.repoAround(path) != "" }

// repoAround gives the folder of that repository, or nothing.
func (a *App) repoAround(path string) string {
	list := a.Config().Folders
	for {
		if f := rights.Around(list, path); f == nil || f.Root && f.Path == path {
			return ""
		}
		if _, err := os.Lstat(filepath.Join(path, ".git")); err == nil {
			return path
		}
		up := filepath.Dir(path)
		if up == path {
			return ""
		}
		path = up
	}
}

// foldersIn lists the folders that a person may want to work in. Links are not
// among them, and neither is what a program keeps for itself.
func foldersIn(path string) ([]wire.Entry, error) {
	list, err := os.ReadDir(path)
	if err != nil {
		return []wire.Entry{}, err
	}
	out := []wire.Entry{}
	for _, e := range list {
		name := e.Name()
		if !e.IsDir() || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "$") || name == "node_modules" || name == "System Volume Information" {
			continue
		}
		if len(out) == maxFolders {
			break
		}
		out = append(out, wire.Entry{Name: name})
	}
	inorder.Sort(out, func(a, b wire.Entry) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out, nil
}

// goodName checks the name of a new folder. It has to work on every system, so
// that the same folder can also be on another computer.
func goodName(name string) error {
	first, _, _ := strings.Cut(strings.ToUpper(name), ".")
	first = strings.TrimRight(first, " ") // Windows does not count those
	port := strings.HasPrefix(first, "COM") || strings.HasPrefix(first, "LPT")
	switch {
	case name == "" || len(name) > 100:
		return errors.New("a name has 1 to 100 characters")
	case strings.ContainsAny(name, `/\:*?"<>|`) || strings.ContainsFunc(name, func(r rune) bool { return r < ' ' || r == 0x7f }):
		return errors.New(`a name cannot have / \ : * ? " < > or | in it`)
	case !wire.Readable(name):
		return errors.New("a name needs a sign that you can see, and none that turns the text around")
	case strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") || strings.TrimSpace(name) != name:
		return errors.New("a name cannot begin or end with a dot or a space")
	case strings.HasPrefix(name, "$") || strings.EqualFold(name, "node_modules") || slices.Contains([]string{"CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$"}, first) ||
		port && slices.Contains([]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³"}, first[3:]):
		return errors.New("this name has a meaning of its own; choose another one")
	}
	return nil
}
