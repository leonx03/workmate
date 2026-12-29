package app

import (
	"archive/tar"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// actsForPrivate is the part of actsAsDocker that private threads need: it keeps volumes and
// sandboxes by name, as files, and what came in as chosen files. A call fails if a line of the
// file "breaks" is in it.
func actsForPrivate(here string, args []string) (code int, did bool) {
	all, at := strings.Join(args, " "), func(p ...string) string { return filepath.Join(append([]string{here}, p...)...) }
	if b, err := os.ReadFile(at("breaks")); err == nil {
		for line := range strings.SplitSeq(string(b), "\n") {
			if strings.Contains(all, line) {
				fmt.Fprintln(os.Stderr, "it breaks at "+line+", with a-secret-name.txt")
				return 1, true
			}
		}
	}
	list := func(dir string) {
		names, _ := os.ReadDir(at(dir))
		for _, x := range names {
			fmt.Println(x.Name())
		}
	}
	last := args[len(args)-1]
	switch {
	case args[0] == "ps":
		list("boxes")
	case args[0] == "rm":
		os.Remove(at("boxes", last))
	case strings.HasPrefix(all, "volume ls"):
		list("volumes")
	case strings.HasPrefix(all, "volume create"):
		os.MkdirAll(at("volumes", last), 0o700)
	case strings.HasPrefix(all, "volume rm"):
		os.RemoveAll(at("volumes", last))
	case args[0] == "run" && strings.Contains(all, "-private-"):
		name := args[slices.Index(args, "--name")+1]
		os.MkdirAll(at("boxes"), 0o700)
		os.WriteFile(at("boxes", name), nil, 0o600)
		fmt.Print("H\x00\x00\x00\x00\x00\x00\x00\x00")
		io.Copy(io.Discard, os.Stdin)
		os.Remove(at("boxes", name))
	case args[0] == "exec" && strings.Contains(all, " take "):
		b, err := io.ReadAll(os.Stdin)
		if err != nil || os.WriteFile(at("files.tar"), b, 0o600) != nil {
			return 1, true
		}
	case args[0] == "exec" && strings.Contains(all, "/usr/bin/touch"):
		os.WriteFile(at("volumes", boxIn(args)+"-login", "begun"), nil, 0o600)
	case args[0] == "exec" && strings.Contains(all, "/usr/bin/test -f"):
		if _, err := os.Stat(at("volumes", boxIn(args)+"-login", "begun")); err != nil {
			return 1, true
		}
	case args[0] == "exec" && strings.Contains(all, "/usr/bin/realpath"):
		if last == "/work/leak" {
			last = "/login/x"
		}
		fmt.Println(last)
	default:
		return 0, false
	}
	return 0, true
}

func boxIn(args []string) string {
	return args[slices.IndexFunc(args, func(x string) bool { return strings.Contains(x, "-private-") })]
}

type privateTest struct {
	*dockerTest
	file string // that starts the model
	mu   sync.Mutex
	said []wire.Event
}

const madeUpKey = "a-made-up-key"

func newPrivateTest(t *testing.T) *privateTest {
	d := newDockerTest(t)
	d.put("image")
	home := t.TempDir()
	ok(t, os.WriteFile(filepath.Join(d.here, "agent"), []byte(filepath.Join(home, "hears")), 0o600))
	_, file := withLocal(t, d.App, home)
	setLocal(t, d.App, func(x *agent.Account) { x.Key, x.URL = madeUpKey, x.URL+"/base" })
	t.Cleanup(d.threads.close)
	return &privateTest{dockerTest: d, file: file}
}

func (p *privateTest) heard(ev wire.Event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.said = append(p.said, ev)
}

func (p *privateTest) count(kind string) (n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, ev := range p.said {
		if ev.Kind == kind {
			n++
		}
	}
	return n
}

func newID(t *testing.T) store.PrivateID {
	id, good := store.ReadPrivateID(store.NewID())
	if !good {
		t.Fatal("no ID")
	}
	return id
}

func (p *privateTest) with(id store.PrivateID) PrivateStart {
	return PrivateStart{ID: id, Account: "o", Model: local, Hear: p.heard}
}

// filesIn gives all files of a folder with what is in them, but not those that the stand-ins write.
func allUnder(t *testing.T, dir string) map[string]string {
	t.Helper()
	all := map[string]string{}
	ok(t, filepath.WalkDir(dir, func(at string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(at)
		all[at] = string(b)
		return err
	}))
	return all
}

func (p *privateTest) left() string {
	names := []string{}
	for _, dir := range []string{"volumes", "boxes"} {
		list, _ := os.ReadDir(filepath.Join(p.here, dir))
		for _, x := range list {
			names = append(names, x.Name())
		}
	}
	return strings.Join(names, " ")
}

func writeAt(t *testing.T, path, text string) string {
	t.Helper()
	ok(t, os.MkdirAll(filepath.Dir(path), 0o700))
	ok(t, os.WriteFile(path, []byte(text), 0o600))
	return path
}

func choose1(t *testing.T, path string) box.Chosen {
	t.Helper()
	f, err := ChoosePrivateFile(path)
	ok(t, err)
	return f
}

func TestAPrivateThread(t *testing.T) {
	p := newPrivateTest(t)
	mustTick(t, p.App, local, false)
	id := newID(t)
	name, volumes := p.PrivatePlaces(id)
	s := p.with(id)
	file := writeAt(t, filepath.Join(t.TempDir(), "a-secret-folder", "a-secret-name.txt"), "a-secret-word")
	s.Files = []box.Chosen{choose1(t, file), choose1(t, file)}
	called := ""
	s.Tools = []agent.Tool{{Name: "choose"}}
	s.Call = func(tool string, _ json.RawMessage) agent.Reply { called += tool; return agent.Reply{OK: true} }
	ok(t, p.haveImage(t.Context()))
	p.until("the images are cleaned up", func() bool { return p.called("docker builder prune") >= 2 })
	before := allUnder(t, p.opt.Dir)
	x, err := p.StartPrivate(t.Context(), s)
	ok(t, err)

	in, err := os.Open(filepath.Join(p.here, "files.tar"))
	ok(t, err)
	got := []string{}
	for r := tar.NewReader(in); ; {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		ok(t, err)
		b, _ := io.ReadAll(r)
		got = append(got, h.Name+"="+string(b))
	}
	in.Close()
	if !slices.Equal(got, []string{"1/a-secret-name.txt=a-secret-word", "2/a-secret-name.txt=a-secret-word"}) {
		t.Errorf("in the sandbox came %q", got)
	}

	// Its sandbox has two volumes of its own, and nothing else of this computer.
	run := ""
	for line := range strings.Lines(p.calls()) {
		if strings.HasPrefix(line, "docker run ") {
			run += line
		}
	}
	args := strings.Fields(run)
	mounts := []string{}
	for i, a := range args {
		if a == "--volume" {
			mounts = append(mounts, args[i+1])
		}
		if slices.ContainsFunc([]string{"--mount", "-v", "--publish", "-p", "--link", "--volumes-from", "--device", "--privileged", "--label", "--dns", "--add-host", "--env-file"}, func(x string) bool { return a == x || strings.HasPrefix(a, x+"=") }) {
			t.Errorf("its sandbox has %s", a)
		}
		if a == "--env" && !strings.HasSuffix(args[i+1], "=") {
			t.Errorf("its sandbox gets %s", args[i+1])
		}
	}
	if !slices.Equal(mounts, []string{volumes[1] + ":/login", volumes[0] + ":/work"}) || !strings.Contains(run, " --name "+name+" ") || !strings.Contains(run, " --network none ") || !strings.Contains(run, " --log-driver none ") {
		t.Errorf("it starts with %s", run)
	}

	for i := range 2 {
		ok(t, x.Say(t.Context(), "a-secret-question"))
		p.until("it answers", func() bool { return p.count(wire.Done) == i+1 })
	}
	if x.Talk() != "talk" {
		t.Errorf("its conversation is %q", x.Talk())
	}
	brief, _ := os.ReadFile(readAgent(t, p.here) + ".brief")
	if hears := strings.Trim(string(brief), "\"\n"); !strings.HasPrefix(hears, "You work in a closed sandbox") || !strings.HasSuffix(hears, "that cannot work here.") || strings.Contains(hears, "read_outside") {
		t.Errorf("its agent hears %s", brief)
	}

	// No list, tool or command for ordinary sessions meets it.
	if p.boxOf(id.String()) != nil || len(p.boxNames()) != 0 || len(p.opt.Agent.AtWork())+len(p.working()) != 0 {
		t.Error("it is among the ordinary sandboxes or sessions")
	}
	for _, tool := range append(slices.Clone(tools), putTool, filesTool, computerTool, deskTool, adminTool) {
		if r := p.call(id.String(), tool.Name, json.RawMessage(`{}`)); r.OK || r.Text != noTool(tool.Name) {
			t.Errorf("%s: %+v", tool.Name, r)
		}
		if r := x.host.Call(id.String(), tool.Name, nil); r.OK || r.Text != noTool(tool.Name) {
			t.Errorf("its agent has %s: %+v", tool.Name, r)
		}
	}
	if r := x.host.Call(id.String(), "choose", nil); !r.OK || called != "choose" {
		t.Errorf("a tool of its own: %+v", r)
	}
	for _, kind := range []string{wire.User, wire.Forget, wire.Compact, "stop"} {
		p.do(t.Context(), wire.Command{Type: kind, Session: id.String(), ID: "x", Folder: p.cfg.Folders[0].Path, Account: "o", Place: wire.Sandbox, Text: "hello"})
	}
	p.works.pending.Wait()
	if err := p.bring(t.Context(), id.String()); err != nil || strings.Contains(p.calls(), "give-back") || strings.Contains(p.calls(), "take-in") {
		t.Errorf("its commits come out: %v", err)
	}

	if _, err := p.StartPrivate(t.Context(), p.with(id)); !errors.Is(err, errPrivateHere) {
		t.Errorf("open twice: %v", err)
	}
	x.Close()
	begun := p.called("docker run ")
	if err := x.Say(t.Context(), "hello"); !errors.Is(err, errPrivateOver) || p.called("docker run ") != begun {
		t.Errorf("it is closed: %v", err)
	}
	if got := p.left(); got != volumes[1]+" "+volumes[0] {
		t.Errorf("after it is closed there is %q", got)
	}
	if _, err := p.StartPrivate(t.Context(), p.with(id)); !errors.Is(err, box.ErrTaken) {
		t.Errorf("a new one with the same ID: %v", err)
	}
	again := p.with(id)
	again.Again, again.Talk = true, "talk"
	x, err = p.StartPrivate(t.Context(), again)
	ok(t, err)
	ok(t, x.Say(t.Context(), "a-secret-question"))
	p.until("it goes on", func() bool { return p.count(wire.Done) == 3 })
	if !strings.Contains(p.calls(), "--resume talk") {
		t.Error("it began another conversation")
	}
	// Its agent goes for want of work, and comes back in a sandbox with the same files.
	x.host.Stop(id.String())
	ok(t, x.Say(t.Context(), "a-secret-question"))
	p.until("it comes back", func() bool { return p.count(wire.Done) == 4 })

	if list, err := p.PrivatesLeft(t.Context()); err != nil || !slices.Equal(list, []store.PrivateID{id}) {
		t.Errorf("on this computer are %v %v", list, err)
	}
	ok(t, p.DropPrivate(t.Context(), id))
	if list, err := p.PrivatesLeft(t.Context()); err != nil || len(list) != 0 || p.left() != "" || p.threads.has(id.String()) {
		t.Errorf("after deleting there is %q %v %v", p.left(), list, err)
	}
	ok(t, p.DropPrivate(t.Context(), id)) // once more is no error

	// Nothing of it is on the computer, or in what Docker is told.
	after := allUnder(t, p.opt.Dir)
	for at, text := range after {
		if was, there := before[at]; !there || was != text {
			t.Errorf("the folder of the app changed: %s", filepath.Base(at))
		}
	}
	for _, word := range []string{"a-secret", madeUpKey, p.cfg.Folders[0].Path, "example.com"} {
		if strings.Contains(p.calls(), word) {
			t.Errorf("Docker is told %q", word)
		}
	}
}

func readAgent(t *testing.T, here string) string {
	b, err := os.ReadFile(filepath.Join(here, "agent"))
	ok(t, err)
	return string(b)
}

func TestAPrivateThreadIsRefused(t *testing.T) {
	p := newPrivateTest(t)
	try := func(what string, want error, change func(*PrivateStart)) {
		t.Helper()
		s := p.with(newID(t))
		if change != nil {
			change(&s)
		}
		if _, err := p.StartPrivate(t.Context(), s); err == nil || want != nil && !errors.Is(err, want) {
			t.Errorf("%s: %v", what, err)
		}
	}
	try("a model that nobody switched on", errPrivateOff, nil)
	mustTick(t, p.App, local, false)
	try("another model", errPrivateOff, func(s *PrivateStart) { s.Model = "example-12b-q8" })
	try("an outside model", nil, func(s *PrivateStart) { s.Account = "c" })
	try("no ID", errPrivateBegin, func(s *PrivateStart) { s.ID = store.PrivateID{} })
	try("nobody hears it", errPrivateBegin, func(s *PrivateStart) { s.Hear = nil })
	try("tools that nobody carries out", errPrivateBegin, func(s *PrivateStart) { s.Tools = []agent.Tool{{Name: "x"}} })
	try("new files for one that goes on", errPrivateBegin, func(s *PrivateStart) { s.Again, s.Files = true, []box.Chosen{{}} })
	if p.calls() != "" {
		t.Errorf("Docker was asked:\n%s", p.calls())
	}
	try("one that goes on and was never here", box.ErrNotWhole, func(s *PrivateStart) { s.Again = true })
	many := make([]box.Chosen, 21)
	for i := range many {
		many[i] = box.Chosen{Name: "x", Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("")), nil }}
	}
	try("too many files", box.ErrNotIn, func(s *PrivateStart) { s.Files = many })
	for _, name := range []string{"", ".", "..", "a/b", "a\x00b", "a\xffb", strings.Repeat("a", 256)} {
		try("a file with a bad name", box.ErrNotIn, func(s *PrivateStart) { s.Files = []box.Chosen{{Name: name, Open: many[0].Open}} })
	}
	try("a large file", box.ErrNotIn, func(s *PrivateStart) {
		s.Files = []box.Chosen{{Name: "x", Size: box.MaxChosen + 1, Open: many[0].Open}}
	})
	if got := p.left(); got != "" || len(p.threads.all) != 0 {
		t.Errorf("there is %q", got)
	}
	p.put("off")
	p.opt.Sandbox, p.boxes.ready = &box.Engine{}, false
	try("without Docker", box.ErrNone, nil)
	if _, err := p.PrivatesLeft(t.Context()); err == nil {
		t.Error("without Docker nobody knows what is left, and it says that nothing is")
	}
}

// Whatever breaks, nothing of a new one stays. If that fails too, as after a crash, what stays
// is known, is never used by a thread, and can be removed later.
func TestAPrivateThreadThatBreaks(t *testing.T) {
	for at, stays := range map[string]bool{"volume create NAME-work": false, "volume create NAME-login": true, "run --rm": true, "mkdir -p": true, " take 1": true, "/usr/bin/touch": true} {
		for _, crash := range []bool{false, true} {
			t.Run(fmt.Sprint(at, ", crash ", crash), func(t *testing.T) {
				p := newPrivateTest(t)
				mustTick(t, p.App, local, false)
				ok(t, p.haveImage(t.Context()))
				id := newID(t)
				name, _ := p.PrivatePlaces(id)
				breaks := strings.ReplaceAll(at, "NAME", name)
				if crash {
					breaks += "\nvolume rm"
				}
				writeAt(t, filepath.Join(p.here, "breaks"), breaks)
				s := p.with(id)
				s.Files = []box.Chosen{choose1(t, writeAt(t, filepath.Join(t.TempDir(), "a-secret-name.txt"), "a-secret-word"))}
				_, err := p.StartPrivate(t.Context(), s)
				if err == nil || p.threads.has(id.String()) {
					t.Fatalf("it began: %v", err)
				}
				if at == " take 1" && !crash && (strings.Contains(err.Error(), "a-secret") || !errors.Is(err, box.ErrNotIn)) {
					t.Errorf("it says %v", err)
				}
				ok(t, os.Remove(filepath.Join(p.here, "breaks")))
				list, err := p.PrivatesLeft(t.Context())
				ok(t, err)
				if left := len(list) > 0; left != (crash && stays) {
					t.Fatalf("known to be left: %v; there is %q", list, p.left())
				}
				again := p.with(id)
				again.Again = true
				if _, err := p.StartPrivate(t.Context(), again); !errors.Is(err, box.ErrNotWhole) {
					t.Errorf("half a thread goes on: %v", err)
				}
				if len(list) > 0 {
					if _, err := p.StartPrivate(t.Context(), s); !errors.Is(err, box.ErrTaken) || len(p.left()) == 0 {
						t.Errorf("a new one takes what is left: %v", err)
					}
				}
				ok(t, p.DropPrivate(t.Context(), id))
				if p.left() != "" {
					t.Errorf("after deleting there is %q", p.left())
				}
			})
		}
	}
}

// A sandbox that a crash left running ends before its thread goes on.
func TestAPrivateSandboxThatWasLeft(t *testing.T) {
	p := newPrivateTest(t)
	mustTick(t, p.App, local, false)
	id := newID(t)
	x, err := p.StartPrivate(t.Context(), p.with(id))
	ok(t, err)
	x.Close()
	name, volumes := p.PrivatePlaces(id)
	writeAt(t, filepath.Join(p.here, "boxes", name), "")
	s := p.with(id)
	s.Again = true
	x, err = p.StartPrivate(t.Context(), s)
	ok(t, err)
	x.Close()
	if p.called("docker rm --force "+name) != 1 {
		t.Errorf("it was not taken away first:\n%s", p.calls())
	}
	for _, v := range volumes { // somebody took it away; Docker would make an empty one
		had := filepath.Join(p.here, "volumes", v)
		ok(t, os.Rename(had, had+"-aside"))
		begun := p.called("docker run ")
		if _, err := p.StartPrivate(t.Context(), s); !errors.Is(err, box.ErrNotWhole) || p.called("docker run ") != begun {
			t.Errorf("without %s: %v", v, err)
		}
		ok(t, os.Rename(had+"-aside", had))
	}
	writeAt(t, filepath.Join(p.here, "boxes", name), "")
	ok(t, p.DropPrivate(t.Context(), id))
	if p.left() != "" {
		t.Errorf("after deleting there is %q", p.left())
	}
}

// When the yes goes, what is at work stops, and its sandbox ends.
func TestAPrivateThreadEndsWithItsYes(t *testing.T) {
	for name, off := range map[string]func(p *privateTest){
		"a person switches it off": func(p *privateTest) {
			press(p.App, http.MethodPost, "/app/accounts/o/private", map[string]any{"model": local, "on": false})
		},
		"off and on again": func(p *privateTest) {
			press(p.App, http.MethodPost, "/app/accounts/o/private", map[string]any{"model": local, "on": false})
			mustTick(p.t, p.App, local, false)
		},
		"another address": func(p *privateTest) { setLocal(p.t, p.App, func(x *agent.Account) { x.URL += "x" }) },
		"the file that starts it changed": func(p *privateTest) {
			ok(p.t, os.WriteFile(p.file, []byte("something else"), 0o600))
			p.checkPrivates()
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPrivateTest(t)
			mustTick(t, p.App, local, false)
			x, err := p.StartPrivate(t.Context(), p.with(newID(t)))
			ok(t, err)
			ok(t, x.Say(t.Context(), "think"))
			off(p)
			p.until("it is closed", func() bool { return !p.threads.has(x.id) })
			if p.count(wire.Stopped) != 1 || !strings.Contains(p.said[len(p.said)-1].Text, "did not switch this model on") {
				t.Errorf("it does not say why: %+v", p.said)
			}
			if got := p.left(); strings.Contains(got, x.id+" ") || strings.HasSuffix(got, x.id) {
				t.Errorf("its sandbox is still there: %q", got)
			}
			if err := x.Say(t.Context(), "hello"); err == nil {
				t.Error("it goes on")
			}
		})
	}
}

// Each yes has a number of its own: a way from before one is over for good.
func TestAWayFromBeforeANewYes(t *testing.T) {
	a, home := newApp(t)
	withLocal(t, a, home)
	ended := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			return
		}
		io.Copy(io.Discard, r.Body)
		io.WriteString(w, "the first words")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(ended)
	}))
	t.Cleanup(s.Close)
	setLocal(t, a, func(x *agent.Account) { x.URL = s.URL })
	mustTick(t, a, local, false)
	first := a.Config().Privates[0].Yes
	way, _, err := a.privateWay("o", local)
	ok(t, err)
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.URL+"/v1/messages", strings.NewReader("x"))
	ok(t, err)
	resp, err := way.RoundTrip(r)
	ok(t, err)
	ok(t, a.SetPrivate(t.Context(), "o", local, false, false, ""))
	if b, err := io.ReadAll(resp.Body); err == nil || string(b) != "the first words" {
		t.Errorf("the answer goes on: %q %v", b, err)
	}
	resp.Body.Close()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("the server goes on")
	}
	mustTick(t, a, local, false)
	if again := a.Config().Privates[0].Yes; first == "" || again == "" || again == first {
		t.Errorf("the numbers are %q and %q", first, again)
	}
	if err := over(t, way, s.URL); err == nil {
		t.Error("the way from before works again")
	}
	if len(a.yeses.all) != 0 {
		t.Errorf("%d are kept", len(a.yeses.all))
	}
	if _, _, err := a.privateWay("o", local); err != nil {
		t.Errorf("a new way: %v", err)
	}
}

// A yes that went by itself is over, also if the disk does not take that.
func TestAYesThatCannotBeWrittenDown(t *testing.T) {
	a, home := newApp(t)
	_, file := withLocal(t, a, home)
	mustTick(t, a, local, false)
	way, _, err := a.privateWay("o", local)
	ok(t, err)
	ok(t, os.WriteFile(file, []byte("something else"), 0o600))
	settings := filepath.Join(a.opt.Dir, "config.json")
	ok(t, os.Remove(settings))
	ok(t, os.MkdirAll(filepath.Join(settings, "x"), 0o700))
	a.checkPrivates()
	select {
	case <-way.Over:
	default:
		t.Error("the way goes on")
	}
	if p, _ := a.Config().Privates.of("o", local); !p.On {
		t.Error("it was written down, so this tests nothing")
	}
}

// Its gate has the mark, its own path and only its model, and gives the agent no address or key.
func TestTheGateOfAPrivateThread(t *testing.T) {
	p := newPrivateTest(t)
	mustTick(t, p.App, local, false)
	x, err := p.StartPrivate(t.Context(), p.with(newID(t)))
	ok(t, err)
	g := x.gate()
	if g.Private == nil || *g.Private != (box.Answers{Path: "/base", Model: local}) || g.OwnWay != http.RoundTripper(x.way) || g.OwnKey != madeUpKey || g.Hosts != nil || g.Allow != nil || g.GitHub != nil || g.Route != nil {
		t.Errorf("its gate is %+v", g)
	}
	if u, err := url.Parse(x.account.URL); err != nil || u.Host != "" || u.Path != "/base" || x.account.Key != "" || x.account.Dir != "" {
		t.Errorf("its agent gets %+v", x.account)
	}
	for what, want := range map[string]string{"/work/files/1/x": wire.Yes, "/work/thread/x": wire.Yes, "/login/x": wire.No, "/work/leak": wire.No, "/workx": wire.No, "/proc/self/environ": wire.No, "x": wire.No, "": wire.No} {
		for _, do := range []string{"Read", wire.Write} {
			if got := x.decide("", agent.Action{What: do, Paths: []string{what}}); got != want {
				t.Errorf("%s %q: %s", do, what, got)
			}
		}
	}
	for what, want := range map[string]string{wire.Run: wire.Yes, wire.Net: wire.No, "Glob": wire.No, "Grep": wire.No, "Something": wire.No, "Read": wire.No} {
		if got := x.decide("", agent.Action{What: what}); got != want {
			t.Errorf("%s: %s", what, got)
		}
	}
}

func TestWhatAPersonChose(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	reads := func(f box.Chosen) (string, error) {
		in, err := f.Open()
		if err != nil {
			return "", err
		}
		defer in.Close()
		var b strings.Builder
		_, err = io.Copy(&b, in)
		return b.String(), err
	}
	f := choose1(t, writeAt(t, at("a-secret-name.txt"), "as it was"))
	if text, err := reads(f); err != nil || text != "as it was" || f.Name != "a-secret-name.txt" || f.Size != 9 {
		t.Errorf("%q %v %+v", text, err, f.Size)
	}
	is := func(what string, want error) {
		t.Helper()
		if _, err := reads(f); !errors.Is(err, want) || strings.Contains(err.Error(), "a-secret") {
			t.Errorf("%s: %v", what, err)
		}
	}
	for what, text := range map[string]string{"as long, and another text": "as it is!", "longer": "as it was, and more", "shorter": "as it", "empty": ""} {
		writeAt(t, at("a-secret-name.txt"), text)
		is(what, errAnotherFile)
	}
	ok(t, os.Remove(at("a-secret-name.txt")))
	is("it is gone", errNoFile)
	ok(t, os.Mkdir(at("a-secret-name.txt"), 0o700))
	is("a folder came in its place", errNoFile)
	ok(t, os.Remove(at("a-secret-name.txt")))
	writeAt(t, at("other"), "as it was")
	if err := os.Symlink(at("other"), at("a-secret-name.txt")); err == nil {
		is("a link came in its place", errLinkedFile)
		if _, err := ChoosePrivateFile(at("a-secret-name.txt")); !errors.Is(err, errLinkedFile) {
			t.Errorf("a link: %v", err)
		}
	} else if runtime.GOOS != "windows" {
		t.Error(err)
	}
	for what, path := range map[string]string{"a folder": dir, "nothing": at("a-secret")} {
		if _, err := ChoosePrivateFile(path); !errors.Is(err, errNoFile) || strings.Contains(err.Error(), "a-secret") {
			t.Errorf("%s: %v", what, err)
		}
	}
	large, err := os.Create(at("large"))
	ok(t, err)
	ok(t, large.Truncate(box.MaxChosen+1))
	large.Close()
	if _, err := ChoosePrivateFile(at("large")); !errors.Is(err, errLargeFile) {
		t.Errorf("a large file: %v", err)
	}
}
