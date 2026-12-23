package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

func TestWhereASessionMayStart(t *testing.T) {
	a, home := newApp(t)
	root := folder(t, home, "work")
	if err := a.SetRoot(root); err != nil {
		t.Fatal(err)
	}
	outside := folder(t, home, "other")
	for _, p := range []string{root, folder(t, root, "private"), folder(t, root, "private", "site", "src")} {
		if err := a.workable(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	bad := []string{outside, home, "", "work", filepath.Join(root, "nothing"), root + string(filepath.Separator) + ".." + string(filepath.Separator) + "other",
		folder(t, root, ".git", "hooks"), folder(t, root, "private", ".workmate", "abc"), folder(t, root, "private", ".Workmate2", "..", ".WORKMATE", "x")}
	if link := filepath.Join(root, "out"); os.Symlink(outside, link) == nil {
		bad = append(bad, link, folder(t, link, "deeper"))
	}
	file := filepath.Join(root, "file.txt")
	os.WriteFile(file, nil, 0o600)
	for _, p := range append(bad, file) {
		if a.workable(p) == nil {
			t.Errorf("a session may start in %q", p)
		}
	}
}

func TestOneWorkFolder(t *testing.T) {
	a, home := newApp(t)
	test, one, two := folder(t, home, "test"), folder(t, home, "one"), folder(t, home, "two")
	a.LinkFolder(test)
	if a.SetRoot(a.opt.Dir) == nil {
		t.Error("a folder with sign-ins became the work folder")
	}
	a.SetRoot(one)
	a.Change("me", true, false, wire.Change{Folder: one, Account: "c", What: wire.Who, To: wire.Yes})
	if err := a.SetRoot(two); err != nil {
		t.Fatal(err)
	}
	list := a.Config().Folders
	if f := rights.Find(list, two); len(list) != 2 || f == nil || !f.Root || f.Who["c"] != rights.Default || rights.Find(list, test) == nil || rights.Find(list, test).Root {
		t.Errorf("%+v", list)
	}
	if err := a.Restore(a.History(1)[0].At); err != nil || !rights.Find(a.Config().Folders, one).Root {
		t.Errorf("put back: %v %+v", err, a.Config().Folders)
	}
}

func TestOwnRulesInTheWorkFolder(t *testing.T) {
	a, home := newApp(t)
	root, client, deep := folder(t, home, "work"), folder(t, home, "work", "client"), folder(t, home, "work", "client", "site")
	a.SetRoot(root)
	a.Change("me", true, false, wire.Change{Folder: root, Account: "c", What: wire.Who, To: wire.Yes}, wire.Change{Folder: root, What: wire.Direct, To: wire.Yes})
	if err := allowed(a.Config().Folders, deep, "c", "", wire.Direct); err != nil {
		t.Errorf("a folder without own rules: %v", err)
	}
	// Own rules begin as those around it, and then go their own way.
	a.LinkFolder(client)
	if f := rights.Find(a.Config().Folders, client); f.Root || !f.Direct || f.Who["c"] != rights.Default {
		t.Errorf("%+v", f)
	}
	a.works.change("s", func(w *work) { w.Folder, w.Account, w.Place = root, "c", wire.Direct })
	write := agent.Action{What: wire.Write, Paths: []string{filepath.Join(deep, "x.txt")}}
	if got := a.decide("s", write); got != wire.Yes {
		t.Errorf("before: %s", got)
	}
	a.Change("me", true, false, wire.Change{Folder: client, Account: "c", What: wire.Write, To: wire.Asks})
	if got := a.decide("s", write); got != wire.Asks {
		t.Errorf("a session higher up passed over the rules of a folder: %s", got)
	}
	a.Change("me", true, false, wire.Change{Folder: client, Account: "c", What: wire.Who, To: wire.No})
	if got := a.decide("s", write); got != wire.No {
		t.Errorf("a session higher up wrote where its account may not work: %s", got)
	}
	a.works.change("own", func(w *work) { w.Folder, w.Account, w.Place = root, "o", wire.Direct })
	for _, want := range []string{wire.Asks, wire.No} {
		a.Change("me", true, false, wire.Change{Folder: client, Account: "o", What: wire.Who, To: want})
		if got := a.decide("own", write); got != want {
			t.Errorf("an own model that gets %q deeper: %s", want, got)
		}
	}
	for _, p := range []string{client, deep} {
		if allowed(a.Config().Folders, p, "c", "", wire.Sandbox) == nil {
			t.Errorf("an account that was kept out may work in %s", p)
		}
	}
	// To take those rules away gives the account more, so not from elsewhere.
	if err := a.Change("phone", false, false, wire.Change{Folder: client, What: wire.Link, To: wire.No}); err != errWider {
		t.Errorf("from elsewhere: %v", err)
	}
	a.narrow(wire.Cut{N: 9, Folder: "work/client", What: wire.Link, To: wire.No})
	if rights.Find(a.Config().Folders, client) == nil {
		t.Error("the server took the rules of a folder away")
	}
}

func TestFoldersInAFolder(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"Zoo", "art", ".workmate", ".git", "node_modules", "$RECYCLE.BIN"} {
		folder(t, root, n)
	}
	os.WriteFile(filepath.Join(root, "file"), nil, 0o600)
	os.Symlink(t.TempDir(), filepath.Join(root, "link"))
	list, err := foldersIn(root)
	names := []string{}
	for _, e := range list {
		names = append(names, e.Name)
	}
	if got := strings.Join(names, " "); err != nil || got != "art Zoo" {
		t.Errorf("%q %v", got, err)
	}
}

func TestTheListEndsAtARepository(t *testing.T) {
	a, home := newApp(t)
	var got wire.Looked
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { json.NewDecoder(r.Body).Decode(&got) }))
	defer s.Close()
	a.keep(func(c *Config) { c.Server = strings.TrimPrefix(s.URL, "http://") })
	root := folder(t, home, "work")
	a.SetRoot(root)
	site := folder(t, root, "clients", "site")
	folder(t, root, ".git")
	folder(t, site, ".git")
	folder(t, site, "src", "deep")
	folder(t, site, "other", ".git")
	os.WriteFile(filepath.Join(folder(t, site, "module"), ".git"), []byte("gitdir: x"), 0o600)
	for path, want := range map[string]string{root: "clients", filepath.Join(root, "clients"): "site", site: "repo other", filepath.Join(site, "src"): "repo"} {
		got = wire.Looked{}
		a.lookIn(t.Context(), wire.Command{Type: wire.Look, Folder: path})
		names := []string{}
		if got.Repo {
			names = append(names, "repo")
		}
		for _, e := range got.Folders {
			names = append(names, e.Name)
		}
		if have := strings.Join(names, " "); have != want || got.Problem != "" {
			t.Errorf("%s: %q, want %q %s", path, have, want, got.Problem)
		}
	}
}

func TestNamesOfNewFolders(t *testing.T) {
	for _, n := range []string{"shop", "My shop 2", "été", "v1.2"} {
		if err := goodName(n); err != nil {
			t.Errorf("%q: %v", n, err)
		}
	}
	for _, n := range []string{"", ".", "..", "a/b", `a\b`, "../x", ".git", ".workmate", "C:", "x ", " x", "x.", "nul", "Com1.txt", "a\nb", strings.Repeat("x", 101)} {
		if goodName(n) == nil {
			t.Errorf("%q is taken", n)
		}
	}
}
