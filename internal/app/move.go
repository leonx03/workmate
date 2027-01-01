package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/inorder"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// Before a folder gets another name or place, a person sees what goes along, what another
// computer loses by it and what is in the way. This only looks. Whoever really does it has to
// look once more, because all of it can change in between.

// moveTime is how long that may take, because a person waits for it. A test makes it shorter.
var moveTime = 9500 * time.Millisecond

const (
	openTry  = time.Second // a virus scanner can hold a file for a moment
	longPath = 259         // of a file; some programs on Windows cannot open a longer one
)

// ToMove is what a person sees then.
type ToMove struct {
	Path   string           `json:"path"`
	To     string           `json:"to,omitempty"` // empty if it cannot be there
	Along  GoesAlong        `json:"along"`
	Others []wire.HasToo    `json:"others,omitempty"` // each loses what is in wire.Along
	Joins  wire.Along       `json:"joins,omitzero"`   // what the server has under the new name already: it counts here too then
	Joined []wire.HasToo    `json:"joined,omitempty"` // who has that name
	Tools  []wire.ToolThere `json:"tools,omitempty"`  // that have a choice for the new name already: each waits in the folder for Use here
	Stays  []wire.Stays     `json:"stays,omitempty"`  // of one that is put back: what does not go along, because it was under the present name before
	Closes []string         `json:"closes,omitempty"` // folders that are open for one repository, which does not go along
	Long   int              `json:"long,omitempty"`   // files whose path gets longer than longPath; not in the way
	Again  int              `json:"again,omitempty"`  // links in folders that git ignores, that have to be made again after it, by installing the packages; not in the way
	Where  string           `json:"where,omitempty"`  // the folder of the first of those
	InWay  []Hurdle         `json:"inWay,omitempty"`
	Unseen []string         `json:"unseen,omitempty"` // where it could not look, or not everywhere: see the Seen words

	// Of one that gets another folder around it: whether it keeps the rules that count now, what is
	// something else then, and a sum of the rules that this was worked out from.
	Keep  bool          `json:"keep,omitempty"`
	Table *rights.Table `json:"table,omitempty"`
	Rules string        `json:"rules,omitempty"`

	before []wire.HasToo // of one that is put back: who had the old name when the folder lost it
}

// holds takes in what the server says once it holds the folder. It does not ask the others again then,
// so of a folder that one of them found just before, that stays.
func (x *ToMove) holds(held wire.Moving) {
	sure := func(now, before []wire.HasToo) []wire.HasToo {
		for i, o := range now {
			now[i].Sure = o.Sure || slices.ContainsFunc(before, func(b wire.HasToo) bool { return b.Computer == o.Computer && b.Path == o.Path && b.Sure })
		}
		return now
	}
	x.Along.Along, x.Others, x.before = held.Along, sure(held.Others, x.Others), held.Before
	if len(held.JoinedBy) > 0 { // an older server does not say these of a hold
		x.Joined = sure(held.JoinedBy, x.Joined)
	}
	if held.Joins != (wire.Along{}) {
		x.Joins = held.Joins
	}
	if len(held.Stays) > 0 {
		x.Stays = held.Stays
	}
	x.Tools = held.Tools
}

// losesMore reports whether somebody loses something, or gets something that counts, that an earlier
// look did not say. Less than that is no reason to ask a person again.
func (x ToMove) losesMore(saw ToMove) bool {
	who := func(now, before []wire.HasToo) bool {
		return slices.ContainsFunc(now, func(o wire.HasToo) bool {
			return !slices.ContainsFunc(before, func(b wire.HasToo) bool { return b.Computer == o.Computer && b.Path == o.Path && (b.Sure || !o.Sure) })
		})
	}
	what := func(now, before wire.Along) bool {
		return now.Instructions > before.Instructions || now.Skills > before.Skills || now.Memory > before.Memory || now.Files > before.Files || now.Starts > before.Starts
	}
	return x.moreThan(saw) || who(x.Others, saw.Others) || len(x.Others) > 0 && what(x.Along.Along, saw.Along.Along) ||
		who(x.Joined, saw.Joined) || what(x.Joins, saw.Joins) ||
		slices.ContainsFunc(x.Stays, func(s wire.Stays) bool { return !slices.Contains(saw.Stays, s) }) ||
		slices.ContainsFunc(x.Tools, func(t wire.ToolThere) bool {
			return !slices.ContainsFunc(saw.Tools, func(s wire.ToolThere) bool { return s.ID == t.ID })
		}) ||
		slices.ContainsFunc(x.Closes, func(path string) bool { return !slices.Contains(saw.Closes, path) })
}

// GoesAlong is how much of what Workmate keeps goes along.
type GoesAlong struct {
	Folders  int `json:"folders,omitempty"`  // with rules of their own
	Sessions int `json:"sessions,omitempty"` // also those that are archived
	Copies   int `json:"copies,omitempty"`   // of repositories, that those have
	Deleted  int `json:"deleted,omitempty"`  // folders that can be put back
	wire.Along
}

// Hurdle is one thing in the way. A session is only named by its ID, as wire.InWay does: the page
// knows the names of those that it may show.
type Hurdle struct {
	wire.InWay
	Path string `json:"path,omitempty"` // of what it is about, on this computer
	Text string `json:"text"`           // what it is, and what to do
}

// What can be in the way besides what the server knows, in the order of the page.
const (
	wayWindow  = "window"     // of who asks it on a phone: only a person in the window of this computer can do it
	wayPlace   = "place"      // a session may not work there either, such as in a folder that is closed for each agent
	wayRoot    = "work"       // it is the work folder, or holds that
	wayOwn     = "own"        // it holds something of Workmate itself or of an account
	wayWide    = "wide"       // it holds sign-ins, or the new place would
	wayRepo    = "repository" // it is a part of one
	wayFetched = "fetched"    // it is there for the folder around it
	wayLink    = "link"       // it does not lead by itself to where it is, or something about it would lead elsewhere after that
	wayNew     = "new"        // the new name or place cannot be
	wayKept    = "kept"       // Workmate still has something under the new name, also if nothing is on the disk there
	wayServer  = "server"     // that is away, older, or says no
	wayBehind  = "background" // a session is not at work, and something that it started still runs
	wayAround  = "around"     // a session is at work around it, and was told by the old path what is closed
	wayCleans  = "cleaning"   // a session in it was deleted just now
	waySending = "sending"    // something of it is on its way to or from GitHub
	wayOffer   = "offer"      // a command of an update that waits names it
	wayOpen    = "open"       // another program has a file open in it
)

var wayOrder = []string{wayWindow, wayPlace, wayRoot, wayOwn, wayWide, wayRepo, wayFetched, wayLink, wayNew, wayKept, wire.WayName, wayServer, wire.WayUpdate, wire.WaySession, wayBehind, wayAround, wayCleans,
	wire.WayFar, wire.WayArrival, waySending, wayOffer, wayOpen, wire.WayNote, wire.WayStart, wire.WayTool}

// Where it looks.
const (
	seenPlace    = "place"
	seenSessions = "sessions"
	seenFiles    = "files"  // how long their paths get, and where links in it lead
	seenOpen     = "open"   // whether another program has one open
	seenServer   = "server" // also what other computers lose
	seenOffer    = "update"
)

// LookAtMove looks at what it means to give a folder another name, or a place in another folder:
// without in it stays in the one that it is in, and without name it keeps its name. With keep the
// rules that count for it now do so there too, and else it follows that other folder.
func (a *App) LookAtMove(ctx context.Context, path, in, name string, keep bool) ToMove {
	out, _ := a.looksAtMove(ctx, moveTime, inOther(path, in, name, keep))
	return out
}

// looksAtMove is that with another time, and gives what is in the folder too.
func (a *App) looksAtMove(ctx context.Context, most time.Duration, g goal) (ToMove, inFolder) {
	path, back := g.path, g.back
	ctx, cancel := context.WithTimeout(ctx, most)
	defer cancel()
	// Each part ends a bit earlier, so that what it did find still counts.
	soon, end := context.WithTimeout(ctx, most*19/20)
	defer end()
	out, holds := ToMove{Path: path}, inFolder{}
	type part struct {
		name string
		adds func()
	}
	done, open := make(chan part, 8), []string{}
	look := func(name string, f func() (adds func())) {
		open = append(open, name)
		go func() { done <- part{name, f()} }()
	}
	// A disk that does not answer holds a part up for as long as it likes, so nobody waits for
	// that. What such a part finds later is not looked at any more.
	wait := func() {
		for len(open) > 0 {
			select {
			case x := <-done:
				x.adds()
				open = slices.DeleteFunc(open, func(name string) bool { return name == x.name })
			case <-ctx.Done():
				return
			}
		}
	}
	add := func(list []Hurdle) func() { return func() { out.InWay = append(out.InWay, list...) } }

	var then []wire.Folder // the rules after it, if the folder around it is another one
	look(seenPlace, func() func() {
		if around := cmp.Or(g.in, filepath.Dir(path)); back != "" {
			if _, err := os.Lstat(around); errors.Is(err, fs.ErrNotExist) {
				return add([]Hurdle{{InWay: wire.InWay{What: wayPlace}, Path: around, Text: "The folder that it is in was not found on this computer: " + around + ". If its disk is not connected, connect it and try again."}})
			}
		}
		if err := a.workable(path); err != nil {
			return add([]Hurdle{hurdle(wayPlace, err.Error())})
		}
		to, err := a.newPlaceOf(g)
		list := a.staysPut(path)
		if err == errTaken && back != "" {
			at := filepath.Join(cmp.Or(g.in, filepath.Dir(path)), g.name)
			list = append(list, Hurdle{InWay: wire.InWay{What: wayNew}, Path: at, Text: "There is something else at its old place now: " + at + ". Give that another name first."})
		} else if err != nil {
			list = append(list, hurdle(wayNew, err.Error()))
		} else if kept := a.keptAt(path, to); len(kept) > 0 {
			to, list = "", append(list, kept...)
		}
		x, table, sum := shift{From: path, To: to, Keep: g.keep, Back: back}, rights.Table{}, ""
		var now []wire.Folder
		crosses := to != "" && x.crosses()
		if crosses {
			if err = x.undoes(a.Config().Went); err == nil {
				now, table, sum, err = a.tableOf(x)
			}
			if list = append(list, a.restsIn(path)...); err != nil {
				to, list = "", append(list, hurdle(wayNew, err.Error()))
			}
		}
		return func() {
			if out.To = to; crosses && to != "" {
				then, out.Keep, out.Table, out.Rules = now, g.keep, &table, sum
			}
			add(list)()
		}
	})
	if wait(); len(open) > 0 { // that disk is silent, and all the rest goes by what it says
		open = append(open, seenSessions, seenFiles, seenOpen, seenServer, seenOffer)
	} else if !slices.ContainsFunc(out.InWay, func(x Hurdle) bool { return x.What == wayPlace }) {
		to := out.To
		look(seenSessions, func() func() {
			along, closes, list := a.tiedTo(path, to, then)
			return func() {
				along.Along = out.Along.Along
				out.Along, out.Closes = along, closes
				add(list)()
			}
		})
		look(seenOffer, func() func() {
			list, err := a.offerNames(path, to)
			return func() {
				if add(list)(); err != nil {
					out.Unseen = append(out.Unseen, seenOffer)
				}
			}
		})
		// One after the other: to count files opens folders, and that looks like another program.
		own, free := slices.ContainsFunc(out.InWay, func(x Hurdle) bool { return x.What == wayOwn }), make(chan struct{})
		look(seenOpen, func() func() {
			defer close(free)
			held, sure := false, false
			if !own { // else this app has files open in it
				held, sure = a.heldOpen(soon, path)
			}
			return func() {
				if held {
					out.InWay = append(out.InWay, hurdle(wayOpen, openText))
				} else if !sure {
					out.Unseen = append(out.Unseen, seenOpen)
				}
			}
		})
		if to != "" {
			look(seenFiles, func() func() {
				<-free
				x := filesIn(soon, path, to)
				repos, odd := a.gitsIn(x.repos, path)
				x.repos, x.links = repos, append(x.links, odd...)
				return func() {
					add(x.links)()
					if holds, out.Long, out.Again, out.Where = x, x.long, x.again, x.where; !x.all {
						out.Unseen = append(out.Unseen, seenFiles)
					}
				}
			})
			look(seenServer, func() func() {
				x, list, seen := a.serverLooks(soon, path, to, back)
				return func() {
					out.Along.Along, out.Others, out.Joins, out.Joined, out.Stays, out.before, out.Tools = x.Along, x.Others, x.Joins, x.JoinedBy, x.Stays, x.Before, x.Tools
					if add(list)(); !seen {
						out.Unseen = append(out.Unseen, seenServer)
					}
				}
			})
		}
		wait()
	}
	out.Unseen = append(out.Unseen, open...)
	slices.Sort(out.Unseen)
	inorder.SortStable(out.InWay, func(x, y Hurdle) int {
		return cmp.Or(cmp.Compare(slices.Index(wayOrder, x.What), slices.Index(wayOrder, y.What)), strings.Compare(x.ID, y.ID))
	})
	// The server and the app can both know of one.
	out.InWay = slices.CompactFunc(out.InWay, func(x, y Hurdle) bool {
		return x.InWay == y.InWay && x.Path == y.Path && (x.ID != "" || x.Text == y.Text)
	})
	return out, holds
}

func hurdle(what, text string) Hurdle { return Hurdle{InWay: wire.InWay{What: what}, Text: text} }

// concerns is a hurdle for a session, or something else with an ID.
func concerns(what, id, text string) Hurdle {
	return Hurdle{InWay: wire.InWay{What: what, ID: id}, Text: text}
}

// ---- The folder itself ----

// staysPut says why a folder cannot go anywhere.
func (a *App) staysPut(path string) (out []Hurdle) {
	cfg := a.Config()
	add := func(what, at, text string) {
		out = append(out, Hurdle{InWay: wire.InWay{What: what}, Path: at, Text: text})
	}
	for _, f := range cfg.Folders {
		if f.Root && f.Path == path {
			add(wayRoot, f.Path, "This is your work folder. Choose another one in Settings first.")
		} else if f.Root && leadsIn(path, f.Path) {
			add(wayRoot, f.Path, "It holds your work folder: "+f.Path+". Choose another one in Settings first.")
		} else if !within(path, f.Path) && leadsIn(path, f.Path) {
			add(wayLink, f.Path, "This linked folder leads to it by a link. After this that would lead nowhere, and its rules would not count here any more. Unlink it first.")
		}
	}

	holds := func(place string) bool { return leadsIn(path, place) }
	if holds(a.opt.Dir) {
		add(wayOwn, a.opt.Dir, "It holds the settings of Workmate, so it stays where it is.")
	}
	if self, err := os.Executable(); err == nil && holds(self) {
		add(wayOwn, self, "It holds the program of Workmate, so it stays where it is.")
	}
	for _, x := range cfg.Accounts {
		if holds(x.Dir) {
			add(wayOwn, x.Dir, "It holds the sign-in of the account "+x.Name+", so it stays where it is.")
		}
		if holds(x.Start) || x.Start != "" && mentions(x.Args, filepath.Dir(x.Start), path, path+"-") {
			add(wayOwn, x.Start, "The server of the account "+x.Name+" starts from it. Choose another start for that server in Settings first.")
		}
	}
	if slices.ContainsFunc(a.apartFolders(""), holds) {
		add(wayOwn, "", "It holds the folder of a session without a linked folder, so it stays where it is.")
	}
	home, _ := os.UserHomeDir()
	if len(out) == 0 && (filepath.Dir(path) == path || home != "" && (under(path, home) || holds(home)) || a.wide(path)) {
		add(wayWide, "", "This folder holds sign-ins or more than work, so Workmate leaves it where it is.")
	}

	if err := straight(path); err != nil {
		add(wayLink, "", err.Error())
	}
	if list, err := mounts(); err != nil {
		add(wayLink, "", "Workmate cannot see which disks have their place in this folder, so it leaves it where it is.")
	} else {
		for _, at := range list {
			if at != path && within(path, at) {
				add(wayLink, at, "Another disk or folder has its place here, in this folder. Take that away first.")
			}
		}
		here, err := diskOf(path)
		around, err2 := diskOf(filepath.Dir(path))
		if err := cmp.Or(err, err2); err != nil {
			add(wayLink, "", "Workmate cannot see on which disk this folder is, so it leaves it where it is: "+err.Error())
		} else if here != around || slices.Contains(list, path) && filepath.Dir(path) != path {
			add(wayLink, "", "Another disk or folder has its place here, so this folder cannot get another name.")
		}
	}
	top := a.anyRepoAround(filepath.Dir(path))
	for top != "" && emptyGit(top) {
		if up := filepath.Dir(top); up != top {
			top = a.anyRepoAround(up)
		} else {
			top = ""
		}
	}
	if top != "" {
		add(wayRepo, top, "This is part of a repository. Let a session do it, so that it is in a commit.")
	}
	if folder, repo := a.placeFor(path); repo != "" {
		add(wayFetched, folder, "It has the name of its repository, and "+folder+" gives it to its sessions. Unlink it there first.")
	}
	if _, err := a.names(); err != nil { // else that shows once the folder has its new name
		add(wayPlace, a.namesFile(), err.Error()+". Nothing changed. Put an earlier copy of that file in its place, or move it somewhere else, and try again.")
	}
	return out
}

// emptyGit reports whether the .git in a folder has nothing in it. That is no repository to git
// either; the sandbox of Codex can leave one. What cannot be read can be one.
func emptyGit(dir string) bool {
	at := filepath.Join(dir, ".git")
	st, err := os.Lstat(at)
	if err != nil {
		return false
	} else if st.Mode().IsRegular() {
		return st.Size() == 0
	} else if !st.IsDir() {
		return false
	}
	list, err := os.ReadDir(at)
	return err == nil && len(list) == 0
}

// placeFor tells for which linked folder a path is the place of a repository, and of which one.
func (a *App) placeFor(path string) (folder, repo string) {
	for _, f := range a.Config().Folders {
		for _, r := range f.Repos {
			if strings.EqualFold(clonePath(f.Path, r), path) {
				return f.Path, r
			}
		}
	}
	return "", ""
}

// newPlaceOf gives the new path of a folder, or says why it cannot be there.
func (a *App) newPlaceOf(g goal) (string, error) {
	path, in, name := g.path, cmp.Or(g.in, filepath.Dir(g.path)), cmp.Or(g.name, filepath.Base(g.path))
	to := filepath.Join(in, name)
	if in != filepath.Dir(path) {
		if within(path, in) {
			return "", errors.New("a folder cannot go in itself")
		}
		// The outermost folder that goes back is in no linked one there; see rights.Back.
		holds := a.canHold
		if g.back != "" && rights.Around(a.Config().Folders, in) == nil {
			holds = a.canHoldAgain
		}
		if _, err := holds(in, name); err != nil {
			return "", err
		} else if err := staysInGit(path, to); err != nil {
			return "", err
		}
		if err := straight(in); err != nil {
			return "", err
		}
		here, err := diskOf(path)
		there, err2 := diskOf(in)
		list, err3 := mounts()
		if err := cmp.Or(err, err2, err3); err != nil {
			return "", err
		} else if here != there || mountOf(list, path) != mountOf(list, in) {
			return "", errOtherDisk
		}
	} else if err := goodName(name); err != nil {
		return "", err
	} else if to == path {
		return "", errors.New("it has this name already")
	} else if st, err := os.Lstat(to); err == nil {
		// Only other capitals: on some systems that is this folder itself.
		if is, err := os.Lstat(path); err != nil || !os.SameFile(st, is) {
			return "", errTaken
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	} else if folder, repo := a.placeFor(to); repo != "" { // it can still come
		return "", errors.New("this is the place of " + repo + ", which is linked to " + folder)
	}
	if a.wouldClose(path, to) {
		return "", errors.New("this is a place for sign-ins or keys, which stays closed for agents")
	}
	return to, nil
}

var errOtherDisk = errors.New("this place is on another disk")

// diskOf tells apart what one step of the disk cannot reach. A test has another one.
var diskOf = diskAt

// wouldClose reports whether something of a folder would be in a place for sign-ins, only
// because of where it is then.
func (a *App) wouldClose(path, to string) bool {
	if shuts(a.closed(), to) {
		return !shuts(a.closed(), path)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	return slices.ContainsFunc(secrets, func(s string) bool {
		place := filepath.Join(home, filepath.FromSlash(s))
		if under(place, to) {
			return true
		}
		if !under(to, place) {
			return false
		}
		rel, err := filepath.Rel(strings.ToLower(to), strings.ToLower(place))
		return err != nil || hasNamed(path, strings.Split(rel, string(filepath.Separator)))
	})
}

// hasNamed reports whether there is something in a folder with these names on the way to it, in
// whatever capitals: what is closed is that on each system. What cannot be read can have it.
func hasNamed(dir string, names []string) bool {
	if len(names) == 0 {
		return true
	}
	if st, err := os.Stat(dir); err == nil && !st.IsDir() {
		return false
	}
	list, err := os.ReadDir(dir)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	return slices.ContainsFunc(list, func(e fs.DirEntry) bool {
		return strings.EqualFold(e.Name(), names[0]) && hasNamed(filepath.Join(dir, e.Name()), names[1:])
	})
}

// keptAt lists what Workmate still has under the new name, or deeper in it, and that does not go
// along. The disk does not tell: a folder can be gone while its rules, or a yes of a session, are
// still there, and those would count for the folder that gets its name. Capitals make no
// difference on any system, because they make none in the name of a folder at the server.
func (a *App) keptAt(path, to string) (out []Hurdle) {
	is := func(place string) bool {
		names := everyName(place)
		return slices.ContainsFunc(names, func(p string) bool { return under(to, p) }) && !slices.ContainsFunc(names, func(p string) bool { return within(path, p) })
	}
	add := func(at, text string) {
		out = append(out, Hurdle{InWay: wire.InWay{What: wayKept}, Path: at, Text: text})
	}
	cfg := a.Config()
	for _, f := range cfg.Folders {
		if is(f.Path) {
			add(f.Path, "There are rules for this folder already, of a linked folder that is gone or that has this name in other capitals. Unlink that one first, or choose another name.")
		}
	}
	for _, x := range cfg.Accounts {
		if is(x.Dir) || is(x.Start) {
			add(cmp.Or(x.Dir, x.Start), "The account "+x.Name+" has its sign-in or its server there. Choose another name.")
		}
	}
	for _, d := range cfg.Deleted {
		if is(d.Path) || is(d.Dir) || is(d.Of) {
			add(d.Path, "This folder was deleted and can be put back there. Put it back, or remove it for good, in Settings under Deleted folders. Or choose another name.")
		}
	}
	// Each place that is known of a session: its folder, its copies, the clones of those, and where
	// it has a yes. By rebased, so that a new one is not forgotten here.
	all := map[string][]string{}
	a.works.mu.Lock()
	for id, w := range a.works.all {
		w.rebased(func(place string) string {
			if w.Place != wire.Sandbox || place != w.Dir || place == w.Folder { // else it is a place in the sandbox
				all[id] = append(all[id], place)
			}
			return place
		})
	}
	a.works.mu.Unlock()
	for id, places := range all {
		if slices.ContainsFunc(places, is) {
			out = append(out, concerns(wayKept, id, "This session still has its folder, a copy or a yes there, from before. Delete it, or choose another name."))
		}
	}
	return out
}

// ---- Links ----

// everyName gives a place as it is written, and as it is called where that really is: through each
// kind of link on the way, also if the last part is gone.
func everyName(place string) []string {
	if !filepath.IsAbs(place) {
		return nil
	}
	out := append([]string{place}, ownNames(place)...)
	if runtime.GOOS != "windows" { // there ownNames follows them all
		if real, err := realPath(place); err == nil {
			out = append(out, real)
		}
	}
	return out
}

// leadsIn reports whether a place is in a folder, by any name that it has.
func leadsIn(folder, place string) bool {
	return within(folder, place) || slices.ContainsFunc(everyName(place), func(p string) bool { return within(folder, p) })
}

// straight says why a path does not lead by itself to where it is. What cannot be seen is no yes.
func straight(path string) error {
	for at := path; ; at = filepath.Dir(at) {
		st, err := os.Lstat(at)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return errors.New("Workmate cannot see what " + at + " is, so it leaves this where it is: " + err.Error())
		} else if err == nil && linked(st.Mode()) && !st.IsDir() { // a folder that is no link can be special too, such as one of a cloud
			return errors.New(at + " is a link to another folder, or the place of another disk. Use the folder itself")
		}
		if filepath.Dir(at) == at {
			break
		}
	}
	if name, sure := reallyIs(path); !sure {
		return errors.New("Workmate cannot see where " + path + " really is, so it leaves this where it is")
	} else if name != "" {
		return errors.New(path + " is a link to another folder: it really is " + name + ". Use the folder itself")
	}
	return nil
}

// mounts gives the places where Linux shows a disk, or another folder: there is no link to see at
// one, and nothing goes from one to another in one step. Other systems show them as a link or as
// another disk. A test has others.
var mounts = func() ([]string, error) {
	if runtime.GOOS != "linux" {
		return nil, nil
	}
	b, err := os.ReadFile("/proc/self/mountinfo")
	return mountsIn(string(b)), err
}

// mountsIn reads that list. Each line has the place as its fifth word, with some signs as a number.
func mountsIn(text string) (out []string) {
	for line := range strings.Lines(text) {
		if words := strings.Fields(line); len(words) > 4 {
			out = append(out, strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(words[4]))
		}
	}
	return out
}

// mountOf gives the one that a path is in.
func mountOf(list []string, path string) (out string) {
	for _, at := range list {
		if within(at, path) && len(at) > len(out) {
			out = at
		}
	}
	return out
}

// leadsSame reports whether a link in a folder still leads to the same thing after that folder went
// from one place to another. sure says that this can be told from what the link says.
func leadsSame(link, says, from, to string) (same, sure bool) {
	disk := filepath.VolumeName(link)
	if runtime.GOOS == "windows" {
		says = filepath.FromSlash(says)
		if strings.HasPrefix(says, `\\?\`) || strings.HasPrefix(says, `\\.\`) || strings.HasPrefix(says, `\??\`) {
			return false, false // a disk by another name than its letter
		} else if strings.HasPrefix(says, `\`) && !strings.HasPrefix(says, `\\`) {
			says = disk + says
		} else if filepath.VolumeName(says) != "" && !filepath.IsAbs(says) {
			return false, false
		}
	}
	was, now := says, says
	if says == "" {
		return false, false
	} else if !filepath.IsAbs(says) {
		// The way up from a name goes by where that really is, and that is not in the text.
		down := false
		for _, part := range strings.Split(says, string(filepath.Separator)) {
			if part == ".." && down {
				return false, false
			}
			down = down || part != ".." && part != "." && part != ""
		}
		dir := filepath.Dir(link)
		was, now = filepath.Join(dir, says), filepath.Join(rights.Rebase(from, to, dir), says)
	}
	was, now = filepath.Clean(was), filepath.Clean(now)
	then := rights.Rebase(from, to, was)
	if !within(then, now) || !within(now, then) {
		return false, true
	}
	// From elsewhere it can come back in by another link, that has the old place.
	return within(from, was) || !leadsIn(from, was), true
}

// ---- What is in it ----

// inFolder is what there is in a folder that matters to a move of it.
type inFolder struct {
	long  int      // files whose path gets too long for some programs, by the units in which Windows counts
	links []Hurdle // that lead to something else after that, or of which nobody can tell
	again int      // links that installing the packages makes again
	where string   // the folder of the first of those
	repos []string // each place where git begins: a repository, one without files, or a copy
	all   bool     // it saw every file
	done  bool     // it had the time to look at all, also if something in it cannot be read
}

const gitDir = string(filepath.Separator) + ".git" + string(filepath.Separator)

// filesIn looks at all that is in a folder that goes to another place.
func filesIn(ctx context.Context, from, to string) (out inFolder) {
	said := map[string]bool{}
	says := func(at, text string) { // the first one is enough: it can be one of thousands
		if !said[text] {
			said[text] = true
			out.links = append(out.links, Hurdle{InWay: wire.InWay{What: wayLink}, Path: at, Text: text})
		}
	}
	size := func(s string) int { return len(utf16.Encode([]rune(s))) }
	more := size(to) - size(from)
	out.all = true
	inside := []string{} // links that lead to something in the folder by its old place
	filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			out.all = false
			return filepath.SkipAll
		}
		if err != nil {
			out.all = false
			return nil
		}
		if d.Name() == ".git" || d.IsDir() && !strings.Contains(p, gitDir) && git.Bare(p) {
			if d.Name() == ".git" {
				p = filepath.Dir(p)
			}
			if !slices.Contains(out.repos, p) {
				out.repos = append(out.repos, p)
			}
		}
		special := linked(d.Type()) && !d.IsDir() && p != from
		if special {
			is, sure := isLink(p)
			special = is || !sure
		}
		if special {
			target, err := os.Readlink(p)
			same, sure := false, false
			if err == nil {
				same, sure = leadsSame(p, target, from, to)
			}
			if !sure {
				says(p, "This is a link, and Workmate cannot tell whether it leads to the same after that. There can be more of them. Remove it first, and make it again after that.")
			} else if !same && leadsInside(target, from) {
				inside = append(inside, p)
			} else if !same {
				says(p, elsewhereText)
			}
		}
		if was := size(p); !d.IsDir() && was <= longPath && was+more > longPath {
			out.long++
		}
		return nil
	})
	out.done = ctx.Err() == nil
	made := installed(ctx, from, inside)
	for _, p := range inside {
		if !made[p] {
			says(p, elsewhereText)
		} else if out.again++; out.where == "" {
			out.where = filepath.Dir(p)
		}
	}
	return out
}

const (
	openText = "Another program has a file open in it. Nothing changed. Close that program, often an editor or a terminal, and try again."

	elsewhereText = "This link leads to something else after that, or nowhere. There can be more of them. Remove it first, and make it again after that."
)

// gitsIn gives the repositories that belong to these places, as git finds them there: each where
// it belongs itself, also if it waits in a deleted folder, or if only a copy of it is in the
// folder. Something of git that names a whole path in the folder would be lost after a move, and
// git has no way to be told, so that is in the way.
func (a *App) gitsIn(places []string, from string) (repos []string, odd []Hurdle) {
	deleted := a.Config().Deleted
	belongs := func(p string) string {
		for range deleted { // one can wait in another one
			for _, d := range deleted {
				if at := filepath.Join(d.Dir, filepath.Base(d.Path)); within(at, p) {
					p = rights.Rebase(at, d.Path, p)
				}
			}
		}
		return p
	}
	add := func(p string) {
		if !slices.Contains(repos, p) {
			repos = append(repos, p)
		}
	}
	says := func(at string) {
		odd = append(odd, Hurdle{InWay: wire.InWay{What: wayRepo}, Path: at, Text: "This repository finds a part of itself by a whole path in this folder, and that would be another one then. Put that right with git first."})
	}
	for _, p := range places {
		link, common := filepath.Join(p, ".git"), filepath.Join(p, ".git")
		st, err := os.Lstat(link)
		if err != nil { // one without files
			common = p
		}
		if err != nil || st.IsDir() {
			add(belongs(p))
			b, _ := os.ReadFile(filepath.Join(common, "objects", "info", "alternates"))
			for other := range strings.Lines(string(b)) {
				if other = filepath.FromSlash(strings.TrimSpace(other)); filepath.IsAbs(other) && within(from, filepath.Clean(other)) {
					says(p)
					break
				}
			}
			continue
		}
		b, _ := os.ReadFile(link)
		to, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
		if !ok {
			continue
		}
		to = filepath.FromSlash(strings.TrimSpace(to))
		whole := filepath.IsAbs(to)
		if !whole {
			to = filepath.Join(p, to)
		}
		if up := filepath.Dir(filepath.Clean(to)); filepath.Base(up) == "worktrees" {
			if common = filepath.Dir(up); filepath.Base(common) == ".git" {
				common = filepath.Dir(common)
			}
			if _, err := os.Lstat(common); err == nil || within(from, common) {
				add(belongs(common))
			}
		} else if whole && within(from, filepath.Clean(to)) {
			says(p)
		}
	}
	return repos, odd
}

// leadsInside reports whether a link with a whole path leads to something in a folder, and by no
// other link out of it.
func leadsInside(says, folder string) bool {
	if !filepath.IsAbs(says) || !within(folder, filepath.Clean(says)) {
		return false
	}
	return !slices.ContainsFunc(everyName(filepath.Clean(says)), func(p string) bool { return !within(folder, p) })
}

// installed tells which of these links are in a folder that git ignores, such as node_modules, and
// are not kept by git themselves. What is there comes from installing something, and that makes
// them again. What is in the folder of Workmate itself is no such thing, but a copy in it can have
// some. Of what git cannot tell it says nothing.
func installed(ctx context.Context, from string, links []string) map[string]bool {
	of, tops := map[string][]string{}, map[string]string{}
	var topOf func(dir string) string
	topOf = func(dir string) string {
		if top, known := tops[dir]; known {
			return top
		}
		if hasGit(dir) {
			tops[dir] = dir
		} else if dir != from && within(from, dir) {
			tops[dir] = topOf(filepath.Dir(dir))
		}
		return tops[dir]
	}
	for _, p := range links {
		if top := topOf(filepath.Dir(p)); top != "" {
			of[top] = append(of[top], p)
		}
	}
	out := map[string]bool{}
	for top, list := range of {
		asks, rel := []string{}, func(p string) string {
			r, _ := filepath.Rel(top, p)
			return filepath.ToSlash(r)
		}
		for _, p := range list {
			if dir := rel(filepath.Dir(p)); dir != "." && !slices.Contains(strings.Split(dir, "/"), git.Dir) {
				asks = append(asks, dir, rel(p))
			}
		}
		if len(asks) == 0 {
			continue
		}
		is, err := git.Ignores(ctx, top, asks)
		if err != nil {
			continue
		}
		for _, p := range list {
			out[p] = is[rel(filepath.Dir(p))] && is[rel(p)]
		}
	}
	return out
}

// sessionsAt is sessionsIn, also for one that has a place in the folder by another name, such as
// that of a link to it.
func (a *App) sessionsAt(path string) []string {
	out, all := a.sessionsIn(path), map[string][]string{}
	a.works.mu.Lock()
	for id, w := range a.works.all {
		all[id] = append(all[id], w.Folder)
		for _, x := range w.Copies {
			all[id] = append(all[id], x.Clone)
		}
	}
	for _, h := range a.works.halts {
		all[h.session] = append(all[h.session], h.folder)
	}
	a.works.mu.Unlock()
	for id, places := range all {
		if !slices.Contains(out, id) && slices.ContainsFunc(places, func(p string) bool { return leadsIn(path, p) }) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// heldOpen reports whether another program has something open in a folder, or works in it. Only
// Windows refuses to move it then. It also refuses to give it the name that it has, and else
// that does nothing. sure says that this was seen.
func (a *App) heldOpen(ctx context.Context, path string) (held, sure bool) {
	if runtime.GOOS != "windows" {
		return false, true
	}
	// An agent can hold it too, and one without work is stopped before a move.
	own := a.opt.Agent.Memory()
	if slices.ContainsFunc(a.sessionsAt(path), func(id string) bool { _, is := own[id]; return is }) {
		return false, false
	}
	for began := time.Now(); ; time.Sleep(50 * time.Millisecond) {
		err := os.Rename(path, path)
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			return false, err == nil
		} else if ctx.Err() != nil || time.Since(began) > openTry {
			return true, true
		}
	}
}

// ---- What is tied to it ----

// tiedTo counts what the app keeps of a folder, and says what is at work with it. If the
// new place cannot be, the numbers are the same for any other one. then are the rules after it, if
// those are others than of a new name.
func (a *App) tiedTo(path, to string, then []wire.Folder) (out GoesAlong, closes []string, list []Hurdle) {
	at := cmp.Or(to, path+"-")
	was := tied{Config: a.Config(), Works: map[string]*work{}}
	leaving := map[string]bool{}
	a.works.mu.Lock()
	for id, w := range a.works.all {
		if w != nil {
			x := *w
			was.Works[id] = &x
		}
	}
	for id := range a.works.leaving {
		leaving[id] = true
	}
	a.works.mu.Unlock()
	now := rebase(path, at, was)

	for i, f := range was.Config.Folders {
		if g := now.Config.Folders[i]; g.Path != f.Path {
			if out.Folders++; rights.IsOnly(&f) {
				closes = append(closes, f.Path)
			}
		}
	}
	for i, d := range was.Config.Deleted {
		if x := now.Config.Deleted[i]; x.Path != d.Path || x.Dir != d.Dir {
			out.Deleted++
		}
	}
	for id, w := range was.Works {
		x := now.Works[id]
		in, copies := x.Folder != w.Folder, 0
		for i, c := range w.Copies {
			in = in || x.Copies[i].Clone != c.Clone
			if x.Copies[i].Dir != c.Dir {
				copies++
			}
		}
		if len(w.Copies) == 0 && w.Dir != w.Folder && x.Dir != w.Dir && w.Place != wire.Sandbox {
			copies = 1
		}
		if out.Copies += copies; in {
			out.Sessions++
		}
	}

	in := a.sessionsAt(path)
	turns := append(a.preparing(), a.opt.Agent.Live()...)
	behind := a.opt.Agent.AtWork() // also of one that said all it had to say
	for _, id := range in {
		switch {
		case leaving[id] && (slices.Contains(turns, id) || slices.Contains(behind, id)):
			list = append(list, hurdle(wayCleans, "Workmate still cleans up after a session in this folder that was deleted. That can take some minutes; try it again after that."))
		case slices.Contains(turns, id):
			list = append(list, atWorkIn(id))
		case slices.Contains(behind, id):
			list = append(list, concerns(wayBehind, id, "A command of this session still runs in the background. Stop it, or wait until it is done."))
		}
	}
	for id, w := range was.Works {
		if slices.Contains(in, id) || !slices.Contains(turns, id) && !slices.Contains(behind, id) || w.Place == wire.Sandbox || w.Folder == "" {
			continue
		}
		if (w.Apart || within(w.Folder, path) || to != "" && within(w.Folder, to)) && a.closedIt(*w, path, at, then) {
			list = append(list, concerns(wayAround, id, "This session works in a folder around it, and was told at its start what is closed in it, by the present path. Stop it, or wait until it is done."))
		}
	}

	a.update.mu.Lock()
	updates := a.update.now != nil || a.update.shut != nil || a.update.starting(a.opt.Dir)
	a.update.mu.Unlock()
	if updates {
		list = append(list, hurdle(wire.WayUpdate, updatingText))
	}
	// The new place in any capitals, as the server does.
	reaches := func(place string) bool { return rights.Within(path, place) || to != "" && under(to, place) }
	busy := func() bool {
		for p, x := range a.sendState() {
			if x.Busy && reaches(p) {
				return true
			}
		}
		return false
	}
	if a.isSending(path) || to != "" && a.isSending(to) || busy() {
		list = append(list, hurdle(waySending, "Something of it is on its way to GitHub. Wait until that is done."))
	}
	a.repos.mu.Lock()
	for dir, x := range a.repos.all {
		if x.Busy && reaches(dir) {
			list = append(list, Hurdle{InWay: wire.InWay{What: waySending}, Path: dir, Text: "A repository in it is being fetched from GitHub. Wait until that is done."})
		}
	}
	a.repos.mu.Unlock()
	a.comes.mu.Lock()
	for id, x := range a.comes.all { // also one that nobody works on now
		if reaches(x.Folder) || x.Word != nil && reaches(x.Word.Folder) {
			list = append(list, concerns(wire.WayArrival, id, arrivalText))
		}
	}
	a.comes.mu.Unlock()
	a.fars.mu.Lock()
	for _, x := range a.fars.all {
		list = append(list, concerns(wire.WayFar, x.Session, farText))
	}
	a.fars.mu.Unlock()
	a.admins.mu.Lock() // a command as administrator is the same, also of a session in the sandbox
	for id := range a.admins.runs {
		if !slices.Contains(in, id) {
			list = append(list, concerns(wire.WayFar, id, farText))
		}
	}
	a.admins.mu.Unlock()
	return out, closes, list
}

const (
	updatingText = "Workmate is being updated. Try it again after that."
	arrivalText  = "A start from GitHub waits there. Finish it, or throw it away first."
	farText      = "This session, often one on another computer, runs something on this computer. Nobody knows which folders that reaches. Stop it, or wait until it is done."
)

func atWorkIn(id string) Hurdle {
	return concerns(wire.WaySession, id, "This session is at work in it, or waits for an answer. Stop it, or wait until it is done.")
}

// closedIt reports whether a session was told of something in a folder that it is closed, or
// would have been at the new place.
func (a *App) closedIt(w work, path, to string, list []wire.Folder) bool {
	if slices.ContainsFunc(a.toldClosed(w), func(c string) bool { return within(path, c) }) {
		return true
	}
	if list == nil {
		list = rights.Rename(a.rules(w), path, to)
	} else {
		list = a.withOwn(list, w)
	}
	return slices.ContainsFunc(a.hiddenFrom(list, w), func(c string) bool { return within(to, c) }) || len(a.closedIn(path)) > 0
}

// ---- An update that waits ----

// offerNames says which commands of an update that waits name a folder. A person gave those as
// they are, so nobody writes another path in them, and after a move they would go wrong. What
// is in them can be a secret, so it is not told.
func (a *App) offerNames(path, to string) (out []Hurdle, err error) {
	x, err := ready.Read(a.opt.Dir)
	if err != nil || x == nil {
		return nil, err
	}
	at := cmp.Or(to, path+"-")
	for _, c := range []struct{ name, command string }{{"-reach", x.Reach}, {"-replace", x.Replace}, {"-back", x.Back}} {
		if mentions(c.command, x.Dir, path, at) {
			h := hurdle(wayOffer, "An update of Workmate is ready, and its command for "+c.name+" names this folder. Do that update first, or put it ready again with a command that does not name the folder.")
			h.Name = c.name
			out = append(out, h)
		}
	}
	return out, nil
}

// mentions reports whether a command, which is carried out in dir, means another place once a
// folder went from one place to another. It would rather say so once too often: such as for a
// word that is only the same as the name of the folder.
func mentions(command, dir, from, to string) bool {
	if command == "" {
		return false
	}
	// From the folder in which it is carried out, which can go along itself.
	quoted := strings.FieldsFunc(command, func(r rune) bool { return r == '"' || r == '\'' || r == '`' })
	apart := strings.FieldsFunc(command, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("\"'`=;|&<>(),", r) })
	then := rights.Rebase(from, to, dir)
	for _, word := range slices.Concat(quoted, apart) {
		was, now := word, word
		if !filepath.IsAbs(word) {
			was, now = filepath.Join(dir, word), filepath.Join(then, word)
		}
		if rights.Rebase(from, to, filepath.Clean(was)) != filepath.Clean(now) {
			return true
		}
	}
	// In full, however it is written: with other slashes, and as the shells of Windows and WSL do.
	text := onePath(strings.NewReplacer(`\ `, " ", `"`, "", "'", "", "`", "").Replace(command))
	full := onePath(from)
	forms := []string{full}
	if len(full) > 2 && full[1] == ':' {
		forms = append(forms, "/"+full[:1]+full[2:]) // also in /mnt/c/
	}
	if home, err := os.UserHomeDir(); err == nil {
		if rel, in := strings.CutPrefix(full, onePath(home)+"/"); in {
			for _, start := range []string{"~", "$home", "${home}", "%userprofile%", "%homepath%", "$env:userprofile", "${env:userprofile}"} {
				forms = append(forms, start+"/"+rel)
			}
		}
	}
	return slices.ContainsFunc(forms, func(form string) bool {
		for rest := text; ; {
			_, after, found := strings.Cut(rest, form)
			if !found {
				return false
			}
			if next, _ := utf8.DecodeRuneInString(after); after == "" || !unicode.IsLetter(next) && !unicode.IsDigit(next) && !strings.ContainsRune("_-.", next) {
				return true
			}
			rest = after
		}
	})
}

// onePath writes a path in one way, to compare it.
func onePath(path string) string {
	path = strings.ToLower(strings.ReplaceAll(path, `\`, "/"))
	for strings.Contains(path, "//") || strings.Contains(path, "/./") {
		path = strings.ReplaceAll(strings.ReplaceAll(path, "//", "/"), "/./", "/")
	}
	return strings.TrimRight(path, "/")
}

// ---- The server ----

// serverLooks asks the server what it keeps by the name of a folder, who loses that and what is
// in the way there. seen says that it answered.
func (a *App) serverLooks(ctx context.Context, path, to, back string) (out wire.Moving, list []Hurdle, seen bool) {
	needs := func(why string) []Hurdle {
		return []Hurdle{hurdle(wayServer, "This needs the server, because sessions and instructions are kept there. "+why)}
	}
	b, err := json.Marshal(wire.MoveAsk{Do: wire.MoveLook, From: path, To: to, Back: back})
	if err != nil {
		return out, needs(err.Error()), false
	}
	resp, code, err := a.fetch(ctx, http.MethodPost, "/api/app/move", bytes.NewReader(b))
	switch {
	case code == http.StatusNotFound || code == http.StatusMethodNotAllowed:
		return out, needs("It is older than this app. Update the server first."), false
	case code != 0 && err != nil:
		return out, needs("It says: " + err.Error()), false
	case ctx.Err() != nil:
		return out, needs("It does not answer in time. Try it again."), false
	case err != nil:
		return out, needs("It cannot be reached now."), false
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return wire.Moving{}, needs("Its answer did not come through. Try it again."), false
	}
	if out.Last == nil {
		return out, needs("It is older than this app. Update the server first."), false
	}
	return out, hurdlesOf(out.InWay), true
}

// hurdlesOf gives what the server says in words.
func hurdlesOf(in []wire.InWay) (list []Hurdle) {
	for _, x := range in {
		h := Hurdle{InWay: x}
		switch x.What {
		case wire.WaySession:
			h = atWorkIn(x.ID)
		case wire.WayArrival:
			h.Text = arrivalText
		case wire.WayUpdate:
			h.Text = updatingText
		case wire.WayFar:
			h.Text = farText
		case wire.WayNote:
			what := map[string]string{wire.Instructions: "There are other instructions", wire.Skill: "There is another skill " + x.Name, wire.MemoryNote: "There is another memory " + x.Name}[x.Kind]
			h.Text = what + " for " + x.Folder + " already, from another computer or from before. Make the texts the same, or remove one of them."
		case wire.WayStart:
			h.Text = "New sessions begin with something else in " + x.Folder + " already, on another computer or from before. Make that the same first."
		case wire.WayTool:
			h.Text = "In Settings, Tools, there are choices for " + x.Folder + " already, and the server is too old to let those wait. Update the server first, or choose another name or place."
		case wire.WayName:
			h.Text = "The present name and " + x.Folder + " are in each other, because two linked folders have one name. Choose another name or place."
		default:
			h.Text = "Something at the server is in the way. Update Workmate on this computer, so that it can say what."
		}
		list = append(list, h)
	}
	return list
}
