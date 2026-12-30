package app

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/inorder"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// ---- A folder that is open for one repository, in one that is unlinked ----
//
// Closed is the ordinary state. Such a folder is open because a person said so for what
// was there then, and the rules of a folder belong to its path. So Workmate looks again
// and again whether it is still the same one. Whatever is in doubt, closes it.

// openTime is how long git may take to tell where one folder leads.
const openTime = 20 * time.Second

var errOnly = errors.New("a folder that is only linked to one repository, because the one around it is unlinked from GitHub, would change by this. Only the user does that, in the Workmate window on this computer")

// kept is how a list of folders is written down: one that is open for one repository
// as closed, with its path beside the list. A version that does not know this loses the
// second and keeps the first.
func kept(list []wire.Folder) (out []wire.Folder, opened []string) {
	if !slices.ContainsFunc(list, func(f wire.Folder) bool { return rights.IsOnly(&f) }) {
		return list, nil
	}
	out = slices.Clone(list)
	for i := range out {
		if f := &out[i]; rights.IsOnly(f) {
			f.Local, opened = true, append(opened, f.Path)
		}
	}
	return out, opened
}

// unkept reads that again.
func unkept(list []wire.Folder, opened []string) []wire.Folder {
	for i := range list {
		if f := &list[i]; f.OnlyFor != "" {
			f.Local = !slices.Contains(opened, f.Path)
		}
	}
	return list
}

// leadsTo tells to which one repository on GitHub a folder leads. The folder is there by
// its real name, and is the top of a repository, or part of one that is open itself.
func (a *App) leadsTo(ctx context.Context, list []wire.Folder, path string) (string, error) {
	real, err := a.linkable(path)
	if err != nil {
		return "", err
	} else if real != path {
		return "", errors.New("this folder is a link to another one")
	}
	up := rights.Outer(list, path)
	for p := path; ; p = filepath.Dir(p) { // Windows has links that are not followed above
		if x, err := os.Lstat(p); err != nil || linked(x.Mode()) {
			return "", errors.New("this folder is a link to another one, or in one")
		}
		if near := filepath.Dir(p); up == nil || near == up.Path || near == p {
			break
		}
	}
	top := path
	for !hasGit(top) {
		if top = filepath.Dir(top); top == filepath.Dir(top) {
			return "", errors.New("there is no git in this folder")
		}
	}
	if f := rights.Around(list, top); !isRepo(top) || top != path && (f == nil || !rights.IsOnly(f)) {
		return "", errors.New("this folder is no repository of its own")
	}
	ctx, cancel := context.WithTimeout(ctx, openTime)
	defer cancel()
	return git.Leads(ctx, top, "origin", a.opt.GitHub.Web)
}

// leadsStill says so if a folder is not what it was opened for.
func (a *App) leadsStill(ctx context.Context, list []wire.Folder, f *wire.Folder) error {
	repo, err := a.leadsTo(ctx, list, f.Path)
	if err == nil && !strings.EqualFold(repo, f.OnlyFor) {
		err = git.ErrElsewhere
	}
	return err
}

// wentAway reports whether a folder is surely not there any more. A disk that is not
// connected looks almost the same: then the folder around it is not there either, or
// the place where the disk belongs is empty.
func wentAway(up *wire.Folder, path string) (gone, away bool) {
	if _, err := os.Lstat(path); err == nil {
		return false, false
	} else if up == nil {
		return false, true
	} else if !errors.Is(err, fs.ErrNotExist) {
		_, err := os.ReadDir(up.Path)
		return false, err != nil
	}
	near := filepath.Dir(path)
	for near != up.Path && within(up.Path, near) {
		if _, err := os.Lstat(near); !errors.Is(err, fs.ErrNotExist) {
			break
		}
		near = filepath.Dir(near)
	}
	in, err := os.ReadDir(near)
	return err == nil && len(in) > 0, err != nil || len(in) == 0
}

// settled gives the folders as they should be, and what changed. With paths it only looks
// at the folders that these are in. An error means that it could not look, because the
// one who asks does not wait any more.
func (a *App) settled(ctx context.Context, now []wire.Folder, at []string) (out []wire.Folder, text []string, err error) {
	open, s := []string{}, a.setting()
	for _, f := range now {
		if rights.IsOnly(&f) && (len(at) == 0 || slices.ContainsFunc(at, func(p string) bool { return within(f.Path, p) })) {
			open = append(open, f.Path)
		}
	}
	slices.SortFunc(open, func(a, b string) int { return cmp.Compare(len(a), len(b)) }) // the outer ones first
	was := now
	for _, path := range open {
		f := rights.Find(now, path)
		if f == nil || !rights.IsOnly(f) || a.moves.heldAt(path) != nil { // it closes with its new name
			continue
		}
		up, only := rights.Outer(now, path), f.OnlyFor
		gone, away := wentAway(up, path)
		if away {
			continue
		}
		if gone && up.Local {
			// Then what comes there later follows the folder around it, and is closed.
			if now, _, err = rights.Apply(now, wire.Change{Folder: path, What: wire.Link, To: wire.No}); err != nil {
				return nil, nil, err
			}
			now = rights.Fill(now, s)
			text = append(text, path+": is not there any more, so it is not linked to "+only+" any more")
			continue
		}
		if !gone {
			why := a.leadsStill(ctx, now, f)
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			} else if why == nil {
				continue
			}
		}
		now = rights.Shut(now, path, s)
		text = append(text, path+": was only linked to "+only+", and that is not what is there now")
	}
	if len(text) == 0 {
		return now, nil, nil
	}
	return now, append(text, rights.Describe(was, now, a.accountName)...), nil
}

// settleOpened looks whether each folder that is open for one repository is still the same
// one, and closes it if not. With paths it is only about the folders that these are in. For
// all other folders it does nothing. After an error nobody knows, so nothing may go.
func (a *App) settleOpened(ctx context.Context, at ...string) error {
	_, text, err := a.settled(ctx, a.Config().Folders, at) // mostly nothing changed, and then nobody has to wait
	if err != nil || len(text) == 0 {
		return err
	}
	a.setup.Lock()
	defer a.setup.Unlock()
	cfg := a.Config()
	now, text, err := a.settled(ctx, cfg.Folders, at)
	if err != nil || len(text) == 0 {
		return err
	}
	return a.replace(cfg.Name, "", now, text)
}

// settleFirst does that before the app does anything: a lot can have changed without it.
func (a *App) settleFirst() {
	cfg := a.Config()
	now, text, err := a.settled(context.Background(), cfg.Folders, nil)
	if err == nil && len(text) == 0 {
		return
	}
	if err != nil { // that never is so here, but then all of them close
		now, _ = kept(cfg.Folders)
	}
	err = errors.Join(err, a.writeHistory(time.Now().UnixMilli(), cfg, cfg.Name, "", text))
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg.Folders = now // also if it cannot be written down; the next start looks again
	if err = errors.Join(err, a.save()); err != nil {
		a.journal.write("error: a folder is closed, and that could not be saved: " + err.Error())
	}
}

// bound looks at each folder that a person links again: in an unlinked one it is only for
// the repository that it leads to now, also if nothing says any more which one that was.
// Only one that surely has no git, and was for none, is linked as any other folder. The
// outer ones go first, because what is in one goes by what that one is then.
func (a *App) bound(old, now []wire.Folder, changes []wire.Change, s rights.Setting) ([]wire.Folder, error) {
	changes = slices.Clone(changes)
	inorder.SortStable(changes, func(a, b wire.Change) int { return cmp.Compare(len(a.Folder), len(b.Folder)) })
	for _, c := range changes {
		f := rights.Find(now, c.Folder)
		if c.What != wire.Local || c.To != wire.No || !rights.Local(old, c.Folder) || f == nil || f.Local {
			continue
		}
		up := rights.Outer(now, c.Folder)
		if !rights.Held(up) {
			if f.OnlyFor != "" {
				now = rights.Unbind(now, c.Folder, s)
			}
			continue
		}
		if f.OnlyFor == "" && !rights.IsOnly(up) && surelyNoGit(c.Folder) {
			continue
		}
		repo, err := a.leadsTo(context.Background(), now, c.Folder)
		if err != nil {
			return nil, errors.New(c.Folder + " stays unlinked: the folder around it is unlinked too, so it has to be one repository on GitHub. " + err.Error())
		}
		now = rights.OnlyTo(now, c.Folder, repo)
	}
	return now, nil
}

// surelyNoGit reports whether a folder is there and is no repository. If its disk is away,
// nobody knows.
func surelyNoGit(dir string) bool {
	_, err := os.ReadDir(dir)
	_, git := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil && errors.Is(git, fs.ErrNotExist)
}

// unbound lets a folder go along when the unlinked one around it is linked again. The next
// time that this one is unlinked, all that is in it is.
func (a *App) unbound(old, now []wire.Folder, s rights.Setting) []wire.Folder {
	open := []string{}
	for _, f := range now {
		if rights.IsOnly(&f) && rights.Held(rights.Outer(old, f.Path)) {
			open = append(open, f.Path)
		}
	}
	slices.SortFunc(open, func(a, b string) int { return cmp.Compare(len(a), len(b)) })
	for _, path := range open {
		if up := rights.Outer(now, path); up != nil && !rights.Held(up) {
			now = rights.Unbind(now, path, s)
		}
	}
	return now
}

// onlyTo is the last look before a folder opens. In an unlinked one it is open for this
// repository alone.
func (a *App) onlyTo(now []wire.Folder, path, repo string) ([]wire.Folder, error) {
	if !rights.Held(rights.Outer(now, path)) {
		return now, nil
	}
	leads, err := a.leadsTo(context.Background(), now, path)
	if err == nil && !strings.EqualFold(leads, repo) {
		err = git.ErrElsewhere
	}
	if err != nil {
		return nil, errors.New(path + " stays unlinked. " + err.Error())
	}
	return rights.OnlyTo(now, path, repo), nil
}

// stillOnly takes care that an earlier setup opens no folder that was open for one
// repository, and does not forget for which one a folder is.
func stillOnly(old, now []wire.Folder, s rights.Setting) []wire.Folder {
	now = rights.Clone(now)
	for i := range now {
		if f := &now[i]; f.OnlyFor != "" && rights.Find(old, f.Path) == nil {
			f.Local, f.LocalAround = true, false // that yes was used up
		}
	}
	for _, was := range rights.Clone(old) {
		f := rights.Find(now, was.Path)
		switch {
		case f == nil && was.OnlyFor != "":
			if up := rights.Around(now, was.Path); up != nil && !up.Local {
				now = append(now, was)
			}
		case f != nil && was.OnlyFor != "":
			local := f.Local || was.Local
			now = rights.OnlyTo(now, was.Path, was.OnlyFor)
			rights.Find(now, was.Path).Local = local
		case f != nil && f.OnlyFor != "":
			f.Local = true
		}
	}
	return rights.Fill(now, s)
}

// ---- The ways out ----

// places are the folders that have a say about where the work of a session goes.
func (w work) places() []string {
	out := []string{w.Folder}
	for _, x := range w.Copies {
		out = append(out, x.Clone, filepath.Dir(x.Clone))
	}
	return out
}

// reaches reports whether the folder of a session, and those of these copies, let work go to
// a repository, as far as they are only for one.
func reaches(list []wire.Folder, w work, repo string, copies ...repoCopy) bool {
	return rights.Reaches(list, repo, work{Folder: w.Folder, Copies: copies}.places()...)
}

// onlyAt gives the one repository that these folders are for, or nothing if they are not
// for one. If one of them is closed it is an error.
func (a *App) onlyAt(at []string) (only string, err error) {
	list := a.Config().Folders
	for _, p := range at {
		f := rights.Around(list, p)
		if f == nil || f.OnlyFor == "" && !f.Local {
			continue
		}
		if f.Local || only != "" && !strings.EqualFold(only, f.OnlyFor) {
			return "", git.ErrElsewhere
		}
		only = f.OnlyFor
	}
	return only, nil
}

// anyOnly reports whether one of these folders is open for one repository.
func (a *App) anyOnly(at ...string) bool {
	list := a.Config().Folders
	return slices.ContainsFunc(at, func(p string) bool { f := rights.Around(list, p); return f != nil && rights.IsOnly(f) })
}

// leadsOnly says so if a push from a folder would go to another place than the one
// repository that these are for.
func (a *App) leadsOnly(ctx context.Context, folder string, at ...string) error {
	only, err := a.onlyAt(at)
	if err != nil || only == "" {
		return err
	}
	if repo, err := git.Leads(ctx, folder, "origin", a.opt.GitHub.Web); err != nil || !strings.EqualFold(repo, only) {
		return errors.New("This folder is only linked to " + only + ", and this would go to another place, so nothing was pushed.")
	}
	return nil
}

// pushTo pushes a branch: only there, if these folders are for one repository.
func (a *App) pushTo(ctx context.Context, folder, branch string, at ...string) (string, error) {
	only, err := a.onlyAt(at)
	if err != nil {
		return "", err
	}
	token := a.opt.GitHub.SignIn(ctx)
	if only == "" {
		return git.Push(ctx, folder, branch, token)
	}
	return git.PushOnly(ctx, folder, branch, only, a.opt.GitHub.Web, token)
}

// wasOnly tells an agent what else there is to say of a folder that is closed.
func (a *App) wasOnly(at ...string) string {
	for _, p := range at {
		if f := rights.Around(a.Config().Folders, p); f != nil && f.Local && f.OnlyFor != "" {
			return " It was only linked to " + f.OnlyFor + ", and is closed now. Only the user can link it again, in the Workmate window on this computer."
		}
	}
	return ""
}

var (
	ghNames = regexp.MustCompile(`(?:^|[\s"'])(?:-R[\s=]*|--repo[\s=]+|(?:\$env:)?GH_REPO\s*=\s*)["']?([^\s"']*)`)
	ghAsks  = regexp.MustCompile(`(?i)\bapi\b`)
	ghAsked = regexp.MustCompile(`(?i)\brepos/([\w.-]+/[\w.-]+)`)
	ghHost  = regexp.MustCompile(`(?i)^(?:https?://)?github\.com/`)
)

// remotesOf gives the remotes that a push can go to: the one that it names, or else
// what git uses for the branch that the command goes to, and for the one before,
// because a step to a branch can fail. It is nothing if git does not say it.
func remotesOf(ctx context.Context, dir string, g kinds.Landing) []string {
	if g.Remote != "" {
		return []string{g.Remote}
	}
	p, err := git.PushesOf(ctx, dir)
	if err != nil {
		return nil
	}
	out := p.To("").Remotes
	for _, s := range g.On {
		next, went, err := p.After(ctx, s)
		if err != nil {
			return nil
		} else if went {
			p, out = next, append(out, next.To("").Remotes...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// strays reports whether a command that pushes, merges or uses gh leaves the one repository
// that its folder is open for: the one of the session, or the one where it goes to. If it
// does not say where it goes, it counts as that. A command can hide this; there is no wall.
func (a *App) strays(w work, act agent.Action, dirs []string, lands []kinds.Landing) bool {
	list := a.rules(w)
	if !slices.ContainsFunc(list, func(f wire.Folder) bool { return rights.IsOnly(&f) }) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), openTime)
	defer cancel()
	rules := rulerOf(list)
	only := func(dir string) (out []string) {
		for _, f := range rules.around(dir) {
			if rights.IsOnly(f) {
				out = append(out, f.OnlyFor)
			}
		}
		return out
	}
	here := only(w.Folder)
	// at gives those that count in a folder, and that folder if git may look there.
	at := func(dir string) (repos []string, look string) {
		real, err := a.realOf(w, dir)
		if err != nil || !filepath.IsAbs(dir) {
			return append(only(dir), here...), ""
		}
		return append(only(real), here...), real
	}
	other := func(repos, to []string) bool {
		return len(to) == 0 || slices.ContainsFunc(to, func(t string) bool {
			return slices.ContainsFunc(repos, func(r string) bool { return !strings.EqualFold(r, t) })
		})
	}
	near := func(look string) (to []string) { // gh chooses one of these
		if look != "" {
			to, _ = git.GitHub(ctx, look)
		}
		return to
	}
	for _, g := range lands {
		repos, look := at(g.Dir)
		if len(repos) == 0 {
			continue
		}
		to := []string{}
		switch {
		case g.Merge && g.Vague:
		case g.Merge && g.Repo != "":
			to = append(to, g.Repo)
		case g.Merge:
			to = near(look)
		case strings.ContainsAny(g.Remote, `/\:$`):
			to = append(to, git.RepoAt(g.Remote, a.opt.GitHub.Web))
		case look != "":
			for _, r := range remotesOf(ctx, look, g) {
				repo, err := git.Leads(ctx, look, r, a.opt.GitHub.Web)
				if err != nil {
					to = nil
					break
				}
				to = append(to, repo)
			}
		}
		if other(repos, to) {
			return true
		}
	}
	named := []string{}
	for _, m := range ghNames.FindAllStringSubmatch(act.Command, -1) {
		named = append(named, ghHost.ReplaceAllString(m[1], ""))
	}
	if ghAsks.MatchString(act.Command) {
		for _, m := range ghAsked.FindAllStringSubmatch(act.Command, -1) {
			named = append(named, m[1])
		}
	}
	for _, dir := range dirs {
		repos, look := at(dir)
		if len(repos) == 0 {
			continue
		}
		to := named
		if len(to) == 0 {
			to = near(look)
		}
		if other(repos, to) {
			return true
		}
	}
	return false
}
