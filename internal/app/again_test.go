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
	"time"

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
		{"only by auto mode beside it", slices.Concat([]wire.Change{rule(outer, "o", wire.Who, wire.Yes), rule(clone, "o", wire.Who, wire.Yes)}, all(inner, "o")), []string{pushesAuto + "Home"}},
		{"auto mode, and asking was set where it is linked", slices.Concat([]wire.Change{rule(outer, "o", wire.Who, wire.Yes), rule(clone, "o", wire.Who, wire.Yes), rule(outer, "o", wire.Push, wire.Asks)}, all(inner, "o")), nil},
		{"auto mode, and asking was set in the clone", slices.Concat([]wire.Change{rule(outer, "o", wire.Who, wire.Yes), rule(clone, "o", wire.Who, wire.Yes), rule(clone, "o", wire.Push, wire.Asks)}, all(inner, "o")), nil},
		{"all on yes", every, []string{pushesThere + "Home"}},
		{"merging was approved for good", append(slices.Clone(every), lands), []string{pushesThere + "Home", mergesHere + "Home"}},
		{"merging was approved for good, without auto mode", append(slices.Clone(every), lands, auto(outer, wire.No), auto(inner, wire.No), auto(clone, wire.No)), []string{pushesThere + "Home"}},
		{"all on yes only in the clone", slices.Concat(all(clone, "o"), only(clone), []wire.Change{lands}), []string{pushesThere + "Home", mergesHere + "Home"}},
		{"never in the clone", append(slices.Clone(every), lands, rule(clone, "o", wire.Who, wire.No)), []string{mergesHere + "Home"}}, // by the tool, from the folder around it
		{"never anywhere", append(slices.Clone(every), lands, rule(outer, "o", wire.Who, wire.No), rule(inner, "o", wire.Who, wire.No), rule(clone, "o", wire.Who, wire.No)), nil},
		{"all on yes only beside it, and a command names the repository", named, []string{pushesAuto + "Home", mergesHere + "Home"}},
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

// TestWhoMergesByAnyRules compares the names with what decide and the merge tool let sessions do, for
// many sets of rules, before and after a clone is linked again.
func TestWhoMergesByAnyRules(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop")
	outer, inner, other := folder(t, home, "all"), folder(t, home, "all", "client"), folder(t, home, "other")
	clone := filepath.Join(outer, "shop")
	a.LinkFolder(outer)
	a.LinkFolder(inner)
	a.LinkFolder(other)
	let(t, a, link(outer, "me/shop", wire.Yes))
	a.getRepos(t.Context())
	a.LinkFolder(clone)
	dirs := []string{outer, inner, other, clone}
	begin := rights.Clone(a.Config().Folders)
	r := rand.New(rand.NewPCG(1, 2))
	some, none, never := 0, 0, 0
	holds := func(list []wire.Folder) { // without what a change writes to the disk
		a.mu.Lock()
		a.cfg.Folders = list
		a.mu.Unlock()
	}
	mode(t, a, wire.ModeAuto)
	for n := range 40 {
		if n == 20 {
			mode(t, a, wire.ModeAsk)
		}
		list := rights.Clone(begin)
		for i := range list {
			list[i].Always, list[i].Set = map[string][]string{}, nil
		}
		holds(rights.Fill(list, a.setting()))
		rules := []wire.Change{{Folder: outer, What: wire.Always, Allow: kinds.Land + "me/shop", To: wire.Yes},
			{Folder: outer, What: wire.Always, Allow: kinds.Land + "me/else", To: wire.Yes}} // that is linked nowhere
		for _, dir := range dirs {
			for _, account := range []string{"c", "o"} {
				if r.IntN(2) == 0 {
					rules = append(rules, all(dir, account)...)
				}
				for range r.IntN(3) {
					what := []string{wire.Who, wire.Write, wire.Run, wire.Push}[r.IntN(4)]
					rules = append(rules, wire.Change{Folder: dir, Account: account, What: what, To: []string{wire.Asks, wire.No}[r.IntN(2)]})
				}
			}
		}
		list, _, _, err := a.planned(append(rules, wire.Change{Folder: clone, What: wire.Local, To: wire.Yes}), true)
		ok(t, err)
		holds(list)
		old, now, err := a.wouldBe(wire.Change{Folder: clone, What: wire.Local, To: wire.No})
		ok(t, err)
		got := a.relinks(old, now, insideGit())
		if len(got) != 1 {
			t.Fatalf("%d: %+v", n, got)
		}
		does := func() map[string]bool {
			out := map[string]bool{}
			for i, dir := range dirs {
				for _, account := range []string{"c", "o"} {
					w, id := work{Folder: dir, Account: account, Place: wire.Direct, Uses: []string{account + " "}}, fmt.Sprint(account, i)
					if dir == outer || dir == inner {
						w.Copies = []repoCopy{{Repo: "me/shop", Clone: clone}}
						if keepsCopies(a.Config().Folders, w) != nil || rights.ReposFor(a.Config().Folders, dir, account, "") == nil || !rights.LetsClone(a.Config().Folders, clone, dir, account, "") {
							w.Copies = nil // a new session gets none
						}
					}
					a.works.mu.Lock()
					a.works.all[id] = &w // not on the disk
					a.works.mu.Unlock()
					for _, repo := range []string{"me/shop", "me/else"} {
						free, _, _, err := a.mergesIn(id, dir, "", repo)
						out[id+repo] = a.decide(id, mergeBy(dir, repo)) == wire.Yes || repo == "me/shop" && dir != other && free && err == nil
					}
				}
			}
			return out
		}
		before := does()
		holds(now)
		after := does()
		var want []string
		for _, repo := range []string{"me/else", "me/shop"} {
			want = nil
			for id, yes := range after {
				if account := id[:1]; strings.HasSuffix(id, repo) && yes && !before[id] && !slices.Contains(want, account) {
					want = append(want, account)
				}
			}
			slices.Sort(want)
			if is := got[0].Merge[repo]; !slices.Equal(is, want) {
				t.Errorf("%d: for %s it names %q, and %q merge; rules %+v", n, repo, is, want, rules)
			}
		}
		if some, none = some+min(len(want), 1), none+max(1-len(want), 0); rights.Of(rights.Around(now, clone), "o").Use == wire.No {
			never++
		}
	}
	if some < 10 || none < 6 || never < 3 {
		t.Errorf("the rules say too little: %d with a name, %d without, %d with never", some, none, never)
	}
}

// Git is asked once for each folder, and what it does not say in time is not taken for an answer.
func TestGitThatDoesNotAnswerIsSaid(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop")
	outer := folder(t, home, "all")
	inner := folder(t, outer, "client")
	a.LinkFolder(outer)
	a.LinkFolder(inner)
	let(t, a, link(inner, "me/shop", wire.Yes))
	a.getRepos(t.Context())
	clone := filepath.Join(inner, "shop")
	a.LinkFolder(clone)
	// A session with a copy may not push, and one in a repository that the folder is itself may.
	let(t, a, append(slices.Concat(all(inner, "o"), all(inner, "c")),
		wire.Change{Folder: clone, Account: "o", What: wire.Push, To: wire.No}, wire.Change{Folder: clone, Account: "c", What: wire.Push, To: wire.No})...)
	let(t, a, wire.Change{Folder: inner, What: wire.Local, To: wire.Yes})
	old, now, err := a.wouldBe(wire.Change{Folder: inner, What: wire.Local, To: wire.No})
	ok(t, err)
	asked := map[string]int{}
	a.relinks(old, now, func(path string) (bool, bool) { asked[path]++; return false, true })
	if len(asked) != 1 || asked[inner] == 0 {
		t.Fatalf("git is not asked about it: %v", asked)
	}
	const unsure = "Git did not answer in time. So these are all who may go there, and it can be fewer"
	says := func() string { return mustJSON(t, a.relinked(a.relinks(old, now, insideGit()))) }
	if got := says(); strings.Contains(got, "did not answer") {
		t.Errorf("git answered, and it says %s", got)
	}
	was := aboutTime
	aboutTime = time.Nanosecond
	defer func() { aboutTime = was }()
	if got := says(); !strings.Contains(got, unsure) || !strings.Contains(got, "Claude and Home") {
		t.Errorf("git did not answer, and it says %s", got)
	}
	look := insideGit()
	if _, known := look(inner); known {
		t.Error("no answer is taken for one")
	}
	aboutTime = was
	look = insideGit()
	is, known := look(home)
	gitIn(t, home, "init", "-q")
	if again, _ := look(home); is || !known || again {
		t.Errorf("it asks twice about a folder: %v %v %v", is, known, again)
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
