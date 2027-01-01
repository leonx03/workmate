package git

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// links are the ways to let a folder lead to another one.
func links() map[string]func(t *testing.T, to, at string) {
	out := map[string]func(t *testing.T, to, at string){"symbolic link": func(t *testing.T, to, at string) {
		t.Helper()
		if err := os.Symlink(to, at); err != nil && runtime.GOOS == "windows" {
			t.Skip(err)
		} else if err != nil {
			t.Fatal(err)
		}
	}}
	if runtime.GOOS == "windows" {
		out["junction"] = func(t *testing.T, to, at string) {
			t.Helper()
			if text, err := exec.Command("cmd", "/c", "mklink", "/J", at, to).CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, text)
			}
		}
	}
	return out
}

func allIn(t *testing.T, dir string) (list []string) {
	t.Helper()
	if err := filepath.WalkDir(dir, func(at string, _ os.DirEntry, err error) error {
		list = append(list, at)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return list
}

// What Workmate makes in its own folder does not land where a link in the place of that leads to.
func TestNothingIsMadeBehindALink(t *testing.T) {
	const branch = "workmate/x"
	for kind, leads := range links() {
		for what, makes := range map[string]func(t *testing.T, r string) error{
			"a copy": func(t *testing.T, r string) error {
				_, err := Worktree(t.Context(), r, filepath.Join(r, Dir, "x"), branch, nil)
				return err
			},
			"a clone": func(t *testing.T, r string) error {
				return Clone(t.Context(), r, Aside(r, "x"), filepath.Join(t.TempDir(), "to"), "")
			},
			"a first commit": func(t *testing.T, _ string) error { return nil }, // below, in a folder without git
		} {
			for _, which := range []string{Dir, filepath.Join(Dir, "x")} {
				itself := which != Dir && what != "a copy" // that goes first, and never what it leads to
				t.Run(kind+" "+what+" "+filepath.ToSlash(which), func(t *testing.T) {
					r, other := repo(t), t.TempDir()
					if what == "a first commit" {
						r = t.TempDir()
						write(t, filepath.Join(r, "a.txt"), "x")
						g, err := Look(t.Context(), r, t.TempDir(), sorts)
						if err != nil {
							t.Fatal(err)
						}
						makes = func(t *testing.T, r string) error {
							_, _, err := Begin(t.Context(), r, Aside(r, "x"), g.Mark, []string{"a.txt"}, sorts)
							return err
						}
					}
					if err := os.MkdirAll(filepath.Dir(filepath.Join(r, which)), 0o755); err != nil {
						t.Fatal(err)
					}
					if which == Dir {
						write(t, filepath.Join(folder(t, other, "x"), "mine.txt"), "x")
						if what == "a copy" { // git makes none in a folder with something in it
							os.RemoveAll(filepath.Join(other, "x"))
						}
					} else if what != "a copy" {
						write(t, filepath.Join(other, "mine.txt"), "x")
					}
					was := allIn(t, other)
					leads(t, other, filepath.Join(r, which))
					if err := makes(t, r); (err == nil) != itself {
						t.Errorf("it was made: %v", err)
					} else if err != nil && (!errors.Is(err, ErrLink) || !strings.Contains(err.Error(), "First move all that is in it into a normal folder")) {
						t.Errorf("it does not say what to do: %v", err)
					}
					if now := allIn(t, other); !slices.Equal(now, was) {
						t.Errorf("the other folder has %q, and had %q", now, was)
					}
					if _, err := os.Lstat(filepath.Join(r, which)); (err != nil) != itself {
						t.Errorf("the link: %v", err)
					}
				})
			}
		}
	}
}

func folder(t *testing.T, parts ...string) string {
	t.Helper()
	dir := filepath.Join(parts...)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// A copy goes from its own folder only, also if what a link leads to says that it is that copy.
func TestNoCopyGoesBehindALink(t *testing.T) {
	const branch = "workmate/x"
	for kind, leads := range links() {
		for _, which := range []string{Dir, filepath.Join(Dir, "x")} {
			t.Run(kind+" "+filepath.ToSlash(which), func(t *testing.T) {
				r, other := repo(t), t.TempDir()
				dir := filepath.Join(r, Dir, "x")
				if _, err := Worktree(t.Context(), r, dir, branch, nil); err != nil {
					t.Fatal(err)
				}
				write(t, filepath.Join(r, ".git", "info", "exclude"), "mine.txt\n") // so it does not count as work
				at := filepath.Join(r, which)
				if err := os.Rename(at, filepath.Join(other, "in")); err != nil {
					t.Fatal(err)
				}
				rel, _ := filepath.Rel(at, dir)
				write(t, filepath.Join(other, "in", rel, "mine.txt"), "x")
				was := allIn(t, other)
				leads(t, filepath.Join(other, "in"), at)
				if err := Remove(t.Context(), r, dir, branch, nil); err == nil {
					t.Error("it says that the copy is gone")
				}
				if now := allIn(t, other); !slices.Equal(now, was) {
					t.Errorf("the other folder has %q, and had %q", now, was)
				}
				// Nor does mending write there.
				link := filepath.Join(other, "in", rel, ".git")
				write(t, link, "gitdir: "+filepath.ToSlash(filepath.Join(t.TempDir(), "worktrees", "x"))+"\n")
				before := must(os.ReadFile(link))
				Mend(t.Context(), r, nil, dir)
				if now := must(os.ReadFile(link)); string(now) != string(before) {
					t.Errorf("mending wrote %q", now)
				}
			})
		}
	}
}

// A copy goes, and what a link in it leads to stays.
func TestACopyGoesWithoutWhatItsLinksLeadTo(t *testing.T) {
	const branch = "workmate/x"
	for kind, leads := range links() {
		t.Run(kind, func(t *testing.T) {
			r, other := repo(t), t.TempDir()
			dir := filepath.Join(r, Dir, "x")
			if _, err := Worktree(t.Context(), r, dir, branch, nil, "packs"); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(folder(t, other, "deep"), "mine.txt"), "x")
			was := allIn(t, other)
			leads(t, other, filepath.Join(dir, "packs"))
			if err := Remove(t.Context(), r, dir, branch, nil); err != nil {
				t.Error(err)
			}
			if now := allIn(t, other); !slices.Equal(now, was) {
				t.Errorf("the other folder has %q, and had %q", now, was)
			}
			if _, err := os.Lstat(filepath.Join(dir, "a.txt")); err == nil {
				t.Error("the copy is still there")
			}
		})
	}
}

// A person can have the repository itself behind a link. Then all goes as ever.
func TestACopyOfARepositoryBehindALink(t *testing.T) {
	const branch = "workmate/x"
	for kind, leads := range links() {
		t.Run(kind, func(t *testing.T) {
			real, link := repo(t), filepath.Join(t.TempDir(), "link")
			leads(t, real, link)
			dir := filepath.Join(link, Dir, "x")
			if _, err := Worktree(t.Context(), link, dir, branch, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(real, Dir, "x", "a.txt")); err != nil {
				t.Error(err)
			}
			if err := Remove(t.Context(), link, dir, branch, nil); err != nil {
				t.Error(err)
			}
			if _, err := os.Lstat(dir); err == nil {
				t.Error("the copy is still there")
			}
			if err := Clone(t.Context(), real, Aside(link, "clone"), filepath.Join(link, "to"), ""); err != nil {
				t.Error(err)
			}
		})
	}
}

// A link can come while a first commit is made. What is behind it stays then too.
func TestALinkComesWhileAFirstCommitIsMade(t *testing.T) {
	for kind, leads := range links() {
		t.Run(kind, func(t *testing.T) {
			r, other := t.TempDir(), t.TempDir()
			write(t, filepath.Join(folder(t, r, "node_modules"), "a.txt"), "x")
			write(t, filepath.Join(r, "a.txt"), "x")
			write(t, filepath.Join(folder(t, other, "x"), "mine.txt"), "x")
			leads(t, other, filepath.Join(r, "link"))
			g, err := Look(t.Context(), r, t.TempDir(), sorts)
			ok(t, err)
			was, swaps, comes := allIn(t, other), sorts, false
			swaps.Built = func(n string) bool {
				if _, err := os.Lstat(filepath.Join(r, Dir, "x", ".git", "HEAD")); err == nil && !comes { // so it is the second look
					comes = true
					ok(t, os.Rename(filepath.Join(r, Dir), filepath.Join(t.TempDir(), "was")))
					ok(t, os.Rename(filepath.Join(r, "link"), filepath.Join(r, Dir)))
				}
				return sorts.Built(n)
			}
			if _, _, err := Begin(t.Context(), r, Aside(r, "x"), g.Mark, []string{"a.txt"}, swaps); err == nil {
				t.Error("it was made")
			}
			if !comes {
				t.Error("the test proves nothing")
			}
			if now := allIn(t, other); !slices.Equal(now, was) {
				t.Errorf("the other folder has %q, and had %q", now, was)
			}
		})
	}
}

// What a half copy names goes only if git keeps it for this repository.
func TestAHalfCopyNamesAnotherPlace(t *testing.T) {
	const branch = "workmate/x"
	r, other := repo(t), t.TempDir()
	mine := folder(t, other, "worktrees", "x")
	write(t, filepath.Join(mine, "locked"), making)
	write(t, filepath.Join(mine, "mine.txt"), "x")
	dir := folder(t, r, Dir, "x")
	write(t, filepath.Join(dir, ".git"), "gitdir: "+filepath.ToSlash(mine)+"\n")
	write(t, filepath.Join(dir, "work.txt"), "x")
	was := allIn(t, other)
	if got, err := Worktree(t.Context(), r, dir, branch, nil); err != nil || got != branch {
		t.Errorf("no copy: %q %v", got, err)
	}
	if now := allIn(t, other); !slices.Equal(now, was) {
		t.Errorf("the other folder has %q, and had %q", now, was)
	}
	for _, at := range []string{filepath.Join(dir+".half", "work.txt"), filepath.Join(dir, "a.txt")} {
		if _, err := os.Lstat(at); err != nil {
			t.Error(err)
		}
	}
}
