package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/store"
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

// After a refused message those behind it come again. Meanwhile the agent rests, and what is
// newer may not take that place: neither a message that was still being made ready, here because a
// person has to be asked, nor one that comes before the app has a new link.
func TestWhatIsBehindARefusedMessageKeepsItsOrder(t *testing.T) {
	models := func(a *App) {
		a.mu.Lock()
		a.usage["c"] = wire.Account{SignedIn: true, Models: []wire.Model{{ID: "", Real: "first-1"}, {ID: "other", Real: "other-1"}, {ID: "third", Real: "third-1"}}}
		a.mu.Unlock()
	}
	again := func(k *keeper) {
		k.stopApp()
		k.before = models
		k.boot()
	}
	for name, meanwhile := range map[string]func(k *keeper, relink func()){
		"nothing else":          func(_ *keeper, relink func()) { relink() },
		"the connection breaks": func(k *keeper, relink func()) { k.hs.CloseClientConnections(); relink() },
		"the server restarts":   func(k *keeper, relink func()) { k.open(); k.hs.CloseClientConnections(); relink() },
		"the app restarts":      func(k *keeper, _ func()) { again(k) },
		"the app restarts late": func(k *keeper, relink func()) { relink(); again(k) },
	} {
		t.Run(name, func(t *testing.T) {
			k := busyBehind(t)
			models(k.app)
			say := func(text, model string) {
				t.Helper()
				if code, why := k.do(k.phone, "POST", "/api/sessions/"+k.id+"/messages", map[string]string{"text": text, "account": "c", "model": model}, nil); code != 204 {
					t.Fatal(code, why)
				}
			}
			rule := func(model, to string) {
				t.Helper()
				ok(t, k.app.Change("me", true, false, wire.Change{Folder: filepath.Join(k.dir, "work"), Account: "c", Model: model, What: wire.Who, To: to}))
			}
			rule("third-1", wire.Asks)
			say("two (waits)", "")
			eventually(t, "the second is at work", func() bool { return k.times("two") == 1 })
			say("answer three", "other")
			say("answer four", "")
			four := store.CommandID(k.last(wire.User))
			say("answer five", "third")
			eventually(t, "the agent has the fourth", func() bool { return k.app.opt.Agent.Knows(k.id, four) })
			eventually(t, "the fifth waits", k.waits(5))
			rule("other-1", wire.No)
			eventually(t, "it is linked", func() bool { return k.app.LinkState() == Linked })

			done, first := make(chan struct{}), true
			k.app.mu.Lock()
			relink := k.app.relink
			k.app.relink = func() {
				if first {
					first = false
					go func() {
						defer close(done)
						say("answer six", "") // on the link that is there still
						time.Sleep(200 * time.Millisecond)
						meanwhile(k, relink)
					}()
				}
			}
			k.app.mu.Unlock()
			ok(t, os.WriteFile(filepath.Join(k.dir, "heard.goes"), nil, 0o600))
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("nothing was given back")
			}
			eventually(t, "the fourth is answered", func() bool { return k.times("four") == 1 })
			eventually(t, "the fifth is asked about", func() bool { return k.asks() == 1 })
			if n := k.times("five") + k.times("six"); n != 0 {
				t.Errorf("before the answer: heard %q", k.heard())
			}
			k.app.answered(k.id, asking(t, k.app), true, true)
			eventually(t, "the last is answered", func() bool {
				return k.times("six") == 1 && !k.app.opt.Agent.Working(k.id) && len(k.app.preparing()) == 0
			})
			if got, want := k.heard(), []string{"answer four", "answer five", "answer six"}; !slices.Equal(got[len(got)-3:], want) || k.times("answer") != 3 {
				t.Errorf("heard %q", got)
			}
			told := func() (n int) {
				for _, ev := range k.events(k.phone, k.id) {
					if strings.Contains(ev.Text, "this account may not work in this folder") {
						n++
					}
				}
				return n
			}
			eventually(t, "the reason is told", func() bool { return told() == 1 })
			if n := k.count(wire.User); n != 6 {
				t.Errorf("the conversation has %d messages", n)
			}
		})
	}
}

// asks counts what the app asks a person now.
func (k *keeper) asks() int {
	k.app.mu.Lock()
	defer k.app.mu.Unlock()
	return len(k.app.asks)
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

// stillServes checks that an agent is still there with what it runs in the background, and that
// nobody heard of an end of that.
func stillServes(t *testing.T, a *App, session, when string) {
	t.Helper()
	if !slices.Contains(a.opt.Agent.AtWork(), session) {
		t.Errorf("%s: what ran in the background is gone", when)
	}
	for _, ev := range (&memoryTest{App: a, t: t}).events(session) {
		if ev.Kind == wire.Stopped || ev.Kind == wire.Tool && strings.HasPrefix(ev.Text, "end what still ran in the background") {
			t.Errorf("%s: %s %s", when, ev.Kind, ev.Text)
		}
	}
}

// ends gives what the turns and messages of a session ended with.
func ends(a *App, session string) (all []string) {
	for _, ev := range (&memoryTest{App: a}).events(session) {
		if ev.Kind == wire.Done || ev.Kind == wire.Stopped {
			all = append(all, ev.Text)
		}
	}
	return all
}

// ---- Files of skills that do not get in the sandbox ----

// Only the message that needs them is refused, or stopped by a person. The agent stays.
func TestFilesThatDoNotGetInTheSandboxEndNoWork(t *testing.T) {
	const s = "skills0001"
	for _, how := range []string{"fails", "holds"} {
		t.Run(how, func(t *testing.T) {
			b := newBoxed(t)
			b.n.brings("paint", "1")
			b.says("model-b", "a serve (goes)")
			b.hears("a serve")
			b.rests()
			stillServes(t, b.App, s, "at first")

			b.n.brings("paint", "2")
			asks := func() int { return strings.Count(b.calls(), "/opt/box/skills") }
			before := asks()
			b.put(how)
			b.says("model-b", "b (ends)")
			b.until("Docker is asked", func() bool { return asks() > before })
			if how == "holds" {
				b.halt(s)
			}
			b.rests()
			b.until("the message has an end", func() bool { return len(ends(b.App, s)) == 2 })
			want := map[string]string{"fails": "the files of your skills could not be put in the sandbox; send this again"}[how]
			if got := ends(b.App, s); len(got) != 2 || got[1] != want {
				t.Errorf("the ends are %q", got)
			}
			stillServes(t, b.App, s, "after it")

			b.take(how)
			b.says("model-b", "c (ends)")
			b.hears("c")
			b.rests()
			if got := b.lies(); got != "paint 2" {
				t.Errorf("then %q lies ready", got)
			}
			if slices.ContainsFunc(b.n.heard(), func(x string) bool { return strings.Contains(x, "b (") }) {
				t.Error("the agent got the message without the files")
			}
			stillServes(t, b.App, s, "after the next message")
		})
	}
}

// Docker can do what it was asked and still give an error. What may lie in the sandbox then is
// known, so a skill that is closed or removed later loses its files there as always.
func TestFilesThatMayBeThereGoWithTheirSkill(t *testing.T) {
	for how, goes := range map[string]func(n *noted){
		"closed":  func(n *noted) { n.brings("sing", "1", "chatgpt") },
		"removed": func(n *noted) { n.changes(wire.Note{Kind: wire.Skill, Name: "sing", Gone: true}) },
	} {
		t.Run(how, func(t *testing.T) {
			const s = "skills0001"
			b := newBoxed(t)
			b.n.brings("paint", "1")
			b.says("model-b", "a (waits)") // so that the next message goes in the same sandbox
			b.hears("a")
			has := b.boxNames()[s]
			b.n.brings("sing", "1")
			b.says("model-b", "b (ends)")
			b.until("it waits", func() bool { return len(b.preparing()) == 0 })
			b.put("unsure")
			ok(t, os.WriteFile(b.heard+".goes", nil, 0o600))
			b.until("the message is refused", func() bool { return len(ends(b.App, s)) == 2 })
			if got := b.lies(); got != "paint 1; sing 1" {
				t.Fatalf("the test proves nothing: %q lies ready", got)
			}
			b.take("unsure")
			goes(b.n)
			b.n.learns()
			b.until("its files go", func() bool { return b.lies() == "paint 1" })
			if !b.opt.Agent.Has(s, "o") || b.boxNames()[s] != has {
				t.Error("it is not the sandbox of before")
			}
		})
	}
}

// What a message that did not go out had to tell of the notes comes with the next one.
func TestAStopBeforeTheFilesAreThereLosesNoNews(t *testing.T) {
	const s = "skills0001"
	b := newBoxed(t)
	b.n.brings("paint", "1")
	b.says("model-b", "a (waits)")
	b.hears("a")
	b.n.brings("paint", "2")
	b.n.changes(wire.Note{Kind: wire.Instructions, Text: "be kind\nrule two"})
	b.says("model-b", "b (ends)")
	b.until("it waits", func() bool { return len(b.preparing()) == 0 })
	before := strings.Count(b.calls(), "/opt/box/skills")
	b.put("holds")
	ok(t, os.WriteFile(b.heard+".goes", nil, 0o600))
	b.until("Docker is asked", func() bool { return strings.Count(b.calls(), "/opt/box/skills") > before })
	b.halt(s)
	b.rests()
	b.take("holds")
	b.says("model-b", "c (ends)")
	b.hears("c")
	b.rests()
	list := append(b.n.heard(), b.n.briefs()...)
	if !slices.ContainsFunc(list, func(x string) bool { return strings.Contains(x, "rule two") }) {
		t.Errorf("the agent never hears of the change: %q", b.n.heard())
	}
}

// Docker can be silent when the app closes, while a closed skill waits to lose its files.
func TestTheAppClosesWhileDockerIsSilent(t *testing.T) {
	b := newBoxed(t)
	b.n.brings("paint", "1")
	b.n.brings("sing", "1")
	b.says("model-b", "a (ends)")
	b.hears("a")
	b.rests()
	b.n.brings("sing", "2")
	before := strings.Count(b.calls(), "/opt/box/skills")
	b.put("holds")
	b.says("model-b", "b (ends)")
	b.until("Docker is asked", func() bool { return strings.Count(b.calls(), "/opt/box/skills") > before })
	b.n.brings("paint", "1", "chatgpt")
	b.n.learns()
	b.Quit()
	over := make(chan struct{})
	go func() { b.works.pending.Wait(); close(over) }()
	select {
	case <-over:
	case <-time.After(5 * time.Second):
		t.Error("the app waits for Docker")
	}
	b.take("holds")
}

// ---- A message for another account ----

// The agent at rest only makes way once nothing stands in the way of the message.
func TestAMessageThatCannotBeginEndsNoWork(t *testing.T) {
	for how, does := range map[string]func(n *noted) (mend func()){
		"the notes cannot be read": func(n *noted) func() {
			away := func(is bool) { n.mu.Lock(); n.away = is; n.mu.Unlock() }
			away(true)
			return func() { away(false) }
		},
		"git takes its copy for another one": func(n *noted) func() {
			work, other := filepath.Join(n.dir, "work"), filepath.Join(n.dir, "other copy")
			gitIn(n.t, work, "worktree", "add", "-q", "--detach", other)
			link := filepath.Join(n.a.works.get("s").Dir, ".git")
			was, err := os.ReadFile(link)
			ok(n.t, err)
			wrong, err := os.ReadFile(filepath.Join(other, ".git"))
			ok(n.t, err)
			ok(n.t, os.WriteFile(link, wrong, 0o600))
			return func() { ok(n.t, os.WriteFile(link, was, 0o600)) }
		},
	} {
		t.Run(how, func(t *testing.T) {
			n := newNoted(t, wire.Claude)
			work := filepath.Join(n.dir, "work")
			gitIn(t, work, "init", "-q", "-b", "main")
			gitIn(t, work, "commit", "-q", "--allow-empty", "-m", "first")
			n.says("a serve (goes)")
			stillServes(t, n.a, "s", "at first")
			mend := does(n)
			n.who = "o"
			n.gives(wire.User, "b (ends)")
			if got := ends(n.a, "s"); len(got) != 2 || got[1] == "" {
				t.Errorf("the ends are %q", got)
			}
			stillServes(t, n.a, "s", "after the refusal")
			if w := n.a.works.get("s"); w.Account != "c" {
				t.Errorf("the session goes by %s", w.Account)
			}
			mend()
			n.gives(wire.User, "c (ends)")
			eventually(t, "the other one is at work", func() bool { return n.a.opt.Agent.Has("s", "o") })
		})
	}
	t.Run("no sign-in for the sandbox", func(t *testing.T) {
		const s = "skills0001"
		b := newBoxed(t)
		b.keep(func(c *Config) {
			c.Accounts = append(c.Accounts, agent.Account{ID: "x", Name: "Other seat", Kind: wire.Claude, Dir: folder(t, b.here, "other")})
			c.Folders[0].Who["x"] = wire.Rule{Write: wire.Yes}
		})
		b.says("model-b", "a serve (goes)")
		b.hears("a serve")
		b.rests()
		x := b.cfg.Accounts[len(b.cfg.Accounts)-1]
		b.prepare(t.Context(), wire.Command{Session: s, Folder: b.work, Account: "x", Place: wire.Sandbox, Text: "b (ends)"},
			agent.Job{Session: s, Message: "b", Folder: b.work, Account: x})
		b.until("it is refused", func() bool { return len(ends(b.App, s)) == 2 })
		if got := ends(b.App, s); !strings.Contains(got[len(got)-1], "did not sign in for the sandbox") {
			t.Errorf("the ends are %q", got)
		}
		stillServes(t, b.App, s, "after the refusal")
	})
}

// ---- A skill that was removed ----

// Who sent the message hears why it did not go. What waited behind it comes again.
func TestAMessageWithARemovedSkillHearsWhy(t *testing.T) {
	n := newNoted(t, wire.Claude)
	n.skill("paint")
	n.gives(wire.User, "a (waits)")
	n.message("a")
	first, second := n.gives(wire.User, "/paint b (ends)"), n.gives(wire.User, "c (ends)")
	n.changes(wire.Note{Kind: wire.Skill, Name: "paint", Gone: true})
	n.learns()
	n.goes()
	taken := func(id string) bool {
		n.a.mu.Lock()
		defer n.a.mu.Unlock()
		return n.a.taken["s"+id]
	}
	eventually(t, "what waited behind it comes again", func() bool { return !taken(second) })
	eventually(t, "who sent it hears why", func() bool { return len(ends(n.a, "s")) == 2 })
	if got := ends(n.a, "s"); got[1] != "the skill paint was removed while this message waited; send it again" {
		t.Errorf("the ends are %q", got)
	}
	if !taken(first) {
		t.Error("it comes again, without the reason")
	}
	n.names("all messages", strings.Join(n.heard(), "\n"), "b (ends)", false)
}
