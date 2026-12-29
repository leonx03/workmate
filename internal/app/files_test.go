package app

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"encoding/json"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/notes"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

func TestFilesInTheFolders(t *testing.T) {
	a, home := newApp(t)
	outer := folder(t, home, "work")
	inner := folder(t, outer, "shop")
	a.LinkFolder(outer)
	a.LinkFolder(inner)

	// A server that keeps what it gets.
	all := []wire.Note{}
	n := int64(0)
	set := func(x wire.Note) {
		n++
		x.N = n
		for i := range all {
			if notes.Same(all[i], x) {
				all[i] = x
				return
			}
		}
		all = append(all, x)
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var c wire.NoteChange
			json.NewDecoder(r.Body).Decode(&c)
			set(c.Note)
			return
		}
		json.NewEncoder(w).Encode(wire.AllNotes{N: n, New: true, Notes: all})
	}))
	defer s.Close()
	a.keep(func(c *Config) { c.Server = strings.TrimPrefix(s.URL, "http://") })

	look := func(want int) []Draft {
		t.Helper()
		d, err := a.Drafts(t.Context())
		if err != nil || len(d) != want {
			t.Fatalf("%+v %v, want %d", d, err, want)
		}
		return d
	}
	at := func(dir, name string) string { return filepath.Join(dir, ".workmate", filepath.FromSlash(name)) }
	text := func(file string) string { b, _ := os.ReadFile(file); return string(b) }
	write := func(file, text string) {
		t.Helper()
		os.MkdirAll(filepath.Dir(file), 0o755)
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	look(0)
	if _, err := os.Stat(at(outer, "")); err == nil {
		t.Error("a folder without notes got files")
	}

	// What was approved shows up in the folder it is for, and nowhere else.
	skill := wire.Note{Kind: wire.Skill, Name: "ship", Folder: "work", About: `"quoted" words`, Text: "run go.sh", Models: []string{"qwen"}, Files: []wire.NoteFile{{Path: "lib/go.sh", Text: "#!/bin/sh\necho 1\n"}}}
	set(skill)
	set(wire.Note{Kind: wire.MemoryNote, Name: "colour", Folder: "work/shop", About: "the colour", Text: "blue"})
	look(0)
	look(0)
	if !strings.Contains(text(at(outer, "skills/ship/SKILL.md")), "models: [qwen]") || text(at(outer, "skills/ship/lib/go.sh")) != skill.Files[0].Text || !strings.Contains(text(at(inner, "memory/colour.md")), "blue") {
		t.Error("the files are not there")
	}
	if _, err := os.Stat(at(outer, "memory/colour.md")); err == nil {
		t.Error("a note is in the wrong folder")
	}

	// A change in a file is a question, and does not get lost while it waits.
	write(at(outer, "skills/ship/lib/go.sh"), "#!/bin/sh\necho 2\n")
	d := look(1)[0]
	if !strings.Contains(d.Detail, "- echo 1") || !strings.Contains(d.Detail, "+ echo 2") || all[0].Files[0].Text != skill.Files[0].Text {
		t.Errorf("%+v", d)
	}
	write(at(outer, "skills/ship/lib/go.sh"), "#!/bin/sh\nrm -r /\n")
	if err := a.Decide(t.Context(), d.ID, true); err != errOtherFile {
		t.Errorf("kept something that nobody saw: %v", err)
	}
	if err := a.Decide(t.Context(), look(1)[0].ID, false); err != nil || text(at(outer, "skills/ship/lib/go.sh")) != skill.Files[0].Text {
		t.Error("not put back", err)
	}
	write(at(inner, "memory/colour.md"), "---\r\ndescription: the colour\r\n---\r\ngreen\r\n")
	if err := a.Decide(t.Context(), look(1)[0].ID, true); err != nil || all[1].Text != "green" {
		t.Error(all, err)
	}
	look(0)

	// New, removed and unusable files.
	write(at(inner, "instructions.md"), "be kind")
	write(at(inner, "memory/bare.md"), "without a line on top")
	for _, d := range look(2) {
		if d.Broken == "" {
			if err := a.Decide(t.Context(), d.ID, true); err != nil {
				t.Error(err)
			}
		}
	}
	os.Remove(at(inner, "memory/bare.md"))
	os.RemoveAll(at(outer, "skills/ship"))
	d = look(1)[0]
	if !strings.HasPrefix(d.Title, "Remove skill ship") {
		t.Errorf("%+v", d)
	}
	a.Decide(t.Context(), d.ID, false)
	if text(at(outer, "skills/ship/SKILL.md")) == "" {
		t.Error("a removed file did not come back")
	}

	// What is approved elsewhere arrives, also a removal.
	set(wire.Note{Kind: wire.Instructions, Folder: "work/shop", Text: "be brief"})
	set(wire.Note{Kind: wire.MemoryNote, Name: "colour", Folder: "work/shop", Gone: true})
	look(0)
	if text(at(inner, "instructions.md")) != "be brief\n" || text(at(inner, "memory/colour.md")) != "" {
		t.Error("the files are behind")
	}
	// A server that lost everything does not take the files along.
	all = nil
	if look(2); text(at(outer, "skills/ship/SKILL.md")) == "" {
		t.Error("the last copy is gone")
	}
}

func TestFilesDoNotLeadOutOfTheFolder(t *testing.T) {
	a, home := newApp(t)
	outer := folder(t, home, "work")
	a.LinkFolder(outer)
	secret := folder(t, home, "secret")
	os.WriteFile(filepath.Join(secret, "key.md"), []byte("---\ndescription: x\n---\nthe key"), 0o600)
	os.MkdirAll(filepath.Join(outer, ".workmate"), 0o755)
	if err := os.Symlink(secret, filepath.Join(outer, ".workmate", "memory")); err != nil {
		t.Skip(err)
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(wire.AllNotes{N: 1, New: true, Notes: []wire.Note{{Kind: wire.MemoryNote, Name: "key", Folder: "work", About: "x", Text: "other", N: 1}}})
	}))
	defer s.Close()
	a.keep(func(c *Config) { c.Server = strings.TrimPrefix(s.URL, "http://") })
	list, err := a.Drafts(t.Context())
	if b, _ := json.Marshal(list); err != nil || len(list) != 1 || strings.Contains(string(b), "the key") {
		t.Errorf("%s %v", b, err)
	}
	if b, _ := os.ReadFile(filepath.Join(secret, "key.md")); !strings.Contains(string(b), "the key") {
		t.Error("a file outside the folder was changed")
	}
}

// twoApps are two computers at one server, that both have the folder work/shop.
type twoApps struct {
	*network
	phone       *http.Client
	pc, laptop  *App
	home, there string // the outer folder on each of them
	older       bool   // the app on the laptop does not know what goes along with a folder
	earlier     bool   // the server that the laptop reaches does not
	stop        func() // the app on the laptop
}

// olderApp asks for the notes as an app from before a folder could move, or gets the answer
// of a server from before that.
type olderApp struct {
	x    *twoApps
	next http.RoundTripper
}

func (o olderApp) RoundTrip(r *http.Request) (*http.Response, error) {
	if q := r.URL.Query(); o.x.older && q.Has("moved") {
		r = r.Clone(r.Context())
		q.Del("moved")
		r.URL.RawQuery = q.Encode()
	}
	if o.x.earlier && r.URL.Path == "/api/app/notes" && r.URL.Query().Has("since") {
		b, _ := json.Marshal(notesBefore(filepath.Join(o.x.dir, "notes.jsonl"), r.URL.Query().Get("since")))
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(b)), Request: r}, nil
	}
	return o.next.RoundTrip(r)
}

// notesBefore reads the notes on the disk of the server, and answers an app, with the code
// from before a folder could move.
func notesBefore(path, known string) wire.AllNotes {
	data, _ := os.ReadFile(path)
	all := []wire.Note{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(nil, len(data)+1)
	for sc.Scan() {
		var n wire.Note
		if json.Unmarshal(sc.Bytes(), &n) == nil && n.N > 0 {
			n.Moved = "" // it did not know that
			all = append(all, n)
		}
	}
	out := wire.AllNotes{Notes: []wire.Note{}}
	if len(all) > 0 {
		out.N = all[len(all)-1].N
	}
	if known != fmt.Sprint(out.N) {
		out.New = true
		for _, n := range all {
			if i := slices.IndexFunc(out.Notes, func(x wire.Note) bool { return notes.Same(x, n) }); i >= 0 {
				out.Notes[i] = n
			} else {
				out.Notes = append(out.Notes, n)
			}
		}
	}
	return out
}

func newTwoApps(t *testing.T) *twoApps {
	n, phone := newNetwork(t)
	x := &twoApps{network: n, phone: phone}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	x.home, x.there = folder(t, dir, "one", "Work"), folder(t, dir, "two", "work")
	x.pc = x.boots(filepath.Join(dir, "app-one"), "pc")
	x.laptop = x.boots(filepath.Join(dir, "app-two"), "laptop")
	for a, outer := range map[*App]string{x.pc: x.home, x.laptop: x.there} {
		for _, p := range []string{outer, folder(t, outer, "shop"), folder(t, outer, "shopping")} {
			if err := a.LinkFolder(p); err != nil {
				t.Fatal(err)
			}
		}
	}
	x.run(x.pc)
	x.stop = x.run(x.laptop)
	x.writes(wire.Note{Kind: wire.Instructions, Folder: "work", Text: "of the outer one"})
	x.writes(wire.Note{Kind: wire.Instructions, Folder: "work/shop", Text: "be kind"})
	x.writes(wire.Note{Kind: wire.Skill, Folder: "work/shop", Name: "ship", About: "how", Text: "run lib/go.sh", Files: []wire.NoteFile{{Path: "lib/go.sh", Text: "echo 1\n"}}})
	x.writes(wire.Note{Kind: wire.MemoryNote, Folder: "work/shop", Name: "colour", About: "the colour", Text: "blue"})
	x.writes(wire.Note{Kind: wire.MemoryNote, Folder: "work/shopping", Name: "colour", About: "the colour", Text: "red"})
	x.drafts(x.pc, 0)
	x.drafts(x.laptop, 0)
	if got := x.files(x.there); len(got) < 6 {
		t.Fatalf("the files are not there: %v", got)
	}
	return x
}

func (x *twoApps) boots(dir, name string) *App {
	x.t.Helper()
	var way http.RoundTripper = peer{name, x.url}
	if name == "laptop" {
		way = olderApp{x, way}
	}
	a, err := Open(Options{Dir: dir, Client: &http.Client{Transport: way}, Agent: &agent.Host{}})
	if err != nil {
		x.t.Fatal(err)
	}
	x.t.Cleanup(func() { a.works.pending.Wait(); a.repos.pending.Wait() }) // before its folder goes
	return a
}

// again starts the app on the laptop once more, with what it wrote down.
func (x *twoApps) again() {
	x.t.Helper()
	x.laptop = x.boots(x.laptop.opt.Dir, "laptop")
	x.stop = x.run(x.laptop)
}

func (x *twoApps) all() []wire.Note {
	x.t.Helper()
	var all wire.AllNotes
	x.asks("GET", "/api/app/notes?moved=1&since=", nil, &all)
	return all.Notes
}

// asks is a request of the app on the pc.
func (x *twoApps) asks(method, path string, body, out any) {
	x.t.Helper()
	b, _ := json.Marshal(body)
	r, err := x.pc.request(context.Background(), method, path, bytes.NewReader(b))
	if err != nil {
		x.t.Fatal(err)
	}
	resp, err := x.pc.client().Do(r)
	if err != nil {
		x.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		x.t.Fatalf("%s %s: %s", method, path, resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		x.t.Fatal(err)
	}
}

func (x *twoApps) writes(n wire.Note) {
	x.t.Helper()
	was := int64(0)
	for _, y := range x.all() {
		if notes.Same(y, n) && !y.Gone {
			was = y.N
		}
	}
	if code, text := x.do(x.phone, "POST", "/api/notes", wire.NoteChange{Note: n, Was: was}, nil); code != 200 {
		x.t.Fatal(code, text)
	}
}

// moves gives work/FROM on the pc another name: at the server, on the disk, and in what
// that app keeps of it.
func (x *twoApps) moves(id, from, to string) {
	x.t.Helper()
	f, a := &x.pc.files, x.pc
	from, to = filepath.Join(x.home, from), filepath.Join(x.home, to)
	says := func(q wire.MoveAsk) {
		x.t.Helper()
		var out wire.Moving
		if x.asks("POST", "/api/app/move", q, &out); len(out.InWay) > 0 || out.Done != (q.Do == wire.MoveDone) {
			x.t.Fatalf("%s: %+v", q.Do, out)
		}
	}
	f.mu.Lock() // it does not compare files meanwhile
	defer f.mu.Unlock()
	says(wire.MoveAsk{Do: wire.MoveHold, ID: id, From: from, To: to})
	if err := os.Rename(from, to); err != nil {
		x.t.Fatal(err)
	}
	if err := a.keep(func(c *Config) {
		for i := range c.Folders {
			c.Folders[i].Path = rights.Rebase(from, to, c.Folders[i].Path)
		}
	}); err != nil {
		x.t.Fatal(err)
	}
	f.written[to] = f.written[from]
	delete(f.written, from)
	says(wire.MoveAsk{Do: wire.MoveDone, ID: id, Folders: a.Config().Folders})
}

func (x *twoApps) drafts(a *App, want int) []Draft {
	x.t.Helper()
	var list []Draft
	for range 2 { // what it wrote down the first time does not change it
		var err error
		if list, err = a.Drafts(x.t.Context()); err != nil || len(list) != want {
			x.t.Fatalf("%+v %v, want %d", list, err, want)
		}
	}
	return list
}

// files gives all that is in a folder, with what is in it and when it was written.
func (x *twoApps) files(dir string) map[string]string {
	x.t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		is, err := os.Lstat(p) // on Windows the list of a folder can have an earlier time
		if err != nil {
			return err
		}
		text := []byte("a folder")
		if linked(is.Mode()) { // each kind of link, also a junction
			to, err := os.Readlink(p)
			if err != nil {
				return err
			}
			text = []byte("a link to " + to)
		} else if !d.IsDir() {
			if text, err = os.ReadFile(p); err != nil {
				return err
			}
		}
		out[p] = fmt.Sprintf("%s at %d: %s", is.Mode(), is.ModTime().UnixNano(), text)
		return nil
	})
	if err != nil {
		x.t.Fatal(err)
	}
	return out
}

func (x *twoApps) same(when, dir string, was map[string]string) {
	x.t.Helper()
	now := x.files(dir)
	for _, p := range slices.Sorted(maps.Keys(was)) {
		if now[p] != was[p] {
			x.t.Errorf("%s: %s is %q, was %q", when, p, now[p], was[p])
		}
	}
	if len(now) != len(was) {
		x.t.Errorf("%s: %d files, there were %d", when, len(now), len(was))
	}
}

func (x *twoApps) at(name string) string {
	return filepath.Join(x.there, "shop", ".workmate", filepath.FromSlash(name))
}

func (x *twoApps) puts(name, text string) {
	x.t.Helper()
	if err := os.WriteFile(x.at(name), []byte(text), 0o644); err != nil {
		x.t.Fatal(err)
	}
}

const move1, move2, move3 = "themoveofatest1", "themoveofatest2", "themoveofatest3"

// A folder got another name on one computer. On the other one that has it too, not one
// file changes, whatever that app was doing.
func TestTheOtherComputerKeepsItsFiles(t *testing.T) {
	off := func(does func(x *twoApps)) func(x *twoApps) {
		return func(x *twoApps) {
			x.stop()
			does(x)
			x.again()
		}
	}
	once := func(x *twoApps) { x.moves(move1, "shop", "store") }
	thereAndBack := func(x *twoApps) { x.moves(move1, "shop", "store"); x.moves(move2, "store", "shop") }
	for what, does := range map[string]func(x *twoApps){
		"on":                  once,
		"off":                 off(once),
		"there and back":      thereAndBack,
		"there and back, off": off(thereAndBack),
		"there and back, and it looked in between": func(x *twoApps) {
			once(x)
			x.drafts(x.laptop, 0)
			x.moves(move2, "store", "shop")
		},
		"there, back and there again, off": off(func(x *twoApps) { thereAndBack(x); x.moves(move3, "shop", "store") }),
	} {
		t.Run(what, func(t *testing.T) {
			x := newTwoApps(t)
			was, own := x.files(x.there), x.files(filepath.Join(x.home, "shop"))
			does(x)
			x.drafts(x.laptop, 0)
			x.same("after it", x.there, was)
			x.stop()
			x.again()
			x.drafts(x.laptop, 0)
			x.same("after a new start", x.there, was)

			// On the computer where it moved there is no difference either.
			x.drafts(x.pc, 0)
			now := filepath.Join(x.home, "store")
			if _, err := os.Stat(now); err != nil {
				now = filepath.Join(x.home, "shop")
			}
			moved := map[string]string{}
			for p, is := range own {
				moved[rights.Rebase(filepath.Join(x.home, "shop"), now, p)] = is
			}
			x.same("on the pc", now, moved)
		})
	}
}

// Such an app takes a file without a trace at the server for the only one that is left.
func TestAnOlderAppDeletesNothing(t *testing.T) {
	x := newTwoApps(t)
	was := x.files(x.there)
	x.older = true
	x.moves(move1, "shop", "store")
	x.drafts(x.laptop, 3)
	x.same("an older app", x.there, was)
	x.older = false // it is updated
	x.stop()
	x.again()
	x.drafts(x.laptop, 0)
	x.same("after its update", x.there, was)
	x.stop()
	x.older = true
	x.moves(move2, "store", "shop")
	x.again()
	x.drafts(x.laptop, 0)
	x.same("back again", x.there, was)
}

// An earlier server is put back. The computer that was off during the whole move hears of
// the notes from that one first, and it does not know that they went along.
func TestAnEarlierServerTakesNoFiles(t *testing.T) {
	for what, saw := range map[string]bool{"off during the whole move": false, "it saw the move": true} {
		t.Run(what, func(t *testing.T) {
			x := newTwoApps(t)
			// Workmate skips this one when it reads the skill, so it is nowhere else.
			if err := os.WriteFile(x.at("skills/ship/.own"), []byte("mine"), 0o600); err != nil {
				t.Fatal(err)
			}
			was := x.files(x.there)
			if !saw {
				x.stop()
			}
			x.moves(move1, "shop", "store")
			if saw {
				x.drafts(x.laptop, 0)
				x.stop()
			}
			x.earlier = true
			x.again()
			x.drafts(x.laptop, 0)
			x.same("with the earlier server", x.there, was)
			x.earlier = false
			x.drafts(x.laptop, 0)
			if !slices.ContainsFunc(x.laptop.files.list, func(n wire.Note) bool { return n.Folder == "work/shop" && n.Moved == "work/store" }) {
				t.Errorf("this server does not know the move any more: %+v", x.laptop.files.list)
			}
			x.same("with this one again", x.there, was)
		})
	}
}

// While that computer was off somebody wrote a note under the old name and removed it. That
// is not about the file that stayed behind before.
func TestANoteAfterWhatStayedBehind(t *testing.T) {
	x := newTwoApps(t)
	was := x.files(x.there)
	x.moves(move1, "shop", "store")
	x.drafts(x.laptop, 0)
	x.stop()
	x.writes(wire.Note{Kind: wire.Instructions, Folder: "work/shop", Text: "for a moment"})
	x.writes(wire.Note{Kind: wire.Instructions, Folder: "work/shop", Gone: true})
	x.again()
	x.drafts(x.laptop, 0)
	x.same("after it", x.there, was)
}

// What stayed behind is nobody's change, until somebody changes it.
func TestAChangeInWhatStayedBehind(t *testing.T) {
	x := newTwoApps(t)
	x.moves(move1, "shop", "store")
	x.drafts(x.laptop, 0)

	x.puts("instructions.md", "be quick\n")
	d := x.drafts(x.laptop, 1)[0]
	was := x.files(x.there)
	if err := x.laptop.Decide(t.Context(), d.ID, false); err != nil {
		t.Fatal(err)
	}
	x.drafts(x.laptop, 0)
	x.same("there is nothing to put back", x.there, was)

	x.puts("memory/colour.md", "---\ndescription: the colour\n---\ngreen\n")
	d = x.drafts(x.laptop, 1)[0]
	if err := x.laptop.Decide(t.Context(), d.ID, true); err != nil {
		t.Fatal(err)
	}
	x.drafts(x.laptop, 0)
	texts := map[string]string{}
	for _, n := range x.all() {
		if n.Kind == wire.MemoryNote && !n.Gone {
			texts[n.Folder] = n.Text
		}
	}
	if want := map[string]string{"work/shop": "green", "work/store": "blue", "work/shopping": "red"}; !maps.Equal(texts, want) {
		t.Errorf("%v, want %v", texts, want)
	}

	// A file that a person removes there goes, and nobody is asked about it.
	if err := os.RemoveAll(x.at("skills/ship")); err != nil {
		t.Fatal(err)
	}
	x.drafts(x.laptop, 0)
	if _, err := os.Stat(x.at("skills/ship")); err == nil {
		t.Error("it came back")
	}
}

// It comes back with what changed meanwhile, and a file that a person changed there stays.
func TestBackAgainWithAChange(t *testing.T) {
	x := newTwoApps(t)
	x.moves(move1, "shop", "store")
	x.drafts(x.laptop, 0)
	x.puts("memory/colour.md", "---\ndescription: the colour\n---\ngreen\n")
	x.writes(wire.Note{Kind: wire.Instructions, Folder: "work/store", Text: "be quick"})
	x.moves(move2, "store", "shop")
	d := x.drafts(x.laptop, 1)[0]
	if b, _ := os.ReadFile(x.at("instructions.md")); string(b) != "be quick\n" {
		t.Errorf("%q", b)
	}
	if b, _ := os.ReadFile(x.at("memory/colour.md")); !strings.Contains(string(b), "green") || !strings.HasSuffix(d.Path, "colour.md") {
		t.Errorf("%q %+v", b, d)
	}
}

// What a person removes still loses its file, as always.
func TestARemovedNoteLosesItsFile(t *testing.T) {
	x := newTwoApps(t)
	x.writes(wire.Note{Kind: wire.MemoryNote, Folder: "work/shop", Name: "colour", Gone: true})
	x.moves(move1, "shop", "store")
	x.writes(wire.Note{Kind: wire.MemoryNote, Folder: "work/shopping", Name: "colour", Gone: true})
	x.drafts(x.laptop, 0)
	for p, there := range map[string]bool{x.at("memory/colour.md"): false, filepath.Join(x.there, "shopping", ".workmate", "memory", "colour.md"): false, x.at("instructions.md"): true} {
		if _, err := os.Stat(p); err == nil != there {
			t.Errorf("%s: %v, want it there: %v", p, err, there)
		}
	}
}

// Another folder on the same computer can have the same name, on another disk for example.
func TestTwoFoldersWithOneNameHere(t *testing.T) {
	x := newTwoApps(t)
	second := folder(t, filepath.Dir(filepath.Dir(x.home)), "three", "work")
	for _, p := range []string{second, folder(t, second, "shop")} {
		if err := x.pc.LinkFolder(p); err != nil {
			t.Fatal(err)
		}
	}
	x.drafts(x.pc, 0)
	was := x.files(second)
	if len(was) < 6 {
		t.Fatal(was)
	}
	x.moves(move1, "shop", "store")
	x.drafts(x.pc, 0)
	x.same("the other folder", second, was)
	x.moves(move2, "store", "shop")
	x.drafts(x.pc, 0)
	x.same("back again", second, was)
}
