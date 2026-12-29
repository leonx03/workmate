package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// ---- What a session still has when something is refused ----

// busyBehind begins a session that rests, with a command of it that goes on in the background.
func busyBehind(t *testing.T) *keeper {
	k := newKeeper(t)
	k.app.keep(func(c *Config) {
		c.Accounts = append(c.Accounts, agent.Account{ID: "d", Name: "Other seat", Kind: wire.Claude, Dir: folder(t, k.dir, "other")})
		c.Folders[0].Who["d"] = wire.Rule{Use: wire.Asks}
	})
	k.app.mu.Lock()
	k.app.usage["c"] = wire.Account{SignedIn: true, Models: []wire.Model{{ID: "", Real: "first-1"}, {ID: "other", Real: "other-1"}}}
	k.app.mu.Unlock()
	k.begin("serve one")
	eventually(t, "it rests", func() bool { return k.count(wire.Done) == 1 && len(k.app.preparing()) == 0 })
	k.serves("at first")
	return k
}

// serves checks that the first agent is still there, with what it runs.
func (k *keeper) serves(when string) {
	k.t.Helper()
	if !k.app.opt.Agent.Has(k.id, "c") || !slices.Contains(k.app.opt.Agent.AtWork(), k.id) {
		k.t.Errorf("%s: what ran in the background is gone", when)
	}
	for _, ev := range k.events(k.phone, k.id) {
		if ev.Kind == wire.Tool && strings.HasPrefix(ev.Text, "end what still ran in the background") {
			k.t.Errorf("%s: %s", when, ev.Text)
		}
	}
}

func (k *keeper) gives(id, account, model, text string) {
	k.app.do(k.t.Context(), wire.Command{Type: wire.User, Session: k.id, ID: id, Folder: filepath.Join(k.dir, "work"), Place: wire.Direct, Account: account, Model: model, Text: text})
}

// A message for an account that may not work there ends nothing of the one before it.
func TestARefusedAccountEndsNoWork(t *testing.T) {
	for _, yes := range []bool{false, true} {
		t.Run(map[bool]string{false: "refused", true: "let in"}[yes], func(t *testing.T) {
			k := busyBehind(t)
			k.gives("two", "d", "", "answer two")
			id := asking(t, k.app)
			k.serves("while a person is asked")
			if w := k.app.works.get(k.id); w.Account != "c" {
				t.Errorf("the session goes by %s before there is an answer", w.Account)
			}
			k.app.answered(k.id, id, yes, true)
			eventually(t, "that is over", func() bool { return len(k.app.preparing()) == 0 })
			if yes {
				eventually(t, "the other one is at work", func() bool { return k.app.opt.Agent.Has(k.id, "d") && k.times("two") == 1 })
				return
			}
			k.serves("after a no")
			if n := k.count(wire.Stopped); n != 0 {
				t.Errorf("the server counts what runs in the background as gone: %d", n)
			}
			if w := k.app.works.get(k.id); w.Account != "c" || k.times("two") != 0 {
				t.Errorf("the session goes by %s, and heard %q", w.Account, k.heard())
			}
		})
	}
}

// What ran in the background can end while a person is asked, and then its agent begins a turn by
// itself. The end of that closes the question at the server, so it comes once more. Until then an
// answer counts.
func TestAQuestionOutlivesATurnOfTheAgent(t *testing.T) {
	for name, x := range map[string]struct{ during, yes bool }{"a yes after it": {false, true}, "a yes during it": {true, true}, "a no during it": {true, false}} {
		t.Run(name, func(t *testing.T) {
			k := busyBehind(t)
			tells := func(what string) { ok(t, os.WriteFile(filepath.Join(k.dir, "heard."+what), nil, 0o600)) }
			k.gives("two", "d", "", "answer two")
			id, asked := asking(t, k.app), 1
			tells("wakes")
			eventually(t, "the agent begins", func() bool { return k.app.opt.Agent.Working(k.id) })
			time.Sleep(200 * time.Millisecond) // the app has seen it by now
			if x.during {
				if !k.app.answered(k.id, id, x.yes, true) {
					t.Error("the answer does not count")
				}
				time.Sleep(200 * time.Millisecond)
				tells("rests")
			} else {
				tells("rests")
				eventually(t, "it is asked once more", func() bool { return k.count(wire.Ask) == 2 })
				id, asked = k.last(wire.Ask).ID, 2
				eventually(t, "the answer counts", func() bool { return k.app.answered(k.id, id, x.yes, true) })
			}
			eventually(t, "that is over", func() bool { return len(k.app.preparing()) == 0 && !k.app.opt.Agent.Working(k.id) })
			if x.yes {
				eventually(t, "the other one gets it", func() bool { return k.times("two") == 1 })
			} else if k.times("two") != 0 {
				t.Errorf("heard %q", k.heard())
			}
			if n := k.count(wire.Ask); n != asked {
				t.Errorf("asked %d times, want %d", n, asked)
			}
		})
	}
}

// The rules can change for the model of a message that waits behind a turn. Then only that
// message is refused, and who sent it hears why.
func TestARefusedMessageThatWaitedEndsNoWork(t *testing.T) {
	k := busyBehind(t)
	say := func(text, model string) {
		t.Helper()
		if code, why := k.do(k.phone, "POST", "/api/sessions/"+k.id+"/messages", map[string]string{"text": text, "account": "c", "model": model}, nil); code != 204 {
			t.Fatal(code, why)
		}
	}
	say("two (waits)", "")
	eventually(t, "the second is at work", func() bool { return k.times("two") == 1 })
	say("answer three", "other")
	say("answer four", "")
	say("answer five", "")
	eventually(t, "the others wait", k.waits(5))
	k.app.works.pending.Wait()
	work := filepath.Join(k.dir, "work")
	ok(t, k.app.Change("me", true, false, wire.Change{Folder: work, Account: "c", Model: "other-1", What: wire.Who, To: wire.No}))
	k.serves("after the change")
	ok(t, os.WriteFile(filepath.Join(k.dir, "heard.goes"), nil, 0o600))
	eventually(t, "the last is answered", func() bool { return k.times("five") == 1 && !k.app.opt.Agent.Working(k.id) })
	k.app.works.pending.Wait()
	k.serves("after the refusal")
	if got := k.heard(); !slices.Equal(got[len(got)-2:], []string{"answer four", "answer five"}) || k.times("three") != 0 || k.times("four") != 1 {
		t.Errorf("heard %q", got)
	}
	eventually(t, "the reason is told", func() bool {
		return slices.ContainsFunc(k.events(k.phone, k.id), func(ev wire.Event) bool {
			return ev.Kind == wire.Done && strings.Contains(ev.Text, "this account may not work in this folder")
		})
	})
}

// ---- A copy that git takes for another one ----

// A clone is deleted and comes again, and a new session gets a copy of it. Git keeps that one
// under the name that the copy of an older session has. No turn begins in the older one: its
// commits would land on the branch of the new session.
func TestNoTurnInACopyThatGitTakesForAnother(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop")
	group := folder(t, home, "group")
	ok(t, a.LinkFolder(group))
	let(t, a, link(group, "me/shop", wire.Yes), wire.Change{Folder: group, What: wire.Direct, To: wire.Yes})
	a.getRepos(t.Context())
	place := func(session string) (string, error) {
		a.works.change(session, func(w *work) { w.Folder, w.Account, w.Place = group, "o", wire.Direct })
		dir, err := a.place(t.Context(), wire.Command{Session: session, Folder: group, Account: "o", Place: wire.Direct})
		return filepath.Join(dir, "shop"), err
	}
	older, err := place("older-one")
	ok(t, err)
	ok(t, os.WriteFile(filepath.Join(older, "work.txt"), []byte("mine"), 0o600))
	a.repos.pending.Wait()
	ok(t, os.RemoveAll(filepath.Join(group, "shop")))
	newer, err := place("newer-one")
	ok(t, err)
	if got := gitIn(t, older, "branch", "--show-current"); got != "workmate/newer-on" {
		t.Fatalf("the test proves nothing: the older one is on %q", got)
	}

	if _, err := place("older-one"); err == nil || !strings.Contains(err.Error(), "that of another one") || !strings.Contains(err.Error(), older) {
		t.Errorf("the turn begins: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(older, "work.txt")); string(b) != "mine" {
		t.Errorf("its file is %q", b)
	}
	if _, err := place("newer-one"); err != nil {
		t.Errorf("the new one cannot go on: %v", err)
	}
	if got := gitIn(t, newer, "status", "--porcelain", "--branch"); !strings.HasPrefix(got, "## workmate/newer-on") || strings.Contains(got, "\n") {
		t.Errorf("the new one: %q", got)
	}
}
