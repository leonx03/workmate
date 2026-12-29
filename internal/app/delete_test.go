package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

func sh(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=a", "-c", "user.email=a@example.com"}, args...)...)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func write(t *testing.T, text string, parts ...string) string {
	t.Helper()
	p := filepath.Join(parts...)
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func there(p string) bool { _, err := os.Lstat(p); return err == nil }

func TestDeleteAFolderAndPutItBack(t *testing.T) {
	a, home := newApp(t)
	root := folder(t, home, "work")
	shop := folder(t, root, "clients", "webshop")
	if err := a.SetRoot(root); err != nil {
		t.Fatal(err)
	}
	if err := git.Init(t.Context(), shop); err != nil {
		t.Fatal(err)
	}
	file := write(t, "hello", shop, "new.txt")
	if err := a.ChangeHere(wire.Change{Folder: shop, What: wire.Local, To: wire.Yes}); err != nil {
		t.Fatal(err)
	}
	rules := rights.Clone(a.Config().Folders)
	a.works.change("s1", func(w *work) { *w = work{Folder: shop, Account: "c", Place: wire.Sandbox} })
	a.works.change("s2", func(w *work) { *w = work{Folder: root, Account: "c", Place: wire.Direct} })

	clients := filepath.Dir(shop)
	x := a.Contents(t.Context(), clients)
	if x.Why != "" || x.Files < 2 || x.Rules != 1 || !slices.Equal(x.Sessions, []string{"s1"}) || x.Loose || x.More {
		t.Errorf("%+v", x)
	}
	if len(x.Unsafe) != 1 || x.Unsafe[0].Path != shop || x.Unsafe[0].Unsaved != (git.Unsaved{Changed: 1, Commits: 1, Alone: true}) {
		t.Errorf("work that is only here: %+v", x.Unsafe)
	}

	if err := a.DeleteFolder(t.Context(), clients, []string{"s1", "s2", "unknown"}); err != nil {
		t.Fatal(err)
	}
	if there(clients) || rights.Find(a.Config().Folders, shop) != nil {
		t.Error("the folder or its rules are still there")
	}
	gone := a.DeletedFolders()
	if len(gone) != 1 || !slices.Equal(gone[0].Sessions, []string{"s1"}) {
		t.Fatalf("%+v", gone)
	}
	// Nobody reads what was deleted, and the work folder is not suddenly one
	// that holds sign-ins.
	old := filepath.Join(gone[0].Dir, "clients", "webshop", "new.txt")
	if !there(old) {
		t.Fatal("it is really gone")
	}
	if a.mayRead(a.works.get("s2"), old) || !a.mayRead(a.works.get("s2"), filepath.Join(root, "other.txt")) {
		t.Error("an agent may read a deleted folder, or not what is next to it")
	}
	if _, err := a.linkable(filepath.Dir(old)); err == nil {
		t.Error("a deleted folder can be linked")
	}
	if a.wide(root) {
		t.Error("the work folder counts as one with sign-ins")
	}

	folder(t, clients)
	if _, err := a.PutBack(gone[0].ID); err == nil || !there(old) {
		t.Error("it was put back over something else")
	}
	os.Remove(clients)
	if _, err := a.PutBack(gone[0].ID); err != nil {
		t.Fatal(err)
	}
	if !there(file) || !rights.Same(rules, a.Config().Folders) || len(a.Config().Deleted) != 0 || there(gone[0].Dir) {
		t.Errorf("not as it was: %+v", a.Config())
	}
	if h := a.History(2); !strings.Contains(h[0].Text[0], "put back") || !strings.Contains(h[1].Text[0], "deleted") {
		t.Errorf("history: %+v", h)
	}
}

func TestRemoveADeletedFolder(t *testing.T) {
	a, home := newApp(t)
	loose, other := folder(t, home, "code", "loose"), folder(t, home, "code", "other")
	keep := write(t, "keep", other, "keep.txt")
	os.Symlink(other, filepath.Join(loose, "link"))
	a.LinkFolder(loose)
	if x := a.Contents(t.Context(), loose); !x.Loose || x.Why != "" {
		t.Errorf("%+v", x)
	}
	if err := a.DeleteFolder(t.Context(), loose, nil); err != nil {
		t.Fatal(err)
	}
	x := a.DeletedFolders()[0]
	if filepath.Dir(filepath.Dir(x.Dir)) != filepath.Join(home, "code") || len(a.Config().Folders) != 0 {
		t.Errorf("%+v", x)
	}
	if err := a.RemoveDeleted(x.ID); err != nil {
		t.Fatal(err)
	}
	if there(filepath.Dir(x.Dir)) || !there(keep) || len(a.DeletedFolders()) != 0 {
		t.Error("too much or too little was removed")
	}
}

func TestWhatCannotBeDeleted(t *testing.T) {
	a, home := newApp(t)
	root := folder(t, home, "work")
	folder(t, root, "x")
	folder(t, home, ".ssh")
	a.LinkFolder(home)
	a.SetRoot(root)
	bad := []string{root, home, filepath.Dir(root), "/", filepath.Join(root, "nothing"), filepath.Join(root, ".git"), folder(t, home, ".ssh"), folder(t, root, git.Dir, "skills")}
	if link := filepath.Join(root, "link"); os.Symlink(filepath.Join(root, "x"), link) == nil {
		bad = append(bad, link)
	}
	for _, p := range bad {
		if a.DeleteFolder(t.Context(), p, nil) == nil {
			t.Errorf("%s was deleted", p)
		}
		if a.Contents(t.Context(), p).Why == "" {
			t.Errorf("%s: the window offers to delete it", p)
		}
	}
}

func TestDeletingACloneUnlinksItsRepository(t *testing.T) {
	a, home := newApp(t)
	root := folder(t, home, "work")
	a.SetRoot(root)
	clone := folder(t, root, "webshop")
	sh(t, clone, "init", "--quiet")
	sh(t, clone, "remote", "add", "origin", "https://github.com/example/webshop.git")
	if err := a.ChangeHere(wire.Change{Folder: root, What: wire.Repo, Repo: "example/webshop", To: wire.Yes}); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteFolder(t.Context(), clone, nil); err != nil {
		t.Fatal(err)
	}
	if len(a.Config().Folders[0].Repos) != 0 {
		t.Error("it is still linked, so it would come back")
	}
	if _, err := a.PutBack(a.DeletedFolders()[0].ID); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(a.Config().Folders[0].Repos, []string{"example/webshop"}) || !there(clone) {
		t.Error("the repository did not come back")
	}
}

func TestOnlyOnThisComputer(t *testing.T) {
	a, dir, run := direct(t)
	sub := folder(t, dir, "deeper")
	for _, x := range []string{wire.Run, wire.Push} {
		if err := a.Change("me", true, false, wire.Change{Folder: dir, Account: "o", What: x, To: wire.Yes}); err != nil {
			t.Fatal(err)
		}
	}
	w := a.works.get("s")
	if a.mayPush(w) != wire.Yes || !mayMerge(a.Config().Folders, w, dir, "example/webshop", wire.Asks) {
		t.Fatal("the test proves nothing")
	}
	if err := a.Change("phone", false, false, wire.Change{Folder: dir, What: wire.Local, To: wire.Yes}); err != nil {
		t.Fatal(err)
	}
	if a.mayPush(w) != wire.No || mayMerge(a.Config().Folders, w, dir, "example/webshop", wire.Asks) {
		t.Error("it can still go to GitHub")
	}
	w.Folder = sub
	if a.mayPush(w) != wire.No {
		t.Error("a folder in it can still push")
	}
	for _, c := range []string{"git push", "git -C . push origin HEAD", "cd x && git push", "gh pr create --fill", "gh api repos/a/b", "/usr/bin/gh pr view 1", "gh.exe pr merge 3", "(gh repo view)", `"gh" pr list`} {
		if got := run(c); got != wire.No {
			t.Errorf("%s: %s", c, got)
		}
	}
	for _, c := range []string{"git commit -m x", "git worktree list", "git fetch", "go test ./...", "echo high 5"} {
		if got := run(c); got == wire.No {
			t.Errorf("%s is refused", c)
		}
	}
	// Nothing that was approved before gets around it.
	a.Change("me", true, false, always(dir, "run git push", wire.Yes))
	if got := run("git push"); got != wire.No {
		t.Errorf("approved for good: %s", got)
	}
	if err := a.Change("me", true, false, onward(dir)...); err != nil {
		t.Fatal(err)
	}
	if run("git push") != wire.No || run("gh pr create --fill") != wire.No || run("git commit -m x") != wire.Yes {
		t.Error("auto mode gets around it, or does not work")
	}
	if err := a.Change("phone", false, false, wire.Change{Folder: dir, What: wire.Local, To: wire.No}); err != errWider {
		t.Errorf("from a phone it goes to GitHub again: %v", err)
	}
	if err := a.Change("me", true, false, wire.Change{Folder: dir, What: wire.Repo, Repo: "example/webshop", To: wire.Yes}); err == nil {
		t.Error("a repository was linked to a folder that stays here")
	}
}

// One that was open for a repository in an unlinked folder comes back closed. That is
// so too if it was deleted by a version that kept it open.
func TestAnOpenFolderComesBackClosed(t *testing.T) {
	for _, off := range []bool{false, true} {
		x := newLone(t)
		if err := x.a.DeleteFolder(t.Context(), x.shop, nil); err != nil {
			t.Fatal(err)
		}
		if x.rules() != nil || there(x.shop) {
			t.Fatalf("%+v", x.rules())
		}
		x.refuses("deleted", false)
		if f := x.a.Config().Deleted[0].Rules[0]; !f.Local || f.OnlyFor != "me/shop" {
			t.Errorf("what is kept of it is open: %+v", f)
		}
		if off {
			x.a.keep(func(c *Config) { c.Deleted[0].Rules[0].Local = false })
			x.restart(func() {})
		}
		if _, err := x.a.PutBack(x.a.DeletedFolders()[0].ID); err != nil {
			t.Fatal(err)
		}
		if f := x.rules(); f == nil || !f.Local || f.OnlyFor != "me/shop" {
			t.Errorf("%+v", f)
		}
		x.refuses("put back", false)
	}
}

func TestOneRepositoryStaysHere(t *testing.T) {
	a, home := newApp(t)
	root := folder(t, home, "work")
	a.SetRoot(root)
	clones := []string{folder(t, root, "one"), folder(t, root, "two")}
	for _, x := range []string{wire.Write, wire.Push} {
		a.ChangeHere(wire.Change{Folder: root, Account: "o", What: x, To: wire.Yes})
	}
	for i, c := range clones {
		sh(t, c, "init", "--quiet")
		sh(t, c, "remote", "add", "origin", "https://github.com/example/"+filepath.Base(clones[i])+".git")
		if err := a.ChangeHere(wire.Change{Folder: root, What: wire.Repo, Repo: "example/" + filepath.Base(c), To: wire.Yes}); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.ChangeHere(wire.Change{Folder: clones[0], What: wire.Local, To: wire.Yes}); err != nil {
		t.Fatal(err)
	}
	w := work{Folder: root, Account: "o", Place: wire.Sandbox, Copies: []repoCopy{{Repo: "example/one", Clone: clones[0]}, {Repo: "example/two", Clone: clones[1]}}}
	if a.mayPushCopy(w, w.Copies[0]) != wire.No || a.mayPushCopy(w, w.Copies[1]) != wire.Yes {
		t.Error("the choice is not per repository")
	}
	if list := a.Config().Folders; mayMerge(list, w, root, "example/one", wire.Asks) || !mayMerge(list, w, root, "example/two", wire.Asks) {
		t.Error("merging does not go by it")
	}
	w.Copies[0].Branches, w.Copies[1].Branches = []string{"b"}, []string{"b"}
	w.Copies[0].Repos, w.Copies[1].Repos = []string{"example/one"}, []string{"example/two"}
	a.works.change("s", func(x *work) { *x = w })
	if r := a.refsOf("s"); len(r) != 1 || r[0].Repo != "example/two" {
		t.Errorf("asked GitHub about %+v", r)
	}
}

// Linking a repository in the window also links the folder that was unlinked, all
// at once: if the repository cannot be linked, nothing changes.
func TestLinkingToAnUnlinkedFolder(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop")
	root := folder(t, home, "work")
	a.SetRoot(root)
	let(t, a, wire.Change{Folder: root, What: wire.Local, To: wire.Yes})
	plan := folder(t, root, "plan")
	write(t, "x", folder(t, plan, "shop"), "x")
	if a.ChangeHere(link(plan, "me/shop", wire.Yes)) == nil || !rights.Local(a.Config().Folders, plan) {
		t.Error("half of it went through")
	}
	if err := os.RemoveAll(filepath.Join(plan, "shop")); err != nil {
		t.Fatal(err)
	}
	if err := a.ChangeHere(link(plan, "me/shop", wire.Yes)); err != nil {
		t.Fatal(err)
	}
	if list := a.Config().Folders; rights.Local(list, plan) || !rights.Local(list, root) || len(rights.Find(list, plan).Repos) != 1 {
		t.Errorf("%+v", list)
	}
	let(t, a, wire.Change{Folder: plan, What: wire.Local, To: wire.Yes})
	if a.ChangeHere(link(plan, "me/site", wire.Yes)) == nil {
		t.Error("one that had a repository is linked again by linking another one")
	}
}

func TestAFolderThatStaysHereBegins(t *testing.T) {
	a, home := newApp(t)
	root := folder(t, home, "work")
	a.SetRoot(root)
	path := folder(t, root, "diary")
	if err := a.BeginGit(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	if ready, _ := git.Ready(t.Context(), path); !ready || !rights.Local(a.Config().Folders, path) || rights.Local(a.Config().Folders, root) {
		t.Error("no git, or not only on this computer")
	}
	x, err := a.About(t.Context(), path, false)
	if err != nil || !x.Git || a.BeginGit(t.Context(), path) == nil {
		t.Errorf("%+v %v", x, err)
	}
	full := folder(t, root, "full")
	write(t, "x", full, "x")
	if a.BeginGit(t.Context(), full) == nil {
		t.Error("began git in a folder with files")
	}
}

func TestTheWindowDeletesAFolder(t *testing.T) {
	a, home := newApp(t)
	root := folder(t, home, "work")
	a.SetRoot(root)
	h := a.Window(Desktop{})
	call := func(method, path, body string) string {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		if w.Code >= 300 {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	diary := folder(t, root, "diary")
	in, _ := json.Marshal(map[string]string{"path": diary})
	call("POST", "/app/folder/git", string(in))
	if x := call("GET", "/app/folder?path="+url.QueryEscape(diary), ""); !strings.Contains(x, `"git":true`) {
		t.Error(x)
	}
	if x := call("GET", "/app/folder/contents?path="+url.QueryEscape(diary), ""); !strings.Contains(x, `"commits":1,"alone":true`) || !strings.Contains(x, `"files":`) {
		t.Error(x)
	}
	q, _ := json.Marshal(map[string]any{"path": diary, "sessions": []string{}})
	call("POST", "/app/folder/delete", string(q))
	var list []Deleted
	json.Unmarshal([]byte(call("GET", "/app/deleted", "")), &list)
	if len(list) != 1 || there(diary) {
		t.Fatalf("%+v", list)
	}
	call("POST", "/app/deleted/"+list[0].ID, "")
	if !there(diary) || !rights.Local(a.Config().Folders, diary) {
		t.Error("it did not come back as it was")
	}
	call("POST", "/app/folder/delete", string(q))
	json.Unmarshal([]byte(call("GET", "/app/deleted", "")), &list)
	call("DELETE", "/app/deleted/"+list[0].ID, "")
	if call("GET", "/app/deleted", "") != "[]\n" {
		t.Error("it is still listed")
	}
}

// Git is asked in steps where the copies are and to forget those that are gone. A person can
// delete a folder or put it back just between those. Here that begins each time right after the
// answer, and git goes on once the folder went, or has to wait.
func TestAFolderMovesWhileGitForgets(t *testing.T) {
	const branch = "workmate/deep-one"
	for _, c := range []struct {
		name string
		back bool // the folder is put back then, and else it is deleted
		do   func(ctx context.Context, clone, dir, gone string, known func() git.Known) error
	}{
		{"deleted, and another session gets a copy", false, func(ctx context.Context, clone, dir, gone string, known func() git.Known) error {
			_, err := git.Worktree(ctx, clone, filepath.Join(filepath.Dir(clone), git.Dir, "next", filepath.Base(clone)), "workmate/next", known)
			return err
		}},
		{"deleted, and the copy of another session goes", false, func(ctx context.Context, clone, dir, gone string, known func() git.Known) error {
			return git.Remove(ctx, clone, gone, "workmate/gone-one", known)
		}},
		{"put back, and its session wants its copy", true, func(ctx context.Context, clone, dir, gone string, known func() git.Known) error {
			if _, err := git.Worktree(ctx, clone, dir, branch, known); err == nil {
				return errors.New("it got a new copy")
			}
			return nil
		}},
		{"put back, and its session goes", true, func(ctx context.Context, clone, dir, gone string, known func() git.Known) error {
			if err := git.Remove(ctx, clone, dir, branch, known); err == nil {
				return errors.New("the copy is removed")
			}
			return nil
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, home := newApp(t)
			repos := []string{"me/shop", "me/site"} // both have a copy in the folder
			withGitHub(t, a, home, repos...)
			group := folder(t, home, "group")
			deep := folder(t, group, "deep")
			ok(t, a.LinkFolder(group))
			let(t, a, link(group, repos[0], wire.Yes), link(group, repos[1], wire.Yes), wire.Change{Folder: group, What: wire.Direct, To: wire.Yes})
			a.getRepos(t.Context())
			place := func(session, folder string) string {
				t.Helper()
				a.works.change(session, func(w *work) { w.Folder, w.Account, w.Place = folder, "o", wire.Direct })
				dir, err := a.place(t.Context(), wire.Command{Session: session, Folder: folder, Account: "o", Place: wire.Direct})
				ok(t, err)
				return dir
			}
			top, gone := place("deep-one1", deep), place("gone-one1", group)
			ok(t, os.RemoveAll(gone)) // by hand
			holds := func(dir string) string {
				t.Helper()
				out := gitIn(t, dir, "log", "--format=%H %s") + "\n" + gitIn(t, dir, "status", "--porcelain", "--branch") + "\n" + gitIn(t, dir, "ls-files", "--stage")
				for _, name := range []string{"is.txt", "commit.txt", "staged.txt", "new.txt"} {
					b, err := os.ReadFile(filepath.Join(dir, name))
					ok(t, err)
					out += "\n" + name + ": " + string(b)
				}
				return out
			}
			was := map[string]string{}
			for _, name := range []string{"shop", "site"} {
				dir := filepath.Join(top, name)
				write(t, "in a commit", dir, "commit.txt")
				gitIn(t, dir, "add", ".")
				gitIn(t, dir, "commit", "-q", "-m", "only here")
				write(t, "staged", dir, "staged.txt")
				gitIn(t, dir, "add", ".")
				write(t, "changed", dir, "is.txt")
				write(t, "new", dir, "new.txt")
				was[dir] = holds(dir)
			}
			putBack := func() error { _, err := a.PutBack(a.DeletedFolders()[0].ID); return err }
			moves := func() error { return a.DeleteFolder(context.Background(), deep, nil) } // the test can end first
			for _, name := range []string{"shop", "site"} {
				if c.back {
					ok(t, a.DeleteFolder(t.Context(), deep, nil))
					moves = putBack
				}
				clone, done := filepath.Join(group, name), make(chan error, 1)
				var once sync.Once
				known := func() git.Known {
					out := a.copiesOf(clone)()
					once.Do(func() {
						go func() { done <- moves() }()
						for until := time.Now().Add(time.Second); there(deep) != c.back && time.Now().Before(until); {
							time.Sleep(5 * time.Millisecond)
						}
					})
					return out
				}
				if err := c.do(t.Context(), clone, filepath.Join(top, name), filepath.Join(gone, name), known); err != nil {
					t.Errorf("%s: %v", name, err)
				}
				select {
				case err := <-done:
					ok(t, err)
				case <-time.After(30 * time.Second):
					t.Fatal("the folder never moves")
				}
				if !c.back {
					place("other-"+name, group) // one more that lets git clean up
					ok(t, putBack())
				}
			}
			for dir, was := range was {
				if now := holds(dir); now != was {
					t.Errorf("%s holds\n%s\nand it was\n%s", filepath.Base(dir), now, was)
				}
			}
		})
	}
}

// Git can be at work on a copy for minutes. Who deletes a folder or puts one back then hears that
// soon, and nothing changed. Meanwhile a right can still be taken away.
func TestAFolderDoesNotWaitForGitWithoutEnd(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop")
	group, notes, old := folder(t, home, "group"), folder(t, home, "notes"), folder(t, home, "old")
	for _, dir := range []string{group, notes, old} {
		ok(t, a.LinkFolder(dir))
	}
	let(t, a, link(group, "me/shop", wire.Yes), wire.Change{Folder: group, What: wire.Direct, To: wire.Yes})
	let(t, a, all(notes, "o")...)
	a.getRepos(t.Context())
	write(t, "here", notes, "a.txt")
	ok(t, a.DeleteFolder(t.Context(), old, nil))
	bin := a.DeletedFolders()[0]
	clone := filepath.Join(group, "shop")
	asks, goes, slow := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, err := git.Worktree(t.Context(), clone, filepath.Join(group, git.Dir, "slow"), "workmate/slow", func() git.Known { close(asks); <-goes; return a.copiesOf(clone)() })
		slow <- err
	}()
	<-asks
	soon := func(what string, f func() error) {
		t.Helper()
		was, done := asText(a.Config().Folders, ""), make(chan error, 1)
		go func() { done <- f() }()
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "try it again") {
				t.Errorf("%s: %v", what, err)
			}
			if now := asText(a.Config().Folders, ""); now != was || !there(filepath.Join(notes, "a.txt")) || len(a.Config().Deleted) != 1 || there(old) {
				t.Errorf("%s: something changed:\n%s\nwas\n%s", what, now, was)
			}
		case <-time.After(20 * time.Second):
			t.Errorf("%s waits without an end", what)
		}
	}
	soon("deleting", func() error { return a.DeleteFolder(context.Background(), notes, nil) })
	soon("putting back", func() error { _, err := a.PutBack(bin.ID); return err })
	if left, _ := filepath.Glob(filepath.Join(home, git.Dir+"-deleted", "*")); len(left) != 1 {
		t.Errorf("a place for the folder stays: %q", left)
	}
	// One that tries holds the setup for some seconds, and then the right goes.
	tries, narrows := make(chan error, 1), make(chan error, 1)
	go func() { tries <- a.DeleteFolder(context.Background(), notes, nil) }()
	go func() {
		narrows <- a.ChangeHere(wire.Change{Folder: notes, Account: "o", What: wire.Push, To: wire.No})
	}()
	select {
	case err := <-narrows:
		ok(t, err)
	case <-time.After(20 * time.Second):
		t.Error("a right that is taken away waits without an end")
	}
	close(goes)
	ok(t, <-slow)
	<-tries
	if there(notes) {
		ok(t, a.DeleteFolder(t.Context(), notes, nil))
	}
	_, err := a.PutBack(bin.ID)
	ok(t, err)
	if there(notes) || !there(old) {
		t.Error("after it, it is not as usual")
	}
}
