package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
	"github.com/leonx03/workmate/internal/wordtest"
)

// toMove is an app with a work folder that holds a linked folder, a file in that, and no
// server. What the server says is another test.
type toMove struct {
	t                *testing.T
	a                *App
	home, root, shop string
	path, in, name   string // what is asked
	keep             bool
}

func newToMove(t *testing.T) *toMove {
	t.Helper()
	a, home := newApp(t)
	a.opt.Client = &http.Client{Transport: trips(func(r *http.Request) (*http.Response, error) { return refuses(r, errors.New("no network")) })}
	x := &toMove{t: t, a: a, home: home, root: folder(t, home, "work")}
	ok(t, a.SetRoot(x.root))
	x.shop = folder(t, x.root, "shop")
	ok(t, a.LinkFolder(x.shop))
	a.repos.pending.Wait()
	write(t, "x", x.shop, "a.txt")
	x.path, x.name = x.shop, "store"
	return x
}

func (x *toMove) look() ToMove { return x.a.LookAtMove(x.t.Context(), x.path, x.in, x.name, x.keep) }

// links adds a linked folder without the checks of linking.
func (x *toMove) links(path string, more ...string) string {
	x.t.Helper()
	ok(x.t, x.a.keep(func(c *Config) { c.Folders = append(slices.Clone(c.Folders), wire.Folder{Path: path, Repos: more}) }))
	return path
}

func (x *toMove) works(id, folder, place string) {
	x.a.works.change(id, func(w *work) { w.Folder, w.Account, w.Place = folder, "c", place })
}

// turns has a session at work, as one whose message is on its way to the agent.
func (x *toMove) turns(id string) {
	x.a.works.mu.Lock()
	defer x.a.works.mu.Unlock()
	if x.a.works.last == nil {
		x.a.works.last = map[string]chan struct{}{}
	}
	x.a.works.last[id] = make(chan struct{})
	x.t.Cleanup(func() {
		x.a.works.mu.Lock()
		defer x.a.works.mu.Unlock()
		delete(x.a.works.last, id)
	})
}

// link makes a link to a folder as each user can make one: on Windows that is a junction. For
// that the name of a test can have no comma, because mklink takes it as the end of a path.
func (x *toMove) link(to string, at ...string) string {
	x.t.Helper()
	path := filepath.Join(at...)
	kind := "symbolic link"
	if runtime.GOOS == "windows" {
		kind = "junction"
	}
	links()[kind](x.t, to, path)
	return path
}

// symlink makes a symbolic link with exactly this text.
func (x *toMove) symlink(says string, at ...string) string {
	x.t.Helper()
	path := filepath.Join(at...)
	if err := os.Symlink(says, path); err != nil && runtime.GOOS == "windows" {
		x.t.Skip("this user makes no symbolic links here")
	} else {
		ok(x.t, err)
	}
	return path
}

// shows has the system say that a disk or another folder has its place at these paths.
func (x *toMove) shows(places ...string) {
	was := mounts
	x.t.Cleanup(func() { mounts = was })
	mounts = func() ([]string, error) {
		return append([]string{filepath.VolumeName(x.home) + string(filepath.Separator)}, places...), nil
	}
}

// rows writes what is in the way: what it is, and the session or place that it names.
func rows(x ToMove) (out []string) {
	for _, h := range x.InWay {
		out = append(out, strings.TrimSpace(h.What+" "+h.ID+h.Path+h.Name))
		if h.Text == "" {
			out = append(out, "without a text: "+h.What)
		}
	}
	return out
}

func TestEachRowInTheWayOfAMove(t *testing.T) {
	offer := func(x *toMove, o ready.Offer) {
		x.t.Helper()
		o.ID, o.App.Path, o.New, o.Program = "o", "app", ready.File{Path: "new", Sum: "1"}, ready.File{Path: "program", Sum: "2"}
		ok(x.t, o.Write(x.a.opt.Dir))
	}
	for _, c := range []struct {
		name string
		do   func(x *toMove) []string // gives what has to be in the way, besides the server
		says string                   // in the text of the first one
	}{
		{"nothing", func(x *toMove) []string { return nil }, ""},

		// Which folder it is.
		{"the work folder", func(x *toMove) []string { x.path = x.root; return []string{"work " + x.root} }, "your work folder"},
		{"it holds the work folder", func(x *toMove) []string {
			outer := folder(x.t, x.home, "outer")
			ok(x.t, x.a.SetRoot(folder(x.t, outer, "in", "work")))
			x.path = x.links(outer)
			return []string{"work " + filepath.Join(outer, "in", "work")}
		}, "holds your work folder"},
		{"the settings of Workmate", func(x *toMove) []string {
			x.a.opt.Dir = folder(x.t, x.shop, "deep", "settings")
			return []string{"own " + x.a.opt.Dir}
		}, "settings of Workmate"},
		{"the program of Workmate", func(x *toMove) []string {
			self, err := os.Executable()
			ok(x.t, err)
			real, err := filepath.EvalSymlinks(filepath.Dir(self))
			ok(x.t, err)
			x.path = x.links(real)
			return []string{"own " + self}
		}, "program of Workmate"},
		{"the sign-in of an account", func(x *toMove) []string {
			seat := folder(x.t, x.shop, "seat")
			ok(x.t, x.a.keep(func(c *Config) { c.Accounts[0].Dir = seat }))
			return []string{"own " + seat}
		}, "sign-in of the account Claude"},
		{"the own server of an account", func(x *toMove) []string {
			start := write(x.t, "x", x.shop, "serve.sh")
			ok(x.t, x.a.keep(func(c *Config) { c.Accounts[1].Start = start }))
			return []string{"own " + start}
		}, "server of the account Home"},
		{"what an own server gets", func(x *toMove) []string {
			start := write(x.t, "x", x.home, "serve.sh")
			ok(x.t, x.a.keep(func(c *Config) {
				c.Accounts[1].Start, c.Accounts[1].Args = start, "--models "+filepath.Join(x.shop, "models")
			}))
			return []string{"own " + start}
		}, "server of the account Home"},
		{"a session without a linked folder", func(x *toMove) []string {
			x.a.works.change("apart-one1", func(w *work) { w.Folder, w.Apart = folder(x.t, x.shop, "apart"), true })
			return []string{"own"}
		}, "without a linked folder"},
		{"it holds sign-ins", func(x *toMove) []string {
			x.path = x.links(folder(x.t, x.home, ".config"))
			folder(x.t, x.path, "gh")
			return []string{"wide"}
		}, "holds sign-ins or more than work"},
		{"a home folder", func(x *toMove) []string {
			x.path = x.links(x.home)
			return []string{"work " + x.root, "own " + x.a.opt.Dir}
		}, "work folder"},
		{"closed to every agent", func(x *toMove) []string {
			x.path = x.links(folder(x.t, x.home, ".ssh"))
			return []string{"place"}
		}, "stays closed for agents"},
		{"not linked", func(x *toMove) []string { x.path = folder(x.t, x.home, "elsewhere"); return []string{"place"} }, "not in one that Workmate may work in"},
		{"not there", func(x *toMove) []string { x.path = filepath.Join(x.root, "gone"); return []string{"place"} }, "was not found"},
		{"of Workmate itself", func(x *toMove) []string { x.path = folder(x.t, x.shop, git.Dir, "one"); return []string{"place"} }, "belongs to git or to Workmate"},
		{"a link", func(x *toMove) []string {
			x.path = x.symlink(x.shop, x.root, "link")
			return []string{"place"}
		}, "is a link"},
		{"a link that each user can make", func(x *toMove) []string {
			x.path = x.link(x.shop, x.root, "link")
			if runtime.GOOS == "windows" {
				return []string{"link"}
			}
			return []string{"place"}
		}, "is a link"},
		{"a folder in a link", func(x *toMove) []string {
			folder(x.t, x.shop, "deep")
			x.path = filepath.Join(x.link(x.shop, x.root, "link"), "deep")
			return []string{"place"} // Windows says that it was not found
		}, ""},
		{"the place of another disk", func(x *toMove) []string { x.shows(x.shop); return []string{"link"} }, "Another disk"},
		{"another disk in it", func(x *toMove) []string {
			at := folder(x.t, x.shop, "disk")
			x.shows(at)
			return []string{"link " + at}
		}, "Another disk"},
		{"nobody can tell which disks there are", func(x *toMove) []string {
			was := mounts
			x.t.Cleanup(func() { mounts = was })
			mounts = func() ([]string, error) { return nil, errors.New("not allowed") }
			return []string{"link"}
		}, "cannot see"},
		{"a linked folder that leads to it", func(x *toMove) []string {
			at := x.link(x.shop, x.root, "link")
			ok(x.t, x.a.keep(func(c *Config) { // with the same rules, so that work can begin in both
				f := rights.Clone(c.Folders)[slices.IndexFunc(c.Folders, func(f wire.Folder) bool { return f.Path == x.shop })]
				f.Path = at
				c.Folders = append(slices.Clone(c.Folders), f)
			}))
			return []string{"link " + at}
		}, "Unlink it first"},
		{"the work folder by a link", func(x *toMove) []string {
			outer := x.links(folder(x.t, x.home, "outer"))
			folder(x.t, outer, "in")
			at := x.link(filepath.Join(outer, "in"), x.home, "link")
			ok(x.t, x.a.keep(func(c *Config) {
				for i := range c.Folders {
					c.Folders[i].Root = false
				}
				c.Folders = append(slices.Clone(c.Folders), wire.Folder{Path: at, Root: true})
			}))
			x.path = outer
			return []string{"work " + at}
		}, "holds your work folder"},
		{"the sign-in of an account by a link", func(x *toMove) []string {
			at := x.link(folder(x.t, x.shop, "seat"), x.home, "seat")
			ok(x.t, x.a.keep(func(c *Config) { c.Accounts[0].Dir = at }))
			return []string{"own " + at}
		}, "sign-in of the account Claude"},

		// Links in it.
		{"a link in it to elsewhere", func(x *toMove) []string { x.link(folder(x.t, x.home, "elsewhere"), x.shop, "out"); return nil }, ""},
		{"a link in it to itself with its whole path", func(x *toMove) []string {
			return []string{"link " + x.link(folder(x.t, x.shop, "deep"), x.shop, "in")}
		}, "leads to something else"},
		{"a link in it that comes back by another link", func(x *toMove) []string {
			back := x.link(folder(x.t, x.shop, "deep"), x.home, "back")
			return []string{"link " + x.link(back, x.shop, "in")}
		}, "leads to something else"},
		{"a link in it that nobody can read", func(x *toMove) []string {
			folder(x.t, x.shop, "deep")
			return []string{"link " + x.symlink(filepath.FromSlash("deep/../a.txt"), x.shop, "odd")}
		}, "cannot tell"},
		{"a short link in it to what is in it", func(x *toMove) []string { x.symlink("a.txt", x.shop, "short"); return nil }, ""},
		{"a short link in it to what is beside it", func(x *toMove) []string {
			write(x.t, "x", x.root, "beside.txt")
			x.symlink(filepath.Join("..", "beside.txt"), x.shop, "short")
			return nil
		}, ""},
		{"a short link in it, and it goes elsewhere", func(x *toMove) []string {
			write(x.t, "x", x.root, "beside.txt")
			x.in, x.name = folder(x.t, x.root, "clients"), ""
			return []string{"link " + x.symlink(filepath.Join("..", "beside.txt"), x.shop, "short")}
		}, "leads to something else"},
		{"a link that installing the packages makes again", func(x *toMove) []string {
			gitIn(x.t, x.shop, "init", "-q")
			write(x.t, "node_modules/\n", x.shop, ".gitignore")
			x.link(folder(x.t, x.shop, "packages", "one"), folder(x.t, x.shop, "node_modules"), "one")
			return nil
		}, ""},
		{"such a link that is not ignored", func(x *toMove) []string {
			gitIn(x.t, x.shop, "init", "-q")
			return []string{"link " + x.link(folder(x.t, x.shop, "packages", "one"), folder(x.t, x.shop, "node_modules"), "one")}
		}, "leads to something else"},
		{"such a link without git", func(x *toMove) []string {
			write(x.t, "node_modules/\n", x.shop, ".gitignore")
			return []string{"link " + x.link(folder(x.t, x.shop, "packages", "one"), folder(x.t, x.shop, "node_modules"), "one")}
		}, "leads to something else"},
		{"an ignored link by a link out of the folder", func(x *toMove) []string {
			gitIn(x.t, x.shop, "init", "-q")
			write(x.t, "node_modules/\n", x.shop, ".gitignore")
			out := x.link(folder(x.t, x.home, "elsewhere"), x.shop, "out")
			folder(x.t, x.home, "elsewhere", "in")
			return []string{"link " + x.link(filepath.Join(out, "in"), folder(x.t, x.shop, "node_modules"), "one")}
		}, "leads to something else"},
		{"a link in the folder of Workmate itself", func(x *toMove) []string {
			gitIn(x.t, x.shop, "init", "-q")
			write(x.t, ".workmate/\n", x.shop, ".gitignore")
			return []string{"link " + x.link(folder(x.t, x.shop, "deep"), folder(x.t, x.shop, git.Dir, "loose"), "one")}
		}, "leads to something else"},
		{"a repository that borrows from another one in it", func(x *toMove) []string {
			lends, borrows := folder(x.t, x.shop, "lends"), folder(x.t, x.shop, "borrows")
			gitIn(x.t, lends, "init", "-q")
			gitIn(x.t, borrows, "init", "-q")
			write(x.t, filepath.ToSlash(filepath.Join(lends, ".git", "objects"))+"\n", borrows, ".git", "objects", "info", "alternates")
			return []string{"repository " + borrows}
		}, "whole path"},
		{"a repository whose git is elsewhere in it", func(x *toMove) []string {
			at := folder(x.t, x.shop, "site")
			gitIn(x.t, x.shop, "init", "-q", "--separate-git-dir", filepath.Join(x.shop, "store"), at)
			return []string{"repository " + at}
		}, "whole path"},
		{"a part of a repository in a linked folder that is not in it", func(x *toMove) []string {
			outer := folder(x.t, x.home, "outside") // git begins around each linked folder
			gitIn(x.t, outer, "init", "-q")
			x.path = x.links(folder(x.t, outer, "part"))
			return []string{"repository " + outer}
		}, "so that it is in a commit"},
		{"a part of a repository", func(x *toMove) []string {
			gitIn(x.t, x.shop, "init", "-q")
			x.path = folder(x.t, x.shop, "deep", "part")
			return []string{"repository " + x.shop}
		}, "so that it is in a commit"},
		{"a repository itself", func(x *toMove) []string { gitIn(x.t, x.shop, "init", "-q"); return nil }, ""},
		{"fetched for the folder around it", func(x *toMove) []string {
			group := x.links(folder(x.t, x.root, "group"), "me/site")
			x.path = folder(x.t, group, "site")
			return []string{"fetched " + group}
		}, "Unlink it there first"},

		// Its new name.
		{"a name that no system can have", func(x *toMove) []string { x.name = "a:b"; return []string{"new"} }, "cannot have"},
		{"a name that Windows cannot have", func(x *toMove) []string { x.name = "con.txt"; return []string{"new"} }, "meaning of its own"},
		{"a name that leads out", func(x *toMove) []string { x.name = ".."; return []string{"new"} }, "dot"},
		{"a name with a path", func(x *toMove) []string { x.name = "../store"; return []string{"new"} }, "cannot have"},
		{"the same name", func(x *toMove) []string { x.name = "shop"; return []string{"new"} }, "already"},
		{"a name that is taken", func(x *toMove) []string { folder(x.t, x.root, "store"); return []string{"new"} }, "already"},
		{"a name that a file has", func(x *toMove) []string { write(x.t, "x", x.root, "store"); return []string{"new"} }, "already"},
		{"only other capitals", func(x *toMove) []string { x.name = "Shop"; return nil }, ""},
		{"the name of another one in other capitals", func(x *toMove) []string {
			folder(x.t, x.root, "Store")
			if x.name = "store"; !there(filepath.Join(x.root, "store")) {
				x.t.Skip("this system tells them apart")
			}
			return []string{"new"}
		}, "already"},
		{"the place of a repository that still comes", func(x *toMove) []string {
			group := x.links(folder(x.t, x.root, "group"), "me/site")
			x.path, x.name = folder(x.t, group, "notes"), "site"
			return []string{"new"}
		}, "is the place of me/site"},
		{"a place for sign-ins", func(x *toMove) []string {
			x.path, x.name = x.links(folder(x.t, x.home, "stuff")), "Library"
			folder(x.t, x.path, "Cookies")
			return []string{"new"}
		}, "place for sign-ins"},
		{"a place for sign-ins in other capitals", func(x *toMove) []string {
			x.path, x.name = x.links(folder(x.t, x.home, "stuff")), "library"
			folder(x.t, x.path, "COOKIES")
			return []string{"new"}
		}, "place for sign-ins"},
		{"that name without any", func(x *toMove) []string {
			x.path, x.name = x.links(folder(x.t, x.home, "stuff")), "Library"
			return nil
		}, ""},

		// Another folder around it.
		{"another folder", func(x *toMove) []string { x.in, x.name = folder(x.t, x.root, "clients"), ""; return nil }, ""},
		{"in itself", func(x *toMove) []string { x.in = x.shop; return []string{"new"} }, "in itself"},
		{"deeper in itself", func(x *toMove) []string { x.in = folder(x.t, x.shop, "deep"); return []string{"new"} }, "in itself"},
		{"in a repository", func(x *toMove) []string {
			x.in = folder(x.t, x.root, "site")
			gitIn(x.t, x.in, "init", "-q")
			return []string{"new"}
		}, "is a repository"},
		{"in a folder that is not linked", func(x *toMove) []string { x.in = folder(x.t, x.home, "elsewhere"); return []string{"new"} }, "not in one"},
		{"in a link to elsewhere", func(x *toMove) []string {
			x.in = x.symlink(folder(x.t, x.home, "elsewhere"), x.root, "link")
			return []string{"new"}
		}, "is a link"},
		{"in a link to elsewhere that each user can make", func(x *toMove) []string {
			x.in = x.link(folder(x.t, x.home, "elsewhere"), x.root, "link")
			return []string{"new"}
		}, "is a link"},
		{"deeper in a link to elsewhere", func(x *toMove) []string {
			folder(x.t, x.home, "elsewhere", "deep")
			x.in = filepath.Join(x.link(filepath.Join(x.home, "elsewhere"), x.root, "link"), "deep")
			return []string{"new"} // Windows says that it was not found
		}, ""},
		{"in itself by a link", func(x *toMove) []string { x.in = x.link(x.shop, x.root, "link"); return []string{"new"} }, "is a link"},
		{"in a folder that is shown from elsewhere", func(x *toMove) []string {
			x.in = folder(x.t, x.root, "clients", "deep")
			x.shows(filepath.Dir(x.in))
			return []string{"new"}
		}, "another disk"},
		{"on another disk", func(x *toMove) []string {
			x.in = folder(x.t, x.root, "mounted")
			was := diskOf
			x.t.Cleanup(func() { diskOf = was })
			diskOf = func(path string) (string, error) {
				if path == x.in {
					return "another", nil
				}
				return was(path)
			}
			return []string{"new"}
		}, "another disk"},

		// What is at work.
		{"a session at work", func(x *toMove) []string {
			x.works("busy-one1", filepath.Join(x.shop, "deep"), wire.Sandbox)
			x.works("idle-one1", x.shop, wire.Direct)
			x.turns("busy-one1")
			return []string{"session busy-one1"}
		}, "at work"},
		{"a session with a copy of a repository in it", func(x *toMove) []string {
			x.works("copy-one1", x.root, wire.Sandbox)
			x.a.works.change("copy-one1", func(w *work) { w.Copies = []repoCopy{{Clone: filepath.Join(x.shop, "site")}} })
			x.turns("copy-one1")
			return []string{"session copy-one1"}
		}, "at work"},
		{"a session by the name of a link", func(x *toMove) []string {
			at := x.link(x.shop, x.root, "link")
			x.works("linked-on", at, wire.Sandbox)
			x.turns("linked-on")
			x.works("deeper-on", filepath.Join(at, "deep"), wire.Direct)
			x.turns("deeper-on")
			x.works("copied-on", x.root, wire.Sandbox)
			x.a.works.change("copied-on", func(w *work) { w.Copies = []repoCopy{{Clone: filepath.Join(at, "site")}} })
			x.turns("copied-on")
			return []string{"session copied-on", "session deeper-on", "session linked-on"}
		}, "at work"},
		{"a session that was deleted just now", func(x *toMove) []string {
			x.works("left-one1", x.shop, wire.Direct)
			x.turns("left-one1")
			x.a.works.leaves("left-one1", true)
			return []string{"cleaning"}
		}, "cleans up"},
		{"a session around it, and nothing is closed", func(x *toMove) []string {
			let(x.t, x.a, append(all(x.root, "c"), all(x.shop, "c")...)...)
			x.works("near-one1", x.root, wire.Direct)
			x.turns("near-one1")
			return nil
		}, ""},
		{"a session around it, and it is closed for that", func(x *toMove) []string {
			let(x.t, x.a, all(x.root, "c")...)
			let(x.t, x.a, wire.Change{Folder: x.shop, Account: "c", What: wire.Who, To: wire.No})
			x.works("near-one1", x.root, wire.Direct)
			x.works("boxed-one", x.root, wire.Sandbox)
			x.turns("near-one1")
			x.turns("boxed-one")
			return []string{"around near-one1"}
		}, "by the present path"},
		{"a session around the new place, and it is closed for that", func(x *toMove) []string {
			x.in, x.name = folder(x.t, x.root, "clients"), ""
			let(x.t, x.a, wire.Change{Folder: x.shop, Account: "c", What: wire.Who, To: wire.No})
			x.works("near-one1", x.in, wire.Direct)
			x.turns("near-one1")
			return []string{"around near-one1"}
		}, "by the present path"},
		{"a session around it, and a deleted folder waits in it", func(x *toMove) []string {
			let(x.t, x.a, append(all(x.root, "c"), all(x.shop, "c")...)...)
			dir := folder(x.t, x.shop, git.Dir, "deleted", "1")
			folder(x.t, dir, "old")
			ok(x.t, x.a.keep(func(c *Config) { c.Deleted = []Deleted{{ID: "1", Path: filepath.Join(x.shop, "old"), Dir: dir}} }))
			x.works("near-one1", x.root, wire.Direct)
			x.turns("near-one1")
			return []string{"around near-one1"}
		}, "by the present path"},
		{"another computer uses this one", func(x *toMove) []string {
			x.a.fars.mu.Lock()
			defer x.a.fars.mu.Unlock()
			x.a.fars.all = map[string]*far{"1": {Far: wire.Far{Session: "far-one11"}}}
			return []string{"far far-one11"}
		}, "runs something on this computer"},

		// GitHub and updates.
		{"it is sent to GitHub", func(x *toMove) []string {
			ok(x.t, x.a.claim(folder(x.t, x.shop, "deep"), sending{Busy: true}))
			return []string{"sending"}
		}, "on its way"},
		{"it was sent to GitHub", func(x *toMove) []string {
			x.a.sends.mu.Lock()
			defer x.a.sends.mu.Unlock()
			x.a.sends.all = map[string]sending{x.shop: {Problem: "it went wrong"}}
			return nil
		}, ""},
		{"a repository in it is fetched", func(x *toMove) []string {
			x.a.repoSays(filepath.Join(x.shop, "site"), true, nil)
			x.a.repoSays(filepath.Join(x.root, "shopping"), true, nil)
			return []string{"sending " + filepath.Join(x.shop, "site")}
		}, "being fetched"},
		{"a start from GitHub", func(x *toMove) []string {
			x.a.comes.mu.Lock()
			defer x.a.comes.mu.Unlock()
			for id, at := range map[string]string{"in": filepath.Join(x.shop, "new"), "to": filepath.Join(x.root, "Store"), "beside": filepath.Join(x.root, "shopping")} {
				x.a.comes.all[id] = arrival{ID: id, Folder: at}
				x.a.comes.runs[id] = &arriving{}
			}
			x.t.Cleanup(func() {
				x.a.comes.mu.Lock()
				defer x.a.comes.mu.Unlock()
				clear(x.a.comes.runs)
			})
			return []string{"arrival in", "arrival to"}
		}, "start from GitHub"},
		{"a start from GitHub that nobody works on now", func(x *toMove) []string {
			x.a.comes.mu.Lock()
			defer x.a.comes.mu.Unlock()
			x.a.comes.all["in"] = arrival{ID: "in", Folder: filepath.Join(x.shop, "new")}
			x.a.comes.all["to"] = arrival{ID: "to", Word: &word{Folder: filepath.Join(x.root, "STORE")}}
			return []string{"arrival in", "arrival to"}
		}, "start from GitHub"},
		{"Workmate is updated", func(x *toMove) []string {
			x.a.update.close()
			x.t.Cleanup(func() { x.a.update.reopen() })
			return []string{"update"}
		}, "being updated"},
		{"an update that waits", func(x *toMove) []string {
			offer(x, ready.Offer{Reach: "ssh server true", Replace: "sh deploy.sh", Dir: x.shop})
			return nil
		}, ""},
		{"an update that waits, with commands that name it", func(x *toMove) []string {
			offer(x, ready.Offer{Reach: "ssh server true", Replace: "sh " + filepath.Join(x.shop, "deploy.sh") + " --token secret-word", Back: "sh shop/back.sh", Dir: x.root})
			return []string{"offer -back", "offer -replace"}
		}, "Do that update first"},

		{"another program has a file open", func(x *toMove) []string {
			if runtime.GOOS != "windows" {
				x.t.Skip("only Windows refuses to move a folder then")
			}
			f, err := os.Open(filepath.Join(x.shop, "a.txt"))
			ok(x.t, err)
			x.t.Cleanup(func() { f.Close() })
			return []string{"open"}
		}, "Another program has a file open"},
	} {
		t.Run(c.name, func(t *testing.T) {
			x := newToMove(t)
			want := c.do(x)
			disk := &twoApps{network: &network{t: t}}
			was, rules := disk.files(x.root), asText(x.a.Config().Folders, "")
			got := x.look()
			// Without a server nothing begins, so that is always there, once there is a place to go to.
			has, server := rows(got), slices.Contains(rows(got), "server")
			has = slices.DeleteFunc(has, func(s string) bool { return s == "server" })
			slices.Sort(has)
			slices.Sort(want)
			if !slices.Equal(has, want) {
				t.Errorf("in the way is %q, want %q", has, want)
			}
			if server != (got.To != "") {
				t.Errorf("the server is in the way: %v, and it goes to %q", server, got.To)
			}
			if c.says != "" && !slices.ContainsFunc(got.InWay, func(h Hurdle) bool { return strings.Contains(h.Text, c.says) }) {
				t.Errorf("nothing says %q: %+v", c.says, got.InWay)
			}
			if b, _ := json.Marshal(got); strings.Contains(string(b), "secret-word") {
				t.Errorf("a command is told: %s", b)
			}
			if now := disk.files(x.root); !sameFiles(was, now) || asText(x.a.Config().Folders, "") != rules {
				t.Errorf("it changed something: %v\nwas %v", now, was)
			}
		})
	}
}

func sameFiles(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for p, x := range a {
		if b[p] != x {
			return false
		}
	}
	return true
}

// What Workmate still has under the new name would count for the folder that gets it, so that name
// is taken, whatever is on the disk. So is a place deeper in it, and one in other capitals.
func TestANameThatWorkmateStillHas(t *testing.T) {
	yes := func(x *toMove, do func(w *work)) string { x.a.works.change("old-one11", do); return "kept old-one11" }
	deleted := func(x *toMove, d Deleted) string {
		ok(x.t, x.a.keep(func(c *Config) { c.Deleted = []Deleted{d} }))
		return "kept " + d.Path
	}
	for _, c := range []struct {
		name string
		do   func(x *toMove, at string) string
		says string
	}{
		{"rules", func(x *toMove, at string) string { return "kept " + x.links(at) }, "Unlink that one first"},
		{"a deleted folder", func(x *toMove, at string) string {
			return deleted(x, Deleted{ID: "1", Path: at, Dir: filepath.Join(x.root, git.Dir, "deleted", "1")})
		}, "remove it for good"},
		{"a deleted clone", func(x *toMove, at string) string {
			return deleted(x, Deleted{ID: "1", Path: filepath.Join(x.root, "site"), Dir: filepath.Join(x.root, git.Dir, "deleted", "1"), Of: at})
		}, "remove it for good"},
		{"a session", func(x *toMove, at string) string {
			return yes(x, func(w *work) { w.Folder, w.Place = at, wire.Sandbox })
		}, "Delete it"},
		{"the copy of a session", func(x *toMove, at string) string {
			return yes(x, func(w *work) { w.Folder, w.Dir = x.root, filepath.Join(at, git.Dir, "one") })
		}, "Delete it"},
		{"a clone", func(x *toMove, at string) string {
			return yes(x, func(w *work) {
				w.Folder, w.Place, w.Copies = x.root, wire.Sandbox, []repoCopy{{Clone: filepath.Join(at, "site"), Dir: "/work/site"}}
			})
		}, "Delete it"},
		{"what a session may read", func(x *toMove, at string) string {
			return yes(x, func(w *work) { w.Folder, w.Reads = x.root, []string{at} })
		}, "Delete it"},
		{"what a session may do there", func(x *toMove, at string) string {
			return yes(x, func(w *work) { w.Folder, w.Allow = x.root, []string{"c " + kinds.Folder + at} })
		}, "Delete it"},
		{"the sign-in of an account", func(x *toMove, at string) string {
			ok(x.t, x.a.keep(func(c *Config) { c.Accounts[0].Dir = filepath.Join(at, "seat") }))
			return "kept " + filepath.Join(at, "seat")
		}, "account Claude"},
	} {
		t.Run(c.name, func(t *testing.T) {
			x := newToMove(t)
			clients := folder(t, x.root, "clients")
			by := x.link(x.root, x.home, "by")
			try := func(how, in, name, at string) {
				t.Helper()
				cfg := x.a.Config()
				x.in, x.name = in, name
				want := c.do(x, at)
				got := x.look()
				if !slices.Equal(rows(got), []string{want}) || got.To != "" || !strings.Contains(got.InWay[0].Text, c.says) {
					t.Errorf("%s: %+v, and it goes to %q; want %q", how, got.InWay, got.To, want)
				}
				ok(t, x.a.keep(func(now *Config) { *now = cfg }))
				x.a.works.change("old-one11", func(w *work) { *w = work{} })
			}
			try("exactly there", "", "store", filepath.Join(x.root, "store"))
			try("deeper", "", "store", filepath.Join(x.root, "store", "deep", "er"))
			try("in other capitals", "", "store", filepath.Join(x.root, "STORE", "deep"))
			try("by the name of a link", "", "store", filepath.Join(by, "store"))
			try("in another folder", clients, "", filepath.Join(clients, "shop"))

			// Beside it nothing is taken, and what is in the folder itself goes along.
			for how, at := range map[string]string{"beside": filepath.Join(x.root, "stores"), "in the folder itself": filepath.Join(x.shop, "deep")} {
				if c.name == "the sign-in of an account" && how != "beside" {
					continue // that is in the way for another reason
				}
				cfg := x.a.Config()
				c.do(x, at)
				for _, name := range []string{"store", "Shop"} {
					x.in, x.name = "", name
					if got := x.look(); !slices.Equal(rows(got), []string{"server"}) || got.To == "" {
						t.Errorf("%s, as %s: %q, and it goes to %q", how, name, rows(got), got.To)
					}
				}
				ok(t, x.a.keep(func(now *Config) { *now = cfg }))
				x.a.works.change("old-one11", func(w *work) { *w = work{} })
			}
		})
	}
}

// The rules of a folder that is gone gave an account more than the folder that got its name.
func TestTheRulesOfAFolderThatIsGoneDoNotCount(t *testing.T) {
	x := newToMove(t)
	let(t, x.a, wire.Change{Folder: x.shop, Account: "c", What: wire.Who, To: wire.No})
	gone := folder(t, x.root, "store")
	ok(t, x.a.LinkFolder(gone))
	let(t, x.a, all(gone, "c")...)
	ok(t, os.Remove(gone))
	if got := x.look(); !slices.Contains(rows(got), "kept "+gone) || got.To != "" {
		t.Errorf("%+v", got)
	}
}

func TestWhereALinkLeadsAfterAMove(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	ok(t, err)
	at := func(parts ...string) string { return filepath.Join(append([]string{home}, parts...)...) }
	from, rename, move := at("work", "shop"), at("work", "store"), at("clients", "shop")
	type to struct{ path, want string }
	for _, c := range []struct {
		says string
		to   []to
	}{
		{at("lib"), []to{{rename, "same"}, {move, "same"}}},
		{at("work", "shopping"), []to{{rename, "same"}, {move, "same"}}},
		{at("work", "shop", "x"), []to{{rename, "other"}, {move, "other"}}},
		{at("work", "shop"), []to{{rename, "other"}}},
		{"x", []to{{rename, "same"}, {move, "same"}}},
		{"./x", []to{{rename, "same"}, {move, "same"}}},
		{"../x", []to{{rename, "same"}, {move, "same"}}}, // the link is one deeper
		{"../../lib", []to{{rename, "same"}, {move, "other"}}},
		{"../../shop/x", []to{{rename, "other"}, {move, "same"}}},
		{"../../../lib", []to{{rename, "same"}, {move, "same"}}},
		{"x/../../../lib", []to{{rename, "unknown"}}},
		{"", []to{{rename, "unknown"}}},
	} {
		for _, x := range c.to {
			got := "unknown"
			if same, sure := leadsSame(filepath.Join(from, "deep", "link"), c.says, from, x.path); sure && same {
				got = "same"
			} else if sure {
				got = "other"
			}
			if got != x.want {
				t.Errorf("%s, to %s: %s, want %s", c.says, x.path, got, x.want)
			}
		}
	}
	if runtime.GOOS == "windows" {
		for _, says := range []string{`\\?\Volume{0}\x`, `\??\C:\x`, `C:x`} {
			if _, sure := leadsSame(filepath.Join(from, "link"), says, from, rename); sure {
				t.Errorf("%s: it is sure of that", says)
			}
		}
		if same, sure := leadsSame(filepath.Join(from, "link"), from[2:]+`\x`, from, rename); same || !sure {
			t.Errorf("a link without the letter of the disk: %v %v", same, sure)
		}
	}
}

// The list of Linux, with a folder that is shown at another place too. That has the same disk.
func TestTheDisksOfLinux(t *testing.T) {
	list := mountsIn("22 1 8:1 / / rw,relatime shared:1 - ext4 /dev/sda1 rw\n" +
		"30 22 8:1 /elsewhere /work/out rw - ext4 /dev/sda1 rw\n" +
		`31 22 8:2 / /my\040disk\134x rw - ext4 /dev/sdb1 rw` + "\n\nhalf a line\n")
	if want := []string{"/", "/work/out", `/my disk\x`}; !slices.Equal(list, want) {
		t.Errorf("%q, want %q", list, want)
	}
	for path, want := range map[string]string{"/work/shop": "/", "/work/out": "/work/out", "/work/out/deep": "/work/out", "/work/outer": "/"} {
		if got := mountOf(list, filepath.FromSlash(path)); runtime.GOOS != "windows" && got != want {
			t.Errorf("%s is in %s, want %s", path, got, want)
		}
	}
	if list, err := mounts(); err != nil || runtime.GOOS == "linux" && !slices.Contains(list, "/") {
		t.Errorf("of this computer: %q %v", list, err)
	}
}

func TestWhichCommandsNameAFolder(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	ok(t, err)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	from, beside := filepath.Join(home, "Work", "my shop"), filepath.Join(home, "Work")
	slash := filepath.ToSlash(from)
	for _, c := range []struct {
		command, dir string
		want         bool
	}{
		{"", beside, false},
		{"ssh server deploy", beside, false},
		{`sh "` + from + `/deploy.sh"`, home, true},
		{`sh '` + slash + `'`, home, true},
		{"sh " + strings.ToUpper(slash) + "/x", home, true},
		{"sh -c 'cd " + slash + " && make'", home, true},
		{"make --file=" + slash + "/Makefile", home, true},
		{"sh " + strings.ReplaceAll(slash, " ", `\ `) + "/x", home, true},
		{"sh " + strings.ReplaceAll(slash, "/", `\\`) + `\\x`, home, true},
		{"sh ~/work/my shop/x", home, true},
		{`sh "$HOME/Work/my shop/x"`, home, true},
		{`cmd /c "%USERPROFILE%\Work\my shop\x"`, home, true},
		{"sh " + slash + "ping/x", home, false},
		{"sh " + slash + "-old/x", home, false},
		{"sh " + slash + ".old", home, false},
		{`sh "my shop/x"`, beside, true},
		{`sh "../my shop/x"`, filepath.Join(beside, "tools"), true},
		{`sh "my shopping/x"`, beside, false},
		// What is carried out in the folder goes along with it.
		{"sh deploy.sh", from, false},
		{"sh ./deep/deploy.sh ../tools/x", from, false},
		{`sh "../my shop/x"`, from, true},
		{"sh " + slash + "/x", from, true},
	} {
		if got := mentions(c.command, c.dir, from, filepath.Join(beside, "store")); got != c.want {
			t.Errorf("%s, in %s: %v", c.command, c.dir, got)
		}
	}
	if !mentions("sh ../tools/x", from, from, filepath.Join(home, "clients", "my shop")) {
		t.Error("what was beside it is somewhere else after a move, and nobody says so")
	}
	if runtime.GOOS == "windows" {
		for _, start := range []string{"/", "/mnt/"} {
			if command := "bash " + start + strings.ToLower(slash[:1]) + slash[2:] + "/x"; !mentions(command, home, from, from+"-") {
				t.Errorf("not found: %s", command)
			}
		}
	}
}

// Links that installing the packages makes again are counted, and the first place is told.
func TestLinksThatAreMadeAgain(t *testing.T) {
	x := newToMove(t)
	gitIn(t, x.shop, "init", "-q")
	write(t, "node_modules/\n", x.shop, ".gitignore")
	gitIn(t, x.shop, "add", ".")
	gitIn(t, x.shop, "commit", "-qm", "one")
	copied := filepath.Join(x.shop, git.Dir, "one")
	gitIn(t, x.shop, "worktree", "add", "-q", copied)
	for _, top := range []string{x.shop, copied} {
		one := folder(t, top, "packages", "one")
		x.link(one, folder(t, top, "node_modules"), "one")
		x.link(one, folder(t, top, "node_modules", "deep"), "one")
	}
	got := x.look()
	if got.Again != 4 || !strings.Contains(got.Where, "node_modules") || !slices.Equal(rows(got), []string{"server"}) {
		t.Errorf("%d links have to be made again, the first in %q, and in the way is %q", got.Again, got.Where, rows(got))
	}
}

// Files that some programs on Windows cannot open any more are counted, and are not in the way.
func TestLongPathsOfAMove(t *testing.T) {
	x := newToMove(t)
	deep := x.shop
	for len(deep) < 200 {
		deep = folder(t, deep, strings.Repeat("d", 40))
	}
	if len(deep) > 245 {
		t.Skip("the temporary folder is too deep for this test")
	}
	file := func(size int) { write(t, "x", deep, strings.Repeat("f", size-len(deep)-1)) }
	file(259)              // the longest that every program can open
	file(258)              // one shorter
	file(257)              // it fits, with two more
	x.name = "shopp" + "é" // two units more, and three bytes
	got := x.look()
	if got.Long != 2 || !slices.Equal(rows(got), []string{"server"}) {
		t.Errorf("%d are too long, and in the way is %q", got.Long, rows(got))
	}
	if x.name = "sho"; x.look().Long != 0 {
		t.Error("a shorter name makes them longer")
	}
}

// All that the app knows of a folder is counted, whatever the new name is.
func TestWhatGoesAlongInTheApp(t *testing.T) {
	x := newToMove(t)
	deep := x.links(folder(t, x.shop, "deep"))
	x.links(folder(t, x.root, "shopping"))
	ok(t, x.a.keep(func(c *Config) {
		for i := range c.Folders {
			if c.Folders[i].Path == deep {
				c.Folders[i].OnlyFor = "me/shop"
			}
		}
		c.Deleted = []Deleted{{ID: "1", Path: filepath.Join(x.shop, "old"), Dir: filepath.Join(x.root, git.Dir, "deleted", "1")}, {ID: "2", Path: filepath.Join(x.root, "other"), Dir: filepath.Join(x.root, git.Dir, "deleted", "2")}}
	}))
	x.works("in-one111", x.shop, wire.Direct)
	x.a.works.change("in-one111", func(w *work) { w.Dir = filepath.Join(x.shop, git.Dir, "in-one11") })
	x.works("box-one11", deep, wire.Sandbox)
	x.a.works.change("box-one11", func(w *work) { w.Dir = "/work/deep" })
	x.works("bare-one1", deep, wire.Direct)
	x.a.works.change("bare-one1", func(w *work) { w.Dir = deep })
	x.works("two-one11", deep, wire.Direct)
	x.a.works.change("two-one11", func(w *work) {
		w.Dir = filepath.Join(deep, git.Dir, "two-one1")
		w.Copies = []repoCopy{{Clone: filepath.Join(x.shop, "a"), Dir: filepath.Join(w.Dir, "a")}, {Clone: filepath.Join(x.shop, "b"), Dir: filepath.Join(w.Dir, "b")}}
	})
	x.works("near-one1", filepath.Join(x.root, "shopping"), wire.Direct)
	want := GoesAlong{Folders: 2, Sessions: 4, Copies: 3, Deleted: 1}
	for _, name := range []string{"store", "Shop", "a:b"} {
		x.name = name
		if got := x.look(); got.Along != want || !slices.Equal(got.Closes, []string{deep}) {
			t.Errorf("as %q: %+v, and %q close", name, got.Along, got.Closes)
		}
	}
	if f := rights.Find(x.a.Config().Folders, deep); f == nil || f.Local || f.OnlyFor == "" {
		t.Errorf("it closed by looking: %+v", f)
	}
}

// With a real server and two computers: what goes along by the name, who loses it, and what the
// server has in the way. Nothing changes anywhere.
func TestTheServerLooksAtAMove(t *testing.T) {
	x := newTwoApps(t)
	shop := filepath.Join(x.home, "shop")
	was, elsewhere, all := x.files(x.home), x.files(x.there), asJSON(t, x.all())
	look := func(name string) (out ToMove) {
		t.Helper()
		code, text := inWindow(x.pc, "GET", "/app/folder/move?path="+url.QueryEscape(shop)+"&name="+url.QueryEscape(name), nil, &out)
		if code != 200 {
			t.Fatal(code, text)
		}
		return out
	}
	got := look("store")
	if got.To != filepath.Join(x.home, "store") || len(got.InWay) > 0 || len(got.Unseen) > 0 || got.Along.Along != (wire.Along{Instructions: 1, Skills: 1, Memory: 1}) || got.Along.Folders != 1 {
		t.Errorf("%+v", got)
	}
	x.laptop.comes.mu.Lock()
	laptop := x.laptop.comes.own
	x.laptop.comes.mu.Unlock()
	if len(got.Others) != 1 || got.Others[0] != (wire.HasToo{Computer: laptop, Path: filepath.Join(x.there, "shop"), Sure: true}) {
		t.Errorf("who loses it: %+v", got.Others)
	}
	// Only capitals change no name, so nobody loses anything.
	if got := look("Shop"); len(got.Others) > 0 || got.Along.Along != (wire.Along{}) || len(got.InWay) > 0 {
		t.Errorf("%+v", got)
	}

	x.stop()
	eventually(t, "the server sees that it is off", func() bool { return look("store").Others[0].Off })
	if !sameFiles(x.files(x.home), was) || !sameFiles(x.files(x.there), elsewhere) || asJSON(t, x.all()) != all || len(x.pc.Config().Folders) != 3 {
		t.Error("a look changed something")
	}

	// Under the new name there is another text, from another computer or from before.
	x.writes(wire.Note{Kind: wire.Instructions, Folder: "work/store", Text: "be quick"})
	x.writes(wire.Note{Kind: wire.Skill, Folder: "work/store", Name: "ship", About: "how", Text: "another"})
	x.writes(wire.Note{Kind: wire.MemoryNote, Folder: "work/store", Name: "colour", About: "the colour", Text: "blue"}) // the same
	got = look("store")
	if want := []string{"note", "note ship"}; !slices.Equal(rows(got), want) || !strings.Contains(got.InWay[0].Text, "other instructions for work/store") || !strings.Contains(got.InWay[1].Text, "another skill ship") {
		t.Errorf("%+v", got.InWay)
	}
	if want := (wire.Along{Instructions: 1, Skills: 1, Memory: 1}); got.Joins != want || len(got.Joined) != 1 || got.Joined[0].Sure {
		t.Errorf("under the new name are %+v, of %+v", got.Joins, got.Joined)
	}
	x.drafts(x.pc, 0) // its files are written
}

// Each thing that the server can have in the way gets words, also one that this app does not know.
func TestWhatTheServerHasInTheWay(t *testing.T) {
	x := newToMove(t)
	x.works("both-one1", x.shop, wire.Direct)
	x.turns("both-one1")
	answer := wire.Moving{Last: new(int64), InWay: []wire.InWay{{What: wire.WaySession, ID: "both-one1"}, {What: wire.WaySession, ID: "elsewhere"}, {What: wire.WayArrival, ID: "a"}, {What: wire.WayUpdate}, {What: wire.WayFar, ID: "f"},
		{What: wire.WayNote, Kind: wire.MemoryNote, Name: "colour", Folder: "work/store"}, {What: wire.WayStart, Folder: "work/store"}, {What: wire.WayName, Folder: "work/store"}, {What: "later"}}}
	x.a.opt.Client = &http.Client{Transport: trips(func(r *http.Request) (*http.Response, error) {
		var q wire.MoveAsk
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil || r.URL.Path != "/api/app/move" || q.Do != wire.MoveLook || q.From != x.shop || q.To != filepath.Join(x.root, "store") {
			t.Errorf("it asks %s %+v %v", r.URL.Path, q, err)
		}
		b, _ := json.Marshal(answer)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b))), Request: r}, nil
	})}
	got := x.look()
	want := []string{"later", "name", "update", "session both-one1", "session elsewhere", "far f", "arrival a", "note colour", "start"}
	if !slices.Equal(rows(got), want) || len(got.Unseen) > 0 {
		t.Errorf("%q, want %q; %q", rows(got), want, got.Unseen)
	}
}

// Without an answer of the server nothing begins, and the page says why.
func TestAServerThatCannotLook(t *testing.T) {
	x := newToMove(t)
	for _, c := range []struct {
		name string
		says string
		does func(r *http.Request) (*http.Response, error)
	}{
		{"away", "cannot be reached", func(r *http.Request) (*http.Response, error) { return nil, errors.New("no network") }},
		{"older", "older than this app", func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("404 page not found")), Request: r}, nil
		}},
		{"older, with a page there", "older than this app", func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 405, Body: io.NopCloser(strings.NewReader("Method Not Allowed")), Request: r}, nil
		}},
		{"it says no", "Update Workmate on pc first", func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 409, Body: io.NopCloser(strings.NewReader("Update Workmate on pc first.")), Request: r}, nil
		}},
		{"half an answer", "did not come through", func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"inWay":[`)), Request: r}, nil
		}},
	} {
		x.a.opt.Client = &http.Client{Transport: trips(func(r *http.Request) (*http.Response, error) { return c.does(r) })}
		got := x.look()
		if len(got.InWay) != 1 || got.InWay[0].What != wayServer || !strings.Contains(got.InWay[0].Text, c.says) || !slices.Equal(got.Unseen, []string{seenServer}) {
			t.Errorf("%s: %+v, unseen %q", c.name, got.InWay, got.Unseen)
		}
	}
	if x.a.opt.Client = nil; true { // an app that works alone always has it
		ok(t, x.a.keep(func(c *Config) { c.Home = HomeHere }))
		if got := x.look(); len(got.InWay) != 1 || got.InWay[0].What != wayServer {
			t.Errorf("its own server is not open yet: %+v", got.InWay)
		}
		ok(t, x.a.openHome())
		if h := x.a.homes.get(); h != nil {
			t.Cleanup(h.Close)
		}
	}
}

// A person waits for it, so it ends in time, and says where it did not look.
func TestALookAtAMoveEnds(t *testing.T) {
	defer func(was time.Duration) { moveTime = was }(moveTime)
	if moveTime >= 10*time.Second {
		t.Errorf("it may take %s", moveTime)
	}
	moveTime = 400 * time.Millisecond
	for _, c := range []struct {
		name   string
		do     func(x *toMove, held chan struct{})
		unseen string
		rows   []string
	}{
		{"the server is silent", func(x *toMove, held chan struct{}) {
			x.a.opt.Client = &http.Client{Transport: trips(func(r *http.Request) (*http.Response, error) { <-r.Context().Done(); return nil, r.Context().Err() })}
		}, "server", []string{"server"}},
		{"the server does not even stop", func(x *toMove, held chan struct{}) {
			x.a.opt.Client = &http.Client{Transport: trips(func(r *http.Request) (*http.Response, error) { <-held; return nil, errors.New("late") })}
		}, "server", nil},
		{"the disk is silent", func(x *toMove, held chan struct{}) {
			was := follows
			x.t.Cleanup(func() { follows = was })
			follows = func(path string) (string, error) { <-held; return was(path) }
		}, "place", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			x, held := newToMove(t), make(chan struct{})
			c.do(x, held)
			began := time.Now()
			got := x.look()
			took := time.Since(began)
			close(held)
			if c.unseen == seenPlace && !slices.Equal(got.Unseen, []string{seenFiles, seenOpen, seenPlace, seenServer, seenSessions, seenOffer}) {
				t.Errorf("all that it could not see is %q", got.Unseen)
			}
			if took > 5*time.Second || !slices.Contains(got.Unseen, c.unseen) || !slices.Equal(rows(got), c.rows) {
				t.Errorf("after %s: unseen %q, in the way %q", took, got.Unseen, rows(got))
			}
			time.Sleep(50 * time.Millisecond) // what was held ends, before its folder goes
		})
	}
	x := newToMove(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := filesIn(ctx, x.shop, x.shop+"x"); got.long != 0 || got.all || got.done {
		t.Errorf("a look at the files that was stopped says that it saw all: %+v", got)
	}
}

// With an agent that works: a command in the background is in the way after its turn too, and the
// answer has nothing of what a session is about. A session that waits for its limit is no hurdle.
func TestAnAgentInTheWayOfAMove(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	id := u.starts("run slow secret-a; behind secret-b")
	u.until("ran", "slow secret-a")
	at := filepath.Join(u.keeper.dir, "work")
	look := func() (out ToMove, text string) {
		t.Helper()
		out = u.app.LookAtMove(t.Context(), at, "", "job", false)
		b, err := json.Marshal(out)
		ok(t, err)
		return out, string(b)
	}
	is := func(when, want string) {
		t.Helper()
		out, text := look()
		if got := rows(out); !slices.Equal(got, []string{want}) {
			t.Errorf("%s: %q, want %q", when, got, want)
		}
		if wordtest.In(text, "secret") || wordtest.In(text, "slow") {
			t.Errorf("%s: it tells what the session is about: %s", when, text)
		}
		if runtime.GOOS == "windows" && !slices.Contains(out.Unseen, seenOpen) {
			t.Errorf("%s: its agent can have a file open, and nobody says that this was not seen: %q", when, out.Unseen)
		}
	}
	is("at work", "session "+id)
	u.lets("secret-a")
	u.idle(id)
	eventually(t, "only its command goes on", func() bool { out, _ := look(); return slices.Equal(rows(out), []string{"background " + id}) })
	is("after its turn", "background "+id)
	u.lets("secret-b")
	eventually(t, "it is done", func() bool { out, _ := look(); return len(out.InWay) == 0 })
}

// Only the window of this computer has it: no other device, no agent and no tool, and also not the
// window while a session has the mouse.
func TestWhoMayLookAtAMove(t *testing.T) {
	x := newTwoApps(t)
	path := "/app/folder/move?name=store&path=" + url.QueryEscape(filepath.Join(x.home, "shop"))
	if code, text := inWindow(x.pc, "GET", path, nil, nil); code != 200 || !strings.Contains(text, `"along"`) {
		t.Fatal(code, text)
	}
	for _, name := range []string{"phone", "pc", "laptop", "stranger"} {
		for _, method := range []string{"GET", "POST"} {
			for _, at := range []string{path, "/api" + path} {
				if code, text := x.do(&http.Client{Transport: peer{name, x.url}}, method, at, nil, nil); code == 200 || strings.Contains(text, "along") {
					t.Errorf("%s, %s %s: %d %s", name, method, at, code, text)
				}
			}
		}
	}
	// And the word of the app at the server is of the app alone.
	for _, name := range []string{"phone", "pc", "stranger"} { // without the key of the app
		if code, text := x.do(&http.Client{Transport: peer{name, x.url}}, "POST", "/api/app/move", wire.MoveAsk{Do: wire.MoveLook, From: filepath.Join(x.home, "shop"), To: filepath.Join(x.home, "store")}, nil); code != 403 {
			t.Errorf("%s asks the server: %d %s", name, code, text)
		}
	}

	x.pc.works.change("agent-one", func(w *work) { w.Folder, w.Account, w.Place = filepath.Join(x.home, "shop"), "c", wire.Direct })
	for _, list := range [][]agent.Tool{tools, {computerTool, deskTool, filesTool, putTool}} {
		for _, tool := range list {
			if b, _ := json.Marshal(tool.Input); strings.Contains(tool.Name, "move") || strings.Contains(tool.Name, "rename") || strings.Contains(string(b), "folder/move") {
				t.Errorf("a tool for it: %s", tool.Name)
			}
		}
	}
	for _, tool := range []string{"move_folder", "rename_folder", "look_at_move"} {
		if got := x.pc.call("agent-one", "", tool, []byte(fmt.Sprintf(`{"path":%q,"name":"store"}`, filepath.Join(x.home, "shop")))); got.OK {
			t.Errorf("an agent uses %s: %+v", tool, got)
		}
	}

	x.pc.guard(1)
	if code, text := inWindow(x.pc, "GET", path, nil, nil); code != 403 || strings.Contains(text, "along") {
		t.Errorf("while a session has the mouse: %d %s", code, text)
	}
	x.pc.guard(-1)
	if code, _ := inWindow(x.pc, "GET", path, nil, nil); code != 200 {
		t.Errorf("after that: %d", code)
	}
}
