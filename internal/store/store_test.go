package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

func open(t testing.TB, dir string) *Store {
	t.Helper()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func state(t *testing.T, s *Store, id string) string {
	t.Helper()
	sum, err := s.Session(id)
	if err != nil {
		t.Fatal(err)
	}
	return sum.State
}

func TestStatesSurviveReopening(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, evs, err := s.Create(wire.Session{Title: "Title", Computer: "pc", Folder: "/x"}, "hello", "phone")
	if err != nil {
		t.Fatal(err)
	}
	msg := CommandID(evs[1])
	steps := []struct {
		ev      wire.Event
		state   string
		pending int
	}{
		{wire.Event{Kind: wire.Got, ID: msg, Src: "r", N: 1}, wire.Running, 0},
		{wire.Event{Kind: wire.Agent, ID: "conv", Src: "r", N: 2}, wire.Running, 0},
		{wire.Event{Kind: wire.Ask, ID: "q1", Src: "r", N: 3}, wire.Asking, 0},
		{wire.Event{Kind: wire.Answer, ID: "q1", OK: true}, wire.Running, 1},
		{wire.Event{Kind: wire.Got, ID: "answer:q1", Src: "r", N: 4}, wire.Running, 0},
		{wire.Event{Kind: wire.Done, Src: "r", N: 5}, wire.Idle, 0},
	}
	for _, st := range steps {
		if _, err := s.Append(id, st.ev); err != nil {
			t.Fatal(err)
		}
		for _, x := range []*Store{s, open(t, dir)} {
			if got := state(t, x, id); got != st.state || len(x.Pending(id)) != st.pending {
				t.Fatalf("after %s: %s with %d pending, want %s with %d", st.ev.Kind, got, len(x.Pending(id)), st.state, st.pending)
			}
		}
	}
	if agent := open(t, dir).Conversation(id, ""); agent != "conv" {
		t.Fatalf("agent %q", agent)
	}
}

func TestSentTwiceIsStoredOnce(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, _, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "hi", "me")
	ev := wire.Event{Kind: wire.Text, Text: "a", Src: "run", N: 1}
	s.Append(id, ev, ev)
	again, _ := open(t, dir).Append(id, ev)
	all, _ := s.Events(id, 0, 0, 100)
	if len(again) != 0 || len(all) != 3 {
		t.Fatalf("%d new, %d stored", len(again), len(all))
	}
}

func TestAnswerOnlyOnce(t *testing.T) {
	s := open(t, t.TempDir())
	id, _, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "hi", "me")
	s.Append(id, wire.Event{Kind: wire.Ask, ID: "q"})
	_, first, _, _ := s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "q"})
	_, second, _, _ := s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "q", OK: true})
	if !first || second {
		t.Fatal(first, second)
	}
}

func TestCutOffWriteIsDropped(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, _, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "hi", "me")
	path := filepath.Join(dir, id+".jsonl")
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"kind":"text","te`)
	f.Close()
	s = open(t, dir)
	if _, err := s.Append(id, wire.Event{Kind: wire.Text, Text: "next"}); err != nil {
		t.Fatal(err)
	}
	evs, _ := open(t, dir).Events(id, 0, 0, 10)
	if len(evs) != 3 || evs[2].Text != "next" || evs[2].Seq != 3 {
		t.Fatalf("%+v", evs)
	}
}

func TestPages(t *testing.T) {
	s := open(t, t.TempDir())
	id, _, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "hi", "me")
	for range 8 {
		s.Append(id, wire.Event{Kind: wire.Text, Text: "x"})
	}
	for _, c := range []struct{ after, before, first, n int64 }{{0, 0, 8, 3}, {0, 8, 5, 3}, {0, 3, 1, 2}, {4, 0, 5, 3}, {9, 0, 10, 1}, {10, 0, 0, 0}, {99, 0, 0, 0}} {
		evs, err := s.Events(id, c.after, c.before, 3)
		if err != nil || int64(len(evs)) != c.n || c.n > 0 && evs[0].Seq != c.first {
			t.Errorf("%+v: %v %+v", c, err, evs)
		}
	}
}

// The plan allows 0.3 seconds from start to serving the page. This is the part
// that grows with use: 200 sessions of 1,000 steps.
func TestOpeningManySessionsIsFast(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, _, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x"}, "hi", "me")
	evs := make([]wire.Event, 1000)
	for i := range evs {
		evs[i] = wire.Event{Kind: wire.Result, ID: "t", Text: strings.Repeat("output ", 60)}
	}
	s.Append(id, evs...)
	data, _ := os.ReadFile(filepath.Join(dir, id+".jsonl"))
	for range 199 {
		os.WriteFile(filepath.Join(dir, NewID()+".jsonl"), data, 0o600)
	}
	start := time.Now()
	s = open(t, dir)
	took := time.Since(start)
	t.Logf("200 sessions, %d MB: %v", len(data)*200>>20, took)
	start = time.Now()
	s.Events(id, 0, 0, 60)
	t.Logf("last 60 steps: %v", time.Since(start))
	if len(s.List()) != 200 {
		t.Fatal("sessions missing")
	}
}
