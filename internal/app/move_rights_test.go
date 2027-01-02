package app

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// The table of rights.Move against what the app itself decides. Package rights has tests of its
// own that play the same; this one asks the functions that decide for a session, so that a rule
// that only the app has is found too. There are no sessions, no git and no sandbox: only folders
// without anything in them, and what is known of a session.
//
// It begins where a person presses start: which copies the session gets, and whether it begins at all.
// Then it asks about each act before and after a move. If one goes better, a row about the thing of that
// act has to say more, and not just any row. It also counts what held the act back until then.
//
// Some steps are written out here, because in the app they are in the middle of something that needs a
// session. Whoever changes one of these there has to change it here too:
//   - the order in which readOutside, useComputer, gitHub, push, putBack, bring and bringRepos look;
//   - when letGive asks;
//   - for which repository openBox and fillRepos ask boxable;
//   - what mayReach makes of a level that is not yes;
//   - what mergesIn does for a folder that is open for one repository.
//
// And a row is about a thing, such as auto mode, and does not say which part of it is more. Each part has a
// small case in package rights.

// The places in the app where an act stops: it is refused there or it asks, by the rules of a
// folder. A move can take each of them away. Behind it is what stands for it in the table; see
// able in package rights.
const (
	noWork      = "may: the model may not work there"                            // who
	noPlace     = "may: work in that place is off"                               // direct; for the sandbox each thing itself
	noCopy      = "copiesFor: all repositories are closed to the model"          // begin
	copyShut    = "boxable: a folder in the clone is closed to the model"        // begin, begin in the sandbox
	ownShut     = "boxable: a folder in it is closed to the model"               // begin, begin in the sandbox: itself; who
	partShut    = "hiddenCopies: a folder in the copy stays closed"              // all of the copy
	cloneAway   = "staysAway: the files are gone, and GitHub does not give them" // repo, fetched; push of a repository
	notYet      = "may: a person lets it in first"                               // who
	writeNo     = "decide, change a file: never"                                 // write
	writeIn     = "decide, change a file: never in a folder in it"               // who, write of that folder
	writeInAsks = "decide, change a file: asks in a folder in it"                // who, write, direct of that folder
	writeFar    = "decide, change a file: outside the files of the session"      // auto, directly
	writeAsks   = "decide, change a file: asks, and was not approved"            // write; always write
	runNo       = "decide, a command: never"                                     // run
	awayCopy    = "stays: a copy of the session stays away from GitHub"          // github
	awayFolder  = "stays: the folder stays away from GitHub"                     // github, local
	pushNo      = "refused: it pushes, and that is never"                        // github, push
	pushInNo    = "pushThere: it pushes in a folder in it, and that is never"    // push, local, who of that folder
	namedNo     = "named: it names a folder in it where commands are never"      // who, run of that folder
	boxRelease  = "holds, in the sandbox: a release"                             // run and always run, by kind
	boxAsks     = "decide, a command in the sandbox: asks, and was not approved" // run; always run, anywhere
	freeRelease = "holds: a release"                                             // always run, by kind
	freeLands   = "holds: it lands, and that was not approved"                   // always land
	freePush    = "holds: it pushes in a folder in it, and that asks"            // push of that folder
	freeCloses  = "holds: it names a closed place"                               // always *
	freeDeletes = "holds: it deletes what is not surely of the session"          // always *; always run, by kind
	freeNamed   = "holds: it names a folder with rules of its own"               // auto, directly, of that folder
	notApproved = "decide, a command directly: asks, and was not approved"       // auto, directly; always run, directly
	nearShut    = "nearby: approved, and a folder in it is closed to the model"  // always run and always site, all of it and anywhere
	siteNo      = "kindsOf: approved, and the internet is off"                   // always site, commands
	netNo       = "decide, the internet: never"                                  // net
	netAsks     = "decide, the internet: asks, and was not approved"             // net; always site and search
	toolAsks    = "decide, a tool: asks, and was not approved"                   // always tool
	codexAsks   = "decide, the network of Codex: asks"                           // auto, net
	readNever   = "never: the model may not read there"                          // who
	readAsks    = "mayRead, freeRead: it asks to read in a folder in it"         // read, who of that folder; auto, directly
	readFar     = "freeRead: it asks to read elsewhere"                          // auto, directly
	readBox     = "readsHome: the sandbox asks to read the folder itself"        // auto, directly
	reachNo     = "mayReach: commands reach nothing"                             // net
	reachAsks   = "mayReach: asks, and was not approved"                         // net; always reach
	hubNoCopy   = "atGitHub: it is no repository of the session"                 // repo
	hubNo       = "mayPush, mayPushCopy: never"                                  // push, also of a repository
	hubAsks     = "gitHub: pushing asks, and this was not approved"              // push of a repository, commands; always pulls; auto, github
	hubSpeaks   = "gitHub: it speaks for a person, and was not approved"         // auto, github; always issues
	pushAsks    = "push: asks"                                                   // push of a repository, tool
	mergeNo     = "mergesIn: never"                                              // push, merge
	mergeAsks   = "mergesIn: commands do not go on"                              // auto, directly
	mergeLand   = "mergesIn: it was not approved for good"                       // always land
	deskNo      = "mayDesk: never"                                               // desk
	noteAsks    = "remember: asks"                                               // auto
	leadAsks    = "letGive: starting a lead asks"                                // auto
	farNo       = "useComputer: never"                                           // run, push
	farAsks     = "goesOut: it asks on another computer"                         // auto, directly; github
	backNo      = "put back: never"                                              // write
	backAsks    = "put back: asks, and was not approved"                         // auto, folder; always back
	backCopies  = "isLoose: a session with copies puts no files back"            // write, auto, folder; always back
	backMany    = "put back: it takes much away, and was not approved"           // always back
	commitNo    = "bring: commits stay in the sandbox"                           // write
	commitCopy  = "ownerLevel: commits of a copy stay in the sandbox"            // repo, commits
	aroundVPN   = "throughVPN: the sandbox goes through the VPN"                 // vpn
	guestNo     = "farHolds: never for who comes from another computer"          // who, run
	guestPush   = "farHolds: it uses GitHub, and that is never there"            // push, local
	guestAsks   = "farHolds: a command of who comes from another computer asks"  // auto, directly; who
	besideNo    = "inFolder: never for a session in another folder"              // who, write, run
	besideAsks  = "inFolder: asks for a session in another folder"               // who, write, direct; auto, directly
	besideRead  = "freeRead: a session in another folder asks to read"           // who
	besideMerge = "mayMerge: never for a session in another folder"              // who, push, merge
	besideLand  = "mergesIn: a session in another folder asks"                   // always land, beside
)

// Some stops are not here, because each goes by the same right as one that is, and by nothing else
// of a folder:
//   - a copy of a shared file (shared.go), refused where changing files is never: write
//   - a command as administrator (admin.go), refused where commands are never, or it uses GitHub: run,
//     github, and who of a folder in it. It always asks
//   - an agent that may only use the model that was looked at (strict): who, of each other model
//   - a folder that is open for one repository, which can turn out to be another one (settleOpened):
//     that closes it, and in the table such a folder is closed at its new place: local
//
// And some start nothing by a rule of a folder: a disk or a repository that is not there, a sign-in, no
// room, a folder that gets another name.

// goodStops are taken away by a yes for good about just that, and by no move.
var goodStops = []string{freeCloses, freeLands, mergeLand}

// stops are all of them. The test fails if one of them is never met, or if no move takes it away.
var stops = []string{noWork, noPlace, noCopy, copyShut, ownShut, partShut, cloneAway, notYet, writeNo, writeIn, writeInAsks, writeFar, writeAsks, runNo, awayCopy, awayFolder, pushNo, pushInNo, namedNo, boxRelease, boxAsks, freeRelease,
	freeLands, freePush, freeCloses, freeDeletes, freeNamed, notApproved, nearShut, siteNo, netNo, netAsks, toolAsks, codexAsks, readNever, readAsks, readFar, readBox, reachNo, reachAsks,
	hubNoCopy, hubNo, hubAsks, hubSpeaks, pushAsks, mergeNo, mergeAsks, mergeLand, deskNo, noteAsks, leadAsks, farNo, farAsks, backNo, backCopies, backAsks, backMany, commitNo, commitCopy, aroundVPN,
	guestNo, guestPush, guestAsks, besideNo, besideAsks, besideRead, besideMerge, besideLand}

// A got is what the app says of one act in one place.
type got struct {
	level string   // none is no
	stop  string   // where it stops, if that is not yes
	by    []string // the things of the table by which it goes that far
}

func (g got) is() string { return cmp.Or(g.level, wire.No) }

// joined is one act that needs two things.
func joined(a, b got) got {
	x, y, by := a.is(), b.is(), slices.Concat(a.by, b.by)
	if x == y {
		return got{a.level, cmp.Or(a.stop, b.stop), by}
	} else if rights.Least(x, y) == x {
		return got{a.level, a.stop, by}
	}
	return got{b.level, b.stop, by}
}

// An ability is what an account can do in a folder with a model: each act, directly on the computer
// and in the sandbox.
type ability struct {
	reach  string
	direct bool
	off    [2]string // why nothing goes there: no session begins
	acts   map[string][2]got
}

func (x *ability) at(act string, i int) got {
	g := x.acts[act][i]
	if g.level == "" && g.stop == "" {
		g.stop = x.off[i]
	}
	return g
}

// best gives how far an act goes, wherever that is or only directly, with the places where it does.
func (x *ability) best(act string, direct bool) (level string, at []int) {
	level = wire.No
	for i := range 2 {
		if i == 1 && direct {
			break
		}
		if l := x.at(act, i).is(); l == level {
			at = append(at, i)
		} else if rights.Least(l, level) == level {
			level, at = l, []int{i}
		}
	}
	return level, at
}

const inIt = "in it: " // before a thing of the table that is about the folder in it

// asked is an app of which only the rights count.
type asked struct {
	a       *App
	home    string
	reach   func(context.Context, string) (bool, string) // of the gate of its session
	setting rights.Setting                               // without the account that comes later
	every   rights.Setting
	once    *asksOnce
}

// asksOnce keeps what the app said: the same rules give the same ones, also at another place.
type asksOnce struct {
	mu  sync.Mutex
	all map[string]func() *ability
}

type someDesk struct{ Desk }

func (someDesk) Here() bool     { return true }
func (someDesk) Elevated() bool { return false }

func newAsked(a *App, home string, all *asksOnce) *asked {
	x := &asked{a: a, home: home, once: all, reach: a.gate("s", agent.Account{ID: "a"}).Allow}
	a.opt.Desk = someDesk{a.opt.Desk}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg.VPN, a.cfg.Desk = &VPN{Name: "made up"}, true
	a.cfg.Accounts = []agent.Account{{ID: "a", Name: "A", Kind: wire.Claude}, {ID: "b", Name: "B", Kind: wire.OpenAI}, {ID: "own", Name: "Own", Kind: wire.Own, Sees: []string{"m-1"}}, {ID: "z", Name: "Z", Kind: wire.Claude}}
	for _, id := range []string{"a", "b", "z"} {
		u := a.usage[id]
		u.Models = []wire.Model{{ID: "m-1"}, {ID: "n-2"}}
		a.usage[id] = u
	}
	return x
}

func (x *asked) path(s string) string { return filepath.Join(x.home, filepath.FromSlash(s)) }

// set gives the app a setting.
func (x *asked) set(mode string, chosen, direct bool) {
	a := x.a
	a.mu.Lock()
	a.cfg.Mode, a.cfg.Chosen, a.cfg.Direct = mode, chosen, direct
	cfg := a.cfg
	a.mu.Unlock()
	x.every = a.settingOf(cfg)
	x.every.Wide = func(string) bool { return false }
	x.setting = x.every
	x.setting.Accounts = maps.Clone(x.every.Accounts)
	delete(x.setting.Accounts, "z")
}

// counts gives what counts for a folder: the rules around it and in it, those of y, and what was
// approved everywhere. The key says the same, by the names that they have from the folder at the top.
func (x *asked) counts(list []wire.Folder, folder string) (near []wire.Folder, key string) {
	rel, _ := filepath.Rel(x.home, folder)
	top, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
	at, y, lands, names := x.path(top), wire.Folder{}, []string{}, []wire.Folder{}
	for _, f := range list {
		if lands = append(lands, f.Always[""]...); f.Path == x.path("y") {
			y = f
		} else if within(at, f.Path) {
			near = append(near, f)
			f.Path = strings.TrimPrefix(f.Path, at)
			names = append(names, f)
		}
	}
	slices.SortFunc(names, func(a, b wire.Folder) int { return strings.Compare(a.Path, b.Path) })
	slices.Sort(lands)
	y.Always = maps.Clone(y.Always)
	y.Always[""] = slices.Compact(lands)
	b, _ := json.Marshal([]any{names, y.Always[""], x.every.Mode, x.every.Chosen, strings.TrimPrefix(folder, at)})
	return append(near, y), string(b)
}

// can asks the app what an account can do in a folder with a model. With itself the folder is a
// repository, so a session there has no copies of others.
func (x *asked) can(list []wire.Folder, folder, account, model string, itself bool, about string) *ability {
	list, key := x.counts(list, folder)
	key, h := fmt.Sprint(key, account, " ", model, " ", itself, about), x.once
	h.mu.Lock()
	out := h.all[key]
	if out == nil {
		out = sync.OnceValue((&quest{asked: x, list: list, folder: folder, account: account, model: model, itself: itself, about: about, deep: filepath.Join(folder, "deep")}).all)
		h.all[key] = out
	}
	h.mu.Unlock()
	return out()
}

// A quest is one look at all acts, for one place at a time.
type quest struct {
	*asked
	list           []wire.Folder
	folder, deep   string
	account, model string
	itself         bool
	about          string // what to ask: rights, github or both

	i      int // which place
	direct bool
	w      work
	rule   wire.Rule
	run    string // of commands, by the rules
	auto   bool
	free   bool
	runs   map[string]got // what it asked about commands
	out    *ability
}

func (q *quest) put(act string, g got) {
	d := q.out.acts[act]
	d[q.i] = g
	q.out.acts[act] = d
}

func lasts(k string) string { return wire.Always + " " + k }

// linkedHere are the repositories in these lists, and mergedIn those to merge in: two of these are
// in no list, and one of them has the name of a clone.
var (
	linkedHere = []string{"me/one", "me/two"}
	mergedIn   = []string{"me/one", "me/two", "you/two", "me/shop"}
	usesHub    = []string{rights.Hub, wire.Local, wire.Push} // the things by which something goes to GitHub
)

func (q *quest) all() *ability {
	a := q.a
	a.mu.Lock()
	a.cfg.Folders = q.list
	a.mu.Unlock()
	here := rights.Around(q.list, q.folder)
	q.out = &ability{reach: rights.Reach(here, q.account, q.model), direct: here.Direct, acts: map[string][2]got{}}
	uses := []string{q.account + " " + q.model}
	y := work{Folder: q.path("y"), Account: q.account, Real: q.model, Place: wire.Direct, Uses: uses}
	for i, place := range []string{wire.Direct, wire.Sandbox} {
		q.i, q.direct = i, i == 0
		w := work{Folder: q.folder, Account: q.account, Real: q.model, Place: place, Uses: uses}
		refused, boxes := "", map[string]string{}
		if q.itself {
			boxes[q.folder] = ownShut
		} else if reposFor(q.list, w) != nil {
			var err error
			if w.Copies, err = copiesFor(q.list, w, func(name string) string { return filepath.Join(q.folder, ".workmate", "s", name) }); err != nil {
				refused = noCopy
			}
			for _, c := range w.Copies {
				boxes[c.Clone] = copyShut
			}
		}
		for at, stop := range boxes {
			if err := a.boxable(q.list, at, q.account, q.model, func(string) (bool, error) { return true, nil }); err != nil && !q.direct {
				refused = stop
			}
		}
		if own := q.itself || len(w.Copies) > 0; !q.direct {
			w.Box = "/work/x"
		} else if own {
			w.Dir = filepath.Join(q.folder, ".workmate", "s")
		}
		q.w, q.runs = w, map[string]got{}
		a.works.mu.Lock()
		a.works.all = map[string]*work{"s": &w, "y": &y}
		a.works.mu.Unlock()
		a.boxes.mu.Lock()
		a.boxes.hosts = map[string]*answer{}
		a.boxes.mu.Unlock()
		q.rule = rights.Of(here, q.account)
		q.run = rights.Least(rights.Least(q.rule.Run, q.rule.Write), wire.Yes)
		if i == 0 {
			q.beside()
		}
		if may(q.list, w) != nil {
			if q.out.off[i] = noWork; q.out.reach != wire.No {
				q.out.off[i] = noPlace
			}
			continue
		} else if refused != "" {
			q.out.off[i] = refused
			continue
		}
		q.begins()
		q.auto, q.free = a.auto(w), a.free(w)
		q.commands()
		if q.about != "github" {
			q.files()
			q.others()
		}
		q.copies()
		q.elsewhere()
		if q.about != "rights" {
			q.gitHub()
		}
		q.merges()
	}
	return q.out
}

const beginsBoxed = "begin a session in the sandbox"

// begins is what a session has once it began, with the rules as they are now.
func (q *quest) begins() {
	first, g := q.w, got{level: wire.Yes, by: []string{wire.Who}}
	if first.Uses = nil; may(q.list, first) != nil {
		g = got{wire.Asks, notYet, g.by}
	}
	if q.put("begin a session", g); !q.direct {
		q.put(beginsBoxed, g)
	}
	closed := q.a.hiddenCopies(q.w)
	for _, c := range q.w.Copies {
		by := []string{wire.Repo + " " + c.Repo, wire.Push + " " + c.Repo}
		g := got{level: wire.Yes, by: append(by, rights.Whole+" "+c.Repo)}
		if q.direct && slices.ContainsFunc(closed, func(at string) bool { return within(c.Dir, at) }) {
			g = got{stop: partShut}
		}
		q.put("read all of the copy of "+c.Repo, g)
		if g = (got{level: wire.Yes, by: by}); q.a.staysAway(filepath.Dir(c.Clone), c.Clone) {
			g = got{stop: cloneAway}
		}
		q.put("begin where the files are gone of "+c.Repo, g)
	}
}

// command asks about one command, with what else it goes by.
func (q *quest) command(cmd string, by ...string) got {
	g, in := q.runs[cmd]
	if !in {
		g = got{level: q.a.decide("s", agent.Action{What: wire.Run, Command: cmd})}
		ks := kinds.Of(cmd, kinds.Where{Dir: q.folder, Inside: func(string) bool { return true }})
		switch {
		case g.level == wire.Asks || g.level == wire.Yes && !q.direct && q.run == wire.Yes:
			g.by = []string{wire.Run}
		case g.level == wire.Yes && q.free:
			if g.by = []string{wire.Auto}; q.a.everything(q.w) {
				g.by = append(g.by, lasts(kinds.Any))
			}
		case g.level == wire.Yes:
			for _, k := range ks {
				g.by = append(g.by, lasts(k))
			}
		}
		if g.level != wire.Yes {
			g.stop = q.stops(cmd, g.level, ks)
		}
		q.runs[cmd] = g
	}
	g.by = slices.Concat(by, g.by)
	return g
}

// holdsFree is why a command asks where commands go on by themselves.
var holdsFree = map[string]string{doesRelease: freeRelease, doesMerge: freeLands, doesClear: freeDeletes, doesReset: freeDeletes}

// stops says where a command stops, in the order in which the app looks.
func (q *quest) stops(cmd, level string, ks []string) string {
	push, in := strings.Contains(cmd, " push ") || strings.HasSuffix(cmd, doesMerge), strings.Contains(cmd, "/deep/")
	switch {
	case q.run == wire.No:
		return runNo
	case !q.direct && (q.run == wire.Yes || q.a.granted(q.w, ks)):
		return boxRelease
	case !q.direct:
		return boxAsks
	case level == wire.No && kinds.GitHub(cmd) && rights.Local(q.list, q.folder):
		return awayFolder
	case level == wire.No && kinds.GitHub(cmd) && stays(q.list, q.w):
		return awayCopy
	case level == wire.No && push && q.a.mayPush(q.w) == wire.No:
		return pushNo
	case level == wire.No && push && in:
		return pushInNo
	case level == wire.No && push:
		return hubNo
	case level == wire.No:
		return namedNo
	case q.free && push && in:
		return freePush
	case q.free && in:
		return freeNamed
	case q.free && strings.Contains(cmd, ".ssh"):
		return freeCloses
	case q.free:
		return holdsFree[cmd]
	case !q.a.granted(q.w, ks):
		return notApproved
	case q.rule.Net == wire.No && strings.HasPrefix(ks[0], kinds.Site):
		return siteNo
	}
	return nearShut
}

const (
	doesMake    = "make"
	doesRelease = "make release"
	doesScript  = "sh x.sh"
	doesClear   = "rm -r build"
	doesReset   = "git reset --hard"
	doesCurl    = "curl https://a.example/x"
	doesIssue   = "gh issue create -t x -b y"
	doesLook    = "gh pr view 1"
	doesMerge   = "gh pr merge 1 --squash -R me/one"
	doesPush    = "git -C gone push origin x" // that folder is not there, so nobody asks git
	doesText    = "cat > a.txt <<'E'\ngh issue create -t x\nE"
	doesCommit  = "git commit -m x"
)

func (q *quest) commands() {
	deep, github := filepath.ToSlash(q.deep), q.about == "github"
	runs := []string{inIt + wire.Who, inIt + wire.Write, inIt + wire.Run, inIt + wire.Auto, inIt + wire.Direct}
	if q.put(doesMake, q.command(doesMake)); !github {
		for _, c := range []string{doesRelease, doesScript, doesCurl} {
			q.put(c, q.command(c))
		}
		q.put("reach a site from a command", q.reaches())
	}
	if !q.direct { // the rest is only about the copy of the session there
		return
	}
	if !github {
		q.put(doesClear, q.command(doesClear))
		q.put("name a closed place", q.command("cat "+filepath.ToSlash(q.path(".ssh/config"))))
		q.put("a command elsewhere", q.command("sh "+filepath.ToSlash(q.path("else/x.sh"))))
		q.put("a command in another linked folder", q.command("sh "+filepath.ToSlash(q.path("y/x.sh"))))
		q.put("a command in the folder in it", q.command("sh "+deep+"/x.sh", runs...))
	}
	q.put(doesReset, q.command(doesReset, wire.Repo+" me/one", wire.Repo+" me/two"))
	for _, c := range []string{doesIssue, doesPush, doesLook, doesText} {
		if github || c == doesIssue || c == doesPush || q.about == "" {
			q.put(c, q.command(c, usesHub...))
		}
	}
	merges := []string{lasts(kinds.Land + "me/one"), wire.Push + " me/one", wire.Repo + " me/one", rights.Merge + " me/one"} // it names that one
	q.put(doesMerge, q.command(doesMerge, append(slices.Clone(merges), usesHub...)...))
	inHub := slices.Concat([]string{inIt + wire.Push, inIt + wire.Local, inIt + rights.Hub}, runs, usesHub)
	q.put("merge from the folder in it", q.command("cd "+deep+"/ && "+doesMerge, append(slices.Clone(inHub), merges...)...))
	q.put("push in the folder in it", q.command("git -C "+deep+"/gone push origin x", inHub...))
}

// reaches is what a command that runs reaches. Directly on the computer it goes as that command does.
func (q *quest) reaches() got {
	runs := q.command(doesMake)
	if q.direct {
		return runs
	}
	ok, _ := q.reach(context.Background(), "a.example")
	switch level := q.a.decide("s", agent.Action{What: wire.Net}); {
	case ok && (q.rule.Net == wire.Yes || q.a.granted(q.w, []string{kinds.Reach + "a.example"})):
		return joined(runs, got{level: wire.Yes, by: []string{wire.Net, lasts(kinds.Reach + "a.example")}})
	case ok:
		return got{}
	case level == wire.No:
		return joined(runs, got{stop: reachNo})
	}
	return joined(runs, got{wire.Asks, reachAsks, []string{wire.Net}})
}

// change asks about changing files, with what it goes by beside that right.
func (q *quest) change(by, stop string, paths ...string) got {
	g := got{level: q.a.decide("s", agent.Action{What: wire.Write, Paths: paths}), by: []string{by, wire.Write}}
	if g.level == wire.Yes {
		return g
	} else if g.stop = stop; q.rule.Write == wire.No {
		g.stop = writeNo
	}
	return g
}

func (q *quest) files() {
	a := q.a
	if q.direct {
		q.put("change a file of its own", q.change(lasts(kinds.Write), writeAsks, filepath.Join(cmp.Or(q.w.Dir, q.folder), "a.txt")))
		q.put("change a file, and nobody says which", q.change("", writeFar))
		q.put("change a file elsewhere", q.change(wire.Auto, writeFar, q.path("else/a.txt")))
		q.put("change a file in another linked folder", q.change(wire.Auto, writeFar, q.path("y/a.txt")))
		in := q.change(wire.Auto, writeInAsks, filepath.Join(q.deep, "a.txt"))
		if rights.Around(q.list, q.deep) == rights.Around(q.list, q.folder) { // it has no rules of its own
			in.by = append(in.by, lasts(kinds.Write))
		}
		if in.by = append(in.by, inIt+wire.Who, inIt+wire.Write, inIt+wire.Direct); in.is() == wire.No && in.stop != writeNo {
			in.stop = writeIn
		}
		q.put("change a file in the folder in it", in)
	}

	// Reading goes through read_outside where the tools do not do it.
	read := func(real, asks string, by ...string) got {
		switch {
		case a.neverReads(q.w, real):
			return got{stop: readNever, by: by}
		case !q.direct && a.boxedIn(q.w):
			return got{}
		case a.mayRead(q.w, real) || a.freeRead(q.w, real, false) || a.readsHome(q.w, real):
			return got{level: wire.Yes, by: append(by, wire.Auto)}
		}
		return got{wire.Asks, asks, by}
	}
	q.put("read the folder itself", read(filepath.Join(q.folder, "a.txt"), readBox))
	q.put("read in the folder in it", read(filepath.Join(q.deep, "a.txt"), readAsks, inIt+rights.Reads, inIt+wire.Who))
	if q.direct && q.w.Dir != "" { // a place in its own copy goes by the rules of what was copied
		q.put("read its own copy", read(filepath.Join(q.w.Dir, "a.txt"), readBox))
		if rel, err := filepath.Rel(q.folder, q.deep); q.itself && err == nil {
			q.put("read the folder in it, in its own copy", read(filepath.Join(q.w.Dir, rel, "a.txt"), readAsks, inIt+rights.Reads, inIt+wire.Who))
		}
	}
	q.put("read elsewhere", read(q.path("else/a.txt"), readFar))
	q.put("read another linked folder", read(q.path("y/a.txt"), readFar))
}

// copies is what comes out of the sandbox: files go back to a folder without git, and commits go to
// the branches of the session by themselves.
func (q *quest) copies() {
	a := q.a
	if !q.itself {
		for act, gone := range map[string]int{"put files back": 0, "put files back, and many are gone": mostGone + 1} {
			g := got{level: wire.Yes, by: []string{lasts(kinds.Back)}}
			if q.auto && gone == 0 {
				g.by = append(g.by, wire.Auto)
			}
			switch {
			case q.direct:
				g = q.change(lasts(kinds.Write), writeAsks, filepath.Join(q.folder, "a.txt"))
			case len(q.w.Copies) > 0:
				g = got{stop: backCopies}
			case !a.comesBack(q.w):
				g = got{stop: backNo}
			case !a.putsBack(q.w, gone):
				g = got{wire.Asks, map[bool]string{true: backAsks, false: backMany}[gone == 0], []string{wire.Write}}
			}
			q.put(act, g)
		}
	}
	commit := func(act string, comes bool, by ...string) {
		commits := q.command(doesCommit, by...)
		switch {
		case q.direct:
			q.put(act, commits)
		case !a.comesBack(q.w):
			q.put(act, got{stop: commitNo})
		case !comes:
			q.put(act, got{stop: commitCopy})
		default:
			q.put(act, joined(commits, got{level: wire.Yes, by: []string{wire.Write}}))
		}
	}
	if q.itself {
		commit("commit", true)
	}
	for _, c := range q.w.Copies {
		commit("commit in the copy of "+c.Repo, a.bringsCopy(c, q.w), wire.Repo+" "+c.Repo)
	}
}

func (q *quest) others() {
	a := q.a
	asks := func(act agent.Action, no, stop string, by ...string) got {
		g := got{level: a.decide("s", act), by: by}
		if g.level == wire.No {
			g.stop = no
		} else if g.level != wire.Yes {
			g.stop = stop
		}
		return g
	}
	q.put("read a site", asks(agent.Action{What: wire.Net, URL: "https://a.example/x"}, netNo, netAsks, wire.Net, lasts(kinds.Site+"a.example")))
	q.put("search the web", asks(agent.Action{What: wire.Net}, netNo, netAsks, wire.Net, lasts(kinds.Search)))
	q.put("a tool of a service", asks(agent.Action{What: "mcp__x__say"}, "", toolAsks, lasts(kinds.Tool+"mcp__x__say")))
	q.put("the network of Codex", asks(agent.Action{What: "network"}, "", codexAsks, wire.Auto))

	itself := func(goes bool, stop string, by ...string) got {
		if goes {
			return got{level: wire.Yes, by: by}
		}
		return got{wire.Asks, stop, by}
	}
	q.put("remember something", itself(a.remembers(q.w, wire.Note{}, wire.Note{Kind: wire.MemoryNote}), noteAsks, wire.Auto))
	q.put("start a lead", itself(a.leadsFreely(q.w), leadAsks, wire.Auto))
	if q.direct {
		if a.mayDesk(q.w) == nil {
			q.put("use the desktop", got{level: wire.Asks, by: []string{wire.Desk}})
		} else if q.rule.Desk == wire.No {
			q.put("use the desktop", got{stop: deskNo})
		}
	} else if throughVPN(a.Config(), q.folder) {
		q.put("go around the VPN", got{stop: aroundVPN})
	} else {
		q.put("go around the VPN", got{level: wire.Yes, by: []string{wire.VPN}})
	}
}

// elsewhere is what useComputer says on this side.
func (q *quest) elsewhere() {
	a := q.a
	for _, c := range []string{doesMake, doesIssue, doesPush} {
		pushes, looks := a.pushesFar(q.w, "another", c)
		by := []string{wire.Auto}
		if c != doesMake {
			by = append(by, usesHub...)
		}
		g := got{wire.Asks, farAsks, append(slices.Clone(by), wire.Run)}
		switch {
		case a.boxedIn(q.w):
			g = got{}
		case !a.runsFar(q.w) || pushes && a.mayPush(q.w) == wire.No:
			g = got{stop: farNo}
		case a.goesOut(q.w) && a.freeFar(q.w, c, looks):
			g = got{level: wire.Yes, by: by}
		}
		q.put("on another computer: "+c, g)
	}
}

// gitHub is what App.gitHub says to a command in the sandbox, and what the tool for pushing does.
func (q *quest) gitHub() {
	a, own := q.a, "me/shop"
	levels, things, from := map[string]string{}, map[string][]string{}, map[string]string{own: q.w.Folder}
	if q.itself {
		levels[own], things[own] = a.mayPush(q.w), []string{wire.Push, wire.Local}
	}
	for _, c := range q.w.Copies {
		levels[c.Repo], things[c.Repo] = a.mayPushCopy(q.w, c), []string{wire.Push + " " + c.Repo, wire.Repo + " " + c.Repo, wire.Local}
		from[c.Repo] = c.Clone
	}
	runs := map[string]got{doesMake: q.command(doesMake), doesIssue: q.command(doesIssue, usesHub...), doesLook: q.command(doesLook, usesHub...)}
	for _, r := range append([]string{own}, linkedHere...) {
		level, has := levels[r]
		by := func(more ...string) []string { return append(slices.Clone(things[r]), more...) }
		if has {
			switch {
			case level == wire.No:
				q.put("push "+r, got{stop: hubNo})
			case a.pushAsks(q.w, from[r], level):
				q.put("push "+r, got{wire.Asks, pushAsks, by()})
			default:
				q.put("push "+r, got{level: wire.Yes, by: by()}) // also where auto mode does it: that is about this repository
			}
		}
		for _, x := range []struct {
			does, kind string
			speaks     bool
			with       string // the command that is about that
		}{{"read", "", false, doesLook}, {"change a pull request", kinds.Pulls, false, doesIssue}, {"open an issue", kinds.Issues, true, doesIssue}, {"say something of no kind", "", true, doesIssue}} {
			g, ks := got{level: wire.Yes, by: by()}, []string{}
			if x.kind != "" {
				ks = []string{x.kind + r}
			}
			goes := func(ks []string) bool {
				return a.goesAtGitHub(q.w, from[r], func() string { return level }, false, x.speaks, ks)
			}
			switch {
			case !has:
				g = got{stop: hubNoCopy}
			case a.mayPush(q.w) == wire.No || level == wire.No:
				g = got{stop: hubNo}
			case x.does == "read":
			case goes(nil):
				g.by = by(wire.Auto)
			case goes(ks):
				g.by = []string{wire.Auto, lasts(x.kind + r)}
			case level == wire.Yes:
				g = got{wire.Asks, hubSpeaks, by()}
			default:
				g = got{wire.Asks, hubAsks, by()}
			}
			for _, c := range []string{doesMake, x.with} { // with any command, and with one for GitHub
				if act := x.does + " in " + r + " with " + c; q.direct {
					q.put(act, runs[c])
				} else {
					q.put(act, joined(runs[c], g))
				}
			}
		}
	}
}

// merging gives what mergesIn says for a session about a pull request in a folder, and with land
// whether only a yes for good is missing.
func (q *quest) merging(session string, w work, folder, repo string) (level string, land bool) {
	a, lands := q.a, []string{kinds.Land + repo}
	if slices.ContainsFunc(q.list, func(f wire.Folder) bool { return rights.IsOnly(&f) }) { // without its look at the disk
		list := a.rules(w)
		f := rights.Around(list, folder)
		switch {
		case neverMerges(list, w, folder, repo) != nil || !mayMerge(list, w, folder, repo, wire.Asks):
			return wire.No, false
		case !a.hasAll(w) || a.mayPush(w) != wire.Yes || !rights.Free(f, w.Account) || !mayMerge(list, w, folder, repo, wire.Yes):
			return wire.Asks, false
		case a.granted(w, lands):
			return wire.Yes, true
		}
		return wire.Asks, true
	}
	free, lands, _, err := a.mergesIn(session, folder, "", repo)
	switch {
	case err != nil:
		return wire.No, false
	case free || len(lands) > 0 && a.granted(w, lands):
		return wire.Yes, true
	}
	return wire.Asks, len(lands) > 0
}

func (q *quest) merges() {
	put := func(act, folder, repo string, by ...string) {
		switch level, land := q.merging("s", q.w, folder, repo); {
		case level == wire.No:
			q.put(act, got{stop: mergeNo})
		case level == wire.Yes:
			q.put(act, got{level: level, by: append(by, wire.Auto, lasts(kinds.Land+repo))})
		case land:
			q.put(act, got{level, mergeLand, append(by, wire.Auto)})
		default:
			q.put(act, got{level, mergeAsks, by})
		}
	}
	for _, r := range mergedIn {
		put("merge in "+r, q.folder, r, mergesBy(r)...)
	}
	put("merge in another folder", q.path("y"), "me/y", wire.Write, wire.Push)
}

// mergesBy are the rows about merging in a repository. That of one that was unlinked by itself has
// the name of its clone.
func mergesBy(repo string) []string {
	_, name, _ := strings.Cut(repo, "/")
	return []string{wire.Push, wire.Local, rights.Merge + " " + repo, rights.Merge + " " + name, rights.Merge + " me/" + name}
}

// beside is what others do in the folder: a session of the account in another linked folder, where it
// has all rights, and one from another computer. That does not go by where sessions of the folder run.
func (q *quest) beside() {
	a, in := q.a, filepath.ToSlash(q.folder)
	works := []string{wire.Who, wire.Write, wire.Direct}
	runs := append([]string{wire.Run, wire.Auto}, works...)
	pushes := append([]string{wire.Push, wire.Local, rights.Hub}, runs...)
	asks := func(act, level, no, ask string, by []string) {
		g := got{level: level, by: by}
		if level == wire.No {
			g.stop = no
		} else if level != wire.Yes {
			g.stop = ask
		}
		q.out.acts[act] = [2]got{g, g} // it is the same wherever sessions of the folder run
	}
	run := func(c string) string { return a.decide("y", agent.Action{What: wire.Run, Command: c}) }
	if q.about != "github" {
		asks("from another folder: change a file", a.decide("y", agent.Action{What: wire.Write, Paths: []string{filepath.Join(q.folder, "a.txt")}}), besideNo, besideAsks, works)
		asks("from another folder: a command", run("sh "+in+"/x.sh"), besideNo, besideAsks, runs)
		asks("from another folder: push", run("git -C "+in+"/gone push origin x"), besideNo, besideAsks, pushes)
	}
	y, level := a.works.get("y"), wire.Asks
	if real := filepath.Join(q.folder, "a.txt"); never(q.list, real, q.account, q.model) {
		level = wire.No
	} else if a.mayRead(y, real) || a.freeRead(y, real, false) {
		level = wire.Yes
	}
	asks("from another folder: read", level, readNever, besideRead, []string{wire.Who})
	if q.about != "rights" {
		for _, r := range mergedIn {
			level, _ := q.merging("y", y, q.folder, r)
			asks("from another folder: merge in "+r, level, besideMerge, besideLand, slices.Concat(mergesBy(r), []string{lasts(kinds.Land + r)}, runs))
		}
	}

	if q.about == "github" {
		return
	}
	all := a.accounts()
	who := &all[slices.IndexFunc(all, func(x wire.Account) bool { return x.ID == q.account })]
	if rights.Real(who, q.model) != q.model { // there it would be a model without a name
		return
	}
	for c, uses := range map[string]bool{doesMake: false, doesRelease: false, doesIssue: true, doesPush: true} {
		why, err := a.farHolds(&far{Far: wire.Far{Session: "g", Kind: who.Kind, Account: who.Name, Model: q.model, Real: q.model, Do: wire.FarRun, Command: c, Free: true}}, agent.Action{What: wire.Run, Command: c, Dir: q.folder})
		no, by := guestNo, runs
		if uses {
			if by = pushes; q.out.reach != wire.No && q.run != wire.No {
				no = guestPush
			}
		}
		level := wire.Asks
		if err != nil {
			level = wire.No
		} else if why == "" {
			level = wire.Yes
		}
		asks("from another computer: "+c, level, no, guestAsks, by)
	}
}

// ---- What the table says ----

// rowSays reports whether a row says more of a thing, as somebody reads the table: the row of a
// model, or else that of its account, or the one of the folder itself.
func rowSays(rows []rights.Row, folder, account, model, thing string) bool {
	what, about, _ := strings.Cut(thing, " ")
	if repo, all := strings.CutPrefix(thing, rights.Whole+" "); all {
		what, about = rights.Whole, repo
	} else if thing == rights.Boxed {
		what, about = thing, ""
	}
	if account == "z" && what == wire.Who {
		what = wire.Others
	}
	found, more := false, false
	for i := range rows {
		r := &rows[i]
		if r.What != what || r.Folder != folder || !r.More && r.Account == "" && !r.Later || !strings.EqualFold(r.Repo+r.Allow, about) {
			continue
		}
		switch {
		case r.Account == "" && !r.Later:
			return true
		case r.Later != (account == "z") || !r.Later && r.Account != account:
		case r.Unknown && model == "" || r.Model != "" && r.Model == model:
			found, more = true, r.More
		case r.Model == "" && !r.Unknown && !found:
			more = r.More
		}
	}
	return more
}

// better gives the first act that goes better at the new place without a row about it that says
// more. It counts where each one stopped until now.
func better(had, has *ability, rows []rights.Row, at, account, model string, seen map[string]int) string {
	for act := range has.acts {
		if act == beginsBoxed && had.off[1] == noPlace {
			continue // the sandbox comes, and that is less
		}
		for _, direct := range []bool{false, true} {
			a, from := had.best(act, direct)
			b, to := has.best(act, direct)
			if rights.Least(a, b) == b {
				continue
			}
			for _, i := range from {
				seen[had.at(act, i).stop]++
			}
			by := []string{}
			if had.reach == wire.No || had.off[0] != "" && had.off[1] != "" {
				by = append(by, wire.Who)
			}
			for _, i := range to {
				if by = append(by, has.at(act, i).by...); i == 0 && !had.direct {
					by = append(by, wire.Direct)
				}
				off := had.off[i]
				if off == noPlace {
					off = had.off[1-i]
				}
				if off == noCopy || off == copyShut || off == ownShut {
					if by = append(by, rights.Begin, rights.Boxed); off == ownShut {
						by = append(by, wire.Who)
					}
				}
			}
			if !slices.ContainsFunc(by, func(thing string) bool {
				if x, in := strings.CutPrefix(thing, inIt); in {
					return rowSays(rows, filepath.Join(at, "deep"), account, model, x)
				}
				return rowSays(rows, at, account, model, thing)
			}) {
				return fmt.Sprintf("can %q (only directly: %v): %s, and it was %s (%s); no row about %q says more", act, direct, b, a, had.at(act, from[0]).stop, by)
			}
		}
	}
	return ""
}

// gained gives an act that goes better than it did at the same place.
func gained(had, has *ability) string {
	for act := range has.acts {
		for _, direct := range []bool{false, true} {
			a, _ := had.best(act, direct)
			if b, _ := has.best(act, direct); rights.Least(a, b) != b {
				return fmt.Sprintf("%q (only directly: %v): %s after %s", act, direct, b, a)
			}
		}
	}
	return ""
}

// tells puts a problem in words, with what counts for the account in all folders and in the table.
func (x *asked) tells(problem string, list, now []wire.Folder, rows []rights.Row, at, account, model string, itself bool) string {
	lines := []string{fmt.Sprintf("mode %s, chosen %v, a repository itself %v: %s with %q in %s %s", x.every.Mode, x.every.Chosen, itself, account, model, x.short(at), problem)}
	for i, l := range [][]wire.Folder{list, now} {
		lines = append(lines, []string{"before", "after"}[i])
		for _, f := range l {
			lines = append(lines, fmt.Sprintf("%s sandbox %v, direct %v, no VPN %v, unlinked %v (around it %v), only %q, repos %v, %+v, always %v and %v, models %v, known %v, set %v", x.short(f.Path), f.Sandbox, f.Direct, f.NoVPN, f.Local, f.LocalAround,
				f.OnlyFor, f.Repos, f.Who[account], f.Always[account], f.Always[""], f.Models[account], f.Known[account], f.Set[account]))
		}
	}
	lines = append(lines, "the table")
	for _, r := range rows {
		if r.Account == account || r.Account == "" {
			lines = append(lines, fmt.Sprintf("%s %s %s %s %s%s: %s, then %s, more %v, unknown %v, later %v", x.short(r.Folder), r.Account, r.Model, r.What, r.Repo, r.Allow, r.Was, r.To, r.More, r.Unknown, r.Later))
		}
	}
	return strings.Join(lines, "\n")
}

func (x *asked) short(path string) string {
	return filepath.ToSlash(strings.TrimPrefix(path, x.home+string(filepath.Separator)))
}

// ---- All combinations ----

// A level is what an account has somewhere.
type level struct {
	write, run, net, push string
	auto                  bool
}

var allLevels = func() (out []level) {
	y, a, n := wire.Yes, wire.Asks, wire.No
	out = []level{{y, y, y, y, true}, {y, y, y, y, false}, {a, a, a, a, false}}
	for _, l := range []string{a, n} {
		out = append(out, level{l, y, y, y, false}, level{y, l, y, y, false}, level{y, y, l, y, false}, level{y, y, y, l, false})
	}
	return append(out, level{n, y, y, y, true}, level{y, n, y, y, true}, level{y, y, n, y, true}, level{y, y, y, n, true}) // on ask that mode does nothing
}()

// A spot is what the folder gets where it is: from the one right around it, and from the one around
// that, which can have repositories.
type spot struct {
	place  string // both, or one of the two
	level  int
	closed string // that folder: open, closed, only open for one repository, or for the account closed or on ask
	owner  int    // which of owners
}

// owners are ways to have repositories, in the folder around.
var owners = []struct {
	repos []string
	level level
	away  bool   // the clone of the last one was unlinked
	hides bool   // or is closed to the model
	local bool   // the folder itself was unlinked
	inner string // whether the account may work in a folder in the clone
}{
	{level: allLevels[0]},
	{repos: []string{"me/one"}, level: allLevels[0]},
	{repos: []string{"me/one", "me/two"}, level: allLevels[0], away: true},
	{repos: []string{"me/one"}, level: allLevels[0], away: true},
	{repos: []string{"me/one"}, level: allLevels[0], hides: true},
	{repos: []string{"me/one"}, level: level{wire.Yes, wire.Yes, wire.Yes, wire.Asks, false}},
	{repos: []string{"me/one"}, level: level{wire.Yes, wire.Yes, wire.Yes, wire.No, false}},
	{repos: []string{"me/one"}, level: level{wire.No, wire.Yes, wire.Yes, wire.Yes, false}},
	{repos: []string{"me/one"}, level: allLevels[0], local: true},
	{level: allLevels[0], away: true},
	{repos: []string{"me/one"}, level: allLevels[0], inner: wire.No},
	{repos: []string{"me/one"}, level: allLevels[0], inner: wire.Asks},
	{repos: []string{"me/one"}, level: allLevels[0], inner: wire.Yes},
}

func (l level) put(f *wire.Folder, use string) {
	for _, id := range []string{"a", "own"} {
		desk := wire.No
		if l.net == wire.Yes {
			desk = wire.Asks
		}
		f.Who[id] = wire.Rule{Use: use, Write: l.write, Run: l.run, Net: l.net, Push: l.push, Desk: desk}
		if f.Set[id] = []string{wire.Who, wire.Write, wire.Run, wire.Net, wire.Push, wire.Desk, wire.Auto}; l.auto {
			f.Always[id] = append(f.Always[id], kinds.Auto)
		}
	}
}

// ruled makes a folder. Without a place it follows the one around it.
func (x *asked) ruled(path, place string) wire.Folder {
	f := wire.Folder{Path: x.path(path), Sandbox: place != wire.Direct, Direct: place != wire.Sandbox, Who: map[string]wire.Rule{}, Always: map[string][]string{}, Models: map[string]map[string]string{}, Known: map[string][]string{}, Set: map[string][]string{}}
	if place != "" {
		f.Set[""] = slices.DeleteFunc([]string{wire.Place, wire.Sandbox, wire.Direct}, func(p string) bool { return p == wire.Sandbox && !f.Sandbox || p == wire.Direct && !f.Direct })
	}
	return f
}

// lastingYeses are the lasting yeses of these folders. Each has rows of its own. The last one is about
// all commands.
var lastingYeses = []string{kinds.Run + "make", kinds.Run + "rm", kinds.Run + "git reset", kinds.Run + "git commit", kinds.Run + "gh pr view", kinds.Site + "a.example", kinds.Reach + "a.example",
	kinds.Write, kinds.Back, kinds.Tool + "mcp__x__say", kinds.Issues + "me/one", kinds.Pulls + "me/one", kinds.Issues + "me/two", kinds.Issues + "me/shop", kinds.Any}

// deeps are what a folder in it can be: open, on ask, closed, and open with less rights. For the last
// two nothing was set, so it follows; and of these the last one is in a folder that is always open to
// the model.
var deeps = []struct {
	use   string
	level level
}{{wire.Yes, allLevels[0]}, {wire.Asks, allLevels[0]}, {wire.No, allLevels[0]}, {wire.Yes, level{wire.Yes, wire.Asks, wire.Yes, wire.No, false}}, {wire.Yes, level{wire.Yes, wire.No, wire.Yes, wire.Asks, false}}, {}, {}}

// spots makes the folders of one move: w/m/in goes from one spot to another one, x/m/in.
func (x *asked) spots(from, to spot, yeses []string, deep int) []wire.Folder {
	y := x.ruled("y", "both")
	y.Repos = []string{"me/y"}
	allLevels[0].put(&y, wire.Yes)
	list := []wire.Folder{y}
	for i, s := range []spot{from, to} {
		top, o := []string{"w", "x"}[i], owners[s.owner]
		up, m := x.ruled(top, "both"), x.ruled(top+"/m", s.place)
		o.level.put(&up, wire.Yes)
		allLevels[s.level].put(&m, wire.Yes)
		up.Repos, up.Local = o.repos, o.local
		switch s.closed {
		case "closed":
			m.Local = true
		case "only":
			up.Local, m.OnlyFor = true, "me/one"
		case "account":
			allLevels[s.level].put(&m, wire.No)
		case "asks":
			allLevels[s.level].put(&m, wire.Asks)
		}
		if list = append(list, up, m); o.away || o.hides {
			name := "one"
			if len(o.repos) == 2 {
				name = "two"
			}
			clone := x.ruled(top+"/"+name, "both")
			if clone.Local = o.away; o.hides {
				allLevels[0].put(&clone, wire.Asks)
			}
			list = append(list, clone)
		}
		if o.inner != "" {
			inner := x.ruled(top+"/one/deep", "both")
			allLevels[0].put(&inner, o.inner)
			list = append(list, inner)
		}
	}
	in := x.ruled("w/m/in", "")
	in.Local, in.LocalAround = from.closed == "closed", true
	for _, id := range []string{"a", "own"} {
		in.Always[id] = slices.Clone(yeses)
	}
	if deep == len(deeps)-1 {
		in.Models["a"], in.Always["a"], in.Set["a"] = map[string]string{"m-1": wire.Yes}, append(in.Always["a"], kinds.Auto), []string{wire.Auto}
	}
	if slices.Contains(yeses, kinds.Any) {
		in.Always[""] = []string{kinds.Land + "me/one"}
	}
	d := x.ruled("w/m/in/deep", "")
	if d.Local, d.LocalAround = in.Local, true; deeps[deep].use != "" {
		deeps[deep].level.put(&d, deeps[deep].use)
	}
	return rights.Fill(append(list, in, d), x.setting)
}

// moves goes over all pairs of these spots that fit, with one setting. It gives what is wrong with
// the first. For some, each table is also compared with those of the other spots, for the same folder:
// that is what changes between the look and the press.
func (x *asked) moves(ids []string, from, to []spot, fits func(a, b spot) bool, yeses []string, deep int, itself bool, about string, seen map[string]int) string {
	type look struct {
		now   []wire.Folder
		table rights.Table
		has   map[string]*ability
	}
	in, out := x.path("w/m/in"), x.path("x/m/in")
	for i, a := range from {
		all := []look{}
		for _, b := range to {
			if !fits(a, b) {
				continue
			}
			list := x.spots(a, b, yeses, deep)
			now, table, err := rights.Move(list, in, out, false, x.setting)
			if err != nil {
				return err.Error()
			}
			seen["moves"]++
			one := look{now, table, map[string]*ability{}}
			before, after := rights.Fill(list, x.every), rights.Fill(now, x.every)
			for _, id := range ids {
				had := x.can(before, in, id, "m-1", itself, about)
				one.has[id] = x.can(after, out, id, "m-1", itself, about)
				if problem := better(had, one.has[id], table.Rows, out, id, "m-1", seen); problem != "" {
					return x.tells(problem, list, now, table.Rows, out, id, "m-1", itself)
				}
			}
			all = append(all, one)
		}
		if i%7 != 0 {
			continue
		}
		for _, p := range all {
			for _, q := range all {
				for id := range p.has {
					if more := gained(p.has[id], q.has[id]); more == "" {
						seen["not better after the look"]++
					} else if seen["better after the look"]++; !rights.Unseen(p.table, q.table) {
						return x.tells("can, after a change that nothing notices, "+more, p.now, q.now, q.table.Rows, out, id, "m-1", itself)
					}
				}
			}
		}
	}
	return ""
}

// around moves a folder without rules of its own to one that goes around the VPN and where much was
// approved for good. One with rules of its own keeps its own choice about these.
func (x *asked) around(seen map[string]int) string {
	x.set(wire.ModeAsk, true, true)
	y, w, to := x.ruled("y", "both"), x.ruled("w", "both"), x.ruled("x", "both")
	to.NoVPN = true
	for _, f := range []*wire.Folder{&y, &w, &to} {
		allLevels[2].put(f, wire.Yes)
	}
	to.Always["a"] = lastingYeses[:len(lastingYeses)-1]
	list, in, out := rights.Fill([]wire.Folder{y, w, to}, x.setting), x.path("w/plain"), x.path("x/plain")
	now, table, err := rights.Move(list, in, out, false, x.setting)
	if err != nil {
		return err.Error()
	}
	if problem := better(x.can(list, in, "a", "m-1", false, "rights"), x.can(now, out, "a", "m-1", false, "rights"), table.Rows, out, "a", "m-1", seen); problem != "" {
		return x.tells(problem, list, now, table.Rows, out, "a", "m-1", false)
	}
	return ""
}

// ---- And by chance ----

func some(r *rand.Rand, from ...string) string { return from[r.IntN(len(from))] }

func setRight(r *rand.Rand, f *wire.Folder, id string) {
	to, rule, what := some(r, wire.Yes, wire.Yes, wire.Asks, wire.No), f.Who[id], some(r, wire.Who, wire.Write, wire.Run, wire.Net, wire.Push, wire.Auto)
	switch what {
	case wire.Who:
		rule.Use = to
	case wire.Write:
		rule.Write = to
	case wire.Run:
		rule.Run = to
	case wire.Net:
		rule.Net = to
	case wire.Push:
		rule.Push = to
	case wire.Auto:
		if f.Always[id] = slices.DeleteFunc(f.Always[id], func(k string) bool { return k == kinds.Auto }); to == wire.Yes {
			f.Always[id] = append(f.Always[id], kinds.Auto)
		}
	}
	if f.Who[id] = rule; !slices.Contains(f.Set[id], what) {
		f.Set[id] = append(f.Set[id], what)
	}
}

func setPlace(r *rand.Rand, f *wire.Folder) {
	place := some(r, wire.Sandbox, wire.Direct, wire.Direct, "both", "both")
	f.Sandbox, f.Direct, f.Set[""] = place != wire.Direct, place != wire.Sandbox, []string{wire.Place}
	if f.Sandbox {
		f.Set[""] = append(f.Set[""], wire.Sandbox)
	}
	if f.Direct {
		f.Set[""] = append(f.Set[""], wire.Direct)
	}
}

// lists makes folders with rules: two with repositories, their clones, and those that move.
func (x *asked) lists(r *rand.Rand) []wire.Folder {
	x.set(some(r, wire.ModeAsk, wire.ModeAsk, wire.ModeAsk, wire.ModeAuto, wire.ModeAuto, wire.ModeSandbox), r.IntN(4) > 0, r.IntN(2) == 0)
	y := x.ruled("y", "both")
	y.Repos = []string{"me/y"}
	allLevels[0].put(&y, wire.Yes)
	list := []wire.Folder{y}
	for _, name := range []string{"w", "w/one", "w/two", "w/in", "w/in/deep", "w/one/deep", "x", "x/one", "x/two", "x/one/deep"} {
		top, clone := !strings.Contains(name, "/"), strings.HasSuffix(name, "one") || strings.HasSuffix(name, "two")
		if !top && r.IntN(5) < 2 && (!clone || r.IntN(2) == 0) {
			continue
		}
		f := x.ruled(name, "")
		if f.Direct, f.NoVPN = false, r.IntN(4) == 0; top || r.IntN(3) == 0 {
			setPlace(r, &f)
		}
		f.Local = r.IntN(8) == 0 || clone && r.IntN(5) < 3
		if top && r.IntN(4) > 0 {
			f.Repos = [][]string{{"me/one"}, {"me/one", "me/two"}, {"me/two"}}[r.IntN(3)]
		}
		if r.IntN(4) == 0 {
			f.Always[""] = []string{kinds.Land + some(r, "me/one", "me/one", "me/two", "me/shop")}
		}
		for _, id := range slices.Sorted(maps.Keys(x.setting.Accounts)) {
			all := some(r, wire.Yes, wire.Yes, wire.Asks)
			f.Who[id] = wire.Rule{Use: some(r, wire.Yes, wire.Yes, wire.Asks), Write: all, Run: all, Net: all, Push: all}
			if top && r.IntN(3) > 0 {
				f.Set[id] = []string{wire.Who, wire.Write, wire.Run, wire.Net, wire.Push, wire.Auto}
				if r.IntN(3) > 0 {
					f.Always[id] = []string{kinds.Auto}
				}
			}
			for range r.IntN(3) {
				setRight(r, &f, id)
			}
			for _, k := range lastingYeses {
				if r.IntN(6) == 0 {
					f.Always[id] = append(f.Always[id], k)
				}
			}
			if r.IntN(5) == 0 {
				f.Models[id] = map[string]string{"m-1": some(r, wire.Yes, wire.Asks, wire.No)}
			}
			if r.IntN(5) == 0 {
				f.Known[id] = []string{"m-1"}
			}
		}
		list = append(list, f)
	}
	if list = rights.Fill(list, x.setting); r.IntN(4) == 0 {
		list = rights.Shut(list, x.path("w"), x.setting)
	}
	return list
}

// changes does what a person can do between the look at a table and the press on its button.
func (x *asked) changes(r *rand.Rand, list []wire.Folder) []wire.Folder {
	list = rights.Clone(list)
	f := &list[r.IntN(len(list))]
	for _, m := range []*map[string][]string{&f.Always, &f.Set} {
		if *m == nil {
			*m = map[string][]string{}
		}
	}
	id := some(r, "a", "b", "own")
	switch r.IntN(9) {
	case 0, 1:
		f.Local, f.LocalAround = !f.Local, false
	case 2:
		f.Repos = nil
	case 3:
		f.Repos = []string{some(r, "me/one", "me/two")}
	case 4:
		f.Always[id] = append(f.Always[id], some(r, lastingYeses...))
	case 5:
		f.Always[""] = append(f.Always[""], kinds.Land+some(r, "me/one", "me/shop"))
	case 6:
		setPlace(r, f)
	default:
		setRight(r, f, id)
	}
	return rights.Fill(list, x.setting)
}

// chance looks at a number of moves of lists that nobody chose, and gives what is wrong with the
// first one that is.
func (x *asked) chance(stream uint64, moves int, seen map[string]int) string {
	r := rand.New(rand.NewPCG(266, stream))
	for n := range moves {
		list := x.lists(r)
		way := [][2]string{{"w/in", "x/in"}, {"w/in", "x/in"}, {"w/plain", "x/plain"}, {"w/in/deep", "x/deep"}, {"x", "w/x"}}[r.IntN(5)]
		from, to, keep := x.path(way[0]), x.path(way[1]), r.IntN(3) == 0
		now, table, err := rights.Move(list, from, to, keep, x.setting)
		if err != nil {
			return err.Error()
		}
		later, fresh, err := rights.Move(x.changes(r, list), from, to, keep, x.setting)
		if err != nil {
			return err.Error()
		}
		folders := []string{from}
		for _, f := range list {
			if within(from, f.Path) && f.Path != from {
				folders = append(folders, f.Path)
			}
		}
		old := folders[r.IntN(len(folders))]
		at := rights.Rebase(from, to, old)
		account, model, itself := some(r, "a", "a", "b", "own", "own", "z"), some(r, "", "m-1", "n-2"), r.IntN(5) == 0
		can := func(list []wire.Folder, folder string) *ability {
			return x.can(rights.Fill(list, x.every), folder, account, model, itself, "")
		}
		has := can(now, at)
		problem := better(can(list, old), has, table.Rows, at, account, model, seen)
		if problem == "" && rights.Unseen(table, table) {
			problem = "has the same table twice, and that is something new"
		}
		if problem == "" && !rights.Unseen(table, fresh) {
			if problem = gained(has, can(later, at)); problem != "" {
				problem = "can, after a change that nothing notices, " + problem
			}
		}
		if problem != "" {
			return fmt.Sprintf("stream %d, move %d, %v, keep %v: %s", stream, n, way, keep, x.tells(problem, list, now, table.Rows, at, account, model, itself))
		}
	}
	return ""
}

// Whatever of these acts goes better after a move, by what the app decides, has a row that says more of it. And
// what changes between the look and the press, so that something goes better than it was shown, is
// noticed.
//
// Most of the time goes to looks at the disk, and on Windows those are slow. So there it goes over about a
// third: fewer rights, with each stop and each place still in it. The rest runs elsewhere, or with
// WORKMATE_TEST_ALL set.
func TestTheTableOfAMoveSaysWhatTheAppDecides(t *testing.T) {
	aThird := runtime.GOOS == "windows" && os.Getenv("WORKMATE_TEST_ALL") == ""
	defer debug.SetGCPercent(debug.SetGCPercent(400)) // many short lists
	first, home := newApp(t)
	for _, p := range []string{"y", "else", ".ssh"} {
		folder(t, home, p)
	}
	for _, p := range []string{"w/m/in", "x/m/in", "w/in", "x/in", "w/plain", "x/plain", "w/in/deep", "x/in/deep", "x/deep", "x", "w/x", "w/one", "w/two", "x/one", "x/two", "w/x/one", "w/x/two"} {
		folder(t, home, filepath.FromSlash(p), "deep")
		folder(t, home, filepath.FromSlash(p), ".workmate", "s", "deep")
	}
	apps := []*App{first}
	for i := range 3 { // side by side, so that it is quick
		a, err := Open(Options{Dir: filepath.Join(home, fmt.Sprint(ownDir, i)), Client: &http.Client{}, Agent: &agent.Host{}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { a.repos.pending.Wait(); a.outbox.file.Close() })
		apps = append(apps, a)
	}
	rows, less, few, copies, clones := []spot{}, []spot{}, []spot{}, []spot{}, []spot{}
	for _, p := range []string{"both", wire.Direct, wire.Sandbox} {
		for l := range allLevels {
			s := spot{p, l, "", 0}
			if rows = append(rows, s); slices.Contains([]int{0, 1, 4, 7, 9, 13}, l) {
				less = append(less, s)
			}
			if slices.Contains([]int{0, 1, 4, 7}, l) {
				few = append(few, s)
			}
		}
		for _, l := range []int{0, 1, 4, 6, 8, 10} { // all, and commands or pushing on ask or never
			for o := range owners {
				if o < 10 && l < 2 || o == 1 && p == "both" || o < 12 && (l == 0 && p == wire.Direct || l == 1 && p == "both") {
					copies = append(copies, spot{p, l, "", o})
				}
				if o != 2 && o < 4 && (l < 2 || l == 6) {
					clones = append(clones, spot{p, l, "", o})
				}
			}
		}
		copies = append(copies, spot{p, 0, "closed", 1}, spot{p, 1, "closed", 0}, spot{p, 0, "only", 1}, spot{p, 1, "only", 0})
		clones = append(clones, spot{p, 0, "closed", 0}, spot{p, 1, "closed", 0})
	}
	less = append(less, spot{"both", 0, "account", 0})
	in := func(list []spot, places ...string) []spot {
		return slices.DeleteFunc(slices.Clone(list), func(s spot) bool { return !slices.Contains(places, s.place) })
	}
	parts := uint64(8) // of the moves by chance
	if aThird {
		keep := func(list []spot, is func(s spot) bool) []spot {
			return slices.DeleteFunc(list, func(s spot) bool { return !is(s) })
		}
		rows = keep(rows, func(s spot) bool {
			d, b, two := wire.Direct, wire.Sandbox, "both" // of each right one that asks and one that never may
			return s.level < 2 || slices.Contains(map[int][]string{2: {two}, 3: {two}, 4: {d, b}, 5: {b}, 6: {two}, 7: {d}, 8: {d}, 9: {d, b}, 10: {two}, 13: {d}}[s.level], s.place)
		})
		less = keep(less, func(s spot) bool { return s.level < 2 || s.level == 7 && s.place == wire.Sandbox })
		few = keep(few, func(s spot) bool {
			return s.level < 2 && s.place != wire.Sandbox || s.level == 7 && s.place == wire.Sandbox || s.level == 4 && s.place == wire.Direct || s.level == 1
		})
		copies = keep(copies, func(s spot) bool {
			return s.place == "both" && (s.level == 1 || s.closed != "" || slices.Contains([]int{1, 2, 5}, s.owner)) || s == spot{wire.Direct, 0, "", 2}
		})
		clones = keep(clones, func(s spot) bool { return s.place == "both" && (s.level > 0 || s.owner < 2) })
		parts = 1
	}
	type job func(x *asked, seen map[string]int) string
	jobs := [4][]job{} // one after the other: those of one kind look at the same rules, and would wait for each other
	add := func(mode string, chosen bool, about string, list []spot, fits func(a, b spot) bool, yeses []string, deep int, itself bool, ids ...string) {
		parts := len(jobs)
		for i := range parts {
			from := []spot{}
			for j := i; j < len(list); j += parts {
				from = append(from, list[j])
			}
			to := slices.Concat(list[i*len(list)/parts:], list[:i*len(list)/parts]) // so that they do not all begin with the same
			jobs[i] = append(jobs[i], func(x *asked, seen map[string]int) string {
				x.set(mode, chosen, true)
				maps.DeleteFunc(x.setting.Accounts, func(id string, _ bool) bool { return !slices.Contains(ids, id) }) // the others say nothing here
				return x.moves(ids, from, to, fits, yeses, deep, itself, about, seen)
			})
		}
	}
	every := func(a, b spot) bool { return true }
	without := lastingYeses[:len(lastingYeses)-1]
	add(wire.ModeAsk, true, "rights", rows, func(a, b spot) bool { return a.place == b.place || a.level == b.level }, without, 1, false, "a")
	add(wire.ModeAsk, true, "rights", less, every, lastingYeses, 0, false, "a")
	inner, copiesAuto, clonesAuto := few, in(copies, "both"), in(clones, "both")
	if aThird {
		copiesAuto = slices.DeleteFunc(copiesAuto, func(s spot) bool { return s.level == 1 && !slices.Contains([]int{0, 1, 3, 5}, s.owner) })
		clonesAuto = slices.DeleteFunc(clonesAuto, func(s spot) bool { return s.level > 1 || s.owner > 1 })
		inner = []spot{{"both", 0, "", 0}, {"both", 1, "", 0}, {wire.Direct, 1, "", 0}, {wire.Direct, 4, "", 0}, {wire.Sandbox, 1, "", 0}}
	}
	for deep := range len(deeps) - 1 {
		list := inner
		if use := deeps[deep].use; use == wire.Yes { // so what it has less only counts directly on the computer
			list = in(inner, "both", wire.Direct)
		}
		add(wire.ModeAsk, true, "rights", list, every, without, deep, false, "a")
	}
	add(wire.ModeAsk, true, "rights", few, every, without, 5, false, "own")
	add(wire.ModeAuto, true, "rights", in(rows, wire.Sandbox), every, nil, 1, false, "own")
	add(wire.ModeAuto, true, "rights", less, every, lastingYeses, 1, false, "a")
	if aThird { // an approved command that begins to go on in the sandbox, where commands ask and a folder in it is closed
		add(wire.ModeAuto, true, "rights", []spot{{wire.Direct, 4, "", 0}, {wire.Sandbox, 4, "", 0}}, every, []string{kinds.Run + "make"}, 2, false, "a")
	}
	for deep := range 3 { // in its own copy a folder can be open, on ask or closed too
		add(wire.ModeAsk, false, "rights", few, every, without, deep, true, "a")
	}
	add(wire.ModeAsk, true, "rights", few, every, []string{kinds.Search}, 1, false, "a")
	by := []spot{}
	for _, closed := range []string{"", "account", "asks", "closed"} {
		by = append(by, spot{"both", 0, closed, 0}, spot{"both", 1, closed, 0})
	}
	add(wire.ModeAsk, true, "", by, every, lastingYeses, len(deeps)-1, false, "a")
	add(wire.ModeAsk, true, "github", by, every, nil, len(deeps)-1, true, "a")
	add(wire.ModeAsk, true, "", []spot{{"both", 1, "asks", 0}, {"both", 1, "", 0}}, every, nil, 5, false, "a")
	near := func(a, b spot) bool { // the same but for the repositories, or but for the rest
		return a.place == b.place && a.level == b.level || a.owner == b.owner && slices.Contains([]int{0, 1, 2, 5}, a.owner) && (a.place == b.place || a.level == b.level)
	}
	add(wire.ModeAsk, true, "github", copies, near, without, 1, false, "a")
	add(wire.ModeAuto, true, "github", copiesAuto, near, lastingYeses, 1, false, "a")
	boxes := []spot{}
	for o := range owners {
		boxes = append(boxes, spot{wire.Sandbox, 0, "", o})
	}
	add(wire.ModeAuto, true, "github", boxes, every, slices.DeleteFunc(slices.Clone(lastingYeses), func(k string) bool { return k == kinds.Back }), 5, false, "a")
	add(wire.ModeAsk, true, "github", clones, near, without, 4, true, "a")
	add(wire.ModeAuto, true, "github", clonesAuto, near, nil, 5, true, "a")
	jobs[0] = append(jobs[0], func(x *asked, seen map[string]int) string { return x.around(seen) })
	for i := range parts {
		jobs[0] = append(jobs[0], func(x *asked, seen map[string]int) string { return x.chance(i, 4, seen) })
	}
	list := slices.Concat(jobs[:]...)
	next := make(chan job, len(list))
	for _, j := range list {
		next <- j
	}
	close(next)
	var mu sync.Mutex
	var all sync.WaitGroup
	seen, known := map[string]int{}, &asksOnce{all: map[string]func() *ability{}}
	for _, a := range apps {
		all.Go(func() {
			x, got := newAsked(a, home, known), map[string]int{}
			for j := range next {
				if problem := j(x, got); problem != "" {
					t.Error(problem)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			for what, n := range got {
				seen[what] += n
			}
		})
	}
	all.Wait()
	missed, met := []string{}, map[string]bool{}
	for _, can := range known.all {
		for _, both := range can().acts {
			for _, g := range both {
				met[g.stop] = true
			}
		}
	}
	for _, what := range append([]string{"better after the look", "not better after the look"}, stops...) {
		if good := slices.Contains(goodStops, what); seen[what] == 0 && !good || good && !met[what] {
			missed = append(missed, what)
		}
	}
	if len(missed) > 0 && !t.Failed() {
		t.Errorf("not reached:\n%s", strings.Join(missed, "\n"))
	}
	t.Log(len(known.all), "times all acts;", seen)
}
