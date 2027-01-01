package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// back is the hold of a move that puts the first one back.
func (m *moving) back() wire.MoveAsk {
	return wire.MoveAsk{Do: wire.MoveHold, ID: id2, From: shopNow, To: shop, Back: id1}
}

// kept is what the server keeps by the name of a folder, but for that it went.
func (m *moving) kept() (out []string) {
	for _, n := range m.srv.notes.now() {
		out = append(out, strings.Join([]string{n.Folder, n.Kind, n.Name, n.Text}, "|"))
	}
	for name, x := range m.srv.starts.list() {
		out = append(out, fmt.Sprintf("%s|start|%s%s", name, x.Place, x.Role))
	}
	for _, f := range m.srv.files.all() {
		out = append(out, f.Folder+"|file|"+f.Name)
	}
	slices.Sort(out)
	return out
}

// also puts something under the new name before the move, as a folder of the laptop has it.
func (m *moving) also() {
	m.t.Helper()
	m.write(200, wire.Note{Kind: wire.Skill, Folder: "w/store", Name: "pack", About: "how", Text: "with care"})
	m.write(200, wire.Note{Kind: wire.Instructions, Folder: "w/store", Text: "be kind"}) // both have this one
	m.share(wire.File{Folder: "w/store", Name: "a.txt"})                                 // the other one gets a number
	m.share(wire.File{Folder: "w/store", Name: "d.txt"})
	box := wire.Start{Place: wire.Sandbox}
	if err := m.srv.starts.set("w/store/own", &box); err != nil {
		m.t.Fatal(err)
	}
}

// What went along goes back, and what was under the new name before that stays there. That also holds
// if the server ends after any part of it.
func TestAFolderIsPutBack(t *testing.T) {
	for _, joined := range []bool{false, true} {
		for _, step := range []string{"", "notes", "starts", "files", "tools", "cuts", "folders", "sessions"} {
			t.Run(fmt.Sprint(joined, step), func(t *testing.T) {
				m := newMoving(t)
				if joined {
					m.also()
				}
				before := m.kept()
				m.hold(id1, shop, shopNow)
				m.must(done(id1, shopNow))
				if now := m.kept(); slices.Equal(now, before) {
					t.Fatal("the test proves nothing")
				}
				m.write(200, wire.Note{Kind: wire.MemoryNote, Folder: "w/store", Name: "new", About: "x", Text: "written since"})
				m.hello.Folders, m.hello.Rights = []string{"/w", shopNow, shopNow + "/deep"}, done(id1, shopNow).Folders
				m.restart() // it is known on the disk
				m.link()
				look := m.back()
				look.Do = wire.MoveLook
				if x := m.must(look); len(x.InWay) > 0 {
					t.Fatalf("%+v", x.InWay)
				}
				x := m.must(m.back())
				if x.Back != id1 {
					t.Errorf("%+v", x.Move)
				}
				if step != "" {
					m.srv.moves.step = func(at string) error {
						if at == step {
							return errors.New("the server ends here")
						}
						return nil
					}
				}
				if code, _, text := m.says("pc", "key", done(id2, shop)); step == "" && code != 200 {
					t.Fatal(code, text)
				}
				if step != "" {
					m.restart()
				}
				want := append(slices.Clone(before), "w/shop|memory|new|written since")
				slices.Sort(want)
				if now := m.kept(); !slices.Equal(now, want) {
					t.Errorf("it is\n%s\nand has to be\n%s", strings.Join(now, "\n"), strings.Join(want, "\n"))
				}
				if s := m.session(m.in); s.Folder != shop || s.Dir != shop+"/.workmate/c" {
					t.Errorf("%+v", s)
				}
			})
		}
	}
}

// A text that somebody wrote under the old name since then stops it, and so does one that both had
// and that is another one now. Nothing changes then.
func TestAnotherTextStopsPuttingBack(t *testing.T) {
	for _, joined := range []bool{false, true} {
		m := newMoving(t)
		if joined {
			m.also()
		}
		m.hold(id1, shop, shopNow)
		m.must(done(id1, shopNow))
		m.write(200, wire.Note{Kind: wire.Instructions, Folder: "w/shop", Text: "be strict"})
		m.hello.Folders, m.hello.Rights = []string{"/w", shopNow}, done(id1, shopNow).Folders
		m.link()
		was := m.kept()
		code, x, _ := m.says("pc", "key", m.back())
		if code != 200 || len(x.InWay) != 1 || x.InWay[0].What != wire.WayNote || x.InWay[0].Folder != "w/shop" {
			t.Errorf("%d %+v", code, x)
		}
		if m.srv.moves.at(m.pc, shopNow) != nil || !slices.Equal(was, m.kept()) {
			t.Error("it is held, or something changed")
		}
	}
}

// If the server does not know the first one, nobody can tell what was whose. It only goes back if no
// other folder has the name.
func TestPuttingBackWhatTheServerForgot(t *testing.T) {
	m := newMoving(t)
	m.hold(id1, shop, shopNow)
	m.must(done(id1, shopNow))
	m.hello.Folders, m.hello.Rights = []string{"/w", shopNow}, done(id1, shopNow).Folders
	m.link()
	q := m.back()
	q.Back = "themoveofnobody"
	if code, _, text := m.says("pc", "key", q); code != 409 || !strings.Contains(text, "another folder has this name too") {
		t.Errorf("%d %s", code, text)
	}
	// Another computer cannot say that a move of this one is its own.
	m.must(m.back())
	m.must(wire.MoveAsk{Do: wire.MoveLetGo, ID: id2})
	n := newMoving(t)
	n.also()
	n.hold(id1, shop, shopNow)
	n.must(done(id1, shopNow))
	n.connect("old", "ko", wire.Hello{Live: []string{}, Looks: true, Folders: []string{"/w", shopNow}, Rights: []wire.Folder{{Path: "/w"}, {Path: shopNow}}})
	if code, _, _ := n.says("old", "ko", wire.MoveAsk{Do: wire.MoveHold, ID: id2, From: shopNow, To: shop, Back: id1}); code != 409 {
		t.Errorf("the move of another computer: %d", code)
	}
}

// What a person takes away while a folder is held is kept, by each of its names, and the computer gets
// it by the old one and by the new one. The end of the hold says which was the last.
func TestANarrowingInAHeldFolder(t *testing.T) {
	for _, by := range []string{shop, shopNow} {
		for _, lets := range []bool{false, true} {
			m := newMoving(t)
			zero := int64(0)
			m.hello.Cut = &zero
			m.link()
			start := m.srv.cuts.lastLocked()
			m.hold(id1, shop, shopNow)
			if code, text := m.text("phone", "POST", "/api/folders", map[string]string{"computer": m.pc, "folder": by, "account": "c", "what": wire.Push, "to": wire.No}); code != 204 {
				t.Fatalf("by %s: %d %s", by, code, text)
			}
			if code, text := m.text("phone", "POST", "/api/folders/models", map[string]any{"computer": m.pc, "folder": by, "picks": map[string][]string{"c": {}}}); code != 204 && code != 400 {
				t.Fatalf("models by %s: %d %s", by, code, text)
			}
			first := m.srv.cuts.after(m.pc, &start)
			if len(first) == 0 || first[0].Folder != "w/shop" || first[0].What != wire.Push {
				t.Fatalf("by %s: %+v", by, first)
			}
			var x wire.Moving
			want := []string{"w/shop"}
			if lets {
				x = m.must(wire.MoveAsk{Do: wire.MoveLetGo, ID: id1})
			} else {
				x = m.must(done(id1, shopNow))
				want = append(want, "w/store")
			}
			got := []string{}
			for _, c := range m.srv.cuts.after(m.pc, &start) {
				if c.What == wire.Push && !slices.Contains(got, c.Folder) {
					got = append(got, c.Folder)
				}
			}
			if !slices.Equal(got, want) || x.Last == nil || *x.Last != m.srv.cuts.lastFor(m.pc) || *x.Last <= start {
				t.Errorf("by %s, let go %v: %q, and the last is %d", by, lets, got, *x.Last)
			}
		}
	}
}

// A hold counts only for its own computer: what is about the folder with the same name on another one
// goes on. Only what both share by that name waits, and a new name for it.
func TestAHoldIsOfOneComputer(t *testing.T) {
	m := newMoving(t)
	who := map[string]wire.Rule{"c": {Use: wire.Yes, Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes}}
	theirs := m.hello
	theirs.Rights = []wire.Folder{{Path: "/w", Direct: true, Who: who}, {Path: shop, Direct: true, Who: who}, {Path: shopNow, Direct: true, Who: who}}
	theirs.Folders = []string{"/w", shop, shopNow}
	theirs.Gets = true
	cmds, _ := m.connect("old", "ko", theirs)
	go func() { // it makes each folder that it is asked for, and gets each message
		for {
			l, err := cmds.ReadString('\n')
			if err != nil {
				return
			}
			var c wire.Command
			if v, ok := strings.CutPrefix(l, "data: "); ok && json.Unmarshal([]byte(v), &c) == nil && c.Type == wire.Make {
				m.do("old", "ko", "POST", "/api/app/looked", wire.Looked{ID: c.ID})
			}
		}
	}()
	m.hold(id1, shop, shopNow)
	for _, folder := range []string{shop, shopNow} {
		for _, q := range []struct {
			path string
			body any
			good int
		}{
			{"/api/folders", map[string]string{"computer": m.old, "folder": folder, "account": "c", "what": wire.Push, "to": wire.No}, 204},
			{"/api/folders/new", map[string]string{"computer": m.old, "folder": folder, "name": "x"}, 200},
			{"/api/sessions", map[string]string{"computer": m.old, "folder": folder, "account": "c", "model": "big", "place": wire.Direct, "text": "go"}, 200},
		} {
			code, text := m.text("phone", "POST", q.path, q.body)
			if code != q.good {
				t.Errorf("%s in %s: %d %s", q.path, folder, code, text)
			}
		}
	}
	if code, text := m.text("phone", "POST", "/api/sessions/"+m.elsewhere+"/messages", map[string]string{"text": "more"}); code != http.StatusNoContent {
		t.Errorf("a message there: %d %s", code, text)
	}
	if code, text := m.text("phone", "POST", "/api/notes", wire.NoteChange{Note: wire.Note{Kind: wire.MemoryNote, Folder: "w/shop", Name: "x", About: "y", Text: "z"}}); code != 409 {
		t.Errorf("what both share: %d %s", code, text)
	}
	if code, _, text := m.says("old", "ko", wire.MoveAsk{Do: wire.MoveHold, ID: id2, From: shop, To: "/w/depot"}); code != 409 || !strings.Contains(text, "on another computer") {
		t.Errorf("another name there: %d %s", code, text)
	}
}

// Who looks at putting a name back sees what stays under the present one: what was there before, and
// not what both had, because that goes back too.
func TestALookSaysWhatStays(t *testing.T) {
	m := newMoving(t)
	m.also()
	m.hold(id1, shop, shopNow)
	first := m.must(done(id1, shopNow))
	m.hello.Folders, m.hello.Rights = []string{"/w", shopNow, shopNow + "/deep"}, done(id1, shopNow).Folders
	m.link()
	look := m.back()
	look.Do = wire.MoveLook
	want := []wire.Stays{{Kind: wire.Skill, Name: "pack", Folder: "w/store"}, {Kind: "start", Folder: "w/store/own"}, {Kind: "file", Name: "a.txt", Folder: "w/store"}, {Kind: "file", Name: "d.txt", Folder: "w/store"}}
	if x := m.must(look); !slices.Equal(x.Stays, want) || len(first.Stays) > 0 {
		t.Errorf("it is %+v, and has to be %+v", x.Stays, want)
	}
	m.must(m.back())
	m.must(done(id2, shop))
	for _, n := range want { // and that is so
		if n.Kind == wire.Skill && !slices.Contains(m.kept(), "w/store|skill|pack|with care") || n.Kind == "file" && !slices.Contains(m.kept(), "w/store|file|"+n.Name) {
			t.Errorf("%+v did not stay: %q", n, m.kept())
		}
	}
	// A look at a new name says nothing of it.
	m.hello.Folders, m.hello.Rights = []string{"/w", shop, shop + "/deep"}, done(id2, shop).Folders
	m.link()
	if x := m.must(wire.MoveAsk{Do: wire.MoveLook, From: shop, To: "/w/depot"}); len(x.Stays) > 0 {
		t.Errorf("%+v", x.Stays)
	}
}
