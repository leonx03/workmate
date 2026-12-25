package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

func TestARepositoryBecomesAProject(t *testing.T) {
	a, home := newApp(t)
	web := withGitHub(t, a, home, "me/shop")
	in := filepath.Join(home, "code") // not there yet
	path, err := a.AddRepo(t.Context(), "me/shop", in)
	if err != nil || path != filepath.Join(in, "shop") {
		t.Fatalf("%q %v", path, err)
	}
	a.repos.pending.Wait()
	f := rights.Find(a.Config().Folders, path)
	if f == nil || !f.Direct || f.Repo != "me/shop" || len(a.addingNow()) != 0 {
		t.Fatalf("%+v %+v", f, a.addingNow())
	}
	if a.projectsAt() != in {
		t.Errorf("the next one goes in %s", a.projectsAt())
	}

	// Something newer on GitHub: a session begins there, and the clone stays.
	other := t.TempDir()
	gitIn(t, other, "clone", "-q", filepath.Join(web, "me", "shop.git"), ".")
	os.WriteFile(filepath.Join(other, "new.txt"), nil, 0o600)
	gitIn(t, other, "add", ".")
	gitIn(t, other, "commit", "-q", "-m", "newer")
	gitIn(t, other, "push", "-q", "origin", "main")
	begin := func(id, folder string) string {
		t.Helper()
		a.works.change(id, func(w *work) { w.Folder, w.Account, w.Place = folder, "o", wire.Direct })
		dir, err := a.place(t.Context(), wire.Command{Session: id, Folder: folder, Account: "o", Place: wire.Direct})
		if err != nil {
			t.Fatal(err)
		}
		return dir
	}
	first := begin("abcdefghij", path)
	if _, err := os.Stat(filepath.Join(first, "new.txt")); err != nil {
		t.Error("the session does not begin at the newest version:", err)
	}
	if _, err := os.Stat(filepath.Join(path, "new.txt")); err == nil {
		t.Error("the files of the clone changed")
	}
	// Without a connection it begins at what is known.
	os.Rename(web, web+"-away")
	if _, err := os.Stat(filepath.Join(begin("bcdefghijk", path), "new.txt")); err != nil {
		t.Error(err)
	}
	os.Rename(web+"-away", web)

	// A clone of the person begins at what it is on, also if GitHub has more.
	mine := filepath.Join(home, "mine")
	gitIn(t, home, "clone", "-q", filepath.Join(web, "me", "shop.git"), mine)
	gitIn(t, mine, "reset", "-q", "--hard", "HEAD~1")
	if err := a.LinkFolder(mine); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(begin("cdefghijkl", mine), "new.txt")); err == nil {
		t.Error("a session in a folder of the person does not begin where that is")
	}

	// A folder in a project follows it, and is no clone itself.
	deeper := folder(t, path, "deeper")
	if a.LinkFolder(deeper); rights.Find(a.Config().Folders, deeper).Repo != "" {
		t.Error("a folder in it counts as the repository")
	}
}

func TestWhatDoesNotBecomeAProject(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop")
	in := folder(t, home, "code")
	os.WriteFile(filepath.Join(folder(t, in, "shop"), "mine.txt"), nil, 0o600)
	repo := folder(t, home, "repo")
	gitIn(t, repo, "init", "-q")
	here := folder(t, home, "here")
	a.LinkFolder(here)
	let(t, a, wire.Change{Folder: here, What: wire.Local, To: wire.Yes})
	for _, x := range [][2]string{{"me/shop", in}, {"me/shop", repo}, {"me/shop", here}, {"shop", home}, {"me/..", home}, {"me/.git", home}, {"--x=/y/z", home}, {"me/shop", "code"}, {"me/shop", filepath.Join(home, ".ssh")}} {
		if _, err := a.AddRepo(t.Context(), x[0], x[1]); err == nil {
			t.Errorf("%q went in %q", x[0], x[1])
		}
	}
	if len(a.addingNow()) != 0 || len(a.Config().Folders) != 1 {
		t.Errorf("%+v %+v", a.addingNow(), a.Config().Folders)
	}

	// One that is not on GitHub says so, until a person puts that away.
	path, err := a.AddRepo(t.Context(), "me/gone", in)
	if err != nil {
		t.Fatal(err)
	}
	a.repos.pending.Wait()
	if x := a.addingNow(); len(x) != 1 || x[0].Busy || !strings.Contains(x[0].Problem, "me/gone could not be fetched") || rights.Find(a.Config().Folders, path) != nil {
		t.Errorf("%+v", x)
	}
	a.dropAdding(path)
	if len(a.addingNow()) != 0 {
		t.Error("it stays")
	}
}

// Agents may work in what a person adds, whatever the folder around it says. A
// folder that only gets rules of its own follows that.
func TestAProjectIsOpen(t *testing.T) {
	a, home := newApp(t)
	outer := folder(t, home, "work")
	a.LinkFolder(outer)
	let(t, a, wire.Change{Folder: outer, What: wire.Direct, To: wire.No})
	picked := folder(t, outer, "shop")
	h := a.Window(Desktop{PickFolder: func(string) (string, error) { return picked, nil }, LoginURL: func() string { return "" }})
	post := func() string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/app/project/folder", nil))
		var out struct{ Path string }
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(rec.Code, rec.Body)
		}
		return out.Path
	}
	if got := post(); got != picked || !rights.Find(a.Config().Folders, picked).Direct || rights.Find(a.Config().Folders, outer).Direct {
		t.Errorf("%q %+v", got, a.Config().Folders)
	}
	// Adding it again opens it again, and a person who picks nothing changes nothing.
	let(t, a, wire.Change{Folder: picked, What: wire.Direct, To: wire.No})
	if post(); !rights.Find(a.Config().Folders, picked).Direct {
		t.Error("it stays closed")
	}
	if picked = ""; post() != "" || len(a.Config().Folders) != 2 {
		t.Errorf("%+v", a.Config().Folders)
	}
}
