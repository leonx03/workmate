package app

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// newOne is an arrival of a new repository, me/new: on the phone in the work folder, or
// with the yes of the window in the unlinked one.
func (x *comer) newOne(parent string) wire.Arriving {
	x.t.Helper()
	q := x.wants(parent, "new")
	q.Get = wire.Get{Repo: "me/new", New: true}
	if parent == x.shut {
		q.Phone = false
		x.says(q)
	}
	return q
}

func (x *comer) says(q wire.Arriving) {
	x.t.Helper()
	if code, why := x.yes(q, nil); code != 204 {
		x.t.Fatal(code, why)
	}
}

func (x *comer) bare(repo string) string {
	return filepath.Join(x.m.web, filepath.FromSlash(repo)+".git")
}

// isNew checks that all of a new one is there, once: a folder with one empty commit, and a
// repository that holds the same.
func (x *comer) isNew(what string, q wire.Arriving, got arrival) {
	x.t.Helper()
	x.isOpen(what, q, got)
	commit := gitIn(x.t, q.Folder, "rev-parse", "HEAD")
	if !got.Made.Repo || !got.Made.Sent || got.Asks || gitIn(x.t, q.Folder, "rev-list", "--count", "HEAD") != "1" || gitIn(x.t, q.Folder, "ls-tree", "HEAD") != "" {
		x.t.Errorf("%s: %+v", what, got)
	}
	branch := gitIn(x.t, q.Folder, "branch", "--show-current")
	if held := x.m.holds(q.Get.Repo); held != "refs/heads/"+branch+" "+commit || x.m.public[q.Get.Repo] != q.Get.Public || len(x.m.made) > 1 {
		x.t.Errorf("%s: GitHub has %q, public: %v, and made %v", what, held, x.m.public, x.m.made)
	}
	if main := gitIn(x.t, q.Folder, "rev-parse", "--abbrev-ref", "origin/HEAD"); main != "origin/"+branch {
		x.t.Errorf("%s: its main branch is %q", what, main)
	}
}

// isShut checks that the folder that was made cannot push, and that nothing else changed.
func (x *comer) isShut(what string, q wire.Arriving, got arrival) {
	x.t.Helper()
	x.folders(what, q.Folder)
	if !shutFor(x.a, q.Folder, filepath.Join(q.Folder, "in")) {
		x.t.Errorf("%s: it can push", what)
	}
	if !got.Made.Folder || got.Made.Linked || asText(x.a.Config().Folders, q.Folder) != x.was || len(x.aside()) > 0 {
		x.t.Errorf("%s: %+v, and beside it %v", what, got, x.aside())
	}
}

func TestANewRepositoryComes(t *testing.T) {
	x := newComer(t)
	q := x.newOne(x.root)
	steps := []string{}
	x.a.comes.at = func(_, what string) {
		if slices.Contains([]string{wire.StepFolder, wire.StepCreate, wire.StepSend, wire.StepLink}, what) {
			steps = append(steps, what)
		}
	}
	x.isNew("a phone, in a linked folder", q, x.does(q))
	if want := []string{wire.StepFolder, wire.StepCreate, wire.StepSend, wire.StepLink}; !slices.Equal(steps, want) {
		t.Errorf("the steps are %v", steps)
	}
	if got := x.does(q); !got.There || len(x.m.made) != 1 {
		t.Errorf("the same command again: %+v %v", got, x.m.made)
	}

	x = newComer(t)
	q = x.newOne(x.shut)
	x.isNew("the window, in an unlinked folder", q, x.does(q))

	for _, in := range []string{"linked", "unlinked"} {
		x = newComer(t)
		q = x.wants(map[string]string{"linked": x.root, "unlinked": x.shut}[in], "new")
		q.Phone, q.Get = false, wire.Get{Repo: "studio/new", New: true, Public: true}
		x.says(q)
		x.isNew("the window, one that everybody sees, "+in, q, x.does(q))
	}

	x = newComer(t)
	gitIn(t, folder(t, x.bare("me/new")), "init", "-q", "--bare", "-b", "main")
	q = x.newOne(x.root)
	x.isNew("it is there, private and empty", q, x.does(q))
	if len(x.m.made) > 0 {
		t.Errorf("it made %v", x.m.made)
	}

	x = newComer(t)
	gitIn(t, folder(t, x.bare("me/new")), "init", "-q", "--bare", "-b", "main")
	x.m.public["me/new"] = true
	q = x.wants(x.root, "new")
	q.Phone, q.Get = false, wire.Get{Repo: "me/new", New: true, Public: true}
	x.says(q)
	x.isNew("it is there, public and empty, as asked", q, x.does(q))

	x = newComer(t)
	gitIn(t, folder(t, x.bare("me/new")), "init", "-q", "--bare", "-b", "main")
	q = x.wants(x.root, "new")
	q.Phone, q.Get = false, wire.Get{Repo: "me/new", New: true, Public: true}
	x.says(q)
	x.fails("it is there and private, and public was asked", x.does(q), wire.TroubleExists)
	if held := x.m.holds("me/new"); held != "" {
		t.Errorf("GitHub has %q", held)
	}
}

// newFails is one row of what fails with a new repository.
type newFails struct {
	breaks func(x *comer) (mend func(q wire.Arriving))
	kind   string
	folder bool // is it there then
	repo   bool // may there be one on GitHub
}

var failings = map[string]newFails{
	"there is work in it": {func(x *comer) func(wire.Arriving) {
		gitIn(x.t, x.m.web, "clone", "-q", "--bare", x.bare("me/shop"), x.bare("me/new"))
		return func(wire.Arriving) { os.RemoveAll(x.bare("me/new")) }
	}, wire.TroubleExists, true, false},
	"it is there, and everybody sees it": {func(x *comer) func(wire.Arriving) {
		gitIn(x.t, folder(x.t, x.bare("me/new")), "init", "-q", "--bare", "-b", "main")
		x.m.public["me/new"] = true
		return func(wire.Arriving) { x.m.public["me/new"] = false }
	}, wire.TroubleExists, true, false},
	"it is there, and this sign-in does not see it": {func(x *comer) func(wire.Arriving) {
		gitIn(x.t, folder(x.t, x.bare("me/new")), "init", "-q", "--bare", "-b", "main")
		x.m.says = func(r *http.Request) (int, http.Header) {
			if r.URL.Path == "/repos/me/new" {
				return 404, http.Header{}
			}
			return 0, nil
		}
		return func(wire.Arriving) { x.m.says = nil; os.RemoveAll(x.bare("me/new")) }
	}, wire.TroubleExists, true, false},
	"the owner does not allow it": {func(x *comer) func(wire.Arriving) {
		x.m.refuse = 403
		return func(wire.Arriving) { x.m.refuse = 0 }
	}, wire.TroubleRefused, true, false},
	"GitHub asks to wait": {func(x *comer) func(wire.Arriving) {
		x.m.says = func(r *http.Request) (int, http.Header) {
			if r.Method == http.MethodPost {
				return 403, http.Header{"Retry-After": {"60"}}
			}
			return 0, nil
		}
		return func(wire.Arriving) { x.m.says = nil }
	}, wire.TroubleLimit, true, false},
	"no connection": {func(x *comer) func(wire.Arriving) {
		x.m.off = true
		return func(wire.Arriving) { x.m.off = false }
	}, wire.TroubleOffline, true, false},
	"the connection goes away while it is made": {func(x *comer) func(wire.Arriving) {
		x.at(wire.StepCreate, func() { x.m.off = true })
		return func(wire.Arriving) { x.m.off = false }
	}, wire.TroubleOffline, true, true},
	"sending breaks off": {func(x *comer) func(wire.Arriving) {
		hook := filepath.Join(x.bare("me/new"), "hooks", "pre-receive")
		x.at(wire.StepSend, func() {
			folder(x.t, filepath.Dir(hook))
			if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
				x.t.Error(err)
			}
		})
		return func(wire.Arriving) { os.Remove(hook) }
	}, wire.TroubleSend, true, true},
	"something is at the place": {func(x *comer) func(wire.Arriving) {
		return func(q wire.Arriving) { os.Remove(q.Folder) }
	}, wire.TroubleTaken, false, false},
	"a folder comes at the place meanwhile": {func(x *comer) func(wire.Arriving) {
		return func(q wire.Arriving) { os.Remove(q.Folder) }
	}, wire.TroubleTaken, false, false},
	"it is in Workmate already": {func(x *comer) func(wire.Arriving) {
		at := folder(x.t, x.root, "elsewhere")
		gitIn(x.t, at, "init", "-q")
		gitIn(x.t, at, "remote", "add", "origin", "https://github.com/Me/New.git")
		return func(wire.Arriving) { os.RemoveAll(at) }
	}, wire.TroubleHere, false, false},
}

// Each row of what fails, for a new one: what is there cannot push, and once it is mended
// a press makes one folder and one repository.
func TestWhatFailsWithANewRepository(t *testing.T) {
	for what, c := range failings {
		for _, in := range []string{"linked", "unlinked"} {
			if in == "unlinked" && c.folder && !c.repo {
				continue // as the ones on which it asks, and the breaks
			}
			t.Run(what+", "+in, func(t *testing.T) {
				x := newComer(t)
				q := x.newOne(map[string]string{"linked": x.root, "unlinked": x.shut}[in])
				mend := c.breaks(x)
				switch what {
				case "something is at the place":
					write(t, "mine", q.Folder)
				case "a folder comes at the place meanwhile":
					x.at("before the place", func() { folder(t, q.Folder) })
				}
				got := x.does(q)
				x.fails(what, got, c.kind)
				if c.folder {
					x.isShut(what, q, got)
				} else if got.Made.Folder || asText(x.a.Config().Folders, "") != x.was || len(x.aside()) > 0 {
					t.Errorf("something is left: %+v, %v", got, x.aside())
				}
				if !c.repo && (len(x.m.made) > 0 || got.Made.Repo || got.Asks) || got.Made.Sent {
					t.Errorf("GitHub made %v, and it says %+v", x.m.made, got)
				}
				if got = x.does(q); got.Problem == nil {
					t.Error("it goes on by itself")
				}
				if q.Phone == false {
					next := q
					next.N++
					x.fails("again without the window", x.does(next), wire.TroubleWindow)
					q = next
				}
				mend(q)
				q = x.again(q)
				x.isNew("after it is mended", q, x.does(q))
			})
		}
	}
}

// The folder around it is unlinked while the new one is made. It stays closed, and the
// next press on a phone does not get around that.
func TestUnlinkedWhileItIsMade(t *testing.T) {
	for _, where := range []string{"ready", wire.StepCreate, wire.StepSend, wire.StepLink} {
		t.Run(where, func(t *testing.T) {
			x := newComer(t)
			q := x.newOne(x.root)
			x.at(where, func() { let(t, x.a, wire.Change{Folder: x.root, What: wire.Local, To: wire.Yes}) })
			x.fails("unlinked", x.does(q), wire.TroubleShut)
			if pushes(x.a, q.Folder) != wire.No {
				t.Error("it can push")
			}
			if made := len(x.m.made) > 0; made != (where != "ready") || there(q.Folder) != made {
				t.Errorf("GitHub made %v, and the folder is there: %v", x.m.made, there(q.Folder))
			}
			q = x.again(q)
			x.fails("again", x.does(q), wire.TroubleShut)
			let(t, x.a, wire.Change{Folder: x.root, What: wire.Local, To: wire.No})
			q = x.again(q)
			if got := x.does(q); !got.There || len(x.m.made) != 1 || pushes(x.a, q.Folder) != wire.Yes {
				t.Errorf("linked again: %+v %+v %v", got, got.Problem, x.m.made)
			}
			x.folders("linked again", q.Folder)
		})
	}
}

// The app stops at each step, also as a computer that lost its power, and the same command
// comes again. There is one folder and one repository, and until the end it cannot push.
func TestABreakWhileItIsMade(t *testing.T) {
	for _, where := range []string{wire.StepFolder, "ready", "before the place", "at the place", "before create", wire.StepCreate, "before created", "before send", wire.StepSend, "before sent", wire.StepLink, "opened"} {
		for _, in := range []string{"linked", "unlinked"} {
			t.Run(where+", "+in, func(t *testing.T) {
				x := newComer(t)
				q := x.newOne(map[string]string{"linked": x.root, "unlinked": x.shut}[in])
				x.breaksAt(where)
				got := x.does(q)
				if got.There || got.Problem != nil || got.Made.Linked {
					t.Fatalf("the test proves nothing: %+v %+v", got, got.Problem)
				}
				closed := func(when string) {
					t.Helper()
					if where != "opened" && there(q.Folder) && !shutFor(x.a, q.Folder) {
						t.Errorf("%s it is open", when)
					}
				}
				closed("at the break")
				for _, left := range []string{"new-", "begin-"} {
					write(t, "half", folder(t, filepath.Dir(q.Folder), git.Dir, left+q.ID), "half.txt")
				}
				x.restart()
				closed("after the start")
				x.at(wire.StepFolder, func() { closed("when it goes on") })
				got = x.does(q)
				over := q
				over.Do = wire.ArriveOver
				x.does(over)
				x.isNew("after the break", q, got)
			})
		}
	}
}

// loses is a GitHub of which the answer to one question does not arrive.
type loses struct {
	*madeUpGitHub
	method string
}

func (l *loses) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := l.madeUpGitHub.RoundTrip(r)
	if err == nil && r.Method == l.method {
		l.method = ""
		resp.Body.Close()
		return nil, errors.New("the connection was reset")
	}
	return resp, err
}

func (x *comer) losesAnswer() {
	http.DefaultClient.Transport = &loses{x.m, http.MethodPost} // withMadeUp puts the old one back
}

// GitHub made it, and the app never heard so.
func TestTheAnswerOfGitHubIsLost(t *testing.T) {
	x := newComer(t)
	x.losesAnswer()
	q := x.newOne(x.root)
	got := x.does(q)
	x.fails("lost", got, wire.TroubleOffline)
	if x.isShut("lost", q, got); !got.Asks || len(x.m.made) != 1 {
		t.Errorf("%+v %v", got, x.m.made)
	}
	x.m.refuse = 403 // it is not asked again
	q = x.again(q)
	x.isNew("again", q, x.does(q))

	// Without GitHub it stays closed, because nobody knows. Also when a later try hears no.
	for _, later := range []bool{false, true} {
		x = newComer(t)
		x.losesAnswer()
		q = x.newOne(x.root)
		x.does(q)
		if later {
			x.m.says = func(r *http.Request) (int, http.Header) {
				if r.Method == http.MethodGet && r.URL.Path == "/repos/me/new" {
					return 404, http.Header{}
				}
				return 0, nil
			}
			q = x.again(q)
			x.fails("a later try", x.does(q), wire.TroubleExists)
		}
		x.restart()
		q.N, q.Do = q.N+1, wire.ArriveBare
		if got = x.does(q); !got.There || got.Problem != nil {
			t.Errorf("%+v %+v", got, got.Problem)
		}
		x.isShut("without GitHub", q, got)
	}
}

// Start without GitHub, by a phone and without any yes. It never opens what was closed.
func TestWithoutGitHub(t *testing.T) {
	for _, what := range []string{"the owner does not allow it", "sending breaks off", "it is there, and everybody sees it", "something is at the place"} {
		for _, in := range []string{"linked", "unlinked"} {
			t.Run(what+", "+in, func(t *testing.T) {
				x := newComer(t)
				q := x.newOne(map[string]string{"linked": x.root, "unlinked": x.shut}[in])
				mend := failings[what].breaks(x)
				if what == "something is at the place" {
					write(t, "mine", q.Folder)
				}
				x.does(q)
				q.N, q.Do, q.Phone = 2, wire.ArriveBare, true
				if what == "something is at the place" {
					x.fails("the place is taken", x.does(q), wire.TroubleTaken)
					mend(q)
					q.N++
				}
				x.m.before = func(what string) { t.Errorf("it asks GitHub: %s", what) }
				got := x.does(q)
				if !got.There || got.Problem != nil || !got.Made.Folder || got.Made.Linked || !isRepo(q.Folder) {
					t.Fatalf("%+v %+v", got, got.Problem)
				}
				x.folders("without GitHub", q.Folder)
				f, follows := rights.Find(x.a.Config().Folders, q.Folder), what != "sending breaks off"
				if follows != (f == nil) || asText(x.a.Config().Folders, q.Folder) != x.was || len(x.aside()) > 0 {
					t.Errorf("its rules are %+v, and beside it are %v", f, x.aside())
				}
				if open := follows && in == "linked"; open != (pushes(x.a, q.Folder) == wire.Yes) || !open && !shutFor(x.a, q.Folder) {
					t.Errorf("it may push: %s", pushes(x.a, q.Folder))
				}
				if got = x.does(q); !got.There {
					t.Errorf("the same command again: %+v", got)
				}
			})
		}
	}
	x := newComer(t)
	q := x.wants(x.root, "shop")
	q.Do = wire.ArriveBare
	x.fails("one that is there", x.does(q), wire.TroubleOther)
	q = x.newOne(x.root)
	q.Do, q.Folder = wire.ArriveBare, filepath.Join(x.home, "new")
	x.fails("outside the folders", x.does(q), wire.TroublePlace)
	x.folders("neither")
}

// A person changed a rule of the closed folder. That one stays when it goes on without
// GitHub.
func TestWithoutGitHubKeepsWhatAPersonSet(t *testing.T) {
	x := newComer(t)
	x.m.refuse = 403
	q := x.newOne(x.root)
	x.does(q)
	let(t, x.a, wire.Change{Folder: q.Folder, Account: "o", What: wire.Run, To: wire.Asks})
	q.N, q.Do = 2, wire.ArriveBare
	if got := x.does(q); !got.There {
		t.Fatalf("%+v %+v", got, got.Problem)
	}
	if f := rights.Find(x.a.Config().Folders, q.Folder); f == nil || f.Local || rights.Of(f, "o").Run != wire.Asks {
		t.Errorf("%+v", f)
	}
}

// Another choice first leaves the old one: its folder goes if nobody used it, and else it
// stays and cannot push. The yes for the first is no yes for the second.
func TestAnotherChoice(t *testing.T) {
	for _, in := range []string{"linked", "unlinked"} {
		for _, used := range []bool{false, true} {
			t.Run(in, func(t *testing.T) {
				x := newComer(t)
				x.m.refuse = 403
				old := x.newOne(map[string]string{"linked": x.root, "unlinked": x.shut}[in])
				x.does(old)
				if used {
					write(t, "mine", old.Folder, "is.txt")
				}
				x.m.refuse = 0
				q := old
				q.N, q.Folder, q.Get.Repo = 2, filepath.Join(filepath.Dir(old.Folder), "better"), "studio/better"
				if !q.Phone {
					x.fails("without a yes", x.does(q), wire.TroubleWindow)
					q = x.again(q)
				}
				got := x.does(q)
				if !used {
					x.isNew("another one", q, got)
					return
				}
				x.folders("another one", old.Folder, q.Folder)
				if !got.There || !shutFor(x.a, old.Folder) || pushes(x.a, q.Folder) != wire.Yes || !there(filepath.Join(old.Folder, "is.txt")) {
					t.Errorf("%+v, the old one may push: %s", got, pushes(x.a, old.Folder))
				}
			})
		}
	}
	// The same place, for another name.
	x := newComer(t)
	x.m.refuse = 403
	q := x.newOne(x.root)
	x.does(q)
	x.m.refuse = 0
	q.N, q.Get.Repo = 2, "me/better"
	x.isNew("the same place", q, x.does(q))
}

// Throw away takes the folder only if nobody did anything in it, and never what is on
// GitHub. What stays keeps its rules, so it cannot push.
func TestThrowAwayANewOne(t *testing.T) {
	for what, c := range map[string]struct {
		does  func(x *comer, dir string)
		stays bool
	}{
		"nothing": {func(*comer, string) {}, false},
		"a file":  {func(x *comer, dir string) { write(x.t, "mine", dir, "is.txt") }, true},
		"another commit": {func(x *comer, dir string) {
			gitIn(x.t, dir, "commit", "-q", "--allow-empty", "-m", "x")
		}, true},
		"an address": {func(x *comer, dir string) {
			gitIn(x.t, dir, "remote", "add", "origin", "https://github.com/me/else.git")
		}, true},
		"a look":    {func(x *comer, dir string) { gitIn(x.t, dir, "status") }, false},
		"a hook":    {func(x *comer, dir string) { write(x.t, "mine", dir, ".git", "hooks", "pre-commit") }, true},
		"a setting": {func(x *comer, dir string) { gitIn(x.t, dir, "config", "user.name", "x") }, true},
		"a hook while it looks": {func(x *comer, dir string) {
			x.at("aside", func() {
				list, _ := filepath.Glob(filepath.Join(filepath.Dir(dir), git.Dir, "gone-*"))
				write(x.t, "mine", list[0], ".git", "hooks", "pre-commit")
			})
		}, true},
		"a session": {func(x *comer, dir string) {
			x.a.works.change("s", func(w *work) { w.Folder, w.Place = dir, wire.Direct })
		}, true},
		"a file while it looks": {func(x *comer, dir string) {
			x.at("aside", func() {
				list, _ := filepath.Glob(filepath.Join(filepath.Dir(dir), git.Dir, "gone-*"))
				write(x.t, "mine", list[0], "is.txt")
			})
		}, true},
		"it is gone already":      {func(x *comer, dir string) { os.RemoveAll(dir) }, false},
		"something else is there": {func(x *comer, dir string) { os.RemoveAll(dir); folder(x.t, dir) }, true},
	} {
		for _, in := range []string{"linked", "unlinked"} {
			if in == "unlinked" && what != "nothing" && what != "a file" {
				continue
			}
			t.Run(what+", "+in, func(t *testing.T) {
				x := newComer(t)
				x.m.refuse = 403
				q := x.newOne(map[string]string{"linked": x.root, "unlinked": x.shut}[in])
				got := x.does(q)
				x.fails("first", got, wire.TroubleRefused)
				if c.stays { // then it is not moved away for a moment either
					x.at("aside", func() { t.Error("it takes it aside") })
				}
				c.does(x, q.Folder)
				q.N, q.Do = 2, wire.ArriveLeave
				if left := x.does(q); left.ID != "" {
					t.Errorf("it is kept: %+v", left)
				}
				if last := x.a.History(1); (len(last) == 1 && slices.Equal(last[0].Text, []string{q.Folder + staysHere})) != c.stays {
					t.Errorf("the history says %+v", last)
				}
				if c.stays {
					x.isShut("what stays", q, got)
					return
				}
				x.folders("thrown away")
				if now := asText(x.a.Config().Folders, ""); now != x.was || len(x.aside()) > 0 {
					t.Errorf("there is left %v, with rules:\n%s", x.aside(), now)
				}
			})
		}
	}

	x := newComer(t)
	x.m.refuse = 403
	q := x.newOne(x.root)
	x.does(q)
	q.N = 2
	x.fails("a second press", x.does(q), wire.TroubleRefused)
	q.N, q.Do = 3, wire.ArriveLeave
	x.does(q)
	x.folders("thrown away after a second press")

	x = newComer(t)
	failings["sending breaks off"].breaks(x)
	q = x.newOne(x.root)
	got := x.does(q)
	q.N, q.Do = 2, wire.ArriveLeave
	x.does(q)
	if x.isShut("it is on GitHub", q, got); !got.Made.Repo || x.m.holds("me/new") == "no repository" {
		t.Errorf("%+v", got)
	}

	x = newComer(t)
	q = x.newOne(x.shut)
	got = x.does(q)
	q.N, q.Do = 2, wire.ArriveLeave
	x.does(q)
	x.isNew("it was done", q, got)
}

// The app stops while it takes the folder away.
func TestABreakWhileItIsThrownAway(t *testing.T) {
	for _, what := range []string{"", "a file came", "half is gone", "the place is taken"} {
		t.Run(what, func(t *testing.T) {
			x := newComer(t)
			x.m.refuse = 403
			q := x.newOne(x.root)
			got := x.does(q)
			x.breaksAt("aside")
			q.N, q.Do = 2, wire.ArriveLeave
			x.does(q)
			gone := filepath.Join(x.root, git.Dir, "gone-"+q.ID)
			if !there(gone) || there(q.Folder) {
				t.Fatal("the test proves nothing")
			}
			switch what {
			case "a file came":
				write(t, "mine", gone, "is.txt")
			case "half is gone":
				os.Remove(filepath.Join(gone, ".git", "HEAD"))
				x.a.comes.change(q.ID, func(x *arrival) { x.Makes = makesGone })
			case "the place is taken":
				folder(t, q.Folder)
			}
			x.restart()
			if left := x.does(q); left.ID != "" {
				t.Errorf("it is kept: %+v", left)
			}
			switch what {
			case "a file came", "the place is taken":
				x.isShut(what, q, got)
			default:
				if x.folders(what); asText(x.a.Config().Folders, "") != x.was || len(x.aside()) > 0 {
					t.Errorf("there is left %v", x.aside())
				}
			}
		})
	}
}

// It is stopped at each step. What was made cannot push, and a press goes on from there.
func TestStoppedWhileItIsMade(t *testing.T) {
	for _, where := range []string{wire.StepFolder, wire.StepCreate, wire.StepSend, wire.StepLink} {
		t.Run(where, func(t *testing.T) {
			x := newComer(t)
			q := x.newOne(x.shut)
			stop := q
			stop.N, stop.Do = 2, wire.ArriveStop
			x.at(where, func() { x.a.arrive(stop) })
			x.does(q)
			got := x.waits(q.ID)
			x.fails("stopped", got, wire.TroubleStopped)
			if !shutFor(x.a, q.Folder) {
				t.Error("it can push")
			}
			q.N = 2
			q = x.again(q)
			x.isNew("again", q, x.does(q))
		})
	}
	// And one that is there already, just before it opens.
	x := newComer(t)
	q := x.byWindow(x.shut, "shop")
	stop := q
	stop.N, stop.Do = 2, wire.ArriveStop
	x.at(wire.StepLink, func() { x.a.arrive(stop) })
	x.does(q)
	if x.fails("stopped", x.waits(q.ID), wire.TroubleStopped); !shutFor(x.a, q.Folder) {
		t.Error("it can push")
	}
}

// The app stopped when the rules were there and the folder not yet, and then something else
// came at the place. That one has nothing to do with it, so it gets no rules by it.
func TestAPlaceThatWasTakenAfterABreak(t *testing.T) {
	x := newComer(t)
	q := x.newOne(x.root)
	x.breaksAt("before the place")
	if x.does(q); rights.Find(x.a.Config().Folders, q.Folder) == nil {
		t.Fatal("the test proves nothing")
	}
	folder(t, q.Folder)
	x.restart()
	x.fails("taken", x.does(q), wire.TroubleTaken)
	if now := asText(x.a.Config().Folders, ""); now != x.was {
		t.Errorf("it has rules:\n%s", now)
	}

	// Another repository is not taken for the one that was made, and nothing goes there.
	x = newComer(t)
	q = x.newOne(x.root)
	x.breaksAt("before the place")
	x.does(q)
	gitIn(t, folder(t, q.Folder), "init", "-q")
	gitIn(t, q.Folder, "commit", "-q", "--allow-empty", "-m", "mine")
	x.restart()
	x.fails("another repository", x.does(q), wire.TroubleTaken)
	if len(x.m.made) > 0 || gitIn(t, q.Folder, "log", "--format=%s") != "mine" {
		t.Errorf("GitHub made %v", x.m.made)
	}
}

// A repository that git cannot read now can be the one that was made, with work in it. So
// it stays closed.
func TestGitCannotSayWhoseFolderItIs(t *testing.T) {
	x := newComer(t)
	q := x.newOne(x.root)
	x.breaksAt("at the place")
	x.does(q)
	x.restart()
	if err := os.Rename(filepath.Join(q.Folder, ".git", "HEAD"), filepath.Join(q.Folder, ".git", "HEAD.away")); err != nil {
		t.Fatal(err)
	}
	x.fails("not readable", x.does(q), wire.TroubleTaken)
	if !shutFor(x.a, q.Folder) {
		t.Error("it can push")
	}
	os.Rename(filepath.Join(q.Folder, ".git", "HEAD.away"), filepath.Join(q.Folder, ".git", "HEAD"))
	q = x.again(q)
	x.isNew("again", q, x.does(q))
}

// Rules that a folder left behind are not for the one that comes, whatever the capitals: on
// Windows they would count for it, and it could push without a word of anybody.
func TestRulesOfAFolderThatIsGone(t *testing.T) {
	x := newComer(t)
	leaves := func(path string, local bool) {
		x.t.Helper()
		x.a.keep(func(c *Config) {
			f := rights.Clone(c.Folders)[1] // that of the unlinked folder
			f.Path, f.Local = path, local
			c.Folders = append(rights.Clone(c.Folders)[:2], f)
		})
		x.was = asText(x.a.Config().Folders, "")
	}
	x.m.before = func(what string) { t.Errorf("it asks GitHub: %s", what) }
	for _, dir := range []string{x.shut, x.root} {
		for _, old := range []string{"SHOP", "shop"} {
			for _, local := range []bool{false, true} {
				leaves(filepath.Join(dir, old), local)
				for _, phone := range []bool{true, false} {
					for what, change := range map[string]func(q *wire.Arriving){
						"one that is there": func(*wire.Arriving) {},
						"a new one":         func(q *wire.Arriving) { q.Get.New = true },
						"without GitHub":    func(q *wire.Arriving) { q.Get.New, q.Do = true, wire.ArriveBare },
					} {
						q := x.wants(dir, "shop")
						q.Phone = phone
						change(&q)
						if code, why := x.yes(q, nil); old != "shop" && (code != 400 || !strings.Contains(why, "There are rules for ")) {
							t.Errorf("%s: the window asks for a yes: %d %s", what, code, why)
						}
						x.fails(what+", "+old, x.does(q), wire.TroublePlace)
						if x.folders(what); asText(x.a.Config().Folders, "") != x.was || len(x.aside()) > 0 {
							t.Errorf("%s: something was made", what)
						}
					}
				}
			}
		}
	}

	// They come at the last moment. Then the folder that was got does not open.
	x = newComer(t)
	q := x.byWindow(x.shut, "shop")
	x.at(wire.StepLink, func() { leaves(filepath.Join(x.shut, "SHOP"), false) })
	x.fails("at the last moment", x.does(q), wire.TroubleShut)
	if rights.Find(x.a.Config().Folders, q.Folder) != nil {
		t.Error("it opened")
	}
	x = newComer(t)
	q = x.newOne(x.shut)
	x.at(wire.StepLink, func() {
		x.a.keep(func(c *Config) {
			f := rights.Clone(c.Folders)[1]
			f.Path, f.Local = filepath.Join(x.shut, "NEW"), false
			c.Folders = append(rights.Clone(c.Folders), f)
		})
	})
	x.fails("a new one, at the last moment", x.does(q), wire.TroublePlace)
	if f := rights.Find(x.a.Config().Folders, q.Folder); f == nil || !f.Local {
		t.Errorf("it opened: %+v", f)
	}

	// They come after it opened: then nobody can say that it is as it was made.
	x = newComer(t)
	q = x.wants(x.root, "shop")
	x.isOpen("first", q, x.does(q))
	q.N, q.Do = 2, wire.ArriveStop
	x.does(q)
	leaves(filepath.Join(x.root, "SHOP"), false)
	q.N, q.Do = 3, wire.ArriveGet
	x.fails("after it opened", x.does(q), wire.TroublePlace)
}

// A name that GitHub would change, or that no folder can have, is not asked.
func TestNamesForANewRepository(t *testing.T) {
	x := newComer(t)
	x.m.before = func(what string) { t.Errorf("it asks GitHub: %s", what) }
	for _, repo := range []string{"me/new.git", "me/a b", "me/..", "me/" + strings.Repeat("a", 101), "me", "a/b/c"} {
		q := x.newOne(x.root)
		q.Get.Repo = repo
		x.fails(repo, x.does(q), wire.TroublePlace)
	}
	x.folders("none")
}
