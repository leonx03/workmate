package store

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// looked is a look at a pull request.
func looked(commit, state string) wire.PR {
	p := wire.PR{Repo: "a/b", Number: 1, State: wire.Review, Commit: commit, Checks: state}
	if state != "" {
		p.Runs = []wire.Check{{Name: "test", State: state}}
	}
	return p
}

// An end of checks has a mark with the step that brought it, once, and it is the same
// after a new start.
func TestTheEndOfChecksIsMarked(t *testing.T) {
	const run, pass, fail = wire.ChecksRunning, wire.ChecksPassed, wire.ChecksFailed
	older := func(p wire.PR) wire.PR { p.Commit, p.Runs = "", nil; return p }
	ready := looked("a1", pass)
	ready.Merge = wire.MergeReady
	gone := looked("a1", "")
	gone.State, gone.Commit = wire.Merged, ""
	is := func(state string, news bool) map[wire.Checked]bool {
		return map[wire.Checked]bool{{Repo: "a/b", Number: 1, Commit: "a1", State: state}: news}
	}
	for what, x := range map[string]struct {
		looks []wire.PR // one without a repository is a list without any
		marks int
		now   map[wire.Checked]bool
	}{
		"they run":                         {[]wire.PR{looked("a1", run)}, 0, nil},
		"passed":                           {[]wire.PR{looked("a1", run), looked("a1", pass)}, 1, is(pass, true)},
		"failed":                           {[]wire.PR{looked("a1", run), looked("a1", fail)}, 1, is(fail, true)},
		"at the first look":                {[]wire.PR{looked("a1", pass)}, 1, is(pass, true)},
		"something else changes":           {[]wire.PR{looked("a1", pass), ready}, 1, is(pass, true)},
		"away, and there again":            {[]wire.PR{looked("a1", pass), {}, looked("a1", pass)}, 1, is(pass, true)},
		"away":                             {[]wire.PR{looked("a1", pass), {}}, 1, nil},
		"they run again":                   {[]wire.PR{looked("a1", fail), looked("a1", run)}, 1, nil},
		"they ran again":                   {[]wire.PR{looked("a1", fail), looked("a1", run), looked("a1", pass)}, 2, is(pass, true)},
		"they ran again between two looks": {[]wire.PR{looked("a1", fail), looked("a1", pass)}, 2, is(pass, true)},
		"a new commit":                     {[]wire.PR{looked("b2", pass), looked("a1", pass)}, 2, is(pass, true)},
		"merged":                           {[]wire.PR{looked("a1", pass), gone}, 1, nil},
		"a newer app says the commit":      {[]wire.PR{older(looked("a1", pass)), looked("a1", pass)}, 0, is(pass, false)},
		"it says that of failed ones":      {[]wire.PR{older(looked("a1", fail)), looked("a1", fail)}, 0, is(fail, false)},
	} {
		for _, together := range []bool{false, true} {
			dir := t.TempDir()
			s := open(t, dir)
			id, _, err := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "hi", "me")
			if err != nil {
				t.Fatal(err)
			}
			evs := []wire.Event{}
			for _, p := range x.looks {
				ev := wire.Event{Kind: wire.PRs, Checks: []wire.Checked{{Repo: "a/b", Number: 9}}} // an app does not say it
				if p.Repo != "" {
					ev.PRs = []wire.PR{p}
				}
				evs = append(evs, ev)
			}
			out := []wire.Event{}
			for len(evs) > 0 {
				n := 1
				if together {
					n = len(evs)
				}
				got, err := s.Append(id, evs[:n]...)
				if err != nil {
					t.Fatal(err)
				}
				out, evs = append(out, got...), evs[n:]
			}
			marks := 0
			for _, ev := range out {
				marks += len(ev.Checks)
			}
			if marks != x.marks {
				t.Errorf("%s, together %v: %d marks, not %d", what, together, marks, x.marks)
			}
			for range 2 {
				if got := s.Checked(id); !maps.Equal(got, x.now) {
					t.Errorf("%s, together %v: %v, not %v", what, together, got, x.now)
				}
				s = open(t, dir)
			}
		}
	}
}

// What ended before the server marked it has no mark, also after more looks. Only when
// the checks ran once more it gets one.
func TestOldChecksHaveNoMark(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, _, err := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "hi", "me")
	if err != nil {
		t.Fatal(err)
	}
	unmarked(t, dir, id, looked("a1", wire.ChecksRunning), looked("a1", wire.ChecksPassed))
	s = open(t, dir)
	c := wire.Checked{Repo: "a/b", Number: 1, Commit: "a1", State: wire.ChecksPassed}
	want := func(what string, news bool) {
		t.Helper()
		if got := s.Checked(id); !maps.Equal(got, map[wire.Checked]bool{c: news}) {
			t.Errorf("%s: %v", what, got)
		}
	}
	want("after the update", false)
	ready := looked("a1", wire.ChecksPassed)
	ready.Merge = wire.MergeReady
	s.Append(id, wire.Event{Kind: wire.PRs, PRs: []wire.PR{ready}})
	want("one more look", false)
	s.Append(id, wire.Event{Kind: wire.PRs, PRs: []wire.PR{looked("a1", wire.ChecksRunning)}}, wire.Event{Kind: wire.PRs, PRs: []wire.PR{ready}})
	want("they ran again", true)
}

// unmarked writes looks as a server from before the marks did.
func unmarked(t *testing.T, dir, id string, looks ...wire.PR) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(dir, id+".jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, p := range looks {
		line, err := json.Marshal(wire.Event{Kind: wire.PRs, PRs: []wire.PR{p}, At: 1})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(append(line, '\n')); err != nil {
			t.Fatal(err)
		}
	}
}

// A lead knows an end once a message told it, also after a new start, and each way to end
// apart.
func TestWhatALeadKnowsOfChecks(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, _, err := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Role: wire.Lead}, "hi", "me")
	if err != nil {
		t.Fatal(err)
	}
	c := wire.Checked{Repo: "a/b", Number: 1, Commit: "a1", State: wire.ChecksFailed}
	if s.Knows(id, c) {
		t.Error("it knows it already")
	}
	s.Append(id, wire.Event{Kind: wire.User, From: "kid", By: wire.Self, Checks: []wire.Checked{c}})
	for range 2 {
		passed := c
		if passed.State = wire.ChecksPassed; !s.Knows(id, c) || s.Knows(id, passed) {
			t.Error("it does not know just that one")
		}
		s = open(t, dir)
	}
}
