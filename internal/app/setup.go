package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// Changed is one line in the history of the setup.
type Changed struct {
	At      int64         `json:"at"`
	By      string        `json:"by"`
	Session string        `json:"session,omitempty"` // if an agent proposed it there
	Text    []string      `json:"text"`
	Before  []wire.Folder `json:"before"`
	Asking  bool          `json:"asking"` // Before knows of asking first

	// The setting of the computer before it; without a Mode it is from before there was one.
	Mode   string `json:"mode,omitempty"`
	Chosen bool   `json:"chosen,omitempty"`
	Direct bool   `json:"direct,omitempty"`
	Far    bool   `json:"far,omitempty"`

	Apart []string `json:"apart,omitempty"`

	Opened []string `json:"opened,omitempty"` // only on disk: see kept
	After  int64    `json:"after,omitempty"`  // the At of the last folder that had got another name by then; see sinceThen
}

// setup is all that the history keeps.
type setup struct {
	Mode                string
	Chosen, Direct, Far bool
	Apart               []string
	Folders             []wire.Folder
}

var errWider = errors.New("this gives more rights, so it can only be approved in the Workmate window on this computer")

func (a *App) historyFile() string { return filepath.Join(a.opt.Dir, "setup.jsonl") }

// History returns the last changes of the setup, the newest first.
func (a *App) History(n int) []Changed {
	b, _ := os.ReadFile(a.historyFile())
	out := []Changed{}
	for _, l := range slices.Backward(bytes.Split(b, []byte{'\n'})) {
		var c Changed
		if json.Unmarshal(l, &c) == nil && len(out) < n {
			c.Before, c.Opened = unkept(c.Before, c.Opened), nil
			out = append(out, c)
		}
	}
	return out
}

func (a *App) accountName(id string) string {
	for _, x := range a.Config().Accounts {
		if x.ID == id {
			return x.Name
		}
	}
	return "an account that is gone"
}

// plan works out what changes would do, without doing them.
func (a *App) plan(changes []wire.Change) (now []wire.Folder, text []string, wider bool, err error) {
	return a.planned(changes, true)
}

// planned does that. From elsewhere a no does not let commands go on that asked,
// so it never counts as more and always arrives.
func (a *App) planned(changes []wire.Change, here bool) (now []wire.Folder, text []string, wider bool, err error) {
	return a.plannedBy(changes, here, notHeld)
}

func notHeld(string) (string, bool) { return "", false }

// plannedBy is planned. What held gives another name is a folder that is not opened
// now, so that is only looked at when the change is made.
func (a *App) plannedBy(changes []wire.Change, here bool, held func(path string) (to string, yes bool)) (now []wire.Folder, text []string, wider bool, err error) {
	// Each change fills in all folders again, so the disk is only asked once for each.
	return a.plannedFrom(a.Config(), changes, here, held, once(a.wide))
}

// plannedFrom is that from the folders in a configuration, which need not be those of now.
func (a *App) plannedFrom(cfg Config, changes []wire.Change, here bool, held func(path string) (to string, yes bool), wide func(path string) bool) (now []wire.Folder, text []string, wider bool, err error) {
	if changes, err = a.moves.changes(cfg.Folders, changes); err != nil {
		return nil, nil, false, err
	}
	s := a.setting()
	s.Wide = wide
	for _, c := range changes {
		if c.What != wire.Link && !unsets(c) {
			cfg.Folders = a.moves.own(cfg.Folders, c.Folder, s)
		}
	}
	now = cfg.Folders
	for _, c := range changes {
		to, shut := held(c.Folder)
		if s.Mode == wire.ModeSandbox && (c.What == wire.Direct && c.To == wire.Yes || c.What == wire.Sandbox && c.To == wire.No) {
			return nil, nil, false, errors.New("on this computer agents only work in the sandbox; that is the first choice in Settings")
		}
		if c.What == wire.Link && c.To == wire.Yes {
			if shut {
				c.Folder = to
			} else if c.Folder, err = a.linkable(c.Folder); err != nil {
				return nil, nil, false, err
			}
		}
		linked := rights.Find(now, c.Folder) != nil
		if c.What == wire.Repo && c.To == wire.Yes && linked {
			if err = a.linkableRepo(rights.Find(now, c.Folder), c.Repo, shut); err != nil {
				return nil, nil, false, err
			}
		}
		if c.What == wire.Who && c.To == wire.Yes && !slices.ContainsFunc(cfg.Accounts, func(x agent.Account) bool { return x.ID == c.Account }) {
			return nil, nil, false, errors.New("unknown account")
		}
		var in, w bool
		if f := rights.Find(now, c.Folder); f != nil {
			_, in = f.Who[c.Account]
		}
		before := now
		if now, w, err = rights.Apply(now, c); err != nil {
			return nil, nil, false, err
		}
		wider = wider || w
		if f := rights.Find(now, c.Folder); c.What == wire.Who && c.To == wire.Yes && c.Model == "" {
			// A yes is for the models there are now, also if it is given again.
			a.know(f, true, c.Account)
			if old := rights.Find(before, c.Folder).Known[c.Account]; len(old) > 0 {
				wider = wider || slices.ContainsFunc(f.Known[c.Account], func(m string) bool { return !slices.Contains(old, m) })
			}
		}
		if c.What == wire.Who && c.To != wire.No && c.To != "" && !in && wide(c.Folder) {
			careful(now, c.Folder, c.Account)
		}
		if c.What == wire.Link && c.To == wire.Yes && !linked {
			a.begin(now, c.Folder)
		}
		now = rights.Loosen(rights.Fill(now, s), s, c)
		if f := rights.Find(before, c.Folder); c.What == wire.Repo && c.To == wire.Yes && f != nil && !hasRepo(f, c.Repo) {
			clone := clonePath(c.Folder, c.Repo)
			if !shut {
				clone = a.cloneOf(c.Folder, c.Repo)
			}
			now = rights.Open(now, clone, s)
		}
	}
	if now, err = a.bound(cfg.Folders, now, changes, s); err != nil {
		return nil, nil, false, err
	}
	// One that is linked again keeps no rules that only unlinking gave it, unless
	// the folder around it is unlinked too.
	for _, c := range changes {
		if was := rights.Find(cfg.Folders, c.Folder); c.What == wire.Local && was != nil && was.Local && !rights.Local(now, c.Folder) && !rights.Held(rights.Outer(now, c.Folder)) {
			if x := rights.Follow(now, c.Folder, s); !rights.Local(x, c.Folder) {
				now = x
			}
		}
	}
	now = a.unbound(cfg.Folders, now, s)
	if !here {
		now = rights.Hold(cfg.Folders, now)
	}
	now = a.shutClones(cfg.Folders, now, s)
	wider = wider || rights.Wider(cfg.Folders, now) || rights.ReadsMore(cfg.Folders, now, s.Accounts)
	text = a.describes(cfg.Folders, now)
	for _, f := range a.moves.here(now) {
		if was := rights.Find(cfg.Folders, f.Path); wide(f.Path) && (was == nil || f.Direct && !was.Direct) {
			text = append(text, f.Path+": holds sign-ins and keys. Those stay closed for the reading tools of an agent, but a command that you approve directly on the computer can reach them")
		}
	}
	return now, text, wider, nil
}

// describes says in words what changes. A folder that gets another name is in it once.
func (a *App) describes(old, now []wire.Folder) []string {
	old, now = a.moves.here(old), a.moves.here(now)
	return append(rights.Describe(old, now, a.accountName), rights.DescribeReads(old, now, a.setting().Accounts, a.accountName)...)
}

// A relinked is a folder that is linked to GitHub again, with what goes there without a question.
type relinked struct {
	Folder string   `json:"folder"`
	Says   []string `json:"says"`
}

// relinks gives the folders that are linked again. The words for it are for a person alone: they can
// name what is in a folder that the account of a session may not see.
func (a *App) relinks(old, now []wire.Folder, inside func(path string) (is, known bool)) []rights.Again {
	return rights.Relinked(a.moves.here(old), a.moves.here(now), slices.Sorted(maps.Keys(a.setting().Accounts)), inside)
}

// relinked gives those of which there is something to say, before a person lets that happen.
func (a *App) relinked(list []rights.Again) []relinked {
	out := []relinked{}
	for _, x := range list {
		if says := x.Says(a.accountName); len(says) > 0 {
			out = append(out, relinked{x.Folder, says})
		}
	}
	return out
}

// insideGit says of a folder whether it is a repository or in one, and whether git told that in time.
// It asks once for each folder, and for all of them no longer than a person waits.
func insideGit() func(path string) (is, known bool) {
	type answer struct{ is, known bool }
	found, left := map[string]answer{}, aboutTime // a disk can be slow
	return func(path string) (bool, bool) {
		x, asked := found[path]
		if !asked {
			began := time.Now()
			ctx, cancel := context.WithTimeout(context.Background(), left)
			defer cancel()
			x.is = git.Inside(ctx, path)
			x.known = x.is || ctx.Err() == nil
			left -= time.Since(began)
			found[path] = x
		}
		return x.is, x.known
	}
}

// LinksAgain gives that for a change by a person in the window, without doing it.
func (a *App) LinksAgain(c wire.Change) ([]relinked, error) {
	old, now, err := a.wouldBe(c)
	if err != nil {
		return nil, err
	}
	return a.relinked(a.relinks(old, now, insideGit())), nil // without the lock, as git can be slow
}

// wouldBe gives the folders before and after such a change.
func (a *App) wouldBe(c wire.Change) (old, now []wire.Folder, err error) {
	a.setup.Lock()
	defer a.setup.Unlock()
	only := ""
	if c.What == wire.Local { // for one repository, as openFor has it
		only, c.Repo = c.Repo, ""
	}
	changes, err := a.changesHere(c)
	if err != nil {
		return nil, nil, err
	}
	now, _, _, err = a.planned(changes, true)
	if err == nil && only != "" && rights.Held(rights.Outer(now, c.Folder)) {
		now = rights.OnlyTo(now, c.Folder, only)
	}
	return a.Config().Folders, now, err
}

// RestoreLinksAgain gives it for putting back an earlier setup.
func (a *App) RestoreLinksAgain(at int64) ([]relinked, error) {
	a.setup.Lock()
	old := a.Config().Folders
	next, _, err := a.earlier(at)
	a.setup.Unlock()
	if err != nil {
		return nil, err
	}
	return a.relinked(a.relinks(old, next.Folders, insideGit())), nil
}

// once remembers what a look at a folder found, for as long as one change takes.
func once(look func(path string) bool) func(path string) bool {
	found := map[string]bool{}
	return func(path string) bool {
		yes, known := found[path]
		if !known {
			yes = look(path)
			found[path] = yes
		}
		return yes
	}
}

// shutClones keeps the clone of each repository that a folder does not have any
// more away from GitHub. It follows the folder around it otherwise, and could
// still push. One that is not there can still come: it is being fetched, or its
// disk is away. So it gets its rules too, and settleClone looks at it later.
func (a *App) shutClones(old, now []wire.Folder, s rights.Setting) []wire.Folder {
	for _, was := range old {
		f := rights.Find(now, was.Path)
		for _, r := range was.Repos {
			if f != nil && hasRepo(f, r) {
				continue
			}
			clone := a.cloneOf(was.Path, r)
			if in, err := os.ReadDir(clone); err == nil && len(in) > 0 && !hasGit(clone) {
				continue // something else is there, so it never comes
			}
			// Without the disk nobody knows in which capitals its rules name it.
			if own := rights.Around(now, clone); own != nil && len(own.Path) == len(clone) {
				clone = own.Path
			}
			now = rights.Shut(now, clone, s)
			f = rights.Find(now, was.Path)
		}
	}
	return now
}

// begin gives a folder that is new in the list its first rights: those of the
// folder around it, or else own models may work there and others ask first. Where
// it works goes by the setting, also before a person confirmed that.
func (a *App) begin(list []wire.Folder, path string) {
	f := rights.Find(list, path)
	others := slices.DeleteFunc(rights.Clone(list), func(x wire.Folder) bool { return x.Path == path })
	if up := rights.Around(others, path); up != nil {
		like(f, up)
		f.LocalAround = up.Local && up.OnlyFor == "" // nobody unlinked this one by itself
		f.Set = nil                                  // so it follows
		f.Repos = nil                                // those stay with the folder around it, which this one may use
		f.Always = maps.Clone(f.Always)
		delete(f.Always, "") // that counts in every folder already
		return
	}
	f.Direct = a.setting().Direct
	for _, x := range a.Config().Accounts {
		r := rights.Default
		if x.Kind != wire.Own {
			r.Use = wire.Asks
		}
		f.Who[x.ID] = r
		if a.wide(path) {
			careful(list, path, x.ID)
		}
	}
	a.know(f, true)
}

// like gives a folder all rights of another one. If that is unlinked, this one is so by
// itself.
func like(f, from *wire.Folder) {
	path, root := f.Path, f.Root
	*f = *from // with the one repository that it is open for, if it is; see SetRoot
	f.Path, f.Root, f.LocalAround = path, root, false
}

// SetRoot makes a folder the work folder: the one that holds all work. A person
// at this computer chose it. It takes over the rights of the one before.
func (a *App) SetRoot(path string) error {
	a.setup.Lock()
	defer a.setup.Unlock()
	path, err := a.linkable(path)
	if err != nil {
		return err
	} else if err := a.moves.around(path); err != nil {
		return err
	}
	cfg := a.Config()
	now := rights.Clone(cfg.Folders)
	var old *wire.Folder
	if i := slices.IndexFunc(now, func(f wire.Folder) bool { return f.Root }); i >= 0 {
		if now[i].Path == path {
			return nil
		}
		x := now[i]
		old, now = &x, slices.Delete(now, i, i+1)
	}
	if rights.Find(now, path) == nil {
		now = append(now, wire.Folder{Path: path, Sandbox: true, Who: map[string]wire.Rule{}})
		if f := rights.Find(now, path); old != nil {
			like(f, old)
			if f.OnlyFor != "" { // such a yes does not move along, but what it was for does
				f.Local = true
			}
			if a.wide(path) {
				for id := range f.Who {
					careful(now, path, id)
				}
			}
		} else {
			a.begin(now, path)
		}
	}
	rights.Find(now, path).Root = true
	now = rights.Fill(now, a.setting())
	if err := a.mayLeave(now); err != nil {
		return err
	}
	return a.replace(cfg.Name, "", now, rights.Describe(cfg.Folders, now, a.accountName))
}

// Change changes the setup. It widens rights only if a person at this
// computer decided so.
func (a *App) Change(by string, here, spread bool, changes ...wire.Change) error {
	a.setup.Lock()
	defer a.setup.Unlock()
	return a.changeLocked(by, here, spread, changes...)
}

// changeLocked is Change for who holds a.setup already.
func (a *App) changeLocked(by string, here, spread bool, changes ...wire.Change) error {
	changes, err := a.moves.changes(a.Config().Folders, changes)
	if err != nil {
		return err
	}
	now, text, wider, err := a.planned(changes, here)
	if err != nil {
		return err
	}
	if !here && (wider || slices.ContainsFunc(changes, unsets)) {
		return errWider
	}
	old := a.Config().Folders
	if here { // what another device takes away goes at once
		if err := a.mayLeave(now); err != nil {
			return err
		}
	}
	a.unlinks(changes)
	if err := a.replace(by, "", now, text); err != nil {
		return err
	}
	if here {
		if err := a.linkedHere(changes); err != nil {
			return err
		}
	}
	if spread {
		a.spread(old, changes)
	}
	return nil
}

// linkedHere takes over that a person linked folders in the window of this computer, whatever a phone
// did with them before.
func (a *App) linkedHere(changes []wire.Change) error {
	by := a.Config().ByPhone
	for _, c := range changes {
		if _, is := by[c.Folder]; is && c.What == wire.Link && c.To == wire.Yes {
			if err := a.keep(func(now *Config) { now.madeByPhone(c.Folder, false) }); err != nil {
				return err
			}
		}
	}
	return nil
}

// unsets reports whether a change takes a rule away. Only a person here does that, also if
// there is none.
func unsets(c wire.Change) bool { return c.To == "" && c.Model == "" }

// lessen carries out the narrowings of one choice from elsewhere as one change. Each is
// looked at by itself, as if it came alone: what would give more here is passed over, and
// the rest counts.
//
// The caller holds a.setup.
func (a *App) lessen(by string, changes []wire.Change) error {
	cfg, wide := a.Config(), once(a.wide)
	old := cfg.Folders
	for _, c := range changes {
		if next, _, wider, err := a.plannedFrom(cfg, []wire.Change{c}, false, notHeld, wide); err == nil && !wider && !unsets(c) {
			cfg.Folders = next
		}
	}
	return a.replace(by, "", cfg.Folders, a.describes(old, cfg.Folders))
}

// ModelChoice says which models may work in a folder.
type ModelChoice struct {
	Folder string
	Picks  map[string][]string // per account, by their full names
	Inside bool                // the folders in it with rules of their own go along
	Every  bool                // instead of Picks: all models again of the accounts that have one now
}

// ChooseModels keeps a folder for some models, or not any more, as one change of a
// person at this computer. What it does goes by the rules of this moment, so nothing can
// change them between the look and the change: an account that came just then would
// still be open, in a folder that looks closed.
func (a *App) ChooseModels(q ModelChoice) error {
	a.setup.Lock()
	defer a.setup.Unlock()
	cfg := a.Config()
	q.Folder = a.moves.ruled(cfg.Folders, q.Folder)
	cfg.Folders = a.moves.own(cfg.Folders, q.Folder, a.setting())
	if q.Every {
		if len(q.Picks) > 0 {
			return errors.New("choose some models or every model, not both")
		}
		changes, err := rights.Every(cfg.Folders, q.Folder)
		if err == nil && q.Inside {
			var in []wire.Change
			in, err = rights.EveryInside(cfg.Folders, q.Folder)
			changes = append(changes, in...)
		}
		if err != nil {
			return err
		}
		// It takes nothing away. That a tick is no rule of its own any more would do that
		// on the other computers, where the account stays on Never.
		return a.changeLocked(cfg.Name, true, false, changes...)
	}
	ids := []string{}
	for _, x := range cfg.Accounts {
		ids = append(ids, x.ID)
	}
	changes, err := rights.Choose(cfg.Folders, q.Folder, ids, q.Picks, false)
	if err != nil {
		return err
	}
	// A short name can mean another model tomorrow. One that no account offers now can
	// keep the tick that it had.
	f := rights.Find(cfg.Folders, q.Folder)
	for id, names := range q.Picks {
		has := a.models(id)
		for _, m := range names {
			if _, had := f.Models[id][m]; !had && !slices.Contains(has, m) {
				return errors.New(a.accountName(id) + " has no model with the full name " + m)
			}
		}
	}
	if q.Inside {
		in, err := rights.ChooseInside(cfg.Folders, q.Folder, ids, q.Picks, false)
		if err != nil {
			return err
		}
		changes = append(in, changes...)
	}
	return a.changeLocked(cfg.Name, true, true, changes...)
}

// spread sends what became narrower to the server, for the other computers
// with the same folder. Without a connection it waits.
func (a *App) spread(list []wire.Folder, changes []wire.Change) {
	cfg := a.Config()
	changes, err := a.moves.changes(list, changes)
	if err != nil {
		return
	}
	cuts, accounts := []wire.Cut{}, a.settingOf(cfg).Accounts
	for _, c := range changes {
		list = a.moves.own(list, c.Folder, a.settingOf(cfg))
		next, wider, err := rights.Apply(list, c)
		if err != nil {
			continue
		}
		wider = wider || rights.ReadsMore(list, next, accounts)
		if !wider && c.What != wire.Link && c.What != wire.Sandbox && c.What != wire.VPN && c.What != wire.Repo && c.What != wire.Local && c.What != wire.Others && !rights.Alike(list, next) {
			cut := wire.Cut{At: time.Now().UnixMilli(), By: cfg.Name, Folder: rights.Name(list, c.Folder), Model: c.Model, Allow: c.Allow, What: c.What, To: c.To}
			for _, x := range cfg.Accounts {
				if x.ID == c.Account {
					cut.Kind, cut.Account = x.Kind, x.Name
				}
			}
			cuts = append(cuts, cut)
		}
		list = next
	}
	if len(cuts) > 0 {
		a.keep(func(c *Config) { c.Pending = append(slices.Clone(c.Pending), cuts...) })
		go a.sendCuts(context.Background())
	}
}

func (a *App) sendCuts(ctx context.Context) {
	a.cuts.Lock()
	defer a.cuts.Unlock()
	list := a.Config().Pending
	if len(list) == 0 || a.LinkState() != Linked {
		return
	}
	if b, err := json.Marshal(list); err == nil && a.post(ctx, "/api/app/cuts", b) == nil {
		a.keep(func(c *Config) { c.Pending = slices.Clone(c.Pending[len(list):]) })
	}
}

// Restore puts back how the setup was before one of the changes in the
// history. The rules of a folder that got another name since then come on it as it is called now.
func (a *App) Restore(at int64) error {
	a.setup.Lock()
	defer a.setup.Unlock()
	next, text, err := a.earlier(at)
	if err != nil {
		return err
	}
	if err := a.mayLeave(next.Folders); err != nil {
		return err
	}
	return a.put(a.Config().Name, "", next, text)
}

// earlier works that out, and what changes by it, without doing it. The caller holds a.setup.
func (a *App) earlier(at int64) (next setup, text []string, err error) {
	if err := a.moves.waits(); err != nil { // an earlier setup only knows one of its names
		return next, nil, err
	}
	for _, c := range a.History(1000) {
		if c.At != at {
			continue
		}
		cfg := a.Config()
		now, err := a.sinceThen(rights.Clone(c.Before), c.After)
		if err != nil {
			return next, nil, err
		}
		if !c.Asking {
			keepOut(now, cfg.Accounts)
		}
		for _, f := range now {
			a.known(&f)
		}
		now = slices.DeleteFunc(now, func(f wire.Folder) bool {
			_, err := a.linkable(f.Path)
			// A disk that is not connected is no reason to unlink.
			return err != nil && !(notThere(f.Path) && rights.Find(cfg.Folders, f.Path) != nil)
		})
		s := a.setting()
		next = setup{cfg.Mode, cfg.Chosen, cfg.Direct, cfg.Far, both(c.Apart, cfg.apart()), now}
		if c.Mode == "" { // from before there was a setting, so that stays
			next.Folders = rights.Keep(now, s)
		} else if c.Mode != cfg.Mode || c.Chosen != cfg.Chosen || c.Direct != cfg.Direct {
			next.Mode, next.Chosen, next.Direct, next.Far = c.Mode, c.Chosen, c.Direct, c.Far
			s.Mode, s.Chosen, s.Direct = known(c.Mode), c.Chosen, opens(c.Mode, c.Direct)
			text = append(text, "how agents work on this computer: "+called(cfg.Mode, cfg.Direct)+" → "+called(c.Mode, c.Direct))
		}
		if !slices.Equal(next.Apart, cfg.Apart) {
			text = append(text, a.saysApart(cfg.Apart, next.Apart))
		}
		next.Folders = a.shutClones(cfg.Folders, stillOnly(cfg.Folders, rights.Fill(next.Folders, s), s), s)
		text = append(text, rights.Describe(cfg.Folders, next.Folders, a.accountName)...)
		return next, text, nil
	}
	return next, nil, errors.New("this change is not in the history")
}

// mayLeave refuses a new list of folders if a session that is at work would lose
// its folder. The caller holds a.setup.
func (a *App) mayLeave(now []wire.Folder) error {
	old := a.Config().Folders
	folders := map[string]string{}
	a.works.mu.Lock()
	for id, w := range a.works.all {
		if !w.Apart { // it has no linked folder to lose
			folders[id] = w.Folder
		}
	}
	for _, h := range a.works.halts {
		if !h.apart {
			folders[h.session] = h.folder
		}
	}
	a.works.mu.Unlock()
	leave := []string{}
	for id, folder := range folders {
		if rights.Around(old, folder) != nil && rights.Around(now, folder) == nil {
			leave = append(leave, id)
		}
	}
	return a.inTheWay(leave, "a session is still at work in a folder that would be unlinked; stop it first")
}

// replace puts a new list of folders in force. The caller holds a.setup.
func (a *App) replace(by, session string, now []wire.Folder, text []string) error {
	cfg := a.Config()
	return a.put(by, session, setup{cfg.Mode, cfg.Chosen, cfg.Direct, cfg.Far, cfg.Apart, now}, text)
}

// put does that with the setting of the computer as well.
func (a *App) put(by, session string, next setup, text []string) error {
	old, now := a.Config(), rights.Clone(next.Folders) // it can be the list that others read now
	to := old
	to.Mode, to.Chosen, to.Direct = next.Mode, next.Chosen, next.Direct
	now = a.moves.beside(old.Folders, now, a.settingOf(to))
	rights.KeepWho(old.Folders, now)
	same := old.Mode == next.Mode && old.Chosen == next.Chosen && old.Direct == next.Direct && old.Far == next.Far && slices.Equal(old.Apart, next.Apart)
	if same && rights.Same(old.Folders, now) {
		return nil
	}
	to.Far, to.Apart, to.Folders = next.Far, next.Apart, now
	changed, err := a.mayOpen(old, to)
	if err != nil && session != "" { // its agent hears this, and not why
		return errWider
	} else if err != nil {
		return err
	}
	defer changed()
	at := time.Now().UnixMilli()
	who := by
	if session != "" {
		who = "" // a person approved it there; by is not a name then
	}
	rights.Mark(old.Folders, now, who, at)
	if !same || !rights.OnlyWho(old.Folders, now) { // else there is nothing to tell, or to put back
		if err := a.writeHistory(at, old, by, session, text); err != nil { // the history first: without it nothing changes
			return unsaved{err}
		}
	}
	if err := a.toolsStay(now, old.Accounts); err != nil {
		return unsaved{err}
	}
	wasFree := a.apartFree()
	if err := a.keep(func(c *Config) {
		c.Mode, c.Chosen, c.Direct, c.Far, c.Apart, c.Folders, c.Closing = next.Mode, next.Chosen, next.Direct, next.Far, next.Apart, now, closing(old, now)
	}); err != nil {
		return unsaved{err}
	}
	changed()
	a.enforce(old.Folders, now)
	a.recheckDesk()
	if known(old.Mode) != wire.ModeSandbox && known(next.Mode) == wire.ModeSandbox {
		go a.takeAdmin(wire.AdminWord{Do: wire.AdminNone}, by, true)() // it is off before this line is over
	}
	if old.Far != next.Far {
		a.farChanged(next.Far)
	}
	if old.Far != next.Far || !slices.Equal(old.apart(), a.Config().apart()) { // the server hears that when the app connects
		a.mu.Lock()
		a.relink()
		a.mu.Unlock()
	} else {
		a.apartNews(wasFree)
	}
	go func() {
		a.tellFolders(context.Background())
		a.tellMissing(context.Background(), false)
		a.tellTools(context.Background())
	}()
	a.startRepos()
	a.readyAhead()
	return nil
}

// writeHistory adds a line to the history of the setup. The caller holds a.setup.
func (a *App) writeHistory(at int64, old Config, by, session string, text []string) error {
	before, opened := kept(a.moves.here(old.Folders)) // one that is on its way is in it once
	line, err := json.Marshal(Changed{At: at, By: by, Session: session, Text: text, Before: before, Opened: opened, Asking: true, Mode: old.Mode, Chosen: old.Chosen, Direct: old.Direct, Far: old.Far, Apart: old.Apart, After: a.lastName()})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(a.historyFile(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return errors.Join(err, f.Sync(), f.Close())
}

// closing lists the clones that have rules because they were unlinked, and that
// are not there yet.
func closing(old Config, now []wire.Folder) []string {
	list := slices.Clone(old.Closing)
	for _, f := range old.Folders {
		for _, r := range f.Repos {
			if clone := clonePath(f.Path, r); rights.Find(old.Folders, clone) == nil && !slices.Contains(list, clone) && !hasGit(clone) {
				list = append(list, clone)
			}
		}
	}
	return slices.DeleteFunc(list, func(clone string) bool { f := rights.Find(now, clone); return f == nil || !f.Local })
}

// enforce stops what may not go on. The levels need nothing here: those are
// looked up for each action.
func (a *App) enforce(old, now []wire.Folder) {
	a.works.mu.Lock()
	all := map[string]work{}
	for id, w := range a.works.all {
		all[id] = *w
	}
	a.works.mu.Unlock()
	for id, w := range all {
		if w.Folder == "" {
			continue
		}
		old, now, news := a.withOwn(old, w), a.withOwn(now, w), "the linked folders inside this one changed; your next message goes on with that"
		if w.Apart {
			news = "the folders that are closed to this account changed; your next message goes on with that"
		}
		if err := may(now, w); err != nil {
			a.opt.Agent.Renew(id, err.Error())
		} else if w.Place == wire.Direct && !slices.Equal(a.hiddenFrom(old, w), a.hiddenFrom(now, w)) {
			a.opt.Agent.Renew(id, news)
		} else if w.Place == wire.Direct && stays(old, w) != stays(now, w) {
			a.opt.Agent.Renew(id, "whether this folder works with GitHub changed; your next message goes on with that")
		} else {
			a.binds(id, now, w)
		}
	}
}

// allowed says why an account may not work somewhere, if it may not. In a folder that is
// kept for some models it names those.
func allowed(list []wire.Folder, folder, account, model, place string) error {
	f := rights.Around(list, folder)
	if f == nil {
		return errors.New("this folder is not linked on this computer any more")
	}
	if rights.Level(f, account, model) == wire.No {
		if names := ticked(list, f); names != "" {
			return errors.New("this account may not work in this folder with this model; only these models may work here: " + names)
		}
		return errors.New("this account may not work in this folder")
	}
	if place == wire.Sandbox && !f.Sandbox {
		return errors.New("the sandbox is off for this folder; this session can go on once it is on again")
	}
	if place != wire.Sandbox && !opensHere(f) {
		return errors.New("this folder only allows work in the sandbox; this session can go on once direct work is allowed again")
	}
	return nil
}

// opensHere says whether a folder lets agents work directly on this computer. The start of an
// agent asks this, and so does worksHere.
func opensHere(f *wire.Folder) bool { return f.Direct }

// worksHere says whether anything lets an agent work directly on this computer now, for what may
// not be there then, such as a sign-in without a password. It looks at each thing that lets one
// in and not only at the choice for all folders, because they stand apart in the settings and
// need not agree. If in doubt it says yes: also for a folder in which no account may work.
func (c Config) worksHere() bool {
	return known(c.Mode) != wire.ModeSandbox || c.Far || len(c.apart()) > 0 ||
		slices.ContainsFunc(c.Folders, func(f wire.Folder) bool { return opensHere(&f) })
}

// ticked names the models that may work in a folder that is kept for some, or none.
func ticked(list []wire.Folder, f *wire.Folder) string {
	may, _ := rights.Only(list, f)
	names := slices.Concat(slices.Collect(maps.Values(may))...)
	slices.Sort(names)
	return strings.Join(slices.Compact(names), ", ")
}

// keepOut makes a no of what is not set. That is what it meant before there
// was such a thing as asking first. An own model stays unset: it could read
// that folder from the one above it, and now it asks before it works there.
func keepOut(list []wire.Folder, accounts []agent.Account) {
	for _, f := range list {
		for _, x := range accounts {
			if _, in := f.Who[x.ID]; !in && x.Kind != wire.Own {
				r := rights.Default
				r.Use = wire.No
				f.Who[x.ID] = r
			}
		}
	}
}

// tellFolders tells the server the folders and their rules, one message at a
// time. Otherwise the older of two could arrive last, and stay. If one does not
// arrive, the app connects anew, which tells them too.
func (a *App) tellFolders(ctx context.Context) {
	a.telling.Lock()
	defer a.telling.Unlock()
	if b, err := json.Marshal(a.moves.told(a.Config().Folders)); err == nil && a.LinkState() == Linked && a.post(ctx, "/api/app/folders", b) != nil {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.relink()
	}
}

// narrow carries out what was taken away on another device. It goes by name,
// but unlinking by path, and never gives anything.
//
// A choice of models comes as many of these, which say how many still follow. Those are
// one change, so the first ones wait for the last. If that does not come, the server tells
// all of them again with the next connection, because none was carried out. Whatever else
// comes in between, they count before that.
func (a *App) narrow(c wire.Cut) {
	if cut := a.Config().Cut; a.behind || cut != nil && c.N <= *cut {
		return
	}
	part := c.Path == "" && (c.What == wire.Who || c.What == wire.Others) // else it is of no choice of models
	if n := len(a.choice); n > 0 {
		last := a.choice[n-1]
		if c.N <= last.N {
			return // it came twice
		}
		if !part || c.By != last.By || c.More != last.More-1 {
			a.carryCuts(a.choice)
			a.choice = nil
		}
	}
	if !part {
		a.carryCuts([]wire.Cut{c})
		return
	}
	if a.choice = append(a.choice, c); c.More <= 0 {
		a.carryCuts(a.choice)
		a.choice = nil
	}
}

// carryCuts does that with one narrowing, or with those of one choice.
//
// It finds the folders and changes them in one go. Else a folder could get another name in
// between, and what is taken away would be about a place that is not there any more.
func (a *App) carryCuts(list []wire.Cut) {
	a.setup.Lock()
	defer a.setup.Unlock()
	cfg, changes := a.Config(), []wire.Change{}
	for _, c := range list {
		// The server calls a folder by its old name until it heard that all is done.
		theirs := cfg
		theirs.Folders = a.moves.told(cfg.Folders)
		mine := []wire.Change{}
		for _, x := range append(changesOf(cfg, c), changesOf(theirs, c)...) {
			if x.Folder = a.moves.ruled(cfg.Folders, x.Folder); !slices.Contains(mine, x) {
				mine = append(mine, x)
			}
		}
		changes = append(changes, mine...)
	}
	last := list[len(list)-1]
	var lost unsaved
	if len(list) > 1 {
		errors.As(a.lessen(last.By, changes), &lost)
	} else {
		for _, c := range changes {
			if errors.As(a.changeLocked(last.By, false, false, c), &lost) {
				break
			}
		}
	}
	if lost.error != nil { // it does not count here, so the server has to say it again
		log.Printf("a right that was taken away on another device could not be kept: %v", lost.error)
		a.behind = true
		time.AfterFunc(shiftAgain, func() {
			a.mu.Lock()
			a.relink()
			a.mu.Unlock()
		})
		return
	}
	a.followed(cfg.Home, last.N)
}

// changesOf gives what a narrowing changes on this computer.
func changesOf(cfg Config, c wire.Cut) (out []wire.Change) {
	for _, f := range cfg.Folders {
		if rights.Name(cfg.Folders, f.Path) != c.Folder || c.Path != "" && c.Path != f.Path {
			continue
		}
		if c.Account == "" {
			out = append(out, wire.Change{Folder: f.Path, What: c.What, To: c.To, Repo: c.Repo, Allow: c.Allow})
			continue
		}
		for _, x := range cfg.Accounts {
			if x.Kind == c.Kind && strings.EqualFold(x.Name, c.Account) {
				out = append(out, wire.Change{Folder: f.Path, Account: x.ID, Model: c.Model, Allow: c.Allow, What: c.What, To: c.To})
			}
		}
	}
	return out
}

// unsaved is that the disk did not take a change of the setup.
type unsaved struct{ error }

func (e unsaved) Unwrap() error { return e.error }

// followed writes down up to which narrowing this computer went along with its server.
func (a *App) followed(home string, n int64) {
	a.keep(func(now *Config) {
		if now.Home == home { // else it is of a server that this computer left meanwhile
			now.Cut = &n
		}
	})
}

// ---- What an agent may do ----

// decide answers what an agent asks, by the rights of the folder as they are
// now. A command that is approved, directly on the computer, has no wall
// around it, so there a person decides, unless they said before that its kind
// is fine.
func (a *App) decide(session string, act agent.Action) string {
	w := a.judging(session)
	list := a.rules(w)
	if may(list, w) != nil || a.outbox.broken() { // what cannot be written down does not happen
		return wire.No
	}
	act = a.unwritten(session, w, act)
	rule := rights.Of(rights.Around(list, w.Folder), w.Account)
	boxed := w.Place == wire.Sandbox
	switch act.What {
	case wire.Write:
		if rule.Write == wire.No {
			return wire.No
		}
		rules := rulerOf(list)
		if !boxed && slices.ContainsFunc(act.Paths, func(p string) bool {
			real, err := a.realOf(w, p)
			if err != nil && err != errUnopened {
				real = filepath.Clean(p)
			}
			in, _ := a.inTwins(w, rules, real)
			return in == wire.No || a.shutIn(w, real) || rules.never(real, w.Account, w.Real) ||
				slices.ContainsFunc(rules.others(w, real), func(f *wire.Folder) bool { return a.inFolder(w, f, false) == wire.No })
		}) {
			return wire.No
		}
		for _, p := range act.Paths {
			switch in := a.inside(w, session, p); {
			case !in && boxed:
				return wire.No
			case !in && !a.ownFile(session, w, p) && !a.free(w):
				return wire.Asks
			case !in && unsure(p, false): // it can be a closed place
				return wire.Asks
			}
		}
		if len(act.Paths) == 0 {
			return wire.Asks
		}
		if !boxed { // a folder deeper can have stricter rules
			for _, p := range act.Paths {
				real, err := a.realOf(w, p)
				if err != nil {
					return rights.Least(rule.Write, wire.Asks)
				}
				for _, f := range rules.others(w, real) {
					rule.Write = rights.Least(rule.Write, a.inFolder(w, f, false))
				}
				if in, _ := a.inTwins(w, rules, real); in != wire.Yes {
					rule.Write = rights.Least(rule.Write, in)
				}
			}
		}
		if rule.Write == wire.Asks && a.granted(w, a.kindsOf(session, act)) {
			return wire.Yes
		}
		return rule.Write
	case wire.Run:
		// A command can change files, so it never gets more than that.
		level := rights.Least(rule.Run, rule.Write)
		if level == wire.No || !boxed && (stays(list, w) && kinds.GitHub(act.Command) || a.refused(w, act) != "") {
			return wire.No
		}
		if boxed {
			if why, _ := a.holds(session, w, act); why != "" {
				return wire.Asks
			}
			if level == wire.Yes {
				return wire.Yes
			}
		} else if a.free(w) {
			if why, land := a.holds(session, w, act); why == "" || a.granted(w, land) {
				return wire.Yes
			}
			return wire.Asks
		}
		if a.granted(w, a.kindsOf(session, act)) {
			return wire.Yes
		}
		return wire.Asks
	case wire.Net:
		if rule.Net == wire.Asks && a.granted(w, a.kindsOf(session, act)) {
			return wire.Yes
		}
		return rule.Net
	case "Read", "Glob", "Grep":
		if boxed && act.What == "Read" && len(act.Paths) == 1 && a.tookIn(session, act.Paths[0]) {
			return wire.Yes
		}
		if boxed { // outside its own copy; the commands can look there
			return wire.No
		}
		paths := act.Paths
		if len(paths) == 0 && act.Far != "" && a.free(w) {
			paths = []string{act.Far}
		}
		if len(paths) == 0 {
			return wire.Asks
		}
		for _, p := range paths {
			// Elsewhere it goes through read_outside, so that a person is
			// asked once, with the place it is really about.
			if real, err := a.realOf(w, p); err != nil || !filepath.IsAbs(p) || !a.mayRead(w, real) && !a.ownPlace(session, w, act, p, false) && !a.freeRead(w, real, act.What != "Read") ||
				act.What != "Read" && a.untold(w, real) {
				return wire.No
			}
		}
		return wire.Yes
	}
	if a.granted(w, a.kindsOf(session, act)) {
		return wire.Yes
	}
	if act.What == "network" && rule.Net != wire.No && a.auto(w) { // a command of Codex
		return wire.Yes
	}
	return wire.Asks
}

// inside reports whether a file is part of the session's own files. Git's own
// files do not count: what is in there can start programs.
func (a *App) inside(w work, session, path string) bool {
	if w.Place == wire.Sandbox {
		b := a.boxOf(session)
		if b == nil || !strings.HasPrefix(path, "/") {
			return false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		real, err := b.Real(ctx, path)
		return err == nil && strings.HasPrefix(real, w.Box+"/")
	}
	if len(w.Copies) > 0 && a.loose(w, path) {
		return true
	}
	dir := w.Dir
	if dir == "" {
		dir = w.Folder
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil || !filepath.IsAbs(path) {
		return false
	}
	real, err := a.realOf(w, path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(dir, real)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return false
	}
	return !slices.ContainsFunc(strings.Split(filepath.ToSlash(rel), "/"), protected)
}

// protected reports whether a name in a path belongs to git or to Workmate.
func protected(s string) bool {
	// Windows also takes short names and names with something behind them.
	s = strings.ToLower(s)
	return strings.HasPrefix(s, ".git") && s != ".gitignore" && s != ".gitattributes" && s != ".github" || strings.HasPrefix(s, "git~") || s == ".workmate"
}

// ---- What an agent may ask of Workmate ----

var tools = []agent.Tool{
	{Name: "show_setup", Description: "Shows the rights in the linked folder of this session, and which other folders and accounts Workmate knows. Read this before you propose a change.",
		Input: map[string]any{"type": "object", "properties": map[string]any{}}},
	{Name: "propose_setup", Description: "Proposes a change of the Workmate setup: linked folders and what each account may do there. The user sees what would change and approves or refuses; you get the answer. Only propose what the user asked for, or what you need and cannot do.",
		Input: map[string]any{"type": "object", "required": []string{"changes", "reason"}, "properties": map[string]any{
			"reason": map[string]any{"type": "string", "description": "Why, in one sentence for the user."},
			"changes": map[string]any{"type": "array", "minItems": 1, "maxItems": 20, "items": map[string]any{"type": "object", "required": []string{"what", "to"}, "properties": map[string]any{
				"folder":  map[string]any{"type": "string", "description": "Full path on the user's computer. Leave out for the folder of this session."},
				"account": map[string]any{"type": "string", "description": "Name of the account, for account, write, run, net and push. Leave out for the account of this session."},
				"model":   map[string]any{"type": "string", "description": "Only with account: the full name of one model that differs from its account."},
				"repo":    map[string]any{"type": "string", "description": "Only for repo: the repository on GitHub, as owner/name."},
				"what": map[string]any{"type": "string", "enum": []string{wire.Link, wire.Sandbox, wire.Direct, wire.VPN, wire.Who, wire.Write, wire.Run, wire.Net, wire.Push, wire.Repo, wire.Local},
					"description": "link: the folder is linked. sandbox: sessions may work in the sandbox. direct: sessions may work on the computer itself, without a wall. vpn: what commands in the sandbox do on the internet goes through the VPN, if the user has one. account: the account may work in the folder; with ask the user is asked once in each session. write: change files. run: run commands. net: use the internet. push: push to the repository. repo: a repository on GitHub is linked to the folder, and each session there gets its own copy of it; no unlinks it, and its clone stays but cannot push. local: yes unlinks the folder from GitHub, and those in it with rules of their own; git works, but nothing is pushed and nothing happens on GitHub. No links only that folder again."},
				"to": map[string]any{"type": "string", "enum": []string{wire.Yes, wire.Asks, wire.No}, "description": "ask is only for account, write, run, net and push. For the last four the user is asked each time."},
			}}},
		}}},
	{Name: "read_note", Description: "Reads a skill or a memory of the user in full. Their names are in what you got at the start.",
		Input: map[string]any{"type": "object", "required": []string{"kind", "name"}, "properties": map[string]any{
			"kind": map[string]any{"type": "string", "enum": []string{wire.Skill, wire.MemoryNote, wire.Instructions}},
			"name": map[string]any{"type": "string", "description": "Empty for instructions."},
		}}},
	{Name: "propose_note", Description: "Proposes to add, change or remove instructions, a skill or a memory. The user sees the whole text and approves or refuses; you get the answer. Read an existing one first, because your text replaces it.",
		Input: map[string]any{"type": "object", "required": []string{"kind", "reason"}, "properties": map[string]any{
			"kind":   map[string]any{"type": "string", "enum": []string{wire.Instructions, wire.Skill, wire.MemoryNote}, "description": "instructions: every session gets them in full, so keep them short. skill: a way of working, read when it is needed. memory: something lasting that was learned."},
			"name":   map[string]any{"type": "string", "description": "Small letters, digits and dashes. Leave out for instructions."},
			"about":  map[string]any{"type": "string", "description": "One line that says when this is useful. Leave out for instructions."},
			"text":   map[string]any{"type": "string", "description": "The whole new text, in Markdown."},
			"folder": map[string]any{"type": "string", "description": "For which folder, by its name as show_setup gives it. It counts in the folders inside that one too. Leave out for the folder of this session; use * for every folder."},
			"models": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Only for a skill that is not for every model: claude, chatgpt or local for all models of that kind, or a part of a model's name, such as qwen. Leave out for every model, which is the usual choice."},
			"files": map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"path", "text"}, "properties": map[string]any{
				"path": map[string]any{"type": "string"}, "text": map[string]any{"type": "string"}}},
				"description": "Only for a skill: all text files that come with it, such as scripts. Leave out to keep those it has; an empty list removes them."},
			"remove": map[string]any{"type": "boolean"},
			"reason": map[string]any{"type": "string", "description": "Why, in one sentence for the user."},
		}}},
	{Name: "read_outside", Description: "Reads a text file, or lists a folder, on the user's computer outside the folder of this session. The user is asked once for each place; after that the session may read all that is below it. So ask for the folder if you need more than one file in it, and only for what the task needs.",
		Input: map[string]any{"type": "object", "required": []string{"path", "reason"}, "properties": map[string]any{
			"path":   map[string]any{"type": "string", "description": "Full path on the user's computer."},
			"reason": map[string]any{"type": "string", "description": "Why, in one sentence for the user."}}}},
	filesTool, computerTool, putTool,
	{Name: "push", Description: "Pushes the commits of this session's branch to the repository it came from, with the user's own sign-in. Use this instead of git push. Commit first.",
		Input: map[string]any{"type": "object", "properties": map[string]any{
			"repo": map[string]any{"type": "string", "description": "Which repository, as owner/name. Only needed if this session has more than one; each is in a folder of its own."}}}},
}

func (a *App) call(session, use, tool string, input json.RawMessage) agent.Reply {
	if a.threads.has(session) { // it has tools of its own, see PrivateStart
		return agent.Reply{Text: noTool(tool)}
	}
	w := a.works.get(session)
	w.use = use
	if err := may(a.rules(w), w); err != nil {
		return agent.Reply{Text: err.Error()}
	}
	if w.Apart && !slices.Contains(apartTools, tool) {
		return agent.Reply{Text: noTool(tool)}
	}
	if isToolName(tool) {
		return a.useTool(session, w, tool, input)
	}
	switch tool {
	case "show_setup":
		return agent.Reply{Text: a.showSetup(w), OK: true}
	case "propose_setup":
		return said(a.propose(session, w, input))
	case "read_outside":
		return said(a.readOutside(session, w, input))
	case filesTool.Name:
		return said(a.sharedFiles(session, w, input))
	case computerTool.Name:
		return said(a.useComputer(session, w, input))
	case adminTool.Name:
		return said(a.runAsAdmin(session, input))
	case putTool.Name:
		var q struct{ Reason string }
		json.Unmarshal(input, &q)
		return said(a.putBack(session, w, q.Reason))
	case "push":
		return said(a.push(session, w, input))
	case deskTool.Name:
		return a.useDesk(session, w, input)
	case askTool.Name:
		return said(a.askForTool(session, w, input))
	case "read_note":
		return said(a.readNote(session, w, input))
	case "propose_note":
		return said(a.proposeNote(session, w, input))
	}
	return said(a.supervise(session, tool, input))
}

// said is an answer without a picture.
func said(text string, ok bool) agent.Reply { return agent.Reply{Text: text, OK: ok} }

// showSetup tells an agent about the folders in which its account may work.
// That others exist, and what they are called, is not its business.
func (a *App) showSetup(w work) string {
	cfg := a.Config()
	type folder struct {
		Folder   string                       `json:"folder"`
		Name     string                       `json:"name"` // for notes
		Current  bool                         `json:"thisSession,omitempty"`
		Sandbox  bool                         `json:"sandbox"`
		Direct   bool                         `json:"direct"`
		Local    bool                         `json:"onlyOnThisComputer,omitempty"`
		OnlyFor  string                       `json:"onlyForRepository,omitempty"`
		Accounts map[string]wire.Rule         `json:"accounts"`
		Models   map[string]map[string]string `json:"modelsThatDiffer,omitempty"` // by account
		Repos    []string                     `json:"repos,omitempty"`
	}
	out := struct {
		Folders  []folder `json:"folders"`
		Accounts []string `json:"accounts"`
		You      string   `json:"yourAccount"`
	}{You: a.accountName(w.Account)}
	cfg.Folders = a.moves.here(cfg.Folders) // one that gets another name is in it once
	here := rights.Around(cfg.Folders, a.moves.ruled(cfg.Folders, w.Folder))
	if w.Apart {
		here = nil
	}
	for i, f := range cfg.Folders {
		if !rights.Ever(&f, w.Account) {
			continue
		}
		x := folder{f.Path, rights.Name(cfg.Folders, f.Path), &cfg.Folders[i] == here, f.Sandbox, f.Direct, f.Local, f.OnlyFor, map[string]wire.Rule{}, map[string]map[string]string{}, f.Repos}
		for id, r := range f.Who {
			x.Accounts[a.accountName(id)] = r
			if len(f.Models[id]) > 0 {
				x.Models[a.accountName(id)] = f.Models[id]
			}
		}
		out.Folders = append(out.Folders, x)
	}
	for _, x := range cfg.Accounts {
		out.Accounts = append(out.Accounts, x.Name)
	}
	b, _ := json.MarshalIndent(out, "", " ")
	if w.Apart {
		return "This session has no linked folder. It works directly on the computer, in a folder of its own, and these are the linked ones:\n" + string(b)
	}
	return string(b)
}

// propose shows a person what an agent wants to change, in Workmate's own
// words, and does it after approval.
func (a *App) propose(session string, w work, input json.RawMessage) (string, bool) {
	var q struct {
		Reason  string
		Changes []wire.Change
	}
	if err := json.Unmarshal(input, &q); err != nil || len(q.Changes) == 0 || len(q.Changes) > 20 {
		return "give between 1 and 20 changes", false
	}
	for i := range q.Changes {
		c := &q.Changes[i]
		if c.Folder == "" {
			c.Folder = w.Folder
			if f := rights.Around(a.Config().Folders, w.Folder); f != nil && c.What != wire.Link {
				c.Folder = f.Path // it has the rights that count there
			}
		}
		if c.To == "" && c.Model == "" || c.What == wire.Rules || c.What == wire.Place {
			return "only a person takes a rule of a folder away, in the Workmate window", false
		}
		switch c.What {
		case wire.Desk:
			return "only the user can say who may use the desktop, in the Workmate window on this computer", false
		case wire.Link, wire.Sandbox, wire.Direct, wire.VPN, wire.Repo, wire.Local, wire.Others:
			c.Account = ""
			continue
		}
		if c.Account == "" {
			c.Account = w.Account
			continue
		}
		j := slices.IndexFunc(a.Config().Accounts, func(x agent.Account) bool { return strings.EqualFold(x.Name, c.Account) })
		if j < 0 {
			return "there is no account called " + c.Account, false
		}
		c.Account = a.Config().Accounts[j].ID
	}
	held := map[string]string{} // folders on another computer, only opened after a yes
	for _, c := range q.Changes {
		if to, yes := a.unopened(w, c.Folder); yes {
			if !filepath.IsAbs(c.Folder) || shuts(a.closed(), to) {
				return "this folder cannot be linked", false
			}
			held[c.Folder] = filepath.Clean(to)
		}
	}
	now, text, wider, err := a.plannedBy(q.Changes, true, func(path string) (string, bool) { to, yes := held[path]; return to, yes })
	if err == nil && rights.Loosens(a.Config().Folders, now) {
		err = errOnly
	}
	if err == nil {
		err = a.mayLeave(now) // no question about what cannot be done
	}
	if err != nil {
		return err.Error(), false
	}
	if len(text) == 0 {
		return "nothing would change: it is like that already", true
	}
	// Who goes to GitHub then is for the person alone, and not in what the agent hears.
	inside := insideGit()
	saw := a.relinks(a.Config().Folders, now, inside)
	shown := slices.Clone(text)
	for _, x := range a.relinked(saw) {
		for _, t := range x.Says {
			shown = append(shown, x.Folder+": "+t)
		}
	}
	detail := strings.Join(shown, "\n") + because(q.Reason)
	if _, no := a.asksOr(session, w.use, wire.Event{Tool: "Setup", Text: text[0], Detail: detail, Why: whyRights, Here: wider, At: time.Now().UnixMilli()},
		"The user did not approve this change. Do not propose it again unless they ask."); no != "" {
		return no, false
	}
	// Meanwhile something else may have changed. Then this is another
	// change than the one that was shown.
	a.setup.Lock()
	defer a.setup.Unlock()
	now, again, more, err := a.plan(q.Changes)
	if err != nil {
		return err.Error(), false
	}
	if len(held) > 0 && !slices.Equal(text, again) {
		return "this folder has another name than the user saw; propose it by that name: " + strings.Join(again, "\n"), false
	}
	further := !slices.EqualFunc(a.relinks(a.Config().Folders, now, inside), saw, rights.Again.Within)
	if !slices.Equal(text, again) || further || more && !wider { // what gives more has a question of its own
		return "the setup changed in the meantime; look at it again", false
	}
	if err := a.mayLeave(now); err != nil {
		return err.Error(), false
	}
	old := a.Config().Folders
	a.unlinks(q.Changes)
	if err := a.replace("approved in a session", session, now, text); err != nil {
		return err.Error(), false
	}
	if err := a.linkedHere(q.Changes); err != nil {
		return err.Error(), false
	}
	a.spread(old, q.Changes)
	return "Approved, and in force now:\n" + strings.Join(text, "\n"), true
}

// because passes on why an agent wants something.
func because(reason string) string {
	if reason = line(reason); reason == "" {
		return ""
	}
	return "\n\nThe agent says: " + reason
}

// LinkFolder links a folder, as a person at this computer.
func (a *App) LinkFolder(path string) error {
	return a.Change(a.Config().Name, true, true, wire.Change{Folder: path, What: wire.Link, To: wire.Yes})
}
