package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// asker stands for the server and a person: it answers each question that this
// computer asks about its own use.
type asker struct {
	a         *App
	yes       bool
	asked     []wire.FarStep
	meanwhile func() // happens while a question is open
	n         int
}

func (s *asker) RoundTrip(r *http.Request) (*http.Response, error) {
	var q wire.FarStep
	if strings.HasSuffix(r.URL.Path, "/step") {
		json.NewDecoder(r.Body).Decode(&q)
	}
	if q.Do == "ask" {
		s.asked = append(s.asked, q)
		if s.meanwhile != nil {
			s.meanwhile()
		}
		id := strings.Split(r.URL.Path, "/")[4]
		s.a.far(context.Background(), wire.Command{Type: wire.FarAnswer, ID: id, OK: s.yes})
	}
	return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
}

// step carries out what a session asks of this computer. Sent says whether a
// session here did ask it.
func (s *asker) step(t *testing.T, do, path, command string, sent bool) (string, error) {
	t.Helper()
	s.n++
	q := wire.Far{ID: "x" + string(rune('a'+s.n)), Session: "s", To: "pc", Do: do, Path: path, Command: command, Kind: wire.Own, Account: "Home", Model: "m-1"}
	if sent {
		defer s.a.fars.sent(q)()
	}
	x := &far{Far: q, stop: func() {}, answer: make(chan bool, 1)}
	s.a.fars.mu.Lock()
	if s.a.fars.all == nil {
		s.a.fars.all = map[string]*far{}
	}
	s.a.fars.all[q.ID] = x
	s.a.fars.mu.Unlock()
	return s.a.farDo(t.Context(), x)
}

func (s *asker) tools() (out []string) {
	for _, q := range s.asked {
		out = append(out, q.Tool)
	}
	return out
}

// leaver is a computer on which all is on that lets a session go on.
func leaver(t *testing.T, place string) (s *asker, dir string) {
	a, home := newApp(t)
	dir = folder(t, home, "work")
	a.LinkFolder(dir)
	let(t, a, wire.Change{Folder: dir, What: wire.Direct, To: wire.Yes}, wire.Change{Folder: dir, Account: "o", What: wire.Who, To: wire.Yes})
	let(t, a, onward(dir)...)
	a.keep(func(c *Config) { c.Far, c.Name, c.Server = true, "pc", "server" })
	a.works.change("s", func(w *work) { *w = work{Folder: dir, Account: "o", Real: "m-1", Place: place} })
	s = &asker{a: a, yes: true}
	a.opt.Client.Transport = s
	return s, dir
}

func TestWhatGoesOnWithoutAQuestion(t *testing.T) {
	change := func(what, to string) func(*asker, string) {
		return func(s *asker, dir string) {
			s.a.keep(func(c *Config) {
				f, r := &c.Folders[0], c.Folders[0].Who["o"]
				switch what {
				case wire.Direct:
					f.Direct = false
				case wire.Write:
					r.Write = to
				case wire.Run:
					r.Run = to
				case wire.Who:
					r.Use = to
				}
				f.Who["o"] = r
			})
		}
	}
	asks := func(what string) func(*asker, string) {
		return func(s *asker, dir string) {
			let(t, s.a, wire.Change{Folder: dir, Account: "o", What: what, To: wire.Asks})
		}
	}
	for name, x := range map[string]struct {
		off    func(s *asker, dir string)
		remote bool
		run    string
		goes   bool // also with that command
	}{
		"all on":                         {},
		"from another computer":          {remote: true},
		"a session that is not known":    {off: func(s *asker, _ string) { s.a.works.change("s", func(w *work) { *w = work{} }) }},
		"direct work is off":             {off: change(wire.Direct, "")},
		"commands ask":                   {off: change(wire.Run, wire.Asks)},
		"commands never":                 {off: change(wire.Run, wire.No)},
		"changing files asks":            {off: change(wire.Write, wire.Asks)},
		"the account may not work there": {off: change(wire.Who, wire.No)},
		"the switch is off":              {off: func(s *asker, dir string) { let(t, s.a, always(dir, kinds.Any, wire.No)) }},
		"the switch of another account": {off: func(s *asker, dir string) {
			c := always(dir, kinds.Any, wire.Yes)
			c.Account = "c"
			let(t, s.a, always(dir, kinds.Any, wire.No), c)
		}},
		"the internet asks":                 {off: asks(wire.Net)},
		"pushing asks":                      {off: asks(wire.Push)},
		"a merge without a yes for pushing": {run: "echo gh pr merge 1", off: asks(wire.Push)},
		"a push without a yes for that":     {run: "echo git push", off: asks(wire.Push)},
		"a merge with a yes for pushing":    {run: "echo gh pr merge 1", goes: true},
		"what names a sign-in":              {run: "echo .ssh/id"},
		"the same, with the switch":         {run: "echo .ssh/id", goes: true, off: func(s *asker, dir string) { let(t, s.a, always(dir, kinds.Any, wire.Yes)) }},
		"GitHub from a local folder":        {run: "gh pr list", off: func(s *asker, _ string) { s.a.keep(func(c *Config) { c.Folders[0].Local = true }) }},
	} {
		for _, place := range []string{wire.Direct, wire.Sandbox} {
			t.Run(name+", "+place, func(t *testing.T) {
				s, dir := leaver(t, place)
				folder(t, filepath.Dir(dir), ".ssh")
				out := folder(t, filepath.Dir(dir), "elsewhere")
				os.WriteFile(filepath.Join(out, "note.txt"), []byte("plum"), 0o600)
				if x.off != nil {
					x.off(s, dir)
				}
				free, command := x.goes || x.off == nil && !x.remote && x.run == "", x.run
				if command == "" {
					command = "echo hi"
				}
				if x.run != "" && !x.goes {
					s.yes = false // it is only about the question
				}
				before := s.a.works.get("s").Out

				s.step(t, wire.FarRun, out, command, !x.remote)
				s.step(t, wire.FarStart, out, command, !x.remote)
				want := []string{"Run", "Start"}
				if x.run == "" {
					if got, err := s.step(t, wire.FarLook, filepath.Join(out, "note.txt"), "", !x.remote); err != nil || got != "plum" {
						t.Errorf("reading: %q %v", got, err)
					}
					want = append(want, "Read")
				}
				if free && place == wire.Direct {
					want = nil
				} else if free {
					want = []string{"Leave"}
				}
				if got := s.tools(); !slices.Equal(got, want) {
					t.Errorf("it asked %q, not %q", got, want)
				}
				if got := s.a.works.get("s").Out; !free && got != before {
					t.Errorf("a yes for one step counts for more: %q", got)
				}
			})
		}
	}
}

// What is refused or closed stays so, whatever is switched on, and nobody is
// asked about it.
func TestLeavingTheSandboxOpensNothingElse(t *testing.T) {
	for _, place := range []string{wire.Direct, wire.Sandbox} {
		s, dir := leaver(t, place)
		home := filepath.Dir(dir)
		key := filepath.Join(folder(t, home, ".ssh"), "id")
		os.WriteFile(key, []byte("KEY"), 0o600)
		shut := folder(t, home, "shut")
		s.a.LinkFolder(shut)
		let(t, s.a, wire.Change{Folder: shut, Account: "o", What: wire.Who, To: wire.No})
		s.a.works.change("s", func(w *work) { w.Out = "o m-1" })
		for _, do := range []string{wire.FarLook, wire.FarGet} {
			if text, err := s.step(t, do, key, "", true); err == nil || !strings.Contains(err.Error(), "stays closed") {
				t.Errorf("%s of a sign-in: %q %v", do, text, err)
			}
		}
		for _, do := range []string{wire.FarLook, wire.FarGet, wire.FarRun, wire.FarStart} {
			if text, err := s.step(t, do, shut, "echo hi", true); err != errFarNever {
				t.Errorf("%s where the model may never work: %q %v", do, text, err)
			}
		}
		if len(s.asked) > 0 {
			t.Errorf("it asked %+v", s.asked)
		}
		// A command goes on also in a place with sign-ins, as directly on the
		// computer: the switch means all.
		s.yes = false
		if _, err := s.step(t, wire.FarRun, filepath.Dir(key), "echo hi", true); err != nil || len(s.asked) > 0 {
			t.Errorf("%v %q", err, s.tools())
		}
		if err := s.a.SetFar(false); err != nil {
			t.Fatal(err)
		}
		if _, err := s.step(t, wire.FarRun, dir, "echo hi", true); err != errFarOff {
			t.Errorf("switched off: %v", err)
		}
	}
}

func TestLeavingTheSandboxIsAskedOnce(t *testing.T) {
	s, dir := leaver(t, wire.Sandbox)
	run := func() error { _, err := s.step(t, wire.FarRun, dir, "echo hi", true); return err }
	questions := func(what string, want ...string) {
		t.Helper()
		if got := s.tools(); !slices.Equal(got, want) {
			t.Errorf("%s: it asked %q, not %q", what, got, want)
		}
		s.asked = nil
	}

	// A no counts for all that comes after it.
	s.yes = false
	for range 2 {
		if err := run(); err != errStays {
			t.Error(err)
		}
	}
	if _, err := s.step(t, wire.FarLook, dir, "", true); err != errStays {
		t.Error(err)
	}
	if q := s.asked[0].Detail; !strings.Contains(q, "whole session") || !strings.HasPrefix(q, "on: pc\nThere is no wall on this computer") || !strings.Contains(q, "echo hi") {
		t.Errorf("the question does not say it all: %q", q)
	}
	questions("a no", "Leave")

	// Switching the use of this computer off and on takes it back.
	s.a.SetFar(false)
	s.a.SetFar(true)
	s.yes = true
	for range 2 {
		if err := run(); err != nil {
			t.Error(err)
		}
	}
	questions("a yes", "Leave")

	// It lives through a restart.
	var again works
	if err := again.open(s.a.works.path); err != nil || again.get("s").Out != "o m-1" {
		t.Errorf("after a restart: %+v %v", again.get("s"), err)
	}

	// The rights are read again for each step.
	let(t, s.a, always(dir, kinds.Any, wire.No))
	run()
	run()
	questions("without the switch", "Run", "Run")
	let(t, s.a, always(dir, kinds.Any, wire.Yes))
	run()
	questions("with it again")

	// Another model or account is asked about anew.
	s.a.works.change("s", func(w *work) { w.Real = "m-2" })
	run()
	run()
	questions("another model", "Leave")

	// A right that is taken back while the question is open counts.
	s.a.works.change("s", func(w *work) { w.Out = "" })
	s.meanwhile = func() { let(t, s.a, always(dir, kinds.Any, wire.No)) }
	if err := run(); err != errOther {
		t.Errorf("taken back in between: %v", err)
	}
	questions("taken back in between", "Leave")
}
