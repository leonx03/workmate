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
