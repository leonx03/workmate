package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// takes is that a phone takes something away on that computer.
func (m *moving) takes(want int, c wire.Change) {
	m.t.Helper()
	q := map[string]string{"computer": m.pc, "folder": c.Folder, "account": c.Account, "what": c.What, "to": wire.No}
	if code, text := m.text("phone", "POST", "/api/folders", q); code != want {
		m.t.Fatalf("%s of %s: %d %s", c.What, c.Folder, code, text)
	}
}

// Each answer says which narrowing was the last, so that the app knows if it has them all.
func TestEachAnswerSaysWhatWasTakenAwayLast(t *testing.T) {
	m := newMoving(t)
	zero := int64(0)
	m.hello.Cut = &zero
	m.link()
	last := func(what string, x wire.Moving) {
		t.Helper()
		if want := m.srv.cuts.lastFor(m.pc); x.Last == nil || *x.Last != want {
			t.Errorf("%s: %+v, and the last is %d", what, x.Last, want)
		}
	}
	look := wire.MoveAsk{Do: wire.MoveLook, From: shop, To: shopNow}
	last("before any", m.must(look))
	m.takes(204, wire.Change{Folder: shop, Account: "c", What: wire.Push})
	if m.srv.cuts.lastFor(m.pc) == 0 {
		t.Fatal("the test proves nothing")
	}
	last("a look", m.must(look))
	last("a hold", m.hold(id1, shop, shopNow))
	m.takes(204, wire.Change{Folder: shop, Account: "c", What: wire.Net})
	last("the same hold again", m.hold(id1, shop, shopNow))
	last("let go", m.must(wire.MoveAsk{Do: wire.MoveLetGo, ID: id1}))
	last("let go again", m.must(wire.MoveAsk{Do: wire.MoveLetGo, ID: id1}))

	m.write(200, wire.Note{Kind: wire.Instructions, Folder: "w/store", Text: "be strict"})
	refused := m.hold("themoveofatest3", shop, shopNow)
	if len(refused.InWay) == 0 {
		t.Fatalf("nothing is in the way: %+v", refused)
	}
	last("a hold that is refused", refused)

	m.hold(id2, shop, "/w/depot")
	m.takes(204, wire.Change{Folder: shop, Account: "c", What: wire.Run})
	last("done", m.must(done(id2, "/w/depot")))
	m.takes(204, wire.Change{Folder: "/w", Account: "c", What: wire.Push})
	last("done again", m.must(done(id2, "/w/depot")))
}

// An app from before this does not wait for what was taken away. So as long as it holds a folder
// nobody can take anything away there, and it says so, as it was.
func TestAnOlderAppHoldsAFolder(t *testing.T) {
	m := newMoving(t)
	m.must(wire.MoveAsk{Do: wire.MoveHold, ID: id1, From: shop, To: shopNow})
	for _, folder := range []string{shop, shop + "/deep", shopNow} {
		m.takes(409, wire.Change{Folder: folder, Account: "c", What: wire.Push})
		if code, text := m.text("phone", "POST", "/api/folders/models", map[string]any{"computer": m.pc, "folder": folder, "picks": map[string][]string{"c": {}}}); code != 409 {
			t.Errorf("models of %s: %d %s", folder, code, text)
		}
	}
	m.takes(204, wire.Change{Folder: "/w", Account: "c", What: wire.Push}) // around it, as it was
	m.must(wire.MoveAsk{Do: wire.MoveLetGo, ID: id1})
	m.takes(204, wire.Change{Folder: shop, Account: "c", What: wire.Net})
}

// A computer that was removed can get another ID when somebody lets it in again, as one with a new key
// does. What was taken away on it
// alone goes with it, once, and so does what it asked of the server.
func TestAComputerThatWasRemovedKnowsWhatWasTakenAway(t *testing.T) {
	m := newMoving(t)
	zero := int64(0)
	m.hello.Cut = &zero
	for i := range m.hello.Rights {
		m.hello.Rights[i].Repos = []string{"me/one", "me/two"}
	}
	m.link()
	off := func(repo string) {
		t.Helper()
		if code, text := m.text("phone", "POST", "/api/folders", map[string]string{"computer": m.pc, "folder": shop, "what": wire.Repo, "repo": repo, "to": wire.No}); code != 204 {
			t.Fatal(code, text)
		}
	}
	off("me/one")
	knew := m.srv.cuts.lastFor(m.pc) // this one it had
	m.hold(id1, shop, shopNow)
	off("me/two")
	m.must(done(id1, shopNow)) // and the answer to this got lost
	was := m.pc
	if err := m.srv.Remove(was); err != nil {
		t.Fatal(err)
	}
	m.pc = m.join("pc", "new-key")
	if m.pc == was {
		t.Fatal("it has the same ID")
	}
	m.connect("pc", "new-key", m.hello)
	theirs := func(id string) (out []string) {
		for _, x := range m.srv.cuts.after(id, &knew) {
			if x.What == wire.Repo {
				out = append(out, x.Folder+" "+x.Repo)
			}
		}
		return out
	}
	if got := theirs(m.pc); len(got) != 0 {
		t.Fatalf("the test proves nothing: %q", got)
	}
	q := done(id1, shopNow)
	// Without a word of what it was, or as a computer that is still there, it gets nothing.
	for _, id := range []string{"", m.laptop} {
		if q.Was = id; id != "" {
			q.Cut = knew
		}
		if code, _, text := m.says("pc", "new-key", q); code != 403 || !strings.Contains(text, "another computer") {
			t.Errorf("as %q: %d %s", id, code, text)
		}
	}
	q.Was, q.Cut = was, knew
	var want []string
	for range 3 { // it can ask it more than once
		code, x, text := m.says("pc", "new-key", q)
		if want == nil {
			want = theirs(m.pc)
		}
		if code != 200 || !x.Done || x.Last == nil || *x.Last != m.srv.cuts.lastFor(m.pc) || *x.Last <= knew {
			t.Fatalf("%d %s", code, text)
		}
	}
	if got := theirs(m.pc); !slices.Contains(got, "w/shop me/two") || slices.Contains(got, "w/shop me/one") || !slices.Equal(got, want) {
		t.Errorf("it gets %q, and first %q", got, want)
	}
	if got := theirs(m.laptop); len(got) != 0 {
		t.Errorf("another computer gets %q", got)
	}
}
