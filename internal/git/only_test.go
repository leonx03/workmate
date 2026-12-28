package git

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWhichRepositoryAnAddressIs(t *testing.T) {
	const web = "file:///srv/github.com"
	for address, want := range map[string]string{
		"https://github.com/me/shop.git":                  "me/shop",
		"https://github.com/me/shop":                      "me/shop",
		"https://github.com/me/shop/":                     "me/shop",
		"HTTPS://GitHub.com/Me/Shop.git":                  "Me/Shop",
		"https://name:secret@github.com/me/shop.git":      "me/shop",
		"https://github.com:443/me/shop.git":              "me/shop",
		"git@github.com:me/shop.git":                      "me/shop",
		"github.com:me/shop":                              "me/shop",
		"ssh://git@github.com/me/shop.git":                "me/shop",
		"ssh://git@ssh.github.com:443/me/shop.git":        "me/shop",
		"git@github.com-work:me/shop.git":                 "me/shop",
		"https://github.com/me/shop.site":                 "me/shop.site",
		web + "/me/shop.git":                              "me/shop",
		web + "/me/shop/more":                             "",
		web + "er/me/shop":                                "",
		"":                                                "",
		"/srv/github.com/me/shop.git":                     "",
		"../github.com/me/shop":                           "",
		"file:///home/github.com/me/shop.git":             "",
		"https://github.com.example.org/me/shop.git":      "",
		"https://example.org/github.com/me/shop.git":      "",
		"https://github.com@example.org/me/shop.git":      "",
		"https://example.org/x@github.com/me/shop.git":    "",
		"https://github.com/me/shop/tree/main":            "",
		"https://github.com/me":                           "",
		"https://notgithub.com/me/shop.git":               "",
		"git@github.com.example.org:me/shop.git":          "",
		"git@github.com-work.example.org:me/shop.git":     "",
		"ext::sh -c x https://github.com/me/shop.git":     "",
		"git://github.com/me/shop.git":                    "",
		"http://github.com/me/shop.git":                   "",
		"https://github.com/me/shop.git https://x.org/me": "",
	} {
		if got := RepoAt(address, web); got != want {
			t.Errorf("%q: %q, not %q", address, got, want)
		}
	}
	if got := RepoAt("/me/shop", ""); got != "" {
		t.Errorf("without a place of its own: %q", got)
	}
}

// Each address of a remote counts, as it is written and as git reads it.
func TestWhereARemoteLeads(t *testing.T) {
	ctx, g, top := t.Context(), gitFor(t), t.TempDir()
	const shop, site = "https://github.com/me/shop.git", "https://github.com/me/site.git"
	made := 0
	for _, x := range []struct {
		what, remote, want string
		do                 func(dir string)
	}{
		{"one address", "origin", "me/shop", nil},
		{"the same for pushing, written in another way", "origin", "me/shop", func(dir string) { g(dir, "config", "remote.origin.pushurl", "git@github.com:Me/Shop.git") }},
		{"another remote beside it", "origin", "me/shop", func(dir string) { g(dir, "remote", "add", "upstream", site) }},
		{"that other remote", "upstream", "me/site", func(dir string) { g(dir, "remote", "add", "upstream", site) }},
		{"pushing goes elsewhere", "origin", "", func(dir string) { g(dir, "config", "remote.origin.pushurl", site) }},
		{"pushing goes to two", "origin", "", func(dir string) {
			g(dir, "config", "--add", "remote.origin.pushurl", shop)
			g(dir, "config", "--add", "remote.origin.pushurl", site)
		}},
		{"getting goes to two", "origin", "", func(dir string) { g(dir, "config", "--add", "remote.origin.url", site) }},
		{"git reads another one", "origin", "", func(dir string) { g(dir, "config", "url."+site+".insteadOf", shop) }},
		{"git reads another one for pushing", "origin", "", func(dir string) { g(dir, "config", "url."+site+".pushInsteadOf", shop) }},
		{"a file that is included", "origin", "", func(dir string) {
			put(t, dir, map[string]string{"more": "[remote \"origin\"]\n\tpushurl = " + site + "\n"})
			g(dir, "config", "include.path", "../more")
		}},
		{"a place on this computer", "origin", "", func(dir string) { g(dir, "remote", "set-url", "origin", top) }},
		{"no remote", "origin", "", func(dir string) { g(dir, "remote", "remove", "origin") }},
		{"no such name", "nobody", "", nil},
		{"an option", "--all", "", nil},
		{"an address for a name", shop, "", nil},
		{"no name", "", "", nil},
		{"no git", "origin", "", func(dir string) {
			if err := os.Rename(filepath.Join(dir, ".git"), filepath.Join(dir, "was")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		made++
		dir := filepath.Join(top, strings.Repeat("x", made))
		os.Mkdir(dir, 0o755)
		g(dir, "init", "-q")
		g(dir, "remote", "add", "origin", shop)
		if x.do != nil {
			x.do(dir)
		}
		if got, err := Leads(ctx, dir, x.remote, ""); !strings.EqualFold(got, x.want) || (err == nil) != (x.want != "") {
			t.Errorf("%s: %q %v", x.what, got, err)
		}
	}
}

// PushOnly goes to one repository, and looks at the very address that it uses.
func TestPushOnlyGoesToOne(t *testing.T) {
	ctx, g, top := t.Context(), gitFor(t), t.TempDir()
	dir, web := filepath.Join(top, "dir"), fileURL(top)
	for _, d := range []string{dir, filepath.Join(top, "me", "shop.git"), filepath.Join(top, "me", "site.git")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	holds := func(repo string) string { return g(filepath.Join(top, "me", repo+".git"), "for-each-ref") }
	g(filepath.Join(top, "me", "shop.git"), "init", "-q", "--bare")
	g(filepath.Join(top, "me", "site.git"), "init", "-q", "--bare")
	g(dir, "init", "-q", "-b", "main")
	g(dir, "commit", "-q", "--allow-empty", "-m", "one")
	g(dir, "remote", "add", "origin", web+"/me/site.git")
	refused := func(what string) {
		t.Helper()
		if _, err := PushOnly(ctx, dir, "main", "me/shop", web, ""); !errors.Is(err, ErrElsewhere) || holds("shop") != "" || holds("site") != "" {
			t.Errorf("%s: %v, and it holds %q and %q", what, err, holds("shop"), holds("site"))
		}
	}
	refused("another repository")
	g(dir, "config", "remote.origin.pushurl", web+"/me/shop.git")
	g(dir, "config", "--add", "remote.origin.pushurl", web+"/me/site.git")
	refused("two places, and one is right")
	g(dir, "config", "--unset-all", "remote.origin.pushurl")
	g(dir, "remote", "set-url", "origin", web+"/me/shop.git")
	if _, err := PushOnly(ctx, dir, "main", "Me/Shop", web, ""); err != nil || holds("shop") == "" || holds("site") != "" {
		t.Errorf("the right one: %v", err)
	}
}
