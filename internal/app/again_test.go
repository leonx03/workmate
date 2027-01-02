package app

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	pushesThere = "Agents may push there without asking: "
	pushesAuto  = "With auto mode agents also push there without a question: "
	mergesHere  = "Merging into the main branch of me/shop was approved for good before, and counts here from now on: "
)

// TestWhoPushesOnceLinkedAgain compares what a person sees before a clone is linked again with what the
// app then does for sessions in it, in the folder that it is linked to and in one beside it.
func TestWhoPushesOnceLinkedAgain(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop")
	outer, inner := folder(t, home, "all"), folder(t, home, "all", "client")
	a.LinkFolder(outer)
	a.LinkFolder(inner)
	let(t, a, link(outer, "me/shop", wire.Yes))
	a.getRepos(t.Context())
	clone := filepath.Join(outer, "shop")
	a.LinkFolder(clone)
	rule := func(dir, account, what, to string) wire.Change {
		return wire.Change{Folder: dir, Account: account, What: what, To: to}
	}
	only := func(dirs ...string) (out []wire.Change) { // the others may not work there
		for _, dir := range []string{outer, inner, clone} {
			if !slices.Contains(dirs, dir) {
				out = append(out, rule(dir, "o", wire.Who, wire.No))
			}
		}
		return out
	}
	lands := wire.Change{Folder: outer, What: wire.Always, Allow: kinds.Land + "me/shop", To: wire.Yes}
	auto := func(dir, to string) wire.Change {
		return wire.Change{Folder: dir, Account: "o", What: wire.Always, Allow: kinds.Auto, To: to}
	}
	every := slices.Concat(all(outer, "o"), all(inner, "o"), all(clone, "o"))
	named := slices.Concat(all(inner, "o"), []wire.Change{lands, rule(outer, "o", wire.Who, wire.Yes), rule(clone, "o", wire.Who, wire.Yes)})
	for _, x := range []struct {
		name  string
		rules []wire.Change
		want  []string
	}{
		{"nobody set anything", nil, nil},
		{"pushing is on yes", slices.Concat([]wire.Change{rule(clone, "o", wire.Who, wire.Yes), rule(clone, "o", wire.Push, wire.Yes)}, only(clone)), []string{pushesThere + "Home"}},
		{"for two accounts", []wire.Change{rule(clone, "o", wire.Who, wire.Yes), rule(clone, "c", wire.Who, wire.Yes), rule(clone, "o", wire.Push, wire.Yes), rule(clone, "c", wire.Push, wire.Yes)}, []string{pushesThere + "Claude and Home"}},
		{"pushing asks", []wire.Change{rule(clone, "o", wire.Push, wire.Asks), rule(clone, "c", wire.Push, wire.Asks)}, nil},
		{"pushing is never", slices.Concat(every, []wire.Change{rule(clone, "o", wire.Push, wire.No)}), nil},
		{"changing files is never", slices.Concat(every, []wire.Change{rule(clone, "o", wire.Write, wire.No)}), nil},
		{"auto mode beside it, and nobody set how it pushes", slices.Concat([]wire.Change{rule(outer, "o", wire.Who, wire.Yes), rule(clone, "o", wire.Who, wire.Yes)}, all(inner, "o")), nil},
		{"auto mode beside it, and pushing is on yes where it is linked", slices.Concat([]wire.Change{rule(outer, "o", wire.Who, wire.Yes), rule(clone, "o", wire.Who, wire.Yes), rule(outer, "o", wire.Push, wire.Yes)}, all(inner, "o")), []string{pushesThere + "Home"}},
		{"auto mode, and asking was set where it is linked", slices.Concat([]wire.Change{rule(outer, "o", wire.Who, wire.Yes), rule(clone, "o", wire.Who, wire.Yes), rule(outer, "o", wire.Push, wire.Asks)}, all(inner, "o")), nil},
		{"auto mode, and asking was set in the clone", slices.Concat([]wire.Change{rule(outer, "o", wire.Who, wire.Yes), rule(clone, "o", wire.Who, wire.Yes), rule(clone, "o", wire.Push, wire.Asks)}, all(inner, "o")), nil},
		{"all on yes", every, []string{pushesThere + "Home"}},
		{"merging was approved for good", append(slices.Clone(every), lands), []string{pushesThere + "Home", mergesHere + "Home"}},
		{"merging was approved for good, without auto mode", append(slices.Clone(every), lands, auto(outer, wire.No), auto(inner, wire.No), auto(clone, wire.No)), []string{pushesThere + "Home"}},
		{"all on yes only in the clone", slices.Concat(all(clone, "o"), only(clone), []wire.Change{lands}), []string{pushesThere + "Home", mergesHere + "Home"}},
		{"never in the clone", append(slices.Clone(every), lands, rule(clone, "o", wire.Who, wire.No)), []string{mergesHere + "Home"}}, // by the tool, from the folder around it
		{"never anywhere", append(slices.Clone(every), lands, rule(outer, "o", wire.Who, wire.No), rule(inner, "o", wire.Who, wire.No), rule(clone, "o", wire.Who, wire.No)), nil},
		{"all on yes only beside it, and a command names the repository", append(slices.Clone(named), rule(outer, "o", wire.Push, wire.Yes)), []string{pushesThere + "Home", mergesHere + "Home"}},
		{"the same, and nobody set how it pushes", named, nil},
		{"merging was approved for good, and pushing asks", append(slices.Clone(every), lands, rule(outer, "o", wire.Push, wire.Asks), rule(clone, "o", wire.Push, wire.Asks)), nil},
	} {
		forget(t, a)
		mode(t, a, wire.ModeAsk)
		list := rights.Clone(a.Config().Folders) // each case begins the same
		for i := range list {
			list[i].Always, list[i].Local, list[i].LocalAround = map[string][]string{}, false, false
		}
		list = rights.Fill(list, a.setting())
		a.keep(func(c *Config) { c.Folders = list })
		if rights.Find(a.Config().Folders, clone) == nil {
			a.LinkFolder(clone)
		}
		let(t, a, append([]wire.Change{{Folder: outer, What: wire.Direct, To: wire.Yes}, {Folder: inner, What: wire.Direct, To: wire.Yes}, {Folder: clone, What: wire.Direct, To: wire.Yes}}, x.rules...)...)
		ok(t, a.ChangeHere(wire.Change{Folder: clone, What: wire.Local, To: wire.Yes}))
		unlinked := a.History(1)[0].At

		want := []relinked{}
		if len(x.want) > 0 {
			want = append(want, relinked{clone, x.want})
		}
		same := func(where string, got []relinked) {
			t.Helper()
			if is, should := mustJSON(t, got), mustJSON(t, want); is != should {
				t.Errorf("%s, %s: %s, want %s", x.name, where, is, should)
			}
		}
		look := func(where, path string, q url.Values) {
			t.Helper()
			var got []relinked
			if code, text := inWindow(a, "GET", path+"?"+q.Encode(), nil, &got); code != 200 {
				t.Fatal(x.name, where, code, text)
			}
			same(where, got)
		}
		look("before Link again", "/app/folder/change", url.Values{"folder": {clone}, "what": {wire.Local}, "to": {wire.No}})
		look("before putting back a setup", "/app/setup/restore", url.Values{"at": {fmt.Sprint(unlinked)}})
		if !rights.Local(a.Config().Folders, clone) {
			t.Fatalf("%s: a look links it", x.name)
		}
		// And then what the app does.
		ok(t, a.ChangeHere(wire.Change{Folder: clone, What: wire.Local, To: wire.No}))
		push, merge := false, false
		for id, w := range map[string]work{
			"in":     {Folder: clone},
			"around": {Folder: outer, Copies: []repoCopy{{Repo: "me/shop", Clone: clone}}},
			"beside": {Folder: inner, Copies: []repoCopy{{Repo: "me/shop", Clone: clone}}},
		} {
			w.Place = wire.Direct
			for _, account := range []string{"c", "o"} {
				w.Account = account
				if w := w; keepsCopies(a.Config().Folders, w) != nil { // it gets none
					w.Copies = nil
					a.works.change(id, func(is *work) { *is = w })
					free, _, _, err := a.mergesIn(id, w.Folder, "", "me/shop")
					merge = merge || free && err == nil || a.decide(id, mergeBy(w.Folder, "me/shop")) == wire.Yes
				}
				a.works.change(id, func(is *work) { *is = w })
				level := a.mayPush(w)
				if len(w.Copies) > 0 {
					level = a.mayPushCopy(w, w.Copies[0])
				}
				push = push || level != wire.No && !a.pushAsks(w, clone, level)
				free, _, _, err := a.mergesIn(id, w.Folder, "", "me/shop")
				merge = merge || free && err == nil || a.decide(id, mergeBy(w.Folder, "me/shop")) == wire.Yes
				if id == "in" {
					merge = merge || a.decide(id, agent.Action{What: wire.Run, Command: "git push origin HEAD:main", Dir: clone}) == wire.Yes
				}
			}
		}
		if says := slices.ContainsFunc(x.want, func(l string) bool { return !strings.HasPrefix(l, "Merging") }); says != push {
			t.Errorf("%s: it says %v, and pushing goes without a question: %v", x.name, x.want, push)
		}
		if says := slices.Contains(x.want, mergesHere+"Home"); says != merge {
			t.Errorf("%s: it says %v, and merging goes without a question: %v", x.name, x.want, merge)
		}
	}
}

func mergeBy(dir, repo string) agent.Action {
	return agent.Action{What: wire.Run, Command: "gh pr merge 3 -R " + repo, Dir: dir}
}

func pushBy(dir, to, branch string) agent.Action {
	return agent.Action{What: wire.Run, Command: "git -C '" + filepath.ToSlash(to) + "' push origin " + branch, Dir: dir}
}

// TestWhoGoesThereByAnyRules compares the names with what decide and the tools let sessions do in and
// around a folder, for many sets of rules, before and after it is linked again. Nobody may be missing.
func TestWhoGoesThereByAnyRules(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop", "me/site")
	outer, inner, other := folder(t, home, "all"), folder(t, home, "all", "client"), folder(t, home, "other")
	clone := filepath.Join(outer, "shop")
	for _, dir := range []string{outer, inner, other} {
		a.LinkFolder(dir)
	}
	let(t, a, link(outer, "me/shop", wire.Yes))
	a.getRepos(t.Context())
	a.LinkFolder(clone)
	ruled, gits := []string{outer, inner, other, clone}, []string{clone}
	for _, dir := range [][]string{{outer, "tool"}, {inner, "tool"}, {outer, "a", "deep"}} { // others, without rules of their own
		at := folder(t, dir...)
		gitIn(t, home, "clone", "-q", filepath.Join(home, "github.com", "me", "site.git"), at)
		gits = append(gits, at)
	}
	dirs := slices.Concat(ruled, gits[1:])
	begin := rights.Clone(a.Config().Folders)
	r := rand.New(rand.NewPCG(1, 2))
	holds := func(list []wire.Folder) { // without what a change writes to the disk
		a.mu.Lock()
		a.cfg.Folders = list
		a.mu.Unlock()
	}
	// reaches tells whether a session pushes in the folder, or merges that repository.
	reaches := func(w work, top, repo string) bool {
		const id = "one"
		a.works.mu.Lock()
		a.works.all[id] = &w // not on the disk
		a.works.mu.Unlock()
		if may(a.rules(w), w) != nil {
			return false
		}
		if repo != "" {
			free, _, _, err := a.mergesIn(id, w.Folder, "", repo)
			if free && err == nil || a.decide(id, mergeBy(w.Folder, repo)) == wire.Yes {
				return true
			}
		} else if slices.Contains(gits, w.Folder) && within(top, w.Folder) {
			if level := a.mayPush(w); level != wire.No && !a.pushAsks(w, w.Folder, level) {
				return true
			}
		}
		for _, x := range w.Copies {
			if level := a.mayPushCopy(w, x); repo == "" && level != wire.No && !a.pushAsks(w, x.Clone, level) {
				return true
			}
		}
		for _, to := range gits {
			if branch := map[bool]string{true: "feature", false: "HEAD:main"}[repo == ""]; within(top, to) && (repo == "" || to == clone && repo == "me/shop" || to != clone && repo == "me/site") && a.decide(id, pushBy(w.Folder, to, branch)) == wire.Yes {
				return true
			}
		}
		return false
	}
	const sets = 12
	some, none, tooMany := 0, 0, 0
	mode(t, a, wire.ModeAuto)
	for n := range sets {
		if n == sets/2 {
			mode(t, a, wire.ModeAsk)
		}
		list := rights.Clone(begin)
		for i := range list {
			list[i].Always, list[i].Set, list[i].Models = map[string][]string{}, nil, nil
		}
		holds(rights.Fill(list, a.setting()))
		rules := []wire.Change{}
		for _, repo := range []string{"me/shop", "me/site"} {
			rules = append(rules, wire.Change{Folder: outer, What: wire.Always, Allow: kinds.Land + repo, To: wire.Yes})
		}
		for _, dir := range ruled {
			for _, account := range []string{"c", "o"} {
				if r.IntN(3) == 0 {
					rules = append(rules, all(dir, account)...)
				}
				for range r.IntN(3) {
					what := []string{wire.Who, wire.Write, wire.Run, wire.Push}[r.IntN(4)]
					rules = append(rules, wire.Change{Folder: dir, Account: account, What: what, To: []string{wire.Yes, wire.Asks, wire.No}[r.IntN(3)]})
				}
				if r.IntN(4) == 0 {
					rules = append(rules, wire.Change{Folder: dir, Account: account, Model: "big", What: wire.Who, To: []string{wire.Yes, wire.Asks, wire.No}[r.IntN(3)]})
				}
			}
		}
		top := []string{outer, clone, inner}[r.IntN(3)]
		list, _, _, err := a.planned(append(rules, wire.Change{Folder: top, What: wire.Local, To: wire.Yes}), true)
		ok(t, err)
		holds(list)
		old, now, err := a.wouldBe(wire.Change{Folder: top, What: wire.Local, To: wire.No})
		ok(t, err)
		got := rights.Again{}
		if l := a.relinks(old, now); len(l) > 0 {
			got = l[0]
		}
		for _, account := range []string{"c", "o"} {
			for _, repo := range []string{"", "me/shop", "me/site"} {
				goes := false
				for i := 0; i < 3*len(dirs) && !goes; i++ {
					dir, model := dirs[i/3], []string{"", "big", "small"}[i%3]
					w := work{Folder: dir, Account: account, Real: model, Place: wire.Direct, Uses: []string{account + " " + model}}
					holds(now)
					if !slices.Contains(gits, dir) {
						if from := rights.ReposFor(now, dir, account, model); from != nil && rights.LetsClone(now, clone, dir, account, model) {
							w.Copies = []repoCopy{{Repo: "me/shop", Clone: clone}}
						}
					}
					if reaches(w, top, repo) {
						holds(old)
						goes = !reaches(w, top, repo)
					}
				}
				named := slices.Contains(got.Push, account) || slices.Contains(got.Auto, account)
				if repo != "" {
					named = slices.Contains(got.Merge[repo], account)
				}
				switch {
				case goes && !named:
					t.Errorf("%d: %s goes from %s (%q) and is not named; rules %+v", n, account, top, repo, rules)
				case goes:
					some++
				case named:
					tooMany++
				default:
					none++
				}
			}
		}
	}
	t.Logf("%d named, %d not, %d too many", some, none, tooMany)
	if some < sets/2 || none < sets/2 {
		t.Errorf("the rules say too little: %d named, %d not", some, none)
	}
}

// An account that gets no copies goes by the folder itself, for the other repositories in it.
func TestWhoPushesWithoutACopy(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop")
	outer := folder(t, home, "all")
	a.LinkFolder(outer)
	let(t, a, link(outer, "me/shop", wire.Yes))
	a.getRepos(t.Context())
	clone := filepath.Join(outer, "shop")
	a.LinkFolder(clone)
	for _, to := range []string{wire.Asks, wire.No} {
		let(t, a, append(all(outer, "o"), wire.Change{Folder: clone, Account: "o", What: wire.Who, To: to})...)
		let(t, a, wire.Change{Folder: outer, What: wire.Local, To: wire.Yes})
		got, err := a.LinksAgain(wire.Change{Folder: outer, What: wire.Local, To: wire.No})
		if want := mustJSON(t, []relinked{{outer, []string{pushesThere + "Home"}}}); err != nil || mustJSON(t, got) != want {
			t.Errorf("%s in the clone: %+v %v", to, got, err)
		}
		let(t, a, wire.Change{Folder: outer, What: wire.Local, To: wire.No})
	}
}

// A session in a folder elsewhere merges by the name of the repository, and pushes from the clone itself.
// There the clone has a say, and the folder that it is linked to.
func TestWhoGoesThereFromElsewhere(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop", "me/site")
	outer, other := folder(t, home, "all"), folder(t, home, "other")
	a.LinkFolder(outer)
	a.LinkFolder(other)
	let(t, a, link(outer, "me/shop", wire.Yes), link(outer, "me/site", wire.Yes), wire.Change{Folder: other, What: wire.Always, Allow: kinds.Land + "me/shop", To: wire.Yes})
	a.getRepos(t.Context())
	clone, site := filepath.Join(outer, "shop"), filepath.Join(outer, "site")
	a.LinkFolder(clone)
	a.LinkFolder(site)
	mode(t, a, wire.ModeAsk)
	yes := wire.Change{Folder: outer, Account: "o", What: wire.Who, To: wire.Yes}
	push := func(account string) wire.Change {
		return wire.Change{Folder: outer, Account: account, What: wire.Push, To: wire.Yes}
	}
	for _, x := range []struct {
		name  string
		who   string
		rules []wire.Change
		act   agent.Action
		want  string
	}{
		{"by its name", "o", []wire.Change{yes, push("o"), {Folder: clone, Account: "o", What: wire.Who, To: wire.Yes}}, mergeBy(other, "me/shop"), mergesHere + "Home"},
		{"by its name, where nobody set that it asks for this model", "c", []wire.Change{push("c"), {Folder: outer, Account: "c", Model: "big", What: wire.Who, To: wire.Asks}}, mergeBy(other, "me/shop"), mergesHere + "Claude and Home"},
		{"from the clone, where another one stays unlinked", "o", append(all(clone, "o"), yes, push("o"), wire.Change{Folder: outer, Account: "c", What: wire.Push, To: wire.Asks}, wire.Change{Folder: site, What: wire.Local, To: wire.Yes}), pushBy(other, clone, "feature"), pushesThere + "Home"},
	} {
		if rights.Find(a.Config().Folders, clone) == nil { // it follows the one around it again
			a.LinkFolder(clone)
		}
		let(t, a, append(all(other, x.who), x.rules...)...)
		let(t, a, wire.Change{Folder: outer, What: wire.Local, To: wire.Yes})
		let(t, a, wire.Change{Folder: clone, What: wire.Local, To: wire.No})
		a.works.change("one", func(is *work) { *is = work{Folder: other, Account: x.who, Real: "small", Place: wire.Direct} })
		before := a.decide("one", x.act)
		got, err := a.LinksAgain(wire.Change{Folder: outer, What: wire.Local, To: wire.No})
		ok(t, err)
		let(t, a, wire.Change{Folder: outer, What: wire.Local, To: wire.No})
		if after := a.decide("one", x.act); before != wire.No || after != wire.Yes || len(got) != 1 || !slices.Contains(got[0].Says, x.want) {
			t.Errorf("%s: %s, then %s, and it says %+v", x.name, before, after, got)
		}
	}
}

// Sending again links the folders in it that were closed for that too. In an unlinked folder only
// what goes to that one repository counts.
func TestWhoPushesOnceItIsSentAgain(t *testing.T) {
	a, home := newApp(t)
	dir := folder(t, home, "app")
	part := folder(t, dir, "part")
	a.LinkFolder(dir)
	a.LinkFolder(part)
	let(t, a, all(part, "o")...)
	ok(t, a.claim(dir, sending{Repo: "me/app", Step: stepSend}))
	ok(t, a.closeFor(dir))
	look := func(folder, repo string) string {
		t.Helper()
		var got []relinked
		if code, text := inWindow(a, "GET", "/app/folder/change?"+url.Values{"folder": {folder}, "what": {wire.Local}, "to": {wire.No}, "repo": {repo}}.Encode(), nil, &got); code != 200 {
			t.Fatal(code, text)
		}
		return mustJSON(t, got)
	}
	if got, want := look(dir, "me/app"), mustJSON(t, []relinked{{part, []string{pushesThere + "Home"}}}); got != want {
		t.Errorf("%s, want %s", got, want)
	}

	a, home = newApp(t)
	x := loneIn(t, a, home, "o")
	a.LinkFolder(x.shop)
	let(t, a, all(x.shop, "o")...)
	let(t, a, wire.Change{Folder: x.shop, What: wire.Always, Allow: kinds.Land + "me/shop", To: wire.Yes}, wire.Change{Folder: x.shop, What: wire.Always, Allow: kinds.Land + "me/site", To: wire.Yes})
	if got := look(x.shop, "me/shop"); !strings.Contains(got, mergesHere) || strings.Contains(got, "me/site") {
		t.Errorf("open for one repository: %s", got)
	}
	// One that is still to be made has no address here yet.
	fresh := folder(t, x.root, "fresh")
	gitIn(t, fresh, "init", "-q", "-b", "main")
	if got, want := look(fresh, "me/fresh"), mustJSON(t, []relinked{{fresh, []string{pushesThere + "Home"}}}); got != want {
		t.Errorf("open for a new repository: %s, want %s", got, want)
	}
}

// A repository for an unlinked folder links that again too, and for one repository alone only that counts.
func TestWhoPushesOnceARepositoryIsLinked(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop")
	dir := folder(t, home, "work")
	a.LinkFolder(dir)
	let(t, a, all(dir, "o")...)
	q := url.Values{"folder": {dir}, "what": {wire.Repo}, "to": {wire.Yes}, "repo": {"me/shop"}}
	look := func(want ...relinked) {
		t.Helper()
		var got []relinked
		if code, text := inWindow(a, "GET", "/app/folder/change?"+q.Encode(), nil, &got); code != 200 || mustJSON(t, got) != mustJSON(t, append([]relinked{}, want...)) {
			t.Errorf("%d %s, want %+v", code, text, want)
		}
	}
	look()
	let(t, a, wire.Change{Folder: dir, What: wire.Local, To: wire.Yes})
	look(relinked{dir, []string{pushesThere + "Home"}})
	if f := rights.Find(a.Config().Folders, dir); !f.Local || len(f.Repos) > 0 {
		t.Errorf("a look links it: %+v", f)
	}
}

// A folder that loses its own rules goes by the one around it, which can be linked.
func TestWhoPushesWithoutOwnRules(t *testing.T) {
	a, home := newApp(t)
	outer, inner := folder(t, home, "all"), folder(t, home, "all", "client")
	a.LinkFolder(outer)
	a.LinkFolder(inner)
	let(t, a, all(outer, "o")...)
	let(t, a, wire.Change{Folder: inner, What: wire.Local, To: wire.Yes})
	got, err := a.LinksAgain(wire.Change{Folder: inner, What: wire.Link, To: wire.No})
	if want := mustJSON(t, []relinked{{inner, []string{pushesThere + "Home"}}}); err != nil || mustJSON(t, got) != want {
		t.Errorf("%+v %v", got, err)
	}
}

// The question about a proposal says it too, where it links a folder again.
func TestAProposalSaysWhoPushes(t *testing.T) {
	m := newMemoryTest(t, 16<<30)
	home, err := filepath.EvalSymlinks(t.TempDir())
	ok(t, err)
	shop, other := folder(t, home, "shop"), folder(t, home, "other")
	ok(t, m.LinkFolder(shop))
	ok(t, m.LinkFolder(other))
	secret := folder(t, home, "secret")
	ok(t, m.LinkFolder(secret))
	let(t, m.App, append(all(shop, "default"),
		wire.Change{Folder: secret, Account: "default", What: wire.Who, To: wire.No})...)
	let(t, m.App, wire.Change{Folder: shop, What: wire.Local, To: wire.Yes}, wire.Change{Folder: other, What: wire.Direct, To: wire.Yes}, wire.Change{Folder: other, Account: "default", What: wire.Who, To: wire.Yes})
	m.prepare(t.Context(), wire.Command{Session: "asker", Folder: other, Account: "default", Place: wire.Direct, Text: "think"}, agent.Job{Session: "asker", Folder: other, Account: m.Config().Accounts[0]})
	m.until("the asker is at work", func() bool { return slices.Contains(m.opt.Agent.Live(), "asker") })
	input, _ := json.Marshal(map[string]any{"reason": "x", "changes": []wire.Change{{Folder: shop, What: wire.Local, To: wire.No}}})
	out := make(chan string, 1)
	var ask wire.Event
	proposes := func() {
		was := ask.ID
		go func() { text, _ := m.propose("asker", m.works.get("asker"), input); out <- text }()
		m.until("the question", func() bool {
			for _, ev := range m.events("asker") {
				if ev.Kind == wire.Ask {
					ask = ev
				}
			}
			return ask.ID != was
		})
	}
	// A yes is for who stood there.
	proposes()
	let(t, m.App, wire.Change{Folder: secret, What: wire.Always, Allow: kinds.Land + "me/shop", To: wire.Yes})
	m.opt.Agent.Answer("asker", ask.ID, true, true)
	if reply := <-out; !strings.Contains(reply, "changed in the meantime") || !rights.Local(m.Config().Folders, shop) {
		t.Errorf("somebody more merges than the person saw: %s", reply)
	}
	proposes()
	if want := shop + ": " + pushesThere + m.accountName("default"); !strings.Contains(ask.Detail, want) || !ask.Here {
		t.Errorf("only in the window: %v, and it says\n%s\nwant %s", ask.Here, ask.Detail, want)
	}
	if want := shop + ": " + mergesHere + m.accountName("default"); !strings.Contains(ask.Detail, want) {
		t.Errorf("it says\n%s\nwant %s", ask.Detail, want)
	}
	// The agent does not hear what stands in a folder that is closed to it.
	m.opt.Agent.Answer("asker", ask.ID, true, true)
	reply := <-out
	if rights.Local(m.Config().Folders, shop) || !strings.Contains(reply, "in force now") {
		t.Errorf("after a yes: %s", reply)
	}
	for where, text := range map[string]string{"the reply": reply, "the history": strings.Join(m.History(1)[0].Text, "\n"), "the setup": m.showSetup(m.works.get("asker"))} {
		if strings.Contains(text, "me/shop") || strings.Contains(text, "without asking") || strings.Contains(text, "for good") {
			t.Errorf("%s names who goes there: %s", where, text)
		}
	}
}

// The page of a move and the app use the same words for the same thing.
func TestTheWordsOfAMoveAreThoseOfTheApp(t *testing.T) {
	page, err := os.ReadFile("../../web/index.html")
	ok(t, err)
	for _, words := range []string{"Agents may push there without asking", "was approved for good before, and counts here", "With auto mode agents also"} {
		if !strings.Contains(string(page), words) || !strings.Contains(pushesThere+pushesAuto+mergesHere, words) {
			t.Errorf("not in both: %s", words)
		}
	}
}

func mustJSON(t *testing.T, x any) string {
	t.Helper()
	b, err := json.Marshal(x)
	ok(t, err)
	return string(b)
}
