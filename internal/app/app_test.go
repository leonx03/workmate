package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

func TestOutboxOutlivesTheAppAndTheConnection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "outbox.jsonl")
	o, err := openOutbox(path)
	if err != nil {
		t.Fatal(err)
	}
	o.add("s", wire.Event{Kind: wire.Text, Text: "one"})
	o.add("s", wire.Event{Kind: wire.Delta, Text: "unfinished"})
	o.file.Close() // the app is gone before it could send

	if o, err = openOutbox(path); err != nil {
		t.Fatal(err)
	}
	defer o.file.Close()
	o.add("s", wire.Event{Kind: wire.Text, Text: "two"})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var got []string
	fails := 2
	go o.run(ctx, func(_ context.Context, b []byte) error {
		if fails > 0 {
			fails--
			return errors.New("no connection")
		}
		var batch []wire.Posted
		json.Unmarshal(b, &batch)
		for _, p := range batch {
			got = append(got, p.Event.Text)
		}
		return nil
	}, func(context.Context) {})
	o.drained(ctx)
	if len(got) != 2 || got[0] != "one" || got[1] != "two" {
		t.Fatalf("%q", got)
	}
	if st, _ := os.Stat(path); st.Size() != 0 {
		t.Error("the file still holds what was sent")
	}
}

// A step that is not on disk must not pass for one that is.
func TestOutboxTellsWhatItCannotKeep(t *testing.T) {
	path := filepath.Join(t.TempDir(), "outbox.jsonl")
	o, err := openOutbox(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := o.add("s", wire.Event{Kind: wire.Text, Text: "one"}); err != nil {
		t.Fatal(err)
	}
	good := o.file
	if o.file, err = os.Open(path); err != nil { // every write fails now, as on a full disk
		t.Fatal(err)
	}
	if err := o.add("s", wire.Event{Kind: wire.Text, Text: "two"}); err == nil || !o.broken() {
		t.Fatal("it says that a step is kept that is not")
	}
	good.WriteAt([]byte(`{"session":"half a li`), o.size) // what such a write can leave behind
	o.file.Close()
	o.file = good
	if err := o.add("s", wire.Event{Kind: wire.Text, Text: "three"}); err != nil || o.broken() {
		t.Fatal("it does not go on when there is room again", err)
	}
	o.file.Close()
	if o, err = openOutbox(path); err != nil {
		t.Fatal(err)
	}
	defer o.file.Close()
	got := ""
	for _, p := range o.queue {
		got += p.Event.Text + " "
	}
	if got != "one two three " || o.left != 3 {
		t.Errorf("after a crash it knows %q", got)
	}
}

func TestASessionStopsWhenNothingCanBeKept(t *testing.T) {
	m := newMemoryTest(t, 15<<30)
	m.say(t.Context(), "writing0", "think")
	m.until("it is at work", func() bool { return m.opt.Agent.Busy() == 1 })
	m.works.pending.Wait()
	good := m.outbox.file
	bad, err := os.Open(filepath.Join(m.opt.Dir, "outbox.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	m.outbox.file = bad
	if m.record("writing0", wire.Event{Kind: wire.Tool, ID: "t", Tool: "Bash"}) == nil {
		t.Error("no error")
	}
	if got := m.decide("writing0", agent.Action{What: wire.Run, Command: "echo"}); got != wire.No {
		t.Errorf("a command that nobody can write down gets %q", got)
	}
	m.until("it stops and says why", func() bool {
		return m.opt.Agent.Busy() == 0 && slices.ContainsFunc(m.events("writing0"), func(ev wire.Event) bool {
			return ev.Kind == wire.Stopped && strings.Contains(ev.Text, "Make room on the disk")
		})
	})
	m.outbox.disk.Lock()
	m.outbox.file = good
	m.outbox.disk.Unlock()
	bad.Close()
}

// The plan allows 5 milliseconds in Workmate between the agent and the screen.
func TestKeepingAStepIsFast(t *testing.T) {
	o, err := openOutbox(filepath.Join(t.TempDir(), "outbox.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer o.file.Close()
	stop := make(chan struct{})
	var others sync.WaitGroup
	others.Go(func() { // another session keeps its steps at the same time
		for {
			select {
			case <-stop:
				return
			default:
				o.add("other", wire.Event{Kind: wire.Result, Text: "x"})
			}
		}
	})
	var finished, pieces []time.Duration
	for range 200 {
		start := time.Now()
		o.add("s", wire.Event{Kind: wire.Text, Text: "a finished step"})
		finished = append(finished, time.Since(start))
		start = time.Now()
		o.add("s", wire.Event{Kind: wire.Delta, Text: "a piece"})
		pieces = append(pieces, time.Since(start))
	}
	close(stop)
	others.Wait()
	slices.Sort(finished)
	slices.Sort(pieces)
	t.Logf("a finished step: median %v, slowest 1 percent %v; a piece of text: slowest 1 percent %v", finished[100], finished[197], pieces[197])
	if pieces[197] > 5*time.Millisecond {
		t.Error("an answer that comes in waits for the disk")
	}
}
