package app

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// How often a session at work could be let go within 15 seconds; see internal/agent/tries.go.
// Only numbers are kept, for each day and each agent, in a table that a person can read.
// It stays on this computer, and goes away again once #254 is decided.

const (
	triesFile = "quiet-tries.txt"
	triesDays = 90       // how long they are kept
	triesMost = 64 << 10 // bytes that are read; the table is much smaller
	triesHead = "Could a session at work be let go within 15 seconds? at-once and later: yes. The last four: no, because of that.\n\n" +
		"day         agent        tries  at-once  later  summary  tool  question  other\n"
	triesLine = "%-10s  %-11s  %5d  %7d  %5d  %7d  %4d  %8d  %5d\n"
)

var (
	triesAgents = map[string]string{wire.Claude: "claude-code", wire.OpenAI: "codex"}
	triesKinds  = []string{agent.TrySummary, agent.TryTool, agent.TryQuestion, agent.TryOther} // as in the head
)

type triesOf struct{ day, agent string }

// triesRow has the numbers of one line: at once, later, and one for each of the kinds.
type triesRow [6]int

func (r triesRow) all() (n int) {
	for _, x := range r {
		n += x
	}
	return n
}

// tries keeps the table. An error in it only loses a try, and nobody hears of it.
type tries struct {
	mu   sync.Mutex
	path string
	over bool // the app ends
}

func (t *tries) add(x agent.Tried) {
	t.mu.Lock()
	defer t.mu.Unlock()
	name, column := triesAgents[x.Agent], 0
	if x.Held != "" {
		column = 2 + slices.Index(triesKinds, x.Held)
	} else if x.Waited {
		column = 1
	}
	all, err := t.read()
	if t.over || name == "" || x.Held != "" && column < 2 || err != nil {
		return
	}
	at := triesOf{x.At.Format(time.DateOnly), name}
	row := all[at]
	row[column]++
	all[at] = row
	// Also not what is from after now, from a clock that was wrong: that would stay for years.
	first, last := x.At.AddDate(0, 0, 1-triesDays).Format(time.DateOnly), x.At.AddDate(0, 0, 1).Format(time.DateOnly)
	maps.DeleteFunc(all, func(k triesOf, _ triesRow) bool { return k.day < first || k.day > last })
	store.WriteFile(t.path, []byte(triesText(all)))
}

// close waits for a write that is under way. After it there is none.
func (t *tries) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.over = true
}

// read gives the lines that are whole. All else in the file goes with the next write. If it
// is there and cannot be read, it is left alone.
func (t *tries) read() (map[triesOf]triesRow, error) {
	all := map[triesOf]triesRow{}
	f, err := os.Open(t.path)
	if errors.Is(err, fs.ErrNotExist) {
		return all, nil
	} else if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, triesMost))
	if err != nil {
		return nil, err
	}
	for line := range strings.Lines(string(b)) {
		if at, row, ok := triesRead(line); ok {
			all[at] = row
		}
	}
	return all, nil
}

// triesRead takes nothing but a day, one of the two agents and numbers that add up.
func triesRead(line string) (at triesOf, row triesRow, ok bool) {
	parts := strings.Fields(line)
	if len(parts) != 3+len(row) {
		return at, row, false
	}
	day, err := time.Parse(time.DateOnly, parts[0])
	if err != nil || !slices.Contains(slices.Collect(maps.Values(triesAgents)), parts[1]) {
		return at, row, false
	}
	n := [1 + len(row)]int{}
	for i, s := range parts[2:] {
		x, err := strconv.ParseUint(s, 10, 24)
		if err != nil {
			return at, row, false
		}
		n[i] = int(x)
	}
	row = triesRow(n[1:])
	return triesOf{day.Format(time.DateOnly), parts[1]}, row, row.all() == n[0]
}

func triesText(all map[triesOf]triesRow) string {
	var b strings.Builder
	b.WriteString(triesHead)
	for _, k := range slices.SortedFunc(maps.Keys(all), func(a, b triesOf) int { return strings.Compare(a.day+a.agent, b.day+b.agent) }) {
		r := all[k]
		fmt.Fprintf(&b, triesLine, k.day, k.agent, r.all(), r[0], r[1], r[2], r[3], r[4], r[5])
	}
	return b.String()
}

// mayTry reports whether a session may be in that count. Private ones are not, not even as a
// number: those with an own model, now or earlier, those whose work stays on this computer,
// and those in a folder called private. What is not sure does not count.
func (a *App) mayTry(session string) bool {
	w := a.works.get(session)
	known := slices.ContainsFunc(a.Config().Accounts, func(x agent.Account) bool {
		return x.ID == w.Account && (x.Kind == wire.Claude || x.Kind == wire.OpenAI)
	})
	if !w.Outside || !known || w.Place != wire.Direct || w.Folder == "" || a.staysHere(w) {
		return false
	}
	places := []string{w.Folder, w.Dir}
	for _, x := range w.Copies {
		places = append(places, x.Clone, x.Dir)
	}
	return !slices.ContainsFunc(places, func(p string) bool { return p != "" && inPrivate(p) })
}

// inPrivate reports whether a path is, or leads to, a folder called private or something in
// one. It also says yes if that is not known.
func inPrivate(path string) bool {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return true
	}
	return slices.ContainsFunc(slices.Concat([]string{path, real}, names(path), allNames(path)), func(p string) bool {
		return slices.ContainsFunc(strings.FieldsFunc(p, func(c rune) bool { return c == '/' || c == '\\' }), func(name string) bool {
			return strings.EqualFold(strings.TrimRight(name, ". "), "private")
		})
	})
}
