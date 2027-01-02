package app

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// sends is what a person lets go to GitHub from the window: one thing at a time
// for a folder. All that has to outlive the app is in the folder itself.
type sends struct {
	mu    sync.Mutex
	all   map[string]sending
	inner map[string][]string // the folders in it that were not unlinked before
	was   map[string][]string // all that was unlinked when it began
	late  map[string]string   // what somebody unlinked since then

	pending sync.WaitGroup
}

// sending is how that goes. It is gone when all went well.
type sending struct {
	Repo    string `json:"repo"`
	Step    string `json:"step"`
	Busy    bool   `json:"busy,omitempty"`
	Problem string `json:"problem,omitempty"`
	Mark    string `json:"mark,omitempty"`   // of what the person saw, as it is now
	Public  bool   `json:"public,omitempty"` // they let everybody see it
}

const (
	stepLink   = "link"
	stepCommit = "commit"
	stepCreate = "create"
	stepSend   = "send"
)

// How a repository goes with a folder that has git.
const (
	fitLinked = "linked"
	fitEmpty  = "empty" // so a person first sees what would go there
	fitOther  = "other"
)

var errSending = errors.New("something of this folder is on its way to GitHub; wait until that is done")

// Publish is what a person chose on the screen that shows what goes.
type Publish struct {
	Path   string
	Owner  string
	Name   string
	Into   string // or an empty repository that is there
	Public bool   // without this it is private
	Mark   string // of what the screen showed
	Take   []string
	Anyway bool // also with names in the history that look like a key

	// Of an arrival: saw hears of each step before it is done and after it, and with an
	// error nothing goes on. may is looked at before something goes and before it opens.
	saw func(what string) error
	may func() error
}

// What saw hears besides stepCreate and stepSend.
const (
	sawCreated = "created"
	sawSent    = "sent"
)

func (q Publish) sees(what string) error {
	if q.saw == nil {
		return nil
	}
	return q.saw(what)
}

// worded is an error in the words of a person, and keeps what it is about.
type worded struct {
	text string
	err  error
}

func (w *worded) Error() string { return w.text }
func (w *worded) Unwrap() error { return w.err }

// Shown is what that screen shows.
type Shown struct {
	git.Goes
	Name   string         `json:"name,omitempty"`
	Owners []github.Owner `json:"owners,omitempty"`
	Into   string         `json:"into,omitempty"`
	Public bool           `json:"public,omitempty"` // that one is
}

// sendState tells the window what is on its way, by folder.
func (a *App) sendState() map[string]sending {
	a.sends.mu.Lock()
	defer a.sends.mu.Unlock()
	out := map[string]sending{}
	for p, s := range a.sends.all {
		out[p] = s
	}
	return out
}

// isSending reports whether something of a folder, or of one in or around it, is
// on its way.
func (a *App) isSending(path string) bool {
	for p, s := range a.sendState() {
		if s.Busy && (within(p, path) || within(path, p)) {
			return true
		}
	}
	return false
}

// claim makes sure that there is one at a time.
func (a *App) claim(path string, s sending) error {
	if err := a.moves.heldAt(path); err != nil {
		return err
	}
	a.sends.mu.Lock()
	defer a.sends.mu.Unlock()
	for p, x := range a.sends.all {
		if x.Busy && (within(p, path) || within(path, p)) {
			return errSending
		}
	}
	if a.sends.all == nil {
		a.sends.all, a.sends.inner, a.sends.was, a.sends.late = map[string]sending{}, map[string][]string{}, map[string][]string{}, map[string]string{}
	}
	s.Busy = true
	a.sends.all[path], a.sends.was[path] = s, nil
	for _, f := range a.Config().Folders {
		if f.Local {
			a.sends.was[path] = append(a.sends.was[path], f.Path)
		}
	}
	delete(a.sends.late, path)
	return nil
}

func (a *App) sendSays(path string, f func(*sending)) {
	a.sends.mu.Lock()
	defer a.sends.mu.Unlock()
	s := a.sends.all[path]
	f(&s)
	a.sends.all[path] = s
}

// letGoOf ends it. Without a problem nothing stays to be told.
func (a *App) letGoOf(path string, err error) {
	if err != nil {
		a.sendSays(path, func(s *sending) { s.Busy, s.Problem = false, err.Error() })
		return
	}
	a.sends.mu.Lock()
	defer a.sends.mu.Unlock()
	delete(a.sends.all, path)
}

// canGet says why a folder cannot get a repository on GitHub, if it cannot.
func (a *App) canGet(ctx context.Context, path string) (wire.About, error) {
	x, err := a.About(ctx, path, false)
	if err != nil {
		return x, err
	}
	_, elsewhere := "", false
	if x.Git {
		_, elsewhere = git.Origin(ctx, path)
	}
	switch {
	case x.Problem != "":
		return x, errors.New(x.Problem)
	case x.In:
		return x, errors.New("this folder is a part of the repository in " + x.Top + "; link that one")
	case x.Git && !isRepo(path):
		return x, errors.New("this folder is a copy of a repository that is elsewhere on this computer; link that one")
	case x.Elsewhere != "" || elsewhere:
		return x, errors.New("this folder is linked to a place that is not GitHub, and Workmate does not change that")
	case len(x.Repos) > 0 && !rights.Local(a.Config().Folders, path):
		return x, errors.New("this folder is linked to " + strings.Join(x.Repos, ", ") + "; unlink it first")
	}
	return x, nil
}

// LinkGit links a folder that has git to a repository that it goes with. No file
// and no branch in the folder changes. If it does not go, nothing changes.
func (a *App) LinkGit(ctx context.Context, path, repo string) (fit string, err error) {
	if err := goodRepoName(repo); err != nil {
		return "", err
	}
	x, err := a.canGet(ctx, path)
	if err != nil {
		return "", err
	}
	if !x.Git {
		return "", errors.New("there is no git in this folder")
	}
	if err := a.claim(path, sending{Repo: repo, Step: stepLink}); err != nil {
		return "", err
	}
	defer a.letGoOf(path, nil)
	defer a.holdClone(path)()
	ctx, cancel := context.WithTimeout(ctx, copyTime)
	defer cancel()
	url, token := a.opt.GitHub.Access(ctx, repo)
	got, err := git.Compare(ctx, path, a.opt.Dir, url, token)
	if err != nil {
		return "", errors.New(plainGit(ctx, repo, err) + " Nothing changed.")
	}
	if got.Empty {
		return fitEmpty, nil
	} else if !got.Shared {
		return fitOther, nil
	}
	// From here on it is closed until all is right.
	if err := a.closeFor(path); err != nil {
		return "", err
	}
	if err := a.pointTo(ctx, path, repo, url, got.Heads, got.Head); err != nil {
		return "", err
	}
	return fitLinked, a.openFor(path, repo, path+": linked to "+repo+" on GitHub")
}

// pointTo makes origin lead to a repository. What it was before is written down
// first.
func (a *App) pointTo(ctx context.Context, path, repo, url string, heads map[string]string, head string) error {
	if was, _ := git.Origin(ctx, path); was != "" && !strings.EqualFold(was, repo) {
		a.setup.Lock()
		cfg := a.Config()
		err := a.writeHistory(time.Now().UnixMilli(), cfg, cfg.Name, "", []string{path + ": gets the address of " + repo + "; it was " + was})
		a.setup.Unlock()
		if err != nil {
			return err
		}
	}
	return git.Point(ctx, path, url, heads, head)
}

// unlinks hears what somebody unlinks, also if that changes nothing because it
// is closed for the sending already. The caller holds a.setup.
func (a *App) unlinks(changes []wire.Change) {
	a.sends.mu.Lock()
	defer a.sends.mu.Unlock()
	for _, c := range changes {
		if c.What != wire.Local || c.To != wire.Yes {
			continue
		}
		for p, s := range a.sends.all {
			if s.Busy && (within(p, c.Folder) || within(c.Folder, p)) {
				a.sends.late[p] = c.Folder
			}
		}
		for p, in := range a.sends.inner {
			a.sends.inner[p] = slices.DeleteFunc(slices.Clone(in), func(x string) bool { return within(c.Folder, x) })
		}
	}
}

// stillOpen says so if somebody unlinked a folder that is on its way, or one in
// or around it, since that began. That counts, and all of it stays closed. The
// caller holds a.setup.
func (a *App) stillOpen(path string) error {
	list := a.Config().Folders
	a.sends.mu.Lock()
	defer a.sends.mu.Unlock()
	which := a.sends.late[path]
	for _, f := range list {
		if which == "" && f.Local && f.Path != path && (within(f.Path, path) || within(path, f.Path)) && !slices.Contains(a.sends.was[path], f.Path) && !slices.Contains(a.sends.inner[path], f.Path) {
			which = f.Path
		}
	}
	if which == "" {
		return nil
	}
	delete(a.sends.inner, path)
	return errors.New(which + " was unlinked in the meantime, so this folder stays unlinked too")
}

// maySend is stillOpen for before something goes.
func (a *App) maySend(q Publish) error {
	a.setup.Lock()
	defer a.setup.Unlock()
	if q.may != nil {
		if err := q.may(); err != nil {
			return err
		}
	}
	if err := a.stillOpen(q.Path); err != nil {
		return errors.New(err.Error() + ". Nothing was sent.")
	}
	return nil
}

// closeFor gives a folder rules of its own that keep it away from GitHub, and all
// that is in it. Whatever breaks off after this, no session can push from there.
func (a *App) closeFor(path string) error {
	a.setup.Lock()
	defer a.setup.Unlock()
	cfg := a.Config()
	list, open := cfg.Folders, []string{}
	for _, f := range list {
		if f.Path != path && within(path, f.Path) && !f.Local {
			open = append(open, f.Path)
		}
	}
	a.sends.mu.Lock()
	for _, p := range open {
		if !slices.Contains(a.sends.inner[path], p) {
			a.sends.inner[path] = append(a.sends.inner[path], p)
		}
	}
	a.sends.mu.Unlock()
	f, changes := rights.Find(list, path), []wire.Change{}
	if f != nil && f.Local && len(open) == 0 {
		return nil
	} else if f == nil {
		if err := a.workable(path); err != nil {
			return err
		}
		changes = append(changes, wire.Change{Folder: path, What: wire.Link, To: wire.Yes})
	}
	now, text, _, err := a.planned(append(changes, wire.Change{Folder: path, What: wire.Local, To: wire.Yes}), true)
	if err == nil {
		err = a.mayLeave(now)
	}
	if err != nil {
		return err
	}
	return a.replace(cfg.Name, "", now, text)
}

// linksFor gives the changes that link a folder for a repository: with it go the folders in it that
// were closed for that. The caller holds a.setup.
func (a *App) linksFor(path string) []wire.Change {
	a.sends.mu.Lock()
	inner := slices.Clone(a.sends.inner[path])
	a.sends.mu.Unlock()
	cfg := a.Config()
	changes := []wire.Change{}
	if rights.Find(cfg.Folders, path) == nil {
		changes = append(changes, wire.Change{Folder: path, What: wire.Link, To: wire.Yes})
	}
	changes = append(changes, wire.Change{Folder: path, What: wire.Local, To: wire.No})
	held := rights.Held(rights.Outer(cfg.Folders, path)) // then nothing in it opens for all of GitHub either
	for _, p := range inner {
		if f := rights.Find(cfg.Folders, p); f != nil && (f.OnlyFor == "" && !held || f.OnlyFor != "" && a.leadsStill(context.Background(), cfg.Folders, f) == nil) {
			changes = append(changes, wire.Change{Folder: p, What: wire.Local, To: wire.No})
		}
	}
	return changes
}

// openFor is the last step: the folder is linked, and the ones in it that were
// closed for this are as they were. It looks and opens in one go, so nobody can
// unlink something in between.
//
// In a folder that is unlinked itself, it is open for this one repository and no
// other one, and only if it leads there and nowhere else. All around it stays as it is.
// What may says is looked at in the same go.
func (a *App) openFor(path, repo, text string, may ...func() error) error {
	a.setup.Lock()
	defer a.setup.Unlock()
	for _, f := range may {
		if err := f(); err != nil {
			return err
		}
	}
	if err := a.stillOpen(path); err != nil {
		return errors.New(text + ". But " + err.Error() + ". If it may be linked, link it again.")
	}
	cfg := a.Config()
	now, _, _, err := a.planned(a.linksFor(path), true)
	if err == nil {
		now, err = a.onlyTo(now, path, repo)
	}
	if err == nil {
		err = a.replace(cfg.Name, "", now, append([]string{text}, a.describes(cfg.Folders, now)...))
	}
	if err == nil {
		a.sends.mu.Lock()
		delete(a.sends.inner, path)
		a.sends.mu.Unlock()
	}
	return err
}

// sorts says what of a folder is no work of a person, and what stays here
// whatever they choose.
func (a *App) sorts(path string) git.Sorts {
	list, closed := a.Config().Folders, a.closedFrom(path)
	a.sends.mu.Lock()
	inner := slices.Clone(a.sends.inner[path])
	a.sends.mu.Unlock()
	return git.Sorts{Built: isBuilt, Closed: func(p string) string {
		if shut(closed, p) {
			return "It holds sign-ins or keys, so it stays closed."
		}
		// The rules that count there, in whatever capitals the history names it.
		if f := rights.Around(list, p); f != nil && f.Local && f.Path != path && within(path, f.Path) && !slices.Contains(inner, f.Path) {
			return "Unlinked from GitHub by rules of its own."
		} else if f != nil && rights.IsOnly(f) && f.Path != path && within(path, f.Path) {
			return "It is only linked to " + f.OnlyFor + "."
		}
		return ""
	}}
}

// goesFrom sees what would go from a folder.
func (a *App) goesFrom(ctx context.Context, path string) (git.Goes, error) {
	x, err := a.canGet(ctx, path)
	if err != nil {
		return git.Goes{}, err
	}
	f := rights.Find(a.Config().Folders, path)
	switch {
	case x.Git:
	case f != nil && f.Root:
		return git.Goes{}, errors.New("this is your work folder, which holds all projects; make a new folder in it")
	case x.Holds || f != nil && len(f.Repos) > 0:
		return git.Goes{}, errors.New("this folder holds repositories; make a new folder in it")
	case a.wide(path):
		return git.Goes{}, errors.New("this folder holds sign-ins or more than work, so Workmate does not send it")
	}
	return git.Look(ctx, path, a.opt.Dir, a.sorts(path))
}

var unfit = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

// WouldGo is what a person sees before anything goes to GitHub. It changes
// nothing.
func (a *App) WouldGo(ctx context.Context, path, into string) (out Shown, err error) {
	ctx, cancel := context.WithTimeout(ctx, copyTime)
	defer cancel()
	if out.Goes, err = a.goesFrom(ctx, path); err != nil {
		return out, err
	}
	if into != "" {
		if err := goodRepoName(into); err != nil {
			return out, err
		}
		r, there, err := a.target(ctx, into, out.Goes)
		if err == nil && !there {
			err = errors.New(into + " was not found on GitHub, or this sign-in may not see it.")
		}
		out.Into, out.Public = into, !r.Private
		return out, err
	}
	out.Name = strings.Trim(unfit.ReplaceAllString(filepath.Base(path), "-"), "-.")
	if out.Owners, err = a.opt.GitHub.Owners(ctx); errors.Is(err, github.ErrUnreachable) {
		err = errors.New(err.Error() + ". Nothing changed.")
	}
	return out, err
}

// target looks for a repository, and whether it may get what was shown: it is
// empty, or holds exactly that already.
func (a *App) target(ctx context.Context, repo string, g git.Goes) (r github.Repo, there bool, err error) {
	if r, there, err = a.opt.GitHub.Find(ctx, repo); err != nil || !there {
		if errors.Is(err, github.ErrUnreachable) {
			err = &worded{err.Error() + ". Nothing was sent.", err}
		}
		return r, there, err
	}
	url, token := a.opt.GitHub.Access(ctx, repo)
	refs, err := git.Refs(ctx, a.opt.Dir, url, token)
	if err != nil {
		return r, true, &worded{plainGit(ctx, repo, err) + " Nothing was sent.", &gitBroke{repo, wire.TroubleSend, "", err}}
	}
	if len(refs) > 0 && !(g.Git && g.Commit != "" && len(refs) == 1 && refs["refs/heads/"+g.Branch] == g.Commit) {
		return r, true, &worded{repo + " exists already, and there is work in it. Choose another name, or link it.", github.ErrExists}
	}
	return r, true, nil
}

// seenBy says why a repository that is there is not the one that was asked, by who can
// see it.
func seenBy(repo string, r github.Repo, public bool) error {
	switch {
	case !r.Private && !public:
		return &worded{repo + " exists already, and everybody can see it. Nothing was sent.", github.ErrExists}
	case r.Private && public:
		return &worded{repo + " exists already, and is private. Nothing was sent.", github.ErrExists}
	}
	return nil
}

// Publish sends to GitHub what a person just saw, and nothing else. It answers
// when all is checked, and then goes on by itself.
func (a *App) Publish(ctx context.Context, q Publish) error {
	repo := q.Into
	if repo == "" {
		if !github.GoodName(q.Owner, q.Name) {
			return errors.New("a name on GitHub has 1 to 100 letters, digits, dots, - or _")
		}
		repo = q.Owner + "/" + q.Name
	} else if err := goodRepoName(repo); err != nil {
		return err
	}
	if err := a.workable(q.Path); err != nil {
		return err
	}
	if err := a.claim(q.Path, sending{Repo: repo, Step: stepCommit, Mark: q.Mark, Public: q.Public}); err != nil {
		return err
	}
	there, g, err := a.checked(ctx, q, repo)
	if err != nil {
		a.letGoOf(q.Path, nil) // the screen is still open and says it
		return err
	}
	a.sends.pending.Go(func() {
		a.letGoOf(q.Path, a.sendIt(context.Background(), q, repo, there, g))
	})
	return nil
}

// checked looks whether all is still as the person saw it. Nothing changed yet.
func (a *App) checked(ctx context.Context, q Publish, repo string) (there bool, g git.Goes, err error) {
	ctx, cancel := context.WithTimeout(ctx, copyTime)
	defer cancel()
	if g, err = a.goesFrom(ctx, q.Path); err != nil {
		return false, g, err
	}
	switch {
	case q.Mark == "" || g.Mark != q.Mark:
		return false, g, git.ErrChanged
	case g.Problem != "":
		return false, g, errors.New(g.Problem)
	case len(g.Secrets) > 0 && !q.Anyway:
		return false, g, errors.New("there are names in the history that look like a sign-in or a key; say first that they may go")
	}
	if err := g.Fits(q.Take); err != nil {
		return false, g, err
	}
	r, there, err := a.target(ctx, repo, g)
	switch {
	case err != nil:
		return there, g, err
	case !there && q.Into != "":
		return there, g, errors.New(repo + " was not found on GitHub, or this sign-in may not see it. Nothing was sent.")
	case there:
		return there, g, seenBy(repo, r, q.Public)
	}
	return there, g, nil
}

// sendIt does it, in an order in which each break leaves the folder closed and
// all work where it was. Trying again goes on from there. The sending itself
// takes as long as something moves; what is before and after it has a limit.
func (a *App) sendIt(all context.Context, q Publish, repo string, there bool, g git.Goes) error {
	ctx, cancel := context.WithTimeout(all, copyTime)
	defer cancel()
	if err := a.closeFor(q.Path); err != nil {
		return err
	}
	commit, branch := g.Commit, g.Branch
	if !g.Git {
		var err error
		if commit, branch, err = git.Begin(ctx, q.Path, filepath.Join(q.Path, git.Dir, "begin"), q.Mark, q.Take, a.sorts(q.Path)); err != nil {
			return err
		}
	}
	a.sendSays(q.Path, func(s *sending) { s.Step, s.Mark = stepCreate, git.MarkOf(branch, commit) })
	if err := a.maySend(q); err != nil {
		return err
	}
	if !there {
		if err := q.sees(stepCreate); err != nil {
			return err
		}
		_, err := a.opt.GitHub.Create(ctx, q.Owner, q.Name, !q.Public)
		switch {
		case errors.Is(err, github.ErrExists):
			return &worded{repo + " exists already, and this sign-in may not see it. Choose another name. Nothing was sent.", err}
		case errors.Is(err, github.ErrNotAllowed):
			return &worded{"GitHub refuses: you may not make a repository for " + q.Owner + ". Choose another owner, or ask who manages it. Nothing was sent.", err}
		case errors.Is(err, github.ErrUnreachable):
			return &worded{err.Error() + ". Nothing was sent.", err}
		case err != nil:
			return err
		}
	}
	if err := q.sees(sawCreated); err != nil {
		return err
	}
	url, token := a.opt.GitHub.Access(ctx, repo)
	point := func(ctx context.Context, heads map[string]string, head string) error {
		defer a.holdClone(q.Path)()
		return a.pointTo(ctx, q.Path, repo, url, heads, head)
	}
	// Without a branch of it that is known here, it counts as not sent.
	if err := point(ctx, nil, ""); err != nil {
		return err
	}
	if err := a.maySend(q); err != nil {
		return err
	}
	if err := q.sees(stepSend); err != nil {
		return err
	}
	a.sendSays(q.Path, func(s *sending) { s.Step = stepSend })
	if err := git.Send(all, q.Path, a.opt.Dir, url, commit, branch, token); err != nil {
		why := repo + " is made, but the work did not get there. "
		return &worded{why + plainGit(all, repo, err), &gitBroke{repo, wire.TroubleSend, why, err}}
	}
	last, end := context.WithTimeout(all, copyTime)
	defer end()
	if err := point(last, map[string]string{branch: commit}, branch); err != nil {
		return err
	}
	if err := q.sees(sawSent); err != nil {
		return err
	}
	who, may := "private", []func() error{}
	if q.Public {
		who = "public"
	}
	if q.may != nil {
		may = append(may, q.may)
	}
	return a.openFor(q.Path, repo, q.Path+": sent to "+repo+" on GitHub, which is "+who, may...)
}

// LeaveUnsent forgets the address of a repository that nothing was sent to. The
// folder stays unlinked, and that repository stays on GitHub.
func (a *App) LeaveUnsent(ctx context.Context, path string) error {
	x, err := a.About(ctx, path, false)
	if err != nil {
		return err
	}
	if repo, elsewhere := git.Origin(ctx, path); !x.Git || !x.Unsent || elsewhere || repo == "" || !rights.Local(a.Config().Folders, path) {
		return errors.New("there is nothing here that was not sent")
	}
	if err := a.claim(path, sending{Step: stepLink}); err != nil {
		return err
	}
	defer a.letGoOf(path, nil)
	return git.Unpoint(ctx, path)
}

var (
	noNet    = regexp.MustCompile(`(?i)could not resolve|failed to connect|couldn't connect|connection (?:refused|reset|timed out|was)|timed out|network is unreachable|early EOF|hung up|no route to host`)
	notSeen  = regexp.MustCompile(`(?i)not found|does not appear to be|authentication failed|could not read username|permission to|access denied|error: 40[134]`)
	workflow = regexp.MustCompile("(?i)refusing to allow .* workflow")
)

// plainGit says in plain words why git could not do something at GitHub.
func plainGit(ctx context.Context, repo string, err error) string {
	text := err.Error()
	switch {
	case ctx.Err() != nil:
		return "It took too long."
	case errors.Is(err, git.ErrStill):
		return "The connection stood still, so it was ended."
	case workflow.MatchString(text):
		return "GitHub takes no workflow files from this sign-in. Run gh auth refresh -s workflow on this computer once, and send it again."
	case noNet.MatchString(text):
		return "GitHub cannot be reached now."
	case notSeen.MatchString(text):
		return repo + " was not found on GitHub, or this sign-in may not use it."
	}
	return "Git says: " + strings.TrimSpace(strings.TrimPrefix(text, "git: "))
}
