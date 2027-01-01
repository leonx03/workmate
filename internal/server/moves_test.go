package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
	"github.com/leonx03/workmate/internal/wordtest"
)

// moving is a network with a computer that has a folder with all that a server can keep of
// it, and two others that have that folder too.
type moving struct {
	*net
	pc, laptop, old      string
	hello                wire.Hello
	in, deep, box, away  string // sessions in the folder, deeper, in the sandbox, and archived
	coordinator, beside  string
	elsewhere, unrelated string // on the laptop by the same path, and in another folder
}

const (
	shop    = "/w/shop"
	shopNow = "/w/store"
)

func newMoving(t *testing.T) *moving {
	n := newNet(t)
	m := &moving{net: n, pc: n.join("pc", "key"), laptop: n.join("laptop", "kl"), old: n.join("old", "ko")}
	n.join("phone", "")
	who := map[string]wire.Rule{"c": {Use: wire.Yes, Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes}}
	m.hello = wire.Hello{Live: []string{}, Looks: true, Tools: wire.ToolRules, Addrs: []string{"addr-of-browser"}, Folders: []string{"/w", shop, shop + "/deep"},
		Accounts: []wire.Account{{ID: "c", Name: "Seat", Kind: wire.Claude, SignedIn: true, Sandbox: true, Models: []wire.Model{{ID: "big"}}}},
		Rights:   []wire.Folder{{Path: "/w", Sandbox: true, Direct: true, Who: who}, {Path: shop, Sandbox: true, Direct: true, Who: who}, {Path: shop + "/deep", Direct: true, Who: who}}}
	m.link()
	n.join("browser", "")
	if err := n.srv.devices.linked(m.laptop, []string{`D:\W`, `D:\W\Shop`}); err != nil {
		t.Fatal(err)
	}
	if err := n.srv.devices.linked(m.old, []string{"/w"}); err != nil {
		t.Fatal(err)
	}

	at := int64(1000)
	session := func(x wire.Session, archived bool) string {
		x.Title, x.Account, x.Model = "Work", "c", "big"
		if x.Role == wire.Coordinator {
			x.Title = coordinatorOf(x.Folder)
		}
		id, _, err := n.srv.store.Create(x, "go", "me")
		if err != nil {
			t.Fatal(err)
		}
		at += 1000
		evs := []wire.Event{{Kind: wire.Got, ID: "user:" + n.srv.store.Pending(id)[0].ID}, {Kind: wire.Text, Text: "it is done"}, {Kind: wire.Done}}
		if x.Dir != "" {
			evs = append(evs, wire.Event{Kind: wire.Branch, Text: "b", Folder: x.Dir})
		}
		if archived {
			evs = append(evs, wire.Event{Kind: wire.Archive, OK: true})
		}
		if _, err := n.srv.store.Append(id, evs...); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond) // the list goes by when each was used
		return id
	}
	m.away = session(wire.Session{Computer: m.pc, Folder: shop, Place: wire.Direct, Dir: shop + "/.workmate/a"}, true)
	m.deep = session(wire.Session{Computer: m.pc, Folder: shop + "/deep/er", Place: wire.Direct}, false)
	m.beside = session(wire.Session{Computer: m.pc, Folder: "/w/shopping", Place: wire.Direct, Dir: "/w/shopping/.workmate/b"}, false)
	m.box = session(wire.Session{Computer: m.pc, Folder: shop, Place: wire.Sandbox, Dir: "/w/shop/copy"}, false)
	m.elsewhere = session(wire.Session{Computer: m.old, Folder: shop, Place: wire.Direct}, false)
	m.coordinator = session(wire.Session{Computer: m.pc, Folder: shop, Place: wire.Direct, Role: wire.Coordinator}, false)
	m.in = session(wire.Session{Computer: m.pc, Folder: shop, Place: wire.Direct, Dir: shop + "/.workmate/c"}, false)

	for _, x := range []wire.Note{
		{Kind: wire.Instructions, Text: "for all"},
		{Kind: wire.Instructions, Folder: "w", Text: "of the outer one"},
		{Kind: wire.Instructions, Folder: "w/shop", Text: "be kind"},
		{Kind: wire.Skill, Folder: "w/shop", Name: "ship", About: "how", Text: "run go.sh", Models: []string{"claude"}, Files: []wire.NoteFile{{Path: "go.sh", Text: "x"}}},
		{Kind: wire.MemoryNote, Folder: "w/shop/deep", Name: "colour", About: "the colour", Text: "blue"},
		{Kind: wire.MemoryNote, Folder: "w/shopping", Name: "colour", About: "the colour", Text: "of another folder"},
	} {
		m.write(200, x)
	}
	for folder, x := range map[string]wire.Start{"w": {Place: wire.Direct}, "w/shop": {Role: wire.Lead, Seat: &wire.Seat{Kind: wire.Claude, Name: "Seat"}}, "w/shopping": {Place: wire.Sandbox}} {
		if err := n.srv.starts.set(folder, &x); err != nil {
			t.Fatal(err)
		}
	}
	for _, x := range []wire.File{{Folder: "w/shop", Name: "a.txt"}, {Folder: "w/shop/deep", Name: "b.txt"}, {Folder: "w/shopping", Name: "c.txt"}} {
		m.share(x)
	}
	return m
}

func (m *moving) link() { m.connect("pc", "key", m.hello) }

func (m *moving) write(want int, x wire.Note) {
	m.t.Helper()
	was := int64(0)
	for _, y := range m.srv.notes.now() {
		if y.Kind == x.Kind && y.Folder == x.Folder && y.Name == x.Name {
			was = y.N
		}
	}
	if got := m.do("phone", "", "POST", "/api/notes", wire.NoteChange{Note: x, Was: was}); got != want {
		m.t.Fatalf("%+v: %d, not %d", x, got, want)
	}
}

func (m *moving) share(x wire.File) wire.File {
	m.t.Helper()
	x, err := m.srv.files.put(x, true, strings.NewReader("text of "+x.Name))
	if err != nil {
		m.t.Fatal(err)
	}
	return x
}

// says sends a word of an app, and gives the code with the answer.
func (m *moving) says(peer, key string, q wire.MoveAsk) (int, wire.Moving, string) {
	m.t.Helper()
	resp := m.request(m.t.Context(), peer, key, "POST", "/api/app/move", q)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var out wire.Moving
	json.Unmarshal(b, &out)
	return resp.StatusCode, out, strings.TrimSpace(string(b))
}

func (m *moving) must(q wire.MoveAsk) wire.Moving {
	m.t.Helper()
	code, out, text := m.says("pc", "key", q)
	if code != 200 {
		m.t.Fatalf("%s: %d %s", q.Do, code, text)
	}
	return out
}

const id1, id2 = "themoveofatest1", "themoveofatest2"

func (m *moving) hold(id, from, to string) wire.Moving {
	m.t.Helper()
	return m.must(wire.MoveAsk{Do: wire.MoveHold, ID: id, From: from, To: to, Knows: true})
}

// done is what the app says once the folder is there, with its rules as they are then.
func done(id, to string) wire.MoveAsk {
	return wire.MoveAsk{Do: wire.MoveDone, ID: id, Folders: []wire.Folder{{Path: "/w", Direct: true}, {Path: to, Direct: true}, {Path: to + "/deep", Direct: true}}, Missing: []string{to + "/deep"}, Left: []string{}}
}

// restart ends the server and starts another one on the same folder.
func (m *moving) restart() {
	m.t.Helper()
	m.srv.Close()
	srv, err := New(m.srv.opt)
	if err != nil {
		m.t.Fatal(err)
	}
	m.t.Cleanup(srv.Close)
	hs := httptest.NewServer(srv)
	m.t.Cleanup(hs.Close)
	m.t.Cleanup(hs.CloseClientConnections)
	m.srv, m.url = srv, hs.URL
}

// all is everything that the server keeps of folders, without times and numbers of versions.
// It is read from the disk, as the next server would.
func (m *moving) all() string {
	m.t.Helper()
	dir := m.srv.opt.Dir
	fatal := func(err error) {
		if err != nil {
			m.t.Fatal(err)
		}
	}
	book, err := openNotes(filepath.Join(dir, "notes.jsonl"))
	fatal(err)
	begin, err := openStarts(filepath.Join(dir, "starts.json"))
	fatal(err)
	dev, err := openDevices(filepath.Join(dir, "devices.json"))
	fatal(err)
	var list []wire.File
	b, err := os.ReadFile(filepath.Join(dir, "files", "list.json"))
	fatal(err)
	fatal(json.Unmarshal(b, &list))
	rows, out := []string{}, map[string]any{"starts": begin.list(), "files": list}
	for _, n := range book.lastOfEach() {
		n.N, n.At = 0, 0
		b, _ := json.Marshal(n)
		rows = append(rows, string(b))
	}
	slices.Sort(rows)
	for _, c := range []string{m.pc, m.laptop, m.old} {
		linked, missing, left := dev.places(c)
		rows = append(rows, fmt.Sprint(c, linked, missing, left))
	}
	for _, x := range m.srv.store.List() {
		rows = append(rows, fmt.Sprint(x.ID, x.Title, x.Folder, x.Dir, x.Archived, x.Updated, x.State))
	}
	out["rows"] = rows
	b, err = json.MarshalIndent(out, "", " ")
	fatal(err)
	return string(b)
}

func TestAFolderMoves(t *testing.T) {
	m := newMoving(t)
	before, order := m.all(), []string{}
	for _, x := range m.srv.store.List() {
		order = append(order, x.ID)
	}
	was := map[string]wire.Session{}
	for _, x := range m.srv.store.List() {
		was[x.ID] = x
	}

	look := m.must(wire.MoveAsk{Do: wire.MoveLook, From: shop, To: shopNow})
	want := wire.Along{Instructions: 1, Skills: 1, Memory: 1, Files: 2, Starts: 1}
	others := []wire.HasToo{{Computer: m.laptop, Path: `D:\W\Shop`, Sure: true, Off: true}, {Computer: m.old, Path: shop, Off: true}}
	if look.Along != want || len(look.InWay) > 0 || look.Name != "w/shop" || look.As != "w/store" || !sameOthers(look.Others, others) {
		t.Fatalf("%+v", look)
	}
	if m.all() != before || len(m.srv.state().Moves) > 0 {
		t.Fatal("a look changed something")
	}

	p := m.open()
	if x := m.hold(id1, shop, shopNow); x.Held != true || x.Done {
		t.Fatalf("%+v", x)
	}
	if st := m.srv.state(); len(st.Moves) != 1 || !st.Moves[0].Held {
		t.Errorf("the pages hear of %+v", st.Moves)
	}
	for len(p.w.out) > 0 {
		<-p.w.out
	}
	if x := m.must(done(id1, shopNow)); !x.Done || x.Held || x.Along != want || !sameOthers(x.Others, others) {
		t.Fatalf("%+v", x)
	}
	after := m.all()

	// One state has all of it: no page sees the folder gone and the sessions still there.
	for len(p.w.out) > 0 {
		kind, data, _ := strings.Cut(strings.TrimPrefix(string(<-p.w.out), "event: "), "\ndata: ")
		var st wire.State
		if json.Unmarshal([]byte(data), &st); kind != "state" {
			t.Errorf("a page got %s %s", kind, data)
			continue
		}
		c := st.Computers[slices.IndexFunc(st.Computers, func(c wire.Computer) bool { return c.ID == m.pc })]
		if !slices.Equal(c.Folders, []string{"/w", shopNow, shopNow + "/deep"}) || !slices.Equal(c.Linked, c.Folders) || !slices.Equal(c.Missing, []string{shopNow + "/deep"}) || c.Rights[1].Path != shopNow {
			t.Errorf("%+v", c)
		}
		for _, x := range st.Sessions {
			if x.Computer == m.pc && strings.HasPrefix(x.Folder+"/", shop+"/") {
				t.Errorf("still in the old place: %+v", x)
			}
		}
		if len(st.Moves) != 1 || st.Moves[0].Held || st.Moves[0].From != shop || !sameOthers(st.Moves[0].Others, others) {
			t.Errorf("%+v", st.Moves)
		}
	}

	for id, w := range map[string][3]string{
		m.in: {shopNow, shopNow + "/.workmate/c", "Work"}, m.away: {shopNow, shopNow + "/.workmate/a", "Work"}, m.deep: {shopNow + "/deep/er", "", "Work"},
		m.box: {shopNow, "/w/shop/copy", "Work"}, m.coordinator: {shopNow, "", "Coordinator of store"},
		m.beside: {"/w/shopping", "/w/shopping/.workmate/b", "Work"}, m.elsewhere: {shop, "", "Work"},
	} {
		x, old := m.session(id), was[id]
		if x.Folder != w[0] || x.Dir != w[1] || x.Title != w[2] {
			t.Errorf("%+v, want %q", x, w)
		}
		if x.Updated != old.Updated || x.State != old.State || x.Archived != old.Archived || x.At != old.At {
			t.Errorf("it counts as used: %+v, was %+v", x, old)
		}
	}
	for i, x := range m.srv.store.List() {
		if x.ID != order[i] {
			t.Errorf("the order of the list changed at %d", i)
		}
	}
	if ev := m.last(m.in); ev.Kind != wire.Moved || ev.ID != id1 || len(visible([]wire.Event{ev})) != 0 {
		t.Errorf("%+v", ev)
	}

	// Under the old name it says where it went.
	for _, x := range m.srv.notes.lastOfEach() {
		if isIn("w/shop", x.Folder) && (!x.Gone || x.Moved != "w/store"+strings.TrimPrefix(x.Folder, "w/shop") || x.Text != "") {
			t.Errorf("%+v", x)
		}
	}
	if list := m.srv.notes.last(versions); !slices.ContainsFunc(list, func(x wire.Note) bool { return x.Folder == "w/shop" && x.Text == "be kind" }) {
		t.Error("the earlier version is gone")
	}

	// The same message once more does nothing, also after a restart, and also a hold that
	// comes late.
	again := func(when string) {
		for _, q := range []wire.MoveAsk{done(id1, shopNow), {Do: wire.MoveHold, ID: id1, From: shop, To: shopNow}, {Do: wire.MoveLetGo, ID: id1}, {Do: wire.MoveLetGo}} {
			if x := m.must(q); x.Done != (q.ID != "") {
				t.Errorf("%s, %s: %+v", when, q.Do, x)
			}
		}
		if got := m.all(); got != after {
			t.Errorf("%s it changed:\n%s\nwas\n%s", when, got, after)
		}
		if m.srv.moves.at(m.pc, shopNow) != nil {
			t.Errorf("%s it is held", when)
		}
	}
	again("at once")
	m.restart()
	again("after a restart")

	// Back again. What changed meanwhile goes along too.
	m.hello.Rights = []wire.Folder{{Path: "/w", Direct: true}, {Path: shopNow, Direct: true}, {Path: shopNow + "/deep", Direct: true}}
	m.hello.Folders = []string{"/w", shopNow, shopNow + "/deep"}
	m.link()
	m.write(200, wire.Note{Kind: wire.Instructions, Folder: "w/store", Text: "be quick"})
	if x := m.hold(id2, shopNow, shop); len(x.InWay) > 0 || !x.Held {
		t.Fatalf("%+v", x)
	}
	back := done(id2, shop)
	back.Folders, back.Missing = []wire.Folder{{Path: "/w"}, {Path: shop}, {Path: shop + "/deep"}}, []string{}
	m.must(back)
	got := []string{}
	for _, l := range strings.Split(m.all(), "\n") {
		if !strings.Contains(l, `\"moved\":\"w/shop`) { // that it was there stays under the other name
			got = append(got, l)
		}
	}
	if want := strings.Replace(before, "be kind", "be quick", 1); strings.Join(got, "\n") != want {
		t.Errorf("there and back:\n%s\nwas\n%s", strings.Join(got, "\n"), want)
	}
}

func sameOthers(a, b []wire.HasToo) bool {
	less := func(x, y wire.HasToo) int { return strings.Compare(x.Path, y.Path) }
	a, b = slices.Clone(a), slices.Clone(b)
	slices.SortFunc(a, less)
	slices.SortFunc(b, less)
	return slices.Equal(a, b)
}

var steps = []string{"notes", "starts", "files", "tools", "cuts", "folders", "sessions", "end"}

// The server ends after each step. The next one has all of it at the old place, or all at
// the new one, before anybody can ask it anything.
func TestAMoveIsWholeOrNotThere(t *testing.T) {
	m := newMoving(t)
	before := m.all()

	// Held, and not further.
	m.hold(id1, shop, shopNow)
	m.restart()
	if m.all() != before || m.srv.moves.at(m.pc, shop) == nil {
		t.Error("a hold is gone after a restart, or it changed something")
	}
	m.link()
	m.must(wire.MoveAsk{Do: wire.MoveLetGo}) // an app that ended just then does not know the ID
	m.restart()
	if m.all() != before || m.srv.moves.at(m.pc, shop) != nil || len(m.srv.state().Moves) > 0 {
		t.Error("it is still held")
	}
	whole := newMoving(t)
	whole.hold(id1, shop, shopNow)
	whole.must(done(id1, shopNow))

	stop := errors.New("the server ends here")
	want := whole.plain()
	for _, how := range []string{"a restart", "the same message again", "both"} {
		for _, at := range steps {
			t.Run(how+" after "+at, func(t *testing.T) {
				t.Parallel()
				m := newMoving(t)
				m.hold(id1, shop, shopNow)
				m.srv.moves.step = func(step string) error {
					if step == at {
						return stop
					}
					return nil
				}
				if code, _, text := m.says("pc", "key", done(id1, shopNow)); code != 500 {
					t.Fatalf("%s: %d %s", at, code, text)
				}
				if held := m.srv.moves.at(m.pc, shopNow) != nil; held != (at != "end") {
					t.Errorf("%s: held is %v", at, held)
				}
				if at != "end" { // it is at its new place, so it cannot be let go
					if code, _, _ := m.says("pc", "key", wire.MoveAsk{Do: wire.MoveLetGo, ID: id1}); code != 409 {
						t.Errorf("%s: let go halfway: %d", at, code)
					}
				}
				m.srv.moves.step = nil
				if how != "the same message again" {
					m.restart()
				}
				if how != "a restart" {
					if x := m.must(done(id1, shopNow)); !x.Done {
						t.Errorf("%s: %+v", at, x)
					}
				}
				if got := m.plain(); got != want {
					t.Errorf("%s\nwant\n%s", got, want)
				}
				if m.srv.moves.at(m.pc, shopNow) != nil || m.srv.moves.named("w/shop") != nil {
					t.Error("still held")
				}
			})
		}
	}
}

// plain is all with names that are the same in each run.
func (m *moving) plain() string {
	out := m.all()
	for i, id := range []string{m.pc, m.laptop, m.old, m.in, m.deep, m.box, m.away, m.coordinator, m.beside, m.elsewhere} {
		out = strings.ReplaceAll(out, id, fmt.Sprintf("id%d", i))
		if x, err := m.srv.store.Session(id); err == nil {
			out = strings.ReplaceAll(out, fmt.Sprint(x.Updated), "then")
		}
	}
	for _, x := range m.srv.files.all() {
		out = strings.ReplaceAll(strings.ReplaceAll(out, x.ID, "file "+x.Name), fmt.Sprint(x.At), "then")
	}
	return out
}

// The power fails while the notes are written: any part of that can be on the disk.
func TestAMoveThatStoppedInTheNotes(t *testing.T) {
	m := newMoving(t)
	m.hold(id1, shop, shopNow)
	path := filepath.Join(m.srv.opt.Dir, "notes.jsonl")
	old, _ := os.ReadFile(path)
	m.srv.moves.step = func(string) error { return errors.New("the power fails") }
	m.says("pc", "key", done(id1, shopNow))
	all, _ := os.ReadFile(path)
	m.srv.Close()
	going, err := os.ReadFile(filepath.Join(m.srv.opt.Dir, "moves.json"))
	if err != nil || len(all) <= len(old) || !strings.Contains(string(going), `"going":true`) {
		t.Fatal(err, len(old), len(all), string(going))
	}
	cuts := []int{len(old)}
	for i := len(old); i < len(all); i++ {
		if all[i] == '\n' {
			cuts = append(cuts, i, i+1, min(i+40, len(all)))
		}
	}
	after := func(t *testing.T, cut int) string {
		dir := t.TempDir()
		for name, data := range map[string][]byte{"notes.jsonl": all[:cut], "moves.json": going} {
			if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		srv, err := New(Options{Dir: dir})
		if err != nil {
			t.Fatal(err)
		}
		rows := []string{}
		for _, n := range srv.notes.lastOfEach() {
			n.N = 0
			b, _ := json.Marshal(n)
			rows = append(rows, string(b))
		}
		srv.Close()
		slices.Sort(rows)
		return strings.Join(rows, "\n")
	}
	want := after(t, len(all))
	for _, cut := range cuts {
		t.Run(fmt.Sprint("cut off at ", cut), func(t *testing.T) {
			t.Parallel()
			if got := after(t, cut); got != want {
				t.Errorf("%s\nwant\n%s", got, want)
			}
		})
	}
	if strings.Count(want, `"moved":"w/store`) != 3 || strings.Count(want, `"folder":"w/store`) != 3 {
		t.Error(want)
	}
}

// Nothing new begins there, whoever asks, and all else goes on.
func TestNothingBeginsInAHeldFolder(t *testing.T) {
	m := newMoving(t)
	m.hello.Gets = true
	cmds, _ := m.connect("pc", "key", m.hello)
	go func() { // it makes each folder that it is asked for
		for {
			l, err := cmds.ReadString('\n')
			if err != nil {
				return
			}
			var c wire.Command
			if v, ok := strings.CutPrefix(l, "data: "); ok && json.Unmarshal([]byte(v), &c) == nil && c.Type == wire.Make {
				m.do("pc", "key", "POST", "/api/app/looked", wire.Looked{ID: c.ID})
			}
		}
	}()
	file := m.srv.files.all()[0]
	arrives := func(folder string) any {
		return map[string]any{"id": store.NewID(), "computer": m.pc, "folder": folder, "account": "c", "model": "big", "place": wire.Direct, "text": "go", "get": wire.Get{Repo: "me/site"}}
	}
	start := func(folder string) any {
		return map[string]string{"computer": m.pc, "folder": folder, "account": "c", "model": "big", "place": wire.Direct, "text": "go"}
	}
	type try struct {
		what, method, path string
		body               any
	}
	there := func() []try {
		return []try{
			{"a session", "POST", "/api/sessions", start(shop)},
			{"a session deeper", "POST", "/api/sessions", start(shop + "/deep")},
			{"a session at the new place", "POST", "/api/sessions", start(shopNow)},
			{"a message", "POST", "/api/sessions/" + m.in + "/messages", map[string]string{"text": "more"}},
			{"a message to an archived one", "POST", "/api/sessions/" + m.away + "/messages", map[string]string{"text": "more"}},
			{"putting away", "POST", "/api/sessions/" + m.in + "/archive", map[string]bool{"ok": true}},
			{"deleting", "DELETE", "/api/sessions/" + m.in, nil},
			{"instructions", "POST", "/api/notes", wire.NoteChange{Note: wire.Note{Kind: wire.Instructions, Folder: "w/shop", Text: "other"}, Was: 3}},
			{"memory under the new name", "POST", "/api/notes", wire.NoteChange{Note: wire.Note{Kind: wire.MemoryNote, Folder: "w/store", Name: "x", About: "y", Text: "z"}}},
			{"a start", "POST", "/api/starts", map[string]any{"folder": "w/shop", "start": wire.Start{Place: wire.Sandbox}}},
			{"a shared file", "POST", "/api/files?computer=" + m.pc + "&folder=" + shop + "&name=x.txt", "text"},
			{"deleting a file", "DELETE", "/api/files/" + file.ID, nil},
			{"a folder", "POST", "/api/folders/new", map[string]string{"computer": m.pc, "folder": shop, "name": "x"}},
			{"a folder at the new place", "POST", "/api/folders/new", map[string]string{"computer": m.pc, "folder": "/w", "name": "store"}},
			{"the same in other capitals", "POST", "/api/folders/new", map[string]string{"computer": m.pc, "folder": "/w/", "name": "Store"}},
			{"a session there in other capitals", "POST", "/api/sessions", start("/w/STORE")},
			{"a start from GitHub", "POST", "/api/arrivals", arrives(shop + "/site")},
			{"one at the new place", "POST", "/api/arrivals", arrives(shopNow)},
			{"one there in other capitals", "POST", "/api/arrivals", arrives("/w/Store")},
		}
	}
	before := m.all()
	m.hold(id1, shop, shopNow)
	for _, x := range there() {
		if code, text := m.text("phone", x.method, x.path, x.body); code != 409 || strings.TrimSpace(text) != "This folder gets another place now" {
			t.Errorf("%s: %d %s", x.what, code, text)
		}
	}
	// What gives work by itself comes to the store, and that is shut.
	l := m.srv.linkOf(m.pc)
	if _, _, err := m.srv.store.Create(wire.Session{Computer: m.pc, Folder: shop}, "x", "y"); !errors.Is(err, errMoving) {
		t.Error("the store made a session", err)
	}
	for _, kind := range []string{wire.User, wire.Compact} {
		if _, err := m.srv.store.Append(m.in, wire.Event{Kind: kind, ID: "one"}); !errors.Is(err, errMoving) {
			t.Error("the store took a "+kind, err)
		}
	}
	if _, err := m.srv.superviseSend(m.session(m.coordinator), l, m.session(m.in), wire.SupervisorAsk{Text: "more"}); !errors.Is(err, errMoving) {
		t.Error("a coordinator gave work", err)
	}
	if _, err := m.srv.superviseStart(m.session(m.coordinator), l, wire.SupervisorAsk{Text: "more"}); !errors.Is(err, errMoving) {
		t.Error("a coordinator started a session", err)
	}
	if m.all() != before || len(m.srv.arrivals.list()) > 0 {
		t.Error("something changed")
	}
	if err := errors.Join(m.srv.moves.at(m.pc, "/w/stores"), m.srv.moves.at(m.pc, "/w"), m.srv.moves.at(m.old, shopNow)); err != nil {
		t.Error("too much is held", err)
	}
	// Beside it all goes on, and a computer that only has the same path is another one.
	for _, x := range []try{
		{"a session beside it", "POST", "/api/sessions", start("/w/shopping")},
		{"a session around it", "POST", "/api/sessions", start("/w")},
		{"a folder beside it", "POST", "/api/folders/new", map[string]string{"computer": m.pc, "folder": "/w", "name": "stores"}},
		{"a message beside it", "POST", "/api/sessions/" + m.beside + "/messages", map[string]string{"text": "more"}},
		{"a note beside it", "POST", "/api/notes", wire.NoteChange{Note: wire.Note{Kind: wire.MemoryNote, Folder: "w/shopping", Name: "x", About: "y", Text: "z"}}},
	} {
		if code, text := m.text("phone", x.method, x.path, x.body); code != 200 && code != 204 {
			t.Errorf("%s: %d %s", x.what, code, text)
		}
	}
	if m.srv.moves.at(m.old, shop) != nil {
		t.Error("it is held on another computer too")
	}
	// A late word about it does no harm, and once it is let go all of it goes.
	m.must(wire.MoveAsk{Do: wire.MoveLetGo, ID: id1})
	if code, _, _ := m.says("pc", "key", wire.MoveAsk{Do: wire.MoveHold, ID: id1, From: shop, To: shopNow}); code != 409 {
		t.Errorf("a hold that came late: %d", code)
	}
	if code, _, _ := m.says("pc", "key", done(id1, shopNow)); code != 409 {
		t.Errorf("done without a hold: %d", code)
	}
	if m.srv.moves.at(m.pc, shop) != nil {
		t.Fatal("it is held again")
	}
	if code, text := m.text("phone", "POST", "/api/sessions/"+m.in+"/messages", map[string]string{"text": "more"}); code != 204 {
		t.Errorf("a message after it: %d %s", code, text)
	}
}

// A file that is sent slowly does not come under the old name after the folder went.
func TestAFileThatComesDuringAMove(t *testing.T) {
	m := newMoving(t)
	r, w := io.Pipe()
	req, _ := http.NewRequest("POST", m.url+"/api/files?computer="+m.pc+"&folder="+shop+"&name=slow.txt", r)
	req.Host = "workmate"
	req.Header.Set("X-Peer", "phone")
	req.Header.Set("X-Workmate", "1")
	code := make(chan int, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			code <- 0
			return
		}
		resp.Body.Close()
		code <- resp.StatusCode
	}()
	w.Write([]byte("one"))
	for deadline := time.Now().Add(inTime); m.fileCount() < 4; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("it did not begin")
		}
	}
	m.hold(id1, shop, shopNow)
	m.must(done(id1, shopNow))
	w.Write([]byte("two"))
	w.Close()
	if got := <-code; got != 409 || m.fileCount() != 3 {
		t.Errorf("%d, and there are %d files", got, m.fileCount())
	}
}

func (m *moving) fileCount() int {
	list, _ := os.ReadDir(filepath.Join(m.srv.opt.Dir, "files"))
	return len(slices.DeleteFunc(list, func(e os.DirEntry) bool { return e.Name() == "list.json" }))
}

func TestWhatIsInTheWayOfAMove(t *testing.T) {
	for what, x := range map[string]struct {
		do   func(m *moving)
		want func(m *moving) []wire.InWay
	}{
		"a session at work": {
			func(m *moving) {
				m.srv.store.Append(m.in, wire.Event{Kind: wire.User, ID: "m", Text: "more", Account: "c"})
			},
			func(m *moving) []wire.InWay { return []wire.InWay{{What: wire.WaySession, ID: m.in}} }},
		"one that asks, deeper": {
			func(m *moving) {
				m.srv.store.Append(m.deep, wire.Event{Kind: wire.User, ID: "m", Text: "more", Account: "c"}, wire.Event{Kind: wire.Ask, ID: "q"})
			},
			func(m *moving) []wire.InWay { return []wire.InWay{{What: wire.WaySession, ID: m.deep}} }},
		"one that makes a summary": {
			func(m *moving) { m.srv.store.Append(m.box, wire.Event{Kind: wire.Compacting}) },
			func(m *moving) []wire.InWay { return []wire.InWay{{What: wire.WaySession, ID: m.box}} }},
		"a start from GitHub": {
			func(m *moving) {
				m.srv.arrivals.put(arrival{Arrival: wire.Arrival{ID: "arrivalofatest", Computer: m.pc, Folder: shop + "/site"}})
			},
			func(m *moving) []wire.InWay { return []wire.InWay{{What: wire.WayArrival, ID: "arrivalofatest"}} }},
		"an update": {
			func(m *moving) { m.sets(update{ID: "u", Computer: m.pc, Phase: wire.UpdateHolding}) },
			func(m *moving) []wire.InWay { return []wire.InWay{{What: wire.WayUpdate}} }},
		"another text under the new name": {
			func(m *moving) {
				m.write(200, wire.Note{Kind: wire.Instructions, Folder: "w/store", Text: "be rude"})
				m.write(200, wire.Note{Kind: wire.Skill, Folder: "w/store", Name: "ship", About: "how", Text: "run go.sh"}) // without its file
				m.write(200, wire.Note{Kind: wire.MemoryNote, Folder: "w/store/deep", Name: "colour", About: "the colour", Text: "red"})
			},
			func(m *moving) []wire.InWay {
				return []wire.InWay{{What: wire.WayNote, Kind: wire.Instructions, Folder: "w/store"}, {What: wire.WayNote, Kind: wire.Skill, Name: "ship", Folder: "w/store"}, {What: wire.WayNote, Kind: wire.MemoryNote, Name: "colour", Folder: "w/store/deep"}}
			}},
		"tools under both names, and an older app": {
			func(m *moving) { m.hello.Tools = 3; m.tool([]string{"w/shop/deep"}, []string{"w/store/site"}) },
			func(m *moving) []wire.InWay { return []wire.InWay{{What: wire.WayTool, Folder: "w/store"}} }},
		"a tool under the new name, and an app that knows nothing of tools": {
			func(m *moving) { m.hello.Tools = 0; m.tool([]string{"w/store/site"}, nil) },
			func(m *moving) []wire.InWay { return []wire.InWay{{What: wire.WayTool, Folder: "w/store"}} }},
		"a tool that is off under the new name, and an older app": {
			func(m *moving) { m.hello.Tools = 3; m.tool([]string{"w"}, []string{"w/store"}) },
			func(m *moving) []wire.InWay { return []wire.InWay{{What: wire.WayTool, Folder: "w/store"}} }},
		"another start under the new name": {
			func(m *moving) { m.srv.starts.set("w/store", &wire.Start{Place: wire.Sandbox}) },
			func(m *moving) []wire.InWay { return []wire.InWay{{What: wire.WayStart, Folder: "w/store"}} }},
	} {
		m := newMoving(t)
		x.do(m)
		before := m.all()
		look := m.must(wire.MoveAsk{Do: wire.MoveLook, From: shop, To: shopNow})
		got := m.hold(id1, shop, shopNow)
		if want := x.want(m); !reflect.DeepEqual(got.InWay, want) || !reflect.DeepEqual(look.InWay, want) || got.Held {
			t.Errorf("%s: %+v\nand a look %+v", what, got, look)
		}
		if m.srv.moves.at(m.pc, shop) != nil || m.srv.moves.named("w/shop") != nil || m.all() != before || len(m.srv.state().Moves) > 0 {
			t.Errorf("%s: it is held, or something changed", what)
		}
		if code, _, _ := m.says("pc", "key", done(id1, shopNow)); code != 409 {
			t.Errorf("%s: done without a hold: %d", what, code)
		}
	}

	// None of these is in the way: a session at work beside it, on another computer, or one
	// that waits for a usage limit, and the same text under the new name.
	m := newMoving(t)
	for _, id := range []string{m.beside, m.elsewhere} {
		m.srv.store.Append(id, wire.Event{Kind: wire.User, ID: "m", Text: "more", Account: "c"})
	}
	m.write(200, wire.Note{Kind: wire.Instructions, Folder: "w/store", Text: "be kind"})
	m.write(200, wire.Note{Kind: wire.MemoryNote, Folder: "w/store", Name: "own", About: "of the new name", Text: "x"})
	m.srv.starts.set("w/store", &wire.Start{Role: wire.Lead, Seat: &wire.Seat{Kind: wire.Claude, Name: "Seat"}})
	if x := m.hold(id1, shop, shopNow); len(x.InWay) > 0 || !x.Held {
		t.Errorf("%+v", x)
	}
	m.must(done(id1, shopNow))
	texts := []string{}
	for _, x := range m.srv.notes.now() {
		if isIn("w/store", x.Folder) {
			texts = append(texts, x.Text)
		}
	}
	if slices.Sort(texts); !slices.Equal(texts, []string{"be kind", "blue", "run go.sh", "x"}) {
		t.Errorf("%q", texts)
	}

	// Two folders with one name: one would go in a folder with that name.
	m = newMoving(t)
	m.hello.Rights = []wire.Folder{{Path: "/a/shop"}, {Path: "/b/shop"}}
	m.link()
	if x := m.hold(id1, "/a/shop", "/b/shop/old"); len(x.InWay) != 1 || x.InWay[0].What != wire.WayName {
		t.Errorf("%+v", x)
	}
}

// A turn that waits for a usage limit is not in the way. It does not go on halfway a move,
// and after it it goes on at the new place.
func TestATurnThatWaitsForALimitMovesAlong(t *testing.T) {
	m := newMoving(t)
	add := func(evs ...wire.Event) {
		t.Helper()
		if _, err := m.srv.store.Append(m.in, evs...); err != nil {
			t.Fatal(err)
		}
	}
	add(wire.Event{Kind: wire.User, ID: "m", Text: "more", Account: "c", Model: "big"}, wire.Event{Kind: wire.Got, ID: "user:m", OK: true})
	if _, err := m.srv.store.EndAtLimit(m.in, wire.Event{Kind: wire.Done, Text: "limit"}, wire.AtLimit{Account: "c", Kind: wire.Claude, Model: "big", Until: 1, Goes: 1, At: 1}); err != nil {
		t.Fatal(err)
	}
	if x := m.session(m.in); x.Limit == nil {
		t.Fatalf("it does not wait: %+v", x)
	}
	if x := m.hold(id1, shop, shopNow); !x.Held {
		t.Fatalf("%+v", x)
	}
	m.srv.lookLimits(m.pc)
	if code, _ := m.text("phone", "POST", "/api/sessions/"+m.in+"/go-on", map[string]string{}); code != 409 {
		t.Errorf("a person let it go on: %d", code)
	}
	if x := m.session(m.in); x.Limit == nil || x.Folder != shop {
		t.Fatalf("it went on while the folder is held: %+v", x)
	}
	m.must(done(id1, shopNow))
	if x := m.session(m.in); x.Limit != nil || x.State != wire.Running || x.Folder != shopNow {
		t.Errorf("it did not go on after it: %+v", x)
	}
}

// Messages and a hold at the same time: either the folder is held and nobody works there,
// or it is not.
func TestAHoldAgainstMessages(t *testing.T) {
	m := newMoving(t)
	held := 0
	for i := range 40 {
		var all sync.WaitGroup
		var x wire.Moving
		made := make([]string, 3)
		all.Go(func() {
			_, x, _ = m.says("pc", "key", wire.MoveAsk{Do: wire.MoveHold, ID: fmt.Sprintf("holdnumber%d", i), From: shop, To: shopNow})
		})
		for k := range made {
			all.Go(func() {
				time.Sleep(time.Duration(i%8) * 200 * time.Microsecond)
				if id, evs, _ := m.srv.store.Create(wire.Session{Computer: m.pc, Folder: shop, Account: "c"}, "go", "me"); evs != nil {
					made[k] = id
				}
			})
		}
		all.Wait()
		works := slices.ContainsFunc(made, func(id string) bool { return id != "" })
		if x.Held && works {
			t.Fatalf("round %d: it is held while a session works there", i)
		} else if !x.Held && !works {
			t.Fatalf("round %d: neither: %+v", i, x)
		}
		if x.Held {
			held++
		}
		m.must(wire.MoveAsk{Do: wire.MoveLetGo})
		for _, id := range made {
			if id != "" {
				m.srv.store.Delete(id)
			}
		}
	}
	t.Logf("held %d of 40 times", held)
}

func TestWhoMayMoveAFolder(t *testing.T) {
	m := newMoving(t)
	before := m.all()
	refused := func(what, peer, key string, q wire.MoveAsk, want int) {
		t.Helper()
		if code, x, text := m.says(peer, key, q); code != want || x.Held || x.Done {
			t.Errorf("%s: %d %s", what, code, text)
		}
	}
	hold := wire.MoveAsk{Do: wire.MoveHold, ID: id1, From: shop, To: shopNow}
	for who, x := range map[string][2]string{"a page on a phone": {"phone", ""}, "a browser beside an agent": {"browser", ""}, "an agent on that computer, without the key": {"pc", ""},
		"a wrong key": {"pc", "wrong"}, "the key from elsewhere": {"phone", "key"}, "somebody else": {"stranger", "key"}} {
		for _, q := range []wire.MoveAsk{hold, {Do: wire.MoveLook, From: shop, To: shopNow}, done(id1, shopNow), {Do: wire.MoveLetGo}} {
			refused(who+", "+q.Do, x[0], x[1], q, 403)
		}
	}
	// Another computer has only its own folders and sessions, also with the ID of this one.
	m.connect("laptop", "kl", wire.Hello{Rights: []wire.Folder{{Path: `D:\W`}, {Path: `D:\W\Shop`}}, Folders: []string{`D:\W`, `D:\W\Shop`}})
	refused("a folder that it does not have", "laptop", "kl", hold, 400)
	m.hold(id1, shop, shopNow)
	for _, q := range []wire.MoveAsk{hold, done(id1, shopNow), {Do: wire.MoveLetGo, ID: id1}} {
		refused("the ID of another, "+q.Do, "laptop", "kl", q, 403)
	}
	if code, _, _ := m.says("laptop", "kl", wire.MoveAsk{Do: wire.MoveLetGo}); code != 200 || m.srv.moves.at(m.pc, shop) == nil {
		t.Errorf("another computer let it go: %d", code)
	}
	refused("the same name at the same time", "laptop", "kl", wire.MoveAsk{Do: wire.MoveHold, ID: id2, From: `D:\W\Shop`, To: `D:\W\Other`}, 409)
	refused("a second one in it", "pc", "key", wire.MoveAsk{Do: wire.MoveHold, ID: id2, From: shop + "/deep", To: shop + "/other"}, 409)
	refused("the same ID for another place", "pc", "key", wire.MoveAsk{Do: wire.MoveHold, ID: id1, From: shop, To: "/w/elsewhere"}, 409)
	refused("without the folders", "pc", "key", wire.MoveAsk{Do: wire.MoveDone, ID: id1}, 400)
	m.must(wire.MoveAsk{Do: wire.MoveLetGo, ID: id1})

	for what, q := range map[string]wire.MoveAsk{
		"no ID": {From: shop, To: shopNow}, "a bad ID": {ID: "../x", From: shop, To: shopNow}, "no paths": {ID: id2}, "no new place": {ID: id2, From: shop}, "not a path": {ID: id2, From: shop, To: "store"},
		"in itself": {ID: id2, From: shop, To: shop + "/store"}, "over the one around it": {ID: id2, From: shop, To: "/w"}, "nowhere": {ID: id2, From: shop, To: shop},
		"out with dots": {ID: id2, From: shop, To: "/w/../store"}, "a folder that is not linked": {ID: id2, From: "/other", To: "/w/other"}, "a disk": {ID: id2, From: "/", To: shopNow},
	} {
		q.Do = wire.MoveHold
		refused(what, "pc", "key", q, 400)
	}
	refused("an unknown word", "pc", "key", wire.MoveAsk{Do: "now", ID: id2, From: shop, To: shopNow}, 400)

	// The event is only for the server to write, and a note does not say it of itself.
	m.happen(m.in, wire.Event{Kind: wire.Moved, Folder: "/elsewhere", Detail: "/elsewhere/copy", Text: "Forged"})
	if x := m.session(m.in); x.Folder != shop || x.Title != "Work" {
		t.Errorf("an app moved a session by itself: %+v", x)
	}
	if m.all() != before {
		t.Error("something changed")
	}
	m.write(200, wire.Note{Kind: wire.MemoryNote, Folder: "w", Name: "a", About: "b", Text: "c", Moved: "w/x"})
	if x := m.srv.notes.now(); x[len(x)-1].Moved != "" {
		t.Errorf("%+v", x)
	}

	// An app from before the rules has none to go by, and one that is away has no line.
	m.connect("old", "ko", wire.Hello{Folders: []string{"/w"}})
	refused("an older app", "old", "ko", hold, 409)
}

// What is in the way names a session by its ID alone: the title of a private one says what
// is in it.
func TestAMoveTellsNothingOfAPrivateSession(t *testing.T) {
	m := newMoving(t)
	id, _, err := m.srv.store.Create(wire.Session{Title: "my secret plan", Computer: m.pc, Folder: shop, Account: "o", Own: true}, "secret words", "me")
	if err != nil {
		t.Fatal(err)
	}
	_, x, text := m.says("pc", "key", wire.MoveAsk{Do: wire.MoveHold, ID: id1, From: shop, To: shopNow})
	if len(x.InWay) != 1 || x.InWay[0].ID != id || wordtest.In(text, "secret") {
		t.Error(text)
	}
	m.finish(id, "secret answer")
	m.hold(id1, shop, shopNow)
	m.must(done(id1, shopNow))
	if b, _ := json.Marshal(m.srv.state().Moves); strings.Contains(string(b), "secret") || strings.Contains(string(b), id) {
		t.Errorf("%s", b)
	}
}

// Who had the folder closed for something, still has it so after the move: also if that
// came from another computer just then, under the old name.
func TestNoNarrowingIsLostInAMove(t *testing.T) {
	m := newMoving(t)
	zero := int64(1)
	m.hello.Cut = &zero
	m.link()
	local := func(folder string) wire.Cut {
		return wire.Cut{Folder: folder, What: wire.Push, Kind: wire.Claude, Account: "Seat", To: wire.No, By: "laptop"}
	}
	send := func(list ...wire.Cut) {
		t.Helper()
		if got := m.do("laptop", "kl", "POST", "/api/app/cuts", list); got != 204 {
			t.Fatal(got)
		}
	}
	send(local("w/shop"))
	first := m.srv.cuts.lastLocked()
	x := m.hold(id1, shop, shopNow)
	if x.Cut != first {
		t.Errorf("the app has to know %d, and hears %d", first, x.Cut)
	}
	send(local("w/shop"), local("w/shop/deep"), local("w/shopping"))
	m.do("pc", "key", "POST", "/api/app/cuts", []wire.Cut{local("w/shop")}) // its own, so it has that
	m.srv.moves.step = func(step string) error {
		if step == "folders" {
			return errors.New("the server ends here")
		}
		return nil
	}
	m.says("pc", "key", done(id1, shopNow))
	m.restart()
	got := []string{}
	for _, c := range m.srv.cuts.after(m.pc, &first) {
		if isIn("w/store", c.Folder) {
			got = append(got, c.Folder+" "+c.What+" "+c.To+" "+c.Account)
		}
	}
	slices.Sort(got)
	if got = slices.Compact(got); !slices.Equal(got, []string{"w/store push no Seat", "w/store/deep push no Seat"}) {
		t.Errorf("%q", got)
	}
	for _, c := range m.srv.cuts.after(m.old, &first) {
		if isIn("w/store", c.Folder) {
			t.Errorf("another computer got it too: %+v", c)
		}
	}
}

func TestOnlyCapitals(t *testing.T) {
	for _, slash := range []string{"/", `\`} {
		m := newMoving(t)
		at := func(p string) string {
			if slash == "/" {
				return p
			}
			return "D:" + strings.ReplaceAll(p, "/", `\`)
		}
		if slash != "/" {
			m.hello.Rights = []wire.Folder{{Path: at("/w")}, {Path: at(shop)}}
			m.link()
			if _, err := m.srv.store.Move(m.in, func(wire.Session) *wire.Event {
				return &wire.Event{Folder: at(shop), Detail: at(shop + "/.workmate/c")}
			}); err != nil {
				t.Fatal(err)
			}
		}
		notes := len(m.srv.notes.all)
		x := m.hold(id1, at(shop), at("/w/Shop"))
		if !x.Held || x.Along != (wire.Along{}) || len(x.Others) > 0 {
			t.Fatalf("%+v", x)
		}
		m.write(200, wire.Note{Kind: wire.MemoryNote, Folder: "w/shop", Name: "new", About: "y", Text: "z"}) // the name stays
		m.must(wire.MoveAsk{Do: wire.MoveDone, ID: id1, Folders: []wire.Folder{{Path: at("/w")}, {Path: at("/w/Shop")}}})
		if y := m.session(m.in); y.Folder != at("/w/Shop") || y.Dir != at("/w/Shop/.workmate/c") || len(m.srv.notes.all) != notes+1 {
			t.Errorf("%+v, and %d notes", y, len(m.srv.notes.all))
		}
	}
}

// Who has the folder too: by name, on each computer, also twice on one.
func TestWhoLosesWhatGoesAlong(t *testing.T) {
	m := newMoving(t)
	m.hello.Rights = append(m.hello.Rights, wire.Folder{Path: "/disk/w/shop"}, wire.Folder{Path: "/disk/w"})
	m.hello.Folders = append(m.hello.Folders, "/disk/w/shop", "/disk/w")
	m.link()
	m.srv.devices.missing(m.pc, []string{"/disk/w/shop"})
	m.srv.devices.linked(m.laptop, []string{`D:\W\Shop`}) // without the one around it that is only "shop"
	cmds, _ := m.connect("old", "ko", wire.Hello{Looks: true, Folders: []string{"/w"}, Rights: []wire.Folder{{Path: "/w"}}})
	go func() { // it has the folder
		for {
			l, err := cmds.ReadString('\n')
			if err != nil {
				return
			}
			var c wire.Command
			if v, ok := strings.CutPrefix(l, "data: "); ok && json.Unmarshal([]byte(v), &c) == nil && c.Type == wire.Look && c.Folder == shop {
				m.do("old", "ko", "POST", "/api/app/looked", wire.Looked{ID: c.ID})
			}
		}
	}()
	was := askTime
	askTime = time.Second // the app of this test does not answer about its own second folder
	defer func() { askTime = was }()
	x := m.must(wire.MoveAsk{Do: wire.MoveLook, From: shop, To: shopNow})
	if want := []wire.HasToo{{Computer: m.pc, Path: "/disk/w/shop"}, {Computer: m.old, Path: shop, Sure: true}}; !sameOthers(x.Others, want) {
		t.Errorf("%+v", x.Others)
	}
}

// A person also sees what counts for the folder once it has its new name.
func TestWhatIsUnderTheNewName(t *testing.T) {
	m := newMoving(t)
	m.write(200, wire.Note{Kind: wire.Skill, Folder: "w/store", Name: "pack", About: "how", Text: "with care"})
	m.write(200, wire.Note{Kind: wire.MemoryNote, Folder: "w/store/deep", Name: "size", About: "the size", Text: "small"})
	m.share(wire.File{Folder: "w/store", Name: "d.txt"})
	if err := m.srv.devices.linked(m.laptop, []string{`D:\W`, `D:\W\Store`}); err != nil {
		t.Fatal(err)
	}
	x := m.must(wire.MoveAsk{Do: wire.MoveLook, From: shop, To: shopNow})
	if want := (wire.Along{Skills: 1, Memory: 1, Files: 1}); x.Joins != want {
		t.Errorf("%+v", x.Joins)
	}
	if want := []wire.HasToo{{Computer: m.laptop, Path: `D:\W\Store`, Sure: true, Off: true}, {Computer: m.old, Path: shopNow, Off: true}}; !sameOthers(x.JoinedBy, want) {
		t.Errorf("%+v", x.JoinedBy)
	}
	if want := (wire.Along{Instructions: 1, Skills: 1, Memory: 1, Files: 2, Starts: 1}); x.Along != want {
		t.Errorf("%+v", x.Along)
	}
	if want := []wire.HasToo{{Computer: m.laptop, Path: `D:\W\shop`, Off: true}, {Computer: m.old, Path: shop, Off: true}}; !sameOthers(x.Others, want) {
		t.Errorf("%+v", x.Others)
	}
	// Once the folder is held it says all of that again, as it is then.
	m.write(200, wire.Note{Kind: wire.MemoryNote, Folder: "w/store", Name: "colour", About: "the colour", Text: "red"})
	if y := m.hold(id1, shop, shopNow); y.Joins != (wire.Along{Skills: 1, Memory: 2, Files: 1}) || !sameOthers(y.JoinedBy, x.JoinedBy) || y.Along != x.Along || !sameOthers(y.Others, x.Others) {
		t.Errorf("%+v", y)
	}
	m.must(wire.MoveAsk{Do: wire.MoveLetGo, ID: id1})
	if x := m.must(wire.MoveAsk{Do: wire.MoveLook, From: shop, To: "/w/free"}); x.Joins != (wire.Along{}) || len(x.JoinedBy) != 2 {
		t.Errorf("%+v", x) // whoever has the folder around it can have that one too
	}
}

// tool gives this server one tool that is on in these folders, but not in those.
func (m *moving) tool(on, not []string) {
	m.t.Helper()
	b, _ := json.Marshal(map[string]any{"version": toolbox.Version, "tools": []toolbox.Tool{{ID: "atool", Name: "Notes", Short: "notes", Address: "https://notes.example/mcp", Folders: on, Not: not, Round: 1, Since: 1}}})
	if err := os.MkdirAll(filepath.Join(m.srv.opt.Dir, "tools"), 0o700); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.srv.opt.Dir, "tools", "rules.json"), b, 0o600); err != nil {
		m.t.Fatal(err)
	}
	m.restart()
	m.link()
}

func (m *moving) toolFolders() (on, not []string) {
	v := m.srv.tools.Views()[0]
	return v.Folders, v.Not
}

var notesThere = []wire.ToolThere{{ID: "atool", Name: "Notes"}} // what waits after m.tool

// The choices of a tool for a folder go along with its name, and come back with it.
func TestToolsMoveAlong(t *testing.T) {
	m := newMoving(t)
	m.tool([]string{"w/shop", "w/shopping"}, []string{"w/shop/deep"})
	look := m.must(wire.MoveAsk{Do: wire.MoveLook, From: shop, To: shopNow})
	if look.Along.Tools != 2 || look.Joins.Tools != 0 || len(look.InWay) != 0 {
		t.Fatalf("%+v", look)
	}
	// It stops right after it, and the next start does it once more.
	m.hold(id1, shop, shopNow)
	m.srv.moves.step = func(step string) error {
		if step == "tools" {
			return errors.New("the server ends here")
		}
		return nil
	}
	m.says("pc", "key", done(id1, shopNow))
	m.restart()
	m.link()
	if on, not := m.toolFolders(); !slices.Equal(on, []string{"w/store", "w/shopping"}) || !slices.Equal(not, []string{"w/store/deep"}) {
		t.Error(on, not)
	}
	// The same goes for another place.
	m = newMoving(t)
	m.tool([]string{"w/deep/shop"}, nil)
	if look := m.must(wire.MoveAsk{Do: wire.MoveLook, From: shop, To: "/w/deep/shop"}); len(look.InWay) > 0 || !slices.Equal(look.Tools, notesThere) {
		t.Fatalf("%+v", look)
	}
	// With a file that cannot be read there are no tools, and a folder still moves.
	m = newMoving(t)
	m.tool(nil, nil)
	os.WriteFile(filepath.Join(m.srv.opt.Dir, "tools", "rules.json"), []byte("{"), 0o600)
	m.restart()
	m.link()
	m.hold(id1, shop, shopNow)
	if x := m.must(done(id1, shopNow)); !x.Done {
		t.Errorf("%+v", x)
	}
}

// What somebody chose for the new name while the folder was on its way stays there when it goes back.
func TestToolsStayWithTheirName(t *testing.T) {
	m := newMoving(t)
	m.hold(id1, shop, shopNow)
	m.tool([]string{"w/store/site"}, nil)
	m.must(done(id1, shopNow))
	back := wire.MoveAsk{Do: wire.MoveHold, ID: id2, From: shopNow, To: shop, Knows: true, Back: id1}
	if x := m.must(back); !x.Held || x.Along.Tools != 0 || !slices.ContainsFunc(x.Stays, func(s wire.Stays) bool { return s.Kind == "tool" && s.Name == "Notes" && s.Folder == "w/store/site" }) {
		t.Fatalf("%+v", x)
	}
	m.must(done(id2, shop))
	if on, _ := m.toolFolders(); !slices.Equal(on, []string{"w/store/site"}) {
		t.Error(on)
	}
}

// A folder can come to a name that has a choice for a tool. Its computer hears which tools have to wait in it
// before anything changes, and nobody else notices: the choice there stays as it was.
func TestANameThatHasATool(t *testing.T) {
	steps := []string{"", "notes", "starts", "files", "tools", "cuts", "folders", "sessions", "end"}
	for _, stop := range steps { // the server ends right after that one, and the next start does it once more
		m := newMoving(t)
		m.tool([]string{"w/shop", "w/store"}, []string{"w/shop/deep", "w/store/site"})
		look := m.must(wire.MoveAsk{Do: wire.MoveLook, From: shop, To: shopNow})
		got := m.hold(id1, shop, shopNow)
		if !slices.Equal(look.Tools, notesThere) || !slices.Equal(got.Tools, notesThere) || !got.Held || len(look.InWay) > 0 {
			t.Fatalf("%+v\n%+v", look, got)
		}
		if again := m.hold(id1, shop, shopNow); !slices.Equal(again.Tools, notesThere) {
			t.Errorf("asked once more: %+v", again)
		}
		// While it is held nobody can choose a tool for either name.
		if err := m.srv.moves.named("w/store/site"); err == nil {
			t.Error("a tool can get a choice for the new name meanwhile")
		}
		m.srv.moves.step = func(step string) error {
			if step == stop {
				return errors.New("the server ends here")
			}
			return nil
		}
		m.says("pc", "key", done(id1, shopNow))
		if stop != "" {
			m.restart()
			m.link()
		}
		// The old computer and the laptop can have that name too, so the choice stays there for them.
		if on, not := m.toolFolders(); !same(on, "w/shop", "w/store") || !same(not, "w/store/deep", "w/store/site") {
			t.Errorf("a stop after %q: on %q, off %q", stop, on, not)
		}
		// Back again the tool does not wait for the choice that the folder left there itself.
		back := wire.MoveAsk{Do: wire.MoveHold, ID: id2, From: shopNow, To: shop, Knows: true, Back: id1}
		if x := m.must(back); !x.Held || len(x.Tools) != 0 {
			t.Errorf("a stop after %q, back: %+v", stop, x)
		}
		m.must(done(id2, shop))
		if on, not := m.toolFolders(); !same(on, "w/shop", "w/store") || !same(not, "w/shop/deep", "w/store/site") {
			t.Errorf("a stop after %q, back: on %q, off %q", stop, on, not)
		}
	}
}

func same(got []string, want ...string) bool {
	return slices.Equal(slices.Sorted(slices.Values(got)), want)
}

// Somebody changed what stands under the old name since. Then the tool waits there as well.
func TestAToolWaitsUnderTheOldNameToo(t *testing.T) {
	m := newMoving(t)
	m.tool([]string{"w/shop", "w/store"}, nil)
	m.hold(id1, shop, shopNow)
	m.must(done(id1, shopNow))
	m.tool([]string{"w/store"}, []string{"w/shop"})
	back := m.must(wire.MoveAsk{Do: wire.MoveHold, ID: id2, From: shopNow, To: shop, Knows: true, Back: id1})
	if !slices.Equal(back.Tools, notesThere) {
		t.Fatalf("%+v", back)
	}
	m.must(done(id2, shop))
	if on, not := m.toolFolders(); !same(on, "w/store") || !same(not, "w/shop") {
		t.Errorf("on %q, off %q", on, not)
	}
}

// An app that became an older one while its folder was held does not know that a tool has to wait.
func TestAnAppThatBecameOlderInAMove(t *testing.T) {
	m := newMoving(t)
	m.tool([]string{"w/store"}, nil)
	m.hold(id1, shop, shopNow)
	before := m.all()
	m.hello.Tools = 3
	m.link()
	if code, _, text := m.says("pc", "key", done(id1, shopNow)); code != 409 || !strings.Contains(text, "older") || m.all() != before {
		t.Fatal(code, text)
	}
	m.hello.Tools = wire.ToolRules
	m.link()
	if x := m.must(done(id1, shopNow)); !x.Done {
		t.Errorf("%+v", x)
	}
}

// A choice for a name and a hold of that name do not pass each other: one of the two hears of the other.
func TestAChoiceForAToolWaitsForAHold(t *testing.T) {
	m := newMoving(t)
	m.tool([]string{"w/shop"}, nil)
	m.srv.moves.turn.Lock()
	came := make(chan int)
	v := m.srv.tools.Views()[0]
	r := toolbox.Rules{Seen: v.Seq, Knows: wire.ToolRules, Name: "Notes", Folders: []string{"w/shop", "w/store"}}
	go func() { came <- m.do("pc", "key", "POST", "/api/tools/atool", r) }()
	select {
	case code := <-came:
		t.Error("it did not wait:", code)
	case <-time.After(100 * time.Millisecond):
	}
	m.srv.moves.turn.Unlock()
	if code := <-came; code != 200 {
		t.Error(code)
	}
}

// The state has the last ones, and those that are held go by no number.
func TestTheLastMoves(t *testing.T) {
	m, err := openMoves(filepath.Join(t.TempDir(), "moves.json"))
	if err != nil {
		t.Fatal(err)
	}
	m.put(move{Move: wire.Move{ID: "held", Held: true}})
	for i := range wire.MostMoves + 5 {
		if err := m.put(move{Move: wire.Move{ID: fmt.Sprint(i)}}); err != nil {
			t.Fatal(err)
		}
	}
	again, err := openMoves(m.path)
	if err != nil {
		t.Fatal(err)
	}
	if list := again.shown(); len(list) != wire.MostMoves+1 || list[0].ID != "held" || list[1].ID != "5" || list[len(list)-1].ID != fmt.Sprint(wire.MostMoves+4) {
		t.Errorf("%+v", list)
	}
	os.WriteFile(m.path, []byte("{"), 0o600)
	if _, err := New(Options{Dir: filepath.Dir(m.path)}); err == nil || !strings.Contains(err.Error(), "moves.json") {
		t.Errorf("a server goes on without what it held: %v", err)
	}
}

// A computer that is removed never lets go by itself.
func TestARemovedComputerHoldsNothing(t *testing.T) {
	m := newMoving(t)
	m.hold(id1, shop, shopNow)
	if err := m.srv.Remove(m.pc); err != nil {
		t.Fatal(err)
	}
	if m.srv.moves.named("w/shop") != nil || len(m.srv.state().Moves) > 0 {
		t.Error("the name is still held for the others")
	}
	if _, err := m.srv.store.Session(m.in); errors.Is(err, store.ErrUnknown) {
		t.Error("its sessions are gone")
	}
}

// The computer goes away for good while its folder is held. Nobody knows whether the folder
// got there, so all that the server has stays under the old name.
func TestARemovedComputerLeavesTheNames(t *testing.T) {
	m := newMoving(t)
	before := m.all()
	m.hold(id1, shop, shopNow)
	m.restart()
	// The pages can say whose it is, also while that computer is off.
	st := m.srv.state()
	if len(st.Moves) != 1 || !st.Moves[0].Held || st.Moves[0].Computer != m.pc || !slices.ContainsFunc(st.Devices, func(d wire.Device) bool { return d.ID == m.pc && d.Name == "pc" }) {
		t.Fatalf("%+v, %+v", st.Moves, st.Devices)
	}
	if err := m.srv.Remove(m.pc); err != nil {
		t.Fatal(err)
	}
	var now, was map[string]any
	json.Unmarshal([]byte(m.all()), &now)
	json.Unmarshal([]byte(before), &was)
	noPC := func(rows any) (out []any) { // the linked folders of a computer go with it
		for _, x := range rows.([]any) {
			if !strings.HasPrefix(x.(string), m.pc+"[") {
				out = append(out, x)
			}
		}
		return out
	}
	now["rows"], was["rows"] = noPC(now["rows"]), noPC(was["rows"])
	if !reflect.DeepEqual(now, was) {
		t.Errorf("%v\nwant\n%v", now, was)
	}
	m.write(200, wire.Note{Kind: wire.Instructions, Folder: "w/shop", Text: "from another computer"})

	// A word that was on its way while the computer was removed holds nothing.
	var no refusal
	if _, err := m.srv.moveWord(caller{id: m.pc, name: "pc", isComputer: true}, wire.MoveAsk{Do: wire.MoveHold, ID: id2, From: shop, To: shopNow}); !errors.As(err, &no) || no.code != 403 || len(m.srv.state().Moves) > 0 {
		t.Error(err)
	}
}

// The folder is at its new place, and the server could not finish. Whose app never comes
// back is no reason to wait: it is finished when that computer is removed.
func TestARemovedComputerEndsWhatWasGoing(t *testing.T) {
	for _, at := range steps[:len(steps)-1] {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			m := newMoving(t)
			m.hold(id1, shop, shopNow)
			m.srv.moves.step = func(step string) error {
				if step == at {
					return errors.New("the disk is full")
				}
				return nil
			}
			if code, _, _ := m.says("pc", "key", done(id1, shopNow)); code != 500 {
				t.Fatal(code)
			}
			if st := m.srv.state(); len(st.Moves) != 1 || !st.Moves[0].Held || st.Moves[0].Computer != m.pc {
				t.Errorf("%+v", st.Moves)
			}
			m.srv.moves.step = nil
			if err := m.srv.Remove(m.pc); err != nil {
				t.Fatal(err)
			}
			if st := m.srv.state(); len(st.Moves) != 1 || st.Moves[0].Held || m.srv.moves.named("w/shop") != nil {
				t.Errorf("it is still held: %+v", st.Moves)
			}
			if x := m.session(m.in); x.Folder != shopNow || x.Dir != shopNow+"/.workmate/c" {
				t.Errorf("%+v", x)
			}
			for _, x := range m.srv.notes.now() {
				if isIn("w/shop", x.Folder) {
					t.Errorf("%+v", x)
				}
			}
			for _, x := range m.srv.files.all() {
				if isIn("w/shop", x.Folder) {
					t.Errorf("%+v", x)
				}
			}
		})
	}
}

// A session on another computer runs something on this one. Where that reaches nobody
// knows, so it is in the way of each folder there, and none begins while one is held.
func TestACommandFromAnotherComputer(t *testing.T) {
	m := newMoving(t)
	m.hello.Far = true
	m.link()
	m.connect("old", "ko", wire.Hello{Live: []string{m.elsewhere}, Far: true, Folders: []string{"/w"}, Rights: []wire.Folder{{Path: "/w", Direct: true}}})
	if _, err := m.srv.store.Append(m.elsewhere, wire.Event{Kind: wire.User, ID: "m", Text: "more", Account: "c"}, wire.Event{Kind: wire.Got, ID: "user:m", OK: true}); err != nil {
		t.Fatal(err)
	}
	far := func(do, to string) (code int, id, text string) {
		t.Helper()
		resp := m.request(t.Context(), "old", "ko", "POST", "/api/app/far", wire.Far{Session: m.elsewhere, To: to, Do: do, Path: "/w/shopping", Command: "make"})
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		var out struct{ ID string }
		json.Unmarshal(b, &out)
		return resp.StatusCode, out.ID, strings.TrimSpace(string(b))
	}
	code, id, text := far(wire.FarRun, "pc")
	if code != 200 {
		t.Fatal(code, text)
	}
	want := []wire.InWay{{What: wire.WayFar, ID: m.elsewhere}}
	if x := m.must(wire.MoveAsk{Do: wire.MoveLook, From: shop, To: shopNow}); !reflect.DeepEqual(x.InWay, want) {
		t.Errorf("a look: %+v", x.InWay)
	}
	if x := m.hold(id1, shop, shopNow); !reflect.DeepEqual(x.InWay, want) || x.Held {
		t.Errorf("%+v", x)
	}
	if got := m.do("pc", "key", "POST", "/api/app/far/"+id+"/step", wire.FarStep{Do: "done", Text: "made", OK: true}); got != 204 {
		t.Fatal(got)
	}
	if x := m.hold(id1, shop, shopNow); !x.Held {
		t.Fatalf("%+v", x)
	}
	for _, do := range []string{wire.FarRun, wire.FarStart, wire.FarGet, wire.FarLook} {
		if code, _, text := far(do, "pc"); code != 409 || text != errMovingThere.why {
			t.Errorf("%s: %d %s", do, code, text)
		}
	}
	if len(m.srv.farsOn(m.pc)) > 0 {
		t.Error("one waits there")
	}
	if code, _, text := far(wire.FarRun, "old"); code != 200 {
		t.Errorf("on a computer that holds nothing: %d %s", code, text)
	}
	m.must(wire.MoveAsk{Do: wire.MoveLetGo, ID: id1})
	if code, _, text := far(wire.FarRun, "pc"); code != 200 {
		t.Errorf("after it: %d %s", code, text)
	}
}

// The server stops right after a computer was removed, before it let go what that held. The
// next one does it: nobody else would, and the name is held for every computer.
func TestAHoldOfARemovedComputerEndsAtTheStart(t *testing.T) {
	m := newMoving(t)
	m.hold(id1, shop, shopNow)
	m.restart()
	if st := m.srv.state(); len(st.Moves) != 1 || !st.Moves[0].Held {
		t.Fatalf("a computer that is linked lost its hold: %+v", st.Moves)
	}
	if err := m.srv.devices.remove(m.pc); err != nil { // the first step of Remove
		t.Fatal(err)
	}
	m.restart()
	if st := m.srv.state(); len(st.Moves) > 0 {
		t.Errorf("it is still held: %+v", st.Moves)
	}
	m.write(200, wire.Note{Kind: wire.Instructions, Folder: "w/shop", Text: "from another computer"})
	m.restart()
	if st := m.srv.state(); len(st.Moves) > 0 {
		t.Errorf("it came back: %+v", st.Moves)
	}
}

// A move stops halfway, and an earlier server is put back. That has the notes under both names,
// and somebody changes one under the old name. When the move is finished later, both stay.
func TestAMoveThatIsFinishedLaterKeepsWhatWasWritten(t *testing.T) {
	m := newMoving(t)
	m.hold(id1, shop, shopNow)
	m.srv.moves.step = func(step string) error { return errors.New("the disk is full") }
	if code, _, _ := m.says("pc", "key", done(id1, shopNow)); code != 500 {
		t.Fatal(code)
	}
	// The earlier server skips the lines that say that a note went along, and writes its own
	// behind them.
	path := filepath.Join(m.srv.opt.Dir, "notes.jsonl")
	all, _ := notesBefore(t, path)
	last := int64(0)
	for _, n := range all {
		last = max(last, n.N)
	}
	line, _ := json.Marshal(wire.Note{Kind: wire.Instructions, Folder: "w/shop", Text: "written meanwhile", N: last + 1, By: "phone"})
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\n" + string(line) + "\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	for range 2 { // and once more changes nothing
		m.restart()
		if st := m.srv.state(); len(st.Moves) != 1 || st.Moves[0].Held {
			t.Errorf("it is not finished: %+v", st.Moves)
		}
		got := []string{}
		for _, n := range m.srv.notes.now() {
			if n.Kind == wire.Instructions && (isIn("w/shop", n.Folder) || isIn("w/store", n.Folder)) || isIn("w/shop", n.Folder) {
				got = append(got, n.Folder+": "+n.Text)
			}
		}
		slices.Sort(got)
		if want := []string{"w/shop: written meanwhile", "w/store: be kind"}; !slices.Equal(got, want) {
			t.Errorf("%q, want %q", got, want)
		}
	}
	if x := m.session(m.in); x.Folder != shopNow {
		t.Errorf("%+v", x)
	}
}
