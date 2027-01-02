package app

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
)

// renaming is a folder with all that can belong to one: a repository with work in each state, a
// session with a copy of its own, a copy that a person made elsewhere, a repository in it of
// which a copy waits in a deleted folder, rules of a folder in it, a yes for a place in it, an
// update that was built in it, and instructions. Beside it is another folder.
type renaming struct {
	*keeper
	from, to string
	copied   string            // the copy of the session, from the folder on
	apart    string            // the copy of a person
	less     bool              // a right was taken away
	seenWork map[string]string // of each place with work, from the folder on, how git sees it
	place    bool              // it gets a place in another folder, and not another name
	outer    bool              // no linked folder is around it until then
	keep     bool              // and keeps the rules that count now
}

// movesElsewhere has newRenaming make one for another place, and movesInside one that no linked folder is
// around until then. Tests of a new name run once more with them.
var movesElsewhere, movesInside = false, false

func alsoElsewhere(t *testing.T, test func(*testing.T)) {
	t.Helper()
	t.Cleanup(func() { movesElsewhere = false }) // after its parts that go side by side
	movesElsewhere = true
	test(t)
}

func alsoInside(t *testing.T, test func(*testing.T)) {
	t.Helper()
	t.Cleanup(func() { movesInside = false })
	movesInside = true
	alsoElsewhere(t, test)
}

// quickShifts lets an app try a rename again soon. It changes nothing if that is so already.
func quickShifts(t *testing.T) {
	was, was2 := shiftAgain, shiftTry
	if was == 50*time.Millisecond {
		return
	}
	shiftAgain, shiftTry = 50*time.Millisecond, time.Second
	t.Cleanup(func() { shiftAgain, shiftTry = was, was2 })
}

// sideBySide runs a part of a test beside the other parts, in a program of its own. So it has for
// itself what there is once in a program: the settings of this package, the home folder, and the
// lock under which git lets a folder go to another place. With one lock for all, a busy computer
// refused the move of one part for as long as another was at work.
func sideBySide(t *testing.T, name string, part func(t *testing.T)) {
	t.Helper()
	const only = "WORKMATE_TEST_PART"
	t.Run(name, func(t *testing.T) {
		if os.Getenv(only) == t.Name() {
			part(t)
			return
		}
		t.Parallel()
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, x := range strings.Split(t.Name(), "/") {
			names = append(names, "^"+regexp.QuoteMeta(x)+"$")
		}
		args := []string{"-test.v", "-test.run=" + strings.Join(names, "/")}
		if end, is := t.Deadline(); is { // it says where it hangs, before this one is cut off
			args = append(args, "-test.timeout="+max(time.Until(end)-10*time.Second, time.Second).String())
		}
		cmd := exec.CommandContext(t.Context(), self, args...)
		cmd.Env = append(os.Environ(), only+"="+t.Name())
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "--- PASS: "+t.Name()+" ") {
			t.Errorf("%v\n%s", err, out)
		}
	})
}

func newRenaming(t *testing.T, change ...func(*keeper)) *renaming {
	t.Helper()
	quickShifts(t)
	// The look before a press may take as long as the one after it. With the 9.5 seconds that a person
	// waits it is not done on a busy computer, and then the press only says that there is more to see.
	was := moveTime
	moveTime = shiftLook
	t.Cleanup(func() { moveTime = was })
	place, outer := movesElsewhere, movesInside
	k := newKeeper(t, append(change, func(k *keeper) {
		k.before = func(a *App) { a.update.times = quick }
		if place && !outer {
			k.work = filepath.Join(k.dir, "one", "work")
		}
	})...)
	x := &renaming{keeper: k, from: k.work, to: filepath.Join(k.dir, "job"), apart: filepath.Join(k.dir, "by-hand"), place: place, outer: outer, keep: outer}
	if place {
		x.to = filepath.Join(k.dir, "two", "work")
		if !outer {
			linkDirect(t, k.app, filepath.Join(k.dir, "one"))
		}
		linkDirect(t, k.app, folder(t, k.dir, "two"))
	}
	linkDirect(t, k.app, folder(t, k.dir, "workshop")) // it only begins with the same name
	ok(t, k.app.LinkFolder(folder(t, x.from, "part", "deep")))
	k.app.repos.pending.Wait()

	gitIn(t, x.from, "init", "-q", "-b", "main")
	for _, set := range [][2]string{{"user.name", "me"}, {"user.email", "me@example.com"}, {"core.autocrlf", "false"}} {
		gitIn(t, x.from, "config", set[0], set[1])
	}
	write(t, "one\n", x.from, "a.txt")
	write(t, "one\n", x.from, "b.txt")
	gitIn(t, x.from, "add", ".")
	gitIn(t, x.from, "commit", "-qm", "one")
	gitIn(t, x.from, "worktree", "add", "-q", "-b", "by-hand", x.apart)
	k.begin("answer one (ends)")
	eventually(t, "a turn is done", func() bool { return k.count(wire.Done) == 1 })
	x.copied, _ = filepath.Rel(x.from, k.app.works.get(k.id).Dir)
	if name, _ := ownBranch(k.id); x.copied != filepath.Join(git.Dir, name) {
		t.Fatalf("the session has its copy in %q", x.copied)
	}

	// Another repository in it, that waits in a deleted folder with a copy.
	old := folder(t, x.from, "part", "old")
	gitIn(t, old, "init", "-q", "-b", "main")
	gitIn(t, old, "commit", "-q", "--allow-empty", "-m", "of the old one")
	gitIn(t, old, "worktree", "add", "-q", "-b", "inner", filepath.Join(old, "inner"))
	for _, at := range []string{x.from, filepath.Join(x.from, x.copied), x.apart, old, filepath.Join(old, "inner")} {
		write(t, "only here\n", at, "c.txt")
		gitIn(t, at, "add", "c.txt")
		gitIn(t, at, "commit", "-qm", "only here")
		write(t, "staged\n", at, "c.txt")
		gitIn(t, at, "add", "c.txt")
		write(t, "not staged\n", at, "c.txt")
		write(t, "nobody knows it\n", at, "d.txt")
	}
	ok(t, k.app.DeleteFolder(t.Context(), old, nil))
	k.app.works.change(k.id, func(w *work) {
		w.Reads, w.Allow = []string{filepath.Join(x.from, "part")}, append(slices.Clone(w.Allow), "c "+kinds.Folder+filepath.Join(x.from, "part"))
	})
	ok(t, ready.Offer{ID: "o", App: ready.File{Path: filepath.Join(k.dir, "app", "workmate")}, New: ready.File{Path: filepath.Join(x.from, "bin", "new"), Sum: "1"},
		Program: ready.File{Path: filepath.Join(x.from, "bin", "program"), Sum: "2"}, Dir: x.from}.Write(k.app.opt.Dir))
	x.writes(wire.Note{Kind: wire.Instructions, Folder: x.called(x.from), Text: "be kind"})
	x.writes(wire.Note{Kind: wire.MemoryNote, Folder: x.called(x.from), Name: "colour", About: "the colour", Text: "blue"})
	x.agree(x.from)
	x.seenWork = x.seen(x.from)
	return x
}

func (x *renaming) writes(n wire.Note) {
	x.t.Helper()
	if code, text := x.do(x.phone, "POST", "/api/notes", wire.NoteChange{Note: n}, nil); code != 200 {
		x.t.Fatal(code, text)
	}
}

// agree checks that the files of the folder say what the server has, and that none looks changed.
func (x *renaming) agree(folder string) {
	x.t.Helper()
	for range 2 {
		if list, err := x.app.Drafts(x.t.Context()); err != nil || len(list) > 0 {
			x.t.Errorf("changed look %+v %v", list, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(folder, git.Dir, "instructions.md")); err != nil || !strings.Contains(string(b), "be kind") {
		x.t.Errorf("the instructions in %s: %q %v", folder, b, err)
	}
}

// seen gives how git sees the work in each place.
func (x *renaming) seen(top string) map[string]string {
	x.t.Helper()
	out := map[string]string{}
	bin := ""
	for _, d := range x.app.Config().Deleted {
		bin = filepath.Join(d.Dir, filepath.Base(d.Path))
	}
	for name, at := range map[string]string{"folder": top, "copy": filepath.Join(top, x.copied), "by hand": x.apart, "deleted": bin} {
		s := ""
		for _, args := range [][]string{{"status", "--porcelain=v1", "-uall", "--branch"}, {"diff"}, {"diff", "--cached"}, {"log", "--all", "--format=%H %D"}, {"fsck", "--no-progress"}} {
			s += gitIn(x.t, at, args...) + "\n"
		}
		b, err := os.ReadFile(filepath.Join(at, "d.txt"))
		if out[name] = s + string(b); err != nil {
			x.t.Error(err)
		}
	}
	return out
}

func (x *renaming) sameWork(top string) {
	x.t.Helper()
	now := x.seen(top)
	for name, was := range x.seenWork {
		if now[name] != was {
			x.t.Errorf("the work in %q is\n%s\nand it was\n%s", name, now[name], was)
		}
	}
	// And git knows each copy at its place, so that it forgets none.
	list := onePath(gitIn(x.t, top, "worktree", "list", "--porcelain"))
	for _, at := range []string{top, filepath.Join(top, x.copied), x.apart} {
		if real, err := filepath.EvalSymlinks(at); err != nil || !strings.Contains(list, "worktree "+onePath(real)+"\n") {
			x.t.Errorf("git does not know %s: %s", at, list)
		}
	}
	if strings.Contains(list, "prunable") {
		x.t.Errorf("git would forget a copy: %s", list)
	}
}

// moves asks for the new name as the page will.
func (x *renaming) moves() (code int, out Moved) {
	x.t.Helper()
	code, text := inWindow(x.app, "POST", "/app/folder/move", x.wants(), &out)
	if out.Path == "" {
		x.t.Logf("%d %s", code, text)
	}
	return code, out
}

// wants is what the page sends. For another place it has what a person saw.
func (x *renaming) wants() map[string]any {
	x.t.Helper()
	q := map[string]any{"path": x.from, "name": filepath.Base(x.to)}
	if x.place {
		q["in"], q["keep"] = filepath.Dir(x.to), x.keep
		var saw ToMove
		if code, _ := inWindow(x.app, "GET", "/app/folder/move?"+x.query(), nil, &saw); code == 200 {
			q["saw"] = saw
		}
	}
	return q
}

func (x *renaming) query() string {
	q := url.Values{"path": {x.from}, "name": {filepath.Base(x.to)}}
	if x.place {
		q.Set("in", filepath.Dir(x.to))
		if x.keep {
			q.Set("keep", "1")
		}
	}
	return q.Encode()
}

// called gives how the server names the folder at a place.
func (x *renaming) called(top string) string {
	if x.place && filepath.Dir(top) != x.dir {
		return filepath.Base(filepath.Dir(top)) + "/" + filepath.Base(top)
	}
	return filepath.Base(top)
}

// gets is what the app says that the folder gets.
func (x *renaming) gets() string { return shift{From: x.from, To: x.to}.gets() }

// linked are the folders with rules once the folder is at that place.
func (x *renaming) linked(top string) []string {
	list := []string{top, filepath.Join(top, "part", "deep"), filepath.Join(x.dir, "workshop")}
	if x.place {
		list = append(list, filepath.Join(x.dir, "two"))
	}
	if x.place && !x.outer {
		list = append(list, filepath.Join(x.dir, "one"))
	}
	slices.Sort(list)
	return list
}

// looksAndMoves does what the page does: it looks, and sends with the press what it saw.
func looksAndMoves(t *testing.T, a *App, path, name string, out *Moved) (int, string) {
	t.Helper()
	return looksAndGoes(t, a, path, filepath.Join(filepath.Dir(path), name), out)
}

// looksAndGoes is that for any place.
func looksAndGoes(t *testing.T, a *App, path, to string, out *Moved) (int, string) {
	t.Helper()
	var saw ToMove
	in, name := filepath.Dir(to), filepath.Base(to)
	if code, text := inWindow(a, "GET", "/app/folder/move?"+url.Values{"path": {path}, "in": {in}, "name": {name}}.Encode(), nil, &saw); code != 200 {
		return code, text
	}
	return inWindow(a, "POST", "/app/folder/move", map[string]any{"path": path, "in": in, "name": name, "saw": saw}, out)
}

// storeOf is what the tests with two computers give their folder shop: another name, or a place in the
// folder shopping.
func (x *twoApps) storeOf(home string) string {
	if movesElsewhere {
		return filepath.Join(home, "shopping", "shop")
	}
	return filepath.Join(home, "store")
}

// movesRest waits until nothing of a move is left and the next one can begin. An app that just started, or
// that just finished one, still asks the server to let go of what it holds. Until that is answered it has
// the turn, and who asks for another name meanwhile hears to try it again.
func movesRest(t *testing.T, a *App) {
	t.Helper()
	m := &a.moves
	eventually(t, "nothing waits any more", func() bool {
		m.mu.Lock()
		rests := m.now == nil && !m.frees
		m.mu.Unlock()
		if !rests || a.LinkState() != Linked || !m.turn.TryLock() {
			return false
		}
		m.turn.Unlock()
		return true
	})
}

// settled waits until nothing of a move is left, on both sides.
func (x *renaming) settled() {
	x.t.Helper()
	movesRest(x.t, x.app)
	if there(filepath.Join(x.app.opt.Dir, "move.json")) {
		x.t.Error("move.json is still there")
	}
	b, err := os.ReadFile(filepath.Join(x.dir, "app", "config.json"))
	ok(x.t, err)
	var cfg Config
	ok(x.t, json.Unmarshal(b, &cfg))
	paths := func(list []wire.Folder) (out []string) {
		for _, f := range list {
			out = append(out, f.Path)
		}
		slices.Sort(out)
		return out
	}
	if a, b := paths(cfg.Folders), paths(x.app.Config().Folders); !slices.Equal(a, b) || len(a) != len(x.linked(x.to)) {
		x.t.Errorf("on the disk are the rules of %q, in memory of %q", a, b)
	}
}

// is checks that all of it is together at one place, and nothing at the other one.
func (x *renaming) is(top, not string) {
	x.t.Helper()
	if x.settled(); !there(filepath.Join(top, "a.txt")) || not != "" && there(not) {
		x.t.Fatalf("the folder is not only at %s", top)
	}
	if there(filepath.Join(top, git.Dir, moveMark)) || there(filepath.Join(top, git.Dir, moveSure)) {
		x.t.Error("the mark is still in it")
	}
	x.sameWork(top)
	cfg := x.app.Config()
	for _, p := range x.linked(top) {
		if f := rights.Find(cfg.Folders, p); f == nil {
			x.t.Errorf("%s has no rules", p)
		} else if who := (wire.Rule{Write: wire.Yes, Run: wire.Yes, Net: wire.Asks, Push: wire.Asks}); p == top && (!f.Direct || f.Who["c"] != who && !x.less) {
			x.t.Errorf("%s has other rules: %+v", p, f)
		}
	}
	bin := top
	if x.place && !x.outer { // the outermost folder has it, and that one stays
		bin = filepath.Join(x.dir, "one")
	}
	if d := cfg.Deleted; len(d) != 1 || d[0].Path != filepath.Join(top, "part", "old") || !within(bin, d[0].Dir) || !there(filepath.Join(d[0].Dir, "old")) {
		x.t.Errorf("deleted is %+v", d)
	}
	w := x.app.works.get(x.id)
	if w.Folder != top || w.Dir != filepath.Join(top, x.copied) || !slices.Equal(w.Reads, []string{filepath.Join(top, "part")}) || !slices.Contains(w.Allow, "c "+kinds.Folder+filepath.Join(top, "part")) {
		x.t.Errorf("the session has %+v", w)
	}
	var o ready.Offer
	b, err := os.ReadFile(ready.Path(x.app.opt.Dir))
	ok(x.t, err)
	if ok(x.t, json.Unmarshal(b, &o)); o.New.Path != filepath.Join(top, "bin", "new") || o.Dir != top {
		x.t.Errorf("the update is at %+v", o)
	}
	x.agree(top)
	var list []wire.Note
	for _, n := range x.notes() {
		if n.Folder == x.called(top) && !n.Gone {
			list = append(list, n)
		}
	}
	if len(list) != 2 {
		x.t.Errorf("under %s are %+v", x.called(top), list)
	}
	eventually(x.t, "the server has the folder and the session there", func() bool {
		st := x.state()
		i := slices.IndexFunc(st.Sessions, func(s wire.Session) bool { return s.ID == x.id })
		return i >= 0 && st.Sessions[i].Folder == top && st.Sessions[i].Dir == filepath.Join(top, x.copied) &&
			!slices.ContainsFunc(st.Moves, func(m wire.Move) bool { return m.Held }) && slices.ContainsFunc(st.Computers, func(c wire.Computer) bool {
			has := func(p string) bool { return slices.Contains(c.Folders, p) }
			return has(top) && has(filepath.Join(top, "part", "deep")) && !has(not)
		})
	})
}

func (x *renaming) notes() []wire.Note {
	var all wire.AllNotes
	r, err := x.app.request(x.t.Context(), "GET", "/api/app/notes?moved=1&since=", nil)
	ok(x.t, err)
	resp, err := x.app.client().Do(r)
	ok(x.t, err)
	defer resp.Body.Close()
	ok(x.t, json.NewDecoder(resp.Body).Decode(&all))
	return all.Notes
}

func (x *renaming) state() wire.State {
	x.t.Helper()
	return liveState(x.t, x.phone)
}

// liveState is what a page gets when it opens.
func liveState(t *testing.T, phone *http.Client) (s wire.State) {
	t.Helper()
	r, _ := http.NewRequest("GET", "http://workmate/api/live", nil)
	r.Header.Set("X-Workmate", "1")
	resp, err := phone.Do(r)
	ok(t, err)
	defer resp.Body.Close()
	in := bufio.NewReader(resp.Body)
	for kind := ""; ; {
		l, err := in.ReadString('\n')
		ok(t, err)
		if v, ok := strings.CutPrefix(l, "event: "); ok {
			kind = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(l, "data: "); ok && kind == "state" {
			json.Unmarshal([]byte(v), &s)
			return s
		}
	}
}

// goesOnIn sends a message, and checks that the session works at that place and that its
// conversation heard of the new one as often as it should.
func (x *renaming) goesOnIn(top string, told int) {
	x.t.Helper()
	n := x.count(wire.Done)
	x.say(fmt.Sprintf("answer %d (ends)", n))
	eventually(x.t, "the next turn is done", func() bool { return x.count(wire.Done) == n+1 })
	if w := x.app.works.get(x.id); w.Dir != filepath.Join(top, x.copied) || w.been("c") != "" {
		x.t.Errorf("it works in %q, and was in %q", w.Dir, w.Been)
	}
	if got := x.times("the folder of this session another name or place"); got != told {
		x.t.Errorf("it heard %d times of its new place, not %d", got, told)
	}
}

// cuts has the app stop after a step, as if its computer did.
func (x *renaming) cuts(step string) {
	x.app.moves.step = func(at string) error {
		if at == step {
			return errors.New("the power is gone")
		}
		return nil
	}
}

// again starts the app once more, with what it wrote down.
func (x *renaming) again() {
	x.t.Helper()
	x.stopApp()
	x.boot()
}

func (x *renaming) turnsRound() { x.from, x.to = x.to, x.from }

func TestAFolderGetsAnotherName(t *testing.T) {
	x := newRenaming(t)
	code, out := x.moves()
	if code != 200 || !out.Done || out.Waits != "" || len(out.Mends) > 0 || out.To != x.to || out.ID == "" {
		t.Fatalf("%d %+v", code, out)
	}
	x.is(x.to, x.from)
	x.goesOnIn(x.to, 1)
	x.goesOnIn(x.to, 1) // it hears it once

	// The old place is in no file any more, but for those that say what was there.
	allowed := map[string]string{
		"workmate.log": "it tells a person what happened", "setup.jsonl": "earlier setups stay as they were",
		"moves.json": "the server keeps the last moves", "sessions": "what was said stays, and the event of the move names both", "heard": "what the agent got",
	}
	was := []string{x.from, strings.ReplaceAll(x.from, `\`, `\\`), filepath.ToSlash(x.from)}
	for _, top := range []string{x.app.opt.Dir, x.network.dir, x.to, x.apart} {
		ok(t, filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || d.Name() == "lock" { // that has nothing in it
				return err
			} else if strings.HasPrefix(d.Name(), ".new-") { // it is just being written, and takes the place of one that comes later here
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(top, p)
			if top == x.app.opt.Dir && rel == "config.json" { // only its list of new names has it, to put one back
				var cfg map[string]json.RawMessage
				ok(t, json.Unmarshal(b, &cfg))
				if !strings.Contains(string(cfg["went"]), was[1]) {
					t.Errorf("the list of new names is %s", cfg["went"])
				}
				delete(cfg, "went")
				if b, err = json.Marshal(cfg); err != nil {
					return err
				}
			}
			first, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
			for _, name := range was {
				for rest := string(b); ; {
					_, after, found := strings.Cut(rest, name)
					if rest = after; !found {
						break
					} else if !strings.HasPrefix(after, "shop") && allowed[first] == "" { // else it is the folder beside it
						t.Errorf("%s still has the old place", rel)
						break
					}
				}
			}
			return nil
		}))
	}

	// And back again, which leaves no trace in the session.
	x.turnsRound()
	if code, out := x.moves(); code != 200 || !out.Done {
		t.Fatalf("%d %+v", code, out)
	}
	x.is(x.to, x.from)
	x.goesOnIn(x.to, 2)
	x.again()
	x.is(x.to, x.from)
	x.goesOnIn(x.to, 2)
}

// moveSteps are all of them, in order, and whether the folder is at its new place by then.
var moveSteps = []struct {
	name  string
	there bool
}{{"held", false}, {"locked", false}, {"noted", false}, {"mark begun", false}, {"mark", false}, {"marked", false}, {"rules", false},
	{"renamed", true}, {"sure begun", true}, {"renamed for sure", true}, {"git", true}, {"works", true}, {"files", true}, {"offer", true}, {"tools", true}, {"setup", true}, {"there", true}, {"server", true}, {"known begun", true}, {"mark gone", true}, {"forgotten", true}}

// Whenever the app stops, all is together at one place after the next start, and nobody has to
// do anything for it.
func TestAMoveThatStops(t *testing.T) {
	x := newRenaming(t)
	seen := []string{}
	x.app.moves.step = func(at string) error { seen = append(seen, at); return nil }
	if code, out := x.moves(); code != 200 || !out.Done {
		t.Fatalf("%d %+v", code, out)
	}
	x.is(x.to, x.from)
	x.turnsRound()
	want := []string{}
	for _, s := range moveSteps {
		want = append(want, s.name)
	}
	if !slices.Equal(seen, want) {
		t.Fatalf("the steps are %q, and this test knows %q", seen, want)
	}
	for _, s := range moveSteps {
		t.Logf("it stops after %q", s.name)
		x.cuts(s.name)
		if code, _ := x.moves(); code == 200 {
			t.Fatalf("after %q it did not stop", s.name)
		}
		if there(x.to) != s.there || there(x.from) == s.there {
			t.Fatalf("after %q the folder is at another place than it should be", s.name)
		}
		x.knownPlace(s.name)
		half := filepath.Join(x.app.opt.Dir, ".new-half") // it was just writing one of its files
		ok(t, os.WriteFile(half, []byte("{"), 0o600))
		x.again()
		ok(t, os.Remove(half))
		if s.there {
			x.turnsRound()
		}
		if x.is(x.from, x.to); t.Failed() {
			t.Fatalf("after %q", s.name)
		}
	}
	x.goesOnIn(x.from, x.times("the folder of this session another name or place")+min(1, len(x.app.works.get(x.id).been("c"))))
}

// olderReads reports whether an app of before folders could get another place takes a move.json for one it
// knows. It goes by the same three as it did then. One that does not start says that it cannot read it.
func olderReads(b []byte) bool {
	var x struct{ ID, From, To string }
	return json.Unmarshal(b, &x) == nil && x.ID != "" && filepath.IsAbs(x.From) && filepath.IsAbs(x.To)
}

// knownPlace checks that the disk says where the folder is, as long as move.json counts on that.
func (x *renaming) knownPlace(when string) {
	x.t.Helper()
	b, err := os.ReadFile(filepath.Join(x.app.opt.Dir, "move.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	ok(x.t, err)
	var s shifts
	if err := s.open(filepath.Join(x.app.opt.Dir, "move.json")); err != nil || s.now == nil {
		x.t.Fatalf("after %q move.json has %q: %v", when, b, err)
	}
	m := *s.now
	if olderReads(b) == m.crosses() {
		x.t.Errorf("after %q an older app can read it: %v, of a move to %s: %s", when, !m.crosses(), m.To, b)
	}
	if !m.Marked || m.There {
		return
	}
	at := x.from
	if there(x.to) {
		at = x.to
	}
	if b, err := os.ReadFile(filepath.Join(at, git.Dir, moveMark)); string(b) != m.ID {
		x.t.Errorf("after %q the mark has %q, and not %s: %v", when, b, m.ID, err)
	}
}

// The mark goes along and stays as it is, also if nothing more can be written in the folder.
func TestAFullDiskInAMove(t *testing.T) {
	x := newRenaming(t)
	full := filepath.Join(x.to, git.Dir, moveSure)
	x.app.moves.step = func(at string) error {
		if at == "renamed" {
			write(t, "in the way", folder(t, full), "x.txt")
		} else if at == "renamed for sure" {
			return errors.New("the power is gone")
		}
		return nil
	}
	x.moves()
	x.knownPlace("renamed for sure")
	x.again()
	x.settled()
	ok(t, os.RemoveAll(full))
	x.is(x.to, x.from)
	x.goesOnIn(x.to, 1)
}

// It can stop while it takes back what it did, too.
func TestAMoveThatStopsWhileItIsTakenBack(t *testing.T) {
	x := newRenaming(t)
	for _, step := range []string{"no mark counts", "known begun", "mark taken back", "forgotten"} {
		x.app.moves.step = func(at string) error {
			if at == "rules" {
				folder(t, x.to) // a name that comes in between
			} else if at == step {
				return errors.New("the power is gone")
			}
			return nil
		}
		x.moves()
		if !x.app.moves.isCut() {
			t.Fatalf("it did not stop after %q", step)
		}
		x.knownPlace(step)
		ok(t, os.Remove(x.to))
		x.again()
		if x.is(x.from, x.to); t.Failed() {
			t.Fatalf("after %q", step)
		}
	}
	x.goesOnIn(x.from, 0)
}

// It can stop once more while it puts right what stopped.
func TestAMoveThatStopsTwice(t *testing.T) {
	x := newRenaming(t)
	for _, c := range [][2]string{{"renamed", "works"}, {"works", "setup"}, {"setup", "there"}, {"git", "files"}} {
		x.cuts(c[0])
		x.moves()
		x.stopApp()
		a := &App{opt: x.app.opt} // only what the start does with it
		a.repos.all = map[string]repoNow{}
		b, err := os.ReadFile(filepath.Join(a.opt.Dir, "config.json"))
		ok(t, err)
		ok(t, json.Unmarshal(b, &a.cfg))
		ok(t, a.works.open(filepath.Join(a.opt.Dir, "work.json")))
		ok(t, a.moves.open(filepath.Join(a.opt.Dir, "move.json")))
		a.journal.path = filepath.Join(a.opt.Dir, "workmate.log")
		a.moves.step = func(at string) error {
			if at == c[1] {
				return errors.New("again")
			}
			return nil
		}
		if a.resumes(); !a.moves.isCut() {
			t.Fatalf("%q: it did not stop again", c)
		}
		x.boot()
		if x.is(x.to, x.from); t.Failed() {
			t.Fatalf("%q", c)
		}
		x.turnsRound()
	}
}

// flaky is the way of an app to a server. Its hook hears of each word about a move, before the
// server gets it and after the server did it, and an error is what the app sees then.
type flaky struct {
	next http.RoundTripper
	hook atomic.Pointer[func(do string, came bool) error]
}

func (f *flaky) RoundTrip(r *http.Request) (*http.Response, error) {
	hook := f.hook.Load()
	if r.URL.Path != "/api/app/move" || hook == nil {
		return f.next.RoundTrip(r)
	}
	b, _ := io.ReadAll(r.Body)
	r = r.Clone(r.Context())
	r.Body = io.NopCloser(bytes.NewReader(b))
	var q wire.MoveAsk
	json.Unmarshal(b, &q)
	if err := (*hook)(q.Do, false); err != nil {
		return nil, err
	}
	resp, err := f.next.RoundTrip(r)
	if err == nil {
		if err = (*hook)(q.Do, true); err != nil {
			resp.Body.Close()
			return nil, err
		}
	}
	return resp, err
}

func (x *renaming) by(f *flaky, hook func(do string, came bool) error) {
	if x.app.opt.Client.Transport != f {
		f.next = x.app.opt.Client.Transport
		x.app.opt.Client.Transport = f
	}
	if hook == nil {
		f.hook.Store(nil)
		return
	}
	f.hook.Store(&hook)
}

// The server stops just before or just after it did what the app asked, and begins anew. The app
// then goes on, or takes all of it back.
func TestTheServerStopsInAMove(t *testing.T) {
	x := newRenaming(t)
	f := &flaky{}
	for _, c := range []struct {
		do         string
		came, goes bool
	}{{wire.MoveHold, false, false}, {wire.MoveHold, true, false}, {wire.MoveDone, false, true}, {wire.MoveDone, true, true}} {
		var once atomic.Bool
		x.by(f, func(do string, came bool) error {
			if do != c.do || came != c.came || once.Swap(true) {
				return nil
			}
			x.open() // a new server, on what the one before it wrote down
			return errors.New("the server went away")
		})
		code, out := x.moves()
		if c.goes && (code != 200 || !out.Done || !strings.Contains(out.Waits, "waits for the server")) || !c.goes && (code != 409 || !slices.Equal(rows(out.ToMove), []string{"server"})) {
			t.Fatalf("%s, came %v: %d %+v", c.do, c.came, code, out)
		}
		if x.by(f, nil); c.goes {
			x.turnsRound()
		}
		if x.is(x.from, x.to); t.Failed() {
			t.Fatalf("%s, came %v", c.do, c.came)
		}
	}
	x.goesOnIn(x.from, 0) // there and back, and it never worked at the other place
}

// While the server is away the folder is at its new place, and nothing begins in it until the
// server has that too. The same goes for an app that starts then.
func TestAMoveWaitsForTheServer(t *testing.T) {
	x := newRenaming(t)
	f := &flaky{}
	away := func(do string, came bool) error {
		if do == wire.MoveDone {
			return errors.New("the server is away")
		}
		return nil
	}
	x.by(f, away)
	code, out := x.moves()
	if code != 200 || !out.Done || !strings.Contains(out.Waits, "waits for the server") || !there(x.to) || there(x.from) {
		t.Fatalf("%d %+v", code, out)
	}
	check := func(when string) {
		t.Helper()
		for _, at := range []string{x.from, x.to, filepath.Join(x.to, "part")} {
			if err := x.app.moves.heldAt(at); err == nil || !strings.Contains(err.Error(), "gets "+x.gets()+" now") {
				t.Errorf("%s, %s: %v", when, at, err)
			}
		}
		if err := x.app.moves.heldAt(filepath.Join(x.dir, "workshop")); err != nil {
			t.Errorf("%s, the folder beside it: %v", when, err)
		}
		if err := x.app.DeleteFolder(t.Context(), x.to, nil); err == nil || !there(x.to) {
			t.Errorf("%s it can be deleted: %v", when, err)
		}
		for _, at := range []string{x.dir, x.from, x.to} {
			os.MkdirAll(x.from, 0o700) // somebody makes a new one there
			if err := x.app.LinkFolder(at); err == nil || !strings.Contains(err.Error(), "gets "+x.gets()+" now") {
				t.Errorf("%s, linking %s: %v", when, at, err)
			}
			os.Remove(x.from)
		}
		if _, err := x.app.PutBack(x.app.Config().Deleted[0].ID); err == nil {
			t.Errorf("%s a folder in it can be put back", when)
		}
		var err error
		eventually(t, "the app does not try to finish it just now", func() bool { // it does that all the time
			_, err = x.app.MoveFolder(t.Context(), filepath.Join(x.dir, "workshop"), "", "other", false, ToMove{})
			return !errors.Is(err, errMoves)
		})
		if err == nil || !strings.Contains(err.Error(), "finished first") {
			t.Errorf("%s another one can get a name: %v", when, err)
		}
		if list, err := x.app.Drafts(t.Context()); err != nil || len(list) > 0 {
			t.Errorf("%s files look changed: %+v %v", when, list, err)
		}
		if code, text := x.do(x.phone, "POST", "/api/sessions/"+x.id+"/messages", map[string]string{"text": "answer now"}, nil); code != 409 {
			t.Errorf("%s the server takes a message: %d %s", when, code, text)
		}
		if x.times("answer now") > 0 {
			t.Errorf("%s an agent works in it", when)
		}
	}
	check("meanwhile")
	x.before = func(a *App) {
		a.update.times = quick
		f.next = a.opt.Client.Transport
		a.opt.Client.Transport = f
	}
	x.again()
	check("after a new start")
	x.by(f, nil)
	x.is(x.to, x.from)
	x.goesOnIn(x.to, 1)
}

// An older copy of the data of the server was put back, and it knows nothing of the move. All
// there still has the old name, so it hears it from the start.
func TestAServerThatForgotAMove(t *testing.T) {
	x := newRenaming(t)
	x.cuts("there")
	x.moves()
	x.stopApp()
	ok(t, os.WriteFile(filepath.Join(x.network.dir, "moves.json"), []byte("[]"), 0o600))
	x.open()
	x.boot()
	x.is(x.to, x.from)
	x.goesOnIn(x.to, 1)
}

// The disk can be away at the start. Then nobody knows where the folder is, and it waits.
func TestTheDiskIsAwayInAMove(t *testing.T) {
	x := newRenaming(t)
	x.less = true
	parked := filepath.Join(x.dir, "parked")
	for _, c := range []struct {
		step  string
		there bool
	}{{"rules", false}, {"renamed", true}} {
		x.cuts(c.step)
		x.moves()
		x.stopApp()
		at := x.from
		if c.there {
			at = x.to
		}
		ok(t, os.Rename(at, parked))
		x.boot()
		for _, p := range []string{x.from, x.to} {
			if err := x.app.moves.heldAt(p); err == nil || !strings.Contains(err.Error(), "If its disk is not connected") {
				t.Errorf("after %q, %s: %v", c.step, p, err)
			}
			if rights.Find(x.app.Config().Folders, p) == nil {
				t.Errorf("after %q there are no rules for %s", c.step, p)
			}
		}
		// What a person takes away there counts at both places, whichever it turns out to be.
		what := map[bool]string{false: wire.Net, true: wire.Push}[c.there]
		ok(t, x.app.Change("me", true, false, wire.Change{Folder: x.from, Account: "c", What: what, To: wire.No}))
		if a, b := rights.Find(x.app.Config().Folders, x.from), rights.Find(x.app.Config().Folders, x.to); !reflect.DeepEqual(a.Who, b.Who) {
			t.Errorf("after %q the rules differ: %+v and %+v", c.step, a.Who, b.Who)
		}
		time.Sleep(4 * shiftAgain)
		if there(x.from) || there(x.to) {
			t.Fatal("something was made in the place of the folder")
		}
		ok(t, os.Rename(parked, at)) // the disk is back
		if c.there {
			x.turnsRound()
		}
		if x.is(x.from, x.to); t.Failed() {
			t.Fatalf("after %q", c.step)
		}
		if r := rights.Find(x.app.Config().Folders, x.from).Who["c"]; c.there && (r.Net != wire.No || r.Push != wire.No) {
			t.Errorf("a right came back: %+v", r)
		}
	}
}

// While a move waits, the folder can be called by its old and by its new name, and nobody knows
// which one it will keep. What a person takes away then counts at once, by both names, and
// still does when the folder got its new name or kept the old one. What cannot count is refused,
// and says why.
func TestAChangeWhileAMoveWaits(t *testing.T) {
	for _, c := range []struct {
		step  string
		there bool   // it gets its new name after that
		shows string // which name the window has for it meanwhile
	}{{"rules", false, "old"}, {"renamed", true, "old"}, {"offer", true, "old"}, {"setup", true, "new"}, {"there", true, "new"}} {
		sideBySide(t, c.step, func(t *testing.T) {
			x := newRenaming(t)
			x.less = true
			f := &flaky{}
			old, now := x.from, x.to
			x.cuts(c.step)
			x.moves()
			x.stopApp()
			at, parked := old, filepath.Join(x.dir, "parked")
			if c.there {
				at = now
			}
			ok(t, os.Rename(at, parked))
			x.before = func(a *App) {
				a.update.times = quick
				f.next, a.opt.Client.Transport = a.opt.Client.Transport, f
				away := func(do string, came bool) error {
					if do == wire.MoveDone {
						return errors.New("the server is away")
					}
					return nil
				}
				f.hook.Store(&away)
			}
			x.boot()
			a := x.app
			names := map[string]string{"old": old, "new": now}
			top := names[c.shows]
			look := func(when, sub string, good func(wire.Folder) bool) {
				t.Helper()
				list := a.Config().Folders
				if f := rights.Find(list, filepath.Join(top, sub)); f == nil || !good(*f) {
					t.Errorf("%s: %+v", when, f)
				}
				for _, p := range names { // what an agent would go by, at either place
					if f := rights.Find(list, filepath.Join(p, sub)); f != nil && !good(*f) {
						t.Errorf("%s, at %s: %+v", when, p, f)
					}
				}
				var st struct{ Folders []wire.Folder }
				if code, text := inWindow(a, "GET", "/app/status", nil, &st); code != 200 {
					t.Fatal(code, text)
				}
				seen := []string{}
				for _, f := range st.Folders {
					seen = append(seen, f.Path)
				}
				slices.Sort(seen)
				if want := x.linked(top); !slices.Equal(seen, want) {
					t.Errorf("%s: the window shows %q", when, seen)
				}
				if f := rights.Find(st.Folders, filepath.Join(top, sub)); f == nil || !good(*f) {
					t.Errorf("%s: the window shows %+v", when, f)
				}
			}
			says := func(when, path string, body any) {
				t.Helper()
				if code, text := inWindow(a, "POST", path, body, nil); code != 204 {
					t.Errorf("%s: %d %s", when, code, text)
				}
			}
			level := func(what string) func(wire.Folder) string {
				return func(f wire.Folder) string {
					r := f.Who["c"]
					return map[string]string{wire.Who: cmp.Or(r.Use, wire.Yes), wire.Write: r.Write, wire.Run: r.Run, wire.Net: r.Net, wire.Push: r.Push}[what]
				}
			}
			yes := func(on bool) string { return map[bool]string{true: wire.Yes, false: wire.No}[on] }

			// Each kind in the window: away by one name, back by the other one, and away again.
			kinds := []struct {
				change wire.Change
				back   string
				is     func(wire.Folder) string
			}{
				{wire.Change{Account: "c", What: wire.Net, To: wire.No}, wire.Asks, level(wire.Net)},
				{wire.Change{Account: "c", What: wire.Push, To: wire.No}, wire.Asks, level(wire.Push)},
				{wire.Change{Account: "c", What: wire.Run, To: wire.Asks}, wire.Yes, level(wire.Run)},
				{wire.Change{Account: "c", What: wire.Write, To: wire.Asks}, wire.Yes, level(wire.Write)},
				{wire.Change{Account: "c", What: wire.Who, To: wire.No}, wire.Yes, level(wire.Who)},
				{wire.Change{What: wire.Sandbox, To: wire.No}, wire.Yes, func(f wire.Folder) string { return yes(f.Sandbox) }},
				{wire.Change{What: wire.Local, To: wire.Yes}, wire.No, func(f wire.Folder) string { return yes(f.Local) }},
				{wire.Change{What: wire.Direct, To: wire.No}, wire.Yes, func(f wire.Folder) string { return yes(f.Direct) }},
			}
			for _, k := range kinds {
				for _, by := range [][2]string{{"new", "old"}, {"old", "new"}} {
					q := k.change
					q.Folder = names[by[0]]
					when := q.What + " by the " + by[0] + " name"
					says(when, "/app/folder/change", q)
					look(when, "", func(f wire.Folder) bool { return k.is(f) == q.To })
					q.Folder, q.To = names[by[1]], k.back
					says(when+", back", "/app/folder/change", q)
					look(when+", back", "", func(f wire.Folder) bool { return k.is(f) == k.back })
				}
			}
			// A folder in it, by the new name: this one stays.
			says("push in a part", "/app/folder/change", wire.Change{Folder: filepath.Join(now, "part", "deep"), Account: "c", What: wire.Push, To: wire.No})
			look("push in a part", filepath.Join("part", "deep"), func(f wire.Folder) bool { return f.Who["c"].Push == wire.No })

			// Some models only.
			twoModels(a, "c")
			for name, p := range names {
				says("models by the "+name+" name", "/app/folder/models", map[string]any{"folder": p, "picks": map[string][]string{"c": {"big-1"}}})
				look("models by the "+name+" name", "", func(f wire.Folder) bool {
					return rights.Level(&f, "c", "small-1") == wire.No && rights.Level(&f, "c", "big-1") != wire.No
				})
				says("every model", "/app/folder/models", map[string]any{"folder": p, "every": true})
				look("every model", "", func(f wire.Folder) bool { return rights.Level(&f, "c", "small-1") != wire.No })
			}

			// What the server sends, by either name: one, and a choice of two that is one change.
			n := int64(1000)
			cut := func(folder, what, model string, more int) {
				n++
				a.narrow(wire.Cut{N: n, By: "phone", Folder: folder, Kind: wire.Claude, Account: "Seat", What: what, Model: model, To: wire.No, More: more})
			}
			for _, by := range []string{"old", "new"} {
				if by == "new" && c.shows == "old" {
					cut(x.called(now), wire.Net, "", 0) // that name is not told to anybody yet, and still it counts
				} else {
					cut(x.called(names[by]), wire.Net, "", 0)
				}
				look("from the server by the "+by+" name", "", func(f wire.Folder) bool { return f.Who["c"].Net == wire.No })
				says("back", "/app/folder/change", wire.Change{Folder: names[by], Account: "c", What: wire.Net, To: wire.Asks})
			}
			cut(x.called(old), wire.Who, "small-1", 1)
			cut(x.called(old), wire.Who, "big-1", 0)
			look("a choice from the server", "", func(f wire.Folder) bool {
				return rights.Level(&f, "c", "small-1") == wire.No && rights.Level(&f, "c", "big-1") == wire.No
			})

			// What a phone takes away counts too, by either name.
			pc := ""
			for _, d := range x.srv.Devices() {
				if d.Computer {
					pc = d.ID
				}
			}
			for name, p := range names {
				for _, k := range kinds[:2] {
					says("back", "/app/folder/change", wire.Change{Folder: p, Account: "c", What: k.change.What, To: wire.Asks})
				}
				k := kinds[map[string]int{"old": 0, "new": 1}[name]]
				if code, text := x.do(x.phone, "POST", "/api/folders", map[string]string{"computer": pc, "folder": p, "account": "c", "what": k.change.What, "to": wire.No}, nil); code != 204 {
					t.Errorf("a phone by the %s name: %d %s", name, code, text)
				}
				eventually(t, "it hears what the phone took away", func() bool {
					f := rights.Find(a.Config().Folders, top)
					return f != nil && k.is(*f) == wire.No
				})
				look("from a phone by the "+name+" name", "", func(f wire.Folder) bool { return k.is(f) == wire.No })
			}
			// The window hears that it cannot be now for what is not about its rules, or about all folders at once.
			// The app writes down by itself which models an account has, once its look at that is over. Here the
			// look gets no answer and ends after half a minute, so on a slow computer that comes right in between.
			// Done here first, there is nothing left to write.
			a.remember()
			for _, f := range a.Config().Folders {
				if r := f.Who["c"]; (r.Use == "" || r.Use == wire.Yes) && len(f.Known["c"]) == 0 {
					t.Fatalf("it does not know the models at %s", f.Path)
				}
			}
			was := asText(a.Config().Folders, "")
			history := a.History(1000)
			for name, p := range names {
				for path, body := range map[string]any{
					"/app/folder/change": wire.Change{Folder: p, What: wire.Link, To: wire.Yes}, "/app/folder/delete": map[string]string{"path": p},
					"/app/setup/restore": map[string]int64{"at": history[len(history)-1].At},
				} {
					if code, text := inWindow(a, "POST", path, body, nil); code < 400 || !strings.Contains(text, "gets "+x.gets()+" now") {
						t.Errorf("%s by the %s name: %d %s", path, name, code, text)
					}
				}
				for _, path := range []string{"/app/folder/link", "/app/folder/git", "/app/folder/publish", "/app/folder/leave"} {
					if code, text := inWindow(a, "POST", path, map[string]string{"path": p, "repo": "me/shop", "owner": "me", "name": "shop"}, nil); code < 400 || strings.TrimSpace(text) == "" {
						t.Errorf("%s by the %s name: %d %s", path, name, code, text)
					}
				}
			}
			if is := asText(a.Config().Folders, ""); is != was {
				t.Errorf("what was refused changed something:\n%s\n%s", was, is)
			}

			// The last word of the person stays, whichever name it keeps.
			says("the last word", "/app/folder/change", wire.Change{Folder: now, Account: "c", What: wire.Push, To: wire.No})
			says("the last word", "/app/folder/change", wire.Change{Folder: old, Account: "c", What: wire.Net, To: wire.No})
			ok(t, os.Rename(parked, at))
			x.by(f, nil)
			if !c.there {
				now = old
			}
			x.settled()
			list := x.app.Config().Folders
			for _, f := range list {
				if r := f.Who["c"]; f.Path == now && (r.Net != wire.No || r.Push != wire.No) || f.Path == filepath.Join(now, "part", "deep") && r.Push != wire.No {
					t.Errorf("a right came back at %s: %+v", f.Path, r)
				}
			}
			if rights.Find(list, now) == nil || rights.Find(list, filepath.Join(now, "part", "deep")) == nil {
				t.Errorf("the rules are %+v", list)
			}
		})
	}
}

// Taking a folder out of Workmate counts by both names too, and it does not come back.
func TestAFolderIsUnlinkedWhileAMoveWaits(t *testing.T) {
	x := newRenaming(t)
	x.cuts("renamed")
	x.moves()
	x.stopApp()
	parked := filepath.Join(x.dir, "parked")
	ok(t, os.Rename(x.to, parked))
	x.boot()
	for _, p := range []string{filepath.Join(x.to, "part", "deep"), x.to} {
		if code, text := inWindow(x.app, "POST", "/app/folder/change", wire.Change{Folder: p, What: wire.Link, To: wire.No}, nil); code != 204 {
			t.Fatal(code, text)
		}
		for _, f := range x.app.Config().Folders {
			if rights.Within(filepath.Join(x.from, p[len(x.to):]), f.Path) || rights.Within(p, f.Path) {
				t.Errorf("%s is still linked", f.Path)
			}
		}
	}
	ok(t, os.Rename(parked, x.to))
	movesRest(t, x.app)
	if list := x.app.Config().Folders; len(list) != len(x.linked(x.to))-2 {
		t.Errorf("the folders are %+v", list)
	}
}

// An agent elsewhere can propose something about it, by either name. A person sees it once.
func TestAProposalWhileAMoveWaits(t *testing.T) {
	x := newRenaming(t)
	x.cuts("renamed")
	x.moves()
	x.stopApp()
	parked := filepath.Join(x.dir, "parked")
	ok(t, os.Rename(x.to, parked))
	x.boot()
	pc := ""
	for _, d := range x.srv.Devices() {
		if d.Computer {
			pc = d.ID
		}
	}
	var made struct{ ID string }
	eventually(t, "a session in the folder beside it", func() bool {
		code, _ := x.do(x.phone, "POST", "/api/sessions", map[string]string{"computer": pc, "folder": filepath.Join(x.dir, "workshop"), "account": "c", "place": wire.Direct, "text": "a command"}, &made)
		return code == 200
	})
	asks := func() (list []wire.Event) {
		for _, ev := range x.events(x.phone, made.ID) {
			if ev.Kind == wire.Ask {
				list = append(list, ev)
			}
		}
		return list
	}
	eventually(t, "it is at work", func() bool { return len(asks()) == 1 })
	for i, c := range []wire.Change{{Folder: x.to, Account: "Seat", What: wire.Push, To: wire.No}, {Folder: x.from, Account: "Seat", What: wire.Net, To: wire.No}} {
		input, _ := json.Marshal(map[string]any{"reason": "x", "changes": []wire.Change{c}})
		got := make(chan string, 1)
		go func() {
			text, _ := x.app.propose(made.ID, x.app.works.get(made.ID), input)
			got <- text
		}()
		eventually(t, "a question", func() bool { return len(asks()) == i+2 })
		q := asks()[i+1]
		if n := strings.Count(q.Detail, x.from+":") + strings.Count(q.Detail, x.to+":"); n != 1 {
			t.Errorf("the question is %q", q.Detail)
		}
		x.app.opt.Agent.Answer(made.ID, q.ID, true, true)
		if text := <-got; !strings.HasPrefix(text, "Approved") {
			t.Fatal(text)
		}
	}
	for _, p := range []string{x.from, x.to} {
		if r := rights.Find(x.app.Config().Folders, p).Who["c"]; r.Push != wire.No || r.Net != wire.No {
			t.Errorf("%s has %+v", p, r)
		}
	}
	ok(t, os.Rename(parked, x.to))
	x.settled()
	if r := rights.Find(x.app.Config().Folders, x.to).Who["c"]; r.Push != wire.No || r.Net != wire.No {
		t.Errorf("a right came back: %+v", r)
	}
}

// After the folder went, somebody puts another one at its old place, or one at both.
func TestAnotherFolderAtTheOldPlace(t *testing.T) {
	x := newRenaming(t)
	x.cuts("renamed")
	x.moves()
	x.stopApp()
	write(t, "of somebody else", folder(t, x.from, git.Dir), "x.txt")
	x.boot()
	x.settled()
	if list, _ := os.ReadDir(x.from); len(list) != 1 || !there(filepath.Join(x.from, git.Dir, "x.txt")) || !there(filepath.Join(x.to, "a.txt")) {
		t.Errorf("the other folder has %v", list)
	}
	ok(t, os.RemoveAll(x.from))
	x.is(x.to, x.from)
	x.goesOnIn(x.to, 1)
}

// A name that is there already, or that comes just before the disk does it, is never written over.
func TestANameThatComesInBetween(t *testing.T) {
	x := newRenaming(t)
	for _, when := range []string{"", "held", "locked", "rules"} {
		makes := func() { write(t, "of somebody else", folder(t, x.to), "x.txt") }
		if when == "rules" {
			makes = func() { folder(t, x.to) } // an empty one is not nothing either
		}
		if x.app.moves.step = nil; when == "" {
			makes()
		} else {
			x.app.moves.step = func(at string) error {
				if at == when {
					makes()
				}
				return nil
			}
		}
		code, out := x.moves()
		if code != 409 || out.Done || !slices.Equal(rows(out.ToMove), []string{"new"}) {
			t.Fatalf("%q: %d %+v", when, code, out)
		}
		if list, err := os.ReadDir(x.to); err != nil || len(list) != 1 && when != "rules" {
			t.Errorf("%q: the other one has %v %v", when, list, err)
		}
		ok(t, os.RemoveAll(x.to))
		if x.is(x.from, x.to); t.Failed() {
			t.Fatalf("%q", when)
		}
	}
	if x.app.moves.step = nil; there(filepath.Join(x.app.opt.Dir, "move.json")) {
		t.Error("something of it is left")
	}
	x.goesOnIn(x.from, 0)
}

// Only other capitals is another name on the disk, and on some systems no other one for the rules.
func TestOnlyOtherCapitals(t *testing.T) {
	x := newRenaming(t)
	named := func(want string) {
		t.Helper()
		list, err := os.ReadDir(x.dir)
		ok(t, err)
		if !slices.ContainsFunc(list, func(e fs.DirEntry) bool { return e.Name() == want }) {
			t.Fatalf("the disk has %v, and not %s", list, want)
		}
	}
	x.to = filepath.Join(x.dir, "Work")
	for _, step := range []string{"", "rules", "renamed", "setup"} {
		x.cuts(step)
		code, out := x.moves()
		if step == "" && (code != 200 || !out.Done) {
			t.Fatalf("%d %+v", code, out)
		} else if step != "" {
			x.again()
		}
		if step != "rules" {
			x.turnsRound()
		}
		x.settled()
		named(filepath.Base(x.from))
		if f := rights.Find(x.app.Config().Folders, x.from); f == nil || f.Path != x.from {
			t.Fatalf("%q: the rules are of %+v", step, f)
		}
		if w := x.app.works.get(x.id); w.Folder != x.from {
			t.Errorf("%q: the session is in %s", step, w.Folder)
		}
		x.agree(x.from)
		if x.sameWork(x.from); t.Failed() {
			t.Fatalf("%q", step)
		}
	}
}

// Windows does not rename a folder in which something is open. Then nothing changed.
func TestAFileOpenInAMove(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows refuses that")
	}
	x := newRenaming(t)
	var f *os.File
	x.app.moves.step = func(at string) error { // after the look, which sees it too
		if at == "rules" {
			var err error
			f, err = os.Open(filepath.Join(x.from, "a.txt"))
			ok(t, err)
		}
		return nil
	}
	code, out := x.moves()
	if code != 409 || out.Done || !slices.Equal(rows(out.ToMove), []string{"open"}) || !strings.Contains(out.InWay[0].Text, "Nothing changed") {
		t.Errorf("%d %+v", code, out)
	}
	f.Close()
	x.app.moves.step = nil
	x.is(x.from, x.to)
	if code, out = x.moves(); code != 200 || !out.Done {
		t.Errorf("after that: %d %+v", code, out)
	}
	x.is(x.to, x.from)
}

// A message that comes in the middle of it waits, and goes on at the new place. One for another
// folder waits too, for a moment.
func TestAMessageInAMove(t *testing.T) {
	x := newRenaming(t)
	w := x.app.works.get(x.id)
	c := wire.Command{Type: wire.User, ID: "came-late", Session: x.id, Folder: w.Folder, Dir: w.Dir, Branch: w.Branch, Account: "c", Place: wire.Direct, Agent: "talk", Text: "answer late (ends)"}
	x.app.moves.step = func(at string) error {
		if at == "marked" {
			go x.app.do(t.Context(), c)
			eventually(t, "it is on its way", func() bool { return slices.Contains(x.app.preparing(), x.id) })
			time.Sleep(100 * time.Millisecond)
			if x.times("answer late") > 0 {
				t.Error("its turn begins in the middle of the move")
			}
		}
		return nil
	}
	if code, out := x.moves(); code != 200 || !out.Done {
		t.Fatalf("%d %+v", code, out)
	}
	x.app.moves.step = nil
	eventually(t, "it goes on", func() bool { return x.times("answer late") == 1 })
	x.app.works.pending.Wait()
	if w := x.app.works.get(x.id); w.Folder != x.to || w.Dir != filepath.Join(x.to, x.copied) {
		t.Errorf("it works in %+v", w)
	}
	if x.times("the folder of this session another name or place") != 1 || there(x.from) {
		t.Error("it did not hear of the new place, or something was made at the old one")
	}
	x.is(x.to, x.from)

	// One that is there before the last look is work, so then the folder stays.
	x.turnsRound()
	w = x.app.works.get(x.id)
	c.ID, c.Folder, c.Dir, c.Text = "came-early", w.Folder, w.Dir, "answer early (waits)"
	x.app.moves.step = func(at string) error {
		if at == "held" {
			x.app.do(t.Context(), c)
		}
		return nil
	}
	if code, out := x.moves(); code != 409 || !slices.Equal(rows(out.ToMove), []string{"session " + x.id}) {
		t.Fatalf("%d %+v", code, out)
	}
	write(t, "", x.dir, "heard.goes")
	eventually(t, "it goes on", func() bool { return x.times("answer early") == 1 && len(x.app.opt.Agent.Live()) == 0 })
	x.is(x.from, x.to)
}

// A right that somebody takes away on a phone meanwhile is not lost under the old name.
func TestANarrowingInAMove(t *testing.T) {
	for _, step := range []string{"before", "held", "marked", "there"} {
		sideBySide(t, step, func(t *testing.T) {
			x := newRenaming(t)
			x.less = true
			pc := x.state().Computers[0].ID
			narrows := func() {
				eventually(t, "the phone may take it away", func() bool {
					code, _ := x.do(x.phone, "POST", "/api/folders", map[string]string{"computer": pc, "folder": x.from, "account": "c", "what": wire.Net, "to": wire.No}, nil)
					return code == 204
				})
			}
			var asked atomic.Bool
			if step == "before" {
				narrows()
			} else {
				x.app.moves.step = func(at string) error {
					if at == step && !asked.Swap(true) {
						narrows()
					}
					return nil
				}
			}
			code, out := x.moves()
			// It came just before the last look, or between what a person saw and the press.
			if early := step == "before" || step == "held"; code == 409 && (slices.Equal(rows(out.ToMove), []string{"server"}) || x.place && early && out.More) {
				x.is(x.from, x.to)
				code, out = x.moves()
			}
			if code != 200 || !out.Done {
				t.Fatalf("%d %+v", code, out)
			}
			x.is(x.to, x.from)
			if rights.Find(x.app.Config().Folders, x.to).Who["c"].Net != wire.No { // at once, as work can begin now
				t.Error("it does not count at the new place")
			}
		})
	}
}

// An update waits until a move is done, and no folder moves while one goes on.
func TestAnUpdateAndAMove(t *testing.T) {
	x := newRenaming(t, func(k *keeper) {
		hour := time.Hour
		k.network.times = server.UpdateTimes{Long: hour, Again: hour, Gone: hour, Stale: hour, Look: 10 * time.Millisecond}
		k.open()
	})
	phase := func() string { return x.srv.UpdateState(false).Phase }
	x.app.moves.step = func(at string) error {
		if at == "marked" {
			ok(t, x.srv.Prepare(""))
			time.Sleep(300 * time.Millisecond)
			if p := phase(); p == wire.UpdateReady || x.app.update.id() != "" && !slices.ContainsFunc(x.app.waitsFor(), func(s wire.Step) bool { return strings.Contains(s.Text, "another name") }) {
				t.Errorf("the update is %s in the middle of a move", p)
			}
		}
		return nil
	}
	if code, out := x.moves(); code != 200 || !out.Done {
		t.Fatalf("%d %+v", code, out)
	}
	x.app.moves.step = nil
	eventually(t, "the update goes on after it", func() bool { return phase() == wire.UpdateReady })
	x.turnsRound()
	if code, out := x.moves(); code != 409 || !slices.Contains(rows(out.ToMove), "update") {
		t.Errorf("while an update goes on: %d %+v", code, out)
	}
	if !there(x.from) || there(x.to) {
		t.Error("the folder went")
	}
}

// What is at work in the folder is not cut off, and the folder stays: also what an agent does in
// the background, and a question that waits for a person.
func TestWhatIsAtWorkKeepsAFolder(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	at := filepath.Join(u.keeper.dir, "work")
	stays := func(when, want string) {
		t.Helper()
		var out Moved
		code, _ := inWindow(u.app, "POST", "/app/folder/move", map[string]string{"path": at, "name": "job"}, &out)
		if code != 409 || !slices.Equal(rows(out.ToMove), []string{want}) || !there(at) || there(filepath.Join(u.keeper.dir, "job")) {
			t.Errorf("%s: %d %+v", when, code, out)
		}
	}
	id := u.starts("run slow a; behind b")
	u.until("ran", "slow a")
	stays("at work", "session "+id)
	u.lets("a")
	u.idle(id)
	eventually(t, "only its command goes on", func() bool {
		return slices.Equal(rows(u.app.LookAtMove(t.Context(), at, "", "job", false)), []string{"background " + id})
	})
	stays("with a command in the background", "background "+id)
	u.lets("b")
	// The agent begins a turn by itself once its command is done, and that is work too. Just before it
	// nothing is in the way for a moment, so the end of that turn counts and not the first quiet look.
	u.once("slow a", "b", "quick after-b")
	eventually(t, "it is done", func() bool { return len(u.app.LookAtMove(t.Context(), at, "", "job", false).InWay) == 0 })
	var out Moved
	if code, text := inWindow(u.app, "POST", "/app/folder/move", map[string]string{"path": at, "name": "job"}, &out); code != 200 || !out.Done {
		t.Errorf("after that: %d %s", code, text)
	}
}

func TestAQuestionKeepsAFolder(t *testing.T) {
	k := newKeeper(t)
	k.begin("a command")
	eventually(t, "it asks", func() bool { return k.count(wire.Ask) == 1 })
	var out Moved
	code, _ := inWindow(k.app, "POST", "/app/folder/move", map[string]string{"path": filepath.Join(k.dir, "work"), "name": "job"}, &out)
	if code != 409 || !slices.Equal(rows(out.ToMove), []string{"session " + k.id}) || !there(filepath.Join(k.dir, "work")) {
		t.Errorf("%d %+v", code, out)
	}
}

// Of two computers with the folder only one gets another name for it. Nothing in the files of
// either looks changed after that, and on the other one nothing changed at all.
func TestAMoveWithTwoComputers(t *testing.T) {
	x := newTwoApps(t)
	shop, store := filepath.Join(x.home, "shop"), x.storeOf(x.home)
	mine, theirs := x.files(shop), x.files(x.there)
	var out Moved
	if code, text := looksAndGoes(t, x.pc, shop, store, &out); code != 200 || !out.Done || out.Waits != "" {
		t.Fatal(code, text)
	}
	x.drafts(x.pc, 0)
	x.drafts(x.laptop, 0)
	x.same("on the other computer", x.there, theirs)
	now := x.files(store)
	for _, p := range slices.Sorted(maps.Keys(mine)) {
		if there := strings.Replace(p, shop, store, 1); p != shop && filepath.Base(p) != git.Dir && now[there] != mine[p] {
			t.Errorf("%s is %q, and was %q", there, now[there], mine[p])
		}
	}
	if len(now) != len(mine) {
		t.Errorf("there are %d files, and there were %d", len(now), len(mine))
	}
}

// The press goes by what a person saw. If another computer got the folder since then, it loses what
// goes along. So nothing changes until a person saw that too.
func TestAMoveGoesByWhatAPersonSaw(t *testing.T) {
	x := newTwoApps(t)
	shop, store := filepath.Join(x.home, "shop"), filepath.Join(x.home, "store")
	was, all := x.files(x.home), asJSON(t, x.all())
	look := func() ToMove { return x.pc.LookAtMove(t.Context(), shop, "", "store", false) }
	links := func(yes bool) {
		if yes {
			if err := x.laptop.LinkFolder(x.there); err != nil {
				t.Error(err)
			}
		} else {
			for _, f := range x.laptop.Config().Folders {
				ok(t, x.laptop.ChangeHere(wire.Change{Folder: f.Path, What: wire.Link, To: wire.No}))
			}
		}
		eventually(t, "the server knows it", func() bool { return len(look().Others) > 0 == yes })
	}
	press := func(saw ToMove) (code int, out Moved) {
		code, _ = inWindow(x.pc, "POST", "/app/folder/move", map[string]any{"path": shop, "name": "store", "saw": saw}, &out)
		return code, out
	}
	stays := func(when string, code int, out Moved) {
		t.Helper()
		if code != 409 || !out.More || out.Done || len(out.InWay) > 0 || len(out.Others) != 1 || out.Others[0].Path != filepath.Join(x.there, "shop") || out.Along.Instructions != 1 {
			t.Errorf("%s: %d %+v", when, code, out)
		}
		if there(store) || !sameFiles(x.files(x.home), was) || asJSON(t, x.all()) != all {
			t.Errorf("%s something changed", when)
		}
	}
	links(false)
	saw := look()
	links(true)
	code, out := press(saw)
	stays("it came after the look", code, out)

	// Or while the app looks once more, just before the server holds the folder.
	links(false)
	f := &flaky{next: x.pc.opt.Client.Transport}
	x.pc.opt.Client.Transport = f
	var once atomic.Bool
	hook := func(do string, came bool) error {
		if do == wire.MoveHold && !came && !once.Swap(true) {
			links(true)
		}
		return nil
	}
	f.hook.Store(&hook)
	code, out = press(saw)
	if stays("it came before the hold", code, out); !once.Load() {
		t.Error("it did not come to a hold")
	}

	// Now that is on the page, and the same press does it.
	if code, out = press(out.ToMove); code != 200 || !out.Done || out.More || !there(store) {
		t.Errorf("%d %+v", code, out)
	}
}

// Less than a person saw is no reason to ask again, and each thing more is.
func TestWhatIsMoreThanAPersonSaw(t *testing.T) {
	saw := ToMove{Others: []wire.HasToo{{Computer: "a", Path: "/w", Sure: true}, {Computer: "b", Path: "/w"}}, Joined: []wire.HasToo{{Computer: "c", Path: "/n"}},
		Along: GoesAlong{Sessions: 2, Along: wire.Along{Skills: 2}}, Joins: wire.Along{Memory: 1}, Stays: []wire.Stays{{Kind: "start", Folder: "n"}}, Closes: []string{"/w/r"},
		Tools: []wire.ToolThere{{ID: "t", Name: "Notes"}, {ID: "u", Name: "Mail"}}}
	for name, c := range map[string]struct {
		more bool
		is   func(*ToMove)
	}{
		"the same":                {false, func(*ToMove) {}},
		"nobody has it any more":  {false, func(x *ToMove) { *x = ToMove{} }},
		"one may have it, or not": {false, func(x *ToMove) { x.Others[0].Sure, x.Others[1].Off = false, true }},
		"more sessions":           {false, func(x *ToMove) { x.Along.Sessions = 9 }},
		"more that nobody loses":  {false, func(x *ToMove) { x.Others, x.Along.Skills = nil, 5 }},
		"another one":             {true, func(x *ToMove) { x.Others[1].Computer = "d" }},
		"one has it after all":    {true, func(x *ToMove) { x.Others[1].Sure = true }},
		"one loses more":          {true, func(x *ToMove) { x.Along.Files = 1 }},
		"one has the new name":    {true, func(x *ToMove) { x.Joined[0].Path = "/m" }},
		"more counts under it":    {true, func(x *ToMove) { x.Joins.Instructions = 1 }},
		"something else stays":    {true, func(x *ToMove) { x.Stays[0].Kind = "file" }},
		"a tool waits no longer":  {false, func(x *ToMove) { x.Tools = x.Tools[1:] }},
		"it has another name now": {false, func(x *ToMove) { x.Tools = []wire.ToolThere{{ID: "t", Name: "Jots"}} }},
		"another tool waits": {true, func(x *ToMove) {
			x.holds(wire.Moving{Tools: []wire.ToolThere{{ID: "v", Name: "Notes"}}})
			x.Others, x.Along = saw.Others, saw.Along
		}},
		"another opening is closed": {true, func(x *ToMove) { x.Closes = []string{"/w/r", "/w/s"} }},
	} {
		x := saw
		x.Others, x.Joined, x.Stays = slices.Clone(saw.Others), slices.Clone(saw.Joined), slices.Clone(saw.Stays)
		if c.is(&x); x.losesMore(saw) != c.more {
			t.Errorf("%s: it is not %v", name, c.more)
		}
	}
}

// Only the window of this computer can ask it, and only for another name.
func TestWhoMayMoveAFolder(t *testing.T) {
	x := newTwoApps(t)
	shop := filepath.Join(x.home, "shop")
	body := map[string]string{"path": shop, "name": "store"}
	for _, name := range []string{"phone", "pc", "laptop", "stranger"} {
		for _, at := range []string{"/app/folder/move", "/api/app/folder/move"} {
			if code, text := x.do(&http.Client{Transport: peer{name, x.url}}, "POST", at, body, nil); code < 300 {
				t.Errorf("%s, %s: %d %s", name, at, code, text)
			}
		}
	}
	x.pc.guard(1)
	if code, text := inWindow(x.pc, "POST", "/app/folder/move", body, nil); code != 403 {
		t.Errorf("while a session has the mouse: %d %s", code, text)
	}
	x.pc.guard(-1)
	folder(t, x.home, "clients")
	for _, q := range []map[string]string{{"path": shop, "name": "store", "in": filepath.Join(x.home, "clients")}, {"path": shop, "in": filepath.Join(x.home, "clients")}, {"path": shop}, {"name": "store"}} {
		if code, text := inWindow(x.pc, "POST", "/app/folder/move", q, nil); code < 400 {
			t.Errorf("%v: %d %s", q, code, text)
		}
	}
	for _, name := range []string{"..", "a/b", "shop", "", "con"} {
		var out Moved
		if code, text := inWindow(x.pc, "POST", "/app/folder/move", map[string]string{"path": shop, "name": name}, &out); code < 400 || out.Done {
			t.Errorf("%q: %d %s", name, code, text)
		}
	}
	if !there(shop) || there(filepath.Join(x.home, "store")) || there(filepath.Join(x.home, "clients", "shop")) {
		t.Error("the folder went")
	}
}

// A name of something else is never written over, on each system.
func TestRenameTakesNoPlace(t *testing.T) {
	dir := t.TempDir()
	from := folder(t, dir, "from")
	write(t, "x", from, "a.txt")
	for name, makes := range map[string]func(at string){
		"empty": func(at string) { folder(t, at) },
		"full":  func(at string) { write(t, "y", folder(t, at), "b.txt") },
		"file":  func(at string) { write(t, "z", at) },
	} {
		to := filepath.Join(dir, name)
		makes(to)
		if err := renameNew(from, to); err == nil || !there(from) || !there(to) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, to := range []string{filepath.Join(dir, "From"), filepath.Join(dir, "to")} {
		if err := renameNew(from, to); err != nil {
			t.Fatal(err)
		}
		if from = to; !there(filepath.Join(to, "a.txt")) {
			t.Errorf("it is not at %s", to)
		}
	}
}
