package app

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// The table of rights.Move against what the app itself answers. Package rights has a test of
// its own that plays the same; this one asks the functions that decide for a session, so that a
// rule that only the app has is found too. There are no sessions, no git and no sandbox: only
// folders without anything in them, and what is known of a session.

// movesAsked is how many moves each of the parts looks at.
const movesAsked = 90

// doing is what somebody can do: each act, directly on the computer and in the sandbox.
type doing map[string][2]string

func (d doing) best(act string, direct bool) string {
	x := d[act]
	a, b := cmp.Or(x[0], wire.No), cmp.Or(x[1], wire.No)
	if direct || rights.Least(a, b) == b {
		return a
	}
	return b
}

// more gives an act that goes better than before, wherever it does or only directly.
func (d doing) more(now doing) (out []string) {
	for _, act := range slices.Sorted(maps.Keys(now)) {
		for _, direct := range []bool{false, true} {
			if a, b := d.best(act, direct), now.best(act, direct); rights.Least(a, b) != b && !slices.Contains(out, act) {
				out = append(out, act)
			}
		}
	}
	return out
}

const (
	doesMake   = "make"
	doesIssue  = "gh issue create -t x -b y"
	doesLook   = "gh pr view 1"
	doesDelete = "rm -r build"
	doesCurl   = "curl https://a.example/x"
	doesMerge  = "gh pr merge 1 --squash -R me/one"
	doesWrite  = "change a file"
	doesVisit  = "read a site"
	doesSearch = "search the web"
	doesTool   = "a tool of a service"
	doesNet    = "the network of a command"
	doesReach  = "reach a site"
	doesRead   = "read in a folder in it"
	doesPush   = "push"
	doesPushIn = "push the copy of "
	doesOpen   = "open an issue in "
	doesLand   = "merge a pull request in "
	doesAround = "go around the VPN"
)

// mergedIn are the repositories to merge in. Two are in no list, and one of them has the name of a clone.
var mergedIn = []string{"me/one", "me/two", "you/two", "me/shop"}

// whyMore gives the words of the rows that can say why an act goes better.
func whyMore(act string) []string {
	works := []string{wire.Who, wire.Direct, wire.Sandbox}
	run := append([]string{wire.Write, wire.Run, wire.Auto}, works...)
	always := func(k string) string { return wire.Always + " " + k }
	hub := append([]string{wire.Local, wire.Push, wire.Repo, rights.Hub}, run...)
	what, repo := act, ""
	if i := strings.LastIndex(act, " ") + 1; strings.HasPrefix(act, doesPushIn) || strings.HasPrefix(act, doesOpen) || strings.HasPrefix(act, doesLand) {
		what, repo = act[:i], act[i:]
	}
	switch what {
	case doesMake:
		return append(run, always(kinds.Run+"make"))
	case doesIssue:
		return hub
	case doesLook:
		return append(hub, always(kinds.Run+"gh pr view"))
	case doesDelete:
		return append(run, always(kinds.Any))
	case doesCurl:
		return append(run, wire.Net, always(kinds.Site+"a.example"))
	case doesMerge:
		return append(hub, always(kinds.Land+"me/one"))
	case doesWrite:
		return append(works, wire.Write, wire.Auto, always(kinds.Write), always(kinds.Back))
	case doesVisit:
		return append(works, wire.Net, wire.Auto, always(kinds.Site+"a.example"))
	case doesSearch, doesNet:
		return append(works, wire.Net, wire.Auto)
	case doesTool:
		return append(works, always(kinds.Tool+"mcp__x__say"))
	case doesReach:
		return append(run, wire.Net, always(kinds.Reach+"a.example"))
	case doesPush:
		return append(works, wire.Local, wire.Push, wire.Write)
	case doesPushIn:
		return append(works, wire.Local, wire.Push, wire.Write, wire.Repo+" "+repo, wire.Push+" "+repo)
	case doesOpen:
		return append(hub, wire.Repo+" "+repo, wire.Push+" "+repo, always(kinds.Issues+repo))
	case doesLand:
		_, name, _ := strings.Cut(repo, "/")
		return append(run, wire.Local, wire.Push, rights.Merge+" "+repo, rights.Merge+" "+name, rights.Merge+" me/"+name, always(kinds.Land+repo))
	case doesAround:
		return append(works, wire.VPN)
	}
	return append(works, rights.Reads) // doesRead, of either folder
}

// can asks the app what an account can do in a folder with a model. With itself the folder is
// a repository, so a session there has no copies of others.
func (x *asked) can(list []wire.Folder, folder, account, model string, itself bool) doing {
	a, out := x.a, doing{}
	a.mu.Lock()
	a.cfg.Folders = list
	a.mu.Unlock()
	for i, place := range []string{wire.Direct, wire.Sandbox} {
		w := work{Folder: folder, Account: account, Real: model, Place: place, Uses: []string{account + " " + model}}
		if place == wire.Sandbox {
			w.Box = "/work/x"
		}
		if f := reposFor(list, w); f != nil && !itself { // as copyRepos does
			for _, r := range f.Repos {
				if clone := clonePath(f.Path, r); rights.LetsClone(list, clone, folder, account, model) {
					w.Copies = append(w.Copies, repoCopy{Repo: r, Clone: clone, Dir: filepath.Join(folder, ".workmate", "s", filepath.Base(clone))})
				}
			}
		}
		if may(a.rules(w), w) != nil {
			continue
		}
		a.works.mu.Lock()
		a.works.all = map[string]*work{"s": &w}
		a.works.mu.Unlock()
		a.boxes.mu.Lock()
		a.boxes.hosts = map[string]*answer{}
		a.boxes.mu.Unlock()
		put := func(act, level string) {
			d := out[act]
			d[i] = level
			out[act] = d
		}
		goes := func(kind string) string {
			if a.granted(w, []string{kind}) {
				return wire.Yes
			}
			return wire.Asks
		}
		runs := func(command string) string { return a.decide("s", agent.Action{What: wire.Run, Command: command}) }
		command := runs(doesMake)
		put(doesMake, command)
		if x.look[doesCurl] {
			put(doesCurl, runs(doesCurl))
		}
		put(doesVisit, a.decide("s", agent.Action{What: wire.Net, URL: "https://a.example/x"}))
		put(doesSearch, a.decide("s", agent.Action{What: wire.Net}))
		put(doesTool, a.decide("s", agent.Action{What: "mcp__x__say"}))
		put(doesNet, a.decide("s", agent.Action{What: "network"}))
		push, rule := a.mayPush(w), rights.Of(rights.Around(list, folder), account)
		put(doesPush, push)
		for _, c := range w.Copies {
			put(doesPushIn+c.Repo, a.mayPushCopy(w, c))
		}
		if rule.Write != wire.No {
			for _, r := range mergedIn {
				if free, land, _, err := a.mergesIn("s", folder, "", r); err != nil {
					put(doesLand+r, wire.No)
				} else if free || a.granted(w, land) && len(land) > 0 {
					put(doesLand+r, wire.Yes)
				} else {
					put(doesLand+r, wire.Asks)
				}
			}
		}
		if place == wire.Direct {
			for _, c := range []string{doesIssue, doesLook, doesDelete, doesMerge} {
				if x.look[c] {
					put(c, runs(c))
				}
			}
			for _, r := range mergedIn { // the command is the same for each
				put(doesOpen+r, out[doesIssue][i])
			}
			if x.look[doesWrite] {
				put(doesWrite, a.decide("s", agent.Action{What: wire.Write, Paths: []string{filepath.Join(folder, "a.txt")}}))
			}
			if command != wire.No {
				put(doesReach, wire.Yes)
			}
			if x.look[doesRead] && a.mayRead(w, filepath.Join(folder, "deep")) {
				put(doesRead, wire.Yes)
			}
			continue
		}
		if x.look[doesWrite] && rule.Write != wire.No {
			put(doesWrite, goes(kinds.Back))
		}
		if !throughVPN(a.Config(), folder) {
			put(doesAround, wire.Yes)
		}
		if command == wire.No {
			continue // nothing else goes through the gate
		}
		if ok, _ := x.reach(context.Background(), "a.example"); ok {
			put(doesReach, wire.Yes)
		} else if a.decide("s", agent.Action{What: wire.Net}) != wire.No {
			put(doesReach, wire.Asks)
		}
		// What App.gitHub asks for each repository.
		levels := map[string]string{}
		if itself {
			levels["me/shop"] = push
		}
		for _, c := range w.Copies {
			levels[c.Repo] = a.mayPushCopy(w, c)
		}
		for r, level := range levels {
			if !x.look[doesIssue] {
				break // the same directly on the computer was not asked
			}
			if push != wire.No && level != wire.No {
				put(doesOpen+r, goes(kinds.Issues+r))
			}
		}
	}
	return out
}

// asked is an app of which only the answers count.
type asked struct {
	a       *App
	home    string
	reach   func(context.Context, string) (bool, string) // of the gate of its session
	look    map[string]bool                              // which of these to ask about now: each costs a look at the disk
	setting rights.Setting                               // without the account that comes later
	every   rights.Setting
}

func newAsked(a *App, home string) *asked {
	x := &asked{a: a, home: home, reach: a.gate("s", agent.Account{ID: "a"}).Allow}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg.VPN = &VPN{Name: "made up"}
	a.cfg.Accounts = []agent.Account{{ID: "a", Name: "A", Kind: wire.Claude}, {ID: "b", Name: "B", Kind: wire.OpenAI}, {ID: "own", Name: "Own", Kind: wire.Own}, {ID: "z", Name: "Z", Kind: wire.Claude}}
	return x
}

func some(r *rand.Rand, from ...string) string { return from[r.IntN(len(from))] }

// lastingYeses are the lasting yeses in these lists.
var lastingYeses = []string{kinds.Any, kinds.Run + "make", kinds.Run + "gh pr view", kinds.Site + "a.example", kinds.Reach + "a.example", kinds.Write, kinds.Back,
	kinds.Tool + "mcp__x__say", kinds.Issues + "me/one", kinds.Issues + "me/two", kinds.Issues + "me/shop"}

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
	a := x.a
	a.mu.Lock()
	a.cfg.Mode, a.cfg.Chosen, a.cfg.Direct = some(r, wire.ModeAsk, wire.ModeAsk, wire.ModeAsk, wire.ModeAuto, wire.ModeSandbox), r.IntN(4) > 0, r.IntN(2) == 0
	cfg := a.cfg
	a.mu.Unlock()
	x.every = a.settingOf(cfg)
	x.every.Wide = func(string) bool { return false }
	x.setting = x.every
	x.setting.Accounts = maps.Clone(x.every.Accounts)
	delete(x.setting.Accounts, "z")
	list := []wire.Folder{}
	for _, name := range []string{"w", "w/one", "w/two", "w/in", "w/in/deep", "x", "x/one", "x/two"} {
		top, clone := !strings.Contains(name, "/"), strings.HasSuffix(name, "one") || strings.HasSuffix(name, "two")
		if !top && r.IntN(5) < 2 && (!clone || r.IntN(2) == 0) {
			continue
		}
		f := wire.Folder{Path: filepath.Join(x.home, filepath.FromSlash(name)), Sandbox: true, NoVPN: r.IntN(4) == 0, Who: map[string]wire.Rule{}, Always: map[string][]string{}, Models: map[string]map[string]string{}, Known: map[string][]string{}, Set: map[string][]string{}}
		if top || r.IntN(3) == 0 {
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
		list = rights.Shut(list, filepath.Join(x.home, "w"), x.setting)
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

// rowSays reports whether a row says more of a thing, as somebody reads the table: the row of a
// model, or else that of its account, or the one of the folder itself.
func rowSays(rows []rights.Row, folder, account, model, thing string) bool {
	what, about, _ := strings.Cut(thing, " ")
	if account == "z" && what == wire.Who {
		what = wire.Others
	}
	found, more := false, false
	for _, r := range rows {
		if r.Folder != folder || r.What != what || !strings.EqualFold(r.Repo+r.Allow, about) || !r.More && r.Account == "" && !r.Later {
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

// asks looks at a number of moves, and gives what is wrong with the first one that is.
func (x *asked) asks(stream uint64, seen map[string]int) string {
	r := rand.New(rand.NewPCG(266, stream))
	path := func(s string) string { return filepath.Join(x.home, filepath.FromSlash(s)) }
	for n := range movesAsked {
		list := x.lists(r)
		way := [][2]string{{"w/in", "x/in"}, {"w/in", "x/in"}, {"w/plain", "x/plain"}, {"w/in/deep", "x/deep"}, {"x", "w/x"}}[r.IntN(5)]
		from, to, keep := path(way[0]), path(way[1]), r.IntN(3) == 0
		now, table, err := rights.Move(list, from, to, keep, x.setting)
		if err != nil {
			return err.Error()
		}
		then := x.changes(r, list)
		later, fresh, err := rights.Move(then, from, to, keep, x.setting)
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
		looks := []string{doesIssue, doesLook, doesDelete, doesMerge, doesCurl, doesWrite, doesRead}
		x.look = map[string]bool{}
		for _, i := range r.Perm(len(looks))[:3] {
			x.look[looks[i]] = true
		}
		can := func(list []wire.Folder, folder string) doing {
			return x.can(rights.Fill(list, x.every), folder, account, model, itself)
		}
		had, has := can(list, old), can(now, at)
		tells := func(what string, now []wire.Folder, rows []rights.Row) string {
			a, _ := json.Marshal(list)
			b, _ := json.Marshal(now)
			c, _ := json.Marshal(rows)
			long, _ := json.Marshal(x.home + string(filepath.Separator))
			return strings.ReplaceAll(fmt.Sprintf("stream %d, move %d, %v, keep %v: %s with %q in %s %s\n%s\nafter\n%s\nthe table\n%s", stream, n, way, keep, account, model, strings.TrimPrefix(at, x.home), what, a, b, c), strings.Trim(string(long), `"`), "")
		}
		for _, act := range had.more(has) {
			seen[act]++
			if !slices.ContainsFunc(whyMore(act), func(thing string) bool {
				return rowSays(table.Rows, at, account, model, thing) || act == doesRead && rowSays(table.Rows, filepath.Join(at, "deep"), account, model, thing)
			}) {
				return tells(fmt.Sprintf("can %s: %v after %v, and no row says more", act, has[act], had[act]), now, table.Rows)
			}
		}
		if rights.Unseen(table, table) {
			return tells("has the same table twice, and that is something new", now, table.Rows)
		} else if rights.Unseen(table, fresh) {
			seen["unseen"]++
		} else if more := has.more(can(later, at)); len(more) > 0 {
			return tells(fmt.Sprintf("can %q after a change that nothing notices", more), later, fresh.Rows)
		} else {
			seen["nothing new"]++
		}
	}
	return ""
}

// Whatever goes better after a move, by what the app decides, has a row that says more. And
// what changes between the look and the press, so that something goes better than it was shown,
// is noticed.
func TestTheTableOfAMoveSaysWhatTheAppDecides(t *testing.T) {
	first, home := newApp(t)
	for _, p := range []string{"w/one", "w/two", "w/in/deep", "w/plain/deep", "w/deep", "x/one", "x/two", "x/in/deep", "x/plain/deep", "x/deep/deep", "w/x/one", "w/x/two", "w/x/deep"} {
		folder(t, home, filepath.FromSlash(p))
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
	var mu sync.Mutex
	var all sync.WaitGroup
	seen := map[string]int{}
	for i, a := range apps {
		all.Go(func() {
			got := map[string]int{}
			if problem := newAsked(a, home).asks(uint64(i), got); problem != "" {
				t.Error(problem)
			}
			mu.Lock()
			defer mu.Unlock()
			for what, n := range got {
				seen[what] += n
			}
		})
	}
	all.Wait()
	acts := []string{"unseen", "nothing new", doesMake, doesIssue, doesLook, doesDelete, doesCurl, doesMerge, doesWrite, doesVisit, doesSearch, doesTool, doesNet, doesReach, doesRead, doesPush, doesPushIn + "me/one", doesOpen + "me/one", doesOpen + "me/shop", doesAround}
	for _, r := range mergedIn {
		acts = append(acts, doesLand+r)
	}
	for _, what := range acts {
		if seen[what] < 5 && !t.Failed() {
			t.Errorf("it tests too little of %q: %d", what, seen[what])
		}
	}
	t.Log(seen)
}
