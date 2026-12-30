package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

// kept is a book with these notes, and gives what counts in each folder.
func kept(t *testing.T, list ...wire.Note) (b *noteBook, now func() string) {
	t.Helper()
	b, err := openNotes(filepath.Join(t.TempDir(), "notes.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range list {
		write(t, b, x)
	}
	return b, func() string {
		t.Helper()
		again, err := openNotes(b.path)
		if err != nil {
			t.Fatal(err)
		}
		out := [2]string{}
		for i, x := range []*noteBook{b, again} {
			rows := []string{}
			for _, n := range x.now() {
				rows = append(rows, n.Folder+" "+n.Kind+" "+n.Name+": "+n.Text)
			}
			slices.Sort(rows)
			out[i] = strings.Join(rows, "\n")
		}
		if out[0] != out[1] {
			t.Errorf("after a restart:\n%s\nwas\n%s", out[1], out[0])
		}
		return out[0]
	}
}

func write(t *testing.T, b *noteBook, x wire.Note) {
	t.Helper()
	was := int64(0)
	for _, y := range b.now() {
		if y.Kind == x.Kind && y.Folder == x.Folder && y.Name == x.Name {
			was = y.N
		}
	}
	if err := b.add(wire.NoteChange{Note: x, Was: was}); err != nil {
		t.Fatal(err)
	}
}

func aRule(folder, text string) wire.Note {
	return wire.Note{Kind: wire.Instructions, Folder: folder, Text: text}
}

func TestNotesGoAlongAndBack(t *testing.T) {
	b, now := kept(t, aRule("", "all"), aRule("work", "outer"), aRule("work/shop", "kind"), aRule("work/shop/deep", "deep"),
		aRule("work/shopping", "beside"), aRule("work/sho", "short"), aRule("shop", "another"), aRule("a/work/shop", "inner"))
	before, versions := now(), len(b.all)
	if err := b.move("work/shop", "work/store", nil, "pc", 5); err != nil {
		t.Fatal(err)
	}
	// It goes by the whole name, so the one in "a" is another folder.
	along := strings.NewReplacer("\nwork/shop ", "\nwork/store ", "\nwork/shop/", "\nwork/store/").Replace(before)
	if got := now(); !sameLines(got, along) || strings.Count(got, "work/store") != 2 {
		t.Errorf("%s\nwant\n%s", got, along)
	}
	// Twice the same writes nothing.
	n := len(b.all)
	if err := b.move("work/shop", "work/store", nil, "pc", 6); err != nil || len(b.all) != n || n != versions+4 {
		t.Error(err, versions, n, len(b.all))
	}

	// Meanwhile one changes, one goes, and one comes.
	write(t, b, aRule("work/store", "quick"))
	write(t, b, wire.Note{Kind: wire.Instructions, Folder: "work/store/deep", Gone: true})
	write(t, b, wire.Note{Kind: wire.MemoryNote, Folder: "work/store", Name: "new", About: "x", Text: "y"})
	if err := b.move("work/store", "work/shop", nil, "pc", 7); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(strings.Replace(before, "kind", "quick", 1), "work/shop/deep instructions : deep\n", "", 1) + "\nwork/shop memory new: y"
	if got := now(); !sameLines(got, want) {
		t.Errorf("%s\nwant\n%s", got, want)
	}
}

// A move writes two versions of each note, and nobody wrote those. So they take no place among the last
// ones that the page gets to choose from.
func TestAMoveTakesNoPlaceOfEarlierVersions(t *testing.T) {
	b, _ := kept(t, aRule("shop", "first"))
	write(t, b, aRule("shop", "second"))
	for i := range versions {
		write(t, b, wire.Note{Kind: wire.MemoryNote, Folder: "shop", Name: fmt.Sprint("n", i), About: "x", Text: "y"})
	}
	last := func() (out []string) {
		for _, n := range b.last(versions + 2) {
			out = append(out, fmt.Sprint(n.Kind, n.Name, n.Text))
		}
		return out
	}
	before := last()
	for i, way := range [][2]string{{"shop", "work/shop"}, {"work/shop", "store"}} {
		if err := b.move(way[0], way[1], nil, "pc", int64(5+i)); err != nil {
			t.Fatal(err)
		}
	}
	if got := last(); !slices.Equal(got, before) || got[len(got)-1] != "instructionsfirst" {
		t.Errorf("after two moves the page gets %d versions, and before %d: %v", len(got), len(before), got)
	}
	// One that a person wrote after it is there, and what the notes are now does not go by this.
	write(t, b, aRule("store", "third"))
	if got := b.last(1); len(got) != 1 || got[0].Text != "third" {
		t.Errorf("%+v", got)
	}
	b2, err := openNotes(b.path) // also after a new start
	if err != nil || len(b2.last(versions+3)) != versions+3 {
		t.Error(err, len(b2.last(versions+3)))
	}
}

func sameLines(a, b string) bool {
	x, y := strings.Split(a, "\n"), strings.Split(b, "\n")
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

func TestNotesUnderBothNames(t *testing.T) {
	b, now := kept(t, aRule("shop", "kind"), aRule("store", "kind"), aRule("shop/deep", "one"), aRule("store/deep", "two"), aRule("store/own", "own"))
	if in := b.clash("shop", "store", nil); len(in) != 1 || in[0].Folder != "store/deep" || in[0].Kind != wire.Instructions {
		t.Errorf("%+v", in)
	}
	write(t, b, aRule("store/deep", "one"))
	if in := b.clash("shop", "store", nil); len(in) > 0 {
		t.Errorf("%+v", in)
	}
	if err := b.move("shop", "store", nil, "pc", 5); err != nil {
		t.Fatal(err)
	}
	if got := now(); got != "store instructions : kind\nstore/deep instructions : one\nstore/own instructions : own" {
		t.Error(got)
	}
	// One that was removed under the new name is not in the way.
	b, now = kept(t, aRule("shop", "kind"), aRule("store", "old"))
	write(t, b, wire.Note{Kind: wire.Instructions, Folder: "store", Gone: true})
	if in := b.clash("shop", "store", nil); len(in) > 0 {
		t.Errorf("%+v", in)
	}
	if err := b.move("shop", "store", nil, "pc", 5); err != nil || now() != "store instructions : kind" {
		t.Error(now(), err)
	}
}

// Whatever part of it reached the disk, once more does the rest, and no text is anywhere gone.
func TestNotesThatWentHalfway(t *testing.T) {
	b, now := kept(t, aRule("shop", "kind"), aRule("shop/deep", "one"), aRule("shopping", "beside"))
	old, _ := os.ReadFile(b.path)
	if err := b.move("shop", "store", nil, "pc", 5); err != nil {
		t.Fatal(err)
	}
	all, _ := os.ReadFile(b.path)
	want := now()
	for cut := len(old); cut <= len(all); cut++ {
		path := filepath.Join(t.TempDir(), "notes.jsonl")
		if err := os.WriteFile(path, all[:cut], 0o600); err != nil {
			t.Fatal(err)
		}
		half, err := openNotes(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{"kind", "one", "beside"} {
			if !slices.ContainsFunc(half.now(), func(n wire.Note) bool { return n.Text == text }) {
				t.Fatalf("cut off at %d: %q is gone", cut, text)
			}
		}
		if err := half.move("shop", "store", nil, "pc", 5); err != nil {
			t.Fatal(err)
		}
		rows := []string{}
		for _, n := range half.now() {
			rows = append(rows, n.Folder+" "+n.Kind+" "+n.Name+": "+n.Text)
		}
		if !sameLines(strings.Join(rows, "\n"), want) {
			t.Fatalf("cut off at %d: %q", cut, rows)
		}
	}
}

// A disk that takes nothing leaves the notes as they were.
func TestNotesThatCannotBeWritten(t *testing.T) {
	b, now := kept(t, aRule("shop", "kind"))
	path := b.path
	b.path = t.TempDir() // a folder takes no lines
	if err := b.move("shop", "store", nil, "pc", 5); err == nil {
		t.Error("it says that it is written")
	}
	if b.path = path; now() != "shop instructions : kind" {
		t.Error(now())
	}
}

// An app that does not know what went along would remove its file for it.
func TestAnOlderAppHearsNothingOfWhatWentAlong(t *testing.T) {
	n := newNet(t)
	n.join("pc", "key")
	for _, x := range []wire.Note{aRule("shop", "kind"), aRule("other", "x")} {
		write(t, n.srv.notes, x)
	}
	write(t, n.srv.notes, wire.Note{Kind: wire.Instructions, Folder: "other", Gone: true})
	if err := n.srv.notes.move("shop", "store", nil, "pc", 5); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]string{"?since=": "other gone, store", "?moved=1&since=": "other gone, shop gone to store, store"} {
		var all wire.AllNotes
		resp := n.request(t.Context(), "pc", "key", "GET", "/api/app/notes"+q, nil)
		json.NewDecoder(resp.Body).Decode(&all)
		resp.Body.Close()
		rows := []string{}
		for _, x := range all.Notes {
			row := x.Folder
			if x.Gone {
				row += " gone"
			}
			if x.Moved != "" {
				row += " to " + x.Moved
			}
			rows = append(rows, row)
		}
		slices.Sort(rows)
		if got := strings.Join(rows, ", "); got != want || all.N != 5 {
			t.Errorf("%s: %s, version %d", q, got, all.N)
		}
	}
	// Nobody but the server says it.
	if got := n.do("pc", "key", "POST", "/api/notes", wire.NoteChange{Note: wire.Note{Kind: wire.Instructions, Folder: "store", Gone: true, Moved: "x"}, Was: 5}); got != 200 {
		t.Fatal(got)
	}
	if x := n.srv.notes.last(1)[0]; x.Moved != "" || !x.Gone {
		t.Errorf("%+v", x)
	}
}

// notesBefore reads the notes as a server from before folders could move: the code of that
// time, down to the last version of each.
func notesBefore(t *testing.T, path string) (all, last []wire.Note) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(nil, len(data)+1)
	for sc.Scan() {
		var n wire.Note
		if json.Unmarshal(sc.Bytes(), &n) == nil && n.N > 0 {
			all = append(all, n)
		}
	}
	for _, n := range all {
		n.Moved = "" // it did not know that
		if i := slices.IndexFunc(last, func(x wire.Note) bool { return x.Kind == n.Kind && x.Folder == n.Folder && x.Name == n.Name }); i >= 0 {
			last[i] = n
		} else {
			last = append(last, n)
		}
	}
	return all, last
}

// An earlier server is put back, and later this one again. The earlier one has the notes
// under both names, so no app removes a file for it, and this one still knows the move.
func TestAnEarlierServerAndBack(t *testing.T) {
	for what, more := range map[string][]wire.Note{"": nil, "the same text under the new name": {aRule("store", "kind"), aRule("store/deep", "one")}} {
		b, _ := kept(t, append([]wire.Note{aRule("shop", "kind"), aRule("shop/deep", "one"), aRule("other", "x")}, more...)...)
		if err := b.move("shop", "store", nil, "pc", 5); err != nil {
			t.Fatal(err)
		}
		all, last := notesBefore(t, b.path)
		rows := []string{}
		for _, n := range last {
			if n.Gone {
				t.Errorf("%s: it takes %+v for removed", what, n)
			}
			rows = append(rows, n.Folder+" "+n.Text)
		}
		if slices.Sort(rows); strings.Join(rows, ", ") != "other x, shop kind, shop/deep one, store kind, store/deep one" {
			t.Errorf("%s: %q", what, rows)
		}

		// It gives out numbers from the last one that it knows.
		n := aRule("other", "of the earlier one")
		n.N, n.By = all[len(all)-1].N+1, "phone"
		line, _ := json.Marshal(n)
		f, err := os.OpenFile(b.path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		f.Write(append(append([]byte{'\n'}, line...), '\n'))
		f.Close()

		again, err := openNotes(b.path)
		if err != nil {
			t.Fatal(err)
		}
		seen := map[int64]bool{}
		for _, x := range again.all {
			if seen[x.N] || x.N > n.N {
				t.Errorf("%s: %+v has a number that is taken", what, x)
			}
			seen[x.N] = true
		}
		rows = []string{}
		for _, x := range again.since("", true, "").Notes {
			rows = append(rows, strings.TrimSpace(x.Folder+" "+x.Text+x.Moved))
			if (x.Moved != "") != x.Gone {
				t.Errorf("%s: %+v", what, x)
			}
		}
		if slices.Sort(rows); strings.Join(rows, ", ") != "other of the earlier one, shop store, shop/deep store/deep, store kind, store/deep one" {
			t.Errorf("%s, back again: %q", what, rows)
		}
		if known := again.since("", true, "").N; known != n.N {
			t.Errorf("%s: the newest is %d, not %d", what, known, n.N)
		}
		// An app that has the last number from the earlier one still hears of the move, once.
		for went, want := range map[string]bool{"0": true, "2": false, "": false} {
			if got := again.since(fmt.Sprint(n.N), true, went); got.New != want {
				t.Errorf("%s: an app that has %q of them: %v", what, went, got.New)
			}
		}
	}
}
