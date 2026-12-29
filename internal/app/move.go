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
	Path   string        `json:"path"`
	To     string        `json:"to,omitempty"` // empty if it cannot be there
	Along  GoesAlong     `json:"along"`
	Others []wire.HasToo `json:"others,omitempty"` // each loses what is in wire.Along
	Closes []string      `json:"closes,omitempty"` // folders that are open for one repository, which does not go along
	Long   int           `json:"long,omitempty"`   // files whose path gets longer than longPath; not in the way
	InWay  []Hurdle      `json:"inWay,omitempty"`
	Unseen []string      `json:"unseen,omitempty"` // where it could not look, or not everywhere: see the Seen words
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
	wayPlace   = "place"      // a session may not work there either, such as in a folder that is closed for each agent
	wayRoot    = "work"       // it is the work folder, or holds that
	wayOwn     = "own"        // it holds something of Workmate itself or of an account
	wayWide    = "wide"       // it holds sign-ins, or the new place would
	wayRepo    = "repository" // it is a part of one
	wayFetched = "fetched"    // it is there for the folder around it
	wayNew     = "new"        // the new name or place cannot be
	wayServer  = "server"     // that is away, older, or says no
	wayBehind  = "background" // a session is not at work, and something that it started still runs
	wayAround  = "around"     // a session is at work around it, and was told by the old path what is closed
	wayCleans  = "cleaning"   // a session in it was deleted just now
	waySending = "sending"    // something of it is on its way to or from GitHub
	wayOffer   = "offer"      // a command of an update that waits names it
	wayOpen    = "open"       // another program has a file open in it
)

var wayOrder = []string{wayPlace, wayRoot, wayOwn, wayWide, wayRepo, wayFetched, wayNew, wire.WayName, wayServer, wire.WayUpdate, wire.WaySession, wayBehind, wayAround, wayCleans,
	wire.WayFar, wire.WayArrival, waySending, wayOffer, wayOpen, wire.WayNote, wire.WayStart}

// Where it looks.
const (
	seenPlace    = "place"
	seenSessions = "sessions"
	seenFiles    = "files"  // how long their paths get
	seenOpen     = "open"   // whether another program has one open
	seenServer   = "server" // also what other computers lose
	seenOffer    = "update"
)

// LookAtMove looks at what it means to give a folder another name, or a place in another folder:
// without in it stays in the one that it is in, and without name it keeps its name.
func (a *App) LookAtMove(ctx context.Context, path, in, name string) ToMove {
	ctx, cancel := context.WithTimeout(ctx, moveTime)
	defer cancel()
	// Each part ends a bit earlier, so that what it did find still counts.
	soon, end := context.WithTimeout(ctx, moveTime*19/20)
	defer end()
	out := ToMove{Path: path}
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

	look(seenPlace, func() func() {
		if err := a.workable(path); err != nil {
			return add([]Hurdle{hurdle(wayPlace, err.Error())})
		}
		to, err := a.newPlaceOf(path, in, name)
		list := a.staysPut(path)
		if err != nil {
			list = append(list, hurdle(wayNew, err.Error()))
		}
		return func() { out.To = to; add(list)() }
	})
	wait()
	if len(open) == 0 && !slices.ContainsFunc(out.InWay, func(x Hurdle) bool { return x.What == wayPlace }) {
		to := out.To
		look(seenSessions, func() func() {
			along, closes, list := a.tiedTo(path, to)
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
					out.InWay = append(out.InWay, hurdle(wayOpen, "Another program has a file open in it. Nothing changed. Close that program, often an editor or a terminal, and try again."))
				} else if !sure {
					out.Unseen = append(out.Unseen, seenOpen)
				}
			}
		})
		if to != "" {
			look(seenFiles, func() func() {
				<-free
				n, all := longer(soon, path, to)
				return func() {
					if out.Long = n; !all {
						out.Unseen = append(out.Unseen, seenFiles)
					}
				}
			})
			look(seenServer, func() func() {
				x, list, seen := a.serverLooks(soon, path, to)
				return func() {
					out.Along.Along, out.Others = x.Along, x.Others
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
	slices.SortStableFunc(out.InWay, func(x, y Hurdle) int {
		return cmp.Or(cmp.Compare(slices.Index(wayOrder, x.What), slices.Index(wayOrder, y.What)), strings.Compare(x.ID, y.ID))
	})
	// The server and the app can both know of one.
	out.InWay = slices.CompactFunc(out.InWay, func(x, y Hurdle) bool {
		return x.InWay == y.InWay && x.Path == y.Path && (x.ID != "" || x.Text == y.Text)
	})
	return out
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
		} else if f.Root && within(path, f.Path) {
			add(wayRoot, f.Path, "It holds your work folder: "+f.Path+". Choose another one in Settings first.")
		}
	}

	holds := func(place string) bool { // by each name that both have
		if place == "" {
			return false
		}
		real, err := filepath.EvalSymlinks(place)
		return within(path, place) || err == nil && within(path, real)
	}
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
	if len(out) == 0 && (filepath.Dir(path) == path || home != "" && under(path, home) || a.wide(path)) {
		add(wayWide, "", "This folder holds sign-ins or more than work, so Workmate leaves it where it is.")
	}

	if top := a.anyRepoAround(filepath.Dir(path)); top != "" {
		add(wayRepo, top, "This is part of a repository. Let a session do it, so that it is in a commit.")
	}
	if folder, repo := a.placeFor(path); repo != "" {
		add(wayFetched, folder, "It has the name of its repository, and "+folder+" gives it to its sessions. Unlink it there first.")
	}
	return out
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
func (a *App) newPlaceOf(path, in, name string) (string, error) {
	in, name = cmp.Or(in, filepath.Dir(path)), cmp.Or(name, filepath.Base(path))
	to := filepath.Join(in, name)
	if in != filepath.Dir(path) {
		if within(path, in) {
			return "", errors.New("a folder cannot go in itself")
		}
		if _, err := a.canHold(in, name); err != nil {
			return "", err
		}
		here, err := diskOf(path)
		there, err2 := diskOf(in)
		if err := cmp.Or(err, err2); err != nil {
			return "", err
		} else if here != there {
			return "", errors.New("this place is on another disk")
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
		if err != nil {
			return true
		}
		_, err = os.Lstat(filepath.Join(path, rel)) // on a system with capitals it can be there in others
		return !errors.Is(err, fs.ErrNotExist)
	})
}

// longer counts the files whose path gets too long for some programs, by the units in which
// Windows counts. all says that it saw every file.
func longer(ctx context.Context, from, to string) (n int, all bool) {
	size := func(s string) int { return len(utf16.Encode([]rune(s))) }
	more := size(to) - size(from)
	all = true
	filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			all = false
			return filepath.SkipAll
		}
		if err != nil {
			all = false
			return nil
		}
		if was := size(p); !d.IsDir() && was <= longPath && was+more > longPath {
			n++
		}
		return nil
	})
	return n, all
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
	if slices.ContainsFunc(a.sessionsIn(path), func(id string) bool { _, is := own[id]; return is }) {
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
// new place cannot be, the numbers are the same for any other one.
func (a *App) tiedTo(path, to string) (out GoesAlong, closes []string, list []Hurdle) {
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

	in := a.sessionsIn(path)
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
		if (w.Apart || within(w.Folder, path) || to != "" && within(w.Folder, to)) && a.closedIt(*w, path, at) {
			list = append(list, concerns(wayAround, id, "This session works in a folder around it, and was told at its start what is closed in it, by the present path. Stop it, or wait until it is done."))
		}
	}

	a.update.mu.Lock()
	updates := a.update.now != nil || a.update.shut != nil || a.update.starting(a.opt.Dir)
	a.update.mu.Unlock()
	if updates {
		list = append(list, hurdle(wire.WayUpdate, updatingText))
	}
	reaches := func(place string) bool { return rights.Within(path, place) || to != "" && rights.Within(to, place) }
	if a.isSending(path) || to != "" && a.isSending(to) {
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
	for id := range a.comes.runs {
		if reaches(a.comes.all[id].Folder) {
			list = append(list, concerns(wire.WayArrival, id, arrivalText))
		}
	}
	a.comes.mu.Unlock()
	a.fars.mu.Lock()
	for _, x := range a.fars.all {
		list = append(list, concerns(wire.WayFar, x.Session, farText))
	}
	a.fars.mu.Unlock()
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
func (a *App) closedIt(w work, path, to string) bool {
	if slices.ContainsFunc(a.toldClosed(w), func(c string) bool { return within(path, c) }) {
		return true
	}
	then := a.hiddenFrom(rights.Rename(a.rules(w), path, to), w)
	return slices.ContainsFunc(then, func(c string) bool { return within(to, c) }) || len(a.closedIn(path)) > 0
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
func (a *App) serverLooks(ctx context.Context, path, to string) (out wire.Moving, list []Hurdle, seen bool) {
	needs := func(why string) []Hurdle {
		return []Hurdle{hurdle(wayServer, "This needs the server, because sessions and instructions are kept there. "+why)}
	}
	b, err := json.Marshal(wire.MoveAsk{Do: wire.MoveLook, From: path, To: to})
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
	for _, x := range out.InWay {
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
		case wire.WayName:
			h.Text = "The present name and " + x.Folder + " are in each other, because two linked folders have one name. Choose another name."
		default:
			h.Text = "Something at the server is in the way. Update Workmate on this computer, so that it can say what."
		}
		list = append(list, h)
	}
	return out, list, true
}
