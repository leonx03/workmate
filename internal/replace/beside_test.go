package replace

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/ready"
)

func (p *place) helper(app, text string) {
	p.t.Helper()
	if err := os.WriteFile(helperOf(app), []byte(text), 0o700); err != nil {
		p.t.Fatal(err)
	}
}

func (p *place) helps(want string) {
	p.t.Helper()
	b, _ := os.ReadFile(helperOf(p.app))
	if string(b) != want {
		p.t.Errorf("the helper beside the app is %q, want %q", b, want)
	}
	if _, err := os.Stat(helperOf(p.app) + newExt); err == nil {
		p.t.Error("what was laid ready is still there")
	}
}

func TestTheHelperComesAlong(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ role, was, comes, want string }{
		"first":     {"new", "", "helper 2", "helper 2"},
		"newer":     {"new", "helper 1", "helper 2", "helper 2"},
		"none":      {"new", "helper 1", "", "helper 1"},
		"goes back": {"ends", "helper 1", "helper 2", "helper 1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPlace(t, c.role)
			p.open()
			if c.was != "" {
				p.helper(p.app, c.was)
			}
			if c.comes != "" {
				p.helper(p.fresh, c.comes)
			}
			p.update(map[string]int{"new": exitDone, "ends": exitBack}[c.role], p.appArgs()...)
			p.helps(c.want)
		})
	}
}

// Wherever it is cut off, starting it again brings the helper that belongs to the app.
func TestTheHelperAfterACut(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	p.open()
	p.helper(p.app, "helper 1")
	p.helper(p.fresh, "helper 2")
	r := &runner{o: options{app: p.app, fresh: p.fresh}, t: usual, dir: p.set, out: &strings.Builder{}}
	r.st.Place = p.app
	if err := r.layHelper(); err != nil {
		t.Fatal(err)
	}
	r.putHelper() // the app is not known to work
	if b, _ := os.ReadFile(helperOf(p.app)); string(b) != "helper 1" {
		t.Fatalf("%q came before the app was known to work", b)
	}
	r.st.App = partNew
	r.putHelper()
	p.helps("helper 2")
	r.putHelper()
	if out := r.out.(*strings.Builder).String(); out != "" {
		t.Error(out)
	}
}

// Windows asks a person to trust it, so nobody may change it once it was put ready,
// or lay one beside a version that had none.
func TestAHelperThatChangedIsNotPutThere(t *testing.T) {
	t.Parallel()
	for _, had := range []string{"", "helper 2"} {
		p := newPlace(t, "new")
		p.open()
		p.helper(p.app, "helper 1")
		if had != "" {
			p.helper(p.fresh, had)
		}
		p.update(exitDone, append(p.appArgs(), "-ready")...)
		x := p.offer()
		p.helper(p.fresh, "something else")
		p.update(exitCannot, "-go", x.ID)
		p.helps("helper 1")
		if roleOf(p.app) != "old" {
			t.Errorf("the app in %s was replaced", filepath.Base(p.app))
		}
	}
}

// A release brings the helper too, and only the one that its signed list names.
func TestTheHelperOfARelease(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		has    bool
		tamper func(p *place, x ready.Offer, own string) // own is the helper of the release
		want   string
	}{
		"comes along": {true, nil, "helper 2"},
		"has none":    {false, nil, "helper 1"},
		"changed":     {true, func(p *place, x ready.Offer, own string) { os.WriteFile(own, []byte("something else"), 0o700) }, ""},
		"another one, also in the offer": {true, func(p *place, x ready.Offer, own string) {
			os.WriteFile(own, []byte("something else"), 0o700)
			x.Files = append(slices.DeleteFunc(x.Files, func(f ready.File) bool { return f.Path == own }), ready.File{Path: own, Sum: hashOf([]byte("something else"))})
			x.Write(p.set)
		}, ""},
		"one laid beside a release without": {false, func(p *place, x ready.Offer, own string) {
			os.WriteFile(own, []byte("something else"), 0o700)
			x.Files = append(slices.DeleteFunc(x.Files, func(f ready.File) bool { return f.Path == own }), ready.File{Path: own, Sum: hashOf([]byte("something else"))})
			x.Write(p.set)
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPlace(t, "new")
			p.open()
			p.helper(p.app, "helper 1")
			d := newDraft(t, filepath.Join(p.dir, "a release"), "2026.12.28", dayOf, programOf(t, "new"), programOf(t, "updater"))
			if c.has {
				d.adds(ready.ForAdmin, []byte("helper 2"))
			}
			p.takes(exitDone, "Workmate 2026.12.28 is ready", d.signs())
			x := p.offer()
			own := slices.IndexFunc(x.Files, func(f ready.File) bool { return f.Path == helperOf(x.New.Path) })
			if c.has != (own >= 0) {
				t.Fatalf("ready are also %+v", x.Files)
			}
			if c.tamper != nil {
				c.tamper(p, x, helperOf(x.New.Path))
			}
			cmd := exec.Command(x.Program.Path, "-go", x.ID, "-settings", p.set, "-apart")
			cmd.Env = p.env()
			out, err := cmd.CombinedOutput()
			if c.want == "" {
				if err == nil {
					p.ends(outcomeNothing)
				}
				p.helps("helper 1")
				if roleOf(p.app) != "old" {
					t.Errorf("the app was replaced: %s", out)
				}
				return
			}
			if err != nil {
				t.Fatalf("%v %s", err, out)
			}
			p.ends(outcomeNew)
			p.helps(c.want)
		})
	}
}
