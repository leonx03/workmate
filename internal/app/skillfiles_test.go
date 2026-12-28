package app

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/wire"
)

// brings changes a skill that has a file, which says which version it is.
func (n *noted) brings(name, version string, models ...string) {
	n.changes(wire.Note{Kind: wire.Skill, Name: name, About: "about " + name, Text: "text of " + name, Models: models, Files: []wire.NoteFile{{Path: "lib/say.sh", Text: version}}})
}

func (n *noted) at() string { return n.a.skillsAt("s", wire.Direct) }

// lying gives the skills with files that lie ready in a folder, as "name version", and
// tells it when one is not whole.
func lying(dir string) string {
	list := []string{}
	names, _ := os.ReadDir(dir)
	for _, x := range names {
		all := map[string]string{}
		filepath.WalkDir(filepath.Join(dir, x.Name()), func(at string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				b, _ := os.ReadFile(at)
				rel, _ := filepath.Rel(filepath.Join(dir, x.Name()), at)
				all[filepath.ToSlash(rel)] = string(b)
			}
			return nil
		})
		text := x.Name() + " " + all["lib/say.sh"]
		if len(all) != 2 || !strings.Contains(all["SKILL.md"], "text of "+x.Name()) {
			text += " with " + strings.Join(slices.Sorted(maps.Keys(all)), ", ")
		}
		list = append(list, text)
	}
	return strings.Join(list, "; ")
}

func (n *noted) lie(what, want string) {
	n.t.Helper()
	if got := lying(n.at()); got != want {
		n.t.Errorf("%s: %q lies ready, want %q", what, got, want)
	}
}

func (n *noted) become(what, want string) {
	n.t.Helper()
	eventually(n.t, what+": "+want, func() bool { return lying(n.at()) == want })
}

// same remembers a file, and tells later whether nobody touched it.
func (n *noted) same(file string) (still func()) {
	n.t.Helper()
	was, err := os.Stat(filepath.Join(n.at(), file))
	if err != nil {
		n.t.Fatal(err)
	}
	return func() {
		n.t.Helper()
		if now, err := os.Stat(filepath.Join(n.at(), file)); err != nil || !os.SameFile(was, now) || !was.ModTime().Equal(now.ModTime()) {
			n.t.Errorf("%s was touched: %v", file, err)
		}
	}
}

// The files of a skill are there for as long as the model of the session may have it.
func TestTheFilesOfAClosedSkillGo(t *testing.T) {
	for _, kind := range []string{wire.Claude, wire.OpenAI} {
		others := "chatgpt"
		if kind == wire.OpenAI {
			others = "claude"
		}
		closed := func(n *noted) { n.brings("paint", "1", others); n.learns() }
		removed := func(n *noted) { n.changes(wire.Note{Kind: wire.Skill, Name: "paint", Gone: true}); n.learns() }
		for what, does := range map[string]func(n *noted){"closed": closed, "removed": removed, "another session heard of it": func(n *noted) {
			n.brings("paint", "1", others)
			if _, err := n.a.notes(t.Context(), n.command(wire.User, "", "").Folder, false); err != nil {
				n.t.Fatal(err)
			}
			n.learns() // the list for one folder does not name what does not count there
		}} {
			for _, when := range []string{"during a turn", "at rest"} {
				t.Run(what+" "+when+", "+kind, func(t *testing.T) {
					n := newNoted(t, kind)
					n.brings("paint", "1")
					n.brings("sing", "1")
					n.gives(wire.User, "a (waits)")
					n.message("a")
					n.lie("in the turn", "paint 1; sing 1")
					still := n.same("sing/lib/say.sh")
					if when == "at rest" {
						n.goes()
						n.rests()
					}
					does(n)
					n.become("soon after", "sing 1")
					still()
					if when != "at rest" {
						n.goes()
						n.rests()
					}
					n.brings("paint", "2")
					n.says("b (ends)")
					n.lie("once it is open again", "paint 2; sing 1")
					still()
				})
			}
		}
	}
}

// A message that waits changes nothing of what the turn before it uses.
func TestAWaitingMessageLeavesTheFiles(t *testing.T) {
	for _, kind := range []string{wire.Claude, wire.OpenAI} {
		begin := func(t *testing.T) *noted {
			n := newNoted(t, kind)
			n.a.mu.Lock()
			n.a.usage["c"] = wire.Account{ID: "c", Models: []wire.Model{{ID: "model-b"}, {ID: "model-c"}}}
			n.a.mu.Unlock()
			n.brings("both", "1")
			n.brings("mine", "1", "model-b")
			n.brings("other", "1", "model-c")
			n.with("model-b", "a (waits)")
			n.message("a")
			n.talk = "talk"
			n.lie("in the first turn", "both 1; mine 1")
			return n
		}
		t.Run("for another model, "+kind, func(t *testing.T) {
			n := begin(t)
			still := n.same("both/lib/say.sh")
			n.brings("both", "2")
			n.with("model-c", "b (waits)")
			n.lie("while it waits", "both 1; mine 1")
			still()
			n.goes()
			n.message("b")
			n.lie("in its turn", "both 2; other 1")
			n.goes()
			n.rests()
		})
		t.Run("closed while it waits, "+kind, func(t *testing.T) {
			n := begin(t)
			n.with("model-c", "b (ends)")
			n.brings("other", "1", "model-b")
			n.learns()
			n.goes()
			n.rests()
			n.message("b")
			n.lie("in its turn", "both 1")
		})
		t.Run("taken back, "+kind, func(t *testing.T) {
			n := begin(t)
			n.brings("both", "2")
			id := n.with("model-c", "b (ends)")
			n.a.halt("s", id)
			n.lie("after that", "both 1; mine 1")
			n.goes()
			n.rests()
			n.lie("after the turn", "both 1; mine 1")
			if slices.ContainsFunc(n.heard(), func(s string) bool { return strings.Contains(s, "b (ends)") }) {
				t.Error("it was not taken back")
			}
		})
		t.Run("for another account, "+kind, func(t *testing.T) {
			n := begin(t)
			mine, others := "claude", "chatgpt"
			if kind == wire.OpenAI {
				mine, others = others, mine
			}
			n.brings("mine", "1", mine)
			n.brings("other", "1", others)
			n.who, n.talk = "o", ""
			n.gives(wire.User, "b (ends)")
			n.lie("while the first one is busy", "both 1; mine 1")
			n.goes()
			n.rests()
			n.talk = ""
			n.says("c (ends)")
			n.message("c")
			n.lie("in its turn", "both 1; other 1")
		})
		t.Run("opened, "+kind, func(t *testing.T) {
			n := begin(t)
			n.brings("other", "1")
			n.learns()
			n.with("model-b", "b (ends)")
			n.goes()
			n.rests()
			n.message("b")
			n.lie("with the next message", "both 1; mine 1; other 1")
		})
	}
}

// with gives a message for a model.
func (n *noted) with(model, text string) (id string) {
	n.t.Helper()
	c := n.command(wire.User, text[:1], text)
	c.Model = model
	n.a.do(n.t.Context(), c)
	eventually(n.t, text+" is on its way", func() bool { return len(n.a.preparing()) == 0 })
	return wire.User + ":" + c.ID
}

// Each session has its own files, and closing a skill for one model leaves those of another.
func TestEachSessionKeepsItsOwnFiles(t *testing.T) {
	n := newNoted(t, wire.Claude)
	n.brings("paint", "1")
	from, list := n.a.heard(), slices.DeleteFunc(slices.Clone(n.list), func(x wire.Note) bool { return len(x.Files) == 0 })
	for s, model := range map[string]string{"s": "model-b", "s2": "model-c"} {
		if err := n.a.layFiles(t.Context(), s, wire.Direct, from, wire.Claude, model, list); err != nil {
			t.Fatal(err)
		}
	}
	n.brings("paint", "1", "model-c")
	n.learns()
	n.become("the one that may not", "")
	if got := lying(n.a.skillsAt("s2", wire.Direct)); got != "paint 1" {
		t.Errorf("the other one has %q", got)
	}
	n.a.dropFiles("s2")
	if _, err := os.Lstat(n.a.skillsAt("s2", wire.Direct)); err == nil {
		t.Error("they stay after the session")
	}
}

// What lies there from before the app started goes, and what a turn got since stays.
func TestOldFilesOfSkillsGoAtTheStart(t *testing.T) {
	n := newNoted(t, wire.Claude)
	made(t, n.a.skillsAt("old", wire.Direct), "paint", "SKILL.md")
	n.brings("paint", "1")
	n.says("a (ends)")
	n.a.sweepFiles()
	n.lie("after the start", "paint 1")
	if _, err := os.Lstat(n.a.skillsAt("old", wire.Direct)); err == nil {
		t.Error("the old ones stay")
	}
}

// Nothing outside the folder of the session changes, whatever a link in there leads to.
func TestNoLinkLeadsOutOfTheFilesOfASkill(t *testing.T) {
	for kind, link := range links() {
		t.Run(kind, func(t *testing.T) {
			n := newNoted(t, wire.Claude)
			far := made(t, n.dir, "far", "lib", "say.sh")
			out := filepath.Dir(filepath.Dir(far))
			kept := func(what string) {
				t.Helper()
				if b, err := os.ReadFile(far); err != nil || string(b) != "MADE-UP" {
					t.Errorf("%s: %q, %v", what, b, err)
				}
			}
			n.brings("paint", "1")
			n.brings("sing", "1")
			n.says("a (ends)")
			link(t, out, filepath.Join(n.at(), "paint", "more"))
			n.brings("paint", "1", "chatgpt")
			n.learns()
			n.become("closed, with a link in it", "sing 1")
			kept("closed")

			if err := os.RemoveAll(filepath.Join(n.at(), "sing", "lib")); err != nil {
				t.Fatal(err)
			}
			link(t, filepath.Dir(far), filepath.Join(n.at(), "sing", "lib"))
			n.says("b (ends)")
			n.lie("a link in the place of a folder", "sing 1")
			kept("a folder")

			if err := os.RemoveAll(n.at()); err != nil {
				t.Fatal(err)
			}
			link(t, out, n.at())
			n.says("c (ends)")
			n.lie("a link in the place of all", "sing 1")
			kept("all")
		})
	}
}

// In the sandbox the same holds, and a turn without a change asks nothing of Docker.
func TestTheFilesOfSkillsInTheSandbox(t *testing.T) {
	d := newDockerTest(t)
	heard := filepath.Join(d.here, "heard")
	if err := os.WriteFile(filepath.Join(d.here, "agent"), []byte(heard), 0o600); err != nil {
		t.Fatal(err)
	}
	d.keep(func(c *Config) { c.Folders[0].Who["o"] = wire.Rule{Write: wire.Yes} })
	work := d.cfg.Folders[0].Path
	gitIn(t, work, "init", "-q", "-b", "main")
	gitIn(t, work, "commit", "-q", "--allow-empty", "-m", "first")
	n := &noted{t: t, a: d.App, dir: d.here}
	d.opt.Client.Transport = trip(n.answers)
	n.brings("both", "1")
	n.brings("mine", "1", "model-b")
	n.brings("other", "1", "model-c")

	say := func(model, text string) {
		t.Helper()
		id := wire.User + ":" + text[:1]
		d.held.join("skills0001", id, false)
		d.prepare(t.Context(), wire.Command{Session: "skills0001", Folder: work, Account: "o", Place: wire.Sandbox, Model: model, Text: text},
			agent.Job{Session: "skills0001", Message: id, Folder: work, Account: d.cfg.Accounts[1], Model: model})
	}
	in := filepath.Join(d.here, "skills")
	is := func(what, want string) {
		t.Helper()
		if got := lying(in); got != want {
			t.Errorf("%s: %q lies ready, want %q", what, got, want)
		}
	}
	asked := func() int { return strings.Count(d.calls(), "/opt/box/skills") }
	goes := func() {
		t.Helper()
		if err := os.WriteFile(heard+".goes", nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hears := func(text string) { // each step in the sandbox starts a program
		t.Helper()
		d.until("the agent hears "+text, func() bool {
			return slices.ContainsFunc(n.heard(), func(s string) bool { return strings.Contains(s, text+" (") })
		})
	}
	say("model-b", "a (waits)")
	hears("a")
	is("in the first turn", "both 1; mine 1")

	n.brings("both", "2")
	say("model-c", "b (waits)")
	d.until("it waits", func() bool { return len(d.preparing()) == 0 })
	is("while another one waits", "both 1; mine 1")
	n.brings("mine", "1", "model-c")
	n.learns()
	d.until("a closed one goes", func() bool { return lying(in) == "both 1" })
	goes()
	hears("b")
	is("in its turn", "both 2; other 1")
	before := asked()
	say("model-c", "c (ends)")
	goes()
	hears("c")
	is("in the last turn", "both 2; mine 1; other 1")
	d.until("it rests", func() bool { return !d.opt.Agent.Working("skills0001") })
	if got := asked() - before; got != 1 {
		t.Errorf("one change came with %d questions to Docker", got)
	}
	say("model-c", "d (ends)") // with a new agent, as its instructions changed
	hears("d")
	d.until("it rests again", func() bool { return !d.opt.Agent.Working("skills0001") })
	before = asked()
	say("model-c", "e (ends)")
	hears("e")
	if asked() != before {
		t.Error("a turn without a change asks Docker")
	}

	// A sandbox that does not do it: the person hears it once, and it is tried again.
	told := func() (list []string) {
		for _, ev := range d.events("skills0001") {
			if strings.Contains(ev.Text, d.here) {
				t.Errorf("it names a place on this computer: %q", ev.Text)
			}
			if ev.Kind == wire.Tool && strings.HasPrefix(ev.Text, "take away") {
				list = append(list, ev.Text)
			}
		}
		return list
	}
	d.put("fails")
	n.brings("mine", "1", "model-b")
	n.learns()
	d.until("the person hears it", func() bool { return slices.Equal(told(), []string{"take away the files of the skill mine"}) })
	d.closeFiles()
	if got := told(); len(got) != 1 {
		t.Errorf("the person hears it more than once: %q", got)
	}
	d.take("fails")
	d.closeFiles()
	is("tried again", "both 2; other 1")

	// One that takes long holds up only the turn that needs it.
	d.put("holds")
	n.brings("both", "3")
	before = asked()
	say("model-c", "f (ends)")
	d.until("it is asked", func() bool { return asked() > before })
	began := time.Now()
	d.say("another001", wire.Direct)
	d.until("another session begins", func() bool { return slices.Contains(d.opt.Agent.Live(), "another001") })
	d.halt("another001")
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("another session waited %v", took)
	}
	if slices.ContainsFunc(n.heard(), func(s string) bool { return strings.Contains(s, "f (") }) {
		t.Error("the message came before the files")
	}
	d.take("holds")
	hears("f")
	is("after that", "both 3; other 1")

	d.put("fails")
	n.brings("both", "4")
	say("model-c", "g (ends)")
	if why := d.stopped("skills0001"); why != "the files of your skills could not be put in the sandbox; send this again" {
		t.Errorf("the turn ends with %q", why)
	}
	told()
	if _, err := os.Lstat(filepath.Join(work, git.Dir, "skills")); err == nil {
		t.Error("something lies in the folder")
	}
}
