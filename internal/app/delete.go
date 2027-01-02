package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	countTime  = 3 * time.Second // to count what is in a folder; after that it is "more than"
	lookTime   = 30 * time.Second
	mostUnsafe = 50 // repositories to look in
)

// Deleted is a folder that a person deleted. It is moved to a place that stays
// closed for agents, so it can be put back until a person removes it for good.
type Deleted struct {
	ID       string        `json:"id"`
	Path     string        `json:"path"` // where it was
	Dir      string        `json:"dir"`  // where it is now
	At       int64         `json:"at"`
	Rules    []wire.Folder `json:"rules,omitempty"`    // of the folder and what is in it
	Of       string        `json:"of,omitempty"`       // the folder that it was the clone for
	Repo     string        `json:"repo,omitempty"`     // of that repository
	Sessions []string      `json:"sessions,omitempty"` // that were archived with it
}

// Contents is what a person sees before they delete a folder.
type Contents struct {
	Path     string   `json:"path"`
	Files    int      `json:"files"`
	Bytes    int64    `json:"bytes"`
	More     bool     `json:"more,omitempty"`     // there was no time to count everything
	Rules    int      `json:"rules,omitempty"`    // folders in it with rules of their own
	Sessions []string `json:"sessions,omitempty"` // that work in it
	Busy     []string `json:"busy,omitempty"`     // of those
	Unsafe   []Unsafe `json:"unsafe,omitempty"`   // work that is nowhere else
	Loose    bool     `json:"loose,omitempty"`    // linked by itself, not in another linked folder
	Why      string   `json:"why,omitempty"`      // it cannot be deleted
}

// Unsafe is a repository or worktree with work that is only there.
type Unsafe struct {
	Path string `json:"path"`
	git.Unsaved
	Problem string `json:"problem,omitempty"` // it could not be looked at
}

// deletable says why a folder cannot be deleted, if it cannot.
func (a *App) deletable(path string) error {
	if err := a.moves.around(path); err != nil {
		return err
	} else if err := a.workable(path); err != nil {
		return err
	}
	list := a.Config().Folders
	if slices.ContainsFunc(list, func(f wire.Folder) bool { return f.Root && within(path, f.Path) }) {
		return errors.New("this is your work folder; choose another one in Settings first")
	}
	home, _ := os.UserHomeDir()
	if filepath.Dir(path) == path || home != "" && under(path, home) || a.wide(path) {
		return errors.New("this folder holds sign-ins or more than work, so Workmate does not delete it")
	}
	return nil
}

// sessionsIn lists the sessions that work in a folder, or in a copy of a
// repository in it.
func (a *App) sessionsIn(path string) []string {
	a.works.mu.Lock()
	defer a.works.mu.Unlock()
	out := []string{}
	for id, w := range a.works.all {
		if w.Folder != "" && within(path, w.Folder) || slices.ContainsFunc(w.Copies, func(x repoCopy) bool { return within(path, x.Clone) }) {
			out = append(out, id)
		}
	}
	for _, h := range a.works.halts {
		if within(path, h.folder) {
			out = append(out, h.session)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// busyIn lists those that are at work, or have a message on its way to the
// agent.
func (a *App) busyIn(sessions []string) []string {
	live := append(a.preparing(), a.opt.Agent.Live()...) // in the order in which work goes on
	return slices.DeleteFunc(slices.Clone(sessions), func(id string) bool { return !slices.Contains(live, id) })
}

// inTheWay says so if one of these sessions is at work. One that a person deleted
// has nothing left to stop: Workmate only cleans up after it.
func (a *App) inTheWay(sessions []string, text string) error {
	busy := a.busyIn(sessions)
	if len(busy) == 0 {
		return nil
	}
	a.works.mu.Lock()
	defer a.works.mu.Unlock()
	if slices.ContainsFunc(busy, func(id string) bool { return !a.works.leaving[id] }) {
		return errors.New(text)
	}
	return errors.New("Workmate still cleans up after a session in this folder that was deleted. That can take some minutes; try it again after that")
}

// Contents looks at what goes away with a folder.
func (a *App) Contents(ctx context.Context, path string) Contents {
	out := Contents{Path: path}
	if err := a.deletable(path); err != nil {
		out.Why = err.Error()
		return out
	}
	list := a.Config().Folders
	out.Loose = outermost(list, path) == path
	for _, f := range list {
		if f.Path != path && within(path, f.Path) {
			out.Rules++
		}
	}
	out.Sessions = a.sessionsIn(path)
	out.Busy = a.busyIn(out.Sessions)

	ctx, cancel := context.WithTimeout(ctx, lookTime)
	defer cancel()
	until := time.Now().Add(countTime)
	repos := []string{}
	filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			out.More = true // it cannot be read, but it does go away
			return nil
		}
		if time.Now().After(until) || ctx.Err() != nil {
			out.More = true
			return filepath.SkipAll
		}
		if d.Name() == ".git" {
			repos = append(repos, filepath.Dir(p))
		}
		if !d.IsDir() {
			out.Files++
			if st, err := d.Info(); err == nil {
				out.Bytes += st.Size()
			}
		}
		return nil
	})
	if !slices.Contains(repos, path) && git.Inside(ctx, path) {
		repos = append(repos, path) // a part of a project
	}
	for i, r := range repos {
		if i == mostUnsafe {
			out.Unsafe = append(out.Unsafe, Unsafe{Path: path, Problem: "there are more repositories than Workmate looked in"})
			break
		}
		x := Unsafe{Path: r}
		var err error
		if x.Unsaved, err = git.Unsafe(ctx, r); err != nil {
			x.Problem = "Workmate could not see whether everything in it is on GitHub"
		}
		if x.Problem != "" || x.Unsaved != (git.Unsaved{}) {
			out.Unsafe = append(out.Unsafe, x)
		}
	}
	return out
}

// outermost is the linked folder around a path that is in no other one.
func outermost(list []wire.Folder, path string) string {
	out := ""
	for _, f := range list {
		if within(f.Path, path) && (out == "" || within(f.Path, out)) {
			out = f.Path
		}
	}
	return out
}

// aside is where a deleted folder waits. It is on the same disk, so that moving
// it is one step that happens or does not.
func aside(list []wire.Folder, path, id string) string {
	if top := outermost(list, path); top != path {
		return filepath.Join(top, git.Dir, "deleted", id)
	}
	return filepath.Join(filepath.Dir(path), git.Beside, id)
}

// move renames a folder. On Windows a program that just stopped, or one that
// looks for viruses, can hold it for a moment.
func move(from, to string) error {
	var err error
	for range 10 {
		if err = os.Rename(from, to); err == nil || runtime.GOOS != "windows" {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	var x *os.LinkError
	if errors.As(err, &x) {
		err = x.Err
	}
	return err
}

// moving is git.Moving, with an error that says what to do.
func moving(f func() error) error {
	err := git.Moving(f)
	if errors.Is(err, git.ErrBusy) {
		return errors.New("nothing changed: Workmate is still at work on a copy of a repository. That can take some minutes; try it again after that")
	}
	return err
}

// DeleteFolder takes a folder away, after a person at this computer saw what is
// in it. The sessions are those that the window archives with it.
func (a *App) DeleteFolder(ctx context.Context, path string, sessions []string) error {
	defer func() { go a.tellMissing(context.Background(), false) }()
	a.setup.Lock()
	defer a.setup.Unlock()
	if err := a.deletable(path); err != nil {
		return err
	}
	if a.isSending(path) {
		return errSending
	}
	in := a.sessionsIn(path)
	if err := a.inTheWay(in, "a session is still at work in this folder; stop it first"); err != nil {
		return err
	}
	cfg := a.Config()
	x := Deleted{ID: store.NewID(), Path: path, At: time.Now().UnixMilli()}
	x.Dir = aside(cfg.Folders, path, x.ID)
	if err := git.Plain(x.Dir); err != nil {
		return fmt.Errorf("nothing is deleted: %w", err)
	}
	for _, id := range sessions {
		if slices.Contains(in, id) {
			x.Sessions = append(x.Sessions, id)
		}
	}
	now := rights.Clone(cfg.Folders)
	now = slices.DeleteFunc(now, func(f wire.Folder) bool {
		if !within(path, f.Path) {
			return false
		}
		f.Local = f.Local || f.OnlyFor != "" // such a yes is for the folder that was there
		x.Rules = append(x.Rules, f)
		return true
	})
	for i := range now {
		f := &now[i]
		f.Repos = slices.DeleteFunc(f.Repos, func(r string) bool {
			if clonePath(f.Path, r) != path {
				return false
			}
			x.Of, x.Repo = f.Path, r
			return true
		})
	}
	for _, id := range in {
		a.opt.Agent.Stop(id) // one that waits still holds the folder on Windows
	}
	if err := os.MkdirAll(x.Dir, 0o700); err != nil {
		return err
	}
	if top := outermost(cfg.Folders, path); top != path {
		git.Hide(ctx, top)
	}
	// Known first, so that the new place is closed from the beginning, and git forgets no copy
	// that is in it.
	if err := moving(func() error {
		if err := a.keep(func(c *Config) { c.Deleted = append(slices.Clone(c.Deleted), x) }); err != nil {
			os.Remove(x.Dir)
			return err
		}
		if err := move(path, filepath.Join(x.Dir, filepath.Base(path))); err != nil {
			a.letGo(x)
			return errors.New("nothing is deleted: another program uses this folder, or it cannot be moved (" + err.Error() + ")")
		}
		return nil
	}); err != nil {
		os.Remove(x.Dir) // only if nothing is in it
		os.Remove(filepath.Dir(x.Dir))
		return err
	}
	// An agent that runs was told which places are closed before this one was.
	a.works.mu.Lock()
	around := []string{}
	for id, w := range a.works.all {
		if w.Place == wire.Direct && w.Folder != "" && within(w.Folder, x.Dir) {
			around = append(around, id)
		}
	}
	a.works.mu.Unlock()
	for _, id := range around {
		a.opt.Agent.Renew(id, "")
	}
	now = rights.Fill(now, a.setting())
	return a.replace(cfg.Name, "", now, append([]string{path + ": deleted, and it can be put back"}, rights.Describe(cfg.Folders, now, a.accountName)...))
}

func (a *App) letGo(x Deleted) error {
	os.Remove(x.Dir)
	os.Remove(filepath.Dir(x.Dir)) // if it is empty
	return a.keep(func(c *Config) {
		c.Deleted = slices.DeleteFunc(slices.Clone(c.Deleted), func(y Deleted) bool { return y.ID == x.ID })
	})
}

// DeletedFolders lists what can be put back, the last one first.
func (a *App) DeletedFolders() []Deleted {
	out := slices.DeleteFunc(slices.Clone(a.Config().Deleted), func(x Deleted) bool {
		_, err := os.Lstat(filepath.Join(x.Dir, filepath.Base(x.Path)))
		return errors.Is(err, fs.ErrNotExist)
	})
	slices.Reverse(out)
	return append([]Deleted{}, out...)
}

func (a *App) deleted(id string) (Deleted, error) {
	for _, x := range a.Config().Deleted {
		if x.ID == id {
			return x, nil
		}
	}
	return Deleted{}, errors.New("this folder is not among the deleted ones any more")
}

// PutBack brings a deleted folder back, with its rules.
func (a *App) PutBack(id string) (Deleted, error) {
	defer func() { go a.tellMissing(context.Background(), false) }()
	a.setup.Lock()
	defer a.setup.Unlock()
	x, err := a.deleted(id)
	if err != nil {
		return x, err
	} else if err := errors.Join(a.moves.around(x.Path), a.moves.around(x.Dir)); err != nil {
		return x, err
	}
	if err := git.Plain(x.Dir); err != nil {
		return x, fmt.Errorf("nothing is put back: %w", err)
	}
	if _, err := os.Lstat(x.Path); err == nil {
		return x, errors.New("there is something else at " + x.Path + " now; rename that first")
	}
	up, err := filepath.EvalSymlinks(filepath.Dir(x.Path))
	if err != nil || up != filepath.Dir(x.Path) {
		return x, errors.New("the folder it was in is not there any more: " + filepath.Dir(x.Path))
	}
	if err := moving(func() error {
		if err := move(filepath.Join(x.Dir, filepath.Base(x.Path)), x.Path); err != nil {
			return errors.New("it could not be moved back: " + err.Error())
		}
		return nil
	}); err != nil {
		return x, err
	}
	if err := a.letGo(x); err != nil {
		return x, err
	}
	cfg := a.Config()
	now, s := rights.Clone(cfg.Folders), a.setting()
	local := rights.Local(now, x.Path) // unlinked in the meantime, so what is in it too
	for _, f := range rights.Clone(x.Rules) {
		if rights.Find(now, f.Path) == nil {
			f.Root, f.Local, f.LocalAround = false, f.Local || local || f.OnlyFor != "", false
			a.known(&f)
			now = append(now, f)
		}
	}
	if f := rights.Find(now, x.Of); f != nil && !f.Local && !slices.ContainsFunc(f.Repos, func(r string) bool { return strings.EqualFold(r, x.Repo) }) {
		f.Repos = append(f.Repos, x.Repo)
	}
	now = rights.Fill(now, s)
	if f := rights.Find(now, x.Of); x.Repo != "" && (f == nil || !hasRepo(f, x.Repo)) {
		now = rights.Shut(now, x.Path, s) // a clone that is not linked any more
	}
	return x, a.replace(cfg.Name, "", now, append([]string{x.Path + ": put back"}, rights.Describe(cfg.Folders, now, a.accountName)...))
}

// known leaves out the rules for accounts that are gone.
func (a *App) known(f *wire.Folder) {
	list := a.Config().Accounts
	for id := range f.Who {
		if !slices.ContainsFunc(list, func(x agent.Account) bool { return x.ID == id }) {
			delete(f.Who, id)
			delete(f.Models, id)
			delete(f.Known, id)
			delete(f.Always, id)
			delete(f.Off, id)
			delete(f.Set, id)
		}
	}
}

// RemoveDeleted removes a deleted folder for good.
func (a *App) RemoveDeleted(id string) error {
	defer func() { go a.tellMissing(context.Background(), false) }()
	a.setup.Lock()
	defer a.setup.Unlock()
	x, err := a.deleted(id)
	if err != nil {
		return err
	} else if err := a.moves.around(x.Dir); err != nil {
		return err
	}
	if err := git.Plain(x.Dir); err != nil {
		return fmt.Errorf("nothing is removed: %w", err)
	}
	// Not in git.Moving: what is still there of a copy waits, and what is gone may be forgotten.
	if err := os.RemoveAll(x.Dir); err != nil {
		return errors.New("not everything could be removed; try it again: " + err.Error())
	}
	// Nor can a name that it got be put back: a new folder can come at its place.
	if err := a.keep(func(c *Config) { c.Went = c.leftWith(x.Path) }); err != nil {
		return err
	}
	return a.letGo(x)
}

// About tells the page of a folder what that has to do with GitHub, and with
// only also which work is nowhere else.
func (a *App) About(ctx context.Context, path string, only bool) (out wire.About, err error) {
	if err = a.workable(path); err != nil {
		return out, err
	}
	out.Git = hasGit(path)
	if top := a.repoAround(path); top != "" && !out.Git {
		out.In, out.Top = true, top
	}
	if out.Git || out.In {
		if out.Repos, out.Elsewhere, out.Unsent, err = git.Linked(ctx, path); err != nil {
			out.Problem = "Workmate cannot see where this folder is linked to: git cannot read it, or not in time"
		}
		if only {
			x, err := git.OnlyHere(ctx, path)
			if err != nil {
				x = wire.Only{Problem: "Workmate could not see whether everything in it is on GitHub"}
			}
			x.Sessions = a.withCopy(path)
			out.Only = &x
		}
	}
	list, err := os.ReadDir(path)
	out.Empty = err == nil && !slices.ContainsFunc(list, func(e os.DirEntry) bool { return e.Name() != git.Dir })
	out.Holds = !out.Git && !out.In && slices.ContainsFunc(list, func(e os.DirEntry) bool { return e.IsDir() && isRepo(filepath.Join(path, e.Name())) })
	return out, nil
}

// withCopy lists the sessions that have a copy of a repository, or work in it.
func (a *App) withCopy(repo string) []string {
	a.works.mu.Lock()
	defer a.works.mu.Unlock()
	out := []string{}
	for id, w := range a.works.all {
		if w.Folder != "" && within(repo, w.Folder) || slices.ContainsFunc(w.Copies, func(x repoCopy) bool { return within(repo, x.Clone) }) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// BeginGit begins git in an empty folder, for work that stays on this computer
// and away from GitHub.
func (a *App) BeginGit(ctx context.Context, path string) error {
	x, err := a.About(ctx, path, false)
	if err != nil {
		return err
	}
	if !x.Empty || x.Git || x.In {
		return errors.New("this folder is not empty, or it is in git already")
	}
	if err := git.Init(ctx, path); err != nil {
		return err
	}
	if rights.Local(a.Config().Folders, path) {
		return nil
	}
	return a.ChangeHere(wire.Change{Folder: path, What: wire.Local, To: wire.Yes})
}

// ChangeHere is a change by a person in the window of this computer. What is
// about GitHub belongs to the folder itself, so one that follows the rules of a
// folder around it first gets the same rules of its own.
func (a *App) ChangeHere(c wire.Change) error {
	changes, err := a.changesHere(c)
	if err != nil {
		return err
	}
	return a.Change(a.Config().Name, true, true, changes...)
}

// changesHere gives all that such a change does.
func (a *App) changesHere(c wire.Change) ([]wire.Change, error) {
	list := a.Config().Folders
	c.Folder = a.moves.ruled(list, c.Folder)
	list = a.moves.own(list, c.Folder, a.setting())
	changes := []wire.Change{c}
	if (c.What == wire.Local || c.What == wire.Repo) && rights.Find(list, c.Folder) == nil && rights.Around(list, c.Folder) != nil {
		if err := a.workable(c.Folder); err != nil {
			return nil, err
		}
		changes = slices.Insert(changes, 0, wire.Change{Folder: c.Folder, What: wire.Link, To: wire.Yes})
	}
	// Whoever links a repository to an unlinked folder without any, links that.
	if f := rights.Around(list, c.Folder); c.What == wire.Repo && c.To == wire.Yes && f != nil && f.Local && (f.Path != c.Folder || len(f.Repos) == 0) {
		changes = slices.Insert(changes, len(changes)-1, wire.Change{Folder: c.Folder, What: wire.Local, To: wire.No})
	}
	return changes, nil
}
