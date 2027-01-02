package kinds

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestChanges(t *testing.T) {
	for command, want := range map[string]string{
		"gh issue create -t x -b y":                               "/w",
		"gh pr new --fill":                                        "/w",
		"cd shop && gh pr create --fill":                          "/w/shop",
		"gh -R me/shop issue close 3":                             "/w me/shop",
		"gh pr edit 3 --repo=me/shop":                             "/w me/shop",
		"gh pr comment https://github.com/me/shop/pull/3 -b x":    "/w me/shop",
		"gh label create x; gh run rerun 3":                       "/w, /w",
		"GH_REPO=me/shop gh issue create -t x":                    "/w vague",
		"gh api repos/me/shop/issues -f title=x":                  "/w me/shop",
		"gh api --method POST /repos/me/shop/issues":              "/w me/shop",
		"gh api -XDELETE repos/me/shop/git/refs/heads/x":          "/w me/shop",
		"gh api repos/me/shop/issues --input x.json":              "/w me/shop",
		"gh api graphql -f query='mutation { addStar(input: 1)}'": "/w",

		`gh api graphql -f query='query A { a } mutation B($x: ID!) { b(id: $x) { id } }'`: "/w",
		`gh api graphql --raw-field=query='mutation($x: ID!) { b(id: $x) { id } }'`:        "/w",
		"gh api graphql -f query='# close it\n mutation { b }'":                            "/w",

		"gh pr create --fill --dry-run": "",
		`gh api graphql -f query='query mutation { viewer { login } }'; gh api graphql -f query='{ mutation: viewer { login } }'`:                                  "",
		`gh api graphql -f query='query { search(query: "a mutation { x }") { nodes { id } } }'; gh api graphql -f query='{ __schema { mutationType { name } } }'`: "",

		"gh issue list; gh issue view 3; gh pr view 3; gh pr list; gh pr checks 3; gh pr diff 3; gh pr checkout 3":                                                              "",
		"gh run watch 3; gh run list; gh run view 3; gh run download 3; gh release list; gh repo view; gh repo clone me/shop; gh auth status; gh search issues x; gh --version": "",
		"gh api repos/me/shop/issues; gh api user":                     "",
		"gh api repos/me/shop/pulls/3/files --jq '.[].patch'":          "",
		"gh api -X GET search/issues -f q=is:open":                     "",
		"gh api --method=GET repos/me/shop/issues -F per_page=3":       "",
		"gh api repos/me/shop/issues -H 'X-A: -f'":                     "",
		"gh api graphql -f query='query { viewer { login } }'":         "",
		"gh issue create --help; gh issue develop 3 --list":            "",
		"git push origin x; git fetch; git pull; echo gh issue create": "",
		"git commit -m 'gh issue create'":                              "",
		"gh pr merge 3; gh api -X PUT repos/me/shop/pulls/3/merge":     "", // Landings has these
	} {
		out := []string{}
		for _, g := range Changes(command, Where{Dir: "/w"}) {
			s := strings.TrimSpace(fmt.Sprint(filepath.ToSlash(g.Dir), " ", strings.Join(g.Repos, " ")))
			if g.Vague {
				s += " vague"
			}
			out = append(out, s)
		}
		if got := strings.Join(out, ", "); got != want {
			t.Errorf("%s: %q, want %q", command, got, want)
		}
	}
}
