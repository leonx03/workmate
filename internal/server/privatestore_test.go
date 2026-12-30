package server

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

var withPrivates = wire.Hello{Run: "r1", Pauses: true, Private: true, Accounts: []wire.Account{{ID: "a", Name: "a", Kind: "own", Here: true, Private: []wire.Privately{{Model: "zebramodel"}}}, {ID: "b", Name: "b", Kind: "own", Here: true}}}

// privateNet has a computer "pc" with a private thread, and an ordinary session on it.
func privateNet(t *testing.T) (n *net, pc string, id store.PrivateID, line *bufio.Reader) {
	wire.OpenPrivates(t)
	n = newNet(t)
	n.join("phone", "")
	pc = n.join("pc", "key")
	line, _ = n.connect("pc", "key", withPrivates)
	return n, pc, n.private(pc), line
}

func (n *net) private(pc string) store.PrivateID {
	n.t.Helper()
	n.until("the computer is on", func() bool { return n.srv.linkOf(pc) != nil })
	x, err := n.srv.NewPrivate(store.PrivateAbout{Title: "zebratitle", Computer: pc, Account: "a", Model: "zebramodel"})
	if err != nil {
		n.t.Fatal(err)
	}
	return x.ID
}

func (n *net) tells(peer, key, what string, body any) (int, string) {
	n.t.Helper()
	resp := n.request(n.t.Context(), peer, key, "POST", "/api/app/private/"+what, body)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, strings.TrimSpace(string(b))
}

func saidThere(id string, n int64) wire.PrivateSteps {
	return wire.PrivateSteps{Thread: id, Steps: []wire.Event{{Kind: wire.Text, Text: fmt.Sprint("zebraword ", n), Src: "s", N: n}}}
}

func (n *net) privateSteps(id store.PrivateID) []store.PrivateEvent {
	n.t.Helper()
	st, err := n.srv.privates.open(false)
	if err != nil || st == nil {
		n.t.Fatal(err)
	}
	evs, err := st.Events(id, 0, 0, 100)
	if err != nil {
		n.t.Fatal(err)
	}
	return evs
}

func TestOnlyItsComputerTellsOfAPrivateThread(t *testing.T) {
	n, pc, id, _ := privateNet(t)
	n.join("other", "key2")
	n.connect("other", "key2", withPrivates)
	ordinary, _, err := n.srv.store.Create(wire.Session{Title: "x", Computer: pc, Folder: "f", Account: "a"}, "hello", "phone")
	if err != nil {
		t.Fatal(err)
	}
	if code, text := n.tells("pc", "key", "steps", saidThere(id.String(), 1)); code != http.StatusNoContent {
		t.Fatalf("its own computer: %d %s", code, text)
	}
	if code, _ := n.tells("pc", "key", "steps", saidThere(id.String(), 1)); code != http.StatusNoContent || len(n.privateSteps(id)) != 1 {
		t.Errorf("the same step once more: %d, and there are %d", code, len(n.privateSteps(id)))
	}

	// Who may not know of it hears the same as for an ID that was never given.
	never, text := n.tells("pc", "key", "steps", saidThere(store.NewID(), 1))
	if never != http.StatusNotFound {
		t.Errorf("an ID that nobody gave: %d %s", never, text)
	}
	for _, what := range []string{"steps", "over"} {
		body := func(s string) any {
			if what == "over" {
				return wire.PrivateOver{Thread: s}
			}
			return saidThere(s, 2)
		}
		for who, try := range map[string][3]string{"another computer": {"other", "key2", id.String()}, "an ordinary session": {"pc", "key", ordinary}, "no ID": {"pc", "key", "../x"}, "nothing": {"pc", "key", ""}} {
			if code, got := n.tells(try[0], try[1], what, body(try[2])); code != never || got != text {
				t.Errorf("%s, %s: %d %s", what, who, code, got)
			}
		}
		if code, _ := n.tells("phone", "", what, body(id.String())); code != http.StatusForbidden && code != http.StatusUnauthorized {
			t.Errorf("%s, a device of a person: %d", what, code)
		}
		if code, _ := n.tells("pc", "wrong", what, body(id.String())); code < 400 {
			t.Errorf("%s, a wrong key: %d", what, code)
		}
		if code, _ := n.tells("pc", "key", what, map[string]any{"thread": id.String(), "session": ordinary}); code != http.StatusBadRequest {
			t.Errorf("%s, a request that names both: %d", what, code)
		}
	}
	if code, got := n.tells("other", "key2", "here", wire.PrivateHere{Threads: []string{id.String(), ordinary}}); code != 200 || got != `{"threads":[]}` {
		t.Errorf("another computer asks which are over: %d %s", code, got)
	}

	// The ordinary requests do not know it, and nothing of it is among the sessions.
	if n.do("pc", "key", "POST", "/api/app/events", []wire.Posted{{Session: id.String(), Event: wire.Event{Kind: wire.Text, Text: "zebra", Src: "s", N: 9}}}); len(n.srv.store.List()) != 1 || len(n.privateSteps(id)) != 1 {
		t.Error("an ordinary step came in a private thread, or made a session")
	}
	for _, path := range []string{"/api/sessions/" + id.String() + "/events", "/api/sessions/" + id.String() + "/diagnostics", "/api/diagnostics"} {
		resp := n.request(t.Context(), "phone", "", "GET", path, nil)
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if resp.Body.Close(); strings.Contains(string(b), "zebra") || strings.Contains(string(b), id.String()) {
			t.Errorf("%s has something of it", path)
		}
	}

	// A step of a newer app has a field that this server does not know.
	newer := map[string]any{"thread": id.String(), "steps": []any{map[string]any{"kind": wire.Text, "text": "newer", "src": "s", "n": 3, "later": true}}}
	if code, _ := n.tells("pc", "key", "steps", newer); code != http.StatusNoContent || len(n.privateSteps(id)) != 2 {
		t.Errorf("a step of a newer app: %d", code)
	}

	// Kinds of steps that only people, or an ordinary session, have.
	for _, kind := range []string{wire.User, wire.Delta, wire.Branch, "fault", ""} {
		q := saidThere(id.String(), 5)
		q.Steps[0].Kind = kind
		if code, _ := n.tells("pc", "key", "steps", q); code != http.StatusNoContent || len(n.privateSteps(id)) != 2 {
			t.Errorf("a step %q: %d, and there are %d", kind, code, len(n.privateSteps(id)))
		}
	}
}

// reads opens the store anew, as a start does, after something happened to its folder.
func (n *net) reads(change func(dir string)) {
	n.t.Helper()
	p := &n.srv.privates
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.st != nil {
		p.st.Close()
	}
	p.st, p.whose = nil, nil
	change(p.dir)
}

// Another computer never hears that a thread is there or was: not after its end, not while the disk
// holds on to it, and not if nobody can open it.
func TestAnotherComputerHearsNothingOfAPrivateThread(t *testing.T) {
	n, pc, id, _ := privateNet(t)
	n.join("other", "key2")
	n.connect("other", "key2", withPrivates)
	other := func(raw string) (all string) {
		t.Helper()
		for _, q := range []struct {
			what string
			body any
		}{{"steps", saidThere(raw, 1)}, {"over", wire.PrivateOver{Thread: raw, Last: true}}, {"here", wire.PrivateHere{Threads: []string{raw}}}, {"over", wire.PrivateOver{Thread: raw}}} {
			code, got := n.tells("other", "key2", q.what, q.body)
			all += fmt.Sprintln(q.what, code, strings.ReplaceAll(got, raw, "ID"))
		}
		return all
	}
	same := func(when string) {
		t.Helper()
		if got, never := other(id.String()), other(store.NewID()); got != never {
			t.Errorf("%s: another computer hears\n%s\nand of an ID that was never given\n%s", when, got, never)
		}
	}
	key := func(dir string) string { return filepath.Join(dir, privateKeys, id.String()) }
	must := func(errs ...error) {
		t.Helper()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
	}
	same("while it is there")

	// The disk gives an error, since the start: its own computer has to wait, and nothing goes.
	n.reads(func(dir string) {
		must(os.Rename(key(dir), key(dir)+"-aside"), os.MkdirAll(filepath.Join(key(dir), "x"), 0o700))
	})
	same("the disk holds on to it")
	if code, _ := n.tells("pc", "key", "steps", saidThere(id.String(), 1)); code != http.StatusServiceUnavailable {
		t.Errorf("its own computer, while the disk holds on to it: %d", code)
	}
	n.reads(func(dir string) { must(os.RemoveAll(key(dir)), os.Rename(key(dir)+"-aside", key(dir))) })
	if code, _ := n.tells("pc", "key", "steps", saidThere(id.String(), 1)); code != http.StatusNoContent {
		t.Errorf("after that: %d", code)
	}

	n.tells("pc", "key", "over", wire.PrivateOver{Thread: id.String()})
	same("after its end")
	if _, got := n.tells("pc", "key", "here", wire.PrivateHere{Threads: []string{id.String()}}); !strings.Contains(got, id.String()) {
		t.Errorf("its own computer does not hear of the end any more: %s", got)
	}
	n.tells("pc", "key", "over", wire.PrivateOver{Thread: id.String(), Last: true})
	if len(n.srv.privates.book.Of()) != 0 {
		t.Error("its own computer cannot take it out of the book")
	}

	// One that is damaged says of no computer that it is there, and its ID is enough to delete it.
	id = n.private(pc)
	n.reads(func(dir string) {
		must(os.WriteFile(filepath.Join(dir, "threads", id.String()), []byte("zebra"), 0o600))
	})
	if code, _ := n.tells("other", "key2", "steps", saidThere(id.String(), 1)); code != http.StatusNotFound {
		t.Errorf("a step for one that is damaged: %d", code)
	}
	if _, got := n.tells("pc", "key", "over", wire.PrivateOver{Thread: id.String()}); got != `{"done":true}` {
		t.Errorf("one that is damaged is not deleted: %s", got)
	}
	same("after it was damaged and deleted")
}

// A key that is away can come back, so nothing is deleted for it, and what its own computer asked is
// done after that. Nobody waits for it.
func TestAPrivateThreadWhoseKeyIsAway(t *testing.T) {
	n, pc, id, _ := privateNet(t)
	other := n.join("other", "key2")
	n.connect("other", "key2", withPrivates)
	n.tells("pc", "key", "steps", saidThere(id.String(), 1))
	aside := t.TempDir()
	moves := func(id store.PrivateID, back bool) { // and then the server starts
		t.Helper()
		n.reads(func(dir string) {
			for _, name := range []string{id.String(), id.String() + ".now"} {
				from, to := filepath.Join(dir, privateKeys, name), filepath.Join(aside, name)
				if back {
					from, to = to, from
				}
				if err := os.Rename(from, to); err != nil {
					t.Fatal(err)
				}
			}
		})
		n.srv.endRemoved()
		n.until("it looked", func() bool {
			n.srv.privates.mu.Lock()
			defer n.srv.privates.mu.Unlock()
			return !n.srv.privates.clearing // also if the key stays away for good
		})
	}
	over := func(peer, key string, id store.PrivateID, want string) {
		t.Helper()
		if _, got := n.tells(peer, key, "over", wire.PrivateOver{Thread: id.String()}); got != want {
			t.Errorf("%s ends it, and hears %s", peer, got)
		}
	}
	never, _ := store.ReadPrivateID(store.NewID())
	const later = `{"done":false,"later":true}`

	moves(id, false)
	if code, _ := n.tells("pc", "key", "steps", saidThere(id.String(), 2)); code != http.StatusNotFound {
		t.Errorf("a step: %d", code)
	}
	over("other", "key2", id, later)
	over("other", "key2", never, later)
	if len(n.srv.privates.book.Of()) != 1 {
		t.Error("the book has a thread that was never there")
	}
	if _, got := n.tells("other", "key2", "here", wire.PrivateHere{Threads: []string{id.String()}}); got != `{"threads":[]}` {
		t.Errorf("which are over: %s", got)
	}
	x := n.private(pc) // the others go on
	if code, _ := n.tells("pc", "key", "steps", saidThere(x.String(), 1)); code != http.StatusNoContent {
		t.Errorf("a step for another thread: %d", code)
	}
	over("pc", "key", x, `{"done":true}`)
	n.tells("pc", "key", "over", wire.PrivateOver{Thread: x.String(), Last: true})

	moves(id, true)
	if len(n.srv.privates.book.Of()) != 0 {
		t.Error("another computer ended it, or that it asked is still written down")
	}
	if code, _ := n.tells("pc", "key", "steps", saidThere(id.String(), 2)); code != http.StatusNoContent || len(n.privateSteps(id)) != 2 {
		t.Errorf("a step once the key is back: %d", code)
	}
	over("other", "key2", never, "there is no such thread")

	// Its own computer ends it, also after another one asked that.
	moves(id, false)
	over("other", "key2", id, later)
	over("pc", "key", id, later)
	over("pc", "key", id, later)
	over("other", "key2", id, later) // that takes nothing away
	if n.srv.Empty() {
		t.Error("it is deleted, and nobody knows whose it is")
	}
	moves(id, true)
	n.until("it goes once the key is back", func() bool { return n.srv.privates.book.Is(id) == privateGone })
	over("pc", "key", id, `{"done":true}`)

	// It can turn out to be damaged: then that its computer asked is enough.
	id = n.private(pc)
	moves(id, false)
	over("pc", "key", id, later)
	if err := os.WriteFile(filepath.Join(n.srv.privates.dir, "threads", id.String()), []byte("zebra"), 0o600); err != nil {
		t.Fatal(err)
	}
	moves(id, true)
	n.until("the damaged one goes", func() bool { return n.srv.privates.book.Is(id) == privateGone })

	// A person removes the computer, and lets it in again before the key is back.
	id = n.private(pc)
	others := n.private(other)
	moves(id, false)
	moves(others, false)
	if err := n.srv.Remove(pc); err != nil {
		t.Fatal(err)
	}
	n.until("it is written down", func() bool { return len(n.srv.privates.book.Of(privateAsked)) == 2 })
	if again := n.join("pc", "key"); again != pc {
		t.Fatal("it got another ID")
	}
	n.connect("pc", "key", withPrivates)
	moves(id, true)
	moves(others, true)
	n.until("it goes with its computer", func() bool { return n.srv.privates.book.Is(id) == privateGone })
	if n.srv.privates.book.Is(others) != "" {
		t.Error("the one of another computer went too")
	}
	over("other", "key2", others, `{"done":true}`)

	// A person does not have to wait for the key.
	id = n.private(pc)
	moves(id, false)
	over("other", "key2", id, later)
	if err := n.srv.EndPrivate(id); err != nil {
		t.Fatal(err)
	}
	n.until("a person deleted it", func() bool { return n.srv.privates.book.Is(id) == privateGone })
	if over("pc", "key", id, `{"done":true}`); !n.srv.Empty() {
		t.Error("something stays")
	}
}

// As long as the book cannot be read, nothing is deleted and nobody is told anything.
func TestADamagedBookOfPrivateThreads(t *testing.T) {
	n, _, id, _ := privateNet(t)
	path := filepath.Join(n.srv.opt.Dir, privateBookFile)
	if err := os.WriteFile(path, []byte("{damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	n.srv.privates.book = store.OpenPrivateBook(path)
	for what, q := range map[string]any{"steps": saidThere(id.String(), 1), "over": wire.PrivateOver{Thread: id.String()}, "here": wire.PrivateHere{Threads: []string{id.String()}}} {
		if code, got := n.tells("pc", "key", what, q); code != http.StatusServiceUnavailable {
			t.Errorf("%s: %d %s", what, code, got)
		}
	}
	if len(n.privateSteps(id)) != 0 || n.srv.EndPrivate(id) == nil {
		t.Error("something happened to it")
	}
	os.Remove(path) // a person put it aside
	if code, got := n.tells("pc", "key", "over", wire.PrivateOver{Thread: id.String()}); code != 200 || got != `{"done":true}` {
		t.Errorf("after that: %d %s", code, got)
	}
}

// The conversations of a computer go also if they could not be read when it was removed, and after a
// new start. A list of devices that is lost ends nothing.
func TestTheThreadsOfARemovedComputerGoLater(t *testing.T) {
	was := clearAgain
	clearAgain = 5 * time.Millisecond
	defer func() { clearAgain = was }()
	n, pc, id, _ := privateNet(t)
	aside := filepath.Join(t.TempDir(), "keys")
	n.reads(func(dir string) {
		if err := errors.Join(os.Rename(filepath.Join(dir, privateKeys), aside), os.WriteFile(filepath.Join(dir, privateKeys), nil, 0o600)); err != nil {
			t.Fatal(err)
		}
	})
	if err := n.srv.Remove(pc); err != nil {
		t.Fatal(err)
	}
	time.Sleep(4 * clearAgain)
	if n.srv.privates.book.Is(id) != "" {
		t.Error("it is over, and nobody could look whose it is")
	}
	n.reads(func(dir string) {
		if err := errors.Join(os.Remove(filepath.Join(dir, privateKeys)), os.Rename(aside, filepath.Join(dir, privateKeys))); err != nil {
			t.Fatal(err)
		}
	})
	n.until("it goes once it can be read", func() bool { return n.srv.privates.book.Is(id) == privateGone })

	// Also if nothing is linked after that.
	n = newNet(t)
	pc = n.join("pc", "key")
	n.connect("pc", "key", withPrivates)
	id = n.private(pc)
	for _, d := range n.srv.Devices() {
		if d.ID != pc {
			n.srv.Remove(d.ID)
		}
	}
	if err := n.srv.Remove(pc); err != nil || n.srv.devices.any() {
		t.Fatalf("something is linked: %v", err)
	}
	n.until("it goes with the last device", func() bool { return n.srv.privates.book.Is(id) == privateGone })

	// Let in again it has the same ID, and what it begins then stays.
	n.join("pc", "key")
	n.connect("pc", "key", withPrivates)
	id = n.private(pc)
	if err := n.srv.Remove(n.join("other", "key2")); err != nil {
		t.Fatal(err)
	}
	n.until("it looked", func() bool {
		n.srv.privates.mu.Lock()
		defer n.srv.privates.mu.Unlock()
		return !n.srv.privates.clearing
	})
	if n.srv.privates.book.Is(id) != "" {
		t.Error("a new thread of a computer that was let in again ended")
	}

	dir := t.TempDir()
	start := func(devices string) *Server {
		if devices != "" {
			if err := os.WriteFile(filepath.Join(dir, "devices.json"), []byte(devices), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		s, err := New(Options{Dir: dir})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := start("")
	st, err := s.privates.open(true)
	if err != nil {
		t.Fatal(err)
	}
	x, _, err := st.Create(store.PrivateAbout{Computer: "removed"})
	y, _, err2 := st.Create(store.PrivateAbout{Computer: "linked"})
	if err := errors.Join(err, err2); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = start("") // nothing is linked
	n = &net{t: t, srv: s}
	n.until("it looked", func() bool { s.privates.mu.Lock(); defer s.privates.mu.Unlock(); return !s.privates.clearing })
	if len(s.privates.book.Of()) != 0 {
		t.Error("without a list of devices a thread ends")
	}
	s.Close()
	s = start(`[{"id":"linked","computer":true}]`)
	defer s.Close()
	n = &net{t: t, srv: s}
	n.until("it goes at the next start", func() bool { return s.privates.book.Is(x.ID) == privateGone })
	if s.privates.book.Is(y.ID) != "" {
		t.Error("that of a computer that is linked went too")
	}
}

func TestAPrivateThreadGoesAtTheServer(t *testing.T) {
	n, pc, id, line := privateNet(t)
	n.tells("pc", "key", "steps", saidThere(id.String(), 1))
	if n.srv.Empty() {
		t.Error("it says that nothing would be lost")
	}
	done := `{"done":true}`
	for i := range 2 {
		if code, got := n.tells("pc", "key", "over", wire.PrivateOver{Thread: id.String()}); code != 200 || got != done {
			t.Errorf("time %d: %d %s", i+1, code, got)
		}
	}
	if code, _ := n.tells("pc", "key", "steps", saidThere(id.String(), 2)); code != http.StatusGone {
		t.Errorf("a step after its end: %d", code)
	}
	if code, got := n.tells("pc", "key", "here", wire.PrivateHere{Threads: []string{id.String()}}); code != 200 || !strings.Contains(got, id.String()) {
		t.Errorf("is it over: %d %s", code, got)
	}
	if !n.srv.Empty() || store.PrivateThere(n.srv.privates.dir, filepath.Join(n.srv.privates.dir, privateKeys)) {
		t.Error("something of it stays")
	}
	n.tells("pc", "key", "over", wire.PrivateOver{Thread: id.String(), Last: true})
	if len(n.srv.privates.book.Of()) != 0 {
		t.Error("its ID stays in the book")
	}

	// A person deletes one: the app hears that it has to look, without which one.
	id = n.private(pc)
	if err := n.srv.EndPrivate(id); err != nil {
		t.Fatal(err)
	}
	for {
		if c := command(t, line); c.Type == wire.LookPrivate {
			if b, _ := json.Marshal(c); strings.Contains(string(b), id.String()) {
				t.Errorf("the command is %s", b)
			}
			break
		}
	}
	n.until("it is deleted", func() bool { return n.srv.privates.book.Is(id) == privateGone })
	if err := n.srv.EndPrivate(store.PrivateID{}); !errors.Is(err, store.ErrUnknown) {
		t.Errorf("one that is not there: %v", err)
	}
}

// What a server that crashed did not delete goes at its next start, and what the disk held on to
// goes later. Until then nobody hears that it is gone.
func TestDeletingAPrivateThreadGoesOn(t *testing.T) {
	was := clearAgain
	clearAgain = 1
	defer func() { clearAgain = was }()
	dir := t.TempDir()
	open := func() *Server {
		s, err := New(Options{Dir: dir})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	st, err := s.privates.open(true)
	if err != nil {
		t.Fatal(err)
	}
	x, _, err := st.Create(store.PrivateAbout{Title: "zebra", Computer: "pc"})
	if err != nil {
		t.Fatal(err)
	}
	s.privates.book.Put(x.ID, privateGoes) // and there it crashed
	s.Close()
	s = open()
	n := &net{t: t, srv: s}
	n.until("it is deleted", func() bool { return s.privates.book.Is(x.ID) == privateGone })
	if !s.Empty() {
		t.Error("something stays")
	}
	s.Close()

	// The folder cannot be opened: the rest of the server works, and it counts as something.
	keys := filepath.Join(dir, privateDir, privateKeys)
	if err := errors.Join(os.RemoveAll(filepath.Join(dir, privateDir)), os.MkdirAll(filepath.Dir(keys), 0o700), os.WriteFile(keys, nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	s = open()
	defer s.Close()
	if s.Empty() {
		t.Error("it says that nothing would be lost, and nobody knows")
	}
	if s.privates.book.Put(x.ID, privateGoes); s.privates.clear(x.ID) {
		t.Error("it says that a thread is deleted that nobody can look for")
	}
}

// A thread that ends while the server is at work on others, or waits to try one again that the disk
// holds on to, goes at once and not a minute later.
func TestAThreadThatEndsDoesNotWaitForAnother(t *testing.T) {
	dir := t.TempDir()
	s, err := New(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	st, err := s.privates.open(true)
	if err != nil {
		t.Fatal(err)
	}
	ends := func(held bool) store.PrivateID {
		t.Helper()
		x, _, err := st.Create(store.PrivateAbout{Computer: "pc"})
		if err != nil {
			t.Fatal(err)
		}
		if key := filepath.Join(dir, privateDir, privateKeys, x.ID.String()); held {
			if err := errors.Join(os.Remove(key), os.MkdirAll(filepath.Join(key, "held"), 0o700)); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.EndPrivate(x.ID); err != nil {
			t.Fatal(err)
		}
		return x.ID
	}
	held, n := ends(true), &net{t: t, srv: s}
	for range 5 { // after the first of these it is at the end of its list, or waits
		id := ends(false)
		n.until("it goes", func() bool { return s.privates.book.Is(id) == privateGone })
	}
	if s.privates.book.Is(held) != privateGoes {
		t.Error("the one that the disk holds on to counts as gone")
	}
}

func TestWhatGoesWithAPrivateThread(t *testing.T) {
	n, pc, id, _ := privateNet(t)
	is := func(what, word string) {
		t.Helper()
		n.until(what, func() bool { return n.srv.privates.book.Is(id) == word })
	}
	accounts := func(ids ...string) {
		list := []wire.Account{}
		for _, x := range ids {
			id, model, _ := strings.Cut(x, " ")
			list = append(list, wire.Account{ID: id, Name: id, Kind: "own", Private: []wire.Privately{{Model: model}}})
		}
		n.do("pc", "key", "POST", "/api/app/accounts", list)
	}
	accounts("a zebramodel")
	accounts()
	if n.srv.privates.book.Is(id) != "" {
		t.Error("it is over because another account went, or an app did not say which there are")
	}
	accounts("b")
	is("its account went", privateGone)

	accounts("a zebramodel", "b")
	id = n.private(pc)
	accounts("a another", "b")
	is("its model was switched off", privateGone)
	if _, err := n.srv.NewPrivate(store.PrivateAbout{Computer: pc, Account: "a", Model: "zebramodel"}); !errors.Is(err, errPrivateNo) {
		t.Errorf("a new one with a model that is off: %v", err)
	}

	accounts("a zebramodel", "b")
	id = n.private(pc)
	hello := withPrivates
	hello.Accounts = hello.Accounts[1:]
	n.connect("pc", "key", hello)
	is("its account went while the app was off", privateGone)

	accounts("a zebramodel", "b")
	id = n.private(pc)
	other := n.join("other", "key2")
	if err := n.srv.Remove(other); err != nil || n.srv.privates.book.Is(id) != "" {
		t.Errorf("another computer goes: %v", err)
	}
	if err := n.srv.Remove(pc); err != nil {
		t.Fatal(err)
	}
	is("its computer was removed", privateGone)
	if !n.srv.Empty() {
		t.Error("something stays")
	}
}

func TestAnOlderAppGetsNothingPrivate(t *testing.T) {
	wire.OpenPrivates(t)
	n := newNet(t)
	pc := n.join("pc", "key")
	n.connect("pc", "key", wire.Hello{Run: "r1", Pauses: true})
	n.until("the computer is on", func() bool { return n.srv.linkOf(pc) != nil })
	if _, err := n.srv.NewPrivate(store.PrivateAbout{Computer: pc}); !errors.Is(err, errPrivateApp) {
		t.Errorf("a thread for it: %v", err)
	}
	if _, err := n.srv.NewPrivate(store.PrivateAbout{Computer: "nobody"}); !errors.Is(err, errPrivateApp) {
		t.Errorf("a thread for nobody: %v", err)
	}
	if _, err := os.Stat(n.srv.privates.dir); !errors.Is(err, fs.ErrNotExist) {
		t.Error("there is a folder for private threads")
	}
	resp := n.request(t.Context(), "pc", "key", "GET", "/api/me", nil)
	defer resp.Body.Close()
	if b, _ := io.ReadAll(resp.Body); !strings.Contains(string(b), `"private":true`) {
		t.Errorf("it does not say that it knows them: %s", b)
	}
}

func TestWhoUsesAModelServer(t *testing.T) {
	n, pc, _, _ := privateNet(t)
	uses := func(peer, key, account string, want bool) {
		t.Helper()
		if _, got := n.tells(peer, key, "uses", wire.PrivateUses{Accounts: strings.Fields(account)}); got != fmt.Sprintf(`{"used":%v}`, want) {
			t.Errorf("%s, account %s: %s", peer, account, got)
		}
	}
	uses("pc", "key", "a", false) // the private thread does not count
	x, _, err := n.srv.store.Create(wire.Session{Title: "x", Computer: pc, Folder: "f", Account: "a"}, "do", "phone")
	if err != nil {
		t.Fatal(err)
	}
	uses("pc", "key", "a", true) // its message waits
	uses("pc", "key", "b", false)
	uses("pc", "key", "b a", true) // another account with the same server
	other := n.join("other", "key2")
	uses("other", "key2", "a", false) // its model is surely at its own computer
	n.finish(x, "done")
	n.until("it rests", func() bool { return !busy(n.session(x)) && len(n.srv.store.Pending(x)) == 0 })
	uses("pc", "key", "a", false)

	// A message that waits to join a turn counts, and so does the turn that it joined, until its one end.
	for _, text := range []string{"one", "two"} {
		if code := n.do("phone", "", "POST", "/api/sessions/"+x+"/messages", map[string]string{"text": text}); code != 204 {
			t.Fatal(code)
		}
	}
	waits := n.srv.store.Pending(x)
	if len(waits) != 2 {
		t.Fatalf("%d messages wait", len(waits))
	}
	first, second := wire.User+":"+waits[0].ID, wire.User+":"+waits[1].ID
	for _, step := range []wire.Event{{Kind: wire.Got, ID: first, OK: true}, {Kind: wire.Given, ID: second, OK: true}, {Kind: wire.Read, ID: second}, {Kind: wire.Text, Text: "both"}} {
		n.happen(x, step)
		uses("pc", "key", "a", true)
	}
	if len(n.srv.store.Pending(x)) != 0 {
		t.Error("the message that was read still waits")
	}
	n.happen(x, wire.Event{Kind: wire.Done})
	uses("pc", "key", "a", false)

	// A session on another computer can have its model on this one, also while that computer is off.
	elsewhere, _, err := n.srv.store.Create(wire.Session{Title: "x", Computer: other, Folder: "f", Account: "a"}, "do", "phone")
	if err != nil {
		t.Fatal(err)
	}
	uses("pc", "key", "a", true) // that one did not say yet where its models are
	hello := withPrivates
	hello.Accounts = []wire.Account{{ID: "a", Kind: "own"}, {ID: "c", Kind: "claude"}}
	n.connect("other", "key2", hello)
	n.until("it is on", func() bool { return n.srv.linkOf(other) != nil })
	uses("pc", "key", "a", true)
	if n.srv.devices.reaches(other, "c") || n.srv.devices.reaches(pc, "a") {
		t.Error("an account counts that cannot have its model there")
	}
	n.do("other", "key2", "POST", "/api/app/accounts", withPrivates.Accounts)
	uses("pc", "key", "a", false) // it is at that other computer itself
	n.do("other", "key2", "POST", "/api/app/accounts", hello.Accounts)
	list := []wire.Posted{{Session: elsewhere, Event: wire.Event{Kind: wire.Done, Src: "other", N: 100}}}
	for _, p := range n.srv.store.Pending(elsewhere) {
		list = append(list, wire.Posted{Session: elsewhere, Event: wire.Event{Kind: wire.Got, ID: p.Kind + ":" + p.ID, Src: "other", N: int64(len(list))}})
	}
	slices.Reverse(list)
	n.do("other", "key2", "POST", "/api/app/events", list)
	n.until("it rests", func() bool { return !busy(n.session(elsewhere)) && len(n.srv.store.Pending(elsewhere)) == 0 })
	uses("pc", "key", "a", false)
}

// What the server keeps of an update, and what it writes anywhere else, says at most that one
// private thread is at work.
func TestAnUpdateSaysNothingOfAPrivateThread(t *testing.T) {
	n, pc, id, _ := privateNet(t)
	n.tells("pc", "key", "steps", saidThere(id.String(), 1))
	n.sets(update{ID: "u", Computer: pc, Run: "r1", Phase: wire.UpdateGathering})
	q := wire.Paused{ID: "u", Run: "r1", Phase: wire.UpdateGathering, Ended: map[string][]string{id.String(): {"zebraended"}}, Steps: []wire.Step{
		{ID: "zebrastep", Session: id.String(), Kind: wire.StepRuns, Text: "zebracommand"},
		{ID: wire.PrivateStepID, Session: "zebra", Kind: wire.StepRuns, Text: "zebracommand", Why: "zebrawhy"},
		{ID: "own", Session: "s", Kind: wire.StepRuns, Text: "npm test"}}}
	if code, text := n.asks("/api/app/pause", q); code != 200 {
		t.Fatalf("%d %s", code, text)
	}
	b, _ := json.Marshal(n.srv.updates.get())
	if s := string(b); strings.Contains(s, "zebra") || strings.Contains(s, id.String()) || strings.Count(s, wire.PrivateStepText) != 2 || !strings.Contains(s, "npm test") {
		t.Errorf("the update is %s", s)
	}
	filepath.WalkDir(n.srv.opt.Dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() != "lock" {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Error(err)
			}
			if strings.Contains(string(b), "zebra") {
				t.Errorf("%s has something of it", d.Name())
			}
			if strings.Contains(string(b), id.String()) {
				t.Errorf("%s has its ID", d.Name())
			}
		}
		return nil
	})
}
