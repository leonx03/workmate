package kinds

import (
	"fmt"
	"testing"
)

func TestNames(t *testing.T) {
	for ref, want := range map[string]string{
		"main": "[main] [main]", "a/b": "[a/b] [a/b]", "refs/heads/main": "[main] []", "refs/tags/t": "[] [t]", "refs/for/main": "[refs/for/main] [refs/for/main]",
		"heads/main": "[heads/main main] [heads/main]", "tags/t": "[tags/t] [tags/t t]", "heads/a/b": "[heads/a/b a/b] [heads/a/b]",
		"refs/heads/heads/x": "[heads/x] [heads/x]", "refs/heads/tags/x": "[tags/x] [tags/x]", "headsman": "[headsman] [headsman]",
	} {
		branches, tags := Names(ref)
		if got := fmt.Sprint(branches, tags); got != want {
			t.Errorf("%s: %s, want %s", ref, got, want)
		}
	}
}

func TestTheNamesOfAPush(t *testing.T) {
	for c, want := range map[string]string{
		"git push origin refs/heads/main": "push origin main", "git push origin heads/main": "push origin heads/main", "git push origin +heads/main": "push origin heads/main", "git push origin HEAD:heads/main": "push origin heads/main",
		"git push origin -d heads/main": "push origin heads/main", "git push origin tags/t": "push origin tags/t", "git push origin x:tags/t": "push origin tags/t",
		"git push origin refs/heads/heads/x": "push origin refs/heads/heads/x", "git push origin HEAD:refs/heads/tags/x": "push origin refs/heads/tags/x",
		"git tag x && git push origin --delete x": "push origin refs/heads/x", "git push origin --delete v2": "push origin refs/heads/v2", "git push origin --delete refs/tags/t": "push origin",
	} {
		for _, power := range []bool{false, true} {
			if got := landed(Landings(c, inShop(power)), inShop(power).Dir); got != want {
				t.Errorf("%q: %q, want %q", c, got, want)
			}
		}
	}
	for c, want := range map[string]bool{
		"git push origin tags/v1.2": true, "git push origin HEAD:tags/v1.2": true, "git push origin refs/tags/t": true, "git tag t && git push origin tags/t": true, "git tag tags/t && git push origin tags/t": true, "git push origin tag t": true,
		"git push origin heads/x": false, "git push origin feature/tags/v1": false, "git push origin --delete tags/v1.2": false, "git tag t && git push origin heads/x": false, "git push origin refs/heads/tags/x": false,
	} {
		if got := Release(c, inShop(false)) != ""; got != want {
			t.Errorf("%q: a release: %v, want %v", c, got, want)
		}
	}
}

func TestWhereASwitchStarts(t *testing.T) {
	for c, want := range map[string]Switch{
		"git switch x; git push":                             {Name: "x", Made: true},
		"git checkout x; git push":                           {Name: "x"},
		"git switch -c x; git push":                          {Name: "x", Made: true, New: true},
		"git switch -c x hub/x; git push":                    {Name: "x", Made: true, New: true, Start: "hub/x"},
		"git checkout -b x --track hub/x; git push":          {Name: "x", Made: true, New: true, Track: true, Start: "hub/x"},
		"git checkout --no-track -b x hub/x; git push":       {Name: "x", Made: true, New: true},
		"git switch --track hub/x; git push":                 {Name: "hub/x", Made: true, Track: true},
		"git checkout -t hub/x && git push --force":          {Name: "hub/x", Made: true, Track: true},
		"git switch -C x hub/x && git add . && git push hub": {Name: "x", Made: true, New: true, Start: "hub/x"},
		"git switch x && git push -u hub HEAD && git status": {Name: "x", Made: true},
	} {
		list := Landings(c, inShop(false))
		if len(list) != 1 || len(list[0].On) != 1 || list[0].On[0] != want {
			t.Errorf("%q: %+v, want %+v", c, list, want)
		}
	}
}
