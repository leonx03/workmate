package app

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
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
			if done := at == "the last word"; done != (err == nil) || done != (p.toClear() == 0) {
				t.Errorf("%s: it says %v, and to clear up are %d", at, err, p.toClear())
			}
			if err != nil && strings.Contains(err.Error(), "a-secret-question") {
				t.Errorf("%s: it says %v", at, err)
			}
			if at != "the server is away" && !p.srv.Empty() {
				t.Errorf("%s: the conversation waits for that", at)
			}
			if b, _ := os.ReadFile(filepath.Join(p.opt.Dir, privateBookFile)); string(b) != `{"`+p.word(x.ID)+" "+besides("", p.Config().Server)+`":["`+x.id+`"]}` {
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
	if err := x.begins(); !errors.Is(err, errPrivateOver) || p.word(x.ID) != privateOver {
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
	if err := p.DropPrivate(t.Context(), x.ID); !errors.Is(err, errPrivateUpdate) || p.toClear() != 1 {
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

	// Another account with the same address has the same server. One with another port, or on another
	// computer, has not.
	x1, _ := p.accountOf("o")
	u, err := url.Parse(x1.URL)
	ok(t, err)
	p.lookUp = func(_ context.Context, host string) ([]netip.Addr, error) {
		if at, err := netip.ParseAddr(host); err == nil {
			return []netip.Addr{at}, nil
		} else if host == "localhost" {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
		return nil, errors.New("no such name")
	}
	ok(t, p.keep(func(c *Config) {
		for id, address := range map[string]string{"same": "http://localhost:" + u.Port(), "port": "http://127.0.0.1:1", "far": "http://192.0.2.7:" + u.Port(), "unknown": "http://nobody.example:" + u.Port()} {
			c.Accounts = append(slices.Clone(c.Accounts), agent.Account{ID: id, Name: id, Kind: wire.Own, URL: address})
		}
	}))
	same := agent.Account{ID: "same", Name: "same", Kind: wire.Own, URL: x1.URL}
	ends()
	ok(t, p.opt.Agent.Send(agent.Job{Session: "s", Folder: t.TempDir(), Account: same}, "think"))
	if p.clears("an agent of another account has it"); !first.alive() {
		t.Error("it stopped while an agent of another account with the same address is there")
	}
	var q wire.PrivateUses
	ok(t, json.Unmarshal([]byte(p.asked), &q))
	if slices.Sort(q.Accounts); !slices.Equal(q.Accounts, []string{"o", "same", "unknown"}) {
		t.Errorf("the server is asked about %q", q.Accounts)
	}
	for _, x := range p.accounts() {
		if x.Here != (x.ID == "o" || x.ID == "same" || x.ID == "port") {
			t.Errorf("of account %s it tells that its model is here: %v", x.ID, x.Here)
		}
	}
	p.opt.Agent.End("s", "the end")
	p.until("that agent is gone", func() bool { return !p.opt.Agent.Uses("same") })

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

	// A message holds on to that lock from the look whether the model is on, so that none comes between
	// the look who uses its server and the stop.
	p.runs.mu.Lock() // so the message stands still within its look
	came := make(chan struct{})
	go func() {
		defer close(came)
		p.do(t.Context(), wire.Command{Type: wire.User, Session: "late", ID: "late", Folder: p.cfg.Folders[0].Path, Account: "o", Place: wire.Direct, Text: "hello"})
	}()
	eventually(t, "a message holds the lock while it looks", func() bool {
		free := p.runs.using.TryLock()
		if free {
			p.runs.using.Unlock()
		}
		return !free
	})
	p.runs.mu.Unlock()
	<-came
	p.works.pending.Wait()
	p.opt.Agent.End("late", "the end")
	p.until("no agent has it", func() bool { return !p.opt.Agent.Uses("o") })

	p.again(true) // it is known after a crash too
	p.clears("nobody uses it")
	p.until("it stopped", func() bool { return !first.alive() })
	if state, _ := p.runs.state("o"); state != wire.RunsOff || p.runs.get("o").PID != 0 {
		t.Errorf("it is called %s", state)
	}
	p.nowhere("at the end")
}

// The server of a model goes off at an end also while another private thread rests that is not open,
// and starts again when that one goes on.
func TestARestingThreadDoesNotUseItsModel(t *testing.T) {
	p := readyForPrivate(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	ok(t, err)
	_, port, _ := net.SplitHostPort(l.Addr().String())
	l.Close()
	t.Setenv("WORKMATE_TEST_SERVER", port)
	t.Setenv(saysServer, filepath.Join(t.TempDir(), "says.txt"))
	dir := t.TempDir()
	ok(t, os.MkdirAll(filepath.Join(dir, "secrets"), 0o700))
	setLocal(t, p.App, func(x *agent.Account) { x.URL = "http://127.0.0.1:" + port })
	ok(t, p.SetStart("o", script(t, dir, port), ""))
	mustTick(t, p.App, local, false)
	t.Cleanup(func() { p.RunServer("o", false) })

	rests, ends := p.starts(), p.starts()
	rests.Close()
	ends.Close()
	again := p.with(rests.ID)
	again.Again = true
	goesOn := func() *PrivateThread {
		x, err := p.StartPrivate(t.Context(), again)
		ok(t, err)
		if !p.runs.ours("o") || answering(t.Context(), "http://127.0.0.1:"+port) != wire.RunsOn {
			t.Error("it goes on, and the server of its model is not there")
		}
		return x
	}
	goesOn().Close()
	if p.clears("it was closed"); !p.runs.ours("o") {
		t.Error("the server stopped without an end")
	}
	ok(t, p.DropPrivate(t.Context(), ends.ID))
	if p.clears("another one ended"); p.runs.ours("o") || p.word(rests.ID) != privateRests {
		t.Errorf("the server is on: %v, and the thread that rests is called %q", p.runs.ours("o"), p.word(rests.ID))
	}
	goesOn()
	ok(t, p.DropPrivate(t.Context(), rests.ID))
	if p.clears("the last one ended"); p.runs.ours("o") {
		t.Error("the server stays on")
	}
}

// One that the server made and that did not begin here goes too, whatever is away just then.
func TestDeletingAPrivateThreadThatDidNotBegin(t *testing.T) {
	p := readyForPrivate(t)
	engine := p.opt.Sandbox
	fails := func() store.PrivateID {
		t.Helper()
		p.put("off")
		p.opt.Sandbox, p.boxes.ready = &box.Engine{}, false
		id := p.fresh()
		if _, err := p.StartPrivate(t.Context(), p.with(id)); err == nil {
			t.Fatal("it began without Docker")
		}
		return id
	}
	id := fails()
	ok(t, p.DropPrivate(t.Context(), id)) // nothing was made, so Docker is not needed
	if !p.srv.Empty() || p.word(id) != "" {
		t.Errorf("Docker is off: the conversation is gone: %v, and it is called %q", p.srv.Empty(), p.word(id))
	}
	for _, crash := range []bool{false, true} {
		id := fails()
		p.away.Store(true)
		if err := p.DropPrivate(t.Context(), id); err == nil || p.toClear() != 1 {
			t.Errorf("the server is away: %v, and to clear up are %d", err, p.toClear())
		}
		if crash {
			p.again(true)
		}
		p.away.Store(false)
		p.clears("the server is there again")
		if !p.srv.Empty() || p.word(id) != "" {
			t.Errorf("crash %v: the conversation is gone: %v, and it is called %q", crash, p.srv.Empty(), p.word(id))
		}
	}
	p.take("off")
	p.opt.Sandbox = engine

	// The server does not know it, so what Docker has under this ID is of another app.
	id = newID(t)
	other, _ := p.PrivatePlaces(id)
	ok(t, os.MkdirAll(filepath.Join(p.here, "volumes", other+"-work"), 0o700))
	ok(t, p.DropPrivate(t.Context(), id))
	if p.word(id) != "" || p.left() != other+"-work" {
		t.Errorf("it is called %q, and there is %q", p.word(id), p.left())
	}
}

// While the key of a thread is away at the server, the thread waits, and the others go on. Its steps
// are told once the key is back.
func TestAPrivateThreadWaitsForItsKey(t *testing.T) {
	p := readyForPrivate(t)
	aside := t.TempDir()
	keys := func(id store.PrivateID, back bool) { // the server stops, and starts after this
		t.Helper()
		p.srv.Close()
		for _, name := range []string{id.String(), id.String() + ".now"} {
			from, to := filepath.Join(p.data, "private", "keys", name), filepath.Join(aside, name)
			if back {
				from, to = to, from
			}
			ok(t, os.Rename(from, to))
		}
		p.serve()
	}
	x, y := p.starts(), p.starts()
	keys(x.ID, false)
	asks := p.calling("steps")
	x.heard("", wire.Event{Kind: wire.Text, Text: "a-secret-answer"})
	p.until("it asks more than once", func() bool { return p.calling("steps") > asks+1 })
	y.heard("", wire.Event{Kind: wire.Text, Text: "a-secret-other"})
	told := func(text string) func() bool {
		return func() (is bool) { p.set(func() { is = slices.Contains(p.told, text) }); return is }
	}
	p.until("the other one is told", told("a-secret-other"))
	if waits, _ := p.ends.unsent.waits(x.id); !waits || x.closed() || p.ends.over(x.ID) {
		t.Errorf("its step waits: %v, and it is called %q", waits, p.word(x.ID))
	}
	keys(x.ID, true)
	p.until("its step is told", told("a-secret-answer"))

	// If the key stays away, the hour ends it here, and its conversation goes once the key is back.
	keys(x.ID, false)
	x.heard("", wire.Event{Kind: wire.Text, Text: "a-secret-later"})
	p.goesBy(62)
	p.until("the hour is over", func() (is bool) {
		p.set(func() { is = slices.Equal(p.ended, []error{errPrivateLine}) })
		return is
	})
	if !p.clearPrivates(t.Context()) || p.word(x.ID) != privateOver || strings.Contains(p.left(), x.id) {
		t.Errorf("it is called %q, and there is %q", p.word(x.ID), p.left())
	}

	// One that did not begin here is not in the way: the server goes on with it alone.
	z := p.fresh()
	keys(z, false)
	if err := p.DropPrivate(t.Context(), z); !errors.Is(err, errPrivateRest) || p.word(z) != "" {
		t.Errorf("it did not begin: %v, and it is called %q", err, p.word(z))
	}
	keys(z, true)
	ok(t, p.DropPrivate(t.Context(), y.ID))
	keys(x.ID, true)
	p.clears("the keys are back")
	p.until("all is gone", p.srv.Empty)
	if n := p.toClear(); n != 0 {
		t.Errorf("to clear up are %d", n)
	}
}

// What comes for a thread after it was closed does not put it back at work: then an update would wait
// for it, and the next start would delete it.
func TestAClosedPrivateThreadStaysAtRest(t *testing.T) {
	p := readyForPrivate(t)
	late := wire.Event{Kind: wire.Text, Text: "a-secret-answer"}

	w := p.starts()
	if w.Close(); p.word(w.ID) != privateRests {
		t.Errorf("all is told and it was closed, and it is called %q", p.word(w.ID))
	}
	x := p.starts()
	p.until("it rests", func() bool { p.lookPrivates(p.ends.now()); return p.word(x.ID) == privateRests })
	leave, err := p.enters(x.ID) // a message looked whether it is closed
	ok(t, err)
	x.Close()
	if err := x.begins(); !errors.Is(err, errPrivateOver) {
		t.Errorf("a message goes on: %v", err)
	}
	leave()
	if x.heard("", late); p.word(x.ID) != privateRests {
		t.Errorf("after a late word it is called %q", p.word(x.ID))
	}

	// A word that comes while it is being closed at rest does not count either.
	closing := func(x *PrivateThread) { // as far as Close is before its agent ends
		x.once.Do(func() { close(x.done); x.shuts(false) })
	}
	gone := func(x *PrivateThread) { // and the rest of it
		x.host.Close()
		ok(t, x.end(t.Context()))
		p.until("its agent is gone", func() bool { return !x.host.Has(x.id, "o") })
		x.shuts(true)
		p.threads.mu.Lock()
		delete(p.threads.all, x.id)
		p.threads.mu.Unlock()
	}
	z := p.starts()
	p.until("it rests", func() bool { p.lookPrivates(p.ends.now()); return p.word(z.ID) == privateRests })
	closing(z)
	if z.heard("", late); p.word(z.ID) != privateRests {
		t.Errorf("a late word while it is closed at rest: it is called %q", p.word(z.ID))
	}
	gone(z)

	// It is closed at work: it rests once its agent is gone and the server has all of it.
	y := p.busy()
	p.until("all is told", func() bool { w, _ := p.ends.unsent.waits(y.id); return !w })
	closing(y)
	if p.lookPrivates(p.ends.now()); p.word(y.ID) != privateWorks {
		t.Errorf("its agent is there, and it is called %q", p.word(y.ID))
	}
	y.heard("", late)
	gone(y)
	y.heard("", late)
	p.until("it rests", func() bool { p.lookPrivates(p.ends.now()); return p.word(y.ID) == privateRests })
	if n := p.ends.many(); n != 0 || p.privateAtWork() {
		t.Errorf("an update waits for a closed one, or %d are looked at", n)
	}

	p.again(false)
	if p.word(x.ID) != privateRests || p.word(y.ID) != privateRests {
		t.Errorf("after a start they are %q and %q", p.word(x.ID), p.word(y.ID))
	}
}

// If the book cannot be read, that is what everybody hears, and not that nothing is left.
func TestADamagedListOfPrivateThreads(t *testing.T) {
	p := readyForPrivate(t)
	x := p.busy()
	path := filepath.Join(p.opt.Dir, privateBookFile)
	was, err := os.ReadFile(path)
	ok(t, err)
	p.again(true)
	writeAt(t, path, "{damaged")
	p.openPrivates(path)
	p.sends()
	_, left := p.PrivatesLeft(t.Context())
	_, many := p.PrivatesToClear()
	_, starts := p.StartPrivate(t.Context(), p.with(newID(t)))
	for what, err := range map[string]error{"what is left": left, "how many": many, "a new one": starts, "deleting": p.DropPrivate(t.Context(), x.ID)} {
		if !errors.Is(err, errPrivateBook) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if !p.clearPrivates(t.Context()) || !strings.Contains(p.logs.String(), errPrivateBook.Error()) {
		t.Error("it does not try again, or says nothing in the log")
	}
	writeAt(t, path, string(was)) // it can be read again
	if p.toClear() != 1 || p.word(x.ID) != privateOver {
		t.Errorf("what was at work is called %q", p.word(x.ID))
	}
	p.clears("it can be read again")
	p.nowhere("it can be read again", x.ID)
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
	for _, word := range []string{privateRests, privateOver, privateNever, ""} {
		ok(t, a.ends.book.Put(id, word))
		if a.canChoose() != (word == "") {
			t.Errorf("with a thread that %q the choice can change: %v", word, a.canChoose())
		}
		if err := a.leaveHere(); word != "" && !errors.Is(err, errHasWork) {
			t.Errorf("with a thread that %q: %v", word, err)
		}
	}
}
