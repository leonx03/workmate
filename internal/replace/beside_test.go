package replace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
