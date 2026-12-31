package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/wire"
)

// allIn gives what is in a folder, with the folders in it.
func allIn(t *testing.T, dir string) (list []string) {
	t.Helper()
	if err := filepath.WalkDir(dir, func(at string, _ os.DirEntry, err error) error {
		if at != dir {
			rel, _ := filepath.Rel(dir, at)
			list = append(list, filepath.ToSlash(rel))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return list
}

// waysIn gives the folders in a work folder that Workmate makes itself, from the outside in.
func waysIn(t *testing.T, folder string) map[string]string {
	t.Helper()
	dir, err := takenAt(folder, addedTo)
	if err != nil {
		t.Fatal(err)
	}
	return waysOf(filepath.Dir(filepath.Dir(dir)))
}

// waysOf is waysIn for the real path of a folder. It looks at nothing.
func waysOf(folder string) map[string]string {
	short, _ := ownBranch(addedTo)
	dir := filepath.Join(folder, ".workmate", short+sharedExt)
	return map[string]string{"of Workmate": filepath.Dir(dir), "of the session": dir, "of one file": filepath.Join(dir, addedID)}
}

func realOf(t *testing.T, dir string) string {
	t.Helper()
	real, err := baseOf(dir)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

// A file only comes in the folder itself, and never where a link in its place leads to. Also no
// folder is made there.
func TestAFileComesInItsOwnFolder(t *testing.T) {
	for kind, leads := range links() {
		for _, which := range []string{"of Workmate", "of the session", "of one file"} {
			t.Run(kind+" "+which, func(t *testing.T) {
				a, folder, other := serving(t, "hello"), t.TempDir(), t.TempDir()
				at := waysIn(t, folder)[which]
				if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
					t.Fatal(err)
				}
				leads(t, other, at)
				if got, _, err := a.bringAdded(t.Context(), withAdded(folder, wire.File{ID: addedID, Name: "x.txt", Size: 5}), nil); err == nil {
					t.Errorf("it came in %+v", got)
				}
				if which != "of one file" {
					dir, _ := takenAt(folder, addedTo)
					if err := keepAt(filepath.Dir(filepath.Dir(dir)), dir, "x.txt", strings.NewReader("hello")); err == nil {
						t.Error("a shared file came there")
					}
				}
				if list := allIn(t, other); len(list) > 0 {
					t.Errorf("the other folder has %q", list)
				}
			})
		}
	}
}

// What goes with a session, or after a crash, is only what is in the folder itself.
func TestNothingGoesFromAnotherFolder(t *testing.T) {
	for kind, leads := range links() {
		for _, which := range []string{"of Workmate", "of the session", "of one file"} {
			t.Run(kind+" "+which, func(t *testing.T) {
				a, folder, other := serving(t, "hello"), t.TempDir(), t.TempDir()
				ways := waysIn(t, folder)
				at := ways[which]
				if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
					t.Fatal(err)
				}
				rel, _ := filepath.Rel(at, ways["of one file"])
				putFile(t, filepath.Join(other, rel, ".new-1"))
				putFile(t, filepath.Join(other, rel, "whole.bin"))
				was := allIn(t, other)
				leads(t, other, at)
				base := filepath.Dir(ways["of Workmate"])
				a.dropHalf(base, ways["of one file"])
				if now := allIn(t, other); !slices.Equal(now, was) {
					t.Errorf("after a crash the other folder has %q, and had %q", now, was)
				}
				a.dropAdded(t.Context(), addedTo, work{Folder: folder, Place: wire.Direct, Added: []string{addedID}})
				if now := allIn(t, other); !slices.Equal(now, was) {
					t.Errorf("after the session the other folder has %q, and had %q", now, was)
				}
				isThere(t, which != "of one file", at) // that one is of the session, so the link goes
			})
		}
	}
}

// In the folder of the app, a link in the place of files on their way goes itself, and what it
// leads to stays.
func TestALinkInTheFolderOfTheAppGoesItself(t *testing.T) {
	for kind, leads := range links() {
		for how, clears := range map[string]func(*App){"at the start": (*App).dropHalves, "later": (*App).sweepAdded} {
			t.Run(kind+" "+how, func(t *testing.T) {
				a, other := serving(t, "hello"), t.TempDir()
				putFile(t, filepath.Join(other, "whole.txt"))
				putFile(t, filepath.Join(other, "one", ".new-1"))
				putFile(t, filepath.Join(other, "one", "whole.bin"))
				folder(t, other, "empty")
				was := allIn(t, other)
				link, in := filepath.Join(a.opt.Dir, "added-1"), filepath.Join(a.opt.Dir, "added-2", "one")
				leads(t, other, link)
				leads(t, other, folder(t, a.opt.Dir, "added-2")+string(filepath.Separator)+"one")
				old := time.Now().Add(-2 * time.Hour)
				os.Chtimes(filepath.Join(a.opt.Dir, "added-2"), old, old)
				clears(a)
				if now := allIn(t, other); !slices.Equal(now, was) {
					t.Errorf("the other folder has %q, and had %q", now, was)
				}
				isThere(t, false, in)
				isThere(t, how == "later", link) // that leaves what is new
			})
		}
	}
}

// A person can have the work folder, or that of the settings, behind a link. All goes on there.
func TestFilesInAFolderBehindALink(t *testing.T) {
	for kind, leads := range links() {
		for _, deeper := range []bool{false, true} {
			t.Run(kind+map[bool]string{true: " further up"}[deeper], func(t *testing.T) {
				place := func() string {
					real, link := t.TempDir(), filepath.Join(t.TempDir(), "link")
					leads(t, real, link)
					if deeper {
						return folder(t, link, "in it")
					}
					return link
				}
				a, work1 := serving(t, "hello"), place()
				a.opt.Dir = place()
				got, _, err := a.bringAdded(t.Context(), withAdded(work1, wire.File{ID: addedID, Name: "x.txt", Size: 5}), nil)
				if err != nil {
					t.Fatal(err)
				}
				if b, err := os.ReadFile(filepath.Join(work1, ".workmate", filepath.Base(filepath.Dir(filepath.Dir(got[0].Path))), addedID, "x.txt")); err != nil || string(b) != "hello" {
					t.Errorf("it is %q: %v", b, err)
				}
				base, err := baseOf(a.opt.Dir)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := a.fetchAdded(t.Context(), addedTo, base, folder(t, base, "added-1"), wire.File{ID: addedID, Name: "x.txt", Size: 5}); err != nil {
					t.Errorf("on its way to a sandbox: %v", err)
				}

				// After a crash.
				half := putFile(t, filepath.Join(filepath.Dir(got[0].Path), ".new-1"))
				own := putFile(t, filepath.Join(a.opt.Dir, "added-2", addedID, ".new-1"))
				a.works.change(addedTo, func(w *work) { w.Folder, w.Place, w.Added = work1, wire.Direct, []string{addedID} })
				a.dropHalves()
				eventually(t, "the half file goes", func() bool { _, err := os.Lstat(half); return err != nil })
				isThere(t, false, own, filepath.Join(a.opt.Dir, "added-2"))
				isThere(t, true, got[0].Path, filepath.Join(a.opt.Dir, "added-1", addedID, "x.txt"))
				old := time.Now().Add(-2 * time.Hour)
				os.Chtimes(filepath.Join(a.opt.Dir, "added-1"), old, old)
				a.sweepAdded()
				isThere(t, false, filepath.Join(a.opt.Dir, "added-1"))

				if err := a.dropAdded(t.Context(), addedTo, a.works.get(addedTo)); err != nil {
					t.Error(err)
				}
				isThere(t, false, got[0].Path)
				isThere(t, true, work1)
			})
		}
	}
}

// All stays in the folder itself, also if a link gets its name between the look and the act. Each
// has much to do here, so that this can happen in the middle of it.
func TestAFolderThatBecomesALinkMeanwhile(t *testing.T) {
	short, _ := ownBranch(addedTo)
	short += sharedExt
	many := []string{}
	for i := range 300 {
		many = append(many, fmt.Sprintf("file%012d", i))
	}
	deep := filepath.Join(slices.Repeat([]string{"a"}, 40)...)
	each := func(name string) func(t *testing.T, mark string) {
		return func(t *testing.T, mark string) {
			for _, id := range many {
				putFile(t, filepath.Join(mark, short, fmt.Sprintf(name, id)))
			}
		}
	}
	for kind, leads := range links() {
		for what, c := range map[string]struct {
			own, there func(t *testing.T, mark string) // what is in the folder, and where the link leads to
			does       func(a *App, folder string)
			begun      string // this is made or gone by then
		}{
			"a file comes in": {
				func(*testing.T, string) {}, func(t *testing.T, mark string) { folder(t, mark, deep) },
				func(_ *App, in string) {
					keepAt(in, filepath.Join(in, ".workmate", deep), "x.txt", strings.NewReader("hello"))
				},
				filepath.Join("a", "a"),
			},
			"half a file goes": {
				each(addedID + "/.new-%s"), each(addedID + "/.new-%s"),
				func(a *App, in string) { a.dropHalf(in, filepath.Join(in, ".workmate", short, addedID)) },
				filepath.Join(short, addedID, ".new-"+many[0]),
			},
			"the files of a session go": {
				each("%s/x.txt"), each("%s/x.txt"),
				func(a *App, in string) {
					a.dropAdded(context.Background(), addedTo, work{Folder: in, Place: wire.Direct, Added: many})
				},
				filepath.Join(short, many[0]),
			},
			"a session goes": {each("%s/x.txt"), each("%s/x.txt"), func(_ *App, in string) { dropGiven(in, addedTo) }, ""},
		} {
			t.Run(kind+" "+what, func(t *testing.T) {
				a, in, other := serving(t, "hello"), realOf(t, t.TempDir()), t.TempDir()
				c.there(t, other)
				was := allIn(t, other)
				mark, link := filepath.Join(in, ".workmate"), filepath.Join(in, "link")
				leads(t, other, link)
				is := func(at string) bool { _, err := os.Lstat(at); return err == nil }
				// Windows gives no folder another name while something in it is open. It is asked again
				// at once, to be there in the middle.
				goes := func(from, to string) {
					var err error
					for end := time.Now().Add(inTime); time.Now().Before(end); runtime.Gosched() {
						if err = os.Rename(from, to); err == nil {
							return
						}
					}
					t.Fatal(err)
				}
				for n := range 4 {
					folder(t, mark)
					c.own(t, mark)
					sign := filepath.Join(mark, c.begun)
					before, done := is(sign), make(chan bool)
					go func() { defer close(done); c.does(a, in) }()
					if c.begun == "" {
						time.Sleep(time.Duration(n) * 2 * time.Millisecond)
					}
					for over := false; !over && c.begun != "" && is(sign) == before; {
						select {
						case <-done:
							over = true
						default:
						}
					}
					goes(mark, filepath.Join(in, fmt.Sprint("away", n)))
					goes(link, mark)
					<-done
					if now := allIn(t, other); !slices.Equal(now, was) {
						t.Fatalf("the other folder has %d things, and had %d", len(now), len(was))
					}
					goes(mark, link)
				}
			})
		}
	}
}

// Deleting a session in a linked folder leaves what is behind a link, also what has its name.
func TestDeletingASessionFollowsNoLink(t *testing.T) {
	name, branch := ownBranch(addedTo)
	for kind, leads := range links() {
		for _, which := range []string{"of Workmate", "of the session"} {
			t.Run(kind+" "+which, func(t *testing.T) {
				a, repo, other := serving(t, "hello"), repository(t), t.TempDir()
				a.LinkFolder(repo)
				at := waysIn(t, repo)[which]
				if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
					t.Fatal(err)
				}
				if which == "of Workmate" {
					putFile(t, filepath.Join(other, name+sharedExt, addedID, "x.txt"))
					// As if it were the copy of the session, to git too.
					gitIn(t, repo, "worktree", "add", "-q", "-b", branch, filepath.Join(other, name))
				} else {
					putFile(t, filepath.Join(other, addedID, "x.txt"))
				}
				was := allIn(t, other)
				leads(t, other, at)
				a.works.change(addedTo, func(w *work) {
					w.Folder, w.Dir, w.Place, w.Added = repo, filepath.Join(repo, ".workmate", name), wire.Direct, []string{addedID}
				})
				a.forget(t.Context(), wire.Command{Type: wire.Forget, Session: addedTo, ID: "f"})
				a.works.pending.Wait()
				if now := allIn(t, other); !slices.Equal(now, was) {
					t.Errorf("the other folder has %q, and had %q", now, was)
				}
			})
		}
	}
}

// Deleting a session works as ever in a folder that is itself behind a link.
func TestDeletingASessionBehindALink(t *testing.T) {
	name, _ := ownBranch(addedTo)
	for kind, leads := range links() {
		t.Run(kind, func(t *testing.T) {
			a, real, link := serving(t, "hello"), repository(t), filepath.Join(t.TempDir(), "link")
			leads(t, real, link)
			a.keep(func(c *Config) { c.Folders = append(c.Folders, wire.Folder{Path: link}) })
			dir, err := a.place(t.Context(), wire.Command{Session: addedTo, Folder: link, Account: "c", Place: wire.Direct})
			if err != nil || dir != filepath.Join(link, ".workmate", name) {
				t.Fatal(dir, err)
			}
			a.works.change(addedTo, func(w *work) { w.Folder, w.Place, w.Added = link, wire.Direct, []string{addedID} })
			got, _, err := a.bringAdded(t.Context(), withAdded(link, wire.File{ID: addedID, Name: "x.txt", Size: 5}), nil)
			if err != nil {
				t.Fatal(err)
			}
			isThere(t, true, got[0].Path, dir)
			a.forget(t.Context(), wire.Command{Type: wire.Forget, Session: addedTo, ID: "f"})
			a.works.pending.Wait()
			isThere(t, false, filepath.Dir(filepath.Dir(got[0].Path)), dir)
			isThere(t, true, filepath.Join(real, ".git"))
		})
	}
}

// Clearing up one session leaves what git knows of another one, also while the folder with
// their copies is away.
func TestDeletingASessionLeavesTheCopyOfAnother(t *testing.T) {
	const second = "secondsession"
	ways := links()
	ways["nothing"] = nil
	for kind, leads := range ways {
		t.Run(kind+" in its place", func(t *testing.T) {
			a, repo, other := serving(t, "hello"), repository(t), t.TempDir()
			a.LinkFolder(repo)
			at := map[string]string{}
			for _, session := range []string{addedTo, second} {
				a.works.change(session, func(w *work) { w.Folder, w.Place = repo, wire.Direct })
				dir, err := a.place(t.Context(), wire.Command{Session: session, Folder: repo, Account: "c", Place: wire.Direct})
				if err != nil {
					t.Fatal(err)
				}
				at[session] = dir
			}
			dir := at[second]
			gitIn(t, dir, "checkout", "-q", "--detach")
			gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "on no branch")
			putFile(t, filepath.Join(dir, "staged.txt"))
			gitIn(t, dir, "add", "staged.txt")
			holds := func() string {
				return gitIn(t, dir, "log", "--format=%H %s") + gitIn(t, dir, "status", "--porcelain") + gitIn(t, dir, "ls-files", "--stage")
			}
			was := holds()

			forget := func() {
				a.forget(t.Context(), wire.Command{Type: wire.Forget, Session: addedTo, ID: "f"})
				a.works.pending.Wait()
			}
			mark, moved := filepath.Join(repo, ".workmate"), filepath.Join(other, "moved")
			ok(t, os.Rename(mark, moved))
			if leads != nil {
				leads(t, moved, mark)
				forget()
				ok(t, os.Remove(mark))
			}
			forget() // as at the next start of the app, before the folder is back
			ok(t, os.Rename(moved, mark))
			if now := holds(); now != was {
				t.Errorf("the other copy holds\n%s\nand it was\n%s", now, was)
			}
		})
	}
}

// A deleted folder does not go where a link leads to, and nothing there is removed for good.
func TestDeletingAFolderFollowsNoLink(t *testing.T) {
	for kind, leads := range links() {
		for _, which := range []string{git.Dir, git.Dir + "/deleted", git.Beside} {
			t.Run(kind+" "+which, func(t *testing.T) {
				a, home := newApp(t)
				group := folder(t, home, "group")
				deep, at := folder(t, group, "deep"), filepath.Join(group, filepath.FromSlash(which))
				if which == git.Beside {
					deep, at = group, filepath.Join(home, which)
				}
				putFile(t, filepath.Join(deep, "is.txt"))
				ok(t, a.LinkFolder(group))
				ok(t, a.DeleteFolder(t.Context(), deep, nil))
				gone := a.DeletedFolders()
				if len(gone) != 1 {
					t.Fatalf("%+v", gone)
				}
				other := t.TempDir()
				ok(t, os.Rename(at, filepath.Join(other, "in")))
				leads(t, filepath.Join(other, "in"), at)
				was := allIn(t, other)
				if _, err := a.PutBack(gone[0].ID); !errors.Is(err, git.ErrLink) {
					t.Errorf("put back: %v", err)
				}
				isThere(t, false, deep)
				if err := a.RemoveDeleted(gone[0].ID); !errors.Is(err, git.ErrLink) {
					t.Errorf("removed for good: %v", err)
				}
				if which == git.Beside {
					ok(t, a.LinkFolder(folder(t, deep)))
				} else {
					folder(t, deep)
				}
				if err := a.DeleteFolder(t.Context(), deep, nil); !errors.Is(err, git.ErrLink) {
					t.Errorf("deleted: %v", err)
				}
				isThere(t, true, deep)
				if now := allIn(t, other); !slices.Equal(now, was) {
					t.Errorf("the other folder has %q, and had %q", now, was)
				}
			})
		}
	}
}

// Nor does a project that comes, or is thrown away.
func TestAProjectThatComesFollowsNoLink(t *testing.T) {
	for kind, leads := range links() {
		t.Run(kind, func(t *testing.T) {
			x, other := newComer(t), t.TempDir()
			fetched, made, left := x.wants(x.root, "shop"), x.newOne(x.root), x.newOne(x.root)
			left.Folder = filepath.Join(x.root, "left")
			x.m.refuse = 403 // so its folder is made, and can be thrown away
			x.fails("before the link", x.does(left), wire.TroubleRefused)
			for _, q := range []wire.Arriving{fetched, made, left} {
				for _, what := range []string{"clone", "ready", "new", "begin", "gone"} {
					if q.ID != left.ID || what != "gone" { // without it, the folder itself would go there
						putFile(t, filepath.Join(other, what+"-"+q.ID, "mine.txt"))
					}
				}
			}
			was, mark := allIn(t, other), filepath.Join(x.root, git.Dir)
			os.Remove(mark)
			leads(t, other, mark)
			for what, q := range map[string]wire.Arriving{"fetched": fetched, "made": made} {
				if got := x.does(q); got.Problem == nil {
					t.Errorf("%s: it came: %+v", what, got)
				}
				isThere(t, false, q.Folder)
			}
			if x.a.leaves(t.Context(), x.a.comes.get(left.ID)) {
				t.Error("it says that all is thrown away")
			}
			isThere(t, true, left.Folder)
			for _, q := range []wire.Arriving{fetched, left} {
				if x.a.sweep(arrival{ID: q.ID, Folder: q.Folder}) {
					t.Error("it says that all is swept")
				}
			}
			if now := allIn(t, other); !slices.Equal(now, was) {
				t.Errorf("the other folder has %q, and had %q", now, was)
			}
		})
	}
}
