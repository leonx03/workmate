package git

import (
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

func commits(t *testing.T, dir string, n int) {
	t.Helper()
	for i := range n {
		in(t, dir, "commit", "-q", "--allow-empty", "-m", fmt.Sprintf("%s %d", in(t, dir, "rev-parse", "--abbrev-ref", "HEAD"), i))
	}
}

func TestWhatIsOnlyHere(t *testing.T) {
	dir, far := repo(t), t.TempDir()
	only := func(want wire.Only) {
		t.Helper()
		if got, err := OnlyHere(t.Context(), dir); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%+v %v, want %+v", got, err, want)
		}
	}
	only(wire.Only{Branches: []wire.Ahead{{Name: "main", Commits: 1}}})
	in(t, far, "init", "-q", "--bare")
	in(t, dir, "remote", "add", "origin", far)
	in(t, dir, "push", "-q", "origin", "main")
	only(wire.Only{})

	// Two on a branch, of which one is on another branch too, and a merge.
	in(t, dir, "checkout", "-q", "-b", "one")
	commits(t, dir, 1)
	in(t, dir, "branch", "two")
	commits(t, dir, 1)
	write(t, filepath.Join(dir, "a.txt"), "changed")
	write(t, filepath.Join(dir, "new.txt"), "new")
	only(wire.Only{Files: 2, Branches: []wire.Ahead{{Name: "one", Commits: 2}, {Name: "two", Commits: 1}}})
	in(t, dir, "stash", "-q", "-u")
	in(t, dir, "checkout", "-q", "two")
	commits(t, dir, 1)
	in(t, dir, "merge", "-q", "--no-edit", "one")
	only(wire.Only{Branches: []wire.Ahead{{Name: "two", Commits: 4}, {Name: "one", Commits: 2}}})

	// Commits on no branch count too, and a folder without any works.
	in(t, dir, "checkout", "-q", "--detach", "main")
	commits(t, dir, 3)
	only(wire.Only{Branches: []wire.Ahead{{Name: "two", Commits: 4}, {Commits: 3}, {Name: "one", Commits: 2}}})
	dir = t.TempDir()
	in(t, dir, "init", "-q")
	write(t, filepath.Join(dir, "a.txt"), "a")
	only(wire.Only{Files: 1})
	if _, err := OnlyHere(t.Context(), t.TempDir()); err == nil {
		t.Error("nothing is wrong in a folder without git")
	}
}

// Each count goes by the look, and tells which filter was left out if it can be
// too high by that.
func TestTheCountsTellWhatWasLeftOut(t *testing.T) {
	own(t, "")
	leavesNothing(t)
	command, ran := leaves(t)
	dir := filtered(t, "shop", "mine", func(dir string) { in(t, dir, "config", "filter.mine.clean", command+"; tr a-z A-Z") })
	in(t, dir, "config", "filter.other.process", command)
	ran()
	say := func(n int, skipped string) {
		t.Helper()
		if x, err := Unsafe(t.Context(), dir); err != nil || x.Changed != n || x.Skipped != skipped {
			t.Errorf("deleting: %+v %v, want %d %q", x, err, n, skipped)
		}
		if x, err := OnlyHere(t.Context(), dir); err != nil || x.Files != n || x.Skipped != skipped {
			t.Errorf("the page of a folder: %+v %v, want %d %q", x, err, n, skipped)
		}
		if x, err := Look(t.Context(), dir, t.TempDir(), sorts); err != nil || x.Loose != n || x.Skipped != skipped {
			t.Errorf("creating at GitHub: %+v %v, want %d %q", x, err, n, skipped)
		}
	}
	say(0, "")
	touched(t, dir, "one.bin", "two.bin")
	say(2, "mine, other")
	if ran() {
		t.Error("a count started a program that the folder names")
	}
}

func TestManyBranchesThatAreOnlyHere(t *testing.T) {
	dir := repo(t)
	var refs strings.Builder
	at := in(t, dir, "rev-parse", "HEAD")
	for i := range maxAhead + 5 {
		fmt.Fprintf(&refs, "create refs/heads/b%d %s\n", i, at)
	}
	if err := feed(t.Context(), dir, strings.NewReader(refs.String()), "update-ref", "--stdin"); err != nil {
		t.Fatal(err)
	}
	if x, err := OnlyHere(t.Context(), dir); err != nil || len(x.Branches) != maxAhead || x.More != 6 {
		t.Errorf("%d and %d more, %v", len(x.Branches), x.More, err)
	}
}

func TestWhereARepositoryIsLinkedTo(t *testing.T) {
	for address, want := range map[string]struct{ repo, elsewhere string }{
		"https://github.com/example/shop.git":           {"example/shop", ""},
		"git@github.com:example/shop.git":               {"example/shop", ""},
		"https://me:secret@github.com/example/shop":     {"example/shop", ""},
		"https://me:secret@git.example.com/shop.git":    {"", "https://git.example.com/shop"},
		"https://git.example.com/shop?token=secret":     {"", "an address that Workmate cannot show without its sign-in"},
		"ssh://secret@git.example.com:2222/example/web": {"", "ssh://git.example.com:2222/example/web"},
		"secret@git.example.com:example/web.git":        {"", "git.example.com:example/web"},
		"../a folder/shop.git":                          {"", "../a folder/shop"},
	} {
		dir := repo(t)
		in(t, dir, "remote", "add", "origin", address)
		repos, elsewhere, unsent, _ := Linked(t.Context(), dir)
		if strings.Join(repos, " ") != want.repo || elsewhere != want.elsewhere || unsent != (want.repo != "") {
			t.Errorf("%s: %q %q %v", address, repos, elsewhere, unsent)
		}
	}
	dir := repo(t)
	if repos, elsewhere, unsent, err := Linked(t.Context(), dir); err != nil || len(repos) > 0 || elsewhere != "" || unsent {
		t.Error("linked without a remote")
	}
	// GitHub goes before another place, and a branch of it that is known counts.
	in(t, dir, "remote", "add", "a", "https://git.example.com/shop")
	in(t, dir, "remote", "add", "b", "https://github.com/example/shop")
	in(t, dir, "remote", "add", "c", "https://github.com/other/shop")
	in(t, dir, "update-ref", "refs/remotes/a/main", "HEAD")
	if repos, elsewhere, unsent, _ := Linked(t.Context(), dir); !slices.Equal(repos, []string{"example/shop", "other/shop"}) || elsewhere != "" || !unsent {
		t.Errorf("%q %q %v", repos, elsewhere, unsent)
	}
	in(t, dir, "update-ref", "refs/remotes/c/main", "HEAD")
	if _, _, unsent, _ := Linked(t.Context(), dir); unsent {
		t.Error("a branch at GitHub is known, and it counts as not sent")
	}
}
