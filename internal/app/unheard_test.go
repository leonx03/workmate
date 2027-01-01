package app

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// lineOf is the connection over which an app gets everything. A test can hold up what comes, and
// break it: then what was held up is gone.
type lineOf struct {
	next http.RoundTripper

	mu     sync.Mutex
	slow   bool // what comes waits
	off    bool // no new one
	breaks chan struct{}
}

func (l *lineOf) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path != "/api/app/link" {
		return l.next.RoundTrip(r)
	}
	l.mu.Lock()
	off := l.off
	l.breaks = make(chan struct{})
	ends := l.breaks
	l.mu.Unlock()
	if off {
		return nil, errors.New("the line is broken")
	}
	resp, err := l.next.RoundTrip(r)
	if err == nil {
		resp.Body = &lineBody{resp.Body, l, ends}
	}
	return resp, err
}

type lineBody struct {
	io.ReadCloser
	l    *lineOf
	ends chan struct{}
}

func (b *lineBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	for {
		select {
		case <-b.ends:
			return 0, errors.New("the line broke")
		default:
		}
		b.l.mu.Lock()
		slow := b.l.slow
		b.l.mu.Unlock()
		if !slow {
			return n, err
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (l *lineOf) set(slow, off, cuts bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.slow, l.off = slow, off; cuts && l.breaks != nil {
		close(l.breaks)
		l.breaks = nil
	}
}

// takes are the kinds of rights that a phone takes away here, and whether that counts.
var takes = []struct {
	change wire.Change
	counts func(wire.Folder) bool
}{
	{wire.Change{Account: "c", What: wire.Net, To: wire.No}, func(f wire.Folder) bool { return f.Who["c"].Net == wire.No }},
	{wire.Change{Account: "c", What: wire.Push, To: wire.No}, func(f wire.Folder) bool { return f.Who["c"].Push == wire.No }},
	{wire.Change{Account: "c", What: wire.Run, To: wire.No}, func(f wire.Folder) bool { return f.Who["c"].Run == wire.No }},
	{wire.Change{Account: "c", What: wire.Write, To: wire.No}, func(f wire.Folder) bool { return f.Who["c"].Write == wire.No }},
	{wire.Change{What: wire.Local, To: wire.Yes}, func(f wire.Folder) bool { return f.Local }},
	{wire.Change{What: wire.VPN, To: wire.Yes}, func(f wire.Folder) bool { return !f.NoVPN }},
	{wire.Change{Account: "c", What: wire.Who, To: wire.No}, func(f wire.Folder) bool { return f.Who["c"].Use == wire.No }},
	{wire.Change{What: wire.Direct, To: wire.No}, func(f wire.Folder) bool { return !f.Direct }},
}

// However a hold ends, nothing begins in the folder before this app knows all that a phone took away
// while it was held. Here that is held up each time, and lost with the connection.
func TestNothingBeginsBeforeWhatWasTakenAway(t *testing.T) {
	wait, turn := shiftWait, shiftTurn
	t.Cleanup(func() { shiftWait, shiftTurn = wait, turn })
	shiftWait, shiftTurn = 5*time.Second, 5*time.Second // some of these wait that long
	for _, c := range []struct {
		name  string
		word  string // of the app, at which the phone takes it away
		after string // "lost" is the answer, "never" is the word itself, "server" is a new one
		then  string // "app" is a new one, "removed" is that the computer has to be let in again
	}{
		{"the line breaks before done", wire.MoveDone, "", ""},
		{"the answer to done is lost", wire.MoveDone, "lost", ""},
		{"done does not arrive", wire.MoveDone, "never", ""},
		{"a new server at done", wire.MoveDone, "server", ""},
		{"a new app after done", wire.MoveDone, "", "app"},
		{"removed after done", wire.MoveDone, "", "removed"},
		{"removed before done", wire.MoveDone, "never", "removed"},
		{"the line breaks before let go", wire.MoveLetGo, "", ""},
		{"the answer to let go is lost", wire.MoveLetGo, "lost", ""},
		{"let go does not arrive", wire.MoveLetGo, "never", ""},
		{"a new server at let go", wire.MoveLetGo, "server", ""},
		{"a new app after let go", wire.MoveLetGo, "lost", "app"},
		{"removed after let go", wire.MoveLetGo, "lost", "removed"},
		{"the answer to the hold is lost", wire.MoveHold, "lost", ""},
		{"the hold is refused", wire.MoveHold, "", ""},
	} {
		for _, all := range []bool{true, false} {
			if !all && (c.after != "lost" || c.then != "") {
				continue // with one right less what waited can go on, and once for each word is enough
			}
			sideBySide(t, strings.ReplaceAll(fmt.Sprint(c.name, map[bool]string{false: " net", true: " all"}[all]), " ", "-"), func(t *testing.T) {
				list := takes[:1]
				if all {
					list = takes
				} else {
					shiftTurn = 2 * inTime // what waits has to go on here, and a message gives up after this
				}
				x := newRenaming(t)
				x.less = true
				f, l := &flaky{}, &lineOf{}
				defer l.set(false, false, true) // else nothing ends after a failure
				var early atomic.Int32
				x.before = func(a *App) {
					a.update.times = quick
					l.next = a.opt.Client.Transport
					f.next, a.opt.Client.Transport = l, f
					begin := a.opt.Agent.Begin
					a.opt.Agent.Begin = func(session, id string, first *string) (string, error) {
						for _, p := range []string{x.from, x.to} {
							if r := rights.Find(a.Config().Folders, p); r != nil && !list[0].counts(*r) {
								early.Add(1)
							}
						}
						return begin(session, id, first)
					}
				}
				x.again()
				let(t, x.app, wire.Change{Folder: x.from, What: wire.VPN, To: wire.No})
				pc := x.state().Computers[0].ID
				eventually(t, "the server knows it", func() bool { f := rights.Find(x.state().Computers[0].Rights, x.from); return f != nil && f.NoVPN })
				says := func(id string) {
					w := x.app.works.get(x.id)
					x.app.do(t.Context(), wire.Command{Type: wire.User, ID: id, Session: x.id, Folder: w.Folder, Dir: w.Dir, Branch: w.Branch, Account: "c", Place: wire.Direct, Agent: "talk", Text: "answer late " + id + " (ends)"})
				}
				var once, over atomic.Bool
				takesAway := func() {
					l.set(true, false, false)
					for _, k := range list {
						q := map[string]string{"computer": pc, "folder": x.from, "account": k.change.Account, "what": k.change.What, "to": k.change.To}
						if code, text := x.do(x.phone, "POST", "/api/folders", q, nil); code != 204 {
							t.Errorf("%s: the phone hears %d %s", k.change.What, code, text)
						}
					}
					l.set(true, true, true)
				}
				x.by(f, func(do string, came bool) error {
					if do != c.word || over.Load() {
						return nil
					}
					if came == (do == wire.MoveHold && c.after == "lost") && !once.Swap(true) {
						if do != wire.MoveHold {
							says("waits")
						} else if c.after == "" { // something is in the way by now
							x.writes(wire.Note{Kind: wire.Instructions, Folder: x.called(x.to), Text: "be strict"})
						}
						if takesAway(); c.after == "server" {
							x.open()
							return errors.New("the server went away")
						}
					}
					if c.after == "never" || c.after == "lost" && came {
						return errors.New("the word is lost")
					}
					return nil
				})
				if c.word == wire.MoveLetGo {
					x.app.moves.step = func(at string) error {
						if at == "rules" {
							folder(t, x.to) // so that it stays
						}
						return nil
					}
				}
				top := x.from
				code, out := x.moves()
				if c.word == wire.MoveDone {
					top = x.to
				}
				if !once.Load() || !there(filepath.Join(top, "a.txt")) {
					t.Fatalf("the test proves nothing: %d %+v", code, out)
				}
				if out.Waits == "" {
					t.Errorf("it does not say that it waits: %d %+v", code, out)
				}
				if c.then == "app" { // the new one has a line on which nothing comes
					x.stopApp()
					l.set(true, false, false)
					x.boot()
				} else if c.then == "removed" {
					ok(t, x.srv.Remove(pc))
				}
				says("comes")
				for range 15 {
					time.Sleep(20 * time.Millisecond)
					r := rights.Find(x.app.Config().Folders, top)
					if r == nil || slices.ContainsFunc(list, func(k struct {
						change wire.Change
						counts func(wire.Folder) bool
					}) bool {
						return k.counts(*r)
					}) {
						t.Fatalf("the test proves nothing: it knows already: %+v", r)
					}
					if err := x.app.moves.heldAt(top); err == nil {
						t.Fatal("something can begin there")
					}
				}
				if early.Load() > 0 || x.times("answer late") > 0 {
					t.Error("work began")
				}

				// Now it comes through.
				over.Store(true)
				l.set(false, false, false)
				cut := func() (n int64) {
					if c := x.app.Config().Cut; c != nil {
						n = *c
					}
					return n
				}
				// Each right that comes in is written down before the next one, so the time counts anew
				// with each: on a slow disk all of them take longer than one of these waits.
				for end, knew := time.Now().Add(inTime), cut(); x.app.moves.heldAt(top) != nil; time.Sleep(10 * time.Millisecond) {
					if x.approveAll(); cut() > knew {
						end, knew = time.Now().Add(inTime), cut()
					} else if time.Now().After(end) {
						t.Fatalf("waited in vain: it is over, and the last that came in is %d: %v", knew, x.app.moves.heldAt(top))
					}
				}
				r := rights.Find(x.app.Config().Folders, top)
				for _, k := range list {
					if r == nil || !k.counts(*r) {
						t.Errorf("%s does not count: %+v", k.change.What, r)
					}
				}
				if x.app.Config().Hold != nil {
					t.Error("the hold is still written down")
				}
				if x.app.works.pending.Wait(); early.Load() > 0 {
					t.Error("work began with a right that was taken away")
				}
				if !all {
					eventually(t, "what waited goes on", func() bool { return x.times("answer late") > 0 })
					x.app.works.pending.Wait()
				}
			})
		}
	}
}

// The disk does not take what a phone took away. Then it does not count as known, and the server says
// it again.
func TestWhatCouldNotBeKeptComesAgain(t *testing.T) {
	x := newRenaming(t)
	pc, history := x.state().Computers[0].ID, x.app.historyFile()
	was, had := *x.app.Config().Cut, history+".kept"
	ok(t, os.Rename(history, had))
	ok(t, os.Mkdir(history, 0o700))
	for _, what := range []string{wire.Net, wire.Push} {
		if code, text := x.do(x.phone, "POST", "/api/folders", map[string]string{"computer": pc, "folder": x.from, "account": "c", "what": what, "to": wire.No}, nil); code != 204 {
			t.Fatal(code, text)
		}
	}
	time.Sleep(200 * time.Millisecond)
	if now := *x.app.Config().Cut; now != was {
		t.Errorf("it says that it knows %d, and it had %d", now, was)
	}
	x.app.setup.Lock() // it tries again all the time, and would make a file of its own in between
	err := errors.Join(os.Remove(history), os.Rename(had, history))
	x.app.setup.Unlock()
	ok(t, err)
	eventually(t, "both count", func() bool {
		r := rights.Find(x.app.Config().Folders, x.from).Who["c"]
		return r.Net == wire.No && r.Push == wire.No
	})
}

// A server that is older does not say what was taken away. So nothing is held there, and if one comes
// in between, the folder waits for a newer one.
func TestAnOlderServerSaysNotWhatWasTakenAway(t *testing.T) {
	x := newRenaming(t)
	var older atomic.Bool
	x.before = func(a *App) {
		a.update.times = quick
		a.opt.Client.Transport = silent{a.opt.Client.Transport, &older}
	}
	x.again()
	older.Store(true)
	if code, out := x.moves(); code != 409 || !slices.Equal(rows(out.ToMove), []string{"server"}) || !strings.Contains(out.InWay[0].Text, "Update the server first") || x.app.Config().Hold != nil || !there(x.from) {
		t.Fatalf("%d %+v", code, out)
	}
	older.Store(false)
	x.app.moves.step = func(at string) error { older.Store(true); return nil }
	code, out := x.moves()
	if code != 200 || !out.Done || !strings.Contains(out.Waits, "Update the server") {
		t.Fatalf("%d %+v", code, out)
	}
	time.Sleep(4 * shiftAgain)
	if err := x.app.moves.heldAt(x.to); err == nil || !strings.Contains(err.Error(), "Update the server") {
		t.Errorf("%v", err)
	}
	x.app.moves.step = nil
	older.Store(false)
	x.is(x.to, x.from)
	x.goesOnIn(x.to, 1)
}

// silent leaves the last narrowing out of each answer, as the server from before this did.
type silent struct {
	next  http.RoundTripper
	older *atomic.Bool
}

func (s silent) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := s.next.RoundTrip(r)
	if err != nil || r.URL.Path != "/api/app/move" || !s.older.Load() {
		return resp, err
	}
	b, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	resp.Body = io.NopCloser(strings.NewReader(strings.Replace(string(b), `"last":`, `"other":`, 1)))
	resp.ContentLength = -1
	resp.Header.Del("Content-Length")
	return resp, err
}

// Two folders swapped their names, and then an older version of Workmate dropped the list of that. An
// earlier setup from before the first one would give each the rules of the other.
func TestAnEarlierSetupAfterTheListIsLost(t *testing.T) {
	x := newTwoApps(t)
	a := x.pc
	at := func(name string) string { return filepath.Join(x.home, name) }
	who := a.Config().Accounts[0].ID
	set := func(name, what, to string) int64 {
		t.Helper()
		time.Sleep(2 * time.Millisecond)
		ok(t, a.ChangeHere(wire.Change{Folder: at(name), Account: who, What: what, To: to}))
		return a.History(1)[0].At
	}
	moves := func(from, to string) {
		t.Helper()
		time.Sleep(2 * time.Millisecond)
		x.drafts(a, 0)
		var out Moved
		if code, text := looksAndMoves(t, a, at(from), to, &out); code != 200 || !out.Done {
			t.Fatal(code, text)
		}
	}
	set("shop", wire.Push, wire.No)
	set("shopping", wire.Push, wire.Yes)
	before := set("shop", wire.Net, wire.No) // no rename was there yet
	moves("shop", "other")
	moves("shopping", "shop")
	moves("other", "shopping") // it has no push
	push := func(name string) string { return rights.Find(a.Config().Folders, at(name)).Who[who].Push }
	ok(t, a.Restore(before))
	if push("shopping") != wire.No || push("shop") != wire.Yes {
		t.Fatalf("with the list: %s and %s", push("shopping"), push("shop"))
	}
	last := set("shop", wire.Net, wire.Asks)

	was := a.Config().Folders
	ok(t, a.keep(func(c *Config) { c.Went = nil })) // so an older one writes it, also without a word in the history
	if err := a.Restore(before); err == nil || !strings.Contains(err.Error(), "does not know any more") || !rights.Same(was, a.Config().Folders) {
		t.Errorf("%v: %s", err, asText(a.Config().Folders, ""))
	}
	// What was written down after the last one is about the names of now, and so is what comes.
	ok(t, a.Restore(last))
	later := set("shop", wire.Net, wire.Yes)
	ok(t, a.Restore(later))
	if push("shopping") != wire.No {
		t.Error("it has push now")
	}
	// If that file cannot be read nobody knows either.
	ok(t, os.WriteFile(a.namesFile(), nil, 0o600))
	if err := a.Restore(later); err == nil || !strings.Contains(err.Error(), a.namesFile()) {
		t.Errorf("%v", err)
	}
}
