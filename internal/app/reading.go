package app

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// secrets are the places in a home folder where programs keep sign-ins and
// keys. Capitals do not count.
var secrets = []string{
	// The agents, git and its hosts.
	".claude", ".claude.json", ".codex", ".git-credentials", ".config/git/credentials", ".config/gh", "AppData/Roaming/GitHub CLI",
	"AppData/Roaming/Claude", ".config/Claude", "Library/Application Support/Claude",
	// Keys and clouds.
	".ssh", ".gnupg", "AppData/Roaming/gnupg", ".netrc", "_netrc", ".npmrc", ".pypirc", ".aws", ".azure", ".kube", ".docker",
	".config/gcloud", "AppData/Roaming/gcloud", "AppData/Roaming/NuGet", ".terraform.d",
	// Password managers and the key stores of the system.
	".config/op", ".op", ".1password", ".config/1Password", "AppData/Local/1Password", "AppData/Roaming/1Password",
	".config/Bitwarden", "AppData/Roaming/Bitwarden", ".local/share/keyrings", ".password-store", "Library/Keychains",
	"Library/Group Containers", "AppData/Local/Microsoft/Credentials", "AppData/Roaming/Microsoft/Credentials",
	"AppData/Local/Microsoft/Vault", "AppData/Roaming/Microsoft/Protect",
	// Browsers and other apps that stay signed in, and the disks of WSL.
	".config/google-chrome", ".config/chromium", ".config/microsoft-edge", ".config/BraveSoftware", ".mozilla",
	"AppData/Local/Google/Chrome", "AppData/Local/Microsoft/Edge", "AppData/Local/BraveSoftware", "AppData/Roaming/Mozilla",
	"Library/Application Support/Google/Chrome", "Library/Application Support/Firefox", "Library/Safari", "Library/Cookies",
	"AppData/Local/Packages", "AppData/Local/wsl", "AppData/Local/Docker",
}

// closed lists the files and folders that stay shut for every agent, also
// inside a linked folder: sign-ins, keys, what Workmate itself keeps, and folders
// that were deleted. It names only what is there. On Windows that is by the name
// it really has, and by the one it is looked for: see names.
func (a *App) closed() []string {
	list := []string{a.opt.Dir}
	if a.opt.Admin != nil {
		if dir := a.opt.Admin.Folder(); dir != "" {
			list = append(list, dir)
		}
	}
	for _, x := range a.Config().Accounts {
		if x.Dir != "" {
			list = append(list, x.Dir)
		}
	}
	for _, x := range a.Config().Deleted {
		list = append(list, x.Dir)
	}
	if home, err := os.UserHomeDir(); err == nil {
		for _, s := range secrets {
			list = append(list, filepath.Join(home, filepath.FromSlash(s)))
		}
	}
	out := []string{}
	for _, p := range list {
		// Most are not there. To see that takes one look, and to follow the path
		// more. This is asked for each command of an agent, and nothing is kept in
		// between: a place can be moved meanwhile.
		if _, err := os.Lstat(p); err != nil {
			continue
		}
		for _, name := range names(p) {
			if !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return out
}

// under reports whether path is dir or something in it, for what stays closed. It
// does not mind capitals, and takes each name, also one that within does not
// trust, such as one that is special on Windows.
func under(dir, path string) bool {
	rel, err := filepath.Rel(strings.ToLower(dir), strings.ToLower(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// shut reports whether a real path is in one of the places of a list.
func shut(list []string, path string) bool {
	return slices.ContainsFunc(list, func(c string) bool { return under(c, path) })
}

// shuts is shut for a path by each name it has.
func shuts(list []string, path string) bool {
	return slices.ContainsFunc(allNames(path), func(name string) bool { return shut(list, name) })
}

// closedFrom is closed, with the names that those places have from a folder. If
// that is itself behind a link, they are others. So what is in the folder can be
// compared as it is, without a look at the disk for each file.
func (a *App) closedFrom(folder string) []string {
	list := a.closed()
	all := slices.Clone(list)
	for _, at := range allNames(folder) {
		if at == folder {
			continue
		}
		for _, c := range all {
			if rel, err := filepath.Rel(at, c); err == nil && filepath.IsLocal(rel) {
				if name := filepath.Join(folder, rel); !slices.Contains(list, name) {
					list = append(list, name)
				}
			}
		}
	}
	return list
}

// wide reports whether a folder holds places that stay closed. That is so for
// a whole disk and for a home folder.
func (a *App) wide(folder string) bool {
	a.widths.Add(1)
	gone := []string{} // no sign-ins, only old work
	for _, x := range a.Config().Deleted {
		gone = append(gone, names(x.Dir)...)
	}
	return slices.ContainsFunc(a.closedIn(folder), func(c string) bool { return !shuts(gone, c) })
}

// closedIn lists what is closed in a folder, by the names it has there.
func (a *App) closedIn(folder string) []string {
	return slices.DeleteFunc(a.closedFrom(folder), func(c string) bool { return !under(folder, c) })
}

// untold reports whether a folder holds closed places that the agent did not hear
// of. At its start it is told those in its own folder, and leaves them out of a
// search. Elsewhere, or behind a link, a search would not. Nor does a search among the
// copies go on if one of another session holds such a place.
func (a *App) untold(w work, real string) bool {
	if a.copiesHold(w, real) {
		return true
	}
	in := a.closedIn(real)
	if len(in) == 0 {
		return false
	}
	told := a.closedIn(w.Folder)
	return slices.ContainsFunc(in, func(c string) bool { return !slices.Contains(told, c) })
}

// copiesHold reports whether a folder is in the copy of another session, or among the copies,
// and holds a place of one that is there and is closed in what was copied. A folder does not
// hold itself.
func (a *App) copiesHold(w work, real string) bool {
	names := with([]string{real}, allNames(real)...)
	list, shutIn := a.rules(w), map[string][]string{}
	rules, own := rulerOf(list), a.own(w.Account)
	for _, x := range a.othersAt(w, names, true) {
		places, known := shutIn[x.Clone]
		if !known {
			places = a.closedIn(x.Clone)
			for i := range list {
				if f := &list[i]; a.hidesTwin(w, list, twin{clone: x.Clone}, f) {
					places = append(places, in(x.Clone, *f)...)
				}
			}
			if slices.ContainsFunc(rules.others(w, x.Clone), func(f *wire.Folder) bool { return hides(list, w.Folder, own, f, w.Account, w.Real) }) {
				places = append(places, x.Clone)
			}
			shutIn[x.Clone] = places
		}
		if len(places) == 0 {
			continue
		}
		for _, dir := range with([]string{x.Dir}, ownNames(x.Dir)...) {
			for _, p := range places {
				rel, err := filepath.Rel(x.Clone, p)
				if err != nil {
					continue
				}
				at := filepath.Join(dir, rel)
				if !slices.ContainsFunc(names, func(name string) bool { return under(name, at) }) ||
					slices.ContainsFunc(names, func(name string) bool { return under(at, name) }) { // for that place itself the rules say it
					continue
				}
				if _, err := os.Lstat(at); !errors.Is(err, os.ErrNotExist) {
					return true
				}
			}
		}
	}
	return false
}

// toldPlaces gives all that the agent of a session hears is closed, so that it leaves that out
// of a search: in the linked folder and in its own copy at a place, and apart from those the
// patterns for each copy beside that.
func (a *App) toldPlaces(w work, at string) (places, copies []string) {
	closed := a.toldClosed(w)
	if w.Apart {
		return closed, nil
	}
	places = eachOnce(closed)
	for _, h := range closed { // its own copy holds them too, if they are part of the same repository
		if rel, err := filepath.Rel(w.Folder, h); err == nil && at != w.Folder {
			places = eachOnce(places, filepath.Join(at, rel))
		}
	}
	places = eachOnce(places, a.hiddenCopies(w)...)
	// Other copies come and go while it works, so for those it hears a pattern, at each
	// folder that has a place for copies.
	has := map[string]bool{}
	hear := func(dir, rel string) {
		is, known := has[dir]
		if !known {
			_, err := os.Stat(filepath.Join(dir, git.Dir))
			is = err == nil
			has[dir] = is
		}
		if is {
			copies = eachOnce(copies, filepath.Join(dir, git.Dir, "*", rel))
		}
	}
	for _, h := range closed {
		parts := partsIn(w.Folder, h)
		for i := range parts {
			hear(filepath.Join(w.Folder, filepath.Join(parts[:i]...)), filepath.Join(parts[i:]...))
		}
	}
	list := a.rules(w)
	if f := reposFor(list, w); f != nil && f.Path != w.Folder {
		for _, h := range a.hidden(list, f.Path, w.Account, w.Real) {
			if parts := partsIn(f.Path, h); len(parts) > 0 {
				hear(w.Folder, filepath.Join(parts...))
			}
		}
	}
	return places, copies
}

// eachOnce adds to a list what is not in it yet.
func eachOnce(list []string, more ...string) (out []string) {
	for _, x := range slices.Concat(list, more) {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// partsIn gives the names on the way from a folder to a place in it. There are none if it is
// not in there, or in a place for copies.
func partsIn(folder, place string) []string {
	rel, err := filepath.Rel(folder, place)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return nil
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if slices.ContainsFunc(parts, isPlace) {
		return nil
	}
	return parts
}

// twin is a place in what a session has a copy of: the same one as a place in the copy.
type twin struct {
	clone string         // what that is a copy of
	at    string         // the place there
	rules []*wire.Folder // the linked folders that have a say about that place
}

// twins gives the places that a real path in the copy of a session also stands for. Rules
// name the folder that was copied, so who may read and work at a place counts in the copy as
// it does there. Where a link leads there is one of them too. In the session's own copy the
// rules of the folder that was copied itself are not among these: by those it has its copy.
func (a *App) twins(w work, rules ruler, real string) (out []twin) {
	from := w.Copies
	if len(from) == 0 && !w.shared() {
		from = []repoCopy{{Clone: w.Folder, Dir: w.Dir}}
	}
	if w.Place == wire.Sandbox {
		from = nil // it is not on this computer
	}
	names, own := with([]string{real}, allNames(real)...), len(from)
	for i, x := range append(slices.Clone(from), a.othersAt(w, names, false)...) {
		places := []string{}
		add := func(p string) {
			if !slices.Contains(places, p) {
				places = append(places, p)
			}
		}
		for _, dir := range with([]string{x.Dir}, ownNames(x.Dir)...) {
			for _, name := range names {
				rel, err := filepath.Rel(dir, name)
				if err != nil || !filepath.IsLocal(rel) {
					continue
				}
				at := filepath.Join(x.Clone, rel)
				add(at)
				if to, err := a.realOf(w, at); err == nil || err == errUnopened {
					add(to)
				}
			}
		}
		if len(places) == 0 {
			continue
		}
		all := []*wire.Folder{rights.Around(rules.list, w.Folder)}
		if i < own {
			all = rules.around(x.Clone)
		}
		for _, at := range places {
			out = append(out, twin{x.Clone, at, slices.DeleteFunc(rules.around(at), func(f *wire.Folder) bool { return slices.Contains(all, f) })})
		}
	}
	return out
}

// othersAt gives the copies of other sessions that a path, by one of its names, can be in. With
// below also those that are in it, if it is a folder for copies.
func (a *App) othersAt(w work, names []string, below bool) (out []repoCopy) {
	parts := []string{}
	for _, name := range names {
		parts = append(parts, strings.Split(strings.ToLower(filepath.ToSlash(name)), "/")...)
	}
	if !slices.ContainsFunc(parts, isPlace) {
		return nil
	}
	a.works.mu.Lock()
	defer a.works.mu.Unlock()
	for _, x := range a.works.all {
		if x.Place == wire.Sandbox || x.Dir == w.Dir {
			continue
		}
		list := x.Copies
		if len(list) == 0 && !x.shared() {
			list = []repoCopy{{Clone: x.Folder, Dir: x.Dir}}
		}
		for _, c := range list {
			if slices.Contains(parts, strings.ToLower(filepath.Base(c.Dir))) || below && slices.ContainsFunc(names, func(name string) bool { return under(name, c.Dir) }) { // the disk is only asked about those
				out = append(out, c)
			}
		}
	}
	return out
}

// hidesTwin is hides for a linked folder that has a say about a place in a copy, or is in it.
func (a *App) hidesTwin(w work, list []wire.Folder, t twin, f *wire.Folder) bool {
	own := a.own(w.Account)
	return hides(list, w.Folder, own, f, w.Account, w.Real) && hides(list, t.clone, own, f, w.Account, w.Real) // a clone can be outside the folder
}

// inTwins says what counts for changing something in the copy of a session, or for a command
// that names it, because of who may work in the folders that were copied: no, or ask, with
// those folders. It asks only where somebody set that, and not by the setting of the computer.
// What else the rules there say is about that folder, and not about a copy.
func (a *App) inTwins(w work, rules ruler, real string) (to string, folders []*wire.Folder) {
	to = wire.Yes
	for _, t := range a.twins(w, rules, real) {
		for _, f := range t.rules {
			if rights.Reach(f, w.Account, w.Real) == wire.No {
				return wire.No, []*wire.Folder{f}
			} else if a.hidesTwin(w, rules.list, t, f) && rights.SetToAsk(rules.list, f, w.Account, w.Real) && !a.letInto(w, f) && !slices.Contains(folders, f) {
				to, folders = wire.Asks, append(folders, f)
			}
		}
	}
	return to, folders
}

// shutIn reports whether a real path is closed for every agent, also by its place in what
// the session has a copy of.
func (a *App) shutIn(w work, real string) bool {
	closed := a.closed()
	return shuts(closed, real) || slices.ContainsFunc(a.twins(w, rulerOf(a.rules(w)), real), func(t twin) bool { return shuts(closed, t.at) })
}

// neverReads is never for reading, also by the place in what the session has a copy of.
func (a *App) neverReads(w work, real string) bool {
	rules := rulerOf(a.rules(w))
	return rules.never(real, w.Account, w.Real) || slices.ContainsFunc(a.twins(w, rules, real), func(t twin) bool { return t.never(w) })
}

func (t twin) never(w work) bool {
	return slices.ContainsFunc(t.rules, func(f *wire.Folder) bool { return rights.Reach(f, w.Account, w.Real) == wire.No })
}

// mayRead says whether a session may read a real path without a question: in
// the folder where it started and what is below that, and where a person let it.
func (a *App) mayRead(w work, real string) bool {
	list := a.rules(w)
	rules := rulerOf(list)
	closed, twins := a.closed(), a.twins(w, rules, real)
	if shuts(closed, real) || rules.never(real, w.Account, w.Real) ||
		slices.ContainsFunc(twins, func(t twin) bool { return shuts(closed, t.at) || t.never(w) }) {
		return false
	}
	let := func(at string) bool {
		return slices.ContainsFunc(w.Reads, func(p string) bool { return within(p, at) })
	}
	if let(real) {
		return true
	}
	folder, err := filepath.EvalSymlinks(w.Folder)
	if err != nil || w.Place == wire.Sandbox || !within(folder, real) {
		return false
	}
	own := a.own(w.Account)
	hidden := func(f *wire.Folder) bool { return hides(list, w.Folder, own, f, w.Account, w.Real) }
	return !slices.ContainsFunc(rules.others(w, real), hidden) && !slices.ContainsFunc(twins, func(t twin) bool {
		return !let(t.at) && slices.ContainsFunc(t.rules, func(f *wire.Folder) bool { return a.hidesTwin(w, list, t, f) })
	})
}

// readsHome reports whether a session in the sandbox may read a real path of the
// linked folder where it was started without a question: its account has it all
// there. That is not leaving the sandbox. What is closed was refused before, and
// a folder in it keeps its own rules.
func (a *App) readsHome(w work, real string) bool {
	folder, err := filepath.EvalSymlinks(w.Folder)
	if err != nil || w.Place != wire.Sandbox || !within(folder, real) || !a.hasAll(w) {
		return false
	}
	all := rulerOf(a.rules(w))
	rules := all.around(real)
	for _, t := range a.twins(w, all, real) {
		rules = append(rules, t.rules...)
	}
	return len(rules) > 0 && !slices.ContainsFunc(rules, func(f *wire.Folder) bool { return rights.Level(f, w.Account, w.Real) != wire.Yes })
}

const maxRead = 256 << 10

// readOutside gives a session a file, or the names in a folder, that it cannot
// reach itself. A person decides that once for each place in each session.
func (a *App) readOutside(session string, w work, input json.RawMessage) (string, bool) {
	var q struct{ Path, Reason string }
	if json.Unmarshal(input, &q) != nil || !filepath.IsAbs(q.Path) || runtime.GOOS == "windows" && strings.HasPrefix(filepath.ToSlash(q.Path), "//") {
		return "give the full path of a file or folder on the user's computer", false
	}
	// Before the answer the agent hears nothing about what is there.
	real, err := a.realOf(w, q.Path)
	held := err == errUnopened
	if err != nil && !held {
		real = filepath.Clean(q.Path)
	}
	if a.shutIn(w, real) {
		return "this holds sign-ins or keys, and stays closed", false
	}
	if a.neverReads(w, real) {
		return "the user decided that this model may never read here", false
	}
	folder, err := filepath.EvalSymlinks(w.Folder)
	out := w.Place != wire.Direct && (err != nil || !within(folder, real)) // its linked folder is not outside
	if out && a.boxedIn(w) {
		return errBoxed.Error(), false
	}
	still := func() bool {
		now, err := a.opened(w, q.Path)
		if held && err == nil && sameName(now, real) {
			real = now // as it is written there
		}
		return err == nil && now == real && !a.shutIn(w, now)
	}
	const changed = "this is not there, or it is not what the user was asked about"
	// Where commands go on nothing is kept either, so that it ends with that.
	free := a.mayRead(w, real) || a.freeRead(w, real, false) || a.readsHome(w, real)
	if !free && out && a.goesOut(w) {
		if err := a.leave(session, "read: "+real, q.Reason, false); err != nil {
			return err.Error(), false
		}
		w = a.works.get(session)
		if held && a.freeRead(w.outside(), real, false) {
			if now, err := a.realOf(w.outside(), q.Path); err == nil {
				real = now
			}
		}
		switch free = a.freeRead(w.outside(), real, false); {
		case (free || !held) && !still():
			return changed, false
		case a.neverReads(w, real):
			return "the user decided that this model may never read here", false
		case free:
			if err := a.wentOn(session, "read", "read: "+real, ""); err != nil {
				return err.Error(), false
			}
		}
	}
	for again := held; !free; again = false {
		detail := "read: " + real + "\nsession: " + a.accountName(w.Account) + " in " + w.Folder +
			"\n\nThis is outside what the session may read. After a yes it may read this, and all that is below it, until the session is deleted. Sign-ins and keys stay closed. The model, and who runs it, sees what it reads."
		detail += because(q.Reason)
		if _, no := a.asksOr(session, w.use, wire.Event{Tool: "Read outside the folder", Text: real, Detail: detail, Why: a.whyReads(w, real), At: time.Now().UnixMilli()},
			"The user did not allow this. Do not ask it again unless they say so."); no != "" {
			return no, false
		}
		if !still() {
			now, err := a.opened(w, q.Path)
			if !again || err != nil || a.shutIn(w, now) || a.neverReads(w, now) {
				return changed, false
			}
			real = now // it leads to another place than the one of the question
			continue
		}
		free = true
		a.works.change(session, func(w *work) { w.Reads = append(slices.Clone(w.Reads), real) })
	}
	text, err := peek(real)
	if err != nil {
		return err.Error(), false
	}
	return text, true
}

// whyReads says why a session asks before it reads something.
func (a *App) whyReads(w work, real string) string {
	if f := a.ruled(w, real); f != nil {
		return a.whyInto(w, f)
	}
	return a.whyWaits(w, true)
}

func peek(path string) (string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if st.IsDir() {
		list, err := os.ReadDir(path)
		if err != nil {
			return "", err
		}
		var b strings.Builder
		for _, e := range list {
			b.WriteString(e.Name())
			if e.IsDir() {
				b.WriteByte('/')
			}
			b.WriteByte('\n')
			if b.Len() > maxRead {
				b.WriteString("… and more\n")
				break
			}
		}
		return b.String(), nil
	}
	if !st.Mode().IsRegular() {
		return "", errors.New("this is not a file or a folder")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxRead+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxRead {
		return "", errors.New("this file is larger than 256 KB")
	}
	if !utf8.Valid(b) {
		return "", errors.New("this file is not text")
	}
	return string(b), nil
}

// line makes one short line of what an agent wrote.
func line(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return s
}

// hidden lists the linked folders inside another one that a session may not
// read without a question, because its model may not simply work there. An own
// model reads them unless somebody set that: what it reads stays with the user.
func (a *App) hidden(list []wire.Folder, folder, account, model string) []string {
	own := a.own(account)
	out := []string{}
	for _, f := range list {
		if f.Path != folder && hides(list, folder, own, &f, account, model) {
			out = append(out, in(folder, f)...)
		}
	}
	return out
}

// hides is hidden for one linked folder. What an own model reads is only what a
// person linked there, and not what leads there from another place.
func hides(list []wire.Folder, folder string, own bool, f *wire.Folder, account, model string) bool {
	return rights.Level(f, account, model) != wire.Yes && !(own && within(folder, f.Path) && rights.JustAsks(list, f, account, model))
}

// own reports whether an account is an own model.
func (a *App) own(account string) bool {
	return slices.ContainsFunc(a.Config().Accounts, func(x agent.Account) bool { return x.ID == account && x.Kind == wire.Own })
}

// careful is what an account may do at first in a folder that holds more than
// one project: nothing changes there without a question.
func careful(list []wire.Folder, folder, account string) {
	if f := rights.Find(list, folder); f != nil {
		f.Who[account] = wire.Rule{Use: f.Who[account].Use, Write: wire.Asks, Run: wire.Asks, Net: wire.Asks, Push: wire.Asks}
	}
}
