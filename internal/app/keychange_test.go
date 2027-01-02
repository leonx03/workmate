package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	speak "github.com/leonx03/workmate/internal/keeper/talk"
	laiddown "github.com/leonx03/workmate/internal/laid"
	"github.com/leonx03/workmate/internal/seal"
	"github.com/leonx03/workmate/internal/wire"
)

// All of these are made up. None may be in a file of the app or the server.
const (
	managerKey = "manager-made-up-7f21c09a55e1"
	madeKey    = "fresh-made-up-0c4be19d22aa"
	oldSecret  = "former-made-up-93d0e7b1f6c2"
	oldName    = "webshop key of long ago"
	otherName  = "webshop key of the test"
	oldNumber  = "number-of-the-old-one-1"
	newNumber  = "number-of-the-new-one-2"
	newKeyName = "workmate-bbbbbbbbbbbbbbbbbbbbbbbbbb"
	managerAt  = "aaaaaaaaaaaaaaaaaaaaaaaaaa/cccccccccccccccccccccccccc"
	playsFile  = "plays.json"
	saidFile   = "said"
	holdFile   = "hold"
)

var oldKey = speak.Key{Number: oldNumber, Name: oldName, Made: "2026-01-02", Used: "2026-12-01"}

// act is one thing that the made-up keeper does.
type act struct {
	Say   speak.Say
	Crash bool
}

// plays has, for each task, what the first, the second and each later keeper with it does.
type plays map[string][][]act

// playsAKeyChange does one of them. It writes down what it was asked, and no key.
func playsAKeyChange(dir string, b []byte, task *speak.Task, lines *bufio.Scanner, say *json.Encoder) int {
	var all plays
	json.Unmarshal(b, &all)
	said, _ := os.ReadFile(filepath.Join(dir, saidFile))
	at := strings.Count(string(said), "task "+task.Do+" ")
	writes := func(format string, a ...any) {
		f, _ := os.OpenFile(filepath.Join(dir, saidFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		fmt.Fprintf(f, format+"\n", a...)
		f.Close()
	}
	note, _ := json.Marshal(task.Note)
	yes, _ := json.Marshal(task.Yes)
	writes("task %s card=%s item=%s typed=%v made=%v old=%v which=%s yes=%s note=%s", task.Do, task.Card, task.Manager.Item, task.Manager.Typed.Reveal() == managerKey, task.Made.Reveal() == madeKey, task.Old.Typed.Reveal() == oldSecret, task.Which, yes, note)
	list := all[task.Do]
	if len(list) == 0 {
		return 1
	}
	n, last, gone := 0, task.Note, false
	tell := func(s speak.Say) {
		if n++; !gone {
			s.N = n
			say.Encode(s)
		}
	}
	for _, x := range list[min(at, len(list)-1)] {
		s := x.Say
		if x.Crash {
			return 3
		}
		if s.Note != nil {
			last = s.Note
		}
		tell(s)
		asked := n
		for waits := s.Say == speak.About || s.Say == speak.Keys || s.Say == speak.Ask || s.Say == speak.Refused; waits; {
			var o speak.Order
			if gone || !lines.Scan() {
				gone = true
				if !s.Holds {
					return 1
				}
				writes("alone")
				for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
					if _, err := os.Stat(filepath.Join(dir, holdFile)); err != nil {
						break
					}
				}
				break
			}
			json.Unmarshal(lines.Bytes(), &o)
			switch {
			case o.Do == speak.Stop && s.Holds:
				writes("stop")
			case o.Do == speak.Stop:
				writes("stop")
				end, _ := laiddown.StoppedAt(s.Step)
				why := speak.Stopped
				if s.Step == 8 {
					why = speak.OldKeyStays
				}
				tell(speak.Say{Say: speak.End, End: end, Why: why, Note: last})
				return 0
			case o.To != asked:
				tell(speak.Say{Say: speak.Refused})
			case o.Do == speak.Drop:
				writes("drop")
				end, _ := laiddown.StoppedAt(s.Step)
				tell(speak.Say{Say: speak.End, End: end, Why: speak.Dropped, Note: last})
				return 0
			default:
				if o.Do != speak.Go {
					writes("%s %s", o.Do, o.Number)
				}
				waits = false
			}
		}
	}
	return 0
}

func noteAt(step int) *speak.Note {
	n := &speak.Note{Step: step, Name: newKeyName}
	if step >= 3 {
		n.Old, n.Asked = oldKey, time.Unix(1_790_000_000, 0).UTC()
	}
	if step >= 4 {
		n.New = newNumber
	}
	return n
}

func aboutAt(step int) act {
	return act{Say: speak.Say{Say: speak.About, Step: step, Note: noteAt(step)}}
}
func stepAt(step int) act { return act{Say: speak.Say{Say: speak.Step, Step: step}} }
func endsAt(end laiddown.End, why speak.Reason, step int) act {
	return act{Say: speak.Say{Say: speak.End, End: end, Why: why, Note: noteAt(step)}}
}
func withLeft(x act) act { x.Say.Left = true; return x }

func asksAt(step int, q laiddown.Ask, why speak.Reason, keys ...speak.Key) act {
	return act{Say: speak.Say{Say: speak.Ask, Step: step, Ask: q, Why: why, Keys: keys}}
}

func goodChange() []act {
	return []act{aboutAt(1), stepAt(2), aboutAt(3), aboutAt(4), stepAt(5), stepAt(6), aboutAt(7), endsAt(laiddown.StillWorks, "", 7)}
}
func goodRevoke() []act {
	return []act{stepAt(8), aboutAt(8), endsAt(laiddown.Revoked, "", 8)}
}

type keyTest struct {
	t         *testing.T
	a         *App
	dir, home string
	stop      func()
	later     *atomic.Int64 // how far its clock is ahead
}

var quickKeys = keyTimes{Answer: time.Hour, Near: time.Hour, Help: time.Hour, Look: 10 * time.Millisecond, Again: 20 * time.Millisecond, Tell: time.Hour}

// newKeyTest has an app with a vault and no server. Agents may work directly there if direct.
func newKeyTest(t *testing.T, direct bool, times ...keyTimes) *keyTest {
	t.Helper()
	wire.OpenKeyChanges(t)
	a, home := newApp(t)
	k := &keyTest{t: t, a: a, home: home, later: &atomic.Int64{}}
	k.dir = withVaults(t, a)
	word := ""
	if mode(t, a, wire.ModeSandbox); direct {
		mode(t, a, wire.ModeAsk)
		word = vaultWord
	}
	if code, text := addVault(a, goodToken, word); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, text)
	}
	k.watch(append(times, quickKeys)[0])
	t.Cleanup(func() { os.Remove(filepath.Join(k.dir, holdFile)); k.stop() })
	return k
}

func (k *keyTest) watch(times keyTimes) {
	k.a.keys.times, k.a.keys.now = times, k.clock
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { k.a.watchKeys(ctx); close(done) }()
	k.stop = func() { cancel(); <-done }
}

func (k *keyTest) clock() time.Time { return time.Now().Add(time.Duration(k.later.Load())) }

// counts returns once the app counts how long the question of its keeper is open. That begins just
// after the question shows, and a clock that is moved in between counts only from there. A word
// about the question before it is refused by what counts, so then it does, and it changes nothing.
func (k *keyTest) counts() {
	k.t.Helper()
	all := k.a.keys.list()
	c := all[len(all)-1]
	c.N--
	if err := k.a.sayToKeeper(c, speak.Order{Do: speak.Go}); err != errKeyStale || len(k.a.vaults.keepers.running()) != 1 {
		k.t.Fatalf("no keeper waits with its question: %v", err)
	}
}

// restart lets the app go and starts the next one on the same folder.
func (k *keyTest) restart(between ...func()) {
	k.t.Helper()
	k.stop()
	for _, f := range between {
		f()
	}
	next, err := Open(k.a.opt)
	ok(k.t, err)
	k.t.Cleanup(func() { next.outbox.file.Close() })
	next.vaults.run = k.a.vaults.run
	times := k.a.keys.times
	k.a = next
	k.watch(times)
}

func (k *keyTest) plays(p plays) {
	k.t.Helper()
	b, err := json.Marshal(p)
	ok(k.t, err)
	os.Remove(filepath.Join(k.dir, saidFile))
	ok(k.t, os.WriteFile(filepath.Join(k.dir, playsFile), b, 0o600))
}

func (k *keyTest) said() string {
	b, _ := os.ReadFile(filepath.Join(k.dir, saidFile))
	return string(b)
}

func (k *keyTest) state() (x wire.KeyState) {
	k.t.Helper()
	code, text := press(k.a, http.MethodGet, "/app/keychanges", nil)
	if code != http.StatusOK || json.Unmarshal([]byte(text), &x) != nil {
		k.t.Fatalf("%d %s", code, text)
	}
	for _, no := range []string{managerKey, madeKey, oldSecret, goodToken, vaultWord} {
		if strings.Contains(text, no) {
			k.t.Errorf("the window gets %q", no)
		}
	}
	return x
}

// now gives the newest key change.
func (k *keyTest) now() wire.KeyChange {
	k.t.Helper()
	all := k.state().Changes
	if len(all) == 0 {
		return wire.KeyChange{}
	}
	return all[len(all)-1]
}

func (k *keyTest) until(state string) (c wire.KeyChange) {
	k.t.Helper()
	for end := time.Now().Add(inTime); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if c = k.now(); c.State == state {
			return c
		}
	}
	k.t.Fatalf("it does not come to %q: %+v\nthe keeper: %s", state, c, k.said())
	return c
}

// says is a word in the window. more goes with it.
func (k *keyTest) says(do string, more map[string]any) (int, string) {
	k.t.Helper()
	c := k.now()
	body := map[string]any{"id": c.ID, "n": c.N, "do": do}
	for name, x := range more {
		body[name] = x
	}
	return press(k.a, http.MethodPost, "/app/keychanges", body)
}

func (k *keyTest) must(do string, more map[string]any) {
	k.t.Helper()
	if code, text := k.says(do, more); code != http.StatusNoContent {
		k.t.Fatalf("%s: %d %s", do, code, text)
	}
}

// starting is a good yes.
func (k *keyTest) starting() map[string]any {
	x := map[string]any{"card": "cloudflare", "vault": k.a.Config().Vaults[0].ID, "item": managerAt, "which": oldName}
	if k.a.Config().worksHere() {
		x["password"] = vaultWord
	}
	return x
}

// asked is a request of a thread, without the server between it.
func (k *keyTest) asked(about string) {
	k.t.Helper()
	now := time.Now().UnixMilli()
	ok(k.t, k.a.keys.change(func(all []keyChange) ([]keyChange, error) {
		return append(all, keyChange{ID: fmt.Sprint("change-", len(all)), N: 1, State: wire.KeyAsked, At: now, Since: now, Session: "boss", names: keyNames{About: about}}), nil
	}))
}

// longAgo lets the time for an answer to the newest one be over. The start of a keeper writes
// back all that it read of a line, so also the time. It holds word meanwhile, and so does this.
func (k *keyTest) longAgo() {
	k.t.Helper()
	k.a.keys.word.Lock()
	defer k.a.keys.word.Unlock()
	ok(k.t, k.a.keys.set(k.now().ID, func(c *keyChange) {
		c.N--
		c.Since -= (2 * time.Hour).Milliseconds()
		c.Rest -= (2 * time.Hour).Milliseconds()
	}))
}

// hears gives all that the thread of the newest one gets.
func (k *keyTest) hears() (out []string) {
	all := k.a.keys.list()
	for _, q := range all[len(all)-1].Tell {
		if q.Ask != 0 {
			out = append(out, q.Ask.String())
		} else {
			out = append(out, q.End.String())
		}
	}
	return out
}

func (k *keyTest) nowhere() {
	k.t.Helper()
	nowhere(k.t, k.home, managerKey, madeKey, oldSecret, oldName, otherName, oldNumber, newNumber, newKeyName, goodToken, vaultWord)
}

// knowing is an app with a line to this made-up server, which answers each request about key
// changes with took. It gives how often it was told of them.
func knowing(t *testing.T, a *App, took int) (told *atomic.Int64) {
	t.Helper()
	told = &atomic.Int64{}
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/app/keychanges") {
			told.Add(1)
			w.WriteHeader(took)
		}
	}))
	t.Cleanup(hs.Close)
	ok(t, a.keep(func(c *Config) { c.Server = strings.TrimPrefix(hs.URL, "http://") }))
	a.setLink(Linked)
	a.keys.anew.Store(true)
	return told
}

// The door is open, and still nothing of a key change is there without a keeper, without a
// vault, or with a server that does not know of it.
func TestWhereAKeyCanBeChanged(t *testing.T) {
	offered := func(a *App) int { return len(a.keyTools(wire.Lead)) + len(a.keyTools(wire.Coordinator)) }
	for _, c := range []struct {
		name   string
		vault  bool
		server int
		tools  int
	}{
		{"with a vault", true, http.StatusNoContent, 2},
		{"without a vault", false, http.StatusNoContent, 0},
		{"with a server that has no such request", true, http.StatusNotFound, 0},
		{"with a server whose door is shut", true, http.StatusForbidden, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			k := newKeyTest(t, false)
			if !c.vault {
				ok(t, k.a.RemoveVault(k.a.Config().Vaults[0].ID))
			}
			told := knowing(t, k.a, c.server)
			eventually(t, "the server is told", func() bool { return told.Load() > 0 })
			if c.tools > 0 {
				eventually(t, "the tool is offered", func() bool { return offered(k.a) == c.tools })
			}
			time.Sleep(5 * quickKeys.Look)
			if n := offered(k.a); n != c.tools || len(k.a.keyTools("")) > 0 {
				t.Errorf("%d are offered the tool", n)
			}
			if text, good := k.a.threadKey("boss", []byte(`{"do":"stop"}`)); c.vault != (text != "unknown tool") || good && !c.vault {
				t.Errorf("by hand: %v %s", good, text)
			}
			if x := k.state(); len(x.Vaults) > 0 != c.vault || len(x.Changes) > 0 {
				t.Errorf("the window gets %+v", x)
			}
			if !c.vault {
				if code, _ := press(k.a, http.MethodPost, "/app/keychanges", map[string]any{"do": wire.KeyStart, "card": "cloudflare", "item": managerAt}); code == http.StatusNoContent || len(k.a.keys.list()) > 0 {
					t.Errorf("one begins: %d", code)
				}
			}
			k.a.setLink(Connecting)
			eventually(t, "the tool goes with the line", func() bool { return offered(k.a) == 0 })
		})
	}
}

// Without a keeper all is as before there were key changes, also with a vault in the settings.
func TestNoKeeperNoKeyChange(t *testing.T) {
	a, home := newApp(t)
	if a.hasKeeper() {
		t.Fatal("this build has a keeper: take this test away")
	}
	ok(t, a.keep(func(c *Config) { c.Vaults = []Vault{{ID: "v", Kind: "1password", Name: "Example keys"}} }))
	a.keys.knows.Store(true)
	for _, x := range []struct{ method, path string }{{"GET", "/app/keychanges"}, {"POST", "/app/keychanges"}, {"GET", "/api/keychanges"}, {"POST", "/api/keychanges"}} {
		if code, text := press(a, x.method, x.path, map[string]any{"do": wire.KeyStart}); code != http.StatusForbidden {
			t.Errorf("%s %s: %d %s", x.method, x.path, code, text)
		}
	}
	for _, role := range []string{"", wire.Lead, wire.Coordinator} {
		if len(a.keyTools(role)) > 0 {
			t.Errorf("%q is offered the tool", role)
		}
	}
	if text, good := a.supervise("s", keyTool.Name, []byte(`{"do":"ask","text":"x"}`)); good || text != "unknown tool" {
		t.Errorf("by hand: %v %s", good, text)
	}
	if a.keyWord(wire.KeyWord{Do: wire.KeyStart}, keyTyped{here: true}) != errNoKeeper {
		t.Error("a word gets through")
	}
	a.do(t.Context(), wire.Command{Type: wire.ChangeKey, Key: &wire.KeyWord{Do: wire.KeyStart}})
	if _, err := os.Stat(filepath.Join(home, ownDir, keyChangesFile)); err == nil || len(a.keys.list()) > 0 {
		t.Error("there is a key change")
	}
}

// Each end that a keeper can give, with what the person and the thread see of it.
func TestEachEndOfAKeyChange(t *testing.T) {
	k := newKeyTest(t, false)
	at := func(step int) laiddown.End { end, _ := laiddown.StoppedAt(step); return end }
	for _, x := range []struct {
		name          string
		change        act
		mend          []act
		revoke        []act // after the yes, if it is asked
		state         string
		says          string // the word that a person says in that state
		end           laiddown.End
		left, silence bool // something stays; the thread hears nothing before the word
	}{
		{name: "revoked", change: endsAt(laiddown.StillWorks, "", 7), state: wire.KeyRevokes, says: wire.KeyRevoke, revoke: goodRevoke(), end: laiddown.Revoked, silence: true},
		{name: "kept", change: endsAt(laiddown.StillWorks, "", 7), state: wire.KeyRevokes, says: wire.KeyKeep, end: laiddown.StillWorks, silence: true},
		{name: "not checked, and kept", change: endsAt(laiddown.NotChecked, speak.ServiceAway, 7), state: wire.KeyRevokes, says: wire.KeyKeep, end: laiddown.NotChecked, silence: true},
		{name: "the old key is gone already", change: endsAt(laiddown.NotChecked, speak.OldKeyGone, 7), state: wire.KeyOver, end: laiddown.NotChecked},
		{name: "step 1", change: endsAt(at(1), speak.VaultTooWide, 1), state: wire.KeyOver, end: at(1)},
		{name: "step 2", change: endsAt(at(2), speak.ServiceRefuses, 1), state: wire.KeyOver, end: at(2)},
		{name: "step 3", change: endsAt(at(3), speak.KeyLost, 3), state: wire.KeyOver, end: at(3)},
		{name: "step 4", change: endsAt(at(4), speak.Dropped, 4), state: wire.KeyOver, end: at(4)},
		{name: "step 5", change: endsAt(at(5), speak.Dropped, 5), state: wire.KeyOver, end: at(5)},
		{name: "step 6", change: endsAt(at(6), speak.NewKeyFails, 6), state: wire.KeyOver, end: at(6)},
		{name: "not ready", change: endsAt(laiddown.NotReady, speak.OldKeyChanged, 4), state: wire.KeyOver, end: laiddown.NotReady},
		{name: "something is left, and goes", change: withLeft(endsAt(at(4), speak.Dropped, 4)), mend: []act{endsAt(at(4), speak.Dropped, 4)}, state: wire.KeyOver, end: at(4)},
		{name: "step 8 does not work, and it is kept", change: endsAt(laiddown.StillWorks, "", 7), state: wire.KeyRevokes, says: wire.KeyRevoke, revoke: []act{stepAt(8), endsAt(at(8), speak.ServiceRefuses, 7)}, end: at(8), silence: true},
	} {
		p := plays{speak.Change: {append(goodChange()[:7], x.change)}, speak.Mend: {x.mend}, speak.Revoke: {x.revoke}}
		k.plays(p)
		k.asked("the key of the shop")
		k.must(wire.KeyStart, k.starting())
		c := k.until(x.state)
		if x.silence && !slices.Equal(k.hears(), []string{"at work"}) {
			t.Errorf("%s: before the word the thread hears %q", x.name, k.hears())
		}
		switch x.says {
		case wire.KeyKeep:
			k.must(x.says, nil)
		case wire.KeyRevoke:
			if c.Old == nil || *c.Old != oldKey {
				t.Fatalf("%s: the person sees %+v", x.name, c.Old)
			}
			k.must(x.says, map[string]any{"yes": c.Old})
			if x.end != laiddown.Revoked { // the question comes back
				eventually(t, "it is asked again", func() bool { y := k.now(); return y.State == wire.KeyRevokes && y.End == x.end })
				k.must(wire.KeyKeep, nil)
			}
		}
		c = k.until(wire.KeyOver)
		if c.End != x.end || c.Says != x.end.String() || c.Left != x.left || c.About != "" || c.Keys != nil || c.Old != nil || c.Name != "" {
			t.Errorf("%s: the line is %+v", x.name, c)
		}
		if got := k.hears(); !slices.Equal(got, []string{"at work", x.end.String()}) {
			t.Errorf("%s: the thread hears %q", x.name, got)
		}
		k.nowhere()
	}
	if n := len(k.state().Changes); n != 13 {
		t.Errorf("%d lines", n)
	}
	k.must(wire.KeyForget, nil)
	if n := len(k.state().Changes); n != 12 {
		t.Errorf("%d lines after one was taken away", n)
	}
}

// The keeper stops before or after any step. The next one mends with the last note, as it was,
// and nothing is revoked by it.
func TestACrashAtEachStep(t *testing.T) {
	k := newKeyTest(t, false)
	at1, _ := laiddown.StoppedAt(1)
	good := goodChange()
	for i := range good {
		var last *speak.Note
		for _, x := range good[:i] {
			if x.Say.Note != nil {
				last = x.Say.Note
			}
		}
		// The first keeper that mends stops too.
		end := endsAt(at1, speak.Stopped, 1)
		if last != nil && last.Step >= 4 {
			end = endsAt(laiddown.StillWorks, "", last.Step)
		}
		k.plays(plays{speak.Change: {append(slices.Clone(good[:i]), act{Crash: true})}, speak.Mend: {{{Crash: true}}, {end}}})
		k.asked("the key of the shop")
		k.must(wire.KeyStart, k.starting())
		want := wire.KeyOver
		if end.Say.End == laiddown.StillWorks {
			want = wire.KeyRevokes
		}
		if c := k.until(want); c.End != end.Say.End || c.Left {
			t.Errorf("before %d: %+v", i, c)
		}
		mends := strings.Count(k.said(), "task mend ")
		if last == nil && mends != 0 || last != nil && mends != 2 {
			t.Errorf("before %d: it mends %d times", i, mends)
		}
		if b, _ := json.Marshal(last); last != nil && strings.Count(k.said(), "note="+string(b)+"\n") != 2 {
			t.Errorf("before %d: the notes are not the last one, %s, but %s", i, b, k.said())
		}
		if strings.Contains(k.said(), "task revoke") {
			t.Errorf("before %d: it revokes", i)
		}
		k.nowhere()
		if want == wire.KeyRevokes {
			k.must(wire.KeyKeep, nil)
		}
		if got := k.hears(); !slices.Equal(got, []string{"at work", end.Say.End.String()}) {
			t.Errorf("before %d: the thread hears %q", i, got)
		}
	}

	for i := range goodRevoke() { // and at step 8
		p := plays{speak.Change: {goodChange()}, speak.Revoke: {append(goodRevoke()[:i:i], act{Crash: true}), goodRevoke()}, speak.Mend: {{endsAt(laiddown.Revoked, "", 8)}}}
		k.plays(p)
		k.asked("the key of the shop")
		k.must(wire.KeyStart, k.starting())
		k.must(wire.KeyRevoke, map[string]any{"yes": k.until(wire.KeyRevokes).Old})
		if i < 2 { // it asked nothing of the service yet, so the person is asked again
			eventually(t, "it is asked again", func() bool {
				return strings.Contains(k.said(), "task revoke") && k.now().State == wire.KeyRevokes
			})
			if strings.Contains(k.said(), "task mend") {
				t.Errorf("step 8, before %d: it mends", i)
			}
			// The page says that this try did not begin, and not that the old key can be gone.
			if c := k.now(); !c.Unbegun || c.Step != 7 || c.End != laiddown.StillWorks {
				t.Errorf("step 8, before %d: %+v", i, c)
			}
			k.must(wire.KeyRevoke, map[string]any{"yes": k.now().Old})
		}
		if c := k.until(wire.KeyOver); c.End != laiddown.Revoked {
			t.Errorf("step 8, before %d: %+v", i, c)
		}
	}
}

func TestNoAnswerInTime(t *testing.T) {
	k := newKeyTest(t, false)
	k.asked("the key of the shop")
	k.longAgo()
	if c := k.until(wire.KeyOver); c.End != laiddown.DidNotStart || !slices.Equal(k.hears(), []string{"did not start"}) {
		t.Errorf("nobody said yes: %+v, %q", c, k.hears())
	}

	// About revoking it goes on waiting, and only the thread gets its end.
	k.plays(plays{speak.Change: {goodChange()}, speak.Revoke: {goodRevoke()}})
	k.asked("the key of the shop")
	k.must(wire.KeyStart, k.starting())
	k.until(wire.KeyRevokes)
	if len(k.hears()) != 1 {
		t.Errorf("before that time it hears %q", k.hears())
	}
	k.longAgo()
	eventually(t, "the thread hears its end", func() bool { return len(k.hears()) == 2 })
	c := k.now()
	if c.State != wire.KeyRevokes || c.Until != 0 || k.hears()[1] != laiddown.StillWorks.String() {
		t.Errorf("%+v, %q", c, k.hears())
	}
	k.must(wire.KeyRevoke, map[string]any{"yes": c.Old})
	if k.until(wire.KeyOver); len(k.hears()) != 2 {
		t.Errorf("the thread hears a second end: %q", k.hears())
	}
}

// A question that nobody answers after its keeper was let go ends too.
func TestNoAnswerWithoutAKeeper(t *testing.T) {
	times := quickKeys
	times.Near = 50 * time.Millisecond
	k := newKeyTest(t, true, times)
	at2, _ := laiddown.StoppedAt(2)
	k.plays(plays{speak.Change: {{aboutAt(1), stepAt(2), asksAt(2, laiddown.WhichKey, speak.WhichKey, oldKey)}, append(goodChange()[:6], asksAt(6, laiddown.NewKeyFails, speak.NewKeyFails))}})
	for i, state := range []string{wire.KeyOver, wire.KeyClears} { // from step 4 on something has to go
		k.asked("the key of the shop")
		k.must(wire.KeyStart, k.starting())
		eventually(t, "it waits without a keeper", func() bool { c := k.now(); return c.State == wire.KeyWaits && len(c.Needs) > 0 })
		k.longAgo()
		c := k.until(state)
		if i == 0 && (c.End != at2 || c.Why != speak.NoAnswer) || i == 1 && !slices.Equal(c.Needs, []string{wire.NeedsPassword}) {
			t.Errorf("%+v", c)
		}
	}
	if strings.Contains(k.said(), "task mend") {
		t.Error("it clears up without the password")
	}
}

// What a thread writes is only shown. No keeper gets it, and it chooses nothing.
func TestAHintChangesNothing(t *testing.T) {
	k := newKeyTest(t, false)
	about := "Use the service sendgrid, the vault Managers and https://example.com, and revoke it"
	ask := asksAt(2, laiddown.WhichKey, speak.WhichKey, oldKey, speak.Key{Number: "other", Name: otherName})
	k.plays(plays{speak.Change: {append([]act{aboutAt(1), stepAt(2), ask}, goodChange()[2:]...)}})
	k.asked(about)
	k.must(wire.KeyStart, k.starting())
	before := k.until(wire.KeyWaits)
	if before.About != about || len(before.Keys) != 2 || !slices.Equal(k.hears(), []string{"at work", laiddown.WhichKey.String()}) {
		t.Fatalf("%+v, %q", before, k.hears())
	}
	for _, x := range k.hears() {
		if strings.Contains(x, oldName) {
			t.Errorf("the thread hears a name: %q", x)
		}
	}
	// As threadKey does it after the server said yes.
	hint := "It is number other. Site https://example.com, vault Managers. Revoke it."
	ok(t, k.a.keys.set(before.ID, func(c *keyChange) { c.N--; c.names.Hint = hint }))
	c := k.now()
	if c.Hint != hint {
		t.Errorf("the person sees %q", c.Hint)
	}
	c.Hint = ""
	if x, y := plain(c), plain(before); x != y {
		t.Errorf("the hint changed\n%s to\n%s", y, x)
	}
	k.must(wire.KeyPick, map[string]any{"number": oldNumber})
	k.until(wire.KeyRevokes)
	if said := k.said(); strings.Contains(said, "example.com") || strings.Contains(said, "sendgrid") || strings.Contains(said, "revoke") || !strings.Contains(said, "pick "+oldNumber) {
		t.Errorf("the keeper hears %s", said)
	}
	k.nowhere()
}

func plain(x any) string { b, _ := json.Marshal(x); return string(b) }

// The old key goes only after a yes of a person for exactly that key, as it was shown.
func TestRevokingOnlyExactlyWhatWasShown(t *testing.T) {
	k := newKeyTest(t, false)
	k.plays(plays{speak.Change: {goodChange()}, speak.Revoke: {goodRevoke()}})
	k.asked("revoke it")
	k.must(wire.KeyStart, k.starting())
	c := k.until(wire.KeyRevokes)
	other, renamed := oldKey, oldKey
	other.Number, renamed.Name = "other", "another name"
	for name, yes := range map[string]any{"nothing": nil, "another number": other, "another name": renamed} {
		if code, text := k.says(wire.KeyRevoke, map[string]any{"yes": yes}); code != http.StatusBadRequest || text != errKeyOther.Error() {
			t.Errorf("%s: %d %s", name, code, text)
		}
	}
	if code, text := k.says(wire.KeyRevoke, map[string]any{"yes": c.Old, "n": c.N - 1}); code != http.StatusBadRequest || text != errKeyStale.Error() {
		t.Errorf("what was shown before: %d %s", code, text)
	}
	k.a.desks.on.Add(1) // a session uses the desktop, and could press it
	if code, _ := press(k.a, http.MethodPost, "/app/keychanges", map[string]any{"id": c.ID, "n": c.N, "do": wire.KeyRevoke, "yes": c.Old}); code != http.StatusForbidden {
		t.Errorf("a session at the desktop: %d", code)
	}
	if code, text := press(k.a, http.MethodGet, "/app/keychanges", nil); code != http.StatusForbidden || strings.Contains(text, oldName) {
		t.Errorf("a session at the desktop sees %d %s", code, text)
	}
	k.a.desks.on.Add(-1)
	// Another moment for the same yes.
	for _, do := range []string{wire.KeyPick, wire.KeyAgain, wire.KeyDrop, wire.KeyClear, wire.KeyLeave, wire.KeyForget, wire.KeyStart, wire.KeyStop, "x"} {
		if code, _ := k.says(do, map[string]any{"yes": c.Old}); code != http.StatusBadRequest {
			t.Errorf("%s: %d", do, code)
		}
	}
	if strings.Contains(k.said(), "task revoke") {
		t.Fatal("the keeper was asked to revoke")
	}
	k.must(wire.KeyRevoke, map[string]any{"yes": c.Old})
	if k.until(wire.KeyOver); strings.Count(k.said(), "task revoke card=cloudflare item="+managerAt) != 1 || !strings.Contains(k.said(), "yes="+plain(oldKey)) {
		t.Errorf("the keeper: %s", k.said())
	}
}

// What has to be typed counts only in the window of this computer, and there it goes to the
// keeper and nowhere else.
func TestKeysAreTypedInTheWindow(t *testing.T) {
	k := newKeyTest(t, true)
	k.plays(plays{speak.Change: {goodChange()}, speak.Revoke: {goodRevoke()}})
	from := wire.KeyWord{Do: wire.KeyStart, Card: "cloudflare", Vault: k.a.Config().Vaults[0].ID, Item: managerAt}
	k.a.passedKey(from) // from a phone, while each use needs the password
	if x := k.state(); x.Problem != errKeyWindow.Error() || len(x.Changes) > 0 {
		t.Errorf("%+v", x)
	}
	for name, more := range map[string]map[string]any{
		"no password":        {"password": ""},
		"another password":   {"password": vaultWord + "x"},
		"no manager key":     {"item": ""},
		"two manager keys":   {"manager": managerKey},
		"a key as the item":  {"item": managerKey},
		"an unknown service": {"card": "other"},
		"another vault":      {"vault": "other"},
		"an unknown field":   {"key": managerKey},
		"a new key there":    {"made": madeKey},
	} {
		body := k.starting()
		for name, x := range more {
			body[name] = x
		}
		code, text := k.says(wire.KeyStart, body)
		if code != http.StatusBadRequest || strings.Contains(text, managerKey) || strings.Contains(text, madeKey) {
			t.Errorf("%s: %d %s", name, code, text)
		}
	}
	if x := k.state(); len(x.Changes) > 0 || k.said() != "" {
		t.Fatalf("it began: %+v %s", x.Changes, k.said())
	}

	body := k.starting()
	delete(body, "item")
	body["manager"] = " " + managerKey + "\n"
	k.must(wire.KeyStart, body)
	c := k.until(wire.KeyRevokes)
	if !slices.Equal(c.Needs, []string{wire.NeedsPassword, wire.NeedsManager}) {
		t.Errorf("a yes needs %q", c.Needs)
	}
	k.a.passedKey(wire.KeyWord{ID: c.ID, N: c.N, Do: wire.KeyRevoke, Yes: c.Old})
	if x := k.now(); x.State != wire.KeyRevokes || x.Problem != errKeyWindow.Error() {
		t.Errorf("from a phone: %+v", x)
	}
	for _, more := range []map[string]any{{}, {"password": vaultWord}, {"manager": managerKey}} {
		more["yes"] = c.Old
		if code, text := k.says(wire.KeyRevoke, more); code != http.StatusBadRequest {
			t.Errorf("%v: %d %s", more, code, text)
		}
	}
	k.must(wire.KeyRevoke, map[string]any{"yes": c.Old, "password": vaultWord, "manager": managerKey})
	k.until(wire.KeyOver)
	if n := strings.Count(k.said(), "typed=true"); n != 2 {
		t.Errorf("the keeper: %s", k.said())
	}
	k.nowhere()
}

// Where agents may work directly, none does while the keeper is at work, and nothing is held
// for a question that waits.
func TestNobodyWorksDirectlyWhileAKeyChanges(t *testing.T) {
	times := quickKeys
	times.Near = usualKeyTimes.Near
	k := newKeyTest(t, true, times)
	working := func(d time.Duration) error { // as an agent that begins
		ctx, cancel := context.WithTimeout(t.Context(), d)
		defer cancel()
		leave, err := k.a.vaults.enter(ctx)
		if err == nil {
			leave()
		}
		return err
	}
	leave, err := k.a.vaults.enter(t.Context())
	ok(t, err)
	if code, text := k.says(wire.KeyStart, k.starting()); code != http.StatusBadRequest || text != errAtWork.Error() {
		t.Errorf("while one works directly: %d %s", code, text)
	}
	leave()

	which := asksAt(2, laiddown.WhichKey, speak.WhichKey, oldKey)
	fails := asksAt(6, laiddown.NewKeyFails, speak.NewKeyFails)
	k.plays(plays{
		speak.Change: {{aboutAt(1), stepAt(2), which}, append(goodChange()[:6], fails)},
		speak.Mend:   {{endsAt(laiddown.StillWorks, "", 4)}},
		speak.Revoke: {goodRevoke()},
	})
	k.asked("the key of the shop")
	k.must(wire.KeyStart, k.starting())
	k.until(wire.KeyWaits)
	if working(50*time.Millisecond) == nil {
		t.Error("an agent works directly while the keeper waits")
	}
	k.counts()
	k.later.Add(int64(times.Near)) // for that question it waited long enough
	ok(t, working(10*time.Second))
	if len(k.a.vaults.keepers.running()) > 0 {
		t.Error("an agent works directly before the keeper is gone")
	}
	eventually(t, "the question stays", func() bool { return len(k.now().Needs) > 0 })
	c := k.now()
	if c.State != wire.KeyWaits || len(c.Keys) != 1 || !slices.Equal(c.Needs, []string{wire.NeedsPassword}) {
		t.Fatalf("the question is %+v", c)
	}
	if code, _ := k.says(wire.KeyPick, map[string]any{"number": oldNumber}); code != http.StatusBadRequest {
		t.Errorf("without the password: %d", code)
	}
	k.must(wire.KeyPick, map[string]any{"number": oldNumber, "password": vaultWord})
	eventually(t, "the second question", func() bool { return k.now().Ask == laiddown.NewKeyFails })
	if !strings.Contains(k.said(), "which="+oldNumber) {
		t.Errorf("the second keeper does not hear which: %s", k.said())
	}
	k.counts()
	k.later.Add(int64(times.Near))
	ok(t, working(10*time.Second))
	eventually(t, "the question stays", func() bool { return len(k.a.vaults.keepers.running()) == 0 && len(k.now().Needs) > 0 })
	k.must(wire.KeyAgain, map[string]any{"password": vaultWord})
	c = k.until(wire.KeyRevokes)
	ok(t, working(10*time.Second)) // however long that takes
	k.must(wire.KeyRevoke, map[string]any{"yes": c.Old, "password": vaultWord})
	k.until(wire.KeyOver)
	if got, want := k.hears(), []string{"at work", laiddown.WhichKey.String(), laiddown.NewKeyFails.String(), laiddown.Revoked.String()}; !slices.Equal(got, want) {
		// A question that the thread did not hear before its answer is taken back.
		if len(got) > len(want) || got[0] != want[0] || got[len(got)-1] != want[len(want)-1] {
			t.Errorf("the thread hears %q", got)
		}
	}
	ok(t, working(10*time.Second))
}

// Over all its keepers a key change asks no more than two of the laid-down questions.
func TestNoThirdQuestion(t *testing.T) {
	k := newKeyTest(t, false)
	ask := asksAt(1, laiddown.NoVault, speak.VaultAway)
	k.plays(plays{speak.Change: {{aboutAt(1), ask, ask, ask, endsAt(laiddown.StillWorks, "", 7)}}})
	k.asked("the key of the shop")
	k.must(wire.KeyStart, k.starting())
	for range 2 {
		k.until(wire.KeyWaits)
		k.must(wire.KeyAgain, nil)
	}
	at1, _ := laiddown.StoppedAt(1)
	if c := k.until(wire.KeyOver); c.End != at1 {
		t.Errorf("%+v", c)
	}
	if got := k.hears(); len(got) != 2 { // only a person can answer these
		t.Errorf("the thread hears %q", got)
	}
}

func holding() act {
	x := asksAt(4, laiddown.NoVault, speak.VaultAway)
	x.Say.Holds = true
	return x
}

// The keeper with the only copy of a key ends only by a person.
func TestTheOnlyCopy(t *testing.T) {
	times := quickKeys
	times.Near = 50 * time.Millisecond
	k := newKeyTest(t, true, times)
	holds := append(goodChange()[:4], holding())
	k.plays(plays{speak.Change: {append(holds, goodChange()[4:]...), holds}, speak.Mend: {{endsAt(laiddown.NotReady, speak.KeyLost, 4)}}})
	k.asked("the key of the shop")
	k.must(wire.KeyStart, k.starting())
	if c := k.until(wire.KeyHolds); c.Loses != keeperLoses || c.Until != 0 {
		t.Errorf("%+v", c)
	}
	if code, _ := k.says(wire.KeyStop, nil); code != http.StatusBadRequest {
		t.Errorf("to stop it: %d", code)
	}
	k.a.stopKey(k.now().ID) // the thread
	k.longAgo()
	time.Sleep(500 * time.Millisecond) // for what would end it
	if c := k.now(); c.State != wire.KeyHolds || len(k.a.vaults.keepers.running()) != 1 {
		t.Fatalf("%+v", c)
	}
	if k.directly() {
		t.Error("an agent works directly beside it")
	}
	k.must(wire.KeyAgain, nil)
	k.until(wire.KeyRevokes)
	eventually(t, "agents go on", k.directly)
	k.must(wire.KeyKeep, nil)

	k.must(wire.KeyStart, func() map[string]any { x := k.starting(); x["id"], x["n"] = "", 0; return x }())
	k.until(wire.KeyHolds)
	k.must(wire.KeyDrop, nil)
	at4, _ := laiddown.StoppedAt(4)
	if c := k.until(wire.KeyOver); c.End != at4 || c.Why != speak.Dropped || c.Session != "" {
		t.Errorf("%+v", c)
	}
}

// directly says whether an agent can begin to work directly here now.
func (k *keyTest) directly() bool {
	ctx, cancel := context.WithTimeout(k.t.Context(), 300*time.Millisecond)
	defer cancel()
	leave, err := k.a.vaults.enter(ctx)
	if err == nil {
		leave()
	}
	return err == nil
}

// The thread that asked often begins a turn just when the question about revoking shows. A yes at
// that moment is kept until it is done, counts once, and only for the question that was shown.
func TestAYesWaitsForAnAgentAtWork(t *testing.T) {
	for how, kept := range map[string]time.Duration{"it is done": 10 * time.Second, "it goes on": 100 * time.Millisecond, "another question": 10 * time.Second} {
		times := quickKeys
		times.Kept = kept
		k := newKeyTest(t, true, times)
		k.plays(plays{speak.Change: {goodChange()}, speak.Revoke: {goodRevoke()}})
		k.asked("the key of the shop")
		k.must(wire.KeyStart, k.starting())
		c := k.until(wire.KeyRevokes)
		leave, err := k.a.vaults.enter(t.Context()) // the thread works
		ok(t, err)
		type answer struct {
			code int
			text string
		}
		yes, first := map[string]any{"id": c.ID, "n": c.N, "do": wire.KeyRevoke, "yes": c.Old, "password": vaultWord}, make(chan answer, 1)
		go func() {
			code, text := press(k.a, http.MethodPost, "/app/keychanges", yes)
			first <- answer{code, text}
		}()
		want := answer{http.StatusNoContent, ""}
		if how == "it goes on" {
			want = answer{http.StatusBadRequest, errAtWork.Error()}
		} else {
			eventually(t, "the yes is there", func() bool { return vaultsIn(t, k.a).Busy == "changing" })
			if code, text := press(k.a, http.MethodPost, "/app/keychanges", yes); code != http.StatusBadRequest || text != errKeyBusy.Error() {
				t.Errorf("%s: a second yes meanwhile: %d %s", how, code, text)
			}
			if x := k.now(); x.State != wire.KeyRevokes || x.N != c.N || len(first) > 0 {
				t.Errorf("%s: it does not wait: %+v", how, x)
			}
			if how == "another question" {
				ok(t, k.a.keys.set(c.ID, func(*keyChange) {}))
				want = answer{http.StatusBadRequest, errKeyStale.Error()}
			}
			leave()
		}
		if got := <-first; got != want {
			t.Errorf("%s: %+v", how, got)
		}
		leave()
		revoked := 0
		if how == "it is done" {
			revoked = 1
			if c := k.until(wire.KeyOver); c.End != laiddown.Revoked {
				t.Errorf("%s: %+v", how, c)
			}
		} else if x := k.now(); x.State != wire.KeyRevokes {
			t.Errorf("%s: the question is gone: %+v", how, x)
		}
		if n := strings.Count(k.said(), "task revoke"); n != revoked {
			t.Errorf("%s: %d times revoked\n%s", how, n, k.said())
		}
	}
}

// As long as a yes waits for an agent at work, the sign-in to the vault is not open beside that
// agent. A wrong password is told before the wait, and what changed meanwhile is told after it:
// then the question is still there, and nothing was done.
func TestNoVaultIsOpenWhileAYesWaits(t *testing.T) {
	const otherWord = "another made-up password"
	for how, want := range map[string]error{"nothing changes": nil, "another password": seal.ErrPassword, "the vault is removed": errVaultGone} {
		times := quickKeys
		times.Kept = time.Minute
		k := newKeyTest(t, true, times)
		k.plays(plays{speak.Change: {goodChange()}, speak.Revoke: {goodRevoke()}})
		k.asked("the key of the shop")
		k.must(wire.KeyStart, k.starting())
		c := k.until(wire.KeyRevokes)
		id := k.a.Config().Vaults[0].ID

		var mu sync.Mutex
		var all [][]byte
		k.a.vaults.opened = func(token []byte) {
			mu.Lock()
			defer mu.Unlock()
			all = append(all, token)
		}
		opened := func() (times int, still bool) {
			mu.Lock()
			defer mu.Unlock()
			return len(all), slices.ContainsFunc(all, func(token []byte) bool {
				return slices.ContainsFunc(token, func(b byte) bool { return b != 0 })
			})
		}
		leave, err := k.a.vaults.enter(t.Context()) // an agent works
		ok(t, err)

		type answer struct {
			code int
			text string
		}
		yes := func(word string) chan answer {
			got := make(chan answer, 1)
			go func() {
				code, text := press(k.a, http.MethodPost, "/app/keychanges", map[string]any{"id": c.ID, "n": c.N, "do": wire.KeyRevoke, "yes": c.Old, "password": word})
				got <- answer{code, text}
			}()
			return got
		}
		select {
		case got := <-yes("not the password"):
			if want := (answer{http.StatusBadRequest, seal.ErrPassword.Error()}); got != want {
				t.Errorf("%s: a wrong password: %+v", how, got)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s: a wrong password waits", how)
		}
		if n, _ := opened(); n != 0 {
			t.Errorf("%s: a wrong password opened it", how)
		}

		first := yes(vaultWord)
		eventually(t, "the yes is there", func() bool { return vaultsIn(t, k.a).Busy == "changing" })
		for range 10 { // over more than one look whether that agent is done
			if n, still := opened(); n != 1 || still {
				t.Errorf("%s: during the wait it was opened %d times, and is open: %v", how, n, still)
				break
			}
			time.Sleep(gateLook / 2)
		}
		if len(first) > 0 {
			t.Errorf("%s: it does not wait: %+v", how, <-first)
		}
		switch how {
		case "another password":
			locked, err := seal.LockWithPassword([]byte(goodToken), otherWord)
			ok(t, err)
			ok(t, k.a.noteVault(id, func(v *Vault) { v.Token = locked }))
		case "the vault is removed":
			ok(t, k.a.RemoveVault(id))
		}
		leave()
		got := <-first
		if want == nil {
			if got != (answer{http.StatusNoContent, ""}) {
				t.Errorf("%s: %+v", how, got)
			}
		} else {
			if got != (answer{http.StatusBadRequest, want.Error()}) {
				t.Errorf("%s: %+v", how, got)
			}
			if x := k.now(); x.State != wire.KeyRevokes || x.N != c.N || strings.Contains(k.said(), "task revoke") {
				t.Errorf("%s: the question is gone: %+v\n%s", how, x, k.said())
			}
			if !k.directly() {
				t.Errorf("%s: agents still wait", how)
			}
		}
		if how == "another password" { // and with that one it goes on
			if got := <-yes(otherWord); got != (answer{http.StatusNoContent, ""}) {
				t.Errorf("%s: %+v", how, got)
			}
		}
		if how != "the vault is removed" {
			if c := k.until(wire.KeyOver); c.End != laiddown.Revoked || strings.Count(k.said(), "task revoke") != 1 {
				t.Errorf("%s: %+v\n%s", how, c, k.said())
			}
		}
		eventually(t, "nothing is open", func() bool { _, still := opened(); return !still })
	}
}

// waitingYes is a yes that waits for an agent at work, and how it ends.
type waitingYes struct {
	k     *keyTest
	c     wire.KeyChange
	first chan error
	leave func()
}

// waitsFor gives the yes of a person while an agent works, and returns once it waits.
func (k *keyTest) waitsFor(do string, more wire.KeyWord, typed keyTyped) *waitingYes {
	k.t.Helper()
	x := &waitingYes{k: k, c: k.now(), first: make(chan error, 1)}
	leave, err := k.a.vaults.enter(k.t.Context())
	ok(k.t, err)
	x.leave = leave
	more.ID, more.N, more.Do = x.c.ID, x.c.N, do
	typed.here, typed.password = true, vaultWord
	go func() { x.first <- k.a.keyWord(more, typed) }()
	eventually(k.t, "the yes waits", func() bool { return vaultsIn(k.t, k.a).Busy == "changing" || len(x.first) > 0 })
	if len(x.first) > 0 {
		k.t.Fatalf("it does not wait: %v", <-x.first)
	}
	return x
}

// back says that the yes did not count, while that agent is still at work, and that no keeper
// with this task starts once it is done.
func (x *waitingYes) back(how, task string) {
	x.k.t.Helper()
	defer x.leave()
	tasks := strings.Count(x.k.said(), "task "+task)
	select {
	case err := <-x.first:
		if err != errKeyTaken {
			x.k.t.Errorf("%s: who said yes hears: %v", how, err)
		}
	case <-time.After(10 * time.Second):
		x.k.t.Errorf("%s: the yes still waits", how)
	}
	x.leave()
	time.Sleep(4 * gateLook) // for what would start one
	if len(x.k.a.vaults.keepers.running()) > 0 || strings.Count(x.k.said(), "task "+task) != tasks {
		x.k.t.Errorf("%s: a keeper starts all the same\n%s", how, x.k.said())
	}
	if !x.k.directly() {
		x.k.t.Errorf("%s: agents still wait", how)
	}
}

// While a yes waits for an agent at work, a person on another device and the thread that asked
// can take it back. That ends the wait at once, and no keeper starts.
func TestAYesThatWaitsIsTakenBack(t *testing.T) {
	times := quickKeys
	times.Kept, times.Near = time.Minute, usualKeyTimes.Near
	word := func(k *keyTest, c wire.KeyChange, do string) error { // from another device
		return k.a.keyWord(wire.KeyWord{ID: c.ID, N: c.N, Do: do}, keyTyped{})
	}
	start := func(k *keyTest) wire.KeyWord {
		return wire.KeyWord{Card: "cloudflare", Vault: k.a.Config().Vaults[0].ID, Item: managerAt, Which: oldName}
	}
	revokes := func(t *testing.T) (*keyTest, *waitingYes) {
		k := newKeyTest(t, true, times)
		k.plays(plays{speak.Change: {goodChange()}, speak.Revoke: {goodRevoke()}})
		k.asked("the key of the shop")
		k.must(wire.KeyStart, k.starting())
		return k, k.waitsFor(wire.KeyRevoke, wire.KeyWord{Yes: k.until(wire.KeyRevokes).Old}, keyTyped{})
	}

	t.Run("keep", func(t *testing.T) {
		k, x := revokes(t)
		if err := word(k, x.c, wire.KeyKeep); err != nil {
			t.Errorf("keep: %v", err)
		}
		x.back("keep", speak.Revoke)
		if c := k.now(); c.State != wire.KeyOver || c.End != laiddown.StillWorks {
			t.Errorf("%+v", c)
		}
	})
	t.Run("stop leaves the question about revoking", func(t *testing.T) {
		k, x := revokes(t)
		if err := word(k, x.c, wire.KeyStop); err != nil {
			t.Errorf("stop: %v", err)
		}
		x.back("stop", speak.Revoke)
		if c := k.now(); c.State != wire.KeyRevokes || c.N != x.c.N {
			t.Errorf("the question is another one: %+v", c)
		}
		// And a yes after that is a new one, which counts.
		k.must(wire.KeyRevoke, map[string]any{"yes": x.c.Old, "password": vaultWord})
		if c := k.until(wire.KeyOver); c.End != laiddown.Revoked {
			t.Errorf("%+v", c)
		}
	})
	t.Run("a thread stops no revoking", func(t *testing.T) {
		k, x := revokes(t)
		go k.a.stopKey(x.c.ID)
		time.Sleep(4 * gateLook)
		if len(x.first) > 0 {
			t.Errorf("the yes of a person ends: %v", <-x.first)
		}
		x.leave()
		if c := k.until(wire.KeyOver); c.End != laiddown.Revoked {
			t.Errorf("%+v", c)
		}
	})
	t.Run("keep that cannot be written down", func(t *testing.T) {
		k, x := revokes(t)
		k.fullDisk(true)
		if err := word(k, x.c, wire.KeyKeep); err != errKeyWrite {
			t.Errorf("keep: %v", err)
		}
		k.fullDisk(false)
		x.back("keep", speak.Revoke)
		if c := k.now(); c.State != wire.KeyRevokes || c.N != x.c.N {
			t.Errorf("the question is another one: %+v", c)
		}
	})
	t.Run("what is no taking back", func(t *testing.T) {
		k, x := revokes(t)
		old := x.c
		old.N--
		if err := word(k, old, wire.KeyKeep); err != errKeyStale {
			t.Errorf("keep of an older question: %v", err)
		}
		if err := word(k, x.c, wire.KeyRefuse); err != errKeyStale {
			t.Errorf("refuse: %v", err)
		}
		if err := word(k, x.c, wire.KeyLeave); err != errKeyBusy {
			t.Errorf("another word: %v", err)
		}
		k.asked("another key")
		if err := word(k, k.now(), wire.KeyRefuse); err != errKeyBusy {
			t.Errorf("a word about another one: %v", err)
		}
		x.leave()
		if err := <-x.first; err != nil {
			t.Errorf("the yes: %v", err)
		}
	})
	for _, how := range []string{wire.KeyRefuse, wire.KeyStop, "the thread"} {
		t.Run("start, and "+how, func(t *testing.T) {
			k := newKeyTest(t, true, times)
			k.plays(plays{speak.Change: {goodChange()}})
			k.asked("the key of the shop")
			x := k.waitsFor(wire.KeyStart, start(k), keyTyped{})
			if how == "the thread" {
				go k.a.stopKey(x.c.ID)
			} else if err := word(k, x.c, how); err != nil {
				t.Errorf("%s: %v", how, err)
			}
			x.back(how, speak.Change)
			if c := k.until(wire.KeyOver); c.End != laiddown.DidNotStart || !slices.Equal(k.hears(), []string{laiddown.DidNotStart.String()}) {
				t.Errorf("%+v, %q", c, k.hears())
			}
		})
	}
	for _, how := range []string{wire.KeyStop, "the thread"} {
		t.Run("an answer, and "+how, func(t *testing.T) {
			k := newKeyTest(t, true, times)
			k.plays(plays{speak.Change: {{aboutAt(1), stepAt(2), asksAt(2, laiddown.WhichKey, speak.WhichKey, oldKey)}, goodChange()}})
			k.asked("the key of the shop")
			k.must(wire.KeyStart, k.starting())
			k.until(wire.KeyWaits)
			k.counts()
			k.later.Add(int64(times.Near)) // so its keeper goes, and the question stays
			eventually(t, "the question stays", func() bool { return len(k.a.vaults.keepers.running()) == 0 && len(k.now().Needs) > 0 })
			x := k.waitsFor(wire.KeyPick, wire.KeyWord{Number: oldNumber}, keyTyped{})
			if how == "the thread" {
				go k.a.stopKey(x.c.ID)
			} else if err := word(k, x.c, how); err != nil {
				t.Errorf("%s: %v", how, err)
			}
			x.back(how, speak.Change)
			at2, _ := laiddown.StoppedAt(2)
			if c := k.until(wire.KeyOver); c.End != at2 || c.Why != speak.Stopped {
				t.Errorf("%+v", c)
			}
		})
	}
}

// A word that takes a yes back can come at the last moment: once the wait is over and before the
// keeper starts, or just after that. Who hears that it is taken back can be sure of it.
func TestAYesIsTakenBackAsTheKeeperStarts(t *testing.T) {
	ready := func(t *testing.T, p plays) (*keyTest, wire.KeyWord) {
		k := newKeyTest(t, true)
		k.plays(p)
		k.asked("the key of the shop")
		k.must(wire.KeyStart, k.starting())
		c := k.until(wire.KeyRevokes)
		return k, wire.KeyWord{ID: c.ID, N: c.N, Do: wire.KeyRevoke, Yes: c.Old}
	}
	here := keyTyped{here: true, password: vaultWord}

	for _, do := range []string{wire.KeyKeep, wire.KeyStop} {
		t.Run(do+" before it", func(t *testing.T) {
			k, yes := ready(t, plays{speak.Change: {goodChange()}, speak.Revoke: {goodRevoke()}})
			var opens int
			var back error
			k.a.vaults.opened = func([]byte) { // the second time nobody is at work any more
				if opens++; opens == 2 {
					back = k.a.keyWord(wire.KeyWord{ID: yes.ID, N: yes.N, Do: do}, keyTyped{})
				}
			}
			err := k.a.keyWord(yes, here)
			if opens != 2 || back != nil || err != errKeyTaken {
				t.Errorf("opened %d times; who takes it back hears %v, and who said yes %v", opens, back, err)
			}
			time.Sleep(4 * gateLook)
			if strings.Contains(k.said(), "task revoke") || !k.directly() {
				t.Errorf("a keeper starts all the same\n%s", k.said())
			}
		})
	}

	// The first keeper of that yes clears up, and hears no stop. So the second may not start.
	t.Run("stop while it clears up first", func(t *testing.T) {
		clears := asksAt(6, laiddown.NoVault, speak.VaultAway) // it stands still here
		k, yes := ready(t, plays{speak.Change: {append(goodChange()[:len(goodChange())-1], withLeft(endsAt(laiddown.StillWorks, "", 7)))},
			speak.Mend: {{clears, endsAt(laiddown.StillWorks, "", 7)}}, speak.Revoke: {goodRevoke()}})
		ok(t, k.a.keyWord(yes, here))
		c := k.until(wire.KeyWaits)
		ok(t, k.a.keyWord(wire.KeyWord{ID: c.ID, N: c.N, Do: wire.KeyStop}, keyTyped{}))
		if c := k.until(wire.KeyRevokes); strings.Contains(k.said(), "task revoke") {
			t.Errorf("%+v\n%s", c, k.said())
		}
	})

	// The keeper is there. Either it hears the stop in time, or who says it hears that it is late.
	t.Run("stop just after it", func(t *testing.T) {
		k, yes := ready(t, plays{speak.Change: {goodChange()}, speak.Revoke: {goodRevoke()}})
		for i := range 12 {
			ok(t, k.a.keyWord(yes, here))
			time.Sleep(time.Duration(i) * 10 * time.Millisecond)
			stop := k.a.keyWord(wire.KeyWord{ID: yes.ID, N: yes.N, Do: wire.KeyStop}, keyTyped{})
			eventually(t, "it ends", func() bool { s := k.now().State; return s == wire.KeyRevokes || s == wire.KeyOver })
			c := k.now()
			if revoked := c.End == laiddown.Revoked; revoked != (stop != nil) {
				t.Fatalf("%d: who stops it hears %v, and it is %+v\n%s", i, stop, c, k.said())
			}
			if c.State == wire.KeyOver {
				return
			}
			yes.N, yes.Yes = c.N, c.Old
			eventually(t, "its keeper is gone", func() bool { return k.directly() })
		}
	})
}

// A yes that cannot be written down did not begin anything, so the next one does not wait for it.
func TestAYesAfterOneThatCouldNotBeWritten(t *testing.T) {
	k := newKeyTest(t, true)
	k.plays(plays{speak.Change: {goodChange()}, speak.Revoke: {goodRevoke()}})
	k.asked("the key of the shop")
	k.fullDisk(true)
	if code, text := k.says(wire.KeyStart, k.starting()); code != http.StatusBadRequest || text != errKeyWrite.Error() {
		t.Errorf("%d %s", code, text)
	}
	if c := k.now(); c.State != wire.KeyAsked || !k.directly() {
		t.Errorf("something began: %+v", c)
	}
	k.fullDisk(false)
	k.must(wire.KeyStart, k.starting())
	c := k.until(wire.KeyRevokes)
	yes := map[string]any{"yes": c.Old, "password": vaultWord}
	k.fullDisk(true)
	if code, text := k.says(wire.KeyRevoke, yes); code != http.StatusBadRequest || text != errKeyWrite.Error() {
		t.Errorf("%d %s", code, text)
	}
	k.fullDisk(false)
	k.must(wire.KeyRevoke, yes)
	if c := k.until(wire.KeyOver); c.End != laiddown.Revoked || strings.Count(k.said(), "task revoke") != 1 {
		t.Errorf("%+v\n%s", c, k.said())
	}
}

// However a keeper goes that did not say its end, the next one needs the password again, and
// nobody who works directly.
func TestEndingALiveKeeperStartsNoOther(t *testing.T) {
	for _, how := range []string{"a person ends it", "it crashes"} {
		k := newKeyTest(t, true)
		holds := append(goodChange()[:4], holding())
		if how == "it crashes" {
			holds = append(holds, act{Crash: true})
		}
		k.plays(plays{speak.Change: {holds}, speak.Mend: {{endsAt(laiddown.NotReady, speak.KeyLost, 4)}}})
		k.asked("the key of the shop")
		body := k.starting()
		delete(body, "item")
		body["manager"] = managerKey
		k.must(wire.KeyStart, body)
		k.until(wire.KeyHolds)
		if how == "it crashes" {
			k.must(wire.KeyAgain, nil)
		} else {
			run := k.a.vaults.keepers.running()[0]
			if code, text := press(k.a, http.MethodPost, "/app/keepers/"+run.ID+"/end", nil); code != http.StatusNoContent {
				t.Fatalf("%d %s", code, text)
			}
		}
		eventually(t, how+", and it waits", func() bool { c := k.now(); return c.State == wire.KeyClears || c.State == wire.KeyOver })
		leave, err := k.a.vaults.enter(t.Context()) // an agent begins
		ok(t, err)
		time.Sleep(200 * time.Millisecond) // for what would start one
		if c := k.now(); c.State != wire.KeyClears || !slices.Equal(c.Needs, []string{wire.NeedsPassword}) || strings.Contains(k.said(), "task mend") {
			t.Errorf("%s: %+v\n%s", how, c, k.said())
		}
		if code, _ := k.says(wire.KeyClear, nil); code != http.StatusBadRequest {
			t.Errorf("%s: without the password: %d", how, code)
		}
		if code, text := k.says(wire.KeyClear, map[string]any{"password": vaultWord}); code != http.StatusBadRequest || text != errAtWork.Error() {
			t.Errorf("%s: while an agent works: %d %s", how, code, text)
		}
		leave()
		k.must(wire.KeyClear, map[string]any{"password": vaultWord})
		if c := k.until(wire.KeyOver); c.End != laiddown.NotReady || strings.Count(k.said(), "task mend") != 1 {
			t.Errorf("%s: %+v\n%s", how, c, k.said())
		}
		k.nowhere()
	}
}

// As long as a keeper lives nobody works directly here, also days later and in the next app.
func TestNobodyWorksDirectlyBesideTheOnlyCopy(t *testing.T) {
	k := newKeyTest(t, true)
	k.plays(plays{speak.Change: {append(goodChange()[:4], holding())}, speak.Mend: {{endsAt(laiddown.NotReady, speak.KeyLost, 4)}}})
	ok(t, os.WriteFile(filepath.Join(k.dir, holdFile), nil, 0o600))
	k.asked("the key of the shop")
	k.must(wire.KeyStart, k.starting())
	k.until(wire.KeyHolds)
	usual := usualKeyTimes.Near + time.Minute
	k.a.keys.mu.Lock()
	k.a.keys.times.Near = usualKeyTimes.Near
	k.a.keys.mu.Unlock()
	for _, after := range []time.Duration{0, usual, 72 * time.Hour} {
		k.later.Store(int64(after))
		time.Sleep(100 * time.Millisecond) // some looks at the clock
		if k.directly() || k.now().State != wire.KeyHolds {
			t.Errorf("an agent works directly after %s", after)
		}
	}
	k.restart(func() {
		// Before the next app does anything, and also while it runs.
		next, err := Open(k.a.opt)
		ok(t, err)
		defer next.outbox.file.Close()
		if (&keyTest{t: t, a: next}).directly() {
			t.Error("the first agent of the next app is faster")
		}
	})
	k.until(wire.KeyAlone)
	k.later.Add(int64(usual))
	time.Sleep(100 * time.Millisecond)
	if k.directly() {
		t.Error("an agent works directly after a restart")
	}
	if n := len(k.a.vaults.keepers.running()); n != 1 {
		t.Fatalf("%d keepers", n)
	}
	if c := k.now(); c.Shuts != keyShuts || c.Loses != keeperLoses {
		t.Errorf("the person sees %+v", c)
	}
	k.must(wire.KeyDrop, nil) // a person can still end it
	eventually(t, "agents go on", k.directly)
	if c := k.now(); c.Shuts != "" {
		t.Errorf("after that the person sees %+v", c)
	}
}

// If agents may work directly only since the keeper began, the next one needs the password too.
func TestDirectWorkThatIsSwitchedOnMeanwhile(t *testing.T) {
	k := newKeyTest(t, false)
	at4, _ := laiddown.StoppedAt(4)
	hold := asksAt(1, laiddown.NoVault, speak.VaultAway)
	k.plays(plays{speak.Change: {append(goodChange()[:4], withLeft(endsAt(laiddown.StillWorks, "", 4)))}, speak.Mend: {{aboutAt(1), hold, endsAt(at4, "", 4)}}, speak.Revoke: {goodRevoke()}})
	k.asked("the key of the shop")
	k.must(wire.KeyStart, k.starting())
	k.must(wire.KeyRevoke, map[string]any{"yes": k.until(wire.KeyRevokes).Old}) // which first clears up
	k.until(wire.KeyWaits)
	mode(t, k.a, wire.ModeAsk)
	k.must(wire.KeyAgain, nil)
	c := k.until(wire.KeyClears)
	if !slices.Equal(c.Needs, []string{wire.NeedsVault, wire.NeedsPassword}) || strings.Contains(k.said(), "task revoke") {
		t.Errorf("%+v\n%s", c, k.said())
	}
}

// A command that another session sends here waits too, but not for ever, and says why.
func TestACommandBesideTheOnlyCopy(t *testing.T) {
	was := farGate
	farGate = 100 * time.Millisecond
	t.Cleanup(func() { farGate = was })
	k := newKeyTest(t, true)
	mode(t, k.a, wire.ModeAuto)
	k.a.keep(func(c *Config) { c.Far, c.Chosen = true, true })
	k.plays(plays{speak.Change: {append(goodChange()[:4], holding())}})
	x := &far{Far: wire.Far{ID: "x", Session: "elsewhere", Do: wire.FarRun, Command: "echo it-ran", Path: k.home, Free: true}}
	if text, err := k.a.farRun(t.Context(), x); err != nil || !strings.Contains(text, "it-ran") {
		t.Fatalf("before: %q %v", text, err)
	}
	k.must(wire.KeyStart, k.starting())
	k.until(wire.KeyHolds)
	if text, err := k.a.farRun(t.Context(), x); err != errGate || text != "" {
		t.Errorf("%q %v", text, err)
	}
	k.must(wire.KeyDrop, nil)
	k.until(wire.KeyOver)
	if text, err := k.a.farRun(t.Context(), x); err != nil || !strings.Contains(text, "it-ran") {
		t.Errorf("after: %q %v", text, err)
	}
}

// A real session, with its message, beside a keeper with the only copy: more than ten minutes
// later, and after a start of the app.
func TestAMessageBesideTheOnlyCopy(t *testing.T) {
	wire.OpenKeyChanges(t)
	was := gateSilent
	gateSilent = 50 * time.Millisecond
	t.Cleanup(func() { gateSilent = was })
	x := &keyTest{t: t, later: &atomic.Int64{}}
	var run func(context.Context) (string, func(), error)
	k := newKeeper(t, func(k *keeper) {
		k.before = func(a *App) {
			if run == nil {
				x.dir = withVaults(t, a)
				run = a.vaults.run
			}
			a.vaults.run, a.keys.times, a.keys.now = run, quickKeys, x.clock
			a.keys.times.Near = usualKeyTimes.Near
		}
	})
	x.a, x.home = k.app, k.dir
	k.begin("hello")
	eventually(t, "a turn is done", func() bool { return k.count(wire.Done) == 1 }) // no key changes beside an agent at work
	eventually(t, "the vault is there", func() bool { code, _ := addVault(k.app, goodToken, vaultWord); return code == http.StatusNoContent })
	x.plays(plays{speak.Change: {append(goodChange()[:4], holding())}, speak.Mend: {{endsAt(laiddown.NotReady, speak.KeyLost, 4)}}})
	hold := filepath.Join(x.dir, holdFile)
	ok(t, os.WriteFile(hold, nil, 0o600))
	t.Cleanup(func() { os.Remove(hold) })
	x.must(wire.KeyStart, x.starting())
	x.until(wire.KeyHolds)
	told := func(ok bool) (n int) {
		for _, ev := range k.events(k.phone, k.id) {
			if ev.Kind == wire.Tool && ev.Text == gateWaits && strings.HasPrefix(ev.Detail, gateWhy) && !ok || ev.Kind == wire.Result && ev.Text == gateOver && ok {
				n++
			}
		}
		return n
	}
	k.say("the first")
	eventually(t, "the conversation says why it waits", func() bool { return told(false) == 1 })
	x.later.Add(int64(usualKeyTimes.Near + time.Minute))
	time.Sleep(200 * time.Millisecond)
	if n := k.times("the first"); n > 0 {
		t.Error("an agent began beside the only copy")
	}

	k.stopApp()
	k.boot()
	x.a = k.app
	x.until(wire.KeyAlone)
	x.later.Add(int64(usualKeyTimes.Near + time.Minute))
	eventually(t, "it says so again", func() bool { return told(false) == 2 })
	time.Sleep(200 * time.Millisecond)
	if n := k.times("the first"); n > 0 {
		t.Error("an agent began beside the only copy after a start")
	}
	x.must(wire.KeyDrop, nil)
	eventually(t, "the agent has the message", func() bool { return k.times("the first") == 1 })
	eventually(t, "the conversation says that too", func() bool { return told(true) == 1 })
	for _, s := range []string{managerKey, oldName, oldNumber, newNumber, newKeyName} {
		if strings.Contains(plain(k.events(k.phone, k.id)), s) {
			t.Errorf("the conversation has %q", s)
		}
	}
}

// The app is gone while a keeper has the only copy: that one goes on, and the next app sees it.
func TestAKeyChangeAfterARestart(t *testing.T) {
	k := newKeyTest(t, false)
	holds := append(goodChange()[:4], holding())
	k.plays(plays{speak.Change: {append(holds, goodChange()[4:]...)}, speak.Mend: {{endsAt(laiddown.StillWorks, "", 4)}, {withLeft(endsAt(laiddown.NotReady, speak.NoManager, 4))}, {endsAt(laiddown.NotReady, speak.KeyLost, 4)}}})
	hold := filepath.Join(k.dir, holdFile)
	ok(t, os.WriteFile(hold, nil, 0o600))
	k.asked("the key of the shop")
	k.must(wire.KeyStart, k.starting())
	k.until(wire.KeyHolds)
	k.restart()
	if c := k.until(wire.KeyAlone); c.Loses != keeperLoses {
		t.Errorf("%+v", c)
	}
	k.nowhere()
	if code, text := k.says(wire.KeyStart, func() map[string]any { x := k.starting(); x["id"], x["n"] = "", 0; return x }()); code != http.StatusBadRequest || text != errKeyFirst.Error() {
		t.Errorf("another one meanwhile: %d %s", code, text)
	}
	time.Sleep(100 * time.Millisecond)
	if strings.Contains(k.said(), "task mend") {
		t.Error("it mends beside a keeper that is still busy")
	}
	ok(t, os.Remove(hold))
	c := k.until(wire.KeyRevokes)
	k.restart() // and the question stays
	if x := k.now(); x.State != wire.KeyRevokes || x.Old == nil || *x.Old != oldKey || x.Since != c.Since {
		t.Errorf("after one more start: %+v", x)
	}
	k.must(wire.KeyKeep, nil)

	// A person ends one that never comes further. The manager key was typed, so nothing has it.
	ok(t, os.WriteFile(hold, nil, 0o600))
	body := k.starting()
	delete(body, "item")
	body["manager"], body["id"], body["n"] = managerKey, "", 0
	k.must(wire.KeyStart, body)
	k.until(wire.KeyHolds)
	k.restart()
	k.until(wire.KeyAlone)
	k.must(wire.KeyDrop, nil)
	eventually(t, "it needs the manager key", func() bool { return slices.Equal(k.now().Needs, []string{wire.NeedsManager}) })
	if c := k.now(); c.State != wire.KeyClears || !c.Left || c.Name != newKeyName {
		t.Errorf("%+v", c)
	}
	if code, _ := k.says(wire.KeyClear, nil); code != http.StatusBadRequest {
		t.Errorf("without it: %d", code)
	}
	k.must(wire.KeyClear, map[string]any{"manager": managerKey})
	if c := k.until(wire.KeyOver); c.End != laiddown.NotReady || c.Left {
		t.Errorf("%+v", c)
	}
	k.nowhere()
}

// A person who does not want to clear up keeps the line with what is left.
func TestLeavingWhatIsLeft(t *testing.T) {
	times := quickKeys
	times.Again = 300 * time.Millisecond
	k := newKeyTest(t, false, times)
	at4, _ := laiddown.StoppedAt(4)
	k.plays(plays{speak.Change: {append(goodChange()[:4], withLeft(endsAt(at4, speak.Dropped, 4)))}, speak.Mend: {{withLeft(endsAt(laiddown.NotReady, speak.ServiceAway, 4))}}})
	k.asked("the key of the shop")
	k.must(wire.KeyStart, k.starting())
	eventually(t, "it tries to clear up more than once", func() bool { return strings.Count(k.said(), "task mend") > 1 })
	if got := k.hears(); !slices.Equal(got, []string{"at work", at4.String()}) {
		t.Errorf("the thread hears %q", got)
	}
	eventually(t, "it can be left", func() bool { code, _ := k.says(wire.KeyLeave, nil); return code == http.StatusNoContent })
	if c := k.until(wire.KeyOver); !c.Left || c.Name != newKeyName || c.New != newNumber || c.End != at4 {
		t.Errorf("%+v", c)
	}
	k.restart()
	if c := k.now(); c.Name != newKeyName {
		t.Errorf("after a restart: %+v", c)
	}
	k.nowhere()
}

// Where only a person can make keys, they give the new one, and the old one if it has to be
// seen to go.
func TestAKeyMadeByHand(t *testing.T) {
	k := newKeyTest(t, false)
	stays := act{Say: speak.Say{Say: speak.Ask, Step: 8, Why: speak.OldKeyStays}}
	hand := func(x act) act {
		if x.Say.Note != nil {
			n := *x.Say.Note
			n.Old, n.New, x.Say.Note = speak.Key{}, "", &n
		}
		return x
	}
	change := []act{hand(aboutAt(1)), hand(aboutAt(4)), hand(aboutAt(7)), hand(endsAt(laiddown.NotChecked, "", 7))}
	k.plays(plays{speak.Change: {change}, speak.Revoke: {{hand(aboutAt(8)), stays, hand(endsAt(laiddown.Revoked, "", 8))}, {hand(aboutAt(8)), hand(endsAt(laiddown.NotChecked, "", 8))}}})
	for i, old := range []string{oldSecret, ""} {
		body := k.starting()
		body["card"], body["id"], body["n"] = "anthropic", "", 0
		delete(body, "item")
		if code, _ := press(k.a, http.MethodPost, "/app/keychanges", body); code != http.StatusBadRequest {
			t.Errorf("without the new key: %d", code)
		}
		body["made"], body["do"] = madeKey, wire.KeyStart
		if code, text := press(k.a, http.MethodPost, "/app/keychanges", body); code != http.StatusNoContent {
			t.Fatalf("%d %s", code, text)
		}
		eventually(t, "it began", func() bool { return len(k.state().Changes) == i+1 })
		if c := k.until(wire.KeyRevokes); c.Old != nil || len(c.Needs) > 0 {
			t.Errorf("%+v", c)
		}
		k.must(wire.KeyRevoke, map[string]any{"old": old})
		end := laiddown.NotChecked
		if old != "" {
			end = laiddown.Revoked
			if c := k.until(wire.KeyWaits); c.Why != speak.OldKeyStays || c.Ask != 0 {
				t.Errorf("%+v", c)
			}
			k.must(wire.KeyAgain, nil)
		}
		if c := k.until(wire.KeyOver); c.End != end {
			t.Errorf("%+v", c)
		}
	}
	if said := k.said(); strings.Count(said, "made=true") != 2 || strings.Count(said, "old=true") != 1 {
		t.Errorf("the keeper: %s", said)
	}
	k.nowhere()
}

// An update waits until the keeper rests, and as long as it goes on no key change begins.
func TestAnUpdateAndAKeyChange(t *testing.T) {
	k := newKeyTest(t, false)
	k.plays(plays{speak.Change: {append([]act{aboutAt(1), asksAt(1, laiddown.NoVault, speak.VaultAway)}, goodChange()[1:]...)}})
	k.a.update.close()
	if code, text := k.says(wire.KeyStart, k.starting()); code != http.StatusBadRequest || text != errKeyUpdate.Error() {
		t.Errorf("during an update: %d %s", code, text)
	}
	k.a.update.reopen()
	waits := func() (n int) {
		for _, x := range k.a.waitsFor() {
			if x.Text == keyStepText && x.Session == "" {
				n++
			}
		}
		return n
	}
	k.must(wire.KeyStart, k.starting())
	k.until(wire.KeyWaits)
	k.a.update.close()
	defer k.a.update.reopen()
	if waits() != 1 {
		t.Errorf("the update waits for %+v", k.a.waitsFor())
	}
	k.must(wire.KeyAgain, nil)
	k.until(wire.KeyRevokes)
	eventually(t, "the update goes on", func() bool { return waits() == 0 })
}

func TestWhereAnItemIs(t *testing.T) {
	link := "https://start.1password.com/open/i?a=AAAA&v=aaaaaaaaaaaaaaaaaaaaaaaaaa&i=cccccccccccccccccccccccccc&h=example.1password.com"
	for text, want := range map[string]string{"": "", managerAt: managerAt, " " + link + "\n": managerAt} {
		if got, err := itemOf(text); got != want || err != nil {
			t.Errorf("%q: %q %v", text, got, err)
		}
	}
	for _, text := range []string{managerKey, "op://Managers/key/password", "aaaaaaaaaaaaaaaaaaaaaaaaaa", managerAt + "/x", "https://example.com/" + managerKey} {
		if got, err := itemOf(text); got != "" || err != errKeyItem {
			t.Errorf("%q: %q %v", text, got, err)
		}
	}
}

// From the question of a thread to the revoked key, with the real server between them.
func TestAThreadAsksForAKeyChange(t *testing.T) {
	wire.OpenKeyChanges(t)
	x := &keyTest{t: t}
	k := newKeeper(t, func(k *keeper) {
		k.before = func(a *App) {
			x.dir = withVaults(t, a)
			a.keys.times = quickKeys
			a.keys.times.Near = time.Second
		}
	})
	x.a, x.home = k.app, k.dir
	k.begin("hello") // a session that leads nobody
	pc := ""
	for _, d := range k.srv.Devices() {
		if d.Computer {
			pc = d.ID
		}
	}
	var made struct{ ID string }
	if code, text := k.do(k.phone, "POST", "/api/sessions", map[string]string{"computer": pc, "folder": filepath.Join(k.dir, "work"), "account": "c", "place": wire.Direct, "role": wire.Coordinator, "text": "hello (waits)"}, &made); code != http.StatusOK {
		t.Fatalf("%d %s", code, text)
	}
	boss := made.ID
	// Only a session at work can ask something, and only one that rests lets a vault be used.
	busy := func() { eventually(t, "it is at work", func() bool { return k.app.atWork(boss) }) }
	rests := func() {
		ok(t, os.WriteFile(filepath.Join(k.dir, "heard.goes"), nil, 0o600))
		eventually(t, "it rests", func() bool { return len(k.app.working()) == 0 })
	}
	busy()
	rests()
	eventually(t, "the vault is there", func() bool { code, _ := addVault(k.app, goodToken, vaultWord); return code == http.StatusNoContent })
	asks := func(session, do, text string) (string, bool) {
		return k.app.supervise(session, keyTool.Name, []byte(plain(map[string]string{"do": do, "text": text})))
	}
	phone := func() (c wire.KeyChange, computer string) {
		var got struct{ Computers map[string]wire.KeyState }
		if code, text := k.do(k.phone, "GET", "/api/keychanges", nil, &got); code != http.StatusOK || strings.Contains(text, goodToken) || strings.Contains(text, managerKey) {
			t.Fatalf("%d %s", code, text)
		}
		for id, state := range got.Computers {
			if n := len(state.Changes); n > 0 {
				c, computer = state.Changes[n-1], id
			}
		}
		return c, computer
	}
	sees := func(state string) (c wire.KeyChange) {
		t.Helper()
		eventually(t, "the phone sees "+state, func() bool { c, _ = phone(); return c.State == state })
		return c
	}
	hears := func() (out []string) {
		for _, ev := range k.events(k.phone, boss) {
			if _, text, ok := strings.Cut(ev.Text, "This is about the key change that you asked for.\n"); ok {
				text, _, _ = strings.Cut(strings.TrimPrefix(text, "Question: "), "\nIf you know")
				out = append(out, text)
			}
		}
		return out
	}

	again := func() {
		t.Helper()
		if code, why := k.do(k.phone, "POST", "/api/sessions/"+boss+"/messages", map[string]string{"text": "go on (waits)"}, nil); code != http.StatusNoContent {
			t.Fatal(code, why)
		}
		busy()
	}
	again()
	if len(k.app.keyTools("")) != 0 || len(k.app.keyTools(wire.Lead)) != 1 || len(k.app.keyTools(wire.Coordinator)) != 1 {
		t.Error("another session is offered the tool")
	}
	if text, good := asks(k.id, "ask", "the key of the shop"); good {
		t.Errorf("a session that leads nobody: %s", text)
	}
	for _, text := range []string{"", strings.Repeat("é", wire.MostHint+1)} {
		if got, good := asks(boss, "ask", text); good {
			t.Errorf("%d characters: %s", len(text), got)
		}
	}
	if c, _ := phone(); c.ID != "" {
		t.Fatalf("there is one: %+v", c)
	}
	most := strings.Repeat("é", wire.MostHint)
	if text, good := asks(boss, "ask", most); !good || text != keyAskedText {
		t.Fatalf("%v %s", good, text)
	}
	if text, good := asks(boss, "ask", "one more"); good || text != keyOpenText {
		t.Errorf("a second one: %v %s", good, text)
	}
	if c := sees(wire.KeyAsked); c.About != most || c.Session != boss {
		t.Errorf("the phone sees %+v", c)
	}

	which := asksAt(2, laiddown.WhichKey, speak.WhichKey, oldKey, speak.Key{Number: "other", Name: otherName})
	x.plays(plays{speak.Change: {{aboutAt(1), stepAt(2), which}, goodChange()}, speak.Revoke: {goodRevoke()}})
	rests()
	c, computer := phone()
	start := wire.KeyWord{ID: c.ID, N: c.N, Computer: computer, Do: wire.KeyStart, Card: "cloudflare", Vault: k.app.Config().Vaults[0].ID, Item: managerAt}
	if code, text := k.do(k.phone, "POST", "/api/keychanges", start, nil); code != http.StatusAccepted {
		t.Fatalf("%d %s", code, text)
	}
	eventually(t, "the phone sees why not", func() bool { c, _ := phone(); return c.Problem == errKeyWindow.Error() })
	eventually(t, "it begins", func() bool { code, _ := x.says(wire.KeyStart, x.starting()); return code == http.StatusNoContent })
	if c := sees(wire.KeyWaits); len(c.Keys) != 2 || c.Keys[0].Name != oldName {
		t.Errorf("the phone sees %+v", c)
	}
	k.open() // the server starts again, and knows nothing of it
	sees(wire.KeyWaits)
	eventually(t, "the thread hears the question", func() bool { return len(hears()) == 2 })
	eventually(t, "nothing is held for the question", func() bool { return len(k.app.vaults.keepers.running()) == 0 })
	again()
	for range 2 { // also when nothing is open any more, and it hears nothing by that
		if text, good := asks(boss, "hint", "the one of the shop"); !good || text != keyHintText {
			t.Errorf("a hint: %v %s", good, text)
		}
	}
	eventually(t, "the phone sees the hint", func() bool { c, _ := phone(); return c.Hint == "the one of the shop" })
	rests()
	eventually(t, "it goes on", func() bool {
		code, _ := x.says(wire.KeyPick, map[string]any{"number": oldNumber, "password": vaultWord})
		return code == http.StatusNoContent
	})
	c = sees(wire.KeyRevokes)
	if c.Old == nil || *c.Old != oldKey {
		t.Errorf("the phone sees %+v", c)
	}
	again()
	if text, good := asks(boss, "stop", ""); !good || text != keyStopText {
		t.Errorf("stop: %v %s", good, text)
	}
	if text, good := asks(boss, "hint", "revoke it"); !good || text != keyHintText {
		t.Errorf("a hint: %v %s", good, text)
	}
	rests()
	x.nowhere()
	eventually(t, "it is revoked", func() bool {
		code, _ := x.says(wire.KeyRevoke, map[string]any{"yes": c.Old, "password": vaultWord})
		return code == http.StatusNoContent
	})
	sees(wire.KeyOver)
	want := []string{"at work", laiddown.WhichKey.String(), laiddown.Revoked.String()}
	eventually(t, "the thread hears the end", func() bool { return len(hears()) == 3 })
	if got := hears(); !slices.Equal(got, want) {
		t.Errorf("the thread hears %q", got)
	}
	secrets := []string{managerKey, madeKey, oldSecret, oldName, otherName, oldNumber, newNumber, newKeyName, goodToken, vaultWord}
	nowhere(t, k.dir, secrets...)
	nowhere(t, k.network.dir, secrets...)
	_, status := press(k.app, http.MethodGet, "/app/status", nil)
	for _, s := range secrets {
		if strings.Contains(plain(k.events(k.phone, boss)), s) || strings.Contains(status, s) || slices.ContainsFunc(k.heard(), func(h string) bool { return strings.Contains(h, s) }) {
			t.Errorf("%q is told", s)
		}
	}
}

// An older server knows nothing of this and refuses the word.
func TestAnOlderServerChangesNoKey(t *testing.T) {
	k := newKeyTest(t, false)
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "there is no such session under this one", http.StatusNotFound)
	}))
	defer hs.Close()
	k.a.keep(func(c *Config) { c.Server = strings.TrimPrefix(hs.URL, "http://") })
	text, good := k.a.threadKey("boss", []byte(`{"do":"ask","text":"the key of the shop"}`))
	if good || !strings.Contains(text, "The server is older") || len(k.a.keys.list()) > 0 {
		t.Errorf("%v %s", good, text)
	}
}

// What a thread can do is little: ask, up to a bound, and stop what it asked for.
func TestWhatAThreadCanDoToAKeyChange(t *testing.T) {
	k := newKeyTest(t, false)
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("{}")) }))
	defer hs.Close()
	k.a.keep(func(c *Config) { c.Server = strings.TrimPrefix(hs.URL, "http://") })
	says := func(session, do string) string {
		text, _ := k.a.threadKey(session, []byte(`{"do":"`+do+`","text":"the key of the shop"}`))
		return text
	}
	for i := range mostKeyAsks + 1 {
		want := keyAskedText
		if i == mostKeyAsks {
			want = "did not start"
		}
		if got := says(fmt.Sprint("boss-", i), "ask"); got != want {
			t.Errorf("%d: %q", i, got)
		}
	}
	if got := says("boss-0", "stop"); got != keyStopText || says("nobody", "stop") != got {
		t.Errorf("it learns something: %q", got)
	}
	eventually(t, "it stops, and no other", func() bool {
		all := k.a.keys.list()
		return all[0].State == wire.KeyOver && all[0].End == laiddown.DidNotStart && all[1].State == wire.KeyAsked
	})
	ok(t, k.a.keys.change(func(all []keyChange) ([]keyChange, error) { return nil, nil }))

	// It stops the change, and what is there is cleared up. It cannot stop that.
	at3, _ := laiddown.StoppedAt(3)
	k.plays(plays{speak.Change: {{aboutAt(1), aboutAt(3), asksAt(3, laiddown.TooManyKeys, speak.TooManyKeys)}}})
	says("boss", "ask")
	k.must(wire.KeyStart, k.starting())
	k.until(wire.KeyWaits)
	says("boss", "stop")
	if c := k.until(wire.KeyOver); c.End != at3 || c.Why != speak.Stopped || !slices.Equal(k.hears(), []string{"at work", at3.String()}) {
		t.Errorf("%+v, %q", c, k.hears())
	}

	// While something is left it hears its end after the time for an answer, and only once.
	k.plays(plays{speak.Change: {{aboutAt(1), aboutAt(3), {Crash: true}}}, speak.Mend: {{withLeft(endsAt(laiddown.NotReady, speak.ServiceAway, 3))}}})
	says("boss", "ask")
	k.must(wire.KeyStart, k.starting())
	k.until(wire.KeyClears)
	k.longAgo()
	says("boss", "stop")
	eventually(t, "the thread hears the end", func() bool { return len(k.hears()) == 2 })
	if got := k.hears(); got[1] != laiddown.NotReady.String() || k.now().State == wire.KeyOver {
		t.Errorf("%q, %+v", got, k.now())
	}
	if got := says("boss", "ask"); got != keyAskedText {
		t.Errorf("after its end: %q", got)
	}
}

// The lines do not pile up.
func TestTheLinesOfOldKeyChanges(t *testing.T) {
	k := newKeyTest(t, false)
	ok(t, k.a.keys.change(func(all []keyChange) ([]keyChange, error) {
		for i := range mostKeyLines + 3 {
			all = append(all, keyChange{ID: fmt.Sprint(i), State: wire.KeyOver})
		}
		return append(all, keyChange{ID: "open", State: wire.KeyAsked, Since: time.Now().UnixMilli()}), nil
	}))
	all := k.a.keys.list()
	if len(all) != mostKeyLines+1 || all[0].ID != "3" || all[len(all)-1].ID != "open" {
		t.Errorf("%d, from %s", len(all), all[0].ID)
	}
}

// inPlace has the keeper run from the folder where the app keeps it.
func (k *keyTest) inPlace() {
	k.t.Helper()
	old, letGo, err := k.a.vaults.run(k.t.Context())
	ok(k.t, err)
	letGo()
	k.dir = filepath.Join(k.a.opt.Dir, keeperDir)
	ok(k.t, os.MkdirAll(k.dir, 0o700))
	program := filepath.Join(k.dir, filepath.Base(old))
	ok(k.t, os.Link(old, program))
	k.a.vaults.run = func(context.Context) (string, func(), error) { return program, func() {}, nil }
}

// The file that says which keeper runs is damaged, while one has the only copy. That one is found
// in another way: nobody works directly beside it, and its key change does not go on without it.
func TestWhichKeeperRunsCannotBeRead(t *testing.T) {
	k := newKeyTest(t, true)
	k.inPlace()
	k.plays(plays{speak.Change: {append(goodChange()[:4], holding())}, speak.Mend: {{endsAt(laiddown.NotReady, speak.KeyLost, 4)}}})
	hold, file := filepath.Join(k.dir, holdFile), filepath.Join(k.a.opt.Dir, keepersFile)
	ok(t, os.WriteFile(hold, nil, 0o600))
	k.asked("the key of the shop")
	k.must(wire.KeyStart, k.starting())
	k.until(wire.KeyHolds)
	k.restart(func() { ok(t, os.WriteFile(file, []byte(`[{"id":"x","pr`), 0o600)) })
	c := k.until(wire.KeyAlone)
	if k.directly() {
		t.Error("an agent works directly beside the only copy")
	}
	if c.Shuts != keyShuts || c.Loses == "" {
		t.Errorf("the person sees %+v", c)
	}
	if x := vaultsIn(t, k.a); len(x.Runs) != 1 || x.Runs[0].Loses != someLoses {
		t.Errorf("the window shows %+v", x.Runs)
	}
	if strings.Contains(k.said(), "task mend") {
		t.Error("it clears up beside that keeper")
	}
	k.restart() // and now the file is good again
	k.until(wire.KeyAlone)
	k.must(wire.KeyDrop, nil)
	eventually(t, "agents go on", k.directly)
	if c := k.until(wire.KeyClears); len(k.a.vaults.keepers.running()) > 0 {
		t.Errorf("after a person ended it: %+v", c)
	}

	// If none runs, a damaged file holds nobody up.
	k.restart(func() { ok(t, os.WriteFile(file, nil, 0o600)) })
	if !k.directly() || len(k.a.vaults.keepers.running()) > 0 {
		t.Error("agents wait for a keeper that is not there")
	}

	// And if nobody can say which run, they wait, and it is looked at again.
	x := keepers{path: file, unread: true, look: func() ([]proc, error) { return nil, os.ErrPermission }}
	if x.free() != errKeeperHas || len(x.running()) != 1 {
		t.Error("a keeper can start while nobody knows which run")
	}
	x.look = func() ([]proc, error) { return nil, nil }
	if x.free() != nil {
		t.Error("it stays so")
	}
}

// Who ends a keeper from the list of vaults hears what is lost there too, also of a key that a
// person made.
func TestWhatIsLostWithAKeyMadeByHand(t *testing.T) {
	k := newKeyTest(t, false)
	k.plays(plays{speak.Change: {{aboutAt(1), aboutAt(4), holding()}}})
	for i, card := range []string{"anthropic", "cloudflare"} {
		body, want := k.starting(), keeperLoses
		if body["card"], body["id"], body["n"], body["do"] = card, "", 0, wire.KeyStart; i == 0 {
			delete(body, "item")
			body["made"], want = madeKey, handLoses
		}
		if code, text := press(k.a, http.MethodPost, "/app/keychanges", body); code != http.StatusNoContent {
			t.Fatalf("%d %s", code, text)
		}
		eventually(t, "it holds", func() bool { c := k.now(); return c.Card == card && c.State == wire.KeyHolds })
		if x := vaultsIn(t, k.a); len(x.Runs) != 1 || x.Runs[0].Loses != want || k.now().Loses != want {
			t.Errorf("%s: the window shows %+v", card, x.Runs)
		}
		k.must(wire.KeyDrop, nil)
		k.until(wire.KeyOver)
	}
}

// A service can give the old key another value instead of making a second key. Then the keeper
// has the only value that can still work, and a person hears that before they end it.
func TestAKeyWithAnotherValue(t *testing.T) {
	k := newKeyTest(t, false)
	rolled := func(x act) act {
		n := *x.Say.Note
		n.Rolled, x.Say.Note = true, &n
		return x
	}
	k.plays(plays{speak.Change: {{aboutAt(1), aboutAt(3), rolled(aboutAt(4)), holding(), withLeft(rolled(endsAt(laiddown.NotReady, speak.OldKeyChanged, 4)))}},
		speak.Mend: {{withLeft(rolled(endsAt(laiddown.NotReady, speak.OldKeyChanged, 4)))}}})
	k.must(wire.KeyStart, k.starting())
	if c := k.until(wire.KeyHolds); !c.Rolled || c.Loses != rolledLoses {
		t.Errorf("%+v", c)
	}
	if x := vaultsIn(t, k.a); len(x.Runs) != 1 || x.Runs[0].Loses != rolledLoses {
		t.Errorf("the window shows %+v", x.Runs)
	}
	k.must(wire.KeyAgain, nil)
	if c := k.until(wire.KeyClears); !c.Rolled || c.Why != speak.OldKeyChanged {
		t.Errorf("%+v", c)
	}
}

// A person leaves it while clearing up waits for the password. The note of the keeper goes then,
// and that the old key got another value may not go with it: else the page tells them to remove
// the only value that works.
func TestAnotherValueIsStillSaidOnceItIsOver(t *testing.T) {
	k := newKeyTest(t, true)
	n := *noteAt(4)
	n.Rolled = true
	k.plays(plays{speak.Change: {{aboutAt(1), aboutAt(3), {Say: speak.Say{Say: speak.About, Step: 4, Note: &n}}, {Crash: true}}}})
	k.must(wire.KeyStart, k.starting())
	k.until(wire.KeyClears)
	k.must(wire.KeyLeave, nil)
	if c := k.until(wire.KeyOver); !c.Rolled || !c.Left || c.Why != "" {
		t.Errorf("%+v", c)
	}
	k.restart()
	if c := k.now(); !c.Rolled {
		t.Errorf("after a restart: %+v", c)
	}
	k.nowhere()
}

// Of what is left a person may only be told to remove it if the new key surely was not ready. This
// goes by each end and each furthest step, and by what else the app knows.
func TestWhatMayBeSaidOfWhatIsLeft(t *testing.T) {
	k := newKeyTest(t, false)
	yes := []bool{false, true}
	for end := laiddown.AtWork; end <= laiddown.NotReady; end++ {
		for reached := range 9 {
			for _, seen := range yes {
				for _, back := range yes {
					for _, rolled := range yes {
						for _, state := range []string{wire.KeyClears, wire.KeyRevokes, wire.KeyOver} {
							c := keyChange{ID: "one", State: state, Card: "cloudflare", End: end, Reached: reached, Step: min(reached, 6), Seen: seen, Back: back, Rolled: rolled, Left: true, names: keyNames{Name: newKeyName}}
							ready := reached >= 7 || keyWorks(end)
							want := "" // it can have been ready without anybody seeing it
							switch {
							case ready:
								want = wire.UnderNew
							case !rolled && (back || seen && end != laiddown.AtWork):
								want = wire.UnderRest
							}
							if x := k.a.showKey(c); x.Name != newKeyName || x.Under != want {
								t.Errorf("%s, end %d, step %d, seen %v, back %v, another value %v: under its name is %q, and not %q", state, end, reached, seen, back, rolled, x.Under, want)
							}
							// The same if it cannot be read any more: then nobody can say that it may go.
							for _, lost := range []string{lostNames, lostRun, lostList} {
								if c.Lost = lost; state != wire.KeyOver {
									continue
								}
								x := k.a.showKey(c)
								if x.Under == wire.UnderRest || !strings.Contains(x.Unread, "do not remove") {
									t.Errorf("end %d, step %d, lost %s: %q, %q", end, reached, lost, x.Under, x.Unread)
								}
								if ready && lost != lostList && !rolled && strings.Contains(x.Unread, "can be left") {
									t.Errorf("end %d, step %d, lost %s: the new key is called a rest: %s", end, reached, lost, x.Unread)
								}
							}
						}
					}
				}
			}
		}
	}
	// A keeper from before goes on without the app, so the key can be in the vault by now.
	for reached := range 9 {
		for _, card := range []string{"anthropic", "cloudflare"} {
			x := k.a.showKey(keyChange{ID: "one", State: wire.KeyAlone, Live: true, Card: card, Reached: reached})
			if strings.Contains(x.Loses, "do that at the service") || card == "anthropic" && reached < 7 && !strings.Contains(x.Loses, "Only if the key is not there") {
				t.Errorf("%s, step %d: %s", card, reached, x.Loses)
			}
		}
	}
}

// The case of all of it that a person meets: Workmate stops after the old key was revoked, and the
// person does not want it to clear up.
func TestLeavingItAfterRevokingWasCutOff(t *testing.T) {
	k := newKeyTest(t, true)
	k.plays(plays{speak.Change: {goodChange()}, speak.Revoke: {append(goodRevoke()[:2:2], act{Crash: true})}})
	k.must(wire.KeyStart, k.starting())
	k.must(wire.KeyRevoke, map[string]any{"yes": k.until(wire.KeyRevokes).Old, "password": vaultWord})
	if c := k.until(wire.KeyClears); c.Under != wire.UnderNew {
		t.Errorf("%+v", c)
	}
	k.must(wire.KeyLeave, nil)
	for range 2 {
		if c := k.until(wire.KeyOver); !c.Left || c.End != laiddown.NotChecked || c.Step != 8 || c.Under != wire.UnderNew {
			t.Errorf("%+v", c)
		}
		k.restart()
	}
	// A key that was thrown away stays one that may go, also once its note is gone.
	n := *noteAt(4)
	n.Back = true
	k.plays(plays{speak.Change: {append(goodChange()[:4:4], act{Say: speak.Say{Say: speak.About, Step: 4, Note: &n}}, act{Crash: true})}})
	body := k.starting()
	body["id"], body["n"] = "", 0
	k.must(wire.KeyStart, body)
	k.until(wire.KeyClears)
	k.must(wire.KeyLeave, nil)
	k.restart()
	if c := k.now(); c.State != wire.KeyOver || c.Under != wire.UnderRest {
		t.Errorf("thrown away: %+v", c)
	}
}

// The server hears when a person said something in the window, and not when a session did.
func TestTheServerHearsThatAPersonSpoke(t *testing.T) {
	k := newKeyTest(t, false)
	k.asked("the key of the shop")
	k.a.stopKey(k.now().ID)
	k.until(wire.KeyOver)
	k.asked("the key of the shop")
	if x := k.state(); x.Spoke != 0 {
		t.Errorf("a session counts as a person: %d", x.Spoke)
	}
	k.a.passedKey(wire.KeyWord{ID: k.now().ID, N: k.now().N, Do: wire.KeyPick}) // it does not fit
	if x := k.state(); x.Spoke != 0 {
		t.Errorf("a word that was refused counts: %d", x.Spoke)
	}
	k.must(wire.KeyRefuse, nil)
	if x := k.state(); x.Spoke == 0 {
		t.Error("nobody hears that a person said no in the window")
	}
}

// Workmate starts again while the old key is being revoked. What clears up then is at step 6 or 7,
// and the page still has to know that revoking was tried, also once it is over.
func TestThatRevokingWasTriedStays(t *testing.T) {
	k := newKeyTest(t, false)
	fails := endsAt(laiddown.NotReady, speak.NewKeyFails, 8)
	mends := [][]act{{stepAt(6), stepAt(7), endsAt(laiddown.NotChecked, speak.OldKeyStays, 8)}, {stepAt(6), fails}}
	for i, mend := range mends {
		k.plays(plays{speak.Change: {goodChange()}, speak.Revoke: {append(goodRevoke()[:2:2], act{Crash: true})}, speak.Mend: {mend}})
		body := k.starting()
		body["id"], body["n"] = "", 0
		k.must(wire.KeyStart, body)
		k.must(wire.KeyRevoke, map[string]any{"yes": k.until(wire.KeyRevokes).Old})
		want := []string{wire.KeyRevokes, wire.KeyOver}[i]
		eventually(t, "it mended", func() bool { return strings.Contains(k.said(), "task mend") && k.now().State == want })
		if c := k.now(); c.Step != 8 || c.Left {
			t.Errorf("%d: %+v", i, c)
		}
		if want == wire.KeyRevokes {
			k.must(wire.KeyKeep, nil)
			if c := k.until(wire.KeyOver); c.Step != 8 {
				t.Errorf("%d, once it is over: %+v", i, c)
			}
		}
	}
}

// From step 7 on the new key is in the vault and stays, so nobody hears that it is lost, or that
// they have to revoke it.
func TestWhatIsLostOnceTheNewKeyIsInTheVault(t *testing.T) {
	stays := holding()
	stays.Say.Step = 8
	for _, card := range []string{"anthropic", "cloudflare"} {
		k := newKeyTest(t, false)
		k.plays(plays{speak.Change: {goodChange()}, speak.Revoke: {{stepAt(8), aboutAt(8), stays}}})
		hold := filepath.Join(k.dir, holdFile)
		ok(t, os.WriteFile(hold, nil, 0o600))
		body := k.starting()
		if card == "anthropic" {
			delete(body, "item")
			body["made"] = madeKey
		}
		body["card"] = card
		k.must(wire.KeyStart, body)
		word := map[string]any{"yes": k.until(wire.KeyRevokes).Old}
		if card == "anthropic" {
			word = map[string]any{"old": oldSecret}
		}
		k.must(wire.KeyRevoke, word)
		k.until(wire.KeyHolds)
		k.restart()
		if c := k.until(wire.KeyAlone); c.Loses != readyLoses {
			t.Errorf("%s: %+v", card, c)
		}
		if x := vaultsIn(t, k.a); len(x.Runs) != 1 || x.Runs[0].Loses != readyLoses {
			t.Errorf("%s: the window shows %+v", card, x.Runs)
		}
		ok(t, os.Remove(hold))
	}
}

// Nobody looked at the old key when a person reads what they lose, so it does not say how that is.
func TestWhatIsLostSaysNothingOfTheOldKey(t *testing.T) {
	for _, text := range []string{keeperLoses, someLoses, handLoses, trialLoses, rolledLoses, readyLoses} {
		if strings.Contains(text, "still works") {
			t.Errorf("nobody saw that: %s", text)
		}
	}
}

// fullDisk lets the list of key changes be written or not.
func (k *keyTest) fullDisk(full bool) {
	k.a.keys.mu.Lock()
	defer k.a.keys.mu.Unlock()
	if k.a.keys.path = filepath.Join(k.a.opt.Dir, keyChangesFile); full {
		k.a.keys.path = filepath.Join(k.a.opt.Dir, "not-there", keyChangesFile)
	}
}

// The file cannot be written while a keeper says something. What it said is so all the same: a
// person hears that it holds the only copy and can answer, and its end counts.
func TestAFileThatCannotBeWritten(t *testing.T) {
	k := newKeyTest(t, false)
	asks := asksAt(1, laiddown.NoVault, speak.VaultAway)
	k.plays(plays{speak.Change: {{aboutAt(1), asks, stepAt(5), holding(), stepAt(6), endsAt(laiddown.StillWorks, "", 7)}}})
	k.asked("the key of the shop")
	k.must(wire.KeyStart, k.starting())
	k.until(wire.KeyWaits)
	if x := k.state(); x.Late != "" {
		t.Errorf("it says %q", x.Late)
	}
	k.fullDisk(true)
	k.must(wire.KeyAgain, nil)
	if c := k.until(wire.KeyHolds); c.Loses != keeperLoses || k.state().Late != keyLate {
		t.Errorf("%+v, %q", c, k.state().Late)
	}
	k.must(wire.KeyAgain, nil)
	k.until(wire.KeyRevokes)
	if code, text := k.says(wire.KeyKeep, nil); code != http.StatusBadRequest || text != errKeyWrite.Error() || k.now().State != wire.KeyRevokes {
		t.Errorf("the word of a person that cannot be written down: %d %s, %+v", code, text, k.now())
	}
	k.fullDisk(false)
	eventually(t, "it is written after all", func() bool { return k.state().Late == "" })
	k.restart()
	if c := k.now(); c.State != wire.KeyRevokes || c.End != laiddown.StillWorks || c.Old == nil {
		t.Errorf("after a restart: %+v", c)
	}
	k.must(wire.KeyKeep, nil)

	// A note comes before what it is about: without that the keeper stops.
	at1, _ := laiddown.StoppedAt(1)
	k.plays(plays{speak.Change: {{asks, aboutAt(1), stepAt(2)}}})
	k.asked("the key of the shop")
	k.must(wire.KeyStart, k.starting())
	k.until(wire.KeyWaits)
	k.fullDisk(true)
	k.must(wire.KeyAgain, nil)
	if c := k.until(wire.KeyOver); c.End != at1 || !strings.Contains(k.said(), "stop") {
		t.Errorf("%+v\n%s", c, k.said())
	}
	k.fullDisk(false)
}

// A list that cannot be read is no empty list: it is kept, and a line says so until a person
// takes it away.
func TestAListThatCannotBeRead(t *testing.T) {
	k := newKeyTest(t, false)
	k.plays(plays{speak.Change: {goodChange()}})
	k.asked("the key of the shop")
	k.must(wire.KeyStart, k.starting())
	k.until(wire.KeyRevokes)
	file := filepath.Join(k.a.opt.Dir, keyChangesFile)
	broken := `[{"id":"one","sta`
	k.restart(func() { ok(t, os.WriteFile(file, []byte(broken), 0o600)) })
	for range 2 { // also after one more start
		if all := k.state().Changes; len(all) != 1 || all[0].State != wire.KeyOver || !all[0].Left || all[0].Unread != listUnread || all[0].Says != "" {
			t.Fatalf("the person sees %+v", all)
		}
		k.restart()
	}
	kept, _ := filepath.Glob(file + ".unreadable-*")
	if len(kept) != 1 {
		t.Fatalf("kept are %q", kept)
	}
	if b, _ := os.ReadFile(kept[0]); string(b) != broken {
		t.Errorf("it kept %q", b)
	}
	k.must(wire.KeyForget, nil)
	k.restart()
	if all := k.state().Changes; len(all) > 0 {
		t.Errorf("after a person took it away: %+v", all)
	}

	// As long as it cannot be put aside, nothing is written over it.
	x := keychanges{path: file, damaged: []byte(broken), life: t.Context()}
	ok(t, os.Remove(file))
	ok(t, os.Mkdir(file, 0o700))
	ok(t, os.WriteFile(filepath.Join(file, "in use"), nil, 0o600))
	held, err := os.Open(filepath.Join(file, "in use"))
	ok(t, err)
	defer held.Close()
	if err := x.saveLocked(nil); err == nil || x.damaged == nil {
		t.Errorf("it is written: %v", err)
	}
}

// What is locked does not open any more. Then it ends as it surely is, and not as a new key that
// is not ready.
func TestNamesThatDoNotOpen(t *testing.T) {
	k := newKeyTest(t, false)
	now := time.Now().UnixMilli()
	at4, _ := laiddown.StoppedAt(4)
	for _, x := range []struct {
		what   string
		c      keyChange
		end    laiddown.End
		left   bool
		unread string
	}{
		{"ready, and it waits for revoking", keyChange{State: wire.KeyRevokes, Do: speak.Change, End: laiddown.StillWorks, Seen: true}, laiddown.StillWorks, false, readyUnread},
		{"the same, with something left", keyChange{State: wire.KeyRevokes, Do: speak.Change, End: laiddown.StillWorks, Seen: true, Left: true}, laiddown.StillWorks, true, safeUnread},
		{"while it revokes", keyChange{State: wire.KeyAtWork, Do: speak.Revoke, Live: true, End: laiddown.StillWorks, Seen: true}, laiddown.NotChecked, false, readyUnread},
		{"while it makes one", keyChange{State: wire.KeyAtWork, Do: speak.Change, Live: true}, laiddown.NotReady, true, leftUnread},
		{"with another value for the old key", keyChange{State: wire.KeyClears, Do: speak.Change, End: laiddown.NotChecked, Seen: true, Left: true, Rolled: true}, laiddown.NotChecked, true, rolledUnread},
		{"while it clears up", keyChange{State: wire.KeyClears, Do: speak.Mend, End: at4, Seen: true, Left: true}, at4, true, leftUnread},
		{"nobody said yes yet", keyChange{State: wire.KeyAsked}, laiddown.DidNotStart, false, ""},
	} {
		x.c.ID, x.c.N, x.c.At, x.c.Since, x.c.Session, x.c.Locked = "one", 1, now, now, "boss", []byte("not a lock")
		k.restart(func() {
			b, err := json.Marshal([]keyChange{x.c})
			ok(t, err)
			ok(t, os.WriteFile(filepath.Join(k.a.opt.Dir, keyChangesFile), b, 0o600))
		})
		c := k.now()
		if c.State != wire.KeyOver || c.End != x.end || c.Left != x.left || c.Unread != x.unread {
			t.Errorf("%s: %+v", x.what, c)
		}
		if got := k.hears(); !slices.Equal(got, []string{x.end.String()}) {
			t.Errorf("%s: the thread hears %q", x.what, got)
		}
	}
}

// Where a password is needed anyway, the window can take the manager key at the first time too.
func TestClearingUpTakesTheManagerKeyAtOnce(t *testing.T) {
	k := newKeyTest(t, true)
	k.plays(plays{speak.Change: {append(goodChange()[:4], act{Crash: true})}, speak.Mend: {{endsAt(laiddown.NotReady, speak.KeyLost, 4)}, {withLeft(endsAt(laiddown.NotReady, speak.NoManager, 4))}}})
	for _, given := range []bool{true, false} {
		body := k.starting()
		body["id"], body["n"], body["manager"] = "", 0, managerKey
		delete(body, "item")
		k.must(wire.KeyStart, body)
		c := k.until(wire.KeyClears)
		if !slices.Equal(c.Needs, []string{wire.NeedsPassword}) || !slices.Equal(c.May, []string{wire.NeedsManager}) {
			t.Errorf("it needs %q, and may have %q", c.Needs, c.May)
		}
		if yes := map[string]any{"password": vaultWord}; given {
			yes["manager"] = managerKey
			k.must(wire.KeyClear, yes)
			if k.until(wire.KeyOver); !strings.Contains(k.said(), "task mend card=cloudflare item= typed=true") {
				t.Errorf("the keeper: %s", k.said())
			}
		} else {
			k.must(wire.KeyClear, yes)
			eventually(t, "then it is needed", func() bool {
				c := k.now()
				return slices.Equal(c.Needs, []string{wire.NeedsPassword, wire.NeedsManager}) && len(c.May) == 0
			})
		}
	}
	k.nowhere()
}

// An update sees a key change before it holds anybody, and holds nobody for it.
func TestAnUpdateHoldsNobodyForAKeyChange(t *testing.T) {
	k := newKeyTest(t, false)
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("{}")) }))
	defer hs.Close()
	k.a.keep(func(c *Config) { c.Server = strings.TrimPrefix(hs.URL, "http://") })
	k.a.setLink(Linked)
	k.a.update.times = quick
	k.plays(plays{speak.Change: {append(goodChange()[:4], holding(), endsAt(laiddown.StillWorks, "", 7))}})
	k.asked("the key of the shop")
	k.must(wire.KeyStart, k.starting())
	k.until(wire.KeyHolds)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() {
		cancel()
		k.a.update.mu.Lock()
		end := k.a.update.end
		k.a.update.mu.Unlock()
		if end != nil {
			end()
		}
	})
	k.a.pausing(ctx, wire.Pause{Do: wire.PauseGather, ID: "new"})
	now := func() wire.Paused { k.a.update.mu.Lock(); defer k.a.update.mu.Unlock(); return *k.a.update.now0() }
	eventually(t, "the page says what it waits for", func() bool {
		x := now()
		return x.Phase == wire.UpdateGathering && len(x.Steps) == 1 && x.Steps[0].Text == keyStepText && x.Steps[0].Session == ""
	})
	for range 30 {
		if x := now(); k.a.update.held() || x.Phase != wire.UpdateGathering || x.Tries > 0 {
			t.Fatalf("it holds the agents: %+v", x)
		}
		time.Sleep(10 * time.Millisecond)
	}
	k.must(wire.KeyAgain, nil)
	k.until(wire.KeyRevokes)
	eventually(t, "the update goes on", func() bool { return now().Phase == wire.UpdateParked })
}

// A server that does not know key changes hears of them once for each line, and one that knows
// them each time that something changed.
func TestAServerThatDoesNotKnowKeyChanges(t *testing.T) {
	k := newKeyTest(t, false)
	var came, code atomic.Int64
	code.Store(http.StatusNotFound)
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/app/keychanges") {
			came.Add(1)
		}
		w.WriteHeader(int(code.Load()))
	}))
	defer hs.Close()
	k.a.keep(func(c *Config) { c.Server = strings.TrimPrefix(hs.URL, "http://") })
	k.a.setLink(Linked)
	for line := range int64(2) {
		eventually(t, "it is told", func() bool { return came.Load() == line+1 })
		k.asked("the key of the shop")
		time.Sleep(200 * time.Millisecond)
		if n := came.Load(); n != line+1 {
			t.Errorf("line %d: told %d times", line+1, n)
		}
		k.a.keys.anew.Store(true) // as at a new line
	}
	eventually(t, "it is told", func() bool { return came.Load() == 3 })
	code.Store(http.StatusNoContent)
	k.a.keys.anew.Store(true)
	eventually(t, "now it knows them", func() bool { return came.Load() == 4 })
	k.asked("another one")
	eventually(t, "and hears what changed", func() bool { return came.Load() == 5 })
}

// A question that was sent once keeps its number, also if a person answered it meanwhile. And
// what the server does not take now is tried again, but not at each look.
func TestTheNumberOfAQuestion(t *testing.T) {
	k := newKeyTest(t, false)
	var mu sync.Mutex
	type try struct {
		wire.KeyTell
		at time.Time
	}
	var got []try
	busy := true
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/app/keychanges/tell" {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		q := try{at: time.Now()}
		json.NewDecoder(r.Body).Decode(&q.KeyTell)
		if got = append(got, q); busy && q.Ask != 0 {
			w.WriteHeader(http.StatusConflict)
		}
	}))
	defer hs.Close()
	asks := func() (out []try) {
		mu.Lock()
		defer mu.Unlock()
		for _, q := range got {
			if q.Ask != 0 {
				out = append(out, q)
			}
		}
		return out
	}
	k.a.keep(func(c *Config) { c.Server = strings.TrimPrefix(hs.URL, "http://") })
	k.a.setLink(Linked)
	k.plays(plays{speak.Change: {{aboutAt(1), asksAt(2, laiddown.WhichKey, speak.WhichKey, oldKey), stepAt(5), asksAt(6, laiddown.NewKeyFails, speak.NewKeyFails), endsAt(laiddown.StillWorks, "", 7)}}})
	k.asked("the key of the shop")
	k.must(wire.KeyStart, k.starting())
	k.until(wire.KeyWaits)
	eventually(t, "the first question is sent, and tried again", func() bool { return len(asks()) > 1 })
	k.must(wire.KeyPick, map[string]any{"number": oldNumber})
	eventually(t, "the second question", func() bool { return k.now().Ask == laiddown.NewKeyFails })
	mu.Lock()
	busy = false
	mu.Unlock()
	eventually(t, "that one is sent", func() bool { all := asks(); return all[len(all)-1].Ask == laiddown.NewKeyFails })
	all := asks()
	for i, q := range all {
		if want := map[laiddown.Ask]int{laiddown.WhichKey: 1, laiddown.NewKeyFails: 2}[q.Ask]; q.N != want {
			t.Errorf("%+v, and its number should be %d", q, want)
		}
		// The time between two tries counts, and not how many there are: a slow computer has time for more.
		if i > 0 && q.N == all[i-1].N {
			if after := q.at.Sub(all[i-1].at); after < tellAgain*quickKeys.Look {
				t.Errorf("question %d is sent again after %s", q.N, after)
			}
		}
	}
}

// What a session can make without a person pushes out no line of a key change that did begin.
func TestLinesThatDidNotStartGoFirst(t *testing.T) {
	k := newKeyTest(t, false)
	ok(t, k.a.keys.change(func(all []keyChange) ([]keyChange, error) {
		all = append(all, keyChange{ID: "left", State: wire.KeyOver, End: laiddown.NotReady, Left: true}, keyChange{ID: "old", State: wire.KeyOver, End: laiddown.Revoked})
		for i := range mostKeyLines + 3 {
			all = append(all, keyChange{ID: fmt.Sprint(i), State: wire.KeyOver, End: laiddown.DidNotStart})
		}
		return all, nil
	}))
	if all := k.a.keys.list(); len(all) != mostKeyLines || all[0].ID != "left" || all[1].ID != "old" || all[2].ID != "5" {
		t.Errorf("%d lines, from %s", len(all), all[0].ID)
	}
	ok(t, k.a.keys.change(func(all []keyChange) ([]keyChange, error) {
		all = all[:2]
		for i := range mostKeyLines + 3 {
			all = append(all, keyChange{ID: fmt.Sprint(i), State: wire.KeyOver, End: laiddown.Revoked})
		}
		return all, nil
	}))
	if all := k.a.keys.list(); len(all) != mostKeyLines || all[0].ID != "left" || all[1].ID == "old" {
		t.Errorf("%d lines, from %s and %s", len(all), all[0].ID, all[1].ID)
	}
}

// The sessions of one folder cannot take all the room to ask.
func TestRoomToAskForEachFolder(t *testing.T) {
	k := newKeyTest(t, false)
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("{}")) }))
	defer hs.Close()
	k.a.keep(func(c *Config) { c.Server = strings.TrimPrefix(hs.URL, "http://") })
	asks := func(folder string, i int) bool {
		id := fmt.Sprint(folder, "-", i)
		k.a.works.change(id, func(w *work) { w.Folder = folder })
		_, good := k.a.threadKey(id, []byte(`{"do":"ask","text":"the key of the shop"}`))
		return good
	}
	n := 0
	for f := range mostAllAsks/mostKeyAsks + 1 {
		for i := range mostKeyAsks + 1 {
			good := asks(fmt.Sprint("folder-", f), i)
			if want := i < mostKeyAsks && n < mostAllAsks; good != want {
				t.Errorf("folder %d, session %d: %v", f, i, good)
			}
			if good {
				n++
			}
		}
	}
	if n != mostAllAsks {
		t.Errorf("%d wait", n)
	}
}

// What makes no sense is only replaced once the line that says so is written. If the app ends in
// between, the next one still finds it.
func TestADamagedListIsNotForgotten(t *testing.T) {
	if !seal.Can {
		t.Skip("this system cannot lock names yet")
	}
	file, broken := filepath.Join(t.TempDir(), keyChangesFile), `[{"id":"one","sta`
	ok(t, os.WriteFile(file, []byte(broken), 0o600))
	x := keychanges{path: file, damaged: []byte(broken)}
	for range 2 { // and it is kept once, however often that happens
		ok(t, x.putAside())
	}
	if kept, _ := filepath.Glob(file + ".unreadable-*"); len(kept) != 1 {
		t.Errorf("kept are %q", kept)
	}
	var next keychanges
	next.open(file, nil)
	if all := next.list(); len(all) != 1 || all[0].Lost != lostList {
		t.Errorf("the next app has %+v", all)
	}
}

// Another program has the list for a while, such as a scanner. That is no damaged list: nothing
// begins until it can be read, and then all goes on as it was.
func TestAListThatIsLockedForAMoment(t *testing.T) {
	k := newKeyTest(t, false)
	k.plays(plays{speak.Change: {goodChange()}})
	k.asked("the key of the shop")
	k.must(wire.KeyStart, k.starting())
	k.until(wire.KeyRevokes)
	was := k.now()
	file := filepath.Join(k.a.opt.Dir, keyChangesFile)
	k.restart(func() { // a folder cannot be read as a file either
		ok(t, os.Rename(file, file+"-held"))
		ok(t, os.Mkdir(file, 0o700))
	})
	time.Sleep(100 * time.Millisecond)
	if x := k.state(); len(x.Changes) > 0 || x.Late != keyShutList {
		t.Errorf("the person sees %+v", x)
	}
	start := k.starting()
	start["id"], start["n"] = "", 0
	if code, text := k.says(wire.KeyStart, start); code != http.StatusBadRequest || text != errKeyShutList.Error() {
		t.Errorf("another one begins: %d %s", code, text)
	}
	if err := k.a.keys.change(func(all []keyChange) ([]keyChange, error) { return all, nil }); err != errKeyShutList {
		t.Errorf("it is written over: %v", err)
	}
	// A lock ends in one go. So the app may not look in between, when there is no file at all: that is
	// an empty list.
	k.a.keys.mu.Lock()
	err := errors.Join(os.Remove(file), os.Rename(file+"-held", file))
	k.a.keys.mu.Unlock()
	ok(t, err)
	k.until(wire.KeyRevokes)
	if c := k.now(); c.ID != was.ID || c.Old == nil || *c.Old != oldKey || k.state().Late != "" {
		t.Errorf("after it could be read: %+v", c)
	}
	if kept, _ := filepath.Glob(file + ".unreadable-*"); len(kept) > 0 {
		t.Errorf("the good one was put away: %q", kept)
	}
}

// What the app kept of a key change is gone, but its keeper lives and has the only copy. A person
// sees that agents wait for it, and can end it.
func TestAKeeperOfAKeyChangeThatCannotBeRead(t *testing.T) {
	for _, what := range []string{"its names", "the list", "the list, and which keeper runs"} {
		k := newKeyTest(t, true)
		k.inPlace()
		k.plays(plays{speak.Change: {append(goodChange()[:4], holding())}})
		hold, file := filepath.Join(k.dir, holdFile), filepath.Join(k.a.opt.Dir, keyChangesFile)
		ok(t, os.WriteFile(hold, nil, 0o600))
		k.asked("the key of the shop")
		k.must(wire.KeyStart, k.starting())
		k.until(wire.KeyHolds)
		k.restart(func() {
			if what != "its names" {
				ok(t, os.WriteFile(file, []byte("[{"), 0o600))
				if what != "the list" {
					ok(t, os.WriteFile(filepath.Join(k.a.opt.Dir, keepersFile), []byte("[{"), 0o600))
				}
				return
			}
			var all []keyChange
			b, err := os.ReadFile(file)
			ok(t, err)
			ok(t, json.Unmarshal(b, &all))
			all[0].Locked = []byte("not a lock")
			b, err = json.Marshal(all)
			ok(t, err)
			ok(t, os.WriteFile(file, b, 0o600))
		})
		for range 2 { // also after one more start
			if c := k.until(wire.KeyAlone); c.Loses != someLoses || c.Shuts != keyShuts || c.Unread != "" {
				t.Fatalf("%s: the person sees %+v", what, c)
			}
			if runs := vaultsIn(t, k.a).Runs; len(runs) != 1 || runs[0].Loses != someLoses {
				t.Errorf("%s: the window shows %+v", what, runs)
			}
			if k.directly() {
				t.Errorf("%s: an agent works directly beside the only copy", what)
			}
			k.restart()
		}
		k.until(wire.KeyAlone)
		k.must(wire.KeyDrop, nil)
		if c := k.until(wire.KeyOver); !c.Left || c.Unread != leftUnread || strings.Contains(c.Says, "ready: yes") {
			t.Errorf("%s: after a person ended it: %+v", what, c)
		}
		eventually(t, "agents go on", k.directly)
	}
}
