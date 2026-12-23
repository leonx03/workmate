package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

func TestOnlyATestFolderCanBeLinked(t *testing.T) {
	real := t.TempDir()
	os.WriteFile(filepath.Join(real, "work.txt"), nil, 0o600)
	if _, err := linkable(real); err == nil {
		t.Error("a folder with work in it was accepted")
	}
	link := filepath.Join(t.TempDir(), "link")
	if os.Symlink(real, link) == nil {
		if _, err := linkable(link); err == nil {
			t.Error("a link to a folder with work in it was accepted")
		}
	}
	empty := t.TempDir()
	path, err := linkable(empty)
	if err != nil {
		t.Fatal(err)
	}
	if err := mark(path); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(empty, "made-by-agent.txt"), nil, 0o600)
	if _, err := linkable(empty); err != nil {
		t.Error("the test folder is refused after use: ", err)
	}
}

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
