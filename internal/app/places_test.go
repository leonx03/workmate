package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// TestWhatCanHoldANewFolder asks it for a project of its own and for an ordinary
// new folder, which a person can also make in a repository.
func TestWhatCanHoldANewFolder(t *testing.T) {
	a, home := newApp(t)
	var got wire.Looked
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { json.NewDecoder(r.Body).Decode(&got) }))
	defer s.Close()
	a.keep(func(c *Config) { c.Server = strings.TrimPrefix(s.URL, "http://") })
	root := folder(t, home, "work")
	a.SetRoot(root)
	folder(t, root, ".git") // the work folder holds the projects, also with git
	shop, empty := folder(t, root, "shop"), folder(t, root, "empty")
	folder(t, shop, ".git")
	src := folder(t, shop, "src")
	write(t, "x", root, "file")
	type try struct {
		what, in, name string
		holds, makes   bool
	}
	list := []try{
		{"the work folder", root, "one", true, true},
		{"an empty folder", empty, "one", true, true},
		{"a repository", shop, "one", false, true},
		{"in a repository", src, "one", false, true},
		{"taken by a folder", root, "shop", false, false},
		{"taken by an empty folder", root, "empty", false, false},
		{"taken by a file", root, "file", false, false},
		{"a name that is not good", root, "CON .txt", false, false},
		{"a way out", root, "../two", false, false},
		{"not linked", home, "two", false, false},
		{"not there", filepath.Join(root, "gone"), "two", false, false},
	}
	if runtime.GOOS == "windows" {
		list = append(list, try{"other capitals", root, "SHOP", false, false})
	}
	if link := filepath.Join(root, "link"); os.Symlink(empty, link) == nil {
		os.Symlink(filepath.Join(home, "nowhere"), filepath.Join(root, "loose"))
		list = append(list, try{"a link", link, "two", false, false}, try{"taken by a link", root, "link", false, false}, try{"taken by a link to nothing", root, "loose", false, false})
	}
	for _, x := range list {
		want := filepath.Join(x.in, x.name)
		if path, err := a.canHold(x.in, x.name); (err == nil) != x.holds || err == nil && path != want || err != nil && path != "" {
			t.Errorf("%s: %q %v", x.what, path, err)
		}
		before := there(want)
		got = wire.Looked{}
		a.lookIn(t.Context(), wire.Command{Type: wire.Make, Folder: x.in, Text: x.name})
		if made := !before && there(want); made != x.makes || (got.Problem == "") != x.makes || (got.Path == want) != x.makes {
			t.Errorf("%s: made %v, %+v", x.what, made, got)
		}
		if x.makes {
			os.Remove(want)
		}
	}
}
