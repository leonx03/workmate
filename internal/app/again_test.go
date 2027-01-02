package app

import (
	"encoding/json"
	"fmt"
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
		_, text, _, err := a.plan([]wire.Change{{Folder: clone, What: wire.Local, To: wire.No}}) // what a proposal shows
		ok(t, err)
		said := []string{}
		for _, l := range text {
			if l = strings.TrimPrefix(l, clone+": "); strings.HasPrefix(l, "Agents may") || strings.HasPrefix(l, "With auto") || strings.HasPrefix(l, "Merging") {
				said = append(said, l)
			}
		}
		if !slices.Equal(said, x.want) {
			t.Errorf("%s, in a proposal: %q, want %q", x.name, said, x.want)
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
				a.works.change(id, func(is *work) { *is = w })
				level := a.mayPush(w)
				if len(w.Copies) > 0 {
					level = a.mayPushCopy(w, w.Copies[0])
				}
				push = push || level != wire.No && !a.pushAsks(w, clone, level)
				free, _, _, err := a.mergesIn(id, w.Folder, "", "me/shop")
				merge = merge || free && err == nil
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
	let(t, m.App, all(shop, "default")...)
	let(t, m.App, wire.Change{Folder: shop, What: wire.Local, To: wire.Yes}, wire.Change{Folder: other, What: wire.Direct, To: wire.Yes}, wire.Change{Folder: other, Account: "default", What: wire.Who, To: wire.Yes})
	m.prepare(t.Context(), wire.Command{Session: "asker", Folder: other, Account: "default", Place: wire.Direct, Text: "think"}, agent.Job{Session: "asker", Folder: other, Account: m.Config().Accounts[0]})
	m.until("the asker is at work", func() bool { return slices.Contains(m.opt.Agent.Live(), "asker") })
	input, _ := json.Marshal(map[string]any{"reason": "x", "changes": []wire.Change{{Folder: shop, What: wire.Local, To: wire.No}}})
	out := make(chan string, 1)
	go func() { text, _ := m.propose("asker", m.works.get("asker"), input); out <- text }()
	var ask wire.Event
	m.until("the question", func() bool {
		for _, ev := range m.events("asker") {
			if ev.Kind == wire.Ask {
				ask = ev
			}
		}
		return ask.ID != ""
	})
	if want := shop + ": " + pushesThere + m.accountName("default"); !strings.Contains(ask.Detail, want) || !ask.Here {
		t.Errorf("only in the window: %v, and it says\n%s\nwant %s", ask.Here, ask.Detail, want)
	}
	m.opt.Agent.Answer("asker", ask.ID, false, true)
	<-out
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
