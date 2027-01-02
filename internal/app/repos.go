package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// repos is how the clones of the linked repositories are doing.
type repos struct {
	mu   sync.Mutex
	all  map[string]repoNow
	lock map[string]chan struct{} // one at a time works on a clone
	room chan struct{}            // for each clone that is being fetched

	pending sync.WaitGroup
	busy    sync.WaitGroup // clones that end with the app; mu is held to add one
	over    bool           // the app waits for the last ones, so none begins

	seen seenRepos
}

// maxClones is how many repositories are fetched at the same time.
const maxClones = 4

type repoNow struct {
	Busy    bool   `json:"busy,omitempty"`
	Problem string `json:"problem,omitempty"`
}

// repoCopy is what a session has of one linked repository.
type repoCopy struct {
	Repo     string   `json:"repo"`               // owner/name
	Clone    string   `json:"clone"`              // in the linked folder
	Dir      string   `json:"dir"`                // of the session, on this computer or in the sandbox
	Start    string   `json:"start,omitempty"`    // the commit it began at
	Base     string   `json:"base,omitempty"`     // the last commit that is outside the sandbox
	Repos    []string `json:"repos,omitempty"`    // on GitHub
	Branches []string `json:"branches,omitempty"` // that the session committed on
}

func hasGit(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

// clonePath is where the clone of a repository is: in the folder, by its name.
func clonePath(folder, repo string) string {
	return filepath.Join(folder, repo[strings.LastIndexByte(repo, '/')+1:])
}

// cloneOf is clonePath as the disk writes it, which is how rules name a folder.
func (a *App) cloneOf(folder, repo string) string {
	path := clonePath(folder, repo)
	if real, err := a.linkable(path); err == nil {
		return real
	}
	return path
}

func hasRepo(f *wire.Folder, repo string) bool {
	return slices.ContainsFunc(f.Repos, func(r string) bool { return strings.EqualFold(r, repo) })
}

// isClone reports whether a folder is a clone of a repository on GitHub.
func isClone(ctx context.Context, dir, repo string) bool {
	if !hasGit(dir) {
		return false
	}
	list, _ := git.GitHub(ctx, dir)
	return slices.ContainsFunc(list, func(r string) bool { return strings.EqualFold(r, repo) })
}

func goodRepoName(repo string) error {
	name := repo[strings.LastIndexByte(repo, '/')+1:]
	if !goodRepo.MatchString(repo) || strings.Trim(name, ".") == "" || strings.HasSuffix(name, ".") || slices.Contains([]string{".git", git.Dir}, strings.ToLower(name)) {
		return errors.New("give a repository on GitHub, as owner/name")
	}
	return nil
}

// linkableRepo says why a repository cannot belong to a folder, if it cannot. A folder
// that is shut is not looked at.
func (a *App) linkableRepo(f *wire.Folder, repo string, shut bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if f.Local {
		return errors.New("this folder is unlinked from GitHub; link it again first")
	}
	if f.OnlyFor != "" {
		return errors.New("this folder is only linked to " + f.OnlyFor + ", because the one around it is unlinked from GitHub")
	}
	if err := goodRepoName(repo); err != nil {
		return err
	}
	if !shut && isClone(ctx, f.Path, repo) {
		return errors.New("this folder is that repository already, so there is nothing to link")
	}
	if !shut && git.Inside(ctx, f.Path) {
		return errors.New("this folder is part of a repository itself; link " + repo + " to a folder without git, such as the one above it")
	}
	for _, r := range f.Repos {
		if !strings.EqualFold(r, repo) && strings.EqualFold(clonePath("", r), clonePath("", repo)) {
			return errors.New(r + " has the same name, so both would need the same folder")
		}
	}
	if shut {
		return nil
	}
	return usable(ctx, clonePath(f.Path, repo), repo)
}

// usable checks the place for a clone: free, or that clone already.
func usable(ctx context.Context, dir, repo string) error {
	st, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if st.IsDir() {
		if isClone(ctx, dir, repo) {
			return nil
		}
		if list, err := os.ReadDir(dir); err == nil && len(list) == 0 {
			return nil
		}
	}
	return taken(dir)
}

func taken(dir string) error {
	return errors.New("there is something else at " + dir + ", and Workmate does not write over it")
}

// getRepo makes sure that the clone is there, and with newest that it knows
// the newest commits. Without a connection an older clone does as well.
func (a *App) getRepo(ctx context.Context, folder, repo string, newest bool) error {
	dir := clonePath(folder, repo)
	done, err := a.awaitClone(ctx, dir) // that can take as long as another clone
	if err != nil {
		return errors.New(repo + " could not be fetched from GitHub. " + plainClone(err))
	}
	defer done()
	if err := usable(ctx, dir, repo); err != nil {
		return a.repoSays(dir, false, err)
	}
	if !hasGit(dir) {
		return a.repoSays(dir, false, a.cloneRepo(ctx, folder, repo, dir))
	}
	if newest && !a.staysAway(folder, dir) {
		url, token := a.opt.GitHub.Access(ctx, repo)
		short, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		git.Fetch(short, dir, a.opt.Dir, url, token)
	}
	return a.repoSays(dir, false, nil)
}

// staysAway reports whether a clone stays away from GitHub, by the folder it is in or
// by rules of its own.
func (a *App) staysAway(folder, dir string) bool {
	list := a.Config().Folders
	return rights.Local(list, folder) || rights.Local(list, dir)
}

// cloneRepo gets a clone that is not there, once there is room for it. The caller
// holds the clone.
func (a *App) cloneRepo(ctx context.Context, folder, repo, dir string) error {
	may := func() error {
		if a.staysAway(folder, dir) {
			return errors.New("this folder stays on this computer, so " + repo + " is not fetched from GitHub")
		}
		return a.linkedStill(folder, repo)
	}
	wrong := func(err error) error {
		return errors.New(repo + " could not be fetched from GitHub. " + plainClone(err))
	}
	if err := may(); err != nil {
		return err
	}
	a.repoSays(dir, true, nil)
	ctx, ended, err := a.untilQuit(ctx)
	if err != nil {
		return wrong(err)
	}
	defer ended()
	select {
	case a.repos.room <- struct{}{}:
		defer func() { <-a.repos.room }()
	case <-ctx.Done():
		return wrong(ctx.Err())
	}
	if err := may(); err != nil { // the wait can have been long
		return err
	}
	url, token := a.opt.GitHub.Access(ctx, repo)
	err = git.Clone(ctx, url, filepath.Join(folder, git.Dir, "clone-"+filepath.Base(dir)), dir, token)
	if errors.Is(err, git.ErrTaken) {
		return taken(dir)
	} else if err != nil {
		return wrong(err)
	}
	if err := a.settleOpened(ctx, dir); err != nil { // it can have the place of one that is gone
		return err
	}
	return a.linkedStill(folder, repo)
}

// untilQuit gives work that ends with the app, so that nothing goes on without it.
// Closing waits until the function is called. Once the app closes, nothing begins.
func (a *App) untilQuit(ctx context.Context) (context.Context, func(), error) {
	a.repos.mu.Lock()
	over := a.repos.over || a.quitting()
	if !over {
		a.repos.busy.Add(1)
	}
	a.repos.mu.Unlock()
	if over {
		return nil, nil, context.Canceled
	}
	ctx, stop := context.WithCancel(ctx)
	go func() {
		select {
		case <-a.desks.quit:
			stop()
		case <-ctx.Done():
		}
	}()
	return ctx, func() { stop(); a.repos.busy.Done() }, nil
}

// endClones waits, after Quit, until nothing of untilQuit is left.
func (a *App) endClones() {
	a.repos.mu.Lock()
	a.repos.over = true // one that ends and one that begins may not go together with the wait
	a.repos.mu.Unlock()
	a.repos.busy.Wait()
}

// plainClone says in plain words what kept a clone from coming.
func plainClone(err error) string {
	bad := (*git.BadName)(nil)
	switch {
	case errors.Is(err, context.Canceled):
		return "It was stopped."
	case errors.Is(err, git.ErrStill):
		return "The connection stood still, so it was ended."
	case errors.Is(err, git.ErrFull):
		return "The disk is full."
	case errors.As(err, &bad):
		return "It holds a file name that this computer cannot have: " + bad.Name
	}
	return err.Error()
}

// linkedStill says so if a repository was unlinked while something waited for it.
func (a *App) linkedStill(folder, repo string) error {
	if f := rights.Find(a.Config().Folders, folder); f == nil || !hasRepo(f, repo) {
		return errors.New(repo + " is not linked any more")
	}
	return a.moves.heldAt(folder)
}

// holdClone waits until nobody else works on a clone. The function lets go of it.
func (a *App) holdClone(dir string) func() {
	done, _ := a.awaitClone(context.Background(), dir)
	return done
}

// awaitClone is holdClone for somebody who can be stopped meanwhile. A place is the
// same one with other capitals.
func (a *App) awaitClone(ctx context.Context, dir string) (done func(), err error) {
	s, place := &a.repos, strings.ToLower(dir)
	s.mu.Lock()
	if s.lock[place] == nil {
		s.lock[place] = make(chan struct{}, 1)
	}
	one := s.lock[place]
	s.mu.Unlock()
	select {
	case one <- struct{}{}:
		return func() { <-one }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// settleClone looks at a clone that was unlinked while it was not there, once nobody
// fetches it any more. One that came keeps the rules it has. If it surely never comes,
// those go: they would be about a folder that does not exist.
func (a *App) settleClone(clone string) {
	defer a.holdClone(clone)()
	a.setup.Lock()
	defer a.setup.Unlock()
	cfg := a.Config()
	if !slices.Contains(cfg.Closing, clone) {
		return
	}
	if !hasGit(clone) {
		// A disk that is away can leave an empty folder, so that says nothing.
		_, err := os.Lstat(clone)
		if in, _ := os.ReadDir(filepath.Dir(clone)); !errors.Is(err, os.ErrNotExist) || len(in) == 0 {
			return
		}
		if now := rights.Follow(rights.Clone(cfg.Folders), clone, a.setting()); rights.Find(now, clone) == nil {
			a.replace(cfg.Name, "", now, []string{clone + ": is not there, so it has no rules any more"})
			return
		}
	}
	a.keep(func(c *Config) {
		c.Closing = slices.DeleteFunc(slices.Clone(c.Closing), func(x string) bool { return x == clone })
	})
}

func (a *App) repoSays(dir string, busy bool, err error) error {
	now := repoNow{Busy: busy}
	if err != nil {
		now.Problem = err.Error()
	}
	a.repos.mu.Lock()
	defer a.repos.mu.Unlock()
	a.repos.all[dir] = now
	return err
}

// expectRepos shows what is not there yet as on its way, before getRepos comes to it.
func (a *App) expectRepos() {
	for _, f := range a.Config().Folders {
		for _, r := range f.Repos {
			if dir := clonePath(f.Path, r); !hasGit(dir) {
				a.repoSays(dir, true, nil)
			}
		}
	}
}

// startRepos is getRepos for somebody who does not wait for it.
func (a *App) startRepos() {
	a.expectRepos()
	a.repos.pending.Go(func() { a.getRepos(context.Background()) })
}

// getRepos clones what is linked and not there yet. A slow one holds up no other,
// and also not what is still to be settled of another one.
func (a *App) getRepos(ctx context.Context) {
	cfg, all := a.Config(), sync.WaitGroup{}
	here := []func(){}
	for _, f := range cfg.Folders {
		for _, r := range f.Repos {
			get := func() { a.getRepo(ctx, f.Path, r, false) } // the settings show what went wrong
			if hasGit(clonePath(f.Path, r)) {
				here = append(here, get)
			} else {
				all.Go(get)
			}
		}
	}
	for _, clone := range cfg.Closing {
		all.Go(func() { a.settleClone(clone) })
	}
	for _, look := range here { // one by one, because each starts git
		look()
	}
	all.Wait()
}

// repoState tells the window how the clones are doing, by folder and name.
func (a *App) repoState() map[string]map[string]repoNow {
	out := map[string]map[string]repoNow{}
	a.repos.mu.Lock()
	defer a.repos.mu.Unlock()
	for _, f := range a.Config().Folders {
		for _, r := range f.Repos {
			if out[f.Path] == nil {
				out[f.Path] = map[string]repoNow{}
			}
			out[f.Path][r] = a.repos.all[clonePath(f.Path, r)]
		}
	}
	return out
}

// withGit lists the linked folders that are a repository themselves.
func (a *App) withGit() []string {
	out := []string{}
	for _, f := range a.Config().Folders {
		if hasGit(f.Path) {
			out = append(out, f.Path)
		}
	}
	return out
}

// reposFor returns the folder whose repositories a session gets.
func reposFor(list []wire.Folder, w work) *wire.Folder {
	return rights.ReposFor(list, w.Folder, w.Account, w.Real)
}

// lets reports whether a session may use what is in a linked folder.
func lets(list []wire.Folder, f *wire.Folder, w work) bool {
	return rights.Lets(list, f, w.Folder, w.Account, w.Real)
}

// keepsCopies says why a session may not go on with the copies that it has, if it may
// not: its model never may work in one of those clones, or in the folder that it is
// linked to. If that is kept for some models, one that asks first there may not either,
// because nobody is asked about a copy.
//
// Leaving out only that copy would be no wall: a command reaches it, and a sandbox holds
// it. It can also have work that is nowhere else. So it stays as it is, and the session
// goes on once a model does that may.
func keepsCopies(list []wire.Folder, w work) error {
	for _, x := range w.Copies {
		for _, at := range []string{x.Clone, filepath.Dir(x.Clone)} {
			f := rights.Around(list, at)
			if f == nil || rights.Reach(f, w.Account, w.Real) != wire.No && (!rights.Strict(f, w.Account) || lets(list, f, w)) {
				continue
			}
			return errors.New("this session has a copy of " + x.Repo + ", and " + whyNoCopy(f, w))
		}
	}
	return nil
}

// whyNoCopy says why a session may not go on with a copy of what is in a folder, and
// what helps. Only a model of its own account with a yes there does: nobody is asked
// about a copy.
func whyNoCopy(f *wire.Folder, w work) string {
	const stays = ". The copy stays as it is. "
	yes, never := []string{}, rights.Strict(f, w.Account)
	for _, m := range slices.Sorted(maps.Keys(f.Models[w.Account])) {
		level := rights.Level(f, w.Account, m)
		never = never && level == wire.No
		if level == wire.Yes {
			yes = append(yes, m)
		}
	}
	names := strings.Join(yes, ", ")
	switch {
	case never:
		return "this account may not work there" + stays + "Choose an account that may, or begin a new session"
	case rights.Level(f, w.Account, w.Real) == wire.Asks:
		if names != "" {
			names = "Models with a yes there: " + names + ". "
		}
		return w.Real + " asks first there, which is not possible for a copy" + stays + names + "This one can go on after a yes in the Workmate window of that computer. Or begin a new session"
	case !rights.Strict(f, w.Account):
		return "this model may not work there" + stays + "Choose a model that may, or begin a new session"
	case names == "":
		return "this model may not work there, and no model of this account has a yes there" + stays + "You give one in the Workmate window of that computer. Or begin a new session"
	}
	return "this model may not work there; only these models may: " + names + stays + "Choose a model that may, or begin a new session"
}

// withRepos reports whether a session works in copies of linked repositories.
// A folder that is a repository or in one does not need those.
func (a *App) withRepos(ctx context.Context, c wire.Command) bool {
	w := a.works.get(c.Session)
	if c.Apart || w.Apart {
		return false
	}
	if len(w.Copies) > 0 {
		return true
	}
	return w.Dir == "" && w.Box == "" && c.Agent == "" && reposFor(a.rules(w), w) != nil && !git.Inside(ctx, c.Folder)
}

// copiesFor gives the copies that a session works in: those that it has, and one of each linked
// repository that it may use, in dir. Without any it cannot begin. This only looks at the rules.
func copiesFor(list []wire.Folder, w work, dir func(name string) string) ([]repoCopy, error) {
	if err := keepsCopies(list, w); err != nil { // the rules can have changed since the message was let in
		return nil, err
	}
	want := slices.Clone(w.Copies)
	if f := reposFor(list, w); f != nil {
		for _, r := range f.Repos {
			clone := clonePath(f.Path, r)
			if !rights.LetsClone(list, clone, w.Folder, w.Account, w.Real) {
				continue
			}
			if !slices.ContainsFunc(want, func(x repoCopy) bool { return x.Clone == clone }) {
				want = append(want, repoCopy{Repo: r, Clone: clone, Dir: dir(filepath.Base(clone))})
			}
		}
	}
	if len(want) == 0 {
		return nil, errors.New("this account may not work in the repositories of this folder")
	}
	return want, nil
}

// copyRepos gives a session its own copy of each linked repository, in dir.
// What it has already stays as it is, and one that was linked later is added.
// The function copy makes one, and returns the commit it begins at.
func (a *App) copyRepos(ctx context.Context, c wire.Command, dir func(name string) string, there func(dir string) bool, copy func(clone, dir string) (string, error)) error {
	w := a.works.get(c.Session)
	known := w.Copies
	want, err := copiesFor(a.rules(w), w, dir)
	if err != nil {
		return err
	}
	has := func(x repoCopy) bool {
		return slices.ContainsFunc(known, func(y repoCopy) bool { return y.Clone == x.Clone })
	}
	want = slices.DeleteFunc(want, func(x repoCopy) bool { return has(x) && there(x.Dir) })
	// All at once, because each has to wait for GitHub.
	problems := make([]error, len(want))
	var all sync.WaitGroup
	for i, x := range want {
		all.Go(func() {
			folder := filepath.Dir(x.Clone)
			if problems[i] = a.getRepo(ctx, folder, x.Repo, true); problems[i] == nil && !has(x) {
				problems[i] = a.linkedStill(folder, x.Repo)
			}
		})
	}
	all.Wait()
	// Getting them took as long as something moved. Copying them has a limit.
	ctx, cancel := context.WithTimeout(ctx, copyTime)
	defer cancel()
	for i, x := range want {
		if problems[i] != nil {
			if len(known) > 0 && !has(x) {
				continue // it was linked later; the session goes on without it
			}
			return problems[i]
		}
		start, err := copy(x.Clone, x.Dir)
		if err != nil {
			return errors.New("this session could not get its own copy of " + x.Repo + ". " + err.Error())
		}
		a.works.change(c.Session, func(w *work) {
			w.Copies = slices.Clone(w.Copies)
			if i := slices.IndexFunc(w.Copies, func(y repoCopy) bool { return y.Clone == x.Clone }); i >= 0 {
				w.Copies[i].Base = start
				return
			}
			x.Start, x.Base = start, start
			w.Copies = append(w.Copies, x)
		})
	}
	return nil
}

// mendTime is how long git may take to mend the copies of a session. A test makes it shorter.
var mendTime = copyTime

// mendCopies does mend for each copy that a session has directly on the computer. As in place,
// this has a limit: a folder that gets another place waits for it.
func (a *App) mendCopies(ctx context.Context, session string) (err error) {
	short, cancel := context.WithTimeout(ctx, mendTime)
	defer cancel()
	w := a.works.get(session)
	for _, x := range w.Copies {
		err = errors.Join(err, a.mend(short, x.Clone, x.Dir))
	}
	if len(w.Copies) == 0 && w.Dir != "" {
		err = a.mend(short, w.Folder, w.Dir)
	}
	return err
}

// placeRepos is place for a folder with linked repositories: each has its own
// copy beside the others, in one folder of the session.
func (a *App) placeRepos(ctx context.Context, c wire.Command) (string, error) {
	name, branch := ownBranch(c.Session)
	top := filepath.Join(c.Folder, git.Dir, name)
	if err := a.mendCopies(ctx, c.Session); err != nil {
		return "", err
	}
	err := a.copyRepos(ctx, c, func(name string) string { return filepath.Join(top, name) }, hasGit, func(clone, dir string) (string, error) {
		at, err := git.Newest(ctx, clone)
		if err != nil {
			return "", err
		}
		if _, err := git.WorktreeFrom(ctx, clone, dir, branch, at, a.copiesOf(clone)); err != nil {
			return "", err
		}
		return git.Commit(ctx, dir, "HEAD")
	})
	if err != nil {
		return "", err
	}
	a.works.change(c.Session, func(w *work) { w.Dir = top })
	a.onBranch(c.Session, branch, c.Branch, top, c.Dir, "")
	return top, nil
}

// fillRepos is fill for a folder with linked repositories.
func (a *App) fillRepos(ctx context.Context, b *box.Box, c wire.Command, top, branch string) error {
	if err := b.Folder(ctx, top); err != nil {
		return err
	}
	inBox := func(dir string) string { return strings.TrimPrefix(dir, box.Work+"/") }
	return a.copyRepos(ctx, c, func(name string) string { return path.Join(box.Work, top, name) },
		func(dir string) bool { return b.Has(ctx, inBox(dir)) },
		func(clone, dir string) (string, error) {
			at, err := git.Newest(ctx, clone)
			if err == nil { // a bundle needs a branch
				err = git.Start(ctx, clone, branch, at)
			}
			if err != nil {
				return "", err
			}
			return a.fill(ctx, b, clone, c.Account, a.works.get(c.Session).Real, inBox(dir), branch)
		})
}

// hiddenCopies lists what stays closed in the copies of a session, because it
// is closed in the clones.
func (a *App) hiddenCopies(w work) []string {
	out := []string{}
	for _, x := range w.Copies {
		for _, h := range a.hidden(a.rules(w), x.Clone, w.Account, w.Real) {
			if rel, err := filepath.Rel(x.Clone, h); err == nil {
				out = append(out, filepath.Join(x.Dir, rel))
			}
		}
	}
	return out
}

// loose reports whether a path is a file of the linked folder itself, beside
// the clones. Those files have no copy, so sessions share them.
func (a *App) loose(w work, file string) bool {
	folder, err := filepath.EvalSymlinks(w.Folder)
	if err != nil || !filepath.IsAbs(file) {
		return false
	}
	real, err := a.realOf(w, file)
	if err != nil || !within(folder, real) || real == folder {
		return false
	}
	rel, _ := filepath.Rel(folder, real)
	for _, s := range strings.Split(filepath.ToSlash(rel), "/") {
		if protected(s) {
			return false
		}
	}
	for dir := real; dir != folder; dir = filepath.Dir(dir) {
		if hasGit(dir) {
			return false
		}
	}
	// Another folder with rules of its own is not part of this one.
	return !slices.ContainsFunc(a.rules(w), func(f wire.Folder) bool {
		return f.Path != w.Folder && within(w.Folder, f.Path) && within(f.Path, real)
	})
}

// ownerLevel is what a session may do in the folder that a repository is
// linked to. That can be a folder around the one of the session.
func (a *App) ownerLevel(x repoCopy, w work) wire.Rule {
	list := a.rules(w)
	f := rights.Find(list, filepath.Dir(x.Clone))
	if f == nil || !lets(list, f, w) || !slices.Contains(f.Repos, x.Repo) {
		return wire.Rule{Write: wire.No, Push: wire.No}
	}
	return rights.Of(f, w.Account)
}

// bringsCopy reports whether the commits of a session come out of the sandbox to one of the linked
// repositories.
func (a *App) bringsCopy(x repoCopy, w work) bool { return a.ownerLevel(x, w).Write != wire.No }

// mayPushCopy is mayPush for one of the linked repositories.
func (a *App) mayPushCopy(w work, x repoCopy) string {
	if list := a.Config().Folders; localCopy(list, x) || !reaches(list, w, x.Repo, x) {
		return wire.No
	}
	r := a.ownerLevel(x, w)
	level := rights.Least(a.mayPush(w), rights.Least(r.Push, rights.Least(r.Write, wire.Yes)))
	for _, f := range copyRules(a.rules(w), x.Clone) {
		level = rights.Least(level, pushSays(f, w.Account))
	}
	return level
}

// copyRules gives the folders whose rules about pushing count for a copy of this clone.
func copyRules(list []wire.Folder, clone string) []*wire.Folder {
	return rights.CopyRules(list, filepath.Dir(clone), clone)
}

// pushSays is what the rules of a folder say about pushing, which never gets more than changing files.
func pushSays(f *wire.Folder, account string) string {
	r := rights.Of(f, account)
	return rights.Least(r.Push, rights.Least(r.Write, wire.Yes))
}

// localCopy reports whether a repository stays away from GitHub: by the folder
// it is linked to, or by rules of its own.
func localCopy(list []wire.Folder, x repoCopy) bool {
	return rights.Local(list, x.Clone) || rights.Local(list, filepath.Dir(x.Clone))
}

// stays reports whether something that a session works on stays away from
// GitHub.
func stays(list []wire.Folder, w work) bool {
	return rights.Local(list, w.Folder) || slices.ContainsFunc(w.Copies, func(x repoCopy) bool { return localCopy(list, x) })
}

// atGitHub finds a repository of a session by its name on GitHub, and returns
// what the session may do there. It goes by the clones, not by the copies: an
// agent can change those.
func (a *App) atGitHub(ctx context.Context, w work, repo string) (level func() string, found bool) {
	in := func(folder string) bool {
		list, _ := git.GitHub(ctx, folder)
		return slices.ContainsFunc(list, func(r string) bool { return strings.EqualFold(r, repo) })
	}
	// A folder that is open for one repository has no other one, whatever else it leads to.
	only := func(level func() string, copies ...repoCopy) func() string {
		return func() string {
			if !reaches(a.rules(w), w, repo, copies...) {
				return wire.No
			}
			return level()
		}
	}
	for _, x := range w.Copies {
		if in(x.Clone) {
			return only(func() string { return a.mayPushCopy(w, x) }, x), true
		}
	}
	return only(func() string { return a.mayPush(w) }), len(w.Copies) == 0 && in(w.Folder)
}

// bringRepos takes the new commits out of the sandbox, to the branch of the
// session in each clone.
func (a *App) bringRepos(ctx context.Context, b *box.Box, session, branch string, w work) error {
	problems := []error{}
	for _, x := range w.Copies {
		if !a.bringsCopy(x, w) {
			continue
		}
		now, err := a.bringOne(ctx, b, x.Clone, strings.TrimPrefix(x.Dir, box.Work+"/"), x.Base, branch)
		if err != nil {
			problems = append(problems, errors.New(x.Repo+": "+err.Error()))
			continue
		}
		if now == "" {
			continue
		}
		list, _ := git.GitHub(ctx, x.Clone)
		a.changeCopy(session, x.Clone, func(x *repoCopy) { x.Base, x.Repos, x.Branches = now, list, []string{branch} })
	}
	return errors.Join(problems...)
}

func (a *App) changeCopy(session, clone string, f func(*repoCopy)) {
	a.works.change(session, func(w *work) {
		w.Copies = slices.Clone(w.Copies)
		for i := range w.Copies {
			if w.Copies[i].Clone == clone {
				f(&w.Copies[i])
			}
		}
	})
}

// lookAtCopies reads on which branches a session committed in each copy.
func (a *App) lookAtCopies(ctx context.Context, session string, w work) {
	for _, x := range w.Copies {
		branches, err := git.Worked(ctx, x.Dir)
		list, err2 := git.GitHub(ctx, x.Dir)
		if err != nil || err2 != nil {
			continue
		}
		a.changeCopy(session, x.Clone, func(x *repoCopy) {
			x.Repos = list
			for _, b := range branches {
				if !slices.Contains(x.Branches, b) {
					x.Branches = append(slices.Clone(x.Branches), b)
				}
			}
		})
	}
}

// forgetCopies cleans up what a deleted session had of linked repositories.
// The clones stay.
func (a *App) forgetCopies(ctx context.Context, session string, w work) error {
	name, branch := ownBranch(session)
	if w.Place == wire.Sandbox {
		if err := a.emptyBox(ctx, session, w); err != nil {
			return err
		}
	}
	problems := []error{}
	for _, x := range w.Copies {
		problems = append(problems, git.Remove(ctx, x.Clone, filepath.Join(w.Folder, git.Dir, name, filepath.Base(x.Clone)), branch, a.copiesOf(x.Clone)))
	}
	if mark, err := markIn(w.Folder, false); err == nil {
		mark.Remove(name) // only if nothing is left in it
		mark.Close()
	}
	return errors.Join(problems...)
}

// toPush is what a session wants to push.
type toPush struct {
	folder string // with the repository, on this computer
	branch string
	start  string // where the session began; empty if nobody knows
	level  func() string
}

// pushFrom finds the repository that an agent wants to push.
func (a *App) pushFrom(ctx context.Context, session string, w work, input json.RawMessage) (toPush, error) {
	var q struct{ Repo string }
	if err := json.Unmarshal(input, &q); err != nil && !errors.Is(err, io.EOF) && len(input) > 0 {
		return toPush{}, errors.New("give the repository as owner/name")
	}
	p := toPush{folder: w.Folder, branch: w.Branch, level: func() string { return a.mayPush(w) }}
	if len(w.Copies) > 0 {
		names, i := []string{}, 0
		for _, x := range w.Copies {
			names = append(names, x.Repo)
		}
		if q.Repo != "" {
			i = slices.IndexFunc(names, func(n string) bool { return strings.EqualFold(n, q.Repo) })
		} else if len(names) > 1 {
			i = -1
		}
		if i < 0 {
			return toPush{}, errors.New("say which repository to push: " + strings.Join(names, ", "))
		}
		x := w.Copies[i]
		p.folder, p.start, p.level = x.Clone, x.Start, func() string { return a.mayPushCopy(w, x) }
		if w.Place != wire.Sandbox {
			p.branch = git.Branch(ctx, x.Dir)
		}
	}
	if w.Place == wire.Sandbox {
		_, p.branch = ownBranch(session)
	}
	return p, nil
}
