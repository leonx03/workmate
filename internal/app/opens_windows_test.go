package app

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// opensNothing puts a made-up network in place and gives what was opened on another
// computer since the last time it was asked.
func opensNothing(t *testing.T) (opened func() []string) {
	madeUpNetwork(t, nil, nil)
	list, name, follow := []string{}, nameOf, follows
	theirs := func(path string) bool {
		s, ok := shareOf(path)
		return ok && s.host == "files" || strings.EqualFold(path[:2], "P:")
	}
	nameOf = func(path string) string {
		if theirs(path) {
			list = append(list, path)
			return path
		}
		return name(path)
	}
	follows = func(path string) (string, error) {
		if theirs(path) {
			list = append(list, path)
			return filepath.Clean(path), nil
		}
		return follow(path)
	}
	t.Cleanup(func() { follows = follow })
	return func() []string {
		out := list
		list = nil
		return out
	}
}

// linkedAs puts a folder on the network on the list, as if a person linked it.
func linkedAs(a *App, path string, r wire.Rule) {
	a.keep(func(c *Config) {
		c.Folders = slices.DeleteFunc(slices.Clone(c.Folders), func(f wire.Folder) bool { return f.Path == path })
		c.Folders = append(c.Folders, wire.Folder{Path: path, Direct: true, Who: map[string]wire.Rule{"o": r}, Always: map[string][]string{"o": {kinds.Any, kinds.Auto}}})
	})
}

// TestAPathOnTheNetworkIsOnlyOpenedWhenAllowed: what is not free is judged without a
// look at the other computer. What a person linked works as ever.
func TestAPathOnTheNetworkIsOnlyOpenedWhenAllowed(t *testing.T) {
	a, home := newApp(t)
	dir := folder(t, home, "work")
	if err := a.LinkFolder(dir); err != nil {
		t.Fatal(err)
	}
	atWork(a, dir, false)
	opened := opensNothing(t)
	places := []string{`P:\shop\x.txt`, `P:/shop/x.txt`, `\\files\team\shop\x.txt`, `//files/team/shop/x.txt`, `\\?\UNC\files\team\shop\x.txt`, `\\?\P:\shop\x.txt`, `\\.\Global\UNC\files\team\shop\x.txt`}
	link := filepath.Join(dir, "link")
	if exec.Command("cmd", "/c", "mklink", "/D", link, `P:\shop`).Run() == nil { // needs a right that not each user has
		places = append(places, filepath.Join(link, "x.txt"))
	}
	follow := follows
	follows = func(path string) (string, error) { // the real disk does not have what this link leads to
		if rest, ok := strings.CutPrefix(path, link); ok {
			path = `P:\shop` + rest
		}
		return follow(path)
	}
	answers := func(what string, want [4]string, looks bool) {
		t.Helper()
		for _, p := range places {
			got := ruleAnswers(a, p)
			write := agent.Action{What: wire.Write, Paths: []string{p}}
			kind := a.kindsOf("s", write)
			a.why("s", write)
			a.why("s", agent.Action{What: wire.Run, Command: "Get-Content '" + p + "'", Power: true})
			if got != want {
				t.Errorf("%s: %s: %q, not %q", what, p, got, want)
			}
			if list := opened(); !looks && len(list) > 0 {
				t.Errorf("%s: %s: opened %q", what, p, list)
			}
			if asks := []string{kinds.Folder + `P:\shop`}; what == "a folder that asks" && !slices.Equal(kind, asks) {
				t.Errorf("%s: %s: a person can approve %q, not %q", what, p, kind, asks)
			}
		}
	}
	yes := wire.Rule{Use: wire.Yes, Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes}
	never, asks := yes, yes
	never.Use, asks.Use = wire.No, wire.Asks

	answers("where commands ask", [4]string{wire.No, wire.No, wire.Asks, wire.Asks}, false)
	in, _ := json.Marshal(map[string]string{"path": `P:\shop\x.txt`})
	a.call("s", "", "read_outside", in) // nobody answers, so that is a no
	in, _ = json.Marshal(map[string]any{"reason": "x", "changes": []any{map[string]string{"what": wire.Link, "to": wire.Yes, "folder": `P:\shop`}}})
	a.call("s", "", "propose_setup", in)
	ended, end := context.WithCancel(context.Background())
	end() // so that the question goes nowhere: there is no server
	if _, err := a.farRead(ended, &far{Far: wire.Far{Path: `P:\shop\x.txt`}}); err == nil {
		t.Error("it is read for another computer without an answer")
	}
	if list := opened(); len(list) > 0 {
		t.Errorf("before an answer: opened %q", list)
	}

	atWork(a, dir, true)
	answers("where commands go on", [4]string{wire.Yes, wire.Yes, wire.Yes, wire.Yes}, true)
	linkedAs(a, `P:\shop`, never)
	answers("a folder that is never", [4]string{wire.No, wire.No, wire.No, wire.No}, false)
	linkedAs(a, `P:\shop`, asks)
	answers("a folder that asks", [4]string{wire.No, wire.No, wire.Asks, wire.Asks}, false)
	a.works.change("s", func(w *work) { w.Allow = []string{"o " + kinds.Folder + `P:\shop`} })
	answers("after a yes", [4]string{wire.Yes, wire.Yes, wire.Yes, wire.Yes}, true)
	a.works.change("s", func(w *work) { w.Allow = nil })
	linkedAs(a, `P:\shop`, yes)
	answers("a linked folder", [4]string{wire.Yes, wire.Yes, wire.Yes, wire.Yes}, true)
}

// TestALookGoesByWhatWasSeen: only the action is kept with a question. Made from that
// again, the look still knows what the person saw, also if the path leads elsewhere now.
func TestALookGoesByWhatWasSeen(t *testing.T) {
	a, home := newApp(t)
	dir := folder(t, home, "work")
	if err := a.LinkFolder(dir); err != nil {
		t.Fatal(err)
	}
	atWork(a, dir, false)
	opensNothing(t)
	const path = `P:\shop\x.txt`
	act := agent.Action{What: wire.Write, Paths: []string{path}, Led: map[string]string{}}
	if a.after("s", act) == nil || len(act.Led) != 1 {
		t.Fatalf("what was seen is not kept: %q", act.Led)
	}
	if really, ok := a.after("s", act)(); !ok || len(really) > 0 {
		t.Errorf("the same place is asked anew: %q, %v", really, ok)
	}
	act.Led[path] = `P:\old\x.txt`
	after := a.after("s", act)
	if really, ok := after(); !ok || !slices.Equal(really, []string{path}) {
		t.Errorf("another place than the person saw goes on: %q, %v", really, ok)
	}
	if really, ok := after(); !ok || len(really) > 0 {
		t.Errorf("it is asked twice: %q, %v", really, ok)
	}
}

// TestWhatIsLookedAtAfterAYes: only then it is known what is there, and what is
// closed or never stays so.
func TestWhatIsLookedAtAfterAYes(t *testing.T) {
	a, home := newApp(t)
	dir := folder(t, home, "work")
	made(t, home, ".aws", "id")
	if err := a.LinkFolder(dir); err != nil {
		t.Fatal(err)
	}
	w := atWork(a, dir, false)
	opened := opensNothing(t)
	write := func(p string) agent.Action { return agent.Action{What: wire.Write, Paths: []string{p}} }
	if a.after("s", write(filepath.Join(home, "x.txt"))) != nil {
		t.Error("something on this disk is looked at once more")
	}
	after := a.after("s", write(`P:\shop\x.txt`))
	if got := a.really("s", `P:\shop\x.txt`); got != `P:\shop\x.txt` || after == nil || len(opened()) > 0 {
		t.Fatalf("before a yes: %q", got)
	}
	if really, ok := after(); !ok || len(really) > 0 || len(opened()) == 0 {
		t.Errorf("an ordinary file does not go on after a yes: %q", really)
	}
	ask, at := nameOf, ""
	nameOf = func(path string) string {
		if s, ok := shareOf(path); ok && s.host == "files" || path[:2] == "P:" {
			return at
		}
		return ask(path)
	}
	// By another name of the same place it goes on. Another place is asked, once each.
	for _, x := range []struct {
		at     string
		really []string
	}{{at: `\\files\team\shop\x.txt`}, {`\\files\team\other\x.txt`, []string{`\\files\team\other\x.txt`}}, {at: `\\files\team\other\x.txt`}, {`\\files\team\third\x.txt`, []string{`\\files\team\third\x.txt`}}} {
		at = x.at
		if really, ok := after(); !ok || !slices.Equal(really, x.really) {
			t.Errorf("it is really %s: %q, %v", at, really, ok)
		}
	}
	linkedAs(a, `P:\never`, wire.Rule{Use: wire.No, Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes})
	at = `\\files\team\never\x.txt`
	if _, ok := after(); ok {
		t.Error("a folder that is never goes on after a yes")
	}
	at = filepath.Join(home, ".aws", "id")
	if _, ok := after(); ok {
		t.Error("a closed place goes on after a yes")
	}
	if real, err := a.opened(w, `P:\shop\x.txt`); err != nil || !shuts(a.closed(), real) {
		t.Errorf("it is not known as closed: %s, %v", real, err)
	}
	a.works.change("s", func(w *work) { w.Reads = []string{`P:\shop`} })
	if got := a.decide("s", agent.Action{What: "Read", Paths: []string{`P:\shop\x.txt`}}); got != wire.No {
		t.Errorf("reading it after a yes for the folder: %s", got)
	}
}
