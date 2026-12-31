package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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
	return map[string]string{"of Workmate": filepath.Dir(dir), "of the session": dir, "of one file": filepath.Join(dir, addedID)}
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
