package app

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// ---- Sessions without a linked folder ----
//
// Such a session works directly on this computer, in a new folder of its own. A
// person switches that on in the window of this computer, for the accounts they
// choose. There is no other way: it is no wire.Change, so no proposal, phone or
// server can carry it, and an older setup that is put back only takes away.

// apartDir is the folder in the home folder in which each of them gets its own.
const apartDir = "workmate-sessions"

// apartIn is where that is, by its real path, or nothing if there is no home folder.
func apartIn() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	if home, err = filepath.EvalSymlinks(home); err != nil || !filepath.IsAbs(home) {
		return ""
	}
	return filepath.Join(home, apartDir)
}

// apart gives the accounts that may work without a linked folder now: those that a
// person chose and that are still here. Where a folder without rules of its own only
// allows the sandbox, that is nobody.
func (c Config) apart() []string {
	out := []string{}
	if known(c.Mode) != wire.ModeAuto && !opens(c.Mode, c.Direct) {
		return out
	}
	for _, x := range c.Accounts {
		if slices.Contains(c.Apart, x.ID) {
			out = append(out, x.ID)
		}
	}
	return out
}

// SetApart chooses the accounts that may work without a linked folder, as a person in
// the window of this computer. Without any it is off, and that always works.
func (a *App) SetApart(accounts []string) error {
	a.setup.Lock()
	defer a.setup.Unlock()
	cfg := a.Config()
	next := setup{cfg.Mode, cfg.Chosen, cfg.Direct, cfg.Far, nil, cfg.Folders}
	if len(accounts) > 0 {
		for _, x := range cfg.Accounts {
			if slices.Contains(accounts, x.ID) {
				next.Apart = append(next.Apart, x.ID)
			}
		}
		cfg.Apart = next.Apart
		if len(next.Apart) > 0 && len(cfg.apart()) == 0 {
			return errors.New("on this computer agents only work in the sandbox, so a session always starts in a folder; that is the first choice in Settings")
		}
	}
	return a.put(cfg.Name, "", next, []string{a.saysApart(a.Config().Apart, next.Apart)})
}

// saysApart tells in the history what changed.
func (a *App) saysApart(was, is []string) string {
	say := func(ids []string) string {
		names := []string{}
		for _, id := range ids {
			names = append(names, a.accountName(id))
		}
		if len(names) == 0 {
			return "off"
		}
		return strings.Join(names, ", ")
	}
	return "sessions without a folder: " + say(was) + " → " + say(is)
}

// both gives what is in two lists.
func both(x, y []string) (out []string) {
	for _, s := range x {
		if slices.Contains(y, s) {
			out = append(out, s)
		}
	}
	return out
}

// ---- What such a session may do ----

var errApart = errors.New("this account may not work on this computer without a linked folder now; a person there chooses that in the Workmate window, under Settings. This session can go on once it may")

// withOwn adds the folder of a session without a linked one to a list of linked
// folders, with the rights that count for it at this moment, and leaves the list as it
// is for each other session. So whatever judges a session finds a folder with rules,
// and never an empty name. The setup, the page and the server never see this one.
//
// It works directly on the computer and nowhere else. Who was not chosen gets nothing.
// All else follows the setting of the computer, and the linked folder around it if
// there is one: that has rules that count here too, so nobody gets past those.
func (a *App) withOwn(list []wire.Folder, w work) []wire.Folder {
	if list = a.asNamed(list, w); !w.Apart {
		return list
	}
	return a.ownBy(a.Config(), list, w)
}

// asNamed gives the rules as they count for the model of a session. If only a short name of
// that is known, it is in no folder that is kept for some models.
func (a *App) asNamed(list []wire.Folder, w work) []wire.Folder {
	cfg := a.Config()
	i := slices.IndexFunc(cfg.Accounts, func(x agent.Account) bool { return x.ID == w.Account })
	if i < 0 || w.Real == "" || rights.Full(cfg.Accounts[i].Kind, w.Real) {
		return list
	}
	return rights.Untick(list, w.Account)
}

// ownBy is that by a configuration that need not be the one of now.
func (a *App) ownBy(cfg Config, list []wire.Folder, w work) []wire.Folder {
	rules, own := rulerOf(list), wire.Folder{}
	// A person can link the folder itself too, also by another name.
	mine, linked := with([]string{w.Folder}, allNames(w.Folder)...), map[string]bool{}
	for i, x := range rules.names {
		if slices.ContainsFunc(mine, func(name string) bool { return rights.Within(name, x.Path) && rights.Within(x.Path, name) }) {
			linked[list[rules.of[i]].Path] = true
		}
	}
	same := func(f wire.Folder) bool { return linked[f.Path] }
	var up *wire.Folder
	also := rules.around(w.Folder) // by each name, the nearest one by its own name first
	if i := slices.IndexFunc(also, func(f *wire.Folder) bool { return same(*f) }); i >= 0 {
		up = also[i]
	} else {
		up = rights.Around(list, w.Folder)
	}
	also = slices.DeleteFunc(also, func(f *wire.Folder) bool { return f == up })

	if up != nil { // with what holds for single models, and that it stays away from GitHub
		own = rights.Clone([]wire.Folder{*up})[0]
	}
	if up == nil || !same(*up) {
		own.Set = nil
	}
	own.Path, own.Root, own.Sandbox, own.Direct = w.Folder, false, false, up == nil || up.Direct
	own.Repos, own.Always, own.Off = nil, map[string][]string{}, nil
	if own.Who == nil {
		own.Who = map[string]wire.Rule{}
	}
	if own.Set == nil {
		own.Set = map[string][]string{}
	}
	place := []string{wire.Place, wire.Sandbox, wire.Direct}
	own.Set[""] = append(slices.DeleteFunc(slices.Clone(own.Set[""]), func(x string) bool { return slices.Contains(place, x) }), wire.Place)
	if own.Direct {
		own.Set[""] = append(own.Set[""], wire.Direct)
	}
	ids := []string{w.Account}
	for _, x := range cfg.Accounts {
		ids = append(ids, x.ID)
	}
	chosen := cfg.apart()
	for _, id := range ids {
		if !slices.Contains(chosen, id) {
			own.Who[id] = wire.Rule{Use: wire.No, Write: wire.No, Run: wire.No, Net: wire.No, Push: wire.No, Desk: wire.No}
			own.Set[id] = []string{wire.Who, wire.Write, wire.Run, wire.Net, wire.Push, wire.Desk, wire.Auto}
			delete(own.Models, id) // a yes for one model would win
			delete(own.Known, id)
		}
	}

	around := []wire.Folder{own}
	for _, f := range list {
		if rights.Within(f.Path, w.Folder) && !same(f) {
			around = append(around, f)
		}
	}
	s := a.settingOf(cfg)
	s.Wide = nil // it holds nothing but what the session makes
	own = *rights.Find(rights.Fill(around, s), w.Folder)
	for _, g := range also {
		own.Local = own.Local || g.Local
		at := *g
		at.Path, at.Sandbox = own.Path, false
		if rights.Wider([]wire.Folder{at}, []wire.Folder{own}) {
			own.Direct = false // so nobody works here
		}
	}
	return append(slices.DeleteFunc(slices.Clone(list), same), own)
}

// apartHow says for each account what an ordinary command directly on this computer gets
// in a session without a linked folder, if a person chooses that account: it goes on, it
// asks, or the account does not work there at all. A person reads it before they choose,
// so it goes by the same rights as such a session and has none of its own.
func (a *App) apartHow() map[string]string {
	cfg, in, out := a.Config(), apartIn(), map[string]string{}
	cfg.Apart = nil
	for _, x := range cfg.Accounts {
		cfg.Apart, out[x.ID] = append(cfg.Apart, x.ID), wire.No
	}
	if in == "" || len(cfg.Accounts) == 0 {
		return out
	}
	w := work{Folder: filepath.Join(in, "new"), Account: cfg.Accounts[0].ID, Place: wire.Direct, Apart: true}
	w.now = a.ownBy(cfg, cfg.Folders, w)
	f := rights.Around(w.now, w.Folder)
	for id := range out {
		w.Account = id
		switch {
		case !f.Direct || !rights.Ever(f, id): // it stays at no
		case a.free(w):
			out[id] = wire.Yes
		default:
			out[id] = wire.Asks
		}
	}
	return out
}

// apartFree gives the accounts whose commands go on by themselves in a session without a
// linked folder, and that may ask for the desktop there.
func (a *App) apartFree() (list []string) {
	cfg, in := a.Config(), apartIn()
	if in == "" || !cfg.Desk || len(cfg.apart()) == 0 {
		return nil
	}
	w := work{Folder: filepath.Join(in, "new"), Place: wire.Direct, Apart: true}
	w.now = a.ownBy(cfg, cfg.Folders, w)
	f := rights.Around(w.now, w.Folder)
	for _, id := range cfg.apart() {
		if w.Account = id; a.free(w) && rights.Of(f, id).Desk == wire.Asks {
			list = append(list, id)
		}
	}
	return list
}

// apartNews connects again if that list is another one by now: the server hears it with a hello.
func (a *App) apartNews(was []string) {
	if slices.Equal(was, a.apartFree()) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.relink()
}

// staysHere reports whether something that a session works on stays away from GitHub.
func (a *App) staysHere(w work) bool { return stays(a.rules(w), w) }

// hiddenFrom lists the linked folders that a session may not read without a question,
// and that its agent hears of at its start: those in its folder. One without a linked
// folder can use the rest of the computer too, so it hears of each that is closed to its
// account, by all names.
func (a *App) hiddenFrom(list []wire.Folder, w work) []string {
	out := a.hidden(list, w.Folder, w.Account, w.Real)
	if !w.Apart {
		return out
	}
	for _, f := range list {
		if f.Path == w.Folder || rights.Reach(&f, w.Account, w.Real) != wire.No {
			continue
		}
		out = with(out, with([]string{f.Path}, ownNames(f.Path)...)...)
	}
	return out
}

// toldClosed is that, with the closed places. For a session without a linked folder
// those are all of them, and not only the ones in its folder.
//
// Two of them hold files of its own: its skills, in the folder of Workmate, and its long
// answers, in that of its account. What its agent hears here it refuses by itself, before
// the app is asked, so of these two it only hears the files right in them, such as a
// sign-in. The app refuses its reading and writing tools all else there that is not its
// own: see ownPlace. A command goes by the rights, as in a linked folder. With a
// linked folder around those two that would not do, because then a search in that folder
// goes by what the agent heard: see untold.
func (a *App) toldClosed(w work) []string { return a.toldClosedBy(a.rules(w), w) }

// toldClosedBy is that with other rules.
func (a *App) toldClosedBy(list []wire.Folder, w work) []string {
	out := a.hiddenFrom(list, w)
	if !w.Apart {
		return append(out, a.closedIn(w.Folder)...)
	}
	own := names(a.opt.Dir)
	if dir := a.claudeDir(w.Account); dir != "" {
		own = append(own, names(dir)...)
	}
	for _, c := range a.closedFrom(w.Folder) {
		if slices.Contains(own, c) {
			c = filepath.Join(c, "*.*")
		}
		out = append(out, c)
	}
	return out
}

// ---- Its folder ----

// apartAt is the folder of one such session. The server says it too, but only this
// one counts.
func apartAt(session string) (string, error) {
	in := apartIn()
	if in == "" {
		return "", errors.New("this computer does not say where your home folder is, so a session without a folder has no place here")
	}
	if !goodID.MatchString(session) || len(session) < 8 {
		return "", errors.New("this is not the name of a session")
	}
	name, _ := ownBranch(session)
	return filepath.Join(in, name), nil
}

// startable says why a session may not work where a message says, if it may not.
func (a *App) startable(c wire.Command) error {
	if c.Apart {
		return a.apartable(c)
	}
	return a.workable(c.Folder)
}

// apartable does that for one without a linked folder: a person chose its account, and
// the folder is exactly the one that Workmate makes for it, and no link.
func (a *App) apartable(c wire.Command) error {
	if !slices.Contains(a.Config().apart(), c.Account) {
		return errApart
	}
	if c.Role != "" || c.Branch != "" || c.Place != wire.Direct {
		return errors.New("a session without a folder works directly on the computer, leads no others and has no branch")
	}
	folder, err := apartAt(c.Session)
	if err != nil {
		return err
	}
	if c.Folder != folder {
		return errors.New("this is not the folder of this session")
	}
	return a.plainOwn(folder)
}

// plainOwn says so if that folder, or the one around it, is a link or something else,
// or is closed. That it is not there yet is fine.
func (a *App) plainOwn(folder string) error {
	for _, at := range []string{filepath.Dir(folder), folder} {
		st, err := os.Lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			break
		} else if err != nil {
			return err
		}
		if real, err := filepath.EvalSymlinks(at); err != nil || real != at || linked(st.Mode()) || !st.IsDir() {
			return errors.New("the folder for sessions without a linked folder is a link or something else: " + at)
		}
	}
	if shuts(a.closed(), folder) {
		return errors.New("the folder of this session is in a place that is closed for agents")
	}
	return nil
}

// ownFolder makes the folder at the first message, for the person alone. Later it has to
// be there: what is gone does not come back as an empty one.
func (a *App) ownFolder(c wire.Command) error {
	if err := a.apartable(c); err != nil { // it can have waited
		return err
	}
	if a.works.get(c.Session).Folder != "" {
		return a.ownThere(c.Folder)
	}
	// That it had a conversation is only what the server says: this computer does not
	// know the session, so it is looked at as a new one.
	if a.ownTaken(c) {
		return errors.New("another session has this folder already: " + c.Folder)
	}
	if c.Agent != "" {
		if err := a.ownThere(c.Folder); err != nil {
			return err
		}
	}
	for _, at := range []string{filepath.Dir(c.Folder), c.Folder} {
		if err := os.Mkdir(at, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	// It can be there from a start that was cut off, and then it is empty.
	if in, err := os.ReadDir(c.Folder); err != nil {
		return err
	} else if len(in) > 0 {
		return errors.New("there is something in the folder for this session already: " + c.Folder)
	}
	if err := os.Chmod(c.Folder, 0o700); err != nil {
		return err
	}
	return a.plainOwn(c.Folder)
}

// ownThere says so if the folder of a session is gone, or is not a plain one any more.
func (a *App) ownThere(folder string) error {
	if notThere(folder) {
		go a.tellMissing(context.Background(), false)
		return errors.New("the folder of this session is not there any more: " + folder)
	}
	return a.plainOwn(folder)
}

// ownTaken reports whether another session has the folder of a new one, or gets it by a
// message that came in before this one and is still on its way.
func (a *App) ownTaken(c wire.Command) bool {
	a.works.mu.Lock()
	defer a.works.mu.Unlock()
	for id, w := range a.works.all {
		if id != c.Session && strings.EqualFold(w.Folder, c.Folder) {
			return true
		}
	}
	for _, h := range a.works.halts {
		if h.session == c.Session {
			break // what comes after it waits for this one
		}
		if strings.EqualFold(h.folder, c.Folder) {
			return true
		}
	}
	return false
}

// leftOwn lists the folders that Workmate made for sessions that are gone, and that still
// have something in them. It looks how it is now, so one that a person clears away is no
// longer in it.
func (a *App) leftOwn() []string {
	in, out := apartIn(), []string{}
	list, err := os.ReadDir(in)
	if in == "" || err != nil {
		return out
	}
	used := []string{}
	a.works.mu.Lock() // once for both: a new session goes from the one to the other
	for _, w := range a.works.all {
		used = append(used, w.Folder)
	}
	for _, h := range a.works.halts {
		used = append(used, h.folder)
	}
	a.works.mu.Unlock()
	for _, f := range a.Config().Folders { // a person made it one of theirs
		used = append(used, f.Path)
	}
	for _, x := range list {
		at := filepath.Join(in, x.Name())
		if !x.IsDir() || len(x.Name()) != 8 || !goodID.MatchString(x.Name()) || slices.ContainsFunc(used, func(u string) bool { return strings.EqualFold(u, at) }) {
			continue
		}
		if has, err := os.ReadDir(at); err == nil && len(has) > 0 {
			out = append(out, at)
		}
	}
	return out
}

// dropOwn takes the folder of a deleted session away if nothing is left in it.
func (a *App) dropOwn(session string, w work) {
	folder, err := apartAt(session)
	if err != nil || w.Folder != folder || a.plainOwn(folder) != nil {
		return
	}
	if mark, err := markIn(folder, false); err == nil {
		name, _ := ownBranch(session)
		mark.Remove(name + sharedExt)
		mark.Close()
		os.Remove(filepath.Join(folder, git.Dir))
	}
	if err := os.Remove(folder); err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("the folder of a deleted session stays, because there is something in it: %v", err)
	}
}

// apartFolders gives the folders of the sessions without a linked one, but for one session.
func (a *App) apartFolders(but string) (out []string) {
	a.works.mu.Lock()
	defer a.works.mu.Unlock()
	for id, w := range a.works.all {
		if w.Apart && id != but {
			out = append(out, w.Folder)
		}
	}
	return out
}

// ofAnother says so if a folder is that of a session without a linked one, or in it.
// Another session does not start there, also not where a folder around it is linked. A
// person can link it by itself. All of that is by every name.
func (a *App) ofAnother(path, linked string) error {
	for _, folder := range a.apartFolders("") {
		if names := with([]string{folder}, ownNames(folder)...); shuts(names, path) && !shuts(names, linked) {
			return errors.New("this folder belongs to a session without a linked folder")
		}
	}
	return nil
}

// ---- Its tools ----

// apartTools are those of Workmate that do not need a linked folder. A new tool is not
// one of them by itself.
var apartTools = []string{"show_setup", "read_outside", "read_note", keeping.Name, computerTool.Name, deskTool.Name, adminTool.Name}

func noTool(tool string) string {
	switch tool {
	case "push":
		return "This session has no repository of its own. Push with git in the folder of the repository, as far as the user allows that."
	case "propose_note":
		return "This session has no linked folder, so a note of it would count everywhere. Tell the user what you would keep."
	}
	return "This session has no linked folder, so this tool does nothing here. Tell the user what you need."
}

var errNoAlways = errors.New("this session has no linked folder in which Workmate could keep that; approve it once or for this session")
