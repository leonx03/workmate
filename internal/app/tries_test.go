package app

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// triedOn is a try on a made-up day, at an hour.
func triedOn(day, hour int, kind string, waited bool, held string) agent.Tried {
	return agent.Tried{At: time.Date(2030, 1, day, hour, 59, 50, 0, time.Local), Agent: kind, Waited: waited, Held: held}
}

func fileOf(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTheTableOfTries(t *testing.T) {
	path := filepath.Join(t.TempDir(), triesFile)
	x := &tries{path: path}
	for _, y := range []agent.Tried{
		triedOn(1, 9, wire.Claude, false, ""), triedOn(1, 10, wire.Claude, false, ""), triedOn(1, 11, wire.Claude, true, ""),
		triedOn(1, 12, wire.Claude, true, agent.TrySummary), triedOn(1, 13, wire.OpenAI, true, agent.TryTool),
		triedOn(1, 23, wire.OpenAI, true, agent.TryQuestion), // it ends on the next day, and counts for this one
	} {
		x.add(y)
	}
	waits := func(x agent.Tried) agent.Tried { x.Waiting = true; return x }
	x.add(waits(triedOn(1, 15, wire.OpenAI, false, "")))
	x.add(waits(triedOn(1, 16, wire.OpenAI, true, "")))
	x.add(waits(triedOn(1, 17, wire.OpenAI, true, agent.TryQuestion))) // about a merge
	x = &tries{path: path}                                             // the app starts again
	x.add(triedOn(2, 0, wire.OpenAI, true, agent.TryOther))
	x.add(triedOn(1, 14, wire.OpenAI, false, ""))
	x.add(triedOn(2, 1, wire.Own, false, "")) // never
	x.add(triedOn(2, 1, wire.Claude, true, "something else"))
	want := triesHead +
		"2030-01-01  claude-code      4        0           0        2      1        1     0         0      0\n" +
		"2030-01-01  codex            6        3           1        2      1        0     1         2      0\n" +
		"2030-01-02  codex            1        0           0        0      0        0     0         0      1\n"
	if got := fileOf(t, path); got != want {
		t.Errorf("it is\n%s\nand not\n%s", got, want)
	}
	x.close()
	x.add(triedOn(2, 2, wire.Claude, false, ""))
	if got := fileOf(t, path); got != want {
		t.Error("it wrote after the end")
	}
	if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 1 {
		t.Errorf("more than one file: %v", left)
	}
}

func TestTheTableOfTriesForgets(t *testing.T) {
	path := filepath.Join(t.TempDir(), triesFile)
	x := &tries{path: path}
	begin := triedOn(1, 9, wire.Claude, false, "")
	x.add(agent.Tried{At: begin.At.AddDate(9, 0, 0), Agent: wire.Claude}) // from a clock that was wrong
	for i := range 2 * triesDays {
		for _, kind := range []string{wire.Claude, wire.OpenAI} {
			x.add(agent.Tried{At: begin.At.AddDate(0, 0, i), Agent: kind})
		}
	}
	got := fileOf(t, path)
	last := begin.At.AddDate(0, 0, 2*triesDays-1)
	if n := strings.Count(got, "\n20"); n != 2*triesDays || strings.Contains(got, "2039") || !strings.Contains(got, last.Format(time.DateOnly)) ||
		!strings.Contains(got, last.AddDate(0, 0, 1-triesDays).Format(time.DateOnly)) || len(got) > triesMost/2 {
		t.Errorf("%d lines, %d bytes:\n%s", n, len(got), got)
	}
}

// What is broken goes with the next try, and the lines that are whole stay.
func TestABrokenTableOfTries(t *testing.T) {
	whole := "2030-01-01  codex            6        3           1        2      1        0     1         2      0\n"
	want := triesHead + whole + "2030-01-02  claude-code      1        0           0        1      0        0     0         0      0\n"
	for name, text := range map[string]string{
		"no head":        whole,
		"another head":   "My notes\n" + whole,
		"of an editor":   "\ufeff" + strings.ReplaceAll(triesHead+whole, "\n", "\r\n"),
		"cut off":        triesHead + whole + "2030-01-01  claude-code      4        2",
		"no numbers":     triesHead + whole + "2030-01-01  claude-code  a b c d e f g h i\n",
		"does not add":   triesHead + whole + "2030-01-01  claude-code  9 0 0 1 0 0 0 0 0\n",
		"waits too much": triesHead + whole + "2030-01-01  claude-code  2 3 0 2 0 0 0 0 0\n",
		"no after a yes": triesHead + whole + "2030-01-01  claude-code  2 1 1 2 0 0 0 0 0\n",
		"more no":        triesHead + whole + "2030-01-01  claude-code  2 0 1 1 0 1 0 0 0\n",
		"yes after a no": triesHead + whole + "2030-01-01  claude-code  2 2 0 1 0 1 0 0 0\n",
		"below nothing":  triesHead + whole + "2030-01-01  claude-code  0 0 0 1 -1 0 0 0 0\n",
		"another agent":  triesHead + whole + "2030-01-01  secret       1 0 0 1 0 0 0 0 0\n",
		"no day":         triesHead + whole + "2030-13-41  claude-code  1 0 0 1 0 0 0 0 0\n",
		"text behind it": triesHead + whole + "2030-01-01  claude-code  1 0 0 1 0 0 0 0 0 secret\n",
		"not text":       triesHead + whole + "\x00\xff\xfe\x00",
		"far too long":   triesHead + whole + strings.Repeat("secret ", triesMost),
	} {
		path := filepath.Join(t.TempDir(), triesFile)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		(&tries{path: path}).add(triedOn(2, 9, wire.Claude, false, ""))
		if got := fileOf(t, path); got != want {
			t.Errorf("%s: it is\n%s", name, got)
		}
	}

	dir := t.TempDir() // a file that cannot be read or written costs a try, and no more
	(&tries{path: dir}).add(triedOn(2, 9, wire.Claude, false, ""))
	(&tries{path: filepath.Join(dir, "gone", triesFile)}).add(triedOn(2, 9, wire.Claude, false, ""))
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("it left %v", left)
	}
}

// Whatever comes in, the file has only the head, days, the two agents and numbers. The
// head is written out here, so that a new word in it is a choice.
func TestOnlyNumbersInTheTableOfTries(t *testing.T) {
	head := "Could a session at work be let go within 15 seconds?\n" +
		"tries = at-once + later (yes) + summary + tool + question + other (no, because of that).\n" +
		"waiting = how many of those tries began while it only waited for a person. waiting-no = how many of waiting were a no.\n" +
		"Share of no, all:             (summary + tool + question + other) / tries\n" +
		"Share of no, without waiting: (summary + tool + question + other - waiting-no) / (tries - waiting)\n\n" +
		"day         agent        tries  waiting  waiting-no  at-once  later  summary  tool  question  other\n"
	line := regexp.MustCompile(`^\d{4}-\d{2}-\d{2}  (claude-code|codex      )  [ \d]{5}  [ \d]{7}  [ \d]{10}  [ \d]{7}  [ \d]{5}  [ \d]{7}  [ \d]{4}  [ \d]{8}  [ \d]{5}$`)
	path := filepath.Join(t.TempDir(), triesFile)
	x := &tries{path: path}
	words := []string{"", wire.Claude, wire.OpenAI, wire.Own, agent.TrySummary, agent.TryTool, agent.TryQuestion, agent.TryOther, "a secret", "2030-01-01", "/home/anna/x", "s-1\n2030-01-01  codex"}
	any := func() string { return words[rand.IntN(len(words))] }
	var all sync.WaitGroup
	for range 8 { // more sessions at once
		all.Go(func() {
			for range 100 {
				x.add(agent.Tried{At: time.Date(2030, 1, 1+rand.IntN(3), rand.IntN(24), 0, 0, 0, time.Local), Agent: any(), Waiting: rand.IntN(2) == 0, Waited: rand.IntN(2) == 0, Held: any()})
			}
		})
	}
	all.Wait()
	rest, ok := strings.CutPrefix(fileOf(t, path), head)
	if !ok || rest == "" {
		t.Fatalf("another head, or no lines:\n%s", fileOf(t, path))
	}
	for l := range strings.Lines(rest) {
		if !line.MatchString(strings.TrimSuffix(l, "\n")) {
			t.Errorf("this is in it: %q", l)
		}
	}
}

func TestTwoSessionsAtOnceAreBothInTheTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), triesFile)
	x := &tries{path: path}
	var both sync.WaitGroup
	for _, kind := range []string{wire.Claude, wire.OpenAI} {
		both.Go(func() {
			for range 40 {
				x.add(triedOn(1, 9, kind, true, agent.TryTool))
			}
		})
	}
	both.Wait()
	if all, err := x.read(); err != nil || all[triesOf{"2030-01-01", "codex"}] != (triesRow{5: 40}) || all[triesOf{"2030-01-01", "claude-code"}] != (triesRow{5: 40}) {
		t.Errorf("%v, %v", all, err)
	}
}

func TestPrivateSessionsAreNotTried(t *testing.T) {
	a, home := newApp(t)
	a.keep(func(c *Config) { c.Accounts = kindsOfAccount })
	link := func(path string) string { a.LinkFolder(path); return path }
	plain, stays := link(folder(t, home, "work")), link(folder(t, home, "stays"))
	if err := a.ChangeHere(wire.Change{Folder: stays, What: wire.Local, To: wire.Yes}); err != nil {
		t.Fatal(err)
	}
	to := folder(t, home, "Private", "to")
	for name, c := range map[string]struct {
		want bool
		set  func(w *work)
	}{
		"Claude Code":                {true, func(w *work) {}},
		"Codex":                      {true, func(w *work) { w.Account = "g" }},
		"a copy of its own":          {true, func(w *work) { w.Dir = folder(t, home, "copies", "x") }},
		"a name that is like it":     {true, func(w *work) { w.Folder = folder(t, home, "privately", "not-private") }},
		"not known what was before":  {false, func(w *work) { w.Outside = false }},
		"an own model":               {false, func(w *work) { w.Account = "o" }},
		"an account that is gone":    {false, func(w *work) { w.Account = "gone" }},
		"no account":                 {false, func(w *work) { w.Account = "" }},
		"a sandbox":                  {false, func(w *work) { w.Place = wire.Sandbox }},
		"no place":                   {false, func(w *work) { w.Place = "" }},
		"no folder":                  {false, func(w *work) { w.Folder = "" }},
		"a folder that is gone":      {false, func(w *work) { w.Folder = filepath.Join(home, "gone") }},
		"only on this computer":      {false, func(w *work) { w.Folder = stays }},
		"a repository that stays":    {false, func(w *work) { w.Copies = []repoCopy{{Clone: filepath.Join(stays, "x"), Dir: plain}} }},
		"private":                    {false, func(w *work) { w.Folder = folder(t, home, "a", "private") }},
		"in private":                 {false, func(w *work) { w.Folder = folder(t, home, "b", "private", "deep", "er") }},
		"in PRIVATE":                 {false, func(w *work) { w.Folder = folder(t, home, "c", "PRIVATE", "deep") }},
		"its copy is in private":     {false, func(w *work) { w.Dir = to }},
		"a repository is in private": {false, func(w *work) { w.Copies = []repoCopy{{Clone: to, Dir: plain}} }},
		"a link to private": {false, func(w *work) {
			w.Folder = filepath.Join(home, "link")
			if err := os.Symlink(to, w.Folder); err != nil {
				w.Folder = to // Windows does not let everybody make one
			}
		}},
	} {
		w := work{Folder: plain, Account: "c", Place: wire.Direct, Outside: true}
		c.set(&w)
		a.works.change("s", func(x *work) { *x = w })
		if got := a.mayTry("s"); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if a.mayTry("nobody") {
		t.Error("a session that is not known")
	}
	if runtime.GOOS == "windows" && !inPrivate(to+`\.`) {
		t.Error("another way to write it")
	}
}

// Only a conversation of which this app saw the first message surely never had an own model.
func TestAnOwnModelEarlierInTheConversation(t *testing.T) {
	m, home := apartLive(t, wire.ModeAuto)
	m.keep(func(c *Config) {
		c.Accounts = append(c.Accounts, agent.Account{ID: "o", Name: "Home", Kind: wire.Own, URL: "http://127.0.0.1:1"})
	})
	dir := folder(t, home, "work")
	m.LinkFolder(dir)
	say := func(id, account string, f func(c *wire.Command)) bool {
		t.Helper()
		c := wire.Command{Type: wire.User, Session: id, ID: store.NewID(), Folder: dir, Account: account, Place: wire.Direct, Text: "hello"}
		if f != nil {
			f(&c)
		}
		ended := m.count1(id, wire.Done) + m.count1(id, wire.Stopped)
		m.do(t.Context(), c)
		m.until(id+" ended", func() bool {
			return m.count1(id, wire.Done)+m.count1(id, wire.Stopped) > ended && !m.opt.Agent.Working(id)
		})
		return m.mayTry(id)
	}
	before := func(c *wire.Command) { c.History = "User: hello" }
	if !say("new", "c", nil) || !say("new", "c", func(c *wire.Command) { c.Agent = "talk-1" }) || !say("new", "d", before) {
		t.Error("a new conversation with models from outside does not count")
	}
	m.works.change("new", func(w *work) { w.Account, w.Outside = "o", false }) // as the turn of an own model does; see below
	if say("new", "c", before) {
		t.Error("it counts after an own model")
	}
	if say("old", "c", before) || say("old", "c", nil) {
		t.Error("it counts, and nobody knows what was before")
	}
	if say("older", "c", func(c *wire.Command) { c.Agent = "talk-2" }) {
		t.Error("it counts, and its agent was there already")
	}

	// The turn of an own model takes it away, and what comes later does not bring it back.
	m.works.change("mixed", func(w *work) { *w = work{Folder: dir, Account: "c", Place: wire.Direct, Outside: true} })
	say("mixed", "o", before)
	if w := m.works.get("mixed"); w.Account != "o" || w.Outside {
		t.Fatalf("after an own model: %+v", w)
	}
	if say("mixed", "c", before) || say("mixed", "c", nil) {
		t.Error("it counts after an own model")
	}

	again := works{} // it is still so after a restart
	if err := again.open(m.works.path); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"new": false, "old": false, "mixed": false} {
		if got := again.get(id).Outside; got != want {
			t.Errorf("%s: %v on disk", id, got)
		}
	}
	if !say("last", "c", nil) || again.open(m.works.path) != nil || !again.get("last").Outside {
		t.Error("it is not on disk")
	}
	if b, _ := os.ReadFile(m.tries.path); len(b) > 0 {
		t.Error(fmt.Sprintf("without a try there is a table: %s", b))
	}
}
