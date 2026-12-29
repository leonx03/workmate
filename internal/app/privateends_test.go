package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// busy gives it a message on which its agent thinks without end, so it is at work.
func (p *privateTest) busy() *PrivateThread {
	p.t.Helper()
	x := p.starts()
	from := p.count(wire.Done)
	ok(p.t, x.Say(p.t.Context(), "a-secret-question"))
	p.until("it answers", func() bool { return p.count(wire.Done) > from })
	p.until("it rests", func() bool { return p.word(x.ID) == privateRests })
	ok(p.t, x.Say(p.t.Context(), "think"))
	if p.word(x.ID) != privateWorks {
		p.t.Fatalf("at work it is called %q", p.word(x.ID))
	}
	return x
}

func readyForPrivate(t *testing.T) *privateTest {
	p := newPrivateTest(t)
	mustTick(t, p.App, local, false)
	ok(t, p.haveImage(t.Context()))
	return p
}

// What it says goes to its own store, once and in order, and waits in memory alone when the line is
// gone. No file of the app or the server ever has a word of it.
func TestWhatAPrivateThreadSaysGoesToItsStore(t *testing.T) {
	p := readyForPrivate(t)
	x := p.starts()
	p.away.Store(true)
	ok(t, x.Say(t.Context(), "a-secret-question"))
	p.until("it answers", func() bool { return p.count(wire.Done) == 1 })
	if p.lookPrivates(p.ends.now()); p.word(x.ID) != privateWorks {
		t.Error("it rests, and the server does not have its answer")
	}
	for _, dir := range []string{p.opt.Dir, p.data} {
		for at, text := range allUnder(t, dir) {
			if strings.Contains(text, "a-secret") || filepath.Base(at) != privateBookFile && dir == p.opt.Dir && strings.Contains(text, x.id) {
				t.Errorf("%s has something of it", filepath.Base(at))
			}
		}
	}
	p.away.Store(false)
	p.until("the server has it", func() bool { return p.word(x.ID) == privateRests })
	want := []string{}
	p.mu.Lock()
	for _, ev := range p.said {
		if ev.Kind != wire.Delta {
			want = append(want, ev.Text)
		}
	}
	got := slices.Clone(p.told)
	p.mu.Unlock()
	if len(got) == 0 || !slices.Equal(got, want) {
		t.Errorf("the server took %d steps, and there were %d", len(got), len(want))
	}
	if a, b := p.outbox.told(), p.outbox.size; !a || b != 0 {
		t.Error("something is in the ordinary list of steps")
	}
	ok(t, p.DropPrivate(t.Context(), x.ID))
	p.nowhere("after deleting", x.ID)
}

// Each end does the whole table of clearing up.
func TestEveryEndOfAPrivateThread(t *testing.T) {
	p := readyForPrivate(t)
	all := []store.PrivateID{}
	for _, end := range []struct {
		name string
		why  error
		do   func(x *PrivateThread)
	}{
		{"it is deleted here", errPrivateHalt, func(x *PrivateThread) { ok(t, p.DropPrivate(t.Context(), x.ID)) }},
		{"it is deleted at the server", errPrivateEnded, func(x *PrivateThread) {
			ok(t, p.srv.EndPrivate(x.ID))
			p.do(t.Context(), wire.Command{Type: wire.LookPrivate})
			p.clearPrivates(t.Context())
		}},
		{"its next step hears that it is gone", errPrivateEnded, func(x *PrivateThread) {
			ok(t, p.srv.EndPrivate(x.ID))
			x.heard("", wire.Event{Kind: wire.Text, Text: "a-secret-answer"})
		}},
		{"a person stops it for an update", errPrivateHalt, func(*PrivateThread) { p.endWork(wire.PrivateStepID, "you") }},
		{"no sign for an hour", errPrivateSilent, func(x *PrivateThread) {
			p.until("all is told", func() bool { w, _ := p.ends.unsent.waits(x.id); return !w })
			p.goesBy(1) // from its last sign
			p.now.Add(int64(9 * time.Hour))
			p.lookPrivates(p.ends.now()) // the computer slept
			if p.goesBy(55); p.word(x.ID) != privateWorks {
				t.Error("it ended before the hour was over, or because the computer slept")
			}
			p.goesBy(6)
		}},
		{"no line for an hour", errPrivateLine, func(x *PrivateThread) {
			p.away.Store(true)
			for range 62 { // it goes on, and nobody hears that
				x.heard("", wire.Event{Kind: wire.Text, Text: "a-secret-answer"})
				p.goesBy(1)
			}
		}},
		{"too much waits", errPrivateLine, func(x *PrivateThread) {
			p.away.Store(true)
			for range 9 {
				x.heard("", wire.Event{Kind: wire.Text, Text: "a-secret-answer" + strings.Repeat("x", 2<<20)})
			}
		}},
	} {
		p.set(func() { p.ended = nil })
		x := p.busy()
		all = append(all, x.ID)
		end.do(x)
		p.until(end.name+": it is over", func() bool { return x.closed() && !p.threads.has(x.id) })
		p.until(end.name+": it says why", func() (heard bool) {
			p.set(func() { heard = len(p.ended) == 1 && p.ended[0] == end.why })
			return heard
		})
		p.away.Store(false)
		p.clears(end.name)
		p.nowhere(end.name, all...)
		if err := x.Say(t.Context(), "hello"); !errors.Is(err, errPrivateOver) {
			t.Errorf("%s, and it goes on: %v", end.name, err)
		}
		if _, sent := p.ends.unsent.waits(x.id); sent != 0 || p.ends.unsent.bytes != 0 {
			t.Errorf("%s: %d bytes wait in memory", end.name, p.ends.unsent.bytes)
		}
	}

	// The app stops, or crashes, while one is at work. The next start clears up before another begins.
	for _, crash := range []bool{false, true} {
		x, rests := p.busy(), p.starts()
		p.until("it rests", func() bool { p.lookPrivates(p.ends.now()); return p.word(rests.ID) == privateRests })
		p.again(crash)
		if p.word(x.ID) != privateOver || p.word(rests.ID) != privateRests {
			t.Fatalf("crash %v: after a start they are %q and %q", crash, p.word(x.ID), p.word(rests.ID))
		}
		started := make(chan error, 1)
		s := p.with(p.fresh())
		go func() {
			y, err := p.StartPrivate(t.Context(), s)
			if err == nil {
				err = p.DropPrivate(t.Context(), y.ID)
			}
			started <- err
		}()
		select {
		case err := <-started:
			t.Errorf("a new one began before what was left was cleared up: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
		p.clears("after a start")
		if name, _ := p.PrivatePlaces(x.ID); strings.Contains(p.left(), name) || !strings.Contains(p.left(), rests.id) {
			t.Errorf("crash %v: there is %q", crash, p.left())
		}
		ok(t, <-started)
		again := p.with(rests.ID)
		again.Again = true
		y, err := p.StartPrivate(t.Context(), again) // what rested goes on
		ok(t, err)
		ok(t, p.DropPrivate(t.Context(), y.ID))
		p.nowhere("after a start", x.ID, rests.ID, s.ID)
	}
}

// Whatever step of the clearing up fails, and whether the app then crashes: it is not told as done,
// and the next try does the rest.
func TestClearingUpThatBreaksOff(t *testing.T) {
	p := readyForPrivate(t)
	for _, at := range []string{"the server is away", "Docker is off", "rm --force NAME", "volume rm --force NAME-work", "volume rm --force NAME-login", "the last word"} {
		for _, crash := range []bool{true, false} {
			if !crash && at != "the server is away" && at != "Docker is off" {
				continue // those are the ones that a person sees without a new start
			}
			x := p.starts()
			x.heard("", wire.Event{Kind: wire.Text, Text: "a-secret-question"})
			name, _ := p.PrivatePlaces(x.ID)
			breaks := filepath.Join(p.here, "breaks")
			switch at {
			case "the server is away":
				p.away.Store(true)
			case "the last word":
				p.set(func() { p.refuse = `"last":true` })
			case "Docker is off":
				writeAt(t, breaks, "ps \nvolume \nrm ")
			default:
				writeAt(t, breaks, strings.ReplaceAll(at, "NAME", name))
			}
			x.Close()
			writeAt(t, filepath.Join(p.here, "boxes", name), "") // it did not end by itself
			err := p.DropPrivate(t.Context(), x.ID)
			if done := at == "the last word"; done != (err == nil) || done != (p.PrivatesToClear() == 0) {
				t.Errorf("%s: it says %v, and to clear up are %d", at, err, p.PrivatesToClear())
			}
			if err != nil && strings.Contains(err.Error(), "a-secret-question") {
				t.Errorf("%s: it says %v", at, err)
			}
			if at != "the server is away" && !p.srv.Empty() {
				t.Errorf("%s: the conversation waits for that", at)
			}
			if b, _ := os.ReadFile(filepath.Join(p.opt.Dir, privateBookFile)); string(b) != `{"`+p.word(x.ID)+`":["`+x.id+`"]}` {
				t.Errorf("%s: the book has %s", at, b)
			}
			if crash {
				p.again(true)
			}
			os.Remove(breaks)
			p.away.Store(false)
			p.set(func() { p.refuse = "" })
			p.clears(at)
			p.nowhere(at, x.ID)
		}
	}
}

// A message that comes just as a thread ends does not bring it back in the book.
func TestAPrivateThreadThatEndsDuringAMessage(t *testing.T) {
	p := readyForPrivate(t)
	x := p.starts()
	leave, err := p.enters(x.ID) // the message is on its way
	ok(t, err)
	p.privateOver(x.ID)
	if err := p.privateBegins(x.ID); !errors.Is(err, errPrivateOver) || p.word(x.ID) != privateOver {
		t.Errorf("it is called %q: %v", p.word(x.ID), err)
	}
	leave()
	p.clears("after that message")
	p.nowhere("after that message", x.ID)
}

// Another app can use the same Docker. What is not in the book of this one is never touched.
func TestAPrivateThreadOfAnotherApp(t *testing.T) {
	p := readyForPrivate(t)
	other, _ := p.PrivatePlaces(newID(t))
	ok(t, os.MkdirAll(filepath.Join(p.here, "volumes", other+"-work"), 0o700))
	writeAt(t, filepath.Join(p.here, "boxes", other), "")
	x := p.busy()
	if list, err := p.PrivatesLeft(t.Context()); err != nil || len(list) != 0 {
		t.Errorf("left are %v %v", list, err)
	}
	p.again(true)
	if list, err := p.PrivatesLeft(t.Context()); err != nil || !slices.Equal(list, []store.PrivateID{x.ID}) {
		t.Errorf("after a crash are left %v %v", list, err)
	}
	p.clears("after a crash")
	if p.left() != other+"-work "+other {
		t.Errorf("of the other app is left %q", p.left())
	}
}

// An update waits for one that is at work, says nothing else of it, and does not hold the others for
// it. During an update nothing private begins, also no clearing up.
func TestAnUpdateAndAPrivateThread(t *testing.T) {
	p := readyForPrivate(t)
	x := p.busy()
	steps := p.waitsFor()
	if len(steps) != 1 || steps[0].ID != wire.PrivateStepID || steps[0].Text != wire.PrivateStepText || steps[0].Session != "" || !forLong(steps[0]) {
		t.Errorf("an update waits for %+v", steps)
	}
	shown, _ := json.Marshal(p.updateHere())
	if !strings.Contains(string(shown), `"work":1`) || strings.Contains(string(shown), x.id) {
		t.Errorf("the window shows %s", shown)
	}
	for at, text := range allUnder(t, p.opt.Dir) {
		if strings.Contains(text, "a-secret") {
			t.Errorf("its state is in %s", filepath.Base(at))
		}
	}

	begins := func(on bool) {
		p.update.mu.Lock()
		defer p.update.mu.Unlock()
		if p.update.now = nil; on {
			p.update.now = &wire.Paused{ID: "u"}
		}
	}
	begins(true)
	if err := x.Say(t.Context(), "hello"); !errors.Is(err, errPrivateUpdate) {
		t.Errorf("a message during an update: %v", err)
	}
	if _, err := p.StartPrivate(t.Context(), p.with(p.fresh())); !errors.Is(err, errPrivateUpdate) {
		t.Errorf("a new one during an update: %v", err)
	}
	p.endWork(wire.PrivateStepID, "you")
	p.until("it is over", func() bool { return x.closed() && !p.privateAtWork() })
	if len(p.waitsFor()) != 0 || !p.clearPrivates(t.Context()) || p.left() == "" {
		t.Errorf("clearing up began during an update, or that waits for it: %+v", p.waitsFor())
	}
	if err := p.DropPrivate(t.Context(), x.ID); !errors.Is(err, errPrivateUpdate) || p.PrivatesToClear() != 1 {
		t.Errorf("deleting during an update: %v", err)
	}
	p.again(false) // the program that takes over
	p.clears("after the update")
	if p.left() != "" || p.word(x.ID) != "" {
		t.Errorf("after the update there is %q", p.left())
	}

	// One that begins while something is cleared up waits for that.
	leave, err := p.enters(newID(t))
	ok(t, err)
	if steps := p.waitsFor(); len(steps) != 1 || steps[0].ID != wire.PrivateStepID {
		t.Errorf("it waits for %+v", steps)
	}
	leave()
	if len(p.waitsFor()) != 0 {
		t.Error("it waits for nothing")
	}
}

func TestAnOlderServerGetsNothingPrivate(t *testing.T) {
	p := readyForPrivate(t)
	id := p.fresh()
	p.privateLine(true, p.pc, false)
	if _, err := p.StartPrivate(t.Context(), p.with(id)); !errors.Is(err, errPrivateServer) || p.left() != "" || p.word(id) != "" {
		t.Errorf("with an older server: %v, there is %q", err, p.left())
	}
	p.privateLine(false, "", false)
	if _, err := p.StartPrivate(t.Context(), p.with(id)); !errors.Is(err, errPrivateServer) {
		t.Errorf("without a server: %v", err)
	}
	p.clearPrivates(t.Context())
	if p.calling("") != 0 {
		t.Errorf("it was asked %q", p.asks)
	}

	// Another server than that of its start hears nothing of it.
	p.privateLine(true, p.pc, true)
	x, err := p.StartPrivate(t.Context(), p.with(id))
	ok(t, err)
	p.privateLine(true, "another", true)
	ok(t, x.Say(t.Context(), "a-secret-question"))
	p.until("it answers", func() bool { return p.count(wire.Done) == 1 })
	p.sendPrivate(t.Context())
	if p.calling("steps") != 0 {
		t.Error("another server hears what it says")
	}
}

// No window passes on a request about private threads, and no command for a session reaches one,
// also if that is not open.
func TestTheWordOfTheAppIsNotForTheWindow(t *testing.T) {
	p := readyForPrivate(t)
	x := p.starts()
	for _, path := range []string{"/api/app/private/steps", "/api/app/private/over", "/api/app/%70rivate/over", "/api/app/private/"} {
		if code, _ := press(p.App, http.MethodPost, path, wire.PrivateOver{Thread: x.id}); code != http.StatusForbidden {
			t.Errorf("%s from the window: %d", path, code)
		}
	}
	x.Close()
	for _, kind := range []string{wire.User, wire.Forget, "stop"} {
		p.do(t.Context(), wire.Command{Type: kind, Session: x.id, ID: "x", Folder: p.cfg.Folders[0].Path, Account: "o", Place: wire.Sandbox, Text: "hello"})
	}
	p.works.pending.Wait()
	if len(p.opt.Agent.AtWork())+len(p.preparing()) != 0 || !p.outbox.told() {
		t.Error("an ordinary command did something with it")
	}
}

// The server of a model goes off at the end only if Workmate started it and nobody else uses it.
func TestTheServerOfAPrivateModel(t *testing.T) {
	p := readyForPrivate(t)
	self, err := os.Executable()
	ok(t, err)
	runs := func() proc {
		c := exec.Command(self)
		c.Env = append(os.Environ(), "WORKMATE_TEST_SERVER=0")
		alone(c) // as Workmate starts it, or it cannot end it
		ok(t, c.Start())
		go c.Wait()
		t.Cleanup(func() { c.Process.Kill() })
		x := proc{PID: c.Process.Pid, Born: born(c.Process.Pid)}
		ok(t, p.runs.keep("o", x))
		return x
	}
	ends := func() {
		x := p.starts()
		ok(t, p.DropPrivate(t.Context(), x.ID))
	}

	first := runs()
	x, other := p.starts(), p.starts()
	ok(t, p.DropPrivate(t.Context(), x.ID))
	if p.clearPrivates(t.Context()); !first.alive() {
		t.Error("it stopped while another private thread uses it")
	}
	p.set(func() { p.uses = true })
	ok(t, p.DropPrivate(t.Context(), other.ID))
	if p.clears("an ordinary session uses it"); !first.alive() || p.runs.get("o").Private {
		t.Error("it stopped while an ordinary session uses it")
	}
	p.set(func() { p.uses = false })
	if p.clears("nothing ended"); !first.alive() {
		t.Error("it stopped without an end")
	}

	ends()
	p.set(func() { p.refuse = "uses" })
	if !p.clearPrivates(t.Context()) || !first.alive() {
		t.Error("it stopped, or that is forgotten, while nobody knows who uses it")
	}
	p.set(func() { p.refuse = "" })
	goes := make(chan struct{})
	p.works.inOrder("s", func() { <-goes }) // a message is made ready
	if !p.clearPrivates(t.Context()) || !first.alive() {
		t.Error("it stopped while a session is about to use it")
	}
	close(goes)
	p.works.pending.Wait()
	p.again(true) // it is known after a crash too
	p.clears("nobody uses it")
	p.until("it stopped", func() bool { return !first.alive() })
	if state, _ := p.runs.state("o"); state != wire.RunsOff || p.runs.get("o").PID != 0 {
		t.Errorf("it is called %s", state)
	}
	p.nowhere("at the end")
	if p.calling("uses") == 0 {
		t.Error("the server was not asked who uses it")
	}
}

func TestAPrivateThreadThatNobodyCanWriteDown(t *testing.T) {
	p := readyForPrivate(t)
	book := filepath.Join(p.opt.Dir, privateBookFile)
	ok(t, os.MkdirAll(filepath.Join(book, "x"), 0o700)) // the disk takes no file there
	id := p.fresh()
	if _, err := p.StartPrivate(t.Context(), p.with(id)); !errors.Is(err, errPrivateNote) || p.left() != "" || p.threads.has(id.String()) {
		t.Errorf("it begins, and a crash would leave what nobody knows: %v, %q", err, p.left())
	}
	ok(t, os.RemoveAll(book))
	x, err := p.StartPrivate(t.Context(), p.with(id))
	ok(t, err)
	ok(t, p.DropPrivate(t.Context(), x.ID))
}

// Where the work is cannot change, and the window does not call the app empty, as long as something of
// a private thread is there.
func TestAPrivateThreadCountsAsWork(t *testing.T) {
	a, _ := newApp(t)
	a.opt.Ask = true
	if a.hasData() {
		t.Error("a new app has work")
	}
	at := writeAt(t, filepath.Join(a.dataDir(), "private", "threads", store.NewID()), "x")
	if !a.hasData() {
		t.Error("a private thread is no work")
	}
	ok(t, os.RemoveAll(filepath.Dir(filepath.Dir(at))))
	ok(t, a.SetHome(HomeHere, ""))
	ok(t, a.openHome())
	t.Cleanup(a.closeHome)
	id := newID(t)
	for _, word := range []string{privateRests, privateOver, ""} {
		ok(t, a.ends.book.Put(id, word))
		if a.canChoose() != (word == "") {
			t.Errorf("with a thread that %q the choice can change: %v", word, a.canChoose())
		}
		if err := a.leaveHere(); word != "" && !errors.Is(err, errHasWork) {
			t.Errorf("with a thread that %q: %v", word, err)
		}
	}
}
