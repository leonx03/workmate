package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/box"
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
	line := fmt.Sprintf("%d 17000000%02d.5 %s\x00", len(text), len(readFiles(was)), path)
	ok(o.t, os.WriteFile(list, append(was, line...), 0o600))
	for _, x := range readFiles([]byte(line)) {
		return x.ID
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
	got := make(chan wire.PrivateOutcome, 1)
	go func() {
		x, err := o.takesOut(t.Context(), o.id, take(look))
		if err != nil {
			x.Problem = err.Error()
		}
		got <- x
	}()
	o.until("it reads", func() bool { _, err := os.Stat(filepath.Join(o.here, "reads")); return err == nil })
	o.wants("a second one at the same time", wire.PrivateOut{Do: wire.OutFiles}, errOutBusy)
	if t := o.threads.get(o.id.String()); o.rested(t) {
		o.t.Error("it counts as at rest, so it can be closed")
	}
	go func() { o.deletes(); o.clearPrivates(t.Context()) }()
	o.until("the app hears of it", func() bool { return o.ends.over(o.id) })
	ok(t, os.Remove(filepath.Join(o.here, "holds")))
	if x := <-got; x.Problem != errPrivateOver.Error() {
		t.Errorf("%+v", x)
	}
	none("it was deleted")
	o.until("it is cleared up", func() bool { o.clearPrivates(t.Context()); return o.word(o.id) == "" && o.left() == "" })
}

// Both sides look at who asks for what: this is the app, whatever a server says.
func TestAThreadOutOfWhichNothingGoes(t *testing.T) {
	p := readyForPrivate(t)
	try := func(what string, id store.PrivateID, q wire.PrivateOut, why error) {
		t.Helper()
		if x, err := p.takesOut(t.Context(), id, q); !errors.Is(err, why) || x.Took || x.Look != "" {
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

// Also what an older commit had, and a later one took away.
func TestCommitsInWhichSomethingIsFound(t *testing.T) {
	o := readyToTake(t)
	from := t.TempDir()
	gitIn(t, from, "init", "-q", "-b", "main")
	for _, c := range []struct {
		message string
		files   map[string]string
	}{{"begins", map[string]string{"a.txt": "one\n" + zebraKey}}, {"without it", map[string]string{"a.txt": "one"}}, {"with " + zebraKey, nil}, {"a name", map[string]string{zebraKey + ".txt": "x"}}, {"a zip", map[string]string{"b.zip": "PK\x03\x04\xff"}}, {"the last", map[string]string{"b.zip": "", zebraKey + ".txt": ""}}} {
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
	if want := []string{"file a.txt false", "file b.zip true", "message  false", "name  false", "people  false"}; !slices.Equal(got, want) {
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
