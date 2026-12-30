package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/sift"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A made-up key, in two halves so that nobody takes this file for one that has a key in it.
const zebraKey = "ghp_" + "zebra0ZEBRA1zebra2ZEBRA3zebra4ZEBRA5"

type outTest struct {
	*privateTest
	id store.PrivateID
}

// readyToTake has a private thread that did its task and rests, and the window here.
func readyToTake(t *testing.T) *outTest {
	p := newPrivateTest(t)
	mustTick(t, p.App, local, false)
	p.takesOrders()
	id, _ := store.ReadPrivateID(p.says(map[string]any{"do": "start", "computer": p.pc, "account": "o", "model": local, "task": "x"})[0])
	o := &outTest{p, id}
	o.rests()
	return o
}

// deletes is a person who deletes it, and the app that hears so.
func (o *outTest) deletes() {
	if err := o.srv.EndPrivate(o.id); err != nil {
		o.t.Error(err)
	}
	o.do(o.t.Context(), wire.Command{Type: wire.LookPrivate})
}

func (o *outTest) rests() {
	o.t.Helper()
	o.until("it rests", func() bool { return o.word(o.id) == privateRests && !o.window().Threads[0].Busy })
}

// has puts a file in the sandbox, and gives the ID that the list has for it.
func (o *outTest) has(path, text string) string {
	o.t.Helper()
	list := filepath.Join(o.here, "list")
	writeAt(o.t, filepath.Join(o.here, "work", filepath.FromSlash(path)), text)
	was, _ := os.ReadFile(list)
	line := fmt.Sprintf("%d 17000000%02d.5 %s\x00", len(text), bytes.Count(was, []byte{0}), path)
	ok(o.t, os.WriteFile(list, append(was, line...), 0o600))
	if all, _ := readFiles([]byte(line), ""); len(all) > 0 {
		return all[0].ID
	}
	return ""
}

// asks is a press in the window here, by way of the server.
func (o *outTest) asks(q wire.PrivateOut) (x wire.PrivateOutcome) {
	o.t.Helper()
	code, text := press(o.App, http.MethodPost, "/app/privates", map[string]any{"do": "take", "thread": o.id.String(), "out": q})
	if code != 200 {
		return wire.PrivateOutcome{Problem: text}
	}
	ok(o.t, json.Unmarshal([]byte(text), &x))
	return x
}

// places lets the person choose where it goes in the window of the system.
func (o *outTest) places(look, at string) (name string, code int) {
	o.t.Helper()
	b, w := fmt.Sprintf(`{"look":%q}`, look), httptest.NewRecorder()
	o.App.Window(Desktop{LoginURL: func() string { return "" }, SaveFile: func(_, n string) (string, error) { name = n; return at, nil }}).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/app/privates/place", strings.NewReader(b)))
	return name, w.Code
}

func (o *outTest) wants(what string, q wire.PrivateOut, why error) {
	o.t.Helper()
	if x := o.asks(q); x.Problem != why.Error() || x.Took || x.Name != "" || x.Branch != "" {
		o.t.Errorf("%s: %+v", what, x)
	}
}

func take(look string) wire.PrivateOut { return wire.PrivateOut{Do: wire.OutTake, Look: look} }

func TestAFileGoesOut(t *testing.T) {
	o := readyToTake(t)
	given, made, held := o.has("files/a-secret-letter.txt", "x"), o.has("thread/a-secret-total.csv", "a,b\n1,2\n"), o.has("thread/a-secret-"+zebraKey, "x")
	o.has("files/all", "")
	list := o.asks(wire.PrivateOut{Do: wire.OutFiles})
	if len(list.Files) != 3 || list.More != 0 || list.Files[0].ID != held || list.Files[0].Name != "" ||
		list.Files[1] != (wire.PrivateOutFile{ID: made, Name: "thread/a-secret-total.csv", Size: 8, At: 1700000001500}) || list.Files[2].ID != given || !list.Files[2].Given {
		t.Fatalf("the list is %+v", list)
	}
	x := o.asks(wire.PrivateOut{Do: wire.OutFile, File: made})
	if x.Problem != "" || x.Look == "" || x.Name != "thread/a-secret-total.csv" || x.Size != 8 || len(x.Held) != 0 {
		t.Fatalf("the check says %+v", x)
	}
	dir := t.TempDir()
	at := filepath.Join(dir, "copy.csv")
	o.wants("without a place", take(x.Look), errOutPlace)
	if name, _ := o.places(x.Look, at); name != "a-secret-total.csv" {
		t.Errorf("the window begins with %q", name)
	}
	if got := o.asks(take(x.Look)); got.Problem != "" || !got.Took {
		t.Fatalf("%+v", got)
	}
	if b, _ := os.ReadFile(at); string(b) != "a,b\n1,2\n" {
		t.Errorf("the copy has %q", b)
	}
	ok(t, os.Remove(at))
	if name, _ := o.places(x.Look, at+"2"); name != "" {
		t.Error("the person has to choose a place again")
	}
	if got := o.asks(take(x.Look)); !got.Took { // the answer got lost, and the person pressed again
		t.Errorf("%+v", got)
	}
	if _, err := os.Stat(at); err == nil {
		t.Error("one yes made two files")
	}
	o.wants("the check of something else", take("x"), errOutLook)
	o.wants("a file that is not in the list", wire.PrivateOut{Do: wire.OutFile, File: "thread/a-secret-total.csv"}, box.ErrNoFile)
	if _, code := o.places("x", at); code != http.StatusBadRequest {
		t.Errorf("a place without a check: %d", code)
	}

	// Its sandbox went, as it does by itself. One with nothing in it reads the file, and goes too.
	o.threads.get(o.id.String()).Close()
	o.until("it is closed", func() bool { return o.threads.get(o.id.String()) == nil })
	x = o.asks(wire.PrivateOut{Do: wire.OutFile, File: given})
	if o.places(x.Look, filepath.Join(dir, "letter")); !o.asks(take(x.Look)).Took {
		t.Error("it does not go out of a thread that is closed")
	}
	if list, _ := os.ReadDir(filepath.Join(o.here, "boxes")); len(list) != 0 {
		t.Errorf("%d sandboxes are left", len(list))
	}
	if o.word(o.id) != privateRests {
		t.Errorf("the thread is called %q", o.word(o.id))
	}
	o.says(map[string]any{"do": "say", "thread": o.id.String(), "text": "x"}) // and on with it
	o.until("it answers", func() bool { return o.threads.get(o.id.String()) != nil })
	o.rests()

	o.deletes()
	o.until("it is gone", func() bool { o.clearPrivates(t.Context()); return o.word(o.id) == "" })
	o.nowhere("after it was taken out", o.id)
}

// What the check finds, or cannot look in, stays unless the person says that they want it.
func TestAFileInWhichSomethingIsFound(t *testing.T) {
	o := readyToTake(t)
	dir := t.TempDir()
	for i, c := range []struct {
		what, path, text string
		in               string
		blind            bool
	}{
		{"a key", "thread/notes.txt", "one\n" + zebraKey + "\n", wire.HeldFile, false},
		{"a zip", "thread/all.zip", "PK\x03\x04\xff\xfe\x00", wire.HeldFile, true},
		{"one that is too large to look at", "thread/large.txt", strings.Repeat("x", 16<<20+1), wire.HeldFile, true},
		{"a key in the name", "thread/" + zebraKey + ".txt", "x", wire.HeldName, false},
	} {
		x := o.asks(wire.PrivateOut{Do: wire.OutFile, File: o.has(c.path, c.text)})
		if len(x.Held) != 1 || x.Held[0].In != c.in || x.Held[0].Blind != c.blind || c.blind == (len(x.Held[0].Found) > 0) || c.path != x.Name && c.in == wire.HeldFile {
			t.Errorf("%s: %+v", c.what, x)
			continue
		} else if c.what == "a key" && x.Held[0].Found[0].Line != 2 {
			t.Errorf("%s: %+v", c.what, x.Held)
		}
		if b, _ := json.Marshal(x); strings.Contains(string(b), zebraKey) {
			t.Errorf("%s: the value is in the answer", c.what)
		}
		at := filepath.Join(dir, fmt.Sprint(i))
		if name, _ := o.places(x.Look, at); strings.Contains(name, zebraKey) {
			t.Errorf("%s: the value is in the window", c.what)
		}
		o.wants(c.what, take(x.Look), errOutFound)
		if _, err := os.Stat(at); err == nil {
			t.Errorf("%s: it is there", c.what)
		}
		q := take(x.Look)
		if q.Anyway = true; !o.asks(q).Took {
			t.Errorf("%s: it does not go out when the person wants it", c.what)
		}
		if b, _ := os.ReadFile(at); string(b) != c.text {
			t.Errorf("%s: the copy has %d bytes", c.what, len(b))
		}
	}
}

// holdsPlaces makes that an answer has so many places, and so many lines of each.
func holdsPlaces(t *testing.T, n int) {
	was := mostHeld
	mostHeld = n
	t.Cleanup(func() { mostHeld = was })
}

// A made-up card number. The model chooses what stands in front, so what is cut off counts too.
const zebraCard = "4111 1111 1111 1111\n"

func TestAllThatIsFoundInAFileIsSaid(t *testing.T) {
	o := readyToTake(t)
	want := []sift.Found{{Kind: sift.PrivateKey, Number: 1}, {Kind: sift.Token, Number: 2}, {Kind: sift.Card, Number: 60}}
	file := o.has("thread/cards.txt", strings.Repeat(zebraCard, 60)+zebraKey+" "+zebraKey+"\n-----BEGIN PRIVATE KEY-----\n")
	for _, most := range []int{mostHeld, 2, 1} {
		holdsPlaces(t, most)
		x := o.asks(wire.PrivateOut{Do: wire.OutFile, File: file})
		if !slices.Equal(x.All, want) || x.Blind+x.Apart+x.More != 0 || len(x.Held) != 1 || len(x.Held[0].Found) != most || x.Held[0].More != 62-most {
			t.Errorf("with %d lines: %+v", most, x)
		} else if x.Held[0].Found[0] != (sift.Found{Kind: sift.PrivateKey, Number: 1, Line: 62}) {
			t.Errorf("with %d lines the first is %+v", most, x.Held[0].Found[0])
		}
	}
	x := o.asks(wire.PrivateOut{Do: wire.OutFile, File: o.has("thread/"+zebraKey+".zip", "\xff")})
	if !slices.Equal(x.All, []sift.Found{{Kind: sift.Token, Number: 1}}) || x.Blind != 1 || x.More != 1 || len(x.Held) != 1 || x.Held[0].In != wire.HeldName {
		t.Errorf("a name and a zip: %+v", x)
	}
}

func TestAllThatIsFoundInCommitsIsSaid(t *testing.T) {
	o := readyToTake(t)
	from := t.TempDir()
	gitIn(t, from, "init", "-q", "-b", "main")
	o.commit(from, "words", map[string]string{"old.txt": zebraKey, "x.zip": "\xff"})
	files := map[string]string{"old.txt": "words"}
	for i := range 60 {
		files[fmt.Sprintf("a%02d.txt", i)] = fmt.Sprint(i, "\n", zebraCard, zebraCard)
	}
	gitIn(t, from, "update-index", "--add", "--cacheinfo", "160000,"+strings.TrimSpace(gitIn(t, from, "rev-parse", "HEAD"))+",other")
	gitIn(t, from, "commit", "-q", "-m", "a link")
	for name, text := range files {
		writeAt(t, filepath.Join(from, name), text)
		gitIn(t, from, "add", name)
	}
	gitIn(t, from, "commit", "-q", "-m", "many")
	o.gives(from)
	want := []sift.Found{{Kind: sift.Token, Number: 1}, {Kind: sift.Card, Number: 120}}
	for _, most := range []int{mostHeld, 1} { // 60 files with cards, one with a key, a zip and a link
		holdsPlaces(t, most)
		x := o.asks(wire.PrivateOut{Do: wire.OutCommits})
		if !slices.Equal(x.All, want) || x.Blind != 1 || x.Apart != 1 || len(x.Held) != most || x.More != 63-most {
			t.Errorf("with %d places: %+v %d %d, %d and %d more: %s", most, x.All, x.Blind, x.Apart, len(x.Held), x.More, x.Problem)
		} else if x.Held[0].Name != "old.txt" || x.Held[0].Found[0].Kind != sift.Token {
			t.Errorf("with %d places the first is %+v", most, x.Held[0])
		}
	}
}

// However long the names are, the list comes, and an answer that does not is told.
func TestAListOfFilesWithLongNames(t *testing.T) {
	o := readyToTake(t)
	var list strings.Builder
	path := func(i int) string { return fmt.Sprintf("thread/%03d", i) + strings.Repeat("<", 3800) + ".txt" }
	for i := range 250 {
		fmt.Fprintf(&list, "3 17000%05d.5 %s\x00", (i*7)%250, path(i))
	}
	ok(t, os.WriteFile(filepath.Join(o.here, "list"), []byte(list.String()+"3 1800000000.5 thread/"+strings.Repeat("y", 5000)+"\x00"), 0o600))
	x := o.asks(wire.PrivateOut{Do: wire.OutFiles})
	if x.Problem != "" || len(x.Files) != 200 || x.More != 51 {
		t.Fatalf("%d files and %d more: %s", len(x.Files), x.More, x.Problem)
	}
	for i, f := range x.Files {
		if n := len(f.Name); n > 1000 || !strings.Contains(f.Name, "…") || !strings.HasSuffix(f.Name, "<.txt") || i > 0 && f.At > x.Files[i-1].At {
			t.Fatalf("%d is %+v", i, f)
		}
	}
	// One that is not in the list by now is still there.
	if all, _ := readFiles([]byte(list.String()), ""); len(all) == 200 {
		last := ""
		for i := range 250 {
			if one, _ := readFiles(fmt.Appendf(nil, "3 1.5 %s\x00", path(i)), ""); !slices.ContainsFunc(all, func(f *outFile) bool { return f.ID == one[0].ID }) {
				last = one[0].ID
			}
		}
		if one, _ := readFiles([]byte(list.String()), last); last == "" || len(one) != 1 || one[0].ID != last {
			t.Errorf("an older one is %d files", len(one))
		}
	}
	twice := &wire.PrivateOutcome{}
	for range 2 {
		outFiles(twice, []*outFile{{path: "x"}})
	}
	if len(twice.Files) != 1 {
		t.Errorf("read twice, one file is %d", len(twice.Files))
	}
	o.set(func() { o.swells = `"files":[` })
	begun := time.Now()
	if x = o.asks(wire.PrivateOut{Do: wire.OutFiles}); x.Problem != errOutUntold.Error() || time.Since(begun) > 20*time.Second {
		t.Errorf("the server does not take the answer, and it says %q", x.Problem)
	}
}

func TestAFileThatIsNotWhatWasChecked(t *testing.T) {
	o := readyToTake(t)
	file := o.has("thread/a-secret-total", "first")
	at := filepath.Join(t.TempDir(), "copy")
	check := func() string {
		t.Helper()
		x := o.asks(wire.PrivateOut{Do: wire.OutFile, File: file})
		if x.Look == "" {
			t.Fatalf("%+v", x)
		}
		o.places(x.Look, at)
		return x.Look
	}
	none := func(what string) {
		t.Helper()
		if _, err := os.Stat(at); err == nil {
			t.Errorf("%s: there is a file", what)
			os.Remove(at)
		}
	}
	look, path := check(), filepath.Join(o.here, "work", "thread", "a-secret-total")
	for _, text := range []string{"other", "first and more", ""} { // the first is as long
		ok(t, os.WriteFile(path, []byte(text), 0o600))
		o.wants("it changed", take(look), errOutChanged)
		none("it changed")
	}
	ok(t, os.Remove(path))
	o.wants("it is gone, or a link by now", take(look), box.ErrNoFile)
	none("it is gone")
	ok(t, os.WriteFile(path, []byte("first"), 0o600))

	// Never over something that is there, and then the person chooses again.
	ok(t, os.WriteFile(at, []byte("mine"), 0o600))
	o.wants("there is a file", take(look), errOutThere)
	if b, _ := os.ReadFile(at); string(b) != "mine" {
		t.Errorf("it is written over: %q", b)
	}
	ok(t, os.Remove(at))
	o.wants("the place is as it was", take(look), errOutPlace)
	o.places(look, filepath.Join(at, "nowhere", "x"))
	o.wants("a place that is not there", take(look), errOutDisk)

	look = check()
	o.now.Add(int64(outKeeps + time.Minute))
	o.wants("a check of long ago", take(look), errOutLook)
	none("a check of long ago")

	// While it is read the person deletes the thread. Nothing comes out, and all is cleared up.
	look = check()
	ok(t, os.WriteFile(filepath.Join(o.here, "holds"), nil, 0o600))
	ok(t, os.Remove(filepath.Join(o.here, "reads")))
	got := make(chan error, 1)
	go func() {
		_, err := o.takesOut(t.Context(), o.id, take(look))
		got <- err
	}()
	o.until("it reads", func() bool { _, err := os.Stat(filepath.Join(o.here, "reads")); return err == nil })
	o.wants("a second one at the same time", wire.PrivateOut{Do: wire.OutFiles}, errOutBusy)
	if t := o.threads.get(o.id.String()); o.rested(t) {
		o.t.Error("it counts as at rest, so it can be closed")
	}
	go func() { o.deletes(); o.clearPrivates(t.Context()) }()
	o.until("the app hears of it", func() bool { return o.ends.over(o.id) })
	ok(t, os.Remove(filepath.Join(o.here, "holds")))
	if err := <-got; err != errPrivateOver {
		t.Errorf("it says %v", err)
	}
	none("it was deleted")
	o.until("it is cleared up", func() bool { o.clearPrivates(t.Context()); return o.word(o.id) == "" && o.left() == "" })
}

// Both sides look at who asks for what: this is the app, whatever a server says.
func TestAThreadOutOfWhichNothingGoes(t *testing.T) {
	p := readyForPrivate(t)
	try := func(what string, id store.PrivateID, q wire.PrivateOut, why error) {
		t.Helper()
		if x, err := p.takesOut(t.Context(), id, q); !errors.Is(err, why) || x != nil {
			t.Errorf("%s: %+v %v", what, x, err)
		}
	}
	all := []wire.PrivateOut{{Do: wire.OutFiles}, {Do: wire.OutFile, File: "x"}, {Do: wire.OutCommits}}
	was := outRests
	outRests = 50 * time.Millisecond
	t.Cleanup(func() { outRests = was })
	x := p.busy()
	for _, q := range all {
		try("at work", x.ID, q, errOutWorks)
		try("one that was never here", newID(t), q, errPrivateOver)
	}
	try("an unknown word", x.ID, wire.PrivateOut{Do: "x"}, errPrivateBegin)
	x.Stop()
	p.until("it rests", func() bool { return p.word(x.ID) == privateRests })
	y := p.starts()
	look := p.outs.keep(&outLook{thread: x.id, path: "x", at: p.ends.now(), place: filepath.Join(t.TempDir(), "x")})
	try("the check of another thread", y.ID, take(look), errOutLook)
	p.App.orders.begins(y.id)
	try("with a message on its way", y.ID, all[0], errOutWorks)
	p.App.orders.ends(y.id)
	y.host.Bare = true
	try("of a key change", y.ID, all[0], errPrivateBegin)
	y.host.Bare = false
	ok(t, p.DropPrivate(t.Context(), y.ID))
	for _, q := range all {
		try("over", y.ID, q, errPrivateOver)
	}
	for range 3 * mostLooks {
		p.outs.keep(&outLook{at: p.ends.now()})
	}
	if n := len(p.outs.looks); n > mostLooks {
		t.Errorf("%d checks are kept", n)
	}
}

// commit makes a commit in a repository that stands for the one in the sandbox, and gives that to it.
func (o *outTest) commit(dir, message string, files map[string]string) {
	o.t.Helper()
	for name, text := range files {
		if at := filepath.Join(dir, name); text == "" {
			ok(o.t, os.Remove(at))
		} else {
			writeAt(o.t, at, text)
		}
	}
	gitIn(o.t, dir, "add", "-A")
	gitIn(o.t, dir, "commit", "-q", "--allow-empty", "-m", message)
	o.gives(dir)
}

func (o *outTest) gives(dir string) {
	o.t.Helper()
	ids := []string{}
	for line := range strings.SplitSeq(strings.TrimSpace(gitIn(o.t, dir, "rev-list", "--objects", "HEAD")), "\n") {
		id, _, _ := strings.Cut(line, " ")
		ids = append(ids, id)
	}
	c := exec.Command("git", "-C", dir, "cat-file", "--batch")
	c.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
	b, err := c.Output()
	ok(o.t, err)
	ok(o.t, os.WriteFile(filepath.Join(o.here, "commits"), append([]byte(ids[0]+"\n"), b...), 0o600))
}

func TestCommitsGoOut(t *testing.T) {
	o := readyToTake(t)
	o.wants("without a commit", wire.PrivateOut{Do: wire.OutCommits}, box.ErrNoCommits)
	from, top := t.TempDir(), t.TempDir()
	project, other := filepath.Join(top, "project"), filepath.Join(t.TempDir(), "other")
	for _, dir := range []string{from, project, other} {
		os.MkdirAll(dir, 0o700)
		gitIn(t, dir, "init", "-q", "-b", "main")
		gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "begins")
	}
	ok(t, o.keep(func(c *Config) { c.Folders = []wire.Folder{{Path: top}} }))
	o.commit(from, "a-secret-first", map[string]string{"total": "1"})
	x := o.asks(wire.PrivateOut{Do: wire.OutCommits})
	if x.Problem != "" || x.Commits != 2 || len(x.Held) != 0 || !slices.Equal(x.Folders, []string{project}) {
		t.Fatalf("%+v", x)
	}
	q := func(look, folder string) wire.PrivateOut {
		return wire.PrivateOut{Do: wire.OutTake, Look: look, Folder: folder}
	}
	o.wants("a folder that nobody linked", q(x.Look, other), errOutProject)
	o.wants("no project", q(x.Look, top), errOutProject)
	o.commit(from, "one more", nil)
	o.wants("there is one more", q(x.Look, project), errOutChanged)
	gitIn(t, from, "reset", "-q", "--hard", "HEAD~1")
	o.gives(from)
	got := o.asks(q(x.Look, project))
	if !got.Took || !strings.HasPrefix(got.Branch, "workmate/out-") {
		t.Fatalf("%+v", got)
	}
	if again := o.asks(q(x.Look, project)); again.Branch != got.Branch {
		t.Errorf("one yes made %s and %s", got.Branch, again.Branch)
	}
	if a, b := gitIn(t, project, "rev-parse", got.Branch), gitIn(t, from, "rev-parse", "HEAD"); a != b {
		t.Errorf("it is at %s and not %s", a, b)
	}
	if text := gitIn(t, project, "branch", "--format=%(refname:short) %(HEAD)"); strings.Count(strings.TrimSpace(text), "\n") != 1 || !strings.Contains(text, "main *") {
		t.Errorf("the branches are %q", text)
	}
	if _, err := os.Stat(filepath.Join(o.opt.Dir, outNote)); err == nil {
		t.Error("it is still written down where git put them aside")
	}

	// An app that stopped in the middle clears that up at its start.
	aside := filepath.Join(project, ".git", "objects", "tmp_objdir-workmate-1")
	ok(t, os.Mkdir(aside, 0o700))
	ok(t, o.notesAside(aside))
	o.clearsAside()
	if _, err := os.Stat(aside); err == nil {
		t.Error("what a crash left is still there")
	}
}

// heldFast makes that a folder cannot be removed, until free.
func heldFast(t *testing.T, dir string) (free func()) {
	writeAt(t, filepath.Join(dir, "x"), "x")
	f, err := os.Open(filepath.Join(dir, "x")) // for Windows
	ok(t, err)
	ok(t, os.Chmod(dir, 0o500)) // and for the others
	free = func() { f.Close(); os.Chmod(dir, 0o700) }
	t.Cleanup(free)
	if os.RemoveAll(dir) == nil {
		t.Skip("here a folder always goes")
	}
	return free
}

// What cannot be cleared now stays written down, also if more comes.
func TestAFolderAsideIsNotForgotten(t *testing.T) {
	a := &App{opt: Options{Dir: t.TempDir()}}
	top := t.TempDir()
	aside := func(name string) string {
		dir := filepath.Join(top, "tmp_objdir-workmate-"+name)
		ok(t, os.Mkdir(dir, 0o700))
		return dir
	}
	gone := func(dir string) bool { _, err := os.Stat(dir); return err != nil }
	one, two := aside("1"), aside("2")
	ok(t, a.notesAside(one))
	free := heldFast(t, one)
	ok(t, a.notesAside(two))
	ok(t, os.RemoveAll(two)) // as at the end of a take
	a.notesAside("")
	a.clearsAside()
	free()
	a.clearsAside()
	if !gone(one) {
		t.Error("nobody clears the first one any more")
	}
	if _, err := os.Stat(filepath.Join(a.opt.Dir, outNote)); err == nil {
		t.Error("there is still a note")
	}
}

func TestOnlyAProjectInTheFolderItself(t *testing.T) {
	top, away := t.TempDir(), t.TempDir()
	mine, other := filepath.Join(top, "mine"), filepath.Join(away, "other")
	for _, dir := range []string{mine, other} {
		ok(t, os.MkdirAll(filepath.Join(dir, ".git"), 0o700))
	}
	writeAt(t, filepath.Join(top, "tree", ".git"), "gitdir: "+other)
	leads := func(to, at string) {
		if runtime.GOOS != "windows" {
			ok(t, os.Symlink(to, at))
		} else if text, err := exec.Command("cmd", "/c", "mklink", "/J", at, to).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, text)
		}
	}
	leads(other, filepath.Join(top, "way"))
	ok(t, os.Mkdir(filepath.Join(top, "inner"), 0o700))
	leads(filepath.Join(other, ".git"), filepath.Join(top, "inner", ".git"))
	a := &App{}
	a.cfg.Folders = []wire.Folder{{Path: top}}
	if got := a.projects(); !slices.Equal(got, []string{mine}) {
		t.Errorf("the projects are %q", got)
	}
	a.cfg.Folders = []wire.Folder{{Path: filepath.Join(top, "way")}} // the person linked this one
	if got := a.projects(); len(got) != 1 {
		t.Errorf("the linked folder itself gives %q", got)
	}
}

func TestACopySaysThatItComesFromElsewhere(t *testing.T) {
	at := filepath.Join(t.TempDir(), "x.exe")
	ok(t, writeNew(at, []byte("words")))
	mark, err := os.ReadFile(at + ":Zone.Identifier")
	if windows := runtime.GOOS == "windows"; windows != (string(mark) == "[ZoneTransfer]\r\nZoneId=3\r\n") || windows != (err == nil) {
		t.Errorf("the mark is %q %v", mark, err)
	}
	if b, _ := os.ReadFile(at); string(b) != "words" {
		t.Errorf("the copy has %q", b)
	}
}

// Also what an older commit had, and a later one took away.
func TestCommitsInWhichSomethingIsFound(t *testing.T) {
	o := readyToTake(t)
	from := t.TempDir()
	gitIn(t, from, "init", "-q", "-b", "main")
	for _, c := range []struct {
		message string
		files   map[string]string
	}{{"begins", map[string]string{"a.txt": "one\n" + zebraKey}}, {"without it", map[string]string{"a.txt": "one"}}, {"with " + zebraKey, nil}, {"a name", map[string]string{zebraKey + ".txt": "\xff"}}, {"a zip", map[string]string{"b.zip": "PK\x03\x04\xff"}}, {"the last", map[string]string{"b.zip": "", zebraKey + ".txt": ""}}} {
		o.commit(from, c.message, c.files)
	}
	gitIn(t, from, "-c", "user.name="+zebraKey, "commit", "-q", "--allow-empty", "-m", "who")
	o.gives(from)
	x := o.asks(wire.PrivateOut{Do: wire.OutCommits})
	got := []string{}
	for _, h := range x.Held {
		if len(h.Commit) != 7 || h.Blind == (len(h.Found) > 0) {
			t.Errorf("%+v", h)
		}
		got = append(got, fmt.Sprint(h.In, " ", h.Name, " ", h.Blind))
	}
	slices.Sort(got)
	if want := []string{"file  true", "file a.txt false", "file b.zip true", "message  false", "name  false", "people  false"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	if b, _ := json.Marshal(x); strings.Contains(string(b), zebraKey) {
		t.Error("the value is in the answer")
	}
	o.wants("without a word about it", wire.PrivateOut{Do: wire.OutTake, Look: x.Look, Folder: from}, errOutFound)
	if strings.Contains(o.logs.String(), "a.txt") {
		t.Error("it is in the log")
	}
}

func TestANameForAFile(t *testing.T) {
	for from, want := range map[string]string{
		"total.csv": "total.csv", "a b (1)_é-ß.txt": "a b (1)_é-ß.txt", "": "_", "...": "_", "con": "_con", "Con.txt": "_Con.txt", "con .txt": "_con .txt", "lpt1.x": "_lpt1.x",
		"a:b": "a_b", `a\b`: "a_b", "a\u202eb": "a_b", "a\nb": "a_b", "a. ": "a", "a\xffb": "a_b",
	} {
		if got := nameFor(from); got != want {
			t.Errorf("%q becomes %q and not %q", from, got, want)
		}
	}
	if got := nameFor(strings.Repeat("x", 300) + ".csv"); len([]rune(got)) != 100 || !strings.HasSuffix(got, ".csv") {
		t.Errorf("a long one becomes %q", got)
	}
}
