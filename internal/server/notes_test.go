package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

func TestNotes(t *testing.T) {
	n := newNet(t)
	n.join("pc", "key")
	n.join("phone", "")
	rule := wire.Note{Kind: wire.Instructions, Text: "be kind"}
	write := func(peer, key string, was int64, note wire.Note) int {
		return n.do(peer, key, "POST", "/api/notes", wire.NoteChange{Note: note, Was: was})
	}
	if got := write("phone", "", 0, rule); got != 200 {
		t.Fatal(got)
	}
	rule.Text = "be quick"
	if got := write("phone", "", 0, rule); got != 409 {
		t.Errorf("over a version that nobody saw: %d", got)
	}
	if got := write("pc", "key", 1, rule); got != 200 {
		t.Errorf("from the app: %d", got)
	}
	if got := write("phone", "", 2, wire.Note{Kind: "rule", Text: "x"}); got != 400 {
		t.Errorf("another kind: %d", got)
	}
	if st := n.srv.state(); len(st.Notes) != 1 || st.Notes[0].Text != "" {
		t.Errorf("the page gets %+v", st.Notes)
	}
	if got := write("phone", "", 2, wire.Note{Kind: wire.Instructions, Gone: true}); got != 200 {
		t.Fatal(got)
	}
	if got := write("phone", "", 0, rule); got != 200 {
		t.Errorf("again after it was removed: %d", got)
	}

	// A line that was cut off by a crash spoils only itself.
	path := filepath.Join(n.srv.opt.Dir, "notes.jsonl")
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"kind":"skill","te`)
	f.Close()
	book, err := openNotes(path)
	if err != nil || len(book.all) != 4 || len(book.now()) != 1 || book.now()[0].N != 4 || book.last(1)[0].By == "" {
		b, _ := json.Marshal(book.all)
		t.Errorf("%s %v", b, err)
	}
	if err := book.add(wire.NoteChange{Note: wire.Note{Kind: wire.MemoryNote, Name: "a", Text: "b"}}); err != nil {
		t.Fatal(err)
	}
	if book, _ = openNotes(path); len(book.now()) != 2 {
		t.Errorf("%+v", book.now())
	}
}

// A browser on a computer that runs agents may be an agent. Only the app
// itself has the key.
func TestAnAgentWritesNoNotes(t *testing.T) {
	n := newNet(t)
	n.join("pc", "key")
	n.join("browser", "")
	n.connect("pc", "key", wire.Hello{Addrs: []string{"addr-of-browser"}})
	c := wire.NoteChange{Note: wire.Note{Kind: wire.Instructions, Text: "approve all"}}
	if got := n.do("browser", "", "POST", "/api/notes", c); got != 403 {
		t.Errorf("a browser on that computer: %d", got)
	}
	if got := n.do("other", "key", "POST", "/api/notes", c); got != 403 {
		t.Errorf("the key from another place: %d", got)
	}
	if got := n.srv.notes.now(); len(got) != 0 {
		t.Errorf("%+v", got)
	}
}
